// Package pgtest dá a cada teste um banco só dele no Postgres de TEST_DATABASE_URL.
package pgtest

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// New cria o banco e o apaga no fim do teste. Sem TEST_DATABASE_URL o teste é pulado.
func New(t *testing.T) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("sem TEST_DATABASE_URL (use make test)")
	}
	ctx := context.Background()
	exec := func(sql string) {
		t.Helper()
		admin, err := pgx.Connect(ctx, url)
		if err != nil {
			t.Fatal(err)
		}
		defer admin.Close(ctx)
		if _, err := admin.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	name := "test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	exec("CREATE DATABASE " + name)
	config, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.Database = name
	config.MaxConns = 4
	db, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Close()
		exec("DROP DATABASE " + name + " WITH (FORCE)")
	})
	return db
}
