package bot

import (
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/felipebrgs1/bot-discord/internal/store"
	"github.com/felipebrgs1/bot-discord/internal/text"
)

// Memória explícita em blocos: um do grupo por canal e um por pessoa, cada um
// com um teto de caracteres. O bloco entra inteiro no prompt, então passar do
// teto é erro e obriga o modelo a juntar ou apagar em vez de empilhar.
const (
	groupScope = "group"
	userScope  = "user"
)

var blockLimits = map[string]int{groupScope: 2200, userScope: 1375}

func (b *Bot) block(ref store.BlockRef) []string {
	entries, err := b.Store.Block(ref)
	if err != nil {
		slog.Warn("bloco de memória não lido", "bloco", ref, "erro", err)
	}
	return entries
}

func blockSize(entries []string) int { return utf8.RuneCountInString(strings.Join(entries, "\n")) }

func blockText(title string, entries []string, limit int) string {
	body := "(vazia)"
	if len(entries) > 0 {
		body = "- " + strings.Join(entries, "\n- ")
	}
	return fmt.Sprintf("[%s] (%d/%d)\n%s", title, blockSize(entries), limit, body)
}

type memoryArgs struct {
	Action   string `json:"action" desc:"add, replace ou remove"`
	Target   string `json:"target" desc:"group (memória do grupo) ou user (memória de uma pessoa)"`
	PersonID string `json:"person_id,omitempty" desc:"Id do Discord da pessoa (só em target user)"`
	OldText  string `json:"old_text,omitempty" desc:"Trecho único da entrada a trocar ou apagar (replace/remove)"`
	Content  string `json:"content,omitempty" desc:"Frase curta e autocontida (add/replace)"`
}

// editMemory aplica a edição pedida pelo modelo e devolve o bloco como ficou; no
// erro, o bloco atual vai junto para ele consolidar.
func (b *Bot) editMemory(channelID string, a memoryArgs) (string, error) {
	ref, title := store.BlockRef{Scope: groupScope, OwnerID: channelID}, "memória do grupo"
	switch a.Target {
	case groupScope:
	case userScope:
		person := strings.TrimSpace(a.PersonID)
		if person == "" {
			return "", errors.New("target user precisa de person_id")
		}
		ref, title = store.BlockRef{Scope: userScope, OwnerID: person}, "memória da pessoa "+person
	default:
		return "", errors.New("target deve ser group ou user")
	}
	before, err := b.Store.Block(ref)
	if err != nil {
		return "", err
	}
	limit := blockLimits[ref.Scope]
	after, err := editBlock(before, a, limit)
	if err != nil {
		return "", fmt.Errorf("%w\n%s", err, blockText(title, before, limit))
	}
	if err := b.Store.SaveBlock(ref, after, "tool: "+a.Action); err != nil {
		return "", err
	}
	return "ok. " + blockText(title, after, limit), nil
}

func editBlock(entries []string, a memoryArgs, limit int) ([]string, error) {
	content := text.OneLine(a.Content)
	next := slices.Clone(entries)
	switch a.Action {
	case "add":
		if content == "" {
			return nil, errors.New("add precisa de content")
		}
		if slices.ContainsFunc(entries, func(e string) bool { return strings.EqualFold(e, content) }) {
			return nil, errors.New("essa entrada já existe")
		}
		next = append(next, content)
	case "replace", "remove":
		at, err := findEntry(entries, a.OldText)
		if err != nil {
			return nil, err
		}
		if a.Action == "remove" {
			next = slices.Delete(next, at, at+1)
		} else if next[at] = content; content == "" {
			return nil, errors.New("replace precisa de content; para apagar use remove")
		}
	default:
		return nil, errors.New("action deve ser add, replace ou remove")
	}
	// Só barra o que cresce: encolher um bloco já acima do teto sempre pode.
	if size := blockSize(next); size > limit && size > blockSize(entries) {
		return nil, fmt.Errorf("memória cheia: ficaria com %d/%d caracteres. Junte entradas parecidas (replace) ou apague o que perdeu valor (remove) e tente de novo.", size, limit)
	}
	return next, nil
}

// findEntry acha a única entrada que contém o trecho.
func findEntry(entries []string, part string) (int, error) {
	needle := strings.ToLower(text.OneLine(part))
	if needle == "" {
		return 0, errors.New("old_text vazio: passe um trecho da entrada")
	}
	var hits []int
	for i, e := range entries {
		if strings.Contains(strings.ToLower(e), needle) {
			hits = append(hits, i)
		}
	}
	switch len(hits) {
	case 0:
		return 0, fmt.Errorf("nenhuma entrada contém %q", part)
	case 1:
		return hits[0], nil
	}
	return 0, fmt.Errorf("trecho ambíguo: %d entradas contêm %q; use um trecho maior", len(hits), part)
}
