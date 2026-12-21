package bot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/felipebrgs1/bot-discord/internal/store"
	"github.com/felipebrgs1/bot-discord/internal/text"
)

const (
	nudgeInterval = time.Minute
	nudgeHistory  = 30

	// MinNudge e MaxNudge são a faixa de minutos aceita pelo /cutucar.
	MinNudge = 5
	MaxNudge = 1440
)

// RunNudges puxa assunto nos canais parados até o contexto acabar: uma vez por
// silêncio, fora do horário de sossego.
func (b *Bot) RunNudges(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(nudgeInterval):
		}
		settings := b.Settings()
		if !settings.Nudge.Enabled {
			continue
		}
		for _, channelID := range settings.Discord.ChannelIDs {
			if err := b.nudgeIfIdle(ctx, channelID, settings.Nudge); err != nil {
				slog.Warn("cutucão falhou", "canal", channelID, "erro", err)
			}
		}
	}
}

func (b *Bot) nudgeIfIdle(ctx context.Context, channelID string, rules store.Nudge) error {
	history, err := b.Store.Latest(channelID, nudgeHistory)
	if err != nil {
		return err
	}
	due, err := nudgeDue(history, time.Now(), rules)
	if err != nil || !due || !b.markNudged(channelID, history) {
		return err
	}
	return b.nudge(ctx, channelID, fmt.Sprintf("O canal esta parado ha %d minutos.", rules.IdleMin), history)
}

// nudgeDue: o último humano falou há mais que o prazo e menos que o dobro dele
// (silêncio velho não conta depois de um reinício), o bot não falou depois do
// prazo e não é horário de sossego.
func nudgeDue(history []store.Message, now time.Time, rules store.Nudge) (bool, error) {
	last := lastHuman(history)
	if last < 0 {
		return false, nil
	}
	idle := time.Duration(rules.IdleMin) * time.Minute
	deadline := history[last].CreatedAt.Add(idle)
	if now.Before(deadline) || !now.Before(deadline.Add(idle)) {
		return false, nil
	}
	for _, m := range history[last:] {
		if m.FromBot && !m.CreatedAt.Before(deadline) {
			return false, nil
		}
	}
	zone, err := time.LoadLocation(rules.TimeZone)
	if err != nil {
		return false, err
	}
	hour, start, end := now.In(zone).Hour(), rules.QuietStartHour, rules.QuietEndHour
	quiet := hour >= start && hour < end
	if start > end { // atravessa a meia-noite
		quiet = hour >= start || hour < end
	}
	return !quiet, nil
}

func lastHuman(history []store.Message) int {
	for i := len(history) - 1; i >= 0; i-- {
		if !history[i].FromBot {
			return i
		}
	}
	return -1
}

// markNudged guarda o silêncio cutucado; false se já tinha sido. A fala do bot
// no histórico também marca, mas só chega depois do envio, e pode falhar.
func (b *Bot) markNudged(channelID string, history []store.Message) bool {
	last := lastHuman(history)
	if last < 0 {
		return true
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.nudged[channelID] == history[last].MessageID {
		return false
	}
	b.nudged[channelID] = history[last].MessageID
	return true
}

func (b *Bot) nudge(ctx context.Context, channelID, situation string, history []store.Message) error {
	slog.Info("cutucão", "canal", channelID)
	ask := "[aviso interno, ninguem escreveu isto] " + situation + `
Mande UMA mensagem curta para puxar assunto, no seu jeito, sem dizer que e automatico e sem marcar ninguem.
Responda so com o texto da mensagem.`
	var lines []string
	for _, m := range history[max(len(history)-recentMessages, 0):] {
		if !strings.HasPrefix(m.Body, "!") {
			lines = append(lines, m.AuthorName+": "+m.Body)
		}
	}
	if len(lines) > 0 {
		ask += "\nConversa recente:\n" + strings.Join(lines, "\n")
	}
	answer, err := b.agent.Once(ctx, b.systemPrompt(ctx, channelID), ask)
	if err != nil {
		return err
	}
	for _, chunk := range text.SplitMessage(b.withEmotes(ctx, answer), text.DiscordMax) {
		if err := b.Say(channelID, chunk); err != nil {
			return err
		}
	}
	return nil
}

// ConfigureNudge liga, desliga ou muda o tempo do cutucão (só admin); nil não
// mexe. Devolve o estado como ficou.
func (b *Bot) ConfigureNudge(authorID string, enabled *bool, minutes *int) (string, error) {
	if !b.isAdmin(authorID) {
		return "", errors.New("só o dono mexe no cutucão")
	}
	if minutes != nil {
		if *minutes < MinNudge || *minutes > MaxNudge {
			return "", fmt.Errorf("tempo entre %d e %d minutos", MinNudge, MaxNudge)
		}
		if err := b.Store.SetSetting("nudge.idle_min", *minutes); err != nil {
			return "", err
		}
	}
	if enabled != nil {
		if err := b.Store.SetSetting("nudge.enabled", *enabled); err != nil {
			return "", err
		}
	}
	nudge := b.Settings().Nudge
	if !nudge.Enabled {
		return "cutucão desligado.", nil
	}
	return fmt.Sprintf("cutucão ligado: puxo assunto depois de %d min de canal parado.", nudge.IdleMin), nil
}
