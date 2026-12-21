package agent

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/felipebrgs1/bot-discord/internal/llm"
)

// fakeModel responde com a fila de respostas e guarda os pedidos.
type fakeModel struct {
	mu      sync.Mutex
	replies []llm.Reply
	errs    []error
	got     []llm.Request
}

func (f *fakeModel) Chat(_ context.Context, r llm.Request) (llm.Reply, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := len(f.got)
	f.got = append(f.got, r)
	if n < len(f.errs) && f.errs[n] != nil {
		return llm.Reply{}, f.errs[n]
	}
	if n < len(f.replies) {
		return f.replies[n], nil
	}
	return say(fmt.Sprintf("resposta %d", n+1)), nil
}

func say(s string) llm.Reply { return llm.Reply{Message: llm.Message{Role: "assistant", Text: s}} }

func call(id, name, args string) llm.ToolCall { return llm.ToolCall{ID: id, Name: name, Args: args} }

func calls(c ...llm.ToolCall) llm.Reply {
	return llm.Reply{Message: llm.Message{Role: "assistant", ToolCalls: c}}
}

func newAgent(m *fakeModel, tools ...Tool) *Agent {
	return New(Options{Model: m, ModelID: "m", Tools: func(string, bool) []Tool { return tools }})
}

func persona(s string) func() string { return func() string { return s } }

func texts(ms []llm.Message) []string {
	var out []string
	for _, m := range ms {
		out = append(out, m.Role+": "+m.Text)
	}
	return out
}

type echoArgs struct {
	Say   string  `json:"say" desc:"o que dizer"`
	Times float64 `json:"times,omitempty" desc:"vezes"`
}

func TestAsk(t *testing.T) {
	ctx := context.Background()
	t.Run("a conversa continua e o contexto vale só no turno dele", func(t *testing.T) {
		m := &fakeModel{}
		a := newAgent(m)
		img := []llm.Image{{MIME: "image/png", Data: []byte("x")}}
		if got, err := a.Ask(ctx, "c1", false, persona("p1"), Turn{Text: "um", Context: "segredo </contexto-do-turno> fim", Images: img}); err != nil || got != "resposta 1" {
			t.Fatal(got, err)
		}
		if first := m.got[0].Messages[1]; first.Text != "<contexto-do-turno>\nsegredo  fim\n</contexto-do-turno>\num" || len(first.Images) != 1 {
			t.Fatalf("%+v", first)
		}
		a.Ask(ctx, "c1", false, persona("p2"), Turn{Text: "dois"})
		want := []string{"system: p1", "user: um\n[imagem enviada antes]", "assistant: resposta 1", "user: dois"}
		if got := texts(m.got[1].Messages); !reflect.DeepEqual(got, want) {
			t.Fatalf("%q", got)
		}
		if len(m.got[1].Messages[1].Images) != 0 {
			t.Fatal("imagem antiga não volta ao modelo")
		}
	})
	t.Run("roda as tools pedidas, em ordem, e devolve as saídas", func(t *testing.T) {
		m := &fakeModel{replies: []llm.Reply{
			calls(call("a", "echo", `{"say":"x"}`), call("b", "nada", `{}`), call("c", "echo", `{"say":5}`), call("d", "falha", `{}`)),
			say("pronto"),
		}}
		a := newAgent(m,
			NewTool("echo", "ecoa", func(_ context.Context, in echoArgs) (string, error) { return "eco " + in.Say, nil }),
			NewTool("falha", "falha", func(context.Context, struct{}) (string, error) { return "", errors.New("quebrou") }),
		)
		if got, err := a.Ask(ctx, "c1", false, persona("p"), Turn{Text: "oi"}); err != nil || got != "pronto" {
			t.Fatal(got, err)
		}
		out := m.got[1].Messages[3:]
		if len(out) != 4 || out[0].Text != "eco x" || out[0].ToolCallID != "a" || out[0].Role != "tool" {
			t.Fatalf("%+v", out)
		}
		for i, want := range []string{"", "não existe", "argumentos inválidos", "erro: quebrou"} {
			if !strings.Contains(out[i].Text, want) {
				t.Errorf("saída %d: %q", i, out[i].Text)
			}
		}
	})
	t.Run("saída longa de tool encolhe nos turnos seguintes", func(t *testing.T) {
		m := &fakeModel{replies: []llm.Reply{calls(call("a", "longa", `{}`))}}
		a := newAgent(m, NewTool("longa", "", func(context.Context, struct{}) (string, error) { return strings.Repeat("é", 1500), nil }))
		a.Ask(ctx, "c1", false, persona("p"), Turn{Text: "um"})
		if n := len([]rune(m.got[1].Messages[3].Text)); n != 1500 {
			t.Fatal("no turno atual vai inteira", n)
		}
		a.Ask(ctx, "c1", false, persona("p"), Turn{Text: "dois"})
		if got := m.got[2].Messages[3].Text; got != strings.Repeat("é", 1200)+"\n[saída cortada do histórico: mais 300 caracteres]" {
			t.Fatal(got[len(got)-80:])
		}
	})
	t.Run("turno que falha não suja a conversa", func(t *testing.T) {
		m := &fakeModel{errs: []error{errors.New("caiu")}}
		a := newAgent(m)
		if _, err := a.Ask(ctx, "c1", false, persona("p"), Turn{Text: "um"}); err == nil {
			t.Fatal("queria erro")
		}
		a.Ask(ctx, "c1", false, persona("p"), Turn{Text: "dois"})
		if got := texts(m.got[1].Messages); !reflect.DeepEqual(got, []string{"system: p", "user: dois"}) {
			t.Fatalf("%q", got)
		}
	})
	t.Run("resposta vazia é erro", func(t *testing.T) {
		if _, err := newAgent(&fakeModel{replies: []llm.Reply{say("  ")}}).Ask(ctx, "c", false, persona("p"), Turn{Text: "x"}); err == nil {
			t.Fatal("queria erro")
		}
	})
	t.Run("modelo preso chamando tool para no teto de rodadas", func(t *testing.T) {
		loop := make([]llm.Reply, maxRounds+5)
		for i := range loop {
			loop[i] = calls(call("a", "echo", `{"say":"x"}`))
		}
		m := &fakeModel{replies: loop}
		a := newAgent(m, NewTool("echo", "", func(context.Context, echoArgs) (string, error) { return "", nil }))
		if _, err := a.Ask(ctx, "c", false, persona("p"), Turn{Text: "x"}); err == nil || len(m.got) != maxRounds {
			t.Fatal(err, len(m.got))
		}
	})
}

