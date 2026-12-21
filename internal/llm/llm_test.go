package llm

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

// server responde cada pedido com a próxima resposta da lista e guarda o que chegou.
func server(t *testing.T, replies ...string) (*Client, *[]map[string]any) {
	t.Helper()
	var got []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		body := map[string]any{"_path": r.URL.Path, "_auth": r.Header.Get("Authorization"), "_session": r.Header.Get("x-session-id")}
		if err := json.Unmarshal(raw, &body); err != nil {
			t.Error(err)
		}
		got = append(got, body)
		reply := replies[min(len(got), len(replies))-1]
		if code, rest, ok := strings.Cut(reply, "|"); ok {
			w.WriteHeader(map[string]int{"429": 429, "500": 500, "400": 400}[code])
			reply = rest
		}
		io.WriteString(w, reply)
	}))
	t.Cleanup(srv.Close)
	return &Client{BaseURL: srv.URL, APIKey: "chave", RetryDelay: 1}, &got
}

const okReply = `{"choices":[{"message":{"role":"assistant","content":"oi"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":2,"cost":0.5,"prompt_tokens_details":{"cached_tokens":4}}}`

func TestChat(t *testing.T) {
	ctx := context.Background()
	t.Run("manda mensagens, imagens, tools e raciocínio no formato do OpenRouter", func(t *testing.T) {
		c, got := server(t, okReply)
		reply, err := c.Chat(ctx, Request{
			Model: "m", Effort: "high", SessionID: "canal",
			Messages: []Message{
				{Role: "system", Text: "persona"},
				{Role: "user", Text: "olha", Images: []Image{{MIME: "image/png", Data: []byte("abc")}}},
				{Role: "assistant", ToolCalls: []ToolCall{{ID: "t1", Name: "f", Args: `{"a":1}`}}, Reasoning: json.RawMessage(`[{"x":1}]`)},
				{Role: "tool", ToolCallID: "t1", Text: "saída"},
			},
			Tools: []ToolSpec{{Name: "f", Description: "faz", Schema: map[string]any{"type": "object"}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		if reply.Text != "oi" || reply.Usage != (Usage{Input: 10, Output: 2, Cached: 4, Cost: 0.5}) {
			t.Fatalf("%+v", reply)
		}
		b := (*got)[0]
		if b["_path"] != "/chat/completions" || b["_auth"] != "Bearer chave" || b["_session"] != "canal" {
			t.Fatal(b)
		}
		if !reflect.DeepEqual(b["reasoning"], map[string]any{"effort": "high"}) {
			t.Fatal(b["reasoning"])
		}
		want := `[{"content":"persona","role":"system"},` +
			`{"content":[{"text":"olha","type":"text"},{"image_url":{"url":"data:image/png;base64,YWJj"},"type":"image_url"}],"role":"user"},` +
			`{"content":"","reasoning_details":[{"x":1}],"role":"assistant","tool_calls":[{"function":{"arguments":"{\"a\":1}","name":"f"},"id":"t1","type":"function"}]},` +
			`{"content":"saída","role":"tool","tool_call_id":"t1"}]`
		if msgs, _ := json.Marshal(b["messages"]); string(msgs) != want {
			t.Fatalf("\n%s\n%s", msgs, want)
		}
		if tools, _ := json.Marshal(b["tools"]); string(tools) != `[{"function":{"description":"faz","name":"f","parameters":{"type":"object"}},"type":"function"}]` {
			t.Fatal(string(tools))
		}
	})
	t.Run("lê pedidos de tool e o raciocínio para devolver na próxima rodada", func(t *testing.T) {
		c, _ := server(t, `{"choices":[{"message":{"content":null,"reasoning_details":[{"y":2}],"tool_calls":[{"id":"t9","type":"function","function":{"name":"g","arguments":"{}"}}]}}]}`)
		reply, err := c.Chat(ctx, Request{Model: "m"})
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(reply.ToolCalls, []ToolCall{{ID: "t9", Name: "g", Args: "{}"}}) || string(reply.Reasoning) != `[{"y":2}]` || reply.Role != "assistant" {
			t.Fatalf("%+v", reply)
		}
	})
	t.Run("limite e erro do servidor são tentados de novo", func(t *testing.T) {
		c, got := server(t, `429|{"error":{"message":"calma"}}`, `500|x`, okReply)
		if _, err := c.Chat(ctx, Request{Model: "m"}); err != nil || len(*got) != 3 {
			t.Fatal(err, len(*got))
		}
	})
	t.Run("pedido inválido falha na hora com a mensagem do provedor", func(t *testing.T) {
		c, got := server(t, `400|{"error":{"message":"modelo não existe"}}`)
		_, err := c.Chat(ctx, Request{Model: "m"})
		if err == nil || !strings.Contains(err.Error(), "modelo não existe") || len(*got) != 1 {
			t.Fatal(err, len(*got))
		}
	})
	t.Run("erro que vem com HTTP 200 também é erro", func(t *testing.T) {
		for _, body := range []string{`{"error":{"message":"caiu"}}`, `{"choices":[{"error":{"message":"caiu"},"message":{"content":""}}]}`} {
			c, _ := server(t, body)
			if _, err := c.Chat(ctx, Request{Model: "m"}); err == nil || !strings.Contains(err.Error(), "caiu") {
				t.Fatal(err)
			}
		}
	})
	t.Run("sem escolha na resposta é erro", func(t *testing.T) {
		c, _ := server(t, `{"choices":[]}`)
		if _, err := c.Chat(ctx, Request{Model: "m"}); err == nil {
			t.Fatal("queria erro")
		}
	})
	t.Run("sem chave avisa qual variável falta", func(t *testing.T) {
		if _, err := (&Client{}).Chat(ctx, Request{}); err == nil || !strings.Contains(err.Error(), "OPENROUTER_API_KEY") {
			t.Fatal(err)
		}
	})
}

func TestChatJSON(t *testing.T) {
	c, got := server(t, `{"choices":[{"message":{"content":"{\"n\":7}"}}]}`)
	var out struct{ N int }
	schema := map[string]any{"type": "object"}
	if err := c.ChatJSON(context.Background(), "m", "sistema", "texto", "saida", schema, &out); err != nil || out.N != 7 {
		t.Fatal(err, out)
	}
	format, _ := json.Marshal((*got)[0]["response_format"])
	if string(format) != `{"json_schema":{"name":"saida","schema":{"type":"object"},"strict":true},"type":"json_schema"}` {
		t.Fatal(string(format))
	}
	if temp, ok := (*got)[0]["temperature"]; !ok || temp != 0.0 {
		t.Fatal("saída estruturada usa temperatura zero", temp)
	}
}

func TestEmbed(t *testing.T) {
	c, got := server(t, `{"data":[{"index":1,"embedding":[3,4]},{"index":0,"embedding":[1,2]}]}`)
	out, err := c.Embed(context.Background(), "emb", ForDocument, []string{"a", "b"})
	if err != nil || !reflect.DeepEqual(out, [][]float32{{1, 2}, {3, 4}}) {
		t.Fatal(err, out)
	}
	if (*got)[0]["input_type"] != "search_document" || (*got)[0]["_path"] != "/embeddings" {
		t.Fatal((*got)[0])
	}
	if _, err := c.Embed(context.Background(), "emb", ForQuery, []string{"a", "b", "c"}); err == nil {
		t.Fatal("vetor faltando é erro")
	}
}

func TestEmbedBatches(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		var in struct{ Input []string }
		json.NewDecoder(r.Body).Decode(&in)
		data := []map[string]any{}
		for i := range in.Input {
			data = append(data, map[string]any{"index": i, "embedding": []int{calls}})
		}
		json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, APIKey: "k"}
	out, err := c.Embed(context.Background(), "m", ForDocument, make([]string, 40))
	if err != nil || calls != 2 || len(out) != 40 || out[39][0] != 2 {
		t.Fatal(err, calls, len(out))
	}
}

func TestImage(t *testing.T) {
	png := base64.StdEncoding.EncodeToString([]byte("png"))
	c, got := server(t, `{"data":[{"b64_json":"`+png+`","media_type":"image/webp"}]}`)
	img, err := c.Image(context.Background(), "modelo-img", "um gato")
	if err != nil || string(img.Data) != "png" || img.MIME != "image/webp" {
		t.Fatal(err, img)
	}
	if b := (*got)[0]; b["_path"] != "/images" || b["prompt"] != "um gato" || b["model"] != "modelo-img" {
		t.Fatal(b)
	}
	c, _ = server(t, `{"data":[]}`)
	if _, err := c.Image(context.Background(), "m", "x"); err == nil || !strings.Contains(err.Error(), "sem imagem") {
		t.Fatal(err)
	}
}
