// Package store guarda no Postgres o histórico dos canais, a configuração, as
// souls e os blocos de memória explícita.
package store

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// queryTimeout: banco lento ou fora do ar não segura a conversa.
const queryTimeout = 5 * time.Second

//go:embed schema.sql
var schema string

type Store struct {
	db *pgxpool.Pool

	mu sync.Mutex
	// settings é a última configuração lida: com o banco fora do ar ela continua valendo.
	settings Settings
}

// New cria o que falta no banco.
func New(ctx context.Context, db *pgxpool.Pool) (*Store, error) {
	if _, err := db.Exec(ctx, schema); err != nil {
		return nil, fmt.Errorf("esquema do histórico: %w", err)
	}
	return &Store{db: db, settings: defaultSettings()}, nil
}

func timeout() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), queryTimeout)
}

// value lê um valor só; sem linha, vem o zero do tipo.
func value[T any](s *Store, query string, args ...any) (T, error) {
	ctx, cancel := timeout()
	defer cancel()
	var out T
	err := s.db.QueryRow(ctx, query, args...).Scan(&out)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	return out, err
}

func (s *Store) exec(query string, args ...any) error {
	ctx, cancel := timeout()
	defer cancel()
	_, err := s.db.Exec(ctx, query, args...)
	return err
}

// BlockRef aponta o bloco do grupo (Scope "group", dono = canal) ou de uma
// pessoa (Scope "user", dono = id do Discord).
type BlockRef struct{ Scope, OwnerID string }

func (s *Store) Block(ref BlockRef) ([]string, error) {
	return value[[]string](s, "SELECT entries FROM memory_blocks WHERE scope = $1 AND owner_id = $2", ref.Scope, ref.OwnerID)
}

// SaveBlock troca o bloco e guarda a versão com o motivo.
func (s *Store) SaveBlock(ref BlockRef, entries []string, reason string) error {
	if entries == nil {
		entries = []string{}
	}
	return s.exec(`WITH version AS (INSERT INTO memory_block_versions (scope, owner_id, entries, reason) VALUES ($1, $2, $3, $4))
		INSERT INTO memory_blocks (scope, owner_id, entries) VALUES ($1, $2, $3)
		ON CONFLICT (scope, owner_id) DO UPDATE SET entries = EXCLUDED.entries, updated_at = now()`, ref.Scope, ref.OwnerID, entries, reason)
}

// DefaultSoul é a soul do canal que nunca escolheu outra.
const DefaultSoul = "elmatadore"

func (s *Store) Souls() []string {
	names, _ := value[[]string](s, "SELECT array_agg(name ORDER BY name) FROM souls WHERE name <> $1", DefaultSoul)
	return append([]string{DefaultSoul}, names...)
}

func (s *Store) ChannelSoul(channelID string) string {
	name, err := value[string](s, "SELECT soul_name FROM channel_soul WHERE channel_id = $1", channelID)
	if err != nil || name == "" {
		return DefaultSoul
	}
	return name
}

func (s *Store) SetChannelSoul(channelID, name string) error {
	known, err := value[bool](s, "SELECT EXISTS (SELECT 1 FROM souls WHERE name = $1)", name)
	if err != nil {
		return err
	}
	if !known && name != DefaultSoul {
		return fmt.Errorf("soul desconhecida: %s", name)
	}
	return s.exec("INSERT INTO channel_soul (channel_id, soul_name) VALUES ($1, $2) ON CONFLICT (channel_id) DO UPDATE SET soul_name = EXCLUDED.soul_name", channelID, name)
}

// SoulBody é o complemento da personalidade no canal; vazio se não há.
func (s *Store) SoulBody(channelID string) string {
	body, _ := value[string](s, "SELECT body FROM souls WHERE name = $1", s.ChannelSoul(channelID))
	return body
}

// SpendImage gasta um crédito de imagem da pessoa no dia (AAAA-MM-DD); false se ela
// já usou todos. Conta e gasta num comando só: dois pedidos juntos não passam do limite.
func (s *Store) SpendImage(authorID, day string, limit int) (bool, error) {
	return value[bool](s, `INSERT INTO image_usage AS u (author_id, day, used) VALUES ($1, $2, 1)
		ON CONFLICT (author_id, day) DO UPDATE SET used = u.used + 1 WHERE u.used < $3 RETURNING TRUE`, authorID, day, limit)
}

// RefundImage devolve um crédito gasto no dia.
func (s *Store) RefundImage(authorID, day string) error {
	return s.exec("UPDATE image_usage SET used = used - 1 WHERE author_id = $1 AND day = $2 AND used > 0", authorID, day)
}
