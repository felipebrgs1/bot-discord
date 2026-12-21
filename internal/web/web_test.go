package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

var ctx = context.Background()

func serve(t *testing.T, h http.HandlerFunc) string {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestGuard(t *testing.T) {
	for ip, public := range map[string]bool{
		"8.8.8.8": true, "2606:4700::1111": true,
		"127.0.0.1": false, "10.42.0.7": false, "172.16.0.1": false, "192.168.0.1": false, "169.254.169.254": false,
		"0.0.0.0": false, "100.100.1.1": false, "::1": false, "fd00::1": false, "fe80::1": false, "::ffff:127.0.0.1": false,
		"64:ff9b::7f00:1": false,
	} {
		if isPublic(netip.MustParseAddr(ip)) != public {
			t.Errorf("%s: público devia ser %v", ip, public)
		}
	}
	t.Run("a conexão para a rede interna é barrada", func(t *testing.T) {
		hit := false
		url := serve(t, func(http.ResponseWriter, *http.Request) { hit = true })
		if _, err := NewFetcher(false).Get(ctx, url, 100); err == nil || !strings.Contains(err.Error(), "interno") || hit {
			t.Fatal(err, hit)
		}
	})
}

func TestGet(t *testing.T) {
	url := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.UserAgent(), "Mozilla") {
			t.Error("sites barram cliente que não parece navegador")
		}
		w.Header().Set("Content-Type", "image/png; charset=x")
		w.WriteHeader(201)
		io.WriteString(w, "0123456789")
	})
	page, err := NewFetcher(true).Get(ctx, url, 4)
	if err != nil || page.Status != 201 || page.ContentType != "image/png" || string(page.Body) != "0123" || !page.Truncated {
		t.Fatalf("%+v %v", page, err)
	}
	if page, _ = NewFetcher(true).Get(ctx, url, 10); page.Truncated {
		t.Fatal("no limite não é corte")
	}
	if _, err := NewFetcher(true).Get(ctx, "file:///etc/passwd", 10); err == nil {
		t.Fatal("só http e https")
	}
}

func TestDownload(t *testing.T) {
	url := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/404" {
			w.WriteHeader(404)
		}
		io.WriteString(w, "0123456789")
	})
	path := filepath.Join(t.TempDir(), "f")
	f := NewFetcher(true)
	if n, err := f.Download(ctx, url, path, 10); err != nil || n != 10 {
		t.Fatal(n, err)
	}
	if _, err := f.Download(ctx, url, path, 9); err == nil {
		t.Fatal("acima do teto é erro")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("download recusado não deixa arquivo")
	}
	if _, err := f.Download(ctx, url+"/404", path, 99); err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatal(err)
	}
}

func TestReadPage(t *testing.T) {
	line := "Uma linha de matéria comprida o bastante para contar como texto."
	url := serve(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			io.WriteString(w, "<html><title>T &amp; U</title><script>var x = 'isto é código e não deve aparecer na leitura';</script>\n<p>"+line+"</p>\n<p>menu</p></html>")
		case "/vazia":
			io.WriteString(w, "<p>oi</p>")
		default:
			w.WriteHeader(500)
		}
	})
	f := NewFetcher(true)
	if got, err := f.ReadPage(ctx, url+"/ok", 0); err != nil || got != "Título: T & U\n\n"+line {
		t.Fatalf("%q %v", got, err)
	}
	if got, _ := f.ReadPage(ctx, url+"/ok", 10); got != "Título: T " {
		t.Fatalf("%q", got)
	}
	for _, bad := range []string{url + "/vazia", url + "/500", "ftp://x", "nada"} {
		if _, err := f.ReadPage(ctx, bad, 0); err == nil {
			t.Errorf("%s: queria erro", bad)
		}
	}
}

func TestSearch(t *testing.T) {
	tavily, firecrawl := `{"results":[]}`, `{}`
	var asked []map[string]any
	url := serve(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		json.NewDecoder(r.Body).Decode(&body)
		body["_auth"] = r.Header.Get("Authorization")
		asked = append(asked, body)
		reply := tavily
		if r.URL.Path == "/v2/search" {
			reply = firecrawl
		}
		if reply == "erro" {
			w.WriteHeader(500)
			return
		}
		io.WriteString(w, reply)
	})
	s := &Search{TavilyKey: "tk", FirecrawlKey: "fk", tavilyURL: url, FirecrawlURL: url}

	t.Run("Tavily traz resposta direta e resultados numerados", func(t *testing.T) {
		tavily = `{"answer":"42","results":[{"title":"A","url":"http://a","content":"trecho","published_date":"ontem"},{"title":"B","url":"http://b"}]}`
		got, err := s.Run(ctx, "pergunta", 2)
		if want := "Resposta direta: 42\n1. A\n   Link: http://a | ontem\n   trecho\n2. B\n   Link: http://b"; err != nil || got != want {
			t.Fatalf("%q %v", got, err)
		}
		if asked[0]["_auth"] != "Bearer tk" || asked[0]["max_results"] != 2.0 {
			t.Fatal(asked[0])
		}
	})
	t.Run("sem resultado ou com erro passa para o Firecrawl", func(t *testing.T) {
		firecrawl = `{"data":{"news":[{"title":"N","url":"http://n","snippet":"s","date":"hoje"}],"web":[{"title":"W","url":"http://w","description":"d"}]}}`
		want := "Notícias:\n1. N\n   Link: http://n | hoje\n   s\nWeb:\n1. W\n   Link: http://w\n   d"
		for _, tavily = range []string{`{"results":[]}`, "erro"} {
			if got, err := s.Run(ctx, "x", 0); err != nil || got != want {
				t.Fatalf("%q %v", got, err)
			}
		}
	})
	t.Run("tudo vazio avisa; tudo com erro é erro", func(t *testing.T) {
		tavily, firecrawl = `{"results":[]}`, `{}`
		if got, err := s.Run(ctx, "x", 0); err != nil || !strings.Contains(got, "sem resultados") {
			t.Fatal(got, err)
		}
		tavily, firecrawl = "erro", "erro"
		if _, err := s.Run(ctx, "x", 0); err == nil {
			t.Fatal("queria erro")
		}
	})
	t.Run("News traz só notícia do último dia, do Firecrawl", func(t *testing.T) {
		firecrawl = `{"data":{"news":[{"title":"N","url":"http://n","snippet":"s","date":"hoje"}]}}`
		got, err := s.News(ctx, "jogos", 10)
		if want := []NewsItem{{Title: "N", URL: "http://n", Excerpt: "s", Date: "hoje"}}; err != nil || !reflect.DeepEqual(got, want) {
			t.Fatal(got, err)
		}
		last := asked[len(asked)-1]
		if last["_auth"] != "Bearer fk" || !strings.Contains(last["tbs"].(string), "qdr:d") || !reflect.DeepEqual(last["sources"], []any{"news"}) {
			t.Fatal(last)
		}
		if _, err := (&Search{TavilyKey: "tk"}).News(ctx, "jogos", 10); err == nil {
			t.Fatal("sem a chave do Firecrawl é erro")
		}
	})
	t.Run("sem chave ou sem pergunta é erro", func(t *testing.T) {
		if _, err := (&Search{}).Run(ctx, "x", 0); err == nil || !strings.Contains(err.Error(), "TAVILY_API_KEY") {
			t.Fatal(err)
		}
		if _, err := s.Run(ctx, "  ", 0); err == nil {
			t.Fatal("queria erro")
		}
	})
}
