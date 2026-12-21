// Package judge decide pelo grupo com o modelo de decisão do TypeSafe (Jev):
// escolha entre opções e sim ou não. https://docs.typesafe.ai/api
package judge

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// Guidance entra no prompt da sessão: decisão pedida ao bot passa pelo modelo de decisão.
const Guidance = `Decisões: quando alguém pedir para você escolher entre opções ("x ou y?", "qual desses?") ou decidir sim ou não ("devo...?", "vale a pena...?"), chame choose ou yes_or_no antes de responder. Isso vale também para política, religião e temas polêmicos: não recuse a escolha, chame choose ou yes_or_no. Não decida de cabeça: o veredito vem do modelo de decisão e você comenta o resultado do seu jeito.`

const (
	maxOptions = 10
	attached   = "ok: o bloco do veredito vai anexado no fim da sua resposta; não repita, só comente o resultado."
)

// Judge guarda os vereditos de cada canal até a resposta anexá-los (Take): assim
// a probabilidade chega ao usuário sem depender do modelo copiar o bloco.
type Judge struct {
	key, URL string
	mu       sync.Mutex
	pending  map[string][]string
}

func New(key string) *Judge {
	return &Judge{key: key, URL: "https://api.typesafe.ai/v1/systemone", pending: map[string][]string{}}
}

type option struct{ label, description string }

// Choose escolhe uma das opções e devolve o texto para o modelo comentar.
func (j *Judge) Choose(ctx context.Context, channelID, question string, options []string, background string) (string, error) {
	var parsed []option
	for _, raw := range options {
		label := strings.TrimSpace(raw)
		if label != "" && !slices.ContainsFunc(parsed, func(o option) bool { return strings.EqualFold(o.label, label) }) {
			parsed = append(parsed, option{label: label})
		}
	}
	if len(parsed) < 2 {
		return "", errors.New("informe pelo menos 2 opções diferentes")
	}
	if len(parsed) > maxOptions {
		return "", fmt.Errorf("no máximo %d opções", maxOptions)
	}
	_, _, block, err := j.choice(ctx, question, parsed, background)
	return j.record(channelID, block, err)
}

// YesOrNo estima a chance de a resposta ser sim.
func (j *Judge) YesOrNo(ctx context.Context, channelID, question, background string) (string, error) {
	got, err := j.ask(ctx, question, background, map[string]any{
		"type": "noul", "instructions": "Is the answer to `question` yes" + withContext(background) + "?",
	})
	if err == nil && (got.Type != "noul" || got.Noul == nil) {
		err = errors.New("typesafe: resposta inesperada")
	}
	if err != nil {
		return "", err
	}
	p, label := *got.Noul, "dividido"
	if p >= 0.65 {
		label = "sim"
	} else if p <= 0.35 {
		label = "não"
	}
	return j.record(channelID, fmt.Sprintf("veredito: %s (%s)\n```\n%s %s\n```", label, percent(p), bar(p), percent(p)), nil)
}

// Prejudge julga a questão de múltipla escolha que vier na mensagem e devolve a
// nota do turno; vazio se não é questão ou não deu. O modelo da conversa nem
// sempre chama a tool nesse caso.
func (j *Judge) Prejudge(ctx context.Context, channelID, message string) string {
	question, options := parseQuiz(message)
	if question == "" || j.key == "" {
		return ""
	}
	pick, confidence, block, err := j.choice(ctx, question, options, "")
	if err != nil {
		return ""
	}
	j.record(channelID, block, nil)
	return fmt.Sprintf("[questão de múltipla escolha: o modelo de decisão escolheu a alternativa %s (confiança %s). Responda %s e explique do seu jeito; se discordar, diga por quê. O bloco com as probabilidades vai anexado no fim da sua resposta: não repita.]", pick, percent(confidence), pick)
}

// Take devolve e esquece os vereditos do canal ainda não entregues.
func (j *Judge) Take(channelID string) []string {
	j.mu.Lock()
	defer j.mu.Unlock()
	defer delete(j.pending, channelID)
	return j.pending[channelID]
}

