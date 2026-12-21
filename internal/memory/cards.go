package memory

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/felipebrgs1/bot-discord/internal/llm"
	"github.com/felipebrgs1/bot-discord/internal/text"
)

// Cartão é o resumo curto dos fatos de uma pessoa ou do grupo: dezenas de fatos
// soltos no prompt gastam tokens e leem mal. É refeito quando há fato novo, com
// um intervalo mínimo.
const (
	personCardChars = 600
	groupCardChars  = 1500
	// lessonsChars é a parte do cartão do grupo reservada às lições.
	lessonsChars  = 700
	lessonsTitle  = "Correções feitas ao bot (siga sempre):"
	cardFacts     = 30
	cardInterval  = 30 * time.Minute
	personCardAsk = `Você escreve um cartão de perfil curto sobre um membro de um grupo de Discord, em português.

Regras:
- Resuma em 1 ou 2 parágrafos curtos (no máximo %d caracteres), direto ao ponto, sem saudação nem título.
- Fatos marcados como "(segundo outro membro)" devem continuar marcados como algo dito por outra pessoa.
- Priorize gostos, opiniões, fatos e hábitos; relações e bordões entram por último só se sobrar espaço.
- Não invente nada além dos fatos fornecidos.
`
	groupCardAsk = `Você escreve o cartão do grupo de um canal de Discord, em português: o que é de todos, não de uma pessoa.

Regras:
- Resuma em 1 ou 2 parágrafos curtos (no máximo %d caracteres), direto ao ponto, sem saudação nem título.
- Fale de piadas internas, combinados e eventos do grupo, dando o sentido de cada um para quem chega agora.
- Não invente nada além dos fatos fornecidos.
`
)

// GroupCard é o cartão do grupo: lições do bot e o que é de todos; vazio se ainda não há.
func (m *Memory) GroupCard(ctx context.Context, channelID string) (string, error) {
	return m.card(ctx, channelID, groupSubject(channelID))
}

func (m *Memory) card(ctx context.Context, channelID, ownerID string) (string, error) {
	var body string
	err := m.db.QueryRow(ctx, "SELECT body FROM member_profiles WHERE channel_id = $1 AND member_id = $2", channelID, ownerID).Scan(&body)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return strings.TrimSpace(body), err
}

// refreshCards refaz os cartões com fato novo cujo intervalo já passou.
func (m *Memory) refreshCards(ctx context.Context) error {
	type stale struct {
		ChannelID, OwnerID string
		Version            int
	}
	now := m.now()
	rows, _ := m.db.Query(ctx, `SELECT v.channel_id, v.member_id, v.facts_version FROM member_fact_versions v
		LEFT JOIN member_profiles p ON p.channel_id = v.channel_id AND p.member_id = v.member_id
		WHERE v.facts_version > COALESCE(p.facts_version, 0) AND (p.updated_at IS NULL OR p.updated_at <= $1)
		ORDER BY v.channel_id, v.member_id`, now.Add(-cardInterval))
	due, err := pgx.CollectRows(rows, pgx.RowToStructByPos[stale])
	if err != nil {
		return err
	}
	for _, s := range due {
		key := s.ChannelID + "\n" + s.OwnerID
		if now.Before(m.retryCard[key]) {
			continue
		}
		body, err := m.writeCard(ctx, s.ChannelID, s.OwnerID)
		if err != nil || body == "" {
			m.retryCard[key] = now.Add(cardInterval)
			if err != nil {
				slog.Warn("cartão não gerado", "canal", s.ChannelID, "dono", s.OwnerID, "erro", err)
			}
			continue
		}
		delete(m.retryCard, key)
		if _, err := m.db.Exec(ctx, `INSERT INTO member_profiles (channel_id, member_id, body, facts_version, updated_at) VALUES ($1, $2, $3, $4, $5)
			ON CONFLICT (channel_id, member_id) DO UPDATE SET body = EXCLUDED.body, facts_version = EXCLUDED.facts_version, updated_at = EXCLUDED.updated_at`,
			s.ChannelID, s.OwnerID, body, s.Version, now); err != nil {
			return err
		}
	}
	return nil
}

