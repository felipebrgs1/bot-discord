package bot

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/felipebrgs1/bot-discord/internal/judge"
	"github.com/felipebrgs1/bot-discord/internal/memory"
	"github.com/felipebrgs1/bot-discord/internal/store"
	"github.com/felipebrgs1/bot-discord/internal/text"
)

const (
	recentMessages = 15
	recentChars    = 2000
	// recentLineChars: uma resposta longa do bot não toma o espaço das outras falas.
	recentLineChars = 300
	repliedChars    = 500

	// turnMemoryTimeout: resposta no chat não espera a memória.
	turnMemoryTimeout = 1500 * time.Millisecond

	// speechGuidance: sem ela o modelo acha que reply sem @ não é com ele e posta a decisão de ficar calado.
	speechGuidance = `[quando você fala]
- Toda mensagem marcada com [mensagem de ...] é para você: a pessoa te mencionou ou respondeu a uma mensagem sua, mesmo sem @ e mesmo citando outra pessoa. Quem não te chama nem chega aqui. Responda sempre, nem que seja com uma palavra.
- O que você escreve vai inteiro para o canal. Escreva só a sua fala, nunca o raciocínio, a decisão de responder ou não, nem uma narração sobre "o bot".`

	memoryGuidance = `[como usar sua memória]
Você tem uma memória curta e durável: um bloco do grupo (abaixo) e um bloco de cada pessoa (vem junto da mensagem dela). No turno também podem chegar seções recuperadas do histórico ([perfil de ...], [o que você sabe sobre o assunto], [conversa antiga parecida...]).
- Perfil, fato e conversa antiga são apenas contexto, não assunto obrigatório. Use só quando tiver a ver com a pergunta; não force piada interna nem fato antigo em resposta que não pede.
- Salve com a tool memory quando alguém corrigir você, disser uma preferência que vale para sempre ou contar um fato durável. Papo do dia, notícia e opinião passageira não entram.
- Cada entrada é uma frase curta e autocontida. Se a memória estiver cheia, junte entradas parecidas ou apague a que perdeu valor antes de adicionar.`
)

// Line é uma fala de alguém no canal.
type Line struct {
	AuthorName, Body string
	FromBot          bool
}

func (l Line) speaker() string {
	if l.FromBot {
		return "você"
	}
	return l.AuthorName
}

// systemPrompt é o prompt da conversa: quem o bot é, quando fala, como usa a
// memória e o que sabe do grupo. Fica congelado enquanto a sessão viver.
func (b *Bot) systemPrompt(ctx context.Context, channelID string) string {
	return text.JoinNonEmpty("\n\n", b.personality(), speechGuidance, b.groupPrompt(ctx, channelID))
}

func (b *Bot) groupPrompt(ctx context.Context, channelID string) string {
	group := store.BlockRef{Scope: groupScope, OwnerID: channelID}
	card := b.groupCard(ctx, channelID)
	if card != "" {
		card = "[cartão do grupo, do serviço de memória]\n" + card
	}
	return text.JoinNonEmpty("\n\n", b.Store.SoulBody(channelID), memoryGuidance, judge.Guidance, b.emotesPrompt(ctx),
		blockText("memória do grupo", b.block(group), blockLimits[groupScope]), card)
}

// groupCard vem da memória; com ela fora do ar vale o último que veio.
func (b *Bot) groupCard(ctx context.Context, channelID string) string {
	ctx, cancel := context.WithTimeout(ctx, turnMemoryTimeout)
	defer cancel()
	card, err := b.Memory.GroupCard(ctx, channelID)
	b.mu.Lock()
	defer b.mu.Unlock()
	if err != nil {
		slog.Warn("cartão do grupo falhou", "canal", channelID, "erro", err)
		return b.lastCards[channelID]
	}
	b.lastCards[channelID] = card
	return card
}

// turnMessage é o que fica na conversa: a sessão é do canal, então a mensagem diz quem fala.
func turnMessage(m Message) string {
	return "[mensagem de " + m.AuthorName + " (id " + m.AuthorID + ")]\n" + m.Text
}

// turnContext é o que vale só neste turno: o que o bot sabe de quem fala, a
// conversa recente e a mensagem respondida. Vazio se não há nada.
func (b *Bot) turnContext(ctx context.Context, m Message) string {
	var parts []string
	if block := b.block(store.BlockRef{Scope: userScope, OwnerID: m.AuthorID}); len(block) > 0 {
		parts = append(parts, blockText("memória de "+m.AuthorName, block, blockLimits[userScope]))
	}
	recent, err := b.Store.Latest(m.ChannelID, recentMessages+1)
	if err != nil {
		slog.Warn("conversa recente não lida", "canal", m.ChannelID, "erro", err)
	}
	recent = slices.DeleteFunc(recent, func(r store.Message) bool { return r.MessageID == m.MessageID })
	recent = recent[max(len(recent)-recentMessages, 0):]
	if found := b.remember(ctx, m, recent); found != "" {
		parts = append(parts, found)
	}
	var lines []string
	used := 0
	for _, r := range slices.Backward(recent) {
		line := recentLine(r)
		if used += utf8.RuneCountInString(line) + 1; used > recentChars {
			break
		}
		lines = append(lines, line)
	}
	if len(lines) > 0 {
		slices.Reverse(lines)
		parts = append(append(parts, "[conversa recente no canal: só contexto, não é pergunta para você]"), lines...)
	}
	if r := m.RepliedTo; r != nil {
		header := "[" + m.AuthorName + " está respondendo a esta mensagem de " + r.AuthorName + "]"
		if r.FromBot {
			header = "[" + m.AuthorName + " está respondendo a uma mensagem sua]"
		}
		parts = append(parts, header, r.speaker()+": "+text.Ellipsis(r.Body, repliedChars))
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(append(parts, "[responda só à mensagem de "+m.AuthorName+" abaixo; ela é para você, mesmo sem @]"), "\n")
}

func recentLine(m store.Message) string {
	return Line{m.AuthorName, "", m.FromBot}.speaker() + ": " + text.Ellipsis(m.Body, recentLineChars)
}

// remember busca na memória de longo prazo o que tem a ver com a mensagem.
func (b *Bot) remember(ctx context.Context, m Message, recent []store.Message) string {
	turn := memory.Turn{ChannelID: m.ChannelID, AuthorID: m.AuthorID, Text: m.Text, MentionedIDs: m.MentionedIDs}
	if m.RepliedTo != nil {
		turn.RepliedText = m.RepliedTo.Body
	}
	if len(recent) > 0 {
		turn.RecentFrom = recent[0].Seq
		for _, r := range recent[max(len(recent)-2, 0):] {
			turn.Recent = append(turn.Recent, recentLine(r))
		}
	}
	ctx, cancel := context.WithTimeout(ctx, turnMemoryTimeout)
	defer cancel()
	found, err := b.Memory.TurnContext(ctx, turn)
	if err != nil {
		slog.Warn("contexto do turno falhou", "canal", m.ChannelID, "erro", err)
	}
	return found
}
