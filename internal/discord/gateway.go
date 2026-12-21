// Package discord liga o bot ao Discord: traduz mensagens e slash commands e
// entrega as respostas. As regras ficam no pacote bot.
package discord

import (
	"cmp"
	"context"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/felipebrgs1/bot-discord/internal/bot"
	"github.com/felipebrgs1/bot-discord/internal/media"
	"github.com/felipebrgs1/bot-discord/internal/store"
)

const (
	workingEmoji = "⏱️"
	doneEmoji    = "✅"
	errorEmoji   = "❌"
	// typingInterval: o "digitando" expira em 10 s.
	typingInterval = 9 * time.Second
	commandTimeout = 14 * time.Minute // a interação do Discord vale 15
)

// Gateway é a conexão com o Discord.
type Gateway struct {
	session *discordgo.Session
	bot     *bot.Bot
	working sync.WaitGroup

	mu    sync.Mutex
	lists map[string]gameList // canal → última lista do /lista, para os botões
}

func New(token string) (*Gateway, error) {
	s, err := discordgo.New("Bot " + token)
	if err != nil {
		return nil, err
	}
	// MessageContent é privilegiado: ligar "Message Content Intent" no portal de desenvolvedor.
	s.Identify.Intents = discordgo.IntentsGuilds | discordgo.IntentsGuildMessages | discordgo.IntentMessageContent
	// Um evento por vez, para o histórico sair na ordem do canal; o que demora vai para goroutine.
	s.SyncEvents = true
	// O padrão de 20 s é pouco para subir vídeo.
	s.Client = &http.Client{Timeout: 3 * time.Minute}
	return &Gateway{session: s, lists: map[string]gameList{}}, nil
}

// Open conecta e passa a atender com o bot.
func (g *Gateway) Open(b *bot.Bot) error {
	g.bot = b
	g.session.AddHandlerOnce(func(_ *discordgo.Session, r *discordgo.Ready) {
		slog.Info("conectado ao Discord", "usuario", r.User.String())
		g.working.Go(func() { g.registerCommands(r.User.ID) })
	})
	g.session.AddHandler(func(_ *discordgo.Session, m *discordgo.MessageCreate) { g.onMessage(m.Message) })
	g.session.AddHandler(func(_ *discordgo.Session, i *discordgo.InteractionCreate) {
		g.working.Go(func() { g.onInteraction(i.Interaction) })
	})
	return g.session.Open()
}

