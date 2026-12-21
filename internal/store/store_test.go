package store

import (
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/felipebrgs1/bot-discord/internal/pgtest"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := New(t.Context(), pgtest.New(t))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func add(t *testing.T, s *Store, m Message) {
	t.Helper()
	if m.ChannelID == "" {
		m.ChannelID = "c1"
	}
	if err := s.Append(m); err != nil {
		t.Fatal(err)
	}
}

func bodies(ms []Message) []string {
	out := []string{}
	for _, m := range ms {
		out = append(out, m.Body)
	}
	return out
}

func TestNewTwiceKeepsData(t *testing.T) {
	s := open(t)
	add(t, s, Message{MessageID: "1", Body: "oi"})
	again, err := New(t.Context(), s.db)
	if err != nil {
		t.Fatal(err)
	}
	add(t, again, Message{MessageID: "2", Body: "tchau"})
	if got, _ := again.Latest("c1", 5); !reflect.DeepEqual(bodies(got), []string{"oi", "tchau"}) || got[1].Seq != 2 {
		t.Fatalf("%+v", got)
	}
}

func TestMessages(t *testing.T) {
	t.Run("message_id repetido não duplica", func(t *testing.T) {
		s := open(t)
		add(t, s, Message{MessageID: "1", Body: "a"})
		add(t, s, Message{MessageID: "1", Body: "b"})
		got, _ := s.Latest("c1", 10)
		if !reflect.DeepEqual(bodies(got), []string{"a"}) {
			t.Fatal(bodies(got))
		}
	})
	t.Run("corpo gigante é cortado", func(t *testing.T) {
		s := open(t)
		add(t, s, Message{MessageID: "1", Body: strings.Repeat("á", MaxStoredBody+10)})
		got, _ := s.Latest("c1", 1)
		if n := len([]rune(got[0].Body)); n != MaxStoredBody {
			t.Fatal(n)
		}
	})
	t.Run("latest traz as últimas em ordem de chegada, só do canal", func(t *testing.T) {
		s := open(t)
		for i := range 4 {
			add(t, s, Message{MessageID: strconv.Itoa(i), Body: strconv.Itoa(i)})
		}
		add(t, s, Message{ChannelID: "c2", MessageID: "x", Body: "outro"})
		got, _ := s.Latest("c1", 2)
		if !reflect.DeepEqual(bodies(got), []string{"2", "3"}) {
			t.Fatal(bodies(got))
		}
	})
	t.Run("guarda data, autor, resposta e se é bot", func(t *testing.T) {
		s := open(t)
		at := time.Date(2026, 3, 4, 5, 6, 7, 89e6, time.UTC)
		add(t, s, Message{MessageID: "1", AuthorID: "9", AuthorName: "Ana", Body: "a", ReplyTo: "0", FromBot: true, CreatedAt: at})
		got, _ := s.Latest("c1", 1)
		want := Message{Seq: 1, ChannelID: "c1", MessageID: "1", AuthorID: "9", AuthorName: "Ana", Body: "a", ReplyTo: "0", FromBot: true, CreatedAt: at}
		if got[0] != want {
			t.Fatalf("%+v", got[0])
		}
	})
	t.Run("byte nulo e UTF-8 quebrado não impedem de gravar", func(t *testing.T) {
		s := open(t)
		add(t, s, Message{MessageID: "1", Body: "a\x00b\xff"})
		if got, _ := s.Latest("c1", 1); len(got) != 1 || got[0].Body != "ab" {
			t.Fatalf("%+v", got)
		}
	})
	t.Run("guarda quem falou com todos os nomes", func(t *testing.T) {
		s := open(t)
		now := time.Now()
		add(t, s, Message{MessageID: "1", AuthorID: "9", AuthorName: "Ana", CreatedAt: now})
		add(t, s, Message{MessageID: "2", AuthorID: "9", AuthorName: " Aninha ", CreatedAt: now.Add(time.Second)})
		add(t, s, Message{MessageID: "3", AuthorID: "9", AuthorName: "Velha", CreatedAt: now.Add(-time.Hour)})
		add(t, s, Message{MessageID: "4", AuthorID: "9", AuthorName: "Ana", CreatedAt: now.Add(-time.Hour)})
		add(t, s, Message{MessageID: "5", AuthorID: "b", AuthorName: "Bot", FromBot: true})
		got, err := value[string](s, "SELECT string_agg(author_id || ' ' || display_name || ' ' || names::text, ';') FROM members")
		if err != nil || got != "9 Aninha {Ana,Aninha,Velha}" {
			t.Fatal(got, err)
		}
	})
	t.Run("sem data vale agora", func(t *testing.T) {
		s := open(t)
		add(t, s, Message{MessageID: "1"})
		got, _ := s.Latest("c1", 1)
		if time.Since(got[0].CreatedAt) > time.Minute {
			t.Fatal(got[0].CreatedAt)
		}
	})
}