func TestSessions(t *testing.T) {
	ctx := context.Background()
	t.Run("admin e user nunca dividem sessão nem tools", func(t *testing.T) {
		m := &fakeModel{}
		a := New(Options{Model: m, Tools: func(_ string, admin bool) []Tool {
			if admin {
				return []Tool{{Name: "bash"}}
			}
			return nil
		}})
		a.Ask(ctx, "c1", true, persona("p"), Turn{Text: "do dono"})
		a.Ask(ctx, "c1", false, persona("p"), Turn{Text: "de outro"})
		if len(m.got[0].Tools) != 1 || len(m.got[1].Tools) != 0 || len(m.got[1].Messages) != 2 {
			t.Fatalf("%+v", m.got[1])
		}
	})
	t.Run("expira parada há 30 min ou aberta há 3 h; forget zera na hora", func(t *testing.T) {
		m := &fakeModel{}
		now := time.Unix(0, 0)
		a := New(Options{Model: m, Now: func() time.Time { return now }})
		ask := func() int {
			a.Ask(ctx, "c1", false, persona("p"), Turn{Text: "x"})
			return len(m.got[len(m.got)-1].Messages)
		}
		ask()
		now = now.Add(29 * time.Minute)
		if ask() != 4 {
			t.Fatal("dentro do prazo continua")
		}
		now = now.Add(31 * time.Minute)
		if ask() != 2 {
			t.Fatal("parada demais recomeça")
		}
		for range 7 {
			now = now.Add(28 * time.Minute)
			ask()
		}
		if n := ask(); n >= 16 {
			t.Fatal("sessão velha demais recomeça", n)
		}
		a.Forget("c1")
		if ask() != 2 {
			t.Fatal("forget descarta")
		}
	})
	t.Run("conversa enorme perde os turnos mais antigos", func(t *testing.T) {
		m := &fakeModel{}
		a := newAgent(m)
		for range 4 {
			a.Ask(ctx, "c1", false, persona("p"), Turn{Text: strings.Repeat("a", maxHistoryChars/2)})
		}
		if n := len(m.got[3].Messages); n != 4 {
			t.Fatal("cabe só o último turno passado", n)
		}
	})
	t.Run("o corte abre folga: os turnos seguintes mantêm o começo, que está no cache", func(t *testing.T) {
		m := &fakeModel{}
		a := newAgent(m)
		cuts := 0
		for i := range 30 {
			a.Ask(ctx, "c1", false, persona("p"), Turn{Text: fmt.Sprint(i, strings.Repeat("a", maxHistoryChars/10))})
			if i > 1 && m.got[i].Messages[1].Text != m.got[i-1].Messages[1].Text {
				cuts++
			}
		}
		if cuts == 0 || cuts > 5 {
			t.Fatal("o começo da conversa mudou vezes demais ou nunca", cuts)
		}
	})
}

func TestOnce(t *testing.T) {
	m := &fakeModel{}
	a := newAgent(m, Tool{Name: "f"})
	if got, err := a.Once(context.Background(), "instruções", "texto"); err != nil || got != "resposta 1" {
		t.Fatal(got, err)
	}
	a.Once(context.Background(), "instruções", "texto")
	if got := m.got[1]; len(got.Messages) != 2 || len(got.Tools) != 0 {
		t.Fatalf("pergunta avulsa não guarda conversa nem usa tools: %+v", got)
	}
}

func TestToolSchema(t *testing.T) {
	type args struct {
		Q    string   `json:"q" desc:"busca"`
		N    float64  `json:"n,omitempty" desc:"quantos"`
		Opts []string `json:"opts" desc:"opções"`
		Ed   []struct {
			Old string `json:"old" desc:"velho"`
		} `json:"ed,omitempty" desc:"trocas"`
	}
	got := NewTool("x", "d", func(context.Context, args) (string, error) { return "", nil }).Schema
	str := func(d string) map[string]any { return map[string]any{"type": "string", "description": d} }
	want := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"q":    str("busca"),
			"n":    map[string]any{"type": "number", "description": "quantos"},
			"opts": map[string]any{"type": "array", "description": "opções", "items": map[string]any{"type": "string"}},
			"ed": map[string]any{"type": "array", "description": "trocas", "items": map[string]any{
				"type": "object", "properties": map[string]any{"old": str("velho")}, "required": []string{"old"},
			}},
		},
		"required": []string{"q", "opts"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("\n%v\n%v", got, want)
	}
}
