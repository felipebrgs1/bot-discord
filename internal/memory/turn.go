package memory

import (
	"cmp"
	"context"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/felipebrgs1/bot-discord/internal/text"
)

// Tetos, em caracteres, do que a memória põe em cada turno: o histórico cresce sem fim, o contexto não.
const (
	turnChars      = 2600
	speakerChars   = 600
	mentionedChars = 400
	factsChars     = 600
	episodeTurn    = 800

	maxMentioned   = 2
	factsPerPerson = 4
)

// Turn é a mensagem que o bot vai responder.
type Turn struct {
	ChannelID, AuthorID, Text, RepliedText string
	// MentionedIDs são as menções do Discord na mensagem.
	MentionedIDs []string
	// Recent são as últimas falas do canal, que ajudam a busca a entender o assunto.
	Recent []string
	// RecentFrom é a primeira mensagem que já vai no turno: conversa daí em diante não se repete (0 = não há).
	RecentFrom int64
}

type section struct {
	header string
	lines  []string
	limit  int
}

// TurnContext junta o cartão de quem fala e de quem foi citado, fatos do assunto
// e uma conversa antiga parecida. Parte que falha fica de fora.
func (m *Memory) TurnContext(ctx context.Context, t Turn) (string, error) {
	members, err := m.members(ctx, t.ChannelID)
	if err != nil {
		return "", err
	}
	people := append([]string{t.AuthorID}, mentioned(t.Text+"\n"+t.RepliedText, members, t.AuthorID, t.MentionedIDs, maxMentioned)...)
	var sections []section
	var cards []string
	for i, id := range people {
		name := id
		if at := slices.IndexFunc(members, func(k member) bool { return k.ID == id }); at >= 0 {
			name = members[at].Name
		}
		s := section{"[perfil de " + name + "]", nil, speakerChars}
		if i > 0 {
			s = section{"[perfil de " + name + ", citado na mensagem]", nil, mentionedChars}
		}
		if s.lines, err = m.personLines(ctx, t.ChannelID, id, s.limit); err != nil {
			return "", err
		}
		sections = append(sections, s)
		cards = append(cards, normalize(strings.Join(s.lines, " ")))
	}
	found, err := m.related(ctx, t, people, cards)
	if err != nil {
		slog.Warn("busca do turno falhou; vai só com os cartões", "canal", t.ChannelID, "erro", err)
	}
	return assemble(append(sections, found...)), nil
}

func (m *Memory) personLines(ctx context.Context, channelID, id string, limit int) ([]string, error) {
	card, err := m.card(ctx, channelID, id)
	if err != nil || card != "" {
		return strings.Split(card, "\n"), err
	}
	facts, err := m.facts(ctx, channelID, id, 8)
	return factLines(facts, limit), err
}

// related busca fatos das pessoas envolvidas e a conversa antiga mais parecida.
func (m *Memory) related(ctx context.Context, t Turn, people, cards []string) ([]section, error) {
	query := text.JoinNonEmpty("\n", append([]string{strings.TrimSpace(t.Text), strings.TrimSpace(t.RepliedText)}, t.Recent...)...)
	if query == "" {
		return nil, nil
	}
	q, err := m.embedQuery(ctx, query)
	if err != nil {
		return nil, err
	}
	var facts []scoredFact
	for _, id := range people {
		found, err := m.searchFacts(ctx, t.ChannelID, id, q, factsPerPerson)
		if err != nil {
			return nil, err
		}
		facts = append(facts, found...)
	}
	slices.SortStableFunc(facts, func(a, b scoredFact) int {
		return cmp.Or(cmp.Compare(b.score, a.score), b.ObservedAt.Compare(a.ObservedAt))
	})
	known := section{header: "[o que você sabe sobre o assunto]", limit: factsChars}
	for _, f := range facts {
		// Fato que já está num cartão não se repete.
		if core := normalize(f.Statement); !slices.ContainsFunc(cards, func(card string) bool { return strings.Contains(card, core) }) {
			known.lines = append(known.lines, f.line())
		}
	}
	where, args := "channel_id = ?", []any{t.ChannelID}
	if t.RecentFrom > 0 {
		where += " AND last_seq < ?"
		args = append(args, t.RecentFrom)
	}
	episodes, err := m.episodes(ctx, q, where, args, 1)
	if err != nil || len(episodes) == 0 {
		return []section{known}, err
	}
	e := episodes[0]
	return []section{known, {"[conversa antiga parecida, " + e.StartedAt.Format(time.DateOnly) + "]", strings.Split(e.Transcript, "\n"), episodeTurn}}, nil
}

// assemble monta as seções na ordem, em linhas inteiras, dentro do teto de cada uma e do total.
func assemble(sections []section) string {
	var out []string
	left := turnChars
	for _, s := range sections {
		lines := slices.DeleteFunc(slices.Clone(s.lines), func(l string) bool { return strings.TrimSpace(l) == "" })
		header := utf8.RuneCountInString(s.header) + 1
		lines = fitLines(lines, min(s.limit, left)-header)
		if len(lines) == 0 {
			continue
		}
		block := s.header + "\n" + strings.Join(lines, "\n")
		left -= utf8.RuneCountInString(block) + 1
		out = append(out, block)
	}
	return strings.Join(out, "\n")
}

var spaces = regexp.MustCompile(`\s+`)

// normalize deixa só palavras em minúsculas, para comparar frases.
func normalize(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsNumber(r) {
			return unicode.ToLower(r)
		}
		return ' '
	}, s)
	return strings.TrimSpace(spaces.ReplaceAllString(s, " "))
}
