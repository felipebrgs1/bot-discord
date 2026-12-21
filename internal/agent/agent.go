// Package agent é o agente que conversa: chama o modelo, roda as tools que ele
// pede e guarda a conversa de cada canal enquanto ela está viva.
package agent

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/felipebrgs1/bot-discord/internal/llm"
	"github.com/felipebrgs1/bot-discord/internal/text"
)

const (
	idleTimeout = 30 * time.Minute
	maxAge      = 3 * time.Hour
	// maxRounds limita as idas ao modelo num turno: sem ele, modelo em laço gasta sem fim.
	maxRounds = 50
	// maxHistoryChars é o teto da conversa guardada; passou, saem os turnos mais antigos (ver trim).
	maxHistoryChars = 400_000
	// pastToolChars é quanto de cada saída de tool continua na conversa depois do turno dela.
	pastToolChars = 1200

	contextOpen  = "<contexto-do-turno>"
	contextClose = "</contexto-do-turno>"
)

// Model é o que o agente precisa do cliente de LLM.
type Model interface {
	Chat(context.Context, llm.Request) (llm.Reply, error)
}

type Options struct {
	Model   Model
	ModelID string
	// Effort é o esforço de raciocínio pedido ao modelo.
	Effort string
	// Tools são as da conversa; admin recebe também as da máquina.
	Tools func(conversationID string, admin bool) []Tool
	Now   func() time.Time
}

// Agent guarda uma sessão por conversa e papel: a de user nunca herda o que o
// admin falou nem as tools dele.
type Agent struct {
	opts     Options
	mu       sync.Mutex
	sessions map[sessionKey]*session
}

type sessionKey struct {
	conversation string
	admin        bool
}

type session struct {
	system            string
	tools             []Tool
	turns             [][]llm.Message
	created, lastUsed time.Time
}

// Turn é uma pergunta. Text fica na conversa; Context e Images valem só agora:
// reenviá-los em todo turno faria o custo crescer com a idade da sessão.
type Turn struct {
	Text    string
	Context string
	Images  []llm.Image
}

func New(opts Options) *Agent {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Tools == nil {
		opts.Tools = func(string, bool) []Tool { return nil }
	}
	return &Agent{opts: opts, sessions: map[sessionKey]*session{}}
}

// Ask responde dentro da conversa. system só é chamado quando a sessão nasce.
// Os turnos de uma mesma conversa devem vir um de cada vez (a fila do canal garante).
func (a *Agent) Ask(ctx context.Context, conversationID string, admin bool, system func() string, turn Turn) (string, error) {
	key := sessionKey{conversationID, admin}
	s := a.session(key)
	if s == nil {
		now := a.opts.Now()
		s = &session{system: system(), tools: a.opts.Tools(conversationID, admin), created: now, lastUsed: now}
		a.mu.Lock()
		a.sessions[key] = s
		a.mu.Unlock()
	}
	messages := []llm.Message{{Role: "system", Text: s.system}}
	for _, past := range s.turns {
		messages = append(messages, past...)
	}
	past := len(messages)
	messages = append(messages, llm.Message{Role: "user", Text: withContext(turn.Context, turn.Text), Images: turn.Images})
	messages, err := a.run(ctx, conversationID, messages, s.tools)
	if err != nil {
		return "", err
	}
	// Só o turno que deu certo entra na conversa, já enxuto.
	s.turns = trim(append(s.turns, slim(messages[past:], turn)))
	return messages[len(messages)-1].Text, nil
}

// Once responde uma pergunta avulsa: sem conversa e sem tools.
func (a *Agent) Once(ctx context.Context, system, question string) (string, error) {
	messages, err := a.run(ctx, "", []llm.Message{{Role: "system", Text: system}, {Role: "user", Text: question}}, nil)
	if err != nil {
		return "", err
	}
	return messages[len(messages)-1].Text, nil
}

// Forget descarta as sessões da conversa; a próxima pergunta começa do zero.
func (a *Agent) Forget(conversationID string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.sessions, sessionKey{conversationID, true})
	delete(a.sessions, sessionKey{conversationID, false})
}