func (j *Judge) record(channelID, block string, err error) (string, error) {
	if err != nil {
		return "", err
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.pending[channelID] = append(j.pending[channelID], block)
	return attached + "\n" + block, nil
}

func (j *Judge) choice(ctx context.Context, question string, options []option, background string) (pick string, confidence float64, block string, err error) {
	criteria := map[string]any{}
	width := 0
	for _, o := range options {
		criteria[o.label] = nil
		if o.description != "" {
			criteria[o.label] = o.description
		}
		width = max(width, utf8.RuneCountInString(o.label))
	}
	got, err := j.ask(ctx, question, background, map[string]any{
		"type": "choice", "instructions": "Pick the best answer to `question`" + withContext(background) + ".", "criteria": criteria,
	})
	if err != nil {
		return "", 0, "", err
	}
	if _, known := criteria[got.Choice]; got.Type != "choice" || !known || got.Confidence == nil {
		return "", 0, "", errors.New("typesafe: resposta inesperada")
	}
	slices.SortStableFunc(options, func(a, b option) int {
		return cmp.Compare(got.Probabilities[b.label], got.Probabilities[a.label])
	})
	var out strings.Builder
	fmt.Fprintf(&out, "veredito: %s (confiança %s)\n```\n", got.Choice, percent(*got.Confidence))
	for _, o := range options {
		p := got.Probabilities[o.label]
		fmt.Fprintf(&out, "%-*s %s %s\n", width, o.label, bar(p), percent(p))
	}
	return got.Choice, *got.Confidence, out.String() + "```", nil
}

type answer struct {
	Type          string             `json:"type"`
	Choice        string             `json:"choice"`
	Confidence    *float64           `json:"confidence"`
	Probabilities map[string]float64 `json:"probabilities"`
	Noul          *float64           `json:"noul"`
}

func withContext(background string) string {
	if strings.TrimSpace(background) == "" {
		return ""
	}
	return ", taking `context` into account"
}

func (j *Judge) ask(ctx context.Context, question, background string, verdict map[string]any) (answer, error) {
	question, background = strings.TrimSpace(question), strings.TrimSpace(background)
	if j.key == "" {
		return answer{}, errors.New("decisão não configurada (TYPESAFE_API_KEY)")
	}
	if question == "" {
		return answer{}, errors.New("pergunta vazia")
	}
	state := map[string]string{"question": question}
	if background != "" {
		state["context"] = background
	}
	payload, err := json.Marshal(map[string]any{"model": "jev-latest", "state": state, "questions": map[string]any{"verdict": verdict}})
	if err != nil {
		return answer{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, j.URL, bytes.NewReader(payload))
	if err != nil {
		return answer{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+j.key)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return answer{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return answer{}, fmt.Errorf("typesafe HTTP %d", res.StatusCode)
	}
	var out struct {
		Answers struct{ Verdict answer } `json:"answers"`
	}
	err = json.NewDecoder(res.Body).Decode(&out)
	return out.Answers.Verdict, err
}

func percent(p float64) string { return fmt.Sprintf("%.0f%%", math.Round(p*100)) }

func bar(p float64) string {
	filled := min(max(int(math.Round(p*10)), 0), 10)
	return strings.Repeat("█", filled) + strings.Repeat("░", 10-filled)
}

var alternative = regexp.MustCompile(`(?i)^\s*\(?([a-j])[).:-]\s+(.*)$`)

// parseQuiz lê um enunciado seguido de alternativas A), B)... em ordem; vazio se não é questão.
func parseQuiz(message string) (question string, options []option) {
	var intro []string
	for line := range strings.SplitSeq(message, "\n") {
		next := string(rune('A' + len(options)))
		m := alternative.FindStringSubmatch(line)
		switch {
		case m != nil && strings.EqualFold(m[1], next):
			options = append(options, option{next, strings.TrimSpace(m[2])})
		case len(options) == 0:
			intro = append(intro, line)
		case strings.TrimSpace(line) != "":
			options[len(options)-1].description += "\n" + strings.TrimSpace(line)
		}
	}
	question = strings.TrimSpace(strings.Join(intro, "\n"))
	if question == "" || len(options) < 2 {
		return "", nil
	}
	return question, options
}