// Close para de receber e espera, até o prazo, os comandos em andamento.
func (g *Gateway) Close(ctx context.Context) {
	if err := g.session.Close(); err != nil {
		slog.Warn("desconexão do Discord", "erro", err)
	}
	done := make(chan struct{})
	go func() { g.working.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// Say manda texto num canal sem ser resposta a ninguém (cutucão).
func (g *Gateway) Say(channelID, text string) error {
	_, err := g.session.ChannelMessageSend(channelID, text)
	return err
}

func (g *Gateway) onMessage(m *discordgo.Message) {
	if m.Author == nil || !g.bot.Allowed(m.GuildID, m.ChannelID) {
		return
	}
	said := bot.Message{
		ChannelID: m.ChannelID, MessageID: m.ID, AuthorID: m.Author.ID, AuthorName: displayName(m.Member, m.Author),
		Text: strings.TrimSpace(g.cleanContent(m)), ImageURLs: imageURLs(m), Files: textFiles(m),
	}
	record := store.Message{
		ChannelID: said.ChannelID, MessageID: said.MessageID, AuthorID: said.AuthorID, AuthorName: said.AuthorName,
		Body: said.Text, FromBot: m.Author.Bot,
	}
	if len(said.ImageURLs) > 0 {
		record.Body += " [imagem]"
	}
	for _, f := range said.Files {
		record.Body += " [arquivo " + f.Name + "]"
	}
	if m.MessageReference != nil {
		record.ReplyTo = m.MessageReference.MessageID
	}
	g.bot.Record(record)
	if m.Author.Bot || m.Author.System || m.WebhookID != "" {
		return
	}
	if strings.HasPrefix(m.Content, "!") || strings.HasPrefix(m.Content, "/") {
		g.working.Go(func() {
			if ask := bot.Research(m.Content); ask != "" {
				said.Text = ask
				g.enqueue(m, said)
			} else if !g.command(m) {
				g.submit(m, said)
			}
		})
		return
	}
	g.submit(m, said)
}

// command trata comando de texto; false se a mensagem não é um.
func (g *Gateway) command(m *discordgo.Message) bool {
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	reply := target{g.session, m}
	done := func(bool) {}
	if strings.TrimSpace(m.Content) == "!noticias" { // demora: sem sinal, a pessoa pede de novo
		done = reply.Working()
	}
	answer, handled := g.bot.Command(ctx, m.ChannelID, m.Author.ID, m.Content)
	done(answer == "")
	if answer != "" {
		if err := reply.Reply(answer); err != nil {
			slog.Warn("resposta de comando não entregue", "canal", m.ChannelID, "erro", err)
		}
	}
	return handled
}

// submit só leva para a fila a mensagem que chama o bot: menção (@everyone conta) ou resposta a ele.
func (g *Gateway) submit(m *discordgo.Message, said bot.Message) {
	me := g.session.State.User.ID
	replied := m.ReferencedMessage
	mentioned := m.MentionEveryone || slices.ContainsFunc(m.Mentions, func(u *discordgo.User) bool { return u.ID == me })
	if mentioned || replied != nil && replied.Author != nil && replied.Author.ID == me {
		g.enqueue(m, said)
	}
}

// enqueue junta à mensagem o que veio na respondida e a põe na fila do canal.
func (g *Gateway) enqueue(m *discordgo.Message, said bot.Message) {
	replied := m.ReferencedMessage
	if replied != nil && replied.Author == nil {
		replied = nil
	}
	for _, u := range m.Mentions {
		if !u.Bot && u.ID != m.Author.ID {
			said.MentionedIDs = append(said.MentionedIDs, u.ID)
		}
	}
	// Só imagem da própria mensagem e da respondida: foto antiga do canal não vira assunto.
	if replied != nil {
		images := imageURLs(replied)
		body := g.cleanContent(replied)
		if body == "" && len(images) > 0 {
			body = "[imagem]"
		}
		if body != "" {
			said.RepliedTo = &bot.Line{AuthorName: displayName(replied.Member, replied.Author), Body: body, FromBot: replied.Author.ID == g.session.State.User.ID}
		}
		said.ImageURLs = unique(append(said.ImageURLs, images...))
		said.Files = append(said.Files, textFiles(replied)...)
	}
	if !g.bot.Submit(said, target{g.session, m}) {
		slog.Warn("fila cheia: mensagem descartada", "canal", m.ChannelID, "mensagem", m.ID)
	}
}

// displayName: apelido no servidor > nome global > usuário.
func displayName(member *discordgo.Member, user *discordgo.User) string {
	if member != nil && member.Nick != "" {
		return member.Nick
	}
	return user.DisplayName()
}

// cleanContent troca as menções por nomes (@nome, #canal, @cargo).
func (g *Gateway) cleanContent(m *discordgo.Message) string {
	clean := *m
	for _, u := range m.Mentions {
		member, _ := g.session.State.Member(m.GuildID, u.ID)
		name := "@" + displayName(member, u)
		clean.Content = strings.NewReplacer("<@"+u.ID+">", name, "<@!"+u.ID+">", name).Replace(clean.Content)
	}
	content, _ := clean.ContentWithMoreMentionsReplaced(g.session) // no erro vem o que deu para trocar
	return content
}

// imageURLs são as imagens da mensagem: anexos, stickers e capas de embed, até o teto do turno.
func imageURLs(m *discordgo.Message) []string {
	var urls []string
	for _, a := range m.Attachments {
		path, _, _ := strings.Cut(a.URL, "?")
		extension := strings.ToLower(filepath.Ext(path))
		if strings.HasPrefix(a.ContentType, "image/") || slices.Contains([]string{".png", ".jpg", ".jpeg", ".gif", ".webp"}, extension) {
			urls = append(urls, a.URL)
		}
	}
	for _, s := range m.StickerItems {
		switch s.FormatType {
		case discordgo.StickerFormatTypeLottie: // animação em JSON
		case discordgo.StickerFormatTypeGIF:
			urls = append(urls, "https://media.discordapp.net/stickers/"+s.ID+".gif")
		default:
			urls = append(urls, "https://cdn.discordapp.com/stickers/"+s.ID+".png")
		}
	}
	for _, e := range m.Embeds {
		if e.Thumbnail != nil {
			urls = append(urls, e.Thumbnail.URL)
		}
		if e.Image != nil {
			urls = append(urls, e.Image.URL)
		}
	}
	return unique(urls)
}

func unique(urls []string) []string {
	var out []string
	for _, u := range urls {
		if u != "" && !slices.Contains(out, u) && len(out) < media.MaxImages {
			out = append(out, u)
		}
	}
	return out
}

func textFiles(m *discordgo.Message) []media.File {
	var files []media.File
	for _, a := range m.Attachments {
		if media.IsText(a.Filename, a.ContentType) {
			files = append(files, media.File{Name: a.Filename, URL: a.URL})
		}
	}
	return files
}

// target responde a uma mensagem do canal.
type target struct {
	session *discordgo.Session
	message *discordgo.Message
}

// Working reage com ⏱️ e mostra "digitando"; no fim troca por ✅ ou ❌. Sem
// permissão para reagir, a resposta segue.
func (t target) Working() func(ok bool) {
	channelID, messageID := t.message.ChannelID, t.message.ID
	attempt := func(what string, err error) {
		if err != nil {
			slog.Debug(what, "canal", channelID, "erro", err)
		}
	}
	attempt("reação", t.session.MessageReactionAdd(channelID, messageID, workingEmoji))
	stop := make(chan struct{})
	go func() {
		for {
			attempt("digitando", t.session.ChannelTyping(channelID))
			select {
			case <-stop:
				return
			case <-time.After(typingInterval):
			}
		}
	}()
	return func(ok bool) {
		close(stop)
		attempt("reação", t.session.MessageReactionRemove(channelID, messageID, workingEmoji, "@me"))
		emoji := doneEmoji
		if !ok {
			emoji = errorEmoji
		}
		attempt("reação", t.session.MessageReactionAdd(channelID, messageID, emoji))
	}
}

func (t target) send(m *discordgo.MessageSend) error {
	_, err := t.session.ChannelMessageSendComplex(t.message.ChannelID, m)
	return err
}

// Reply responde à mensagem; se ela foi apagada, manda no canal mesmo assim.
func (t target) Reply(text string) error {
	return t.send(&discordgo.MessageSend{Content: text, Reference: t.message.SoftReference()})
}

func (t target) Send(text string) error { return t.send(&discordgo.MessageSend{Content: text}) }

func (t target) SendFile(path string) error {
	return withFile(path, func(f *discordgo.File) error {
		return t.send(&discordgo.MessageSend{Files: []*discordgo.File{f}})
	})
}

func withFile(path string, send func(*discordgo.File) error) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return send(&discordgo.File{Name: filepath.Base(path), Reader: f})
}

// userOf é quem usou o comando; em servidor o usuário vem dentro do membro.
func userOf(i *discordgo.Interaction) *discordgo.User {
	if i.Member != nil {
		return i.Member.User
	}
	return cmp.Or(i.User, &discordgo.User{})
}
