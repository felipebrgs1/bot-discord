package store

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/felipebrgs1/bot-discord/internal/text"
)

// MaxStoredBody é o teto de caracteres guardados de cada mensagem.
const MaxStoredBody = 4000

// Message é uma mensagem do histórico de um canal. Seq é a ordem de chegada.
type Message struct {
	Seq        int64
	ChannelID  string
	AuthorID   string
	AuthorName string
	MessageID  string
	Body       string
	ReplyTo    string
	CreatedAt  time.Time
	FromBot    bool
}

// MessageColumns é a lista que ScanMessage lê, para outros pacotes consultarem messages.
const MessageColumns = "seq, channel_id, author_id, author_name, message_id, body, COALESCE(reply_to, ''), created_at, from_bot"

func ScanMessage(row pgx.CollectableRow) (Message, error) {
	m, err := pgx.RowToStructByPos[Message](row)
	m.CreatedAt = m.CreatedAt.UTC()
	return m, err
}

// insertMessage ignora a mensagem que já existe (mesmo message_id). Junto vai
// quem falou: o nome mais recente e todos os que a pessoa já usou.
const insertMessage = `WITH new AS (
		INSERT INTO messages (seq, channel_id, author_id, author_name, message_id, body, reply_to, created_at, from_bot)
		VALUES (COALESCE(NULLIF($1::bigint, 0), nextval('messages_seq')), $2, $3, $4, $5, $6, NULLIF($7, ''), $8, $9)
		ON CONFLICT (message_id) DO NOTHING RETURNING channel_id, author_id, trim(author_name) AS name, created_at, from_bot
	)
	INSERT INTO members (channel_id, author_id, display_name, names, last_seen)
	SELECT channel_id, author_id, name, ARRAY[name], created_at FROM new WHERE NOT from_bot AND author_id <> '' AND name <> ''
	ON CONFLICT (channel_id, author_id) DO UPDATE SET
		display_name = CASE WHEN EXCLUDED.last_seen >= members.last_seen THEN EXCLUDED.display_name ELSE members.display_name END,
		names = CASE WHEN EXCLUDED.display_name = ANY(members.names) THEN members.names ELSE array_append(members.names, EXCLUDED.display_name) END,
		last_seen = GREATEST(members.last_seen, EXCLUDED.last_seen)`

// insertArgs: Seq zero pega o próximo número.
func insertArgs(m Message) []any {
	return []any{m.Seq, m.ChannelID, m.AuthorID, clean(m.AuthorName), m.MessageID, text.Cut(clean(m.Body), MaxStoredBody), m.ReplyTo, m.CreatedAt, m.FromBot}
}

// clean tira o que o Postgres não aceita em texto: byte nulo e UTF-8 inválido.
func clean(s string) string { return strings.ReplaceAll(strings.ToValidUTF8(s, ""), "\x00", "") }

// Append grava a mensagem; a que já existe (mesmo MessageID) é ignorada.
func (s *Store) Append(m Message) error {
	if m.CreatedAt.IsZero() {
		m.CreatedAt = time.Now()
	}
	return s.exec(insertMessage, insertArgs(m)...)
}

// Latest devolve as últimas mensagens do canal, mais antigas primeiro.
func (s *Store) Latest(channelID string, limit int) ([]Message, error) {
	ctx, cancel := timeout()
	defer cancel()
	out, err := s.messages(ctx, "SELECT "+MessageColumns+" FROM messages WHERE channel_id = $1 ORDER BY seq DESC LIMIT $2", channelID, limit)
	slices.Reverse(out)
	return out, err
}

// HistoryQuery busca no canal por palavra, período e autor; campo zerado não filtra.
type HistoryQuery struct {
	ChannelID, Text, AuthorID string
	Days, Limit               int
}

// HistoryHit é a mensagem achada e as vizinhas dela.
type HistoryHit struct {
	Message
	Context []Message
}

const historyFilter = `channel_id = $1 AND ($2 = '' OR author_id = $2) AND ($3 = 0 OR created_at >= now() - make_interval(days => $3))`

// Search acha mensagens com palavras que comecem com algum termo do texto; termo
// raro pesa mais. Sem termo útil, vêm as mais recentes que passam nos filtros.
func (s *Store) Search(q HistoryQuery) ([]HistoryHit, error) {
	ctx, cancel := timeout()
	defer cancel()
	var found []Message
	var err error
	if terms := text.SearchTerms(q.Text); len(terms) > 0 {
		found, err = s.messages(ctx, `WITH hits AS (
				SELECT message_id, 1.0 / count(*) OVER (PARTITION BY term) AS weight
				FROM unnest($5::text[]) term JOIN messages ON body_tsv @@ to_tsquery('pg_catalog.simple', term || ':*')
				WHERE `+historyFilter+`
			), ranked AS (SELECT message_id, sum(weight) AS score FROM hits GROUP BY message_id)
			SELECT `+MessageColumns+` FROM ranked JOIN messages USING (message_id) ORDER BY score DESC, seq DESC LIMIT $4`,
			q.ChannelID, q.AuthorID, q.Days, q.Limit, terms)
	} else {
		found, err = s.messages(ctx, "SELECT "+MessageColumns+" FROM messages WHERE "+historyFilter+" ORDER BY seq DESC LIMIT $4", q.ChannelID, q.AuthorID, q.Days, q.Limit)
		slices.Reverse(found)
	}
	if err != nil {
		return nil, err
	}
	hits := make([]HistoryHit, 0, len(found))
	for _, m := range found {
		around, err := s.messages(ctx, "SELECT "+MessageColumns+" FROM messages WHERE channel_id = $1 AND seq BETWEEN $2::bigint - 2 AND $2::bigint + 2 AND seq <> $2 ORDER BY seq", q.ChannelID, m.Seq)
		if err != nil {
			return nil, err
		}
		hits = append(hits, HistoryHit{Message: m, Context: around})
	}
	return hits, nil
}

func (s *Store) messages(ctx context.Context, query string, args ...any) ([]Message, error) {
	rows, _ := s.db.Query(ctx, query, args...)
	return pgx.CollectRows(rows, ScanMessage)
}
