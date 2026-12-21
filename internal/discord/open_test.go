package discord

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// Da conexão ao gateway até a resposta, com um gateway falso: Hello, Identify, Ready e uma menção.
func TestOpen(t *testing.T) {
	identified := make(chan string, 1)
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := new(websocket.Upgrader).Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		send := func(s string) { conn.WriteMessage(websocket.TextMessage, []byte(s)) }
		send(`{"op":10,"d":{"heartbeat_interval":45000}}`)
		for {
			_, raw, err := conn.ReadMessage()
			if err != nil {
				return
			}
			if strings.Contains(string(raw), `"op":2`) {
				identified <- string(raw)
				send(`{"op":0,"s":1,"t":"READY","d":{"v":9,"session_id":"s","user":{"id":"eu","username":"bot","bot":true},"guilds":[{"id":"g","unavailable":true}]}}`)
				send(`{"op":0,"s":2,"t":"MESSAGE_CREATE","d":{"id":"1","channel_id":"c1","guild_id":"g","content":"<@eu> oi","author":{"id":"ana","username":"ana"},"mentions":[{"id":"eu","username":"bot","bot":true}]}}`)
			}
		}
	}))
	defer gateway.Close()

	f := start(t)
	f.session.State.User = nil // vem no Ready
	f.session.Client.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/gateway") {
			body := `{"url":"` + strings.Replace(gateway.URL, "http", "ws", 1) + `"}`
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
		}
		return f.api.RoundTrip(r)
	})
	if err := f.Open(f.bot); err != nil {
		t.Fatal(err)
	}
	if got := f.settle(true); got[len(got)-1] != "POST /channels/c1/messages oi" {
		t.Errorf("%q", got)
	}
	// Guilds, GuildMessages e MessageContent.
	if raw := <-identified; !strings.Contains(raw, `"intents":33281`) {
		t.Error(raw)
	}
	limited, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	f.Close(limited)
	if limited.Err() != nil {
		t.Error("não terminou a tempo")
	}
}
