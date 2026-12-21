package bot

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/felipebrgs1/bot-discord/internal/llm"
	"github.com/felipebrgs1/bot-discord/internal/web"
)

func TestNews(t *testing.T) {
	var queries []string
	found := `{"data":{"news":[{"title":"GTA VII anunciado","url":"http://a/1","snippet":"saiu","date":"2 hours ago"},{"title":"Outra","url":"http://b/2"}]}}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Query string }
		json.NewDecoder(r.Body).Decode(&body)
		queries = append(queries, body.Query)
		io.WriteString(w, found)
	}))
	defer server.Close()
	written := "bom dia\n- GTA VII vem aí [1]\n- inventada [7]"
	m := &fakeModel{chat: func(int, llm.Request) (llm.Reply, error) { return say(written), nil }}
	var said []string
	var broken error
	b := newBot(t, m, func(d *Deps) {
		d.Search = &web.Search{FirecrawlKey: "k", FirecrawlURL: server.URL}
		d.News = News{Hour: 9, TimeZone: "America/Sao_Paulo", Queries: []string{"jogos", "games"}}
		d.Say = func(channelID, text string) error {
			if broken != nil {
				return broken
			}
			said = append(said, channelID+": "+text)
			return nil
		}
	})
	at := func(day, clock string) time.Time {
		when, err := time.Parse(time.RFC3339, day+"T"+clock+":00-03:00")
		if err != nil {
			t.Fatal(err)
		}
		return when.UTC()
	}
	tick := func(day, clock string, want int) {
		t.Helper()
		said = nil
		err := b.newsIfDue(ctx, at(day, clock))
		if len(said) != want {
			t.Fatalf("%s %s: %d mensagens, queria %d (%v)", day, clock, len(said), want, err)
		}
	}

	tick("2026-12-22", "08:59", 0)
	tick("2026-12-22", "09:00", 1)
	if want := "c1: bom dia\n- GTA VII vem aí [link](<http://a/1>)\n- inventada"; said[0] != want {
		t.Errorf("%q", said[0])
	}
	if strings.Join(queries, " ") != "jogos games" {
		t.Error(queries)
	}
	ask := m.got[0].Messages[1].Text
	if !strings.Contains(ask, "[1] GTA VII anunciado") || !strings.Contains(ask, "[2] Outra") || strings.Contains(ask, "\n[3]") || len(m.got[0].Tools) != 0 {
		t.Error("cada notícia entra uma vez, numerada, e sem tools:", ask)
	}
	tick("2026-12-22", "09:01", 0)
	b.newsDay = "" // reinício: quem lembra é o banco
	tick("2026-12-22", "09:30", 0)
	tick("2026-12-23", "11:00", 0) // subiu tarde demais: notícia velha não sai
	tick("2026-12-24", "10:59", 1)

	t.Run("falha tenta de novo depois, no mesmo dia", func(t *testing.T) {
		broken = errors.New("Discord fora")
		tick("2026-12-25", "09:00", 0)
		broken = nil
		tick("2026-12-25", "09:01", 0)
		tick("2026-12-25", "09:10", 1)
	})
	t.Run("sem fonte ou sem notícia não manda nada", func(t *testing.T) {
		written = "confia em mim"
		tick("2026-12-26", "09:00", 0)
		written, found = "nada [1]", `{"data":{}}`
		tick("2026-12-27", "09:00", 0)
	})
}

func TestNewsCommandRunsOnce(t *testing.T) {
	b := newBot(t, &fakeModel{})
	b.newsBusy.Lock()
	if got, handled := b.Command(ctx, "c1", "ana", "!noticias"); !handled || !strings.Contains(got, "já estou") {
		t.Error("dois pedidos ao mesmo tempo gastariam em dobro:", got)
	}
}

func TestResearch(t *testing.T) {
	for said, want := range map[string]string{
		"!pesquisar gta 6": "gta 6", " !pesquisar  {gta 6} ": "gta 6", "!pesquisar": "", "!pesquisar {}": "", "!pesquisarei gta": "", "oi !pesquisar x": "",
	} {
		got := Research(said)
		if (got == "") != (want == "") || !strings.Contains(got, want) {
			t.Errorf("%q: %q", said, got)
		}
	}
}
