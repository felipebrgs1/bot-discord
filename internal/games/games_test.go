package games

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/felipebrgs1/bot-discord/internal/web"
)

var ctx = context.Background()

const resultPage = `<img src="http://img/1.jpg" alt="The Sims 4 &#8211; X"><img alt="sem src">
<h2 class="x"><a href="http://s/1" rel="b"><b>The Sims 4</b> &#8211; X</a></h2>
<h2><a href="http://s/2">Dois</a></h2><h2><a href="">Vazio</a></h2><h2><a href="http://s/3">Três</a></h2><h2><a href="http://s/4">Quatro</a></h2>`

func catalog(t *testing.T) *Catalog {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/storesearch/":
			io.WriteString(w, `{"items":[{"name":"The Sims™ 4"}]}`)
		case r.URL.Path == "/post":
			io.WriteString(w, `<a href="magnet:?xt=urn:btih:abc&amp;dn=x">m</a>`)
		case strings.Contains(r.URL.RawQuery, "s=The+Sims+4&"):
			io.WriteString(w, resultPage)
		default:
			io.WriteString(w, "<p>nada</p>")
		}
	}))
	t.Cleanup(srv.Close)
	return &Catalog{Fetch: web.NewFetcher(true), skidrowURL: srv.URL + "/", steamURL: srv.URL}
}

func TestSearch(t *testing.T) {
	c := catalog(t)
	t.Run("traz o top 3 com a capa casada pelo título", func(t *testing.T) {
		got, err := c.Search(ctx, "  The  Sims 4 ")
		if err != nil {
			t.Fatal(err)
		}
		want := []Hit{{"The Sims 4 – X", "http://s/1", "http://img/1.jpg"}, {"Dois", "http://s/2", ""}, {"Três", "http://s/3", ""}}
		if !reflect.DeepEqual(got.Hits, want) || got.Name != "The Sims 4" || got.CorrectedFrom != "" {
			t.Fatalf("%+v", got)
		}
		if got.Text() != "1. The Sims 4 – X\nhttp://s/1\n2. Dois\nhttp://s/2\n3. Três\nhttp://s/3" {
			t.Fatal(got.Text())
		}
	})
	t.Run("nome grudado é corrigido pela Steam", func(t *testing.T) {
		got, err := c.Search(ctx, "thesims")
		if err != nil || got.CorrectedFrom != "thesims" || got.Name != "The Sims 4" || !strings.HasPrefix(got.Text(), "Nome corrigido: thesims → The Sims 4\n1. ") {
			t.Fatalf("%+v %v", got, err)
		}
	})
	t.Run("sem resultado devolve o link da busca; sem nome é erro", func(t *testing.T) {
		c := catalog(t)
		c.steamURL = "http://127.0.0.1:1"
		got, err := c.Search(ctx, "nada & tal")
		if err != nil || !strings.Contains(got.Text(), "nada encontrado; busca: ") || !strings.Contains(got.Text(), "?s=nada+%26+tal&x=15&y=25") {
			t.Fatal(got.Text(), err)
		}
		if _, err := c.Search(ctx, "  "); err == nil {
			t.Fatal("queria erro")
		}
	})
}

func TestMagnet(t *testing.T) {
	c := catalog(t)
	if got, err := c.Magnet(ctx, c.steamURL+"/post"); err != nil || got != "magnet:?xt=urn:btih:abc&dn=x" {
		t.Fatal(got, err)
	}
	for _, bad := range []string{c.steamURL + "/outra", "xx"} {
		if _, err := c.Magnet(ctx, bad); err == nil {
			t.Error(bad)
		}
	}
}

