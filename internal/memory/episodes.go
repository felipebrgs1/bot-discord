package memory

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/felipebrgs1/bot-discord/internal/llm"
	"github.com/felipebrgs1/bot-discord/internal/store"
	"github.com/felipebrgs1/bot-discord/internal/text"
)

// A unidade de busca é o episódio: um trecho contínuo de conversa que fecha no
// silêncio, ou num teto de tamanho. Mensagem solta ("kkkk", "vdd") não tem
// assunto, e trecho grande demais dilui o embedding.
const (
	episodeGap      = 30 * time.Minute
	episodeMessages = 40
	episodeChars    = 3000
	pendingBatch    = 500
)

type episode struct {
	channelID string
	messages  []store.Message
}

func (e episode) first() store.Message { return e.messages[0] }
func (e episode) last() store.Message  { return e.messages[len(e.messages)-1] }

// key é a identidade estável: reindexar o mesmo trecho troca o episódio, não duplica.
func (e episode) key() string { return fmt.Sprintf("%s:%d", e.channelID, e.first().Seq) }

// participants são os ids de quem falou, sem bots, na ordem em que apareceram.
func (e episode) participants() []string {
	var ids []string
	for _, m := range e.messages {
		if !m.FromBot && !slices.Contains(ids, m.AuthorID) {
			ids = append(ids, m.AuthorID)
		}
	}
	return ids
}

func (e episode) transcript() string {
	var lines []string
	for _, m := range e.messages {
		if line := messageLine(m); line != "" {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}

// worthIndexing: trecho só de bot (cutucão sem resposta) ou sem texto não vira memória.
func (e episode) worthIndexing() bool {
	return slices.ContainsFunc(e.messages, func(m store.Message) bool { return !m.FromBot && messageLine(m) != "" })
}

func messageLine(m store.Message) string {
	if body := text.OneLine(m.Body); body != "" {
		return m.AuthorName + ": " + body
	}
	return ""
}

// segment corta mensagens de um canal, em ordem, nos episódios já fechados; a
// conversa ainda em andamento fica de fora e volta na próxima rodada.
func segment(messages []store.Message, now time.Time) []episode {
	var closed []episode
	start, chars := 0, 0
	for i, m := range messages {
		size := utf8.RuneCountInString(messageLine(m))
		if i > start && (m.CreatedAt.Sub(messages[i-1].CreatedAt) > episodeGap || i-start >= episodeMessages || chars+size > episodeChars) {
			closed = append(closed, episode{m.ChannelID, messages[start:i]})
			start, chars = i, 0
		}
		chars += size
	}
	if n := len(messages); n > 0 && now.Sub(messages[n-1].CreatedAt) > episodeGap {
		closed = append(closed, episode{messages[0].ChannelID, messages[start:]})
	}
	return closed
}

// closeEpisodes indexa os episódios fechados do canal e os põe na fila de aprendizado.
func (m *Memory) closeEpisodes(ctx context.Context, channelID string) error {
	for {
		pending, err := m.messages(ctx, `channel_id = $1 AND seq > COALESCE((SELECT indexed_seq FROM channel_progress WHERE channel_id = $1), 0)
			ORDER BY seq LIMIT $2`, channelID, pendingBatch)
		if err != nil {
			return err
		}
		closed := segment(pending, m.now())
		if len(closed) == 0 {
			return nil
		}
		done := closed[len(closed)-1].last().Seq
		if err := m.saveEpisodes(ctx, channelID, slices.DeleteFunc(closed, func(e episode) bool { return !e.worthIndexing() }), done); err != nil {
			return err
		}
		if len(pending) < pendingBatch {
			return nil
		}
	}
}

var episodeNamespace = uuid.MustParse("6f0c6a54-52c1-4d6e-9d57-2b5d6f3d1c11")

func (m *Memory) saveEpisodes(ctx context.Context, channelID string, episodes []episode, indexedSeq int64) error {
	var transcripts []string
	for _, e := range episodes {
		transcripts = append(transcripts, e.transcript())
	}
	vectors, err := m.opts.Model.Embed(ctx, m.opts.EmbedModel, llm.ForDocument, transcripts)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, m.db, func(tx pgx.Tx) error {
		var batch pgx.Batch
		for i, e := range episodes {
			batch.Queue(`INSERT INTO episodes (langchain_id, content, embedding, content_tsv, channel_id, started_at, ended_at, first_seq, last_seq, participants, langchain_metadata)
				VALUES ($1, $2, $3::vector, to_tsvector('pg_catalog.portuguese', $2), $4, $5, $6, $7, $8, $9, '{}')
				ON CONFLICT (langchain_id) DO UPDATE SET content = EXCLUDED.content, embedding = EXCLUDED.embedding, content_tsv = EXCLUDED.content_tsv,
					started_at = EXCLUDED.started_at, ended_at = EXCLUDED.ended_at, last_seq = EXCLUDED.last_seq, participants = EXCLUDED.participants`,
				uuid.NewSHA1(episodeNamespace, []byte(e.key())).String(), transcripts[i], vectorLiteral(vectors[i]), channelID,
				e.first().CreatedAt.Unix(), e.last().CreatedAt.Unix(), e.first().Seq, e.last().Seq, "|"+strings.Join(e.participants(), "|")+"|")
			batch.Queue(enqueueJob, e.key(), channelID, e.first().Seq, e.last().Seq)
		}
		batch.Queue(`INSERT INTO channel_progress (channel_id, indexed_seq) VALUES ($1, $2)
			ON CONFLICT (channel_id) DO UPDATE SET indexed_seq = GREATEST(channel_progress.indexed_seq, EXCLUDED.indexed_seq)`, channelID, indexedSeq)
		return tx.SendBatch(ctx, &batch).Close()
	})
}

const enqueueJob = `INSERT INTO learning_jobs (episode_key, channel_id, first_seq, last_seq) VALUES ($1, $2, $3, $4) ON CONFLICT (episode_key) DO NOTHING`

// EpisodeQuery busca conversas antigas do canal; campo zerado não filtra.
type EpisodeQuery struct {
	ChannelID, Text string
	// AuthorID: só conversas em que a pessoa falou.
	AuthorID    string
	Days, Limit int
}

// Episode é um trecho de conversa achado.
type Episode struct {
	StartedAt, EndedAt time.Time
	Transcript         string
}

// SearchEpisodes acha conversas por significado e por palavra, mais relevantes primeiro.
func (m *Memory) SearchEpisodes(ctx context.Context, q EpisodeQuery) ([]Episode, error) {
	query, err := m.embedQuery(ctx, q.Text)
	if err != nil {
		return nil, err
	}
	where, args := "channel_id = ?", []any{q.ChannelID}
	if q.Days > 0 {
		where += " AND ended_at >= ?"
		args = append(args, m.now().AddDate(0, 0, -q.Days).Unix())
	}
	if q.AuthorID != "" {
		where += " AND strpos(participants, ?) > 0"
		args = append(args, "|"+q.AuthorID+"|")
	}
	return m.episodes(ctx, query, where, args, q.Limit)
}

func (m *Memory) episodes(ctx context.Context, q searchQuery, where string, args []any, limit int) ([]Episode, error) {
	rows, err := m.hybrid(ctx, "episodes", "t.started_at, t.ended_at, t.content", q, where, args, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Episode, error) {
		var e Episode
		var start, end int64
		var score float64
		err := row.Scan(&start, &end, &e.Transcript, &score)
		e.StartedAt, e.EndedAt = time.Unix(start, 0).UTC(), time.Unix(end, 0).UTC()
		return e, err
	})
}