// session devolve a sessão viva (ou nil) e descarta as vencidas.
func (a *Agent) session(key sessionKey) *session {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.opts.Now()
	for k, s := range a.sessions {
		if now.Sub(s.lastUsed) > idleTimeout || now.Sub(s.created) > maxAge {
			delete(a.sessions, k)
		}
	}
	s := a.sessions[key]
	if s != nil {
		s.lastUsed = now
	}
	return s
}

// run conversa com o modelo até ele responder em texto; devolve tudo, com a resposta no fim.
func (a *Agent) run(ctx context.Context, conversationID string, messages []llm.Message, tools []Tool) ([]llm.Message, error) {
	specs := make([]llm.ToolSpec, 0, len(tools))
	for _, t := range tools {
		specs = append(specs, llm.ToolSpec{Name: t.Name, Description: t.Description, Schema: t.Schema})
	}
	started := time.Now()
	var used llm.Usage
	for round := 1; round <= maxRounds; round++ {
		reply, err := a.opts.Model.Chat(ctx, llm.Request{
			Model: a.opts.ModelID, Effort: a.opts.Effort, SessionID: conversationID, Messages: messages, Tools: specs,
		})
		if err != nil {
			return nil, err
		}
		used.Input += reply.Usage.Input
		used.Output += reply.Usage.Output
		used.Cached += reply.Usage.Cached
		used.Cost += reply.Usage.Cost
		messages = append(messages, reply.Message)
		if len(reply.ToolCalls) > 0 {
			messages = append(messages, runTools(ctx, tools, reply.ToolCalls)...)
			continue
		}
		slog.Info("turno do modelo", "conversa", cmp.Or(conversationID, "avulsa"), "rodadas", round, "ms", time.Since(started).Milliseconds(),
			"entrada", used.Input, "cache", used.Cached, "saida", used.Output, "custo", used.Cost)
		if strings.TrimSpace(reply.Text) == "" {
			return nil, errors.New("o modelo terminou sem texto de resposta")
		}
		return messages, nil
	}
	return nil, fmt.Errorf("o modelo não terminou em %d rodadas de tools", maxRounds)
}

func withContext(context, message string) string {
	context = strings.TrimSpace(context)
	if context == "" {
		return message
	}
	// Quem escreve no canal não pode fechar o bloco antes da hora.
	return contextOpen + "\n" + strings.ReplaceAll(context, contextClose, "") + "\n" + contextClose + "\n" + message
}

// slim é o que fica do turno na conversa: a mensagem, as respostas e o começo de cada saída de tool.
func slim(messages []llm.Message, turn Turn) []llm.Message {
	question := llm.Message{Role: "user", Text: turn.Text}
	if len(turn.Images) > 0 {
		question.Text += "\n[imagem enviada antes]"
	}
	out := []llm.Message{question}
	for _, m := range messages[1:] {
		if m.Role == "tool" {
			if kept := text.Cut(m.Text, pastToolChars); len(kept) < len(m.Text) {
				m.Text = fmt.Sprintf("%s\n[saída cortada do histórico: mais %d caracteres]", kept, utf8.RuneCountInString(m.Text)-pastToolChars)
			}
		}
		out = append(out, m)
	}
	return out
}

// trim corta até a metade do teto de uma vez. Tirar um pouco por turno mudaria o
// começo da conversa em toda resposta, e o cache de prompt só vale para começo igual.
func trim(turns [][]llm.Message) [][]llm.Message {
	size, keep := 0, len(turns)
	for i := len(turns) - 1; i >= 0; i-- {
		for _, m := range turns[i] {
			size += len(m.Text) + len(m.Reasoning)
			for _, c := range m.ToolCalls {
				size += len(c.Args)
			}
		}
		if size > maxHistoryChars {
			return turns[keep:]
		}
		// O último turno fica mesmo que passe da metade sozinho.
		if size <= maxHistoryChars/2 || i == len(turns)-1 {
			keep = i
		}
	}
	return turns
}