func TestParseProfile(t *testing.T) {
	for in, want := range map[string]Profile{
		"https://steamcommunity.com/id/felipebrgs1/":                            {Vanity: "felipebrgs1"},
		" https://steamcommunity.com/profiles/76561198086288456/games?tab=all ": {ID: "76561198086288456"},
		"www.steamcommunity.com/id/Ana_1-x/games/?tab=all":                      {Vanity: "Ana_1-x"},
	} {
		if got, ok := ParseProfile(in); !ok || got != want {
			t.Errorf("%s: %+v", in, got)
		}
	}
	for _, bad := range []string{"https://store.steampowered.com/app/730/", "https://steamcommunity.com.evil.test/id/ana", "https://steamcommunity.com/profiles/123", "felipebrgs1", ""} {
		if _, ok := ParseProfile(bad); ok {
			t.Errorf("%q não é perfil", bad)
		}
	}
}

func TestLibrary(t *testing.T) {
	owned := `{"response":{"game_count":2,"games":[{"name":"Hades","playtime_forever":90,"playtime_2weeks":6},{"appid":1}]}}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("key") != "k" {
			w.WriteHeader(403)
		}
		if strings.Contains(r.URL.Path, "ResolveVanityURL") {
			if r.URL.Query().Get("vanityurl") == "ana" {
				io.WriteString(w, `{"response":{"success":1,"steamid":"42"}}`)
			} else {
				io.WriteString(w, `{"response":{"success":42}}`)
			}
			return
		}
		if r.URL.Query().Get("steamid") != "42" {
			t.Error(r.URL.Query())
		}
		io.WriteString(w, owned)
	}))
	defer srv.Close()
	s := &Steam{Key: "k", baseURL: srv.URL}
	got, err := s.Library(ctx, Profile{Vanity: "ana"})
	if err != nil || !reflect.DeepEqual(got, []Game{{"Hades", 90, 6}}) {
		t.Fatal(got, err)
	}
	if _, err := s.Library(ctx, Profile{Vanity: "x"}); err == nil || !strings.Contains(err.Error(), "não achei") {
		t.Fatal(err)
	}
	owned = `{"response":{}}`
	if _, err := s.Library(ctx, Profile{ID: "42"}); err == nil || !strings.Contains(err.Error(), "privada") {
		t.Fatal(err)
	}
	owned = `{"response":{"game_count":0}}`
	if _, err := s.Library(ctx, Profile{ID: "42"}); err == nil || !strings.Contains(err.Error(), "não tem jogos") {
		t.Fatal(err)
	}
	s.Key = "segredo"
	if _, err := s.Library(ctx, Profile{ID: "42"}); err == nil || !strings.Contains(err.Error(), "403") || strings.Contains(err.Error(), "segredo") {
		t.Fatal(err)
	}
	s.baseURL = "http://127.0.0.1:1"
	if _, err := s.Library(ctx, Profile{ID: "42"}); err == nil || strings.Contains(err.Error(), "segredo") {
		t.Fatal("a chave vai na URL e não pode vazar no erro", err)
	}
	if _, err := (&Steam{}).Library(ctx, Profile{ID: "42"}); err == nil || !strings.Contains(err.Error(), "STEAM_API_KEY") {
		t.Fatal(err)
	}
}

func TestBrief(t *testing.T) {
	got := Brief([]Game{{"Hades", 90, 0}, {"Counter-Strike 2", 60_000, 300}, {"Celeste", 0, 0}, {"Factorio", 6030, 45}, {"iRacing", 2, 0}})
	want := `Biblioteca da Steam: 5 jogos.

Mais jogados:
- Counter-Strike 2: 1000 h
- Factorio: 100,5 h
- Hades: 1,5 h
- iRacing: 0,1 h

Jogados nas últimas 2 semanas:
- Counter-Strike 2: 5 h
- Factorio: 0,8 h

Na biblioteca e nunca jogados:
Celeste`
	if got != want {
		t.Fatal(got)
	}
	many := make([]Game, 200)
	for i := range many {
		many[i] = Game{Name: "j", Minutes: 6}
	}
	if got := Brief(many); !strings.Contains(got, "Também na biblioteca (pouco jogados):\nj; ") || !strings.HasSuffix(got, "(e mais 20)") {
		t.Fatal(got[len(got)-60:])
	}
}
