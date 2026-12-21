package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/jackc/pgx/v5"
	_ "modernc.org/sqlite"
)

// importedKey marca em config que o bot.db já veio.
const importedKey = "imported_sqlite"

// ImportSQLite traz o bot.db da versão antiga, uma vez só e numa transação: ou
// vem tudo, ou nada muda. O arquivo só é lido. As mensagens que a memória já
// tinha copiado ficam como estão; o número delas tem de ser o mesmo, porque os
// episódios apontam para ele.
//
// Temporário: apagar este arquivo, o teste e a dependência do SQLite depois da virada.
func (s *Store) ImportSQLite(ctx context.Context, path string) (imported bool, err error) {
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var done bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM config WHERE key = $1)", importedKey).Scan(&done); err != nil || done {
			return err
		}
		if _, err := os.Stat(path); err != nil {
			return err // o driver criaria um banco vazio
		}
		old, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
		if err != nil {
			return err
		}
		defer old.Close()
		if err := importMessages(ctx, tx, old); err != nil {
			return fmt.Errorf("mensagens: %w", err)
		}
		for _, t := range []struct{ from, to string }{
			{"SELECT key, value, updated_at FROM config", "INSERT INTO config (key, value, updated_at) VALUES ($1, $2, $3)"},
			{"SELECT name, body, updated_at FROM souls", "INSERT INTO souls (name, body, updated_at) VALUES ($1, $2, $3)"},
			{"SELECT channel_id, soul_name FROM channel_soul", "INSERT INTO channel_soul (channel_id, soul_name) VALUES ($1, $2)"},
			{"SELECT scope, owner_id, updated_at, entries FROM memory_blocks", "INSERT INTO memory_blocks (scope, owner_id, updated_at, entries) VALUES ($1, $2, $3, $4)"},
			{"SELECT scope, owner_id, reason, created_at, entries FROM memory_block_versions ORDER BY rowid",
				"INSERT INTO memory_block_versions (scope, owner_id, reason, created_at, entries) VALUES ($1, $2, $3, $4, $5)"},
		} {
			if err := copyRows(ctx, tx, old, t.from, t.to); err != nil {
				return fmt.Errorf("%s: %w", t.from, err)
			}
		}
		_, err = tx.Exec(ctx, "INSERT INTO config (key, value) VALUES ($1, 'true')", importedKey)
		imported = err == nil
		return err
	})
	if err != nil {
		return false, fmt.Errorf("importação de %s: %w", path, err)
	}
	return imported, nil
}

func importMessages(ctx context.Context, tx pgx.Tx, old *sql.DB) error {
	rows, err := old.QueryContext(ctx, `SELECT rowid, channel_id, author_id, author_name, message_id, body, COALESCE(reply_to, ''), created_at, from_bot
		FROM messages ORDER BY rowid`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var batch pgx.Batch
	var ids []string
	var seqs []int64
	for rows.Next() {
		var m Message
		var at string
		if err := rows.Scan(&m.Seq, &m.ChannelID, &m.AuthorID, &m.AuthorName, &m.MessageID, &m.Body, &m.ReplyTo, &at, &m.FromBot); err != nil {
			return err
		}
		if m.CreatedAt, err = time.Parse(time.RFC3339Nano, at); err != nil {
			return err
		}
		batch.Queue(insertMessage, insertArgs(m)...)
		// A cópia da memória não tinha este campo.
		if m.ReplyTo != "" {
			batch.Queue("UPDATE messages SET reply_to = $2 WHERE message_id = $1", m.MessageID, m.ReplyTo)
		}
		ids, seqs = append(ids, m.MessageID), append(seqs, m.Seq)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := tx.SendBatch(ctx, &batch).Close(); err != nil {
		return err
	}
	var same, others int
	if err := tx.QueryRow(ctx, `SELECT count(o.id), count(*) - count(o.id) FROM messages m
		LEFT JOIN unnest($1::text[], $2::bigint[]) AS o(id, seq) ON o.id = m.message_id AND o.seq = m.seq`, ids, seqs).Scan(&same, &others); err != nil {
		return err
	}
	if same != len(ids) || others != 0 {
		return fmt.Errorf("o histórico do Postgres não bate com o do SQLite: %d de %d iguais, %d a mais", same, len(ids), others)
	}
	_, err = tx.Exec(ctx, "SELECT setval('messages_seq', max(seq)) FROM messages HAVING count(*) > 0")
	return err
}

// copyRows leva linhas de texto; a coluna entries é JSON lá e vetor aqui.
func copyRows(ctx context.Context, tx pgx.Tx, old *sql.DB, from, to string) error {
	rows, err := old.QueryContext(ctx, from)
	if err != nil {
		return err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return err
	}
	for rows.Next() {
		values := make([]string, len(columns))
		into, args := make([]any, len(columns)), make([]any, len(columns))
		for i := range values {
			into[i] = &values[i]
		}
		if err := rows.Scan(into...); err != nil {
			return err
		}
		for i, v := range values {
			args[i] = v
			if columns[i] == "entries" {
				var entries []string
				if err := json.Unmarshal([]byte(v), &entries); err != nil {
					return err
				}
				args[i] = entries
			}
		}
		if _, err := tx.Exec(ctx, to, args...); err != nil {
			return err
		}
	}
	return rows.Err()
}
