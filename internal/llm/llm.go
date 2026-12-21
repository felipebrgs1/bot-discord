// Package llm fala com o OpenRouter: conversa com tools, saída estruturada,
// embeddings e imagem.
package llm

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/felipebrgs1/bot-discord/internal/text"
)

const (
	defaultBaseURL = "https://openrouter.ai/api/v1"
	callTimeout    = 5 * time.Minute
	maxRetries     = 3
	embedBatch     = 32
)

// Client é o acesso ao OpenRouter. Só APIKey é obrigatório.
type Client struct {
	APIKey  string
	BaseURL string
	HTTP    *http.Client
	// RetryDelay é a primeira espera depois de um 429, 5xx ou erro de rede; dobra a cada tentativa.
	RetryDelay time.Duration
}

type Image struct {
	MIME string
	Data []byte
}

type ToolCall struct{ ID, Name, Args string }

// Message é uma mensagem da conversa. Reasoning é opaco: volta ao provedor como veio.
type Message struct {
	Role       string
	Text       string
	Images     []Image
	ToolCalls  []ToolCall
	ToolCallID string
	Reasoning  json.RawMessage
}

type ToolSpec struct {
	Name, Description string
	Schema            map[string]any
}

type Request struct {
	Model    string
	Messages []Message
	Tools    []ToolSpec
	// Effort é o esforço de raciocínio (low, high...); vazio deixa o padrão do modelo.
	Effort string
	// Precise pede temperatura zero, para resumo e extração.
	Precise bool
	// SessionID mantém a conversa no mesmo provedor, para o cache de prompt valer.
	SessionID string
}

type Usage struct {
	Input, Output, Cached int
	Cost                  float64
}

type Reply struct {
	Message
	Usage Usage
}

type wireCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type wireMessage struct {
	Role       string          `json:"role"`
	Content    any             `json:"content"`
	ToolCalls  []wireCall      `json:"tool_calls,omitempty"`
	ToolCallID string          `json:"tool_call_id,omitempty"`
	Reasoning  json.RawMessage `json:"reasoning_details,omitempty"`
}

type apiError struct {
	Message string `json:"message"`
}

func toWire(m Message) wireMessage {
	out := wireMessage{Role: m.Role, Content: m.Text, ToolCallID: m.ToolCallID, Reasoning: m.Reasoning}
	if len(m.Images) > 0 {
		parts := []map[string]any{{"type": "text", "text": m.Text}}
		for _, img := range m.Images {
			url := "data:" + img.MIME + ";base64," + base64.StdEncoding.EncodeToString(img.Data)
			parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]string{"url": url}})
		}
		out.Content = parts
	}
	for _, c := range m.ToolCalls {
		w := wireCall{ID: c.ID, Type: "function"}
		w.Function.Name, w.Function.Arguments = c.Name, c.Args
		out.ToolCalls = append(out.ToolCalls, w)
	}
	return out
}

// Chat faz uma chamada ao modelo e devolve a mensagem dele.
func (c *Client) Chat(ctx context.Context, r Request) (Reply, error) {
	body := map[string]any{"model": r.Model}
	if r.Effort != "" {
		body["reasoning"] = map[string]string{"effort": r.Effort}
	}
	if r.Precise {
		body["temperature"] = 0
	}
	if len(r.Tools) > 0 {
		tools := make([]map[string]any, 0, len(r.Tools))
		for _, t := range r.Tools {
			tools = append(tools, map[string]any{"type": "function", "function": map[string]any{
				"name": t.Name, "description": t.Description, "parameters": t.Schema,
			}})
		}
		body["tools"] = tools
	}
	return c.chat(ctx, body, r.Messages, r.SessionID)
}

// ChatJSON pede uma resposta no esquema dado e a decodifica em out.
func (c *Client) ChatJSON(ctx context.Context, model, system, user, name string, schema map[string]any, out any) error {
	reply, err := c.chat(ctx, map[string]any{
		"model":       model,
		"temperature": 0,
		"response_format": map[string]any{
			"type":        "json_schema",
			"json_schema": map[string]any{"name": name, "strict": true, "schema": schema},
		},
	}, []Message{{Role: "system", Text: system}, {Role: "user", Text: user}}, "")
	if err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(reply.Text), out); err != nil {
		return fmt.Errorf("resposta fora do esquema %s: %w", name, err)
	}
	return nil
}