func TestSearch(t *testing.T) {
	s := open(t)
	old := time.Now().Add(-90 * 24 * time.Hour)
	add(t, s, Message{MessageID: "1", AuthorID: "a", AuthorName: "Ana", Body: "bora jogar"})
	add(t, s, Message{MessageID: "2", AuthorID: "b", AuthorName: "Bruno", Body: "fiquei puto no Valorant"})
	add(t, s, Message{MessageID: "3", AuthorID: "a", AuthorName: "Ana", Body: "kkkk"})
	add(t, s, Message{MessageID: "4", AuthorID: "a", AuthorName: "Valorant", Body: "nada a ver", CreatedAt: old})
	add(t, s, Message{ChannelID: "c2", MessageID: "5", Body: "valorant em outro canal"})

	t.Run("acha por palavra no canal, com o que estava em volta", func(t *testing.T) {
		got, err := s.Search(HistoryQuery{ChannelID: "c1", Text: "lembra do valorant?", Limit: 5})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[0].AuthorName != "Bruno" {
			t.Fatalf("%+v", got)
		}
		if len(got[0].Context) != 3 || got[0].Context[0].Body != "bora jogar" {
			t.Fatalf("%+v", got[0].Context)
		}
	})
	t.Run("sem texto traz as recentes filtradas por autor e período", func(t *testing.T) {
		got, err := s.Search(HistoryQuery{ChannelID: "c1", AuthorID: "a", Days: 30, Limit: 5})
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 2 || got[0].Body != "bora jogar" || got[1].Body != "kkkk" {
			t.Fatalf("%+v", got)
		}
	})
	t.Run("sem acento, por começo de palavra, e a palavra rara vem antes", func(t *testing.T) {
		s := open(t)
		for i, body := range []string{"a AÇÃO começou", "www.youtube.com/watch", "partida de xadrez", "jogo um", "jogo dois", "jogo três"} {
			add(t, s, Message{MessageID: strconv.Itoa(i), Body: body})
		}
		for query, want := range map[string][]string{
			"acao": {"a AÇÃO começou"}, "youtube": {"www.youtube.com/watch"}, "ções": {},
			"jogo de xadrez": {"partida de xadrez", "jogo três", "jogo dois", "jogo um"},
		} {
			hits, err := s.Search(HistoryQuery{ChannelID: "c1", Text: query, Limit: 5})
			got := []string{}
			for _, h := range hits {
				got = append(got, h.Body)
			}
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Errorf("%s: %q %v", query, got, err)
			}
		}
	})
	t.Run("aspas e operadores do FTS não quebram a busca", func(t *testing.T) {
		if _, err := s.Search(HistoryQuery{ChannelID: "c1", Text: `"foo" OR (bar* NEAR`, Limit: 5}); err != nil {
			t.Fatal(err)
		}
	})
}