func (m *Memory) writeCard(ctx context.Context, channelID, ownerID string) (string, error) {
	facts, err := m.facts(ctx, channelID, ownerID, cardFacts)
	if err != nil {
		return "", err
	}
	sortForCard(facts)
	var list []string
	for _, f := range facts {
		line := fmt.Sprintf("- [%s] %s", f.Kind, f.Statement)
		if isPerson(ownerID) && f.byOther() != "" {
			line += " (" + f.byOther() + ")"
		}
		list = append(list, line)
	}
	if isPerson(ownerID) {
		if len(facts) == 0 {
			return "", nil
		}
		name := ownerID
		members, err := m.members(ctx, channelID)
		if err != nil {
			return "", err
		}
		if at := slices.IndexFunc(members, func(k member) bool { return k.ID == ownerID }); at >= 0 {
			name = members[at].Name
		}
		return m.summarize(ctx, personCardAsk, personCardChars, "Membro: "+name+"\n\nFatos ativos (em ordem de prioridade):\n"+strings.Join(list, "\n"))
	}
	lessons, err := m.facts(ctx, channelID, botSubject, cardFacts)
	if err != nil {
		return "", err
	}
	summary := ""
	if len(facts) > 0 {
		if summary, err = m.summarize(ctx, groupCardAsk, groupCardChars, "Fatos ativos do grupo (em ordem de prioridade):\n"+strings.Join(list, "\n")); err != nil {
			return "", err
		}
	}
	return groupCard(lessons, summary), nil
}

func (m *Memory) summarize(ctx context.Context, instructions string, limit int, facts string) (string, error) {
	reply, err := m.opts.Model.Chat(ctx, llm.Request{Model: m.opts.ChatModel, Precise: true, Messages: []llm.Message{
		{Role: "system", Text: fmt.Sprintf(instructions, limit)}, {Role: "user", Text: facts},
	}})
	return text.Cut(strings.TrimSpace(reply.Text), limit), err
}

// sortForCard põe relações e bordões por último e, no resto, o mais recente primeiro.
func sortForCard(facts []fact) {
	secondary := func(f fact) int {
		if f.Kind == "relacao" || f.Kind == "bordao" {
			return 1
		}
		return 0
	}
	slices.SortStableFunc(facts, func(a, b fact) int {
		return cmp.Or(secondary(a)-secondary(b), b.ObservedAt.Compare(a.ObservedAt))
	})
}

// factLines lista os fatos em linhas inteiras, até limit caracteres; serve de cartão enquanto não há um.
func factLines(facts []fact, limit int) []string {
	sortForCard(facts)
	var lines []string
	for _, f := range facts {
		line := "- " + f.Statement
		if f.byOther() != "" {
			line += " (" + f.byOther() + ")"
		}
		lines = append(lines, line)
	}
	return fitLines(lines, limit)
}

// groupCard põe as lições no topo, literais, e o resumo do grupo no que sobra do teto.
func groupCard(lessons []fact, summary string) string {
	sortForCard(lessons)
	var lines []string
	for _, f := range lessons {
		lines = append(lines, "- "+f.Statement)
	}
	lines = fitLines(lines, lessonsChars-len(lessonsTitle)-1)
	if len(lines) == 0 {
		return text.Cut(summary, groupCardChars)
	}
	top := lessonsTitle + "\n" + strings.Join(lines, "\n")
	return strings.TrimSpace(top + "\n\n" + text.Cut(summary, groupCardChars-utf8.RuneCountInString(top)-2))
}

// fitLines devolve as primeiras linhas que cabem inteiras em limit caracteres, contando as quebras.
func fitLines(lines []string, limit int) []string {
	used := -1
	for i, line := range lines {
		if used += 1 + utf8.RuneCountInString(line); used > limit {
			return lines[:i]
		}
	}
	return lines
}