func (c *Client) chat(ctx context.Context, body map[string]any, messages []Message, sessionID string) (Reply, error) {
	wire := make([]wireMessage, 0, len(messages))
	for _, m := range messages {
		wire = append(wire, toWire(m))
	}
	body["messages"] = wire
	var out struct {
		Choices []struct {
			Message struct {
				Content   string          `json:"content"`
				ToolCalls []wireCall      `json:"tool_calls"`
				Reasoning json.RawMessage `json:"reasoning_details"`
			} `json:"message"`
			Error *apiError `json:"error"`
		} `json:"choices"`
		Usage struct {
			Prompt     int     `json:"prompt_tokens"`
			Completion int     `json:"completion_tokens"`
			Cost       float64 `json:"cost"`
			Details    struct {
				Cached int `json:"cached_tokens"`
			} `json:"prompt_tokens_details"`
		} `json:"usage"`
	}
	if err := c.post(ctx, "/chat/completions", sessionID, body, &out); err != nil {
		return Reply{}, err
	}
	if len(out.Choices) == 0 {
		return Reply{}, errors.New("openrouter: resposta sem conteúdo")
	}
	choice := out.Choices[0]
	if choice.Error != nil {
		return Reply{}, fmt.Errorf("openrouter: %s", choice.Error.Message)
	}
	reply := Reply{
		Message: Message{Role: "assistant", Text: choice.Message.Content, Reasoning: choice.Message.Reasoning},
		Usage:   Usage{Input: out.Usage.Prompt, Output: out.Usage.Completion, Cached: out.Usage.Details.Cached, Cost: out.Usage.Cost},
	}
	for _, call := range choice.Message.ToolCalls {
		reply.ToolCalls = append(reply.ToolCalls, ToolCall{ID: call.ID, Name: call.Function.Name, Args: call.Function.Arguments})
	}
	return reply, nil
}

// EmbedKind diz se o texto é documento ou pergunta: o modelo codifica os dois de formas diferentes.
type EmbedKind string

const (
	ForDocument EmbedKind = "search_document"
	ForQuery    EmbedKind = "search_query"
)

// Embed devolve um vetor por texto, na mesma ordem. Os vetores não vêm normalizados: comparar por cosseno.
func (c *Client) Embed(ctx context.Context, model string, kind EmbedKind, texts []string) ([][]float32, error) {
	vectors := make([][]float32, 0, len(texts))
	for start := 0; start < len(texts); start += embedBatch {
		batch := texts[start:min(start+embedBatch, len(texts))]
		var out struct {
			Data []struct {
				Index     int       `json:"index"`
				Embedding []float32 `json:"embedding"`
			} `json:"data"`
		}
		body := map[string]any{"model": model, "input": batch, "input_type": kind, "encoding_format": "float"}
		if err := c.post(ctx, "/embeddings", "", body, &out); err != nil {
			return nil, err
		}
		got := make([][]float32, len(batch))
		for _, d := range out.Data {
			if d.Index >= 0 && d.Index < len(got) {
				got[d.Index] = d.Embedding
			}
		}
		for i, v := range got {
			if len(v) == 0 {
				return nil, fmt.Errorf("embeddings: sem vetor para o texto %d", start+i)
			}
		}
		vectors = append(vectors, got...)
	}
	return vectors, nil
}

// Image gera uma imagem a partir da descrição.
func (c *Client) Image(ctx context.Context, model, prompt string) (Image, error) {
	var out struct {
		Data []struct {
			B64  []byte `json:"b64_json"`
			MIME string `json:"media_type"`
		} `json:"data"`
	}
	if err := c.post(ctx, "/images", "", map[string]any{"model": model, "prompt": prompt, "output_format": "png"}, &out); err != nil {
		return Image{}, err
	}
	if len(out.Data) == 0 || len(out.Data[0].B64) == 0 {
		return Image{}, errors.New("sem imagem na resposta: o modelo não gerou nada")
	}
	return Image{MIME: cmp.Or(out.Data[0].MIME, "image/png"), Data: out.Data[0].B64}, nil
}

// post tenta de novo em 429, 5xx e erro de rede; o resto falha na hora.
func (c *Client) post(ctx context.Context, path, sessionID string, body, out any) error {
	if c.APIKey == "" {
		return errors.New("OPENROUTER_API_KEY não definido")
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return err
	}
	delay := cmp.Or(c.RetryDelay, 2*time.Second)
	for attempt := 0; ; attempt++ {
		retry, err := c.once(ctx, path, sessionID, payload, out)
		if err == nil || !retry || attempt == maxRetries {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(delay):
		}
		delay *= 2
	}
}

func (c *Client) once(ctx context.Context, path, sessionID string, payload []byte, out any) (retry bool, err error) {
	outer := ctx
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cmp.Or(c.BaseURL, defaultBaseURL)+path, bytes.NewReader(payload))
	if err != nil {
		return false, err
	}
	req.Header.Set("Authorization", "Bearer "+c.APIKey)
	req.Header.Set("Content-Type", "application/json")
	if sessionID != "" {
		req.Header.Set("x-session-id", sessionID)
	}
	res, err := cmp.Or(c.HTTP, http.DefaultClient).Do(req)
	if err != nil {
		return outer.Err() == nil, fmt.Errorf("openrouter: %w", err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		return outer.Err() == nil, fmt.Errorf("openrouter: %w", err)
	}
	var failure struct {
		Error *apiError `json:"error"`
	}
	_ = json.Unmarshal(raw, &failure)
	if res.StatusCode != http.StatusOK {
		detail := text.Cut(string(raw), 300)
		if failure.Error != nil {
			detail = failure.Error.Message
		}
		return res.StatusCode == http.StatusTooManyRequests || res.StatusCode >= 500, fmt.Errorf("openrouter %d: %s", res.StatusCode, detail)
	}
	if failure.Error != nil {
		return false, fmt.Errorf("openrouter: %s", failure.Error.Message)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return false, fmt.Errorf("openrouter: resposta ilegível: %w", err)
	}
	return false, nil
}