func TestSettings(t *testing.T) {
	t.Run("banco zerado usa os padrões", func(t *testing.T) {
		got := open(t).Settings()
		if got.Bot.ReplyCooldownMS != 4000 || !got.Nudge.Enabled || got.Nudge.IdleMin != 30 || got.Nudge.TimeZone != "America/Sao_Paulo" {
			t.Fatalf("%+v", got)
		}
	})
	t.Run("chave pontuada vence a seção; valor corrompido é ignorado", func(t *testing.T) {
		s := open(t)
		set := func(k string, v any) {
			if err := s.SetSetting(k, v); err != nil {
				t.Fatal(err)
			}
		}
		set("discord", map[string]any{"guild_id": "g", "channel_ids": []string{"velho"}})
		set("discord.channel_ids", []string{"c1", "c2"})
		set("nudge.idle_min", 45)
		set("nudge.enabled", false)
		set("election.enabled", true)
		if err := s.exec("INSERT INTO config (key, value) VALUES ('nudge.time_zone', '{quebrado')"); err != nil {
			t.Fatal(err)
		}
		got := s.Settings()
		if got.Discord.GuildID != "g" || !reflect.DeepEqual(got.Discord.ChannelIDs, []string{"c1", "c2"}) {
			t.Fatalf("%+v", got.Discord)
		}
		if got.Nudge.IdleMin != 45 || got.Nudge.Enabled || got.Nudge.TimeZone != "America/Sao_Paulo" {
			t.Fatalf("%+v", got.Nudge)
		}
	})
}

func TestSettingsSurviveDatabaseDown(t *testing.T) {
	s := open(t)
	if err := s.SetSetting("discord.channel_ids", []string{"c1"}); err != nil {
		t.Fatal(err)
	}
	s.Settings()
	s.db.Close()
	if got := s.Settings(); !reflect.DeepEqual(got.Discord.ChannelIDs, []string{"c1"}) {
		t.Fatalf("a última configuração lida continua valendo: %+v", got.Discord)
	}
}

func TestSouls(t *testing.T) {
	s := open(t)
	if got := s.ChannelSoul("c1"); got != DefaultSoul {
		t.Fatal(got)
	}
	if err := s.SetChannelSoul("c1", "pirata"); err == nil {
		t.Fatal("soul desconhecida devia falhar")
	}
	if err := s.exec("INSERT INTO souls (name, body) VALUES ('pirata', 'arr')"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetChannelSoul("c1", "pirata"); err != nil {
		t.Fatal(err)
	}
	if s.SoulBody("c1") != "arr" || s.SoulBody("c2") != "" {
		t.Fatal("o corpo segue a escolha do canal")
	}
	if got := s.Souls(); !reflect.DeepEqual(got, []string{DefaultSoul, "pirata"}) {
		t.Fatal(got)
	}
}

func TestBlocks(t *testing.T) {
	s := open(t)
	ref := BlockRef{Scope: "user", OwnerID: "9"}
	if got, err := s.Block(ref); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	for _, entries := range [][]string{{"a"}, {"a", "b"}} {
		if err := s.SaveBlock(ref, entries, "teste"); err != nil {
			t.Fatal(err)
		}
	}
	if got, _ := s.Block(ref); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatal(got)
	}
	if got, _ := s.Block(BlockRef{Scope: "group", OwnerID: "9"}); len(got) != 0 {
		t.Fatal("escopos não se misturam")
	}
	versions, err := value[int](s, "SELECT count(*) FROM memory_block_versions")
	if err != nil || versions != 2 {
		t.Fatal("cada escrita guarda uma versão", versions, err)
	}
}

func TestSpendImage(t *testing.T) {
	s := open(t)
	spend := func(author, day string) bool {
		t.Helper()
		ok, err := s.SpendImage(author, day, 3)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	t.Run("pedidos ao mesmo tempo não passam do limite", func(t *testing.T) {
		var spent atomic.Int32
		var all sync.WaitGroup
		for range 10 {
			all.Go(func() {
				if ok, err := s.SpendImage("ana", "2026-12-21", 3); ok && err == nil {
					spent.Add(1)
				}
			})
		}
		all.Wait()
		if spent.Load() != 3 {
			t.Error(spent.Load())
		}
	})
	if !spend("bia", "2026-12-21") || !spend("ana", "2026-12-22") {
		t.Error("cada pessoa e cada dia têm a sua conta")
	}
	if err := s.RefundImage("ana", "2026-12-21"); err != nil {
		t.Fatal(err)
	}
	if !spend("ana", "2026-12-21") || spend("ana", "2026-12-21") {
		t.Error("a devolução libera um crédito, e só um")
	}
}
