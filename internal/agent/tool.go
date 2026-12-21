package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"time"

	"log/slog"

	"github.com/felipebrgs1/bot-discord/internal/llm"
	"github.com/felipebrgs1/bot-discord/internal/text"
)

// Tool é uma função que o modelo pode chamar. O erro vira texto para ele ler.
type Tool struct {
	Name, Description string
	Schema            map[string]any
	Run               func(ctx context.Context, args json.RawMessage) (string, error)
	// Ordered: numa leva de chamadas, esta depende das anteriores (arquivos, shell).
	Ordered bool
}

// NewTool monta a tool a partir da struct de argumentos: `json` dá o nome,
// `desc` a descrição e `omitempty` marca o opcional. Número é sempre float64
// (o modelo manda 5 ou 5.0).
func NewTool[T any](name, description string, run func(context.Context, T) (string, error)) Tool {
	return Tool{
		Name:        name,
		Description: description,
		Schema:      schemaOf(reflect.TypeFor[T]()),
		Run: func(ctx context.Context, raw json.RawMessage) (string, error) {
			var args T
			if len(strings.TrimSpace(string(raw))) > 0 {
				if err := json.Unmarshal(raw, &args); err != nil {
					return "", fmt.Errorf("argumentos inválidos: %w", err)
				}
			}
			return run(ctx, args)
		},
	}
}

func schemaOf(t reflect.Type) map[string]any {
	switch t.Kind() {
	case reflect.String:
		return map[string]any{"type": "string"}
	case reflect.Float64:
		return map[string]any{"type": "number"}
	case reflect.Slice:
		return map[string]any{"type": "array", "items": schemaOf(t.Elem())}
	case reflect.Struct:
		properties, required := map[string]any{}, []string{}
		for f := range t.Fields() {
			name, options, _ := strings.Cut(f.Tag.Get("json"), ",")
			field := schemaOf(f.Type)
			field["description"] = f.Tag.Get("desc")
			properties[name] = field
			if options != "omitempty" {
				required = append(required, name)
			}
		}
		return map[string]any{"type": "object", "properties": properties, "required": required}
	}
	panic("tipo sem esquema de tool: " + t.String())
}

// runTools roda a leva em paralelo, ou em sequência se alguma depende da ordem.
func runTools(ctx context.Context, tools []Tool, calls []llm.ToolCall) []llm.Message {
	byName := map[string]Tool{}
	for _, t := range tools {
		byName[t.Name] = t
	}
	ordered := false
	for _, c := range calls {
		ordered = ordered || byName[c.Name].Ordered
	}
	out := make([]llm.Message, len(calls))
	var wg sync.WaitGroup
	for i, c := range calls {
		one := func() {
			out[i] = llm.Message{Role: "tool", ToolCallID: c.ID, Text: runTool(ctx, byName, c)}
		}
		if ordered {
			one()
		} else {
			wg.Go(one)
		}
	}
	wg.Wait()
	return out
}

func runTool(ctx context.Context, byName map[string]Tool, c llm.ToolCall) string {
	tool, ok := byName[c.Name]
	if !ok {
		return fmt.Sprintf("erro: a tool %q não existe", c.Name)
	}
	started := time.Now()
	out, err := tool.Run(ctx, json.RawMessage(c.Args))
	slog.Info("tool", "nome", c.Name, "args", text.Ellipsis(c.Args, 200), "ms", time.Since(started).Milliseconds(), "erro", err)
	if err != nil {
		return "erro: " + err.Error()
	}
	return out
}
