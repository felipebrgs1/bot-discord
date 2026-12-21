// Package memory é a memória de longo prazo do bot, no Postgres com pgvector.
//
// O histórico do canal é cortado em episódios e indexado por significado e por palavra. De cada episódio saem fatos sobre pessoas, o grupo
// e o próprio bot, resumidos em cartões curtos que entram no prompt.
package memory

import (
	"context"
	_ "embed"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/felipebrgs1/bot-discord/internal/llm"
	"github.com/felipebrgs1/bot-discord/internal/store"
)

const (
	indexInterval = 30 * time.Second
	learnInterval = 5 * time.Second
)

// Model é o que a memória precisa do cliente de LLM.
type Model interface {
	Embed(ctx context.Context, model string, kind llm.EmbedKind, texts []string) ([][]float32, error)
	Chat(ctx context.Context, r llm.Request) (llm.Reply, error)
	ChatJSON(ctx context.Context, model, system, user, name string, schema map[string]any, out any) error
}

type Options struct {
	Model Model
	// EmbedModel gera vetores de EmbedDims dimensões; trocar a dimensão exige recriar episodes e facts.
	EmbedModel string
	EmbedDims  int
	ChatModel  string
	Now        func() time.Time
}

type Memory struct {
	opts Options
	db   *pgxpool.Pool
	now  func() time.Time
	// retryCard adia o cartão que falhou: sem isso, cada volta do laço chamaria o modelo de novo.
	retryCard map[string]time.Time
}

// New cria o que falta no banco. O histórico (messages, members) é do pacote store.
func New(ctx context.Context, db *pgxpool.Pool, opts Options) (*Memory, error) {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if _, err := db.Exec(ctx, strings.ReplaceAll(schema, "{dims}", strconv.Itoa(opts.EmbedDims))); err != nil {
		return nil, fmt.Errorf("esquema da memória: %w", err)
	}
	return &Memory{opts: opts, db: db, now: opts.Now, retryCard: map[string]time.Time{}}, nil
}

// Run mantém a memória em dia até o contexto acabar.
func (m *Memory) Run(ctx context.Context) {
	var wg sync.WaitGroup
	wg.Go(func() {
		for ok := true; ok; ok = sleep(ctx, indexInterval) {
			if err := m.Index(ctx); err != nil && ctx.Err() == nil {
				slog.Warn("indexação da memória falhou; tenta de novo", "erro", err)
			}
		}
	})
	wg.Go(func() {
		for ctx.Err() == nil {
			worked, err := m.learnNext(ctx)
			if err != nil && ctx.Err() == nil {
				slog.Warn("aprendizado falhou; tenta de novo", "erro", err)
			}
			if worked {
				continue
			}
			if err := m.refreshCards(ctx); err != nil && ctx.Err() == nil {
				slog.Warn("atualização de cartões falhou; tenta de novo", "erro", err)
			}
			sleep(ctx, learnInterval)
		}
	})
	wg.Wait()
}

func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

//go:embed schema.sql
var schema string

// Index fecha os episódios que terminaram, em todos os canais.
func (m *Memory) Index(ctx context.Context) error {
	rows, _ := m.db.Query(ctx, `SELECT m.channel_id FROM messages m LEFT JOIN channel_progress p ON p.channel_id = m.channel_id
		GROUP BY m.channel_id, p.indexed_seq HAVING max(m.seq) > COALESCE(p.indexed_seq, 0) ORDER BY m.channel_id`)
	unindexed, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, channelID := range unindexed {
		if err := m.closeEpisodes(ctx, channelID); err != nil {
			return fmt.Errorf("canal %s: %w", channelID, err)
		}
	}
	return nil
}

// clean tira o byte nulo, que o Postgres não aceita em texto: uma mensagem dessas travaria a fila.
func clean(s string) string { return strings.ReplaceAll(strings.ToValidUTF8(s, ""), "\x00", "") }

// messages lê o histórico; where vem do código, nunca de fora.
func (m *Memory) messages(ctx context.Context, where string, args ...any) ([]store.Message, error) {
	rows, _ := m.db.Query(ctx, "SELECT "+store.MessageColumns+" FROM messages WHERE "+where, args...)
	return pgx.CollectRows(rows, store.ScanMessage)
}

// searchQuery é uma pergunta já com o embedding; serve para várias buscas.
type searchQuery struct{ text, vector string }

func (m *Memory) embedQuery(ctx context.Context, text string) (searchQuery, error) {
	vectors, err := m.opts.Model.Embed(ctx, m.opts.EmbedModel, llm.ForQuery, []string{text})
	if err != nil {
		return searchQuery{}, err
	}
	return searchQuery{clean(text), vectorLiteral(vectors[0])}, nil
}

func vectorLiteral(v []float32) string {
	out := []byte{'['}
	for i, x := range v {
		if i > 0 {
			out = append(out, ',')
		}
		out = strconv.AppendFloat(out, float64(x), 'g', -1, 32)
	}
	return string(append(out, ']'))
}

// hybrid junta os 20 vizinhos por embedding e os 20 melhores por texto em
// português: cada lista vale 1/(posição+60) e as notas somam (reciprocal rank
// fusion). A nota vem na última coluna. table, columns e where vêm do código;
// cada "?" de where é um item de args.
func (m *Memory) hybrid(ctx context.Context, table, columns string, q searchQuery, where string, args []any, limit int) (pgx.Rows, error) {
	params := []any{q.vector, q.text, limit}
	for _, arg := range args {
		params = append(params, arg)
		where = strings.Replace(where, "?", "$"+strconv.Itoa(len(params)), 1)
	}
	return m.db.Query(ctx, fmt.Sprintf(`
		WITH dense AS (
			SELECT langchain_id, row_number() OVER (ORDER BY embedding <=> $1::vector) - 1 AS pos
			FROM %[1]s WHERE %[2]s ORDER BY pos LIMIT 20
		), lexical AS (
			SELECT langchain_id, row_number() OVER (ORDER BY ts_rank_cd(content_tsv, query) DESC) - 1 AS pos
			FROM %[1]s, plainto_tsquery('pg_catalog.portuguese', $2) query
			WHERE %[2]s AND content_tsv @@ query ORDER BY pos LIMIT 20
		), fused AS (
			SELECT langchain_id, sum(1.0 / (pos + 60))::float8 AS score
			FROM (SELECT * FROM dense UNION ALL SELECT * FROM lexical) u GROUP BY langchain_id
		)
		SELECT %[3]s, f.score FROM fused f JOIN %[1]s t USING (langchain_id) ORDER BY f.score DESC, langchain_id LIMIT $3`,
		table, where, columns), params...)
}
