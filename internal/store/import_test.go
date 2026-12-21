package store

import (
	"database/sql"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// oldBot cria um bot.db como o da versão antiga.
func oldBot(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "bot.db")
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() }) // aberto até o fim: os dados ainda estão no WAL, como num desligamento brusco
	schema, err := os.ReadFile("testdata/sqlite.sql")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(string(schema) + `
		INSERT INTO messages (rowid, channel_id, author_id, author_name, message_id, body, reply_to, created_at, from_bot) VALUES
			(3, 'c1', '9', 'Ana', 'm3', 'oi', NULL, '2026-03-04T05:06:07.089Z', 0),
			(7, 'c1', 'b', 'Bot', 'm7', 'diga', 'm3', '2026-03-04T05:06:08.000Z', 1);
		INSERT INTO config (key, value) VALUES ('discord.channel_ids', '["c1"]');
		INSERT INTO souls (name, body) VALUES ('pirata', 'arr');
		INSERT INTO channel_soul VALUES ('c1', 'pirata');
		INSERT INTO memory_blocks (scope, owner_id, entries) VALUES ('group', 'c1', '["um, dois","\"três\""]'), ('user', '9', '[]');
		INSERT INTO memory_block_versions (scope, owner_id, entries, reason, created_at) VALUES ('group', 'c1', '["um"]', 'tool: add', '2026-01-02T03:04:05.000Z');`); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestImportSQLite(t *testing.T) {
	s, path := open(t), oldBot(t)
	before, _ := os.ReadFile(path)
	// O serviço de memória já tinha copiado uma das mensagens, sem o reply_to.
	if err := s.exec("INSERT INTO messages (seq, channel_id, author_id, author_name, message_id, body, created_at, from_bot) VALUES (7, 'c1', 'b', 'Bot', 'm7', 'diga', '2026-03-04T05:06:08Z', true)"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []bool{true, false} {
		if imported, err := s.ImportSQLite(t.Context(), path); err != nil || imported != want {
			t.Fatal(imported, err)
		}
	}
	got, err := s.Latest("c1", 10)
	want := []Message{
		{Seq: 3, ChannelID: "c1", AuthorID: "9", AuthorName: "Ana", MessageID: "m3", Body: "oi", CreatedAt: time.Date(2026, 3, 4, 5, 6, 7, 89e6, time.UTC)},
		{Seq: 7, ChannelID: "c1", AuthorID: "b", AuthorName: "Bot", MessageID: "m7", Body: "diga", ReplyTo: "m3", FromBot: true, CreatedAt: time.Date(2026, 3, 4, 5, 6, 8, 0, time.UTC)},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%+v %v", got, err)
	}
	if ids := s.Settings().Discord.ChannelIDs; !reflect.DeepEqual(ids, []string{"c1"}) {
		t.Error(ids)
	}
	if s.SoulBody("c1") != "arr" {
		t.Error("soul do canal")
	}
	if block, _ := s.Block(BlockRef{"group", "c1"}); !reflect.DeepEqual(block, []string{"um, dois", `"três"`}) {
		t.Errorf("%q", block)
	}
	if n, _ := value[int](s, "SELECT count(*) FROM memory_block_versions WHERE entries = '{um}' AND reason = 'tool: add' AND created_at = '2026-01-02T03:04:05Z'"); n != 1 {
		t.Error("versão do bloco")
	}
	add(t, s, Message{MessageID: "nova"})
	if got, _ := s.Latest("c1", 1); got[0].Seq != 8 {
		t.Error("a numeração continua da antiga", got[0].Seq)
	}
	if after, _ := os.ReadFile(path); !reflect.DeepEqual(before, after) {
		t.Error("o arquivo antigo não pode mudar")
	}
}

func TestImportSQLiteFailureChangesNothing(t *testing.T) {
	s := open(t)
	if _, err := s.ImportSQLite(t.Context(), filepath.Join(t.TempDir(), "nada.db")); err == nil {
		t.Error("sem o arquivo é erro, para o bot não subir vazio")
	}
	// Mesma mensagem com outro número: os episódios apontariam para o lugar errado.
	if err := s.exec("INSERT INTO messages (seq, channel_id, author_id, author_name, message_id, body, created_at) VALUES (99, 'c1', '9', 'Ana', 'm3', 'oi', now())"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ImportSQLite(t.Context(), oldBot(t)); err == nil || !strings.Contains(err.Error(), "não bate") {
		t.Error(err)
	}
	if n, _ := value[int](s, "SELECT (SELECT count(*) FROM messages) + (SELECT count(*) FROM config) + (SELECT count(*) FROM souls)"); n != 1 {
		t.Error("sobrou coisa pela metade", n)
	}
}
