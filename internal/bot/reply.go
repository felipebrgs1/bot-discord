package bot

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"github.com/felipebrgs1/bot-discord/internal/agent"
	"github.com/felipebrgs1/bot-discord/internal/media"
	"github.com/felipebrgs1/bot-discord/internal/text"
)

const (
	maxWaiting = 8
	// turnTimeout solta o canal se uma tool nunca voltar.
	turnTimeout = 30 * time.Minute
)

// Message é uma mensagem que o bot vai responder.
type Message struct {
	ChannelID, MessageID, AuthorID, AuthorName, Text string
	// ImageURLs e Files são os anexos da mensagem e da que ela responde.
	ImageURLs []string
	Files     []media.File
	RepliedTo *Line
	// MentionedIDs são as outras pessoas mencionadas.
	MentionedIDs []string
}

// Target é onde a resposta vai parar.
type Target interface {
	// Working mostra que a resposta está a caminho, até done.
	Working() (done func(ok bool))
	// Reply responde à mensagem; Send e SendFile só mandam no canal.
	Reply(text string) error
	Send(text string) error
	SendFile(path string) error
}

type job struct {
	message Message
	target  Target
}

// queue é a fila de um canal: uma resposta por vez, na ordem de chegada.
type queue struct {
	waiting   []job
	busy      bool
	lastReply time.Time
}

// Submit põe a mensagem na fila do canal; false se ela está cheia ou o bot está desligando.
func (b *Bot) Submit(m Message, target Target) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	q := b.queues[m.ChannelID]
	if q == nil {
		q = &queue{}
		b.queues[m.ChannelID] = q
	}
	if b.stopped || q.busy && len(q.waiting) >= maxWaiting {
		return false
	}
	q.waiting = append(q.waiting, job{m, target})
	if !q.busy {
		q.busy = true
		b.running.Go(func() { b.drain(q) })
	}
	return true
}

// Stop descarta o que espera na fila e aguarda, até o prazo, as respostas em andamento.
func (b *Bot) Stop(ctx context.Context) {
	b.mu.Lock()
	b.stopped = true
	for _, q := range b.queues {
		q.waiting = nil
	}
	b.mu.Unlock()
	done := make(chan struct{})
	go func() { b.running.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

func (b *Bot) drain(q *queue) {
	for {
		b.mu.Lock()
		if len(q.waiting) == 0 {
			q.busy = false
			b.mu.Unlock()
			return
		}
		next := q.waiting[0]
		q.waiting = q.waiting[1:]
		b.mu.Unlock()

		// O intervalo conta só da última resposta que deu certo.
		cooldown := time.Duration(b.Settings().Bot.ReplyCooldownMS) * time.Millisecond
		if !q.lastReply.IsZero() {
			time.Sleep(cooldown - time.Since(q.lastReply))
		}
		b.mu.Lock()
		stopped := b.stopped
		b.mu.Unlock()
		if stopped {
			return
		}
		if b.reply(next) {
			q.lastReply = time.Now()
		}
	}
}

// reply responde e entrega; o erro também vira mensagem no canal.
func (b *Bot) reply(j job) (ok bool) {
	m, target := j.message, j.target
	log := slog.With("canal", m.ChannelID, "mensagem", m.MessageID)
	done := target.Working()
	answer, err := b.answer(m)
	done(err == nil)
	if err == nil {
		for i, chunk := range text.SplitMessage(answer, text.DiscordMax) {
			if i == 0 {
				err = target.Reply(chunk)
			} else {
				err = target.Send(chunk)
			}
			if err != nil {
				break
			}
		}
	}
	b.Media.Deliver(m.ChannelID, target.SendFile)
	if err != nil {
		log.Warn("resposta falhou", "erro", err)
		if err := target.Reply(text.Cut("falhei aqui: "+err.Error(), text.DiscordMax/2)); err != nil {
			log.Warn("aviso de falha não entregue", "erro", err)
		}
		return false
	}
	log.Info("resposta entregue", "caracteres", len(answer))
	return true
}

func (b *Bot) answer(m Message) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), turnTimeout)
	defer cancel()
	b.setTurn(m)
	b.Judge.Take(m.ChannelID) // veredito que sobrou de um turno que falhou não cola nesta resposta

	images := b.Media.Images(ctx, m.ImageURLs)
	files := b.Media.TextFiles(ctx, m.Files)
	if m.Text == "" && len(images) > 0 && files == "" {
		m.Text = "(imagem anexada)"
	}
	m.Text = text.JoinNonEmpty("\n\n", m.Text, files)
	turn := agent.Turn{Context: b.turnContext(ctx, m), Images: images}
	turn.Text = text.JoinNonEmpty("\n", turnMessage(m), b.Judge.Prejudge(ctx, m.ChannelID, m.Text))

	reply, err := b.agent.Ask(ctx, m.ChannelID, b.isAdmin(m.AuthorID), func() string { return b.systemPrompt(ctx, m.ChannelID) }, turn)
	if err != nil {
		return "", err
	}
	reply = b.withEmotes(ctx, reply)
	return strings.Join(append([]string{reply}, b.Judge.Take(m.ChannelID)...), "\n\n"), nil
}
