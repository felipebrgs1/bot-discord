package discord

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/felipebrgs1/bot-discord/internal/bot"
	"github.com/felipebrgs1/bot-discord/internal/games"
	"github.com/felipebrgs1/bot-discord/internal/media"
	"github.com/felipebrgs1/bot-discord/internal/store"
	"github.com/felipebrgs1/bot-discord/internal/text"
)

const (
	magnetPrefix = "skr:"
	listTTL      = 15 * time.Minute
)

type gameList struct {
	hits []games.Hit
	at   time.Time
}

func slashCommands() []*discordgo.ApplicationCommand {
	option := func(kind discordgo.ApplicationCommandOptionType, name, description string) *discordgo.ApplicationCommandOption {
		return &discordgo.ApplicationCommandOption{Type: kind, Name: name, Description: description}
	}
	required := func(maxLength int, name, description string) *discordgo.ApplicationCommandOption {
		o := option(discordgo.ApplicationCommandOptionString, name, description)
		o.Required, o.MaxLength = true, maxLength
		return o
	}
	minutes := option(discordgo.ApplicationCommandOptionInteger, "minutos", "Minutos de canal parado antes de puxar assunto")
	minutes.MinValue, minutes.MaxValue = new(float64(bot.MinNudge)), bot.MaxNudge
	command := func(name, description string, options ...*discordgo.ApplicationCommandOption) *discordgo.ApplicationCommand {
		return &discordgo.ApplicationCommand{Name: name, Description: description, Options: options}
	}
	return []*discordgo.ApplicationCommand{
		command("lista", "Gera o link de pesquisa do jogo no Skidrow Reloaded",
			required(200, "jogo", "Nome do jogo com espaços, ex.: the sims")),
		command("baixar", "Baixa o vídeo na maior resolução que cabe em 20 MB (mínimo 240p)",
			option(discordgo.ApplicationCommandOptionString, "url", "Link do vídeo (X/Twitter, TikTok, Instagram, Twitch ou Kick)"),
			option(discordgo.ApplicationCommandOptionAttachment, "arquivo", "Vídeo anexado: envio comprimido se passar de 20 MB")),
		// O pedido volta como texto da resposta: teto abaixo dos 2000 do Discord.
		command("gerar", "Gera uma imagem a partir de uma descrição",
			required(1500, "prompt", "Descrição da imagem: assunto, estilo, cores, texto")),
		command("recomendar", "Recomenda jogos a partir da biblioteca de um perfil da Steam",
			required(200, "perfil", "Link do perfil, ex.: https://steamcommunity.com/id/seunome")),
		command("cutucar", "Liga/desliga o puxa-assunto em canal parado e troca o tempo; sem opções mostra o estado",
			option(discordgo.ApplicationCommandOptionBoolean, "ligado", "Liga (true) ou desliga (false) o cutucão"), minutes),
	}
}

// registerCommands publica os comandos na guild (na hora) ou, sem guild
// configurada, em todas (leva até uma hora).
func (g *Gateway) registerCommands(appID string) {
	if _, err := g.session.ApplicationCommandBulkOverwrite(appID, g.bot.Settings().Discord.GuildID, slashCommands()); err != nil {
		slog.Error("slash commands não registrados", "erro", err)
		return
	}
	slog.Info("slash commands registrados")
}

// request é um comando ou botão em atendimento.
type request struct {
	*discordgo.Interaction
	session *discordgo.Session
	options map[string]*discordgo.ApplicationCommandInteractionDataOption
}

func (r request) text(name string) string {
	if o := r.options[name]; o != nil {
		return strings.TrimSpace(o.StringValue())
	}
	return ""
}

// whisper responde só para quem pediu.
func (r request) whisper(content string) {
	err := r.session.InteractionRespond(r.Interaction, &discordgo.InteractionResponse{
		Type: discordgo.InteractionResponseChannelMessageWithSource,
		Data: &discordgo.InteractionResponseData{Content: content, Flags: discordgo.MessageFlagsEphemeral},
	})
	if err != nil {
		slog.Warn("resposta de comando não entregue", "canal", r.ChannelID, "erro", err)
	}
}

func (r request) answer(edit *discordgo.WebhookEdit) error {
	_, err := r.session.InteractionResponseEdit(r.Interaction, edit)
	return err
}

func (r request) say(content string) error {
	return r.answer(&discordgo.WebhookEdit{Content: &content})
}

func (g *Gateway) onInteraction(i *discordgo.Interaction) {
	r := request{Interaction: i, session: g.session, options: map[string]*discordgo.ApplicationCommandInteractionDataOption{}}
	switch i.Type {
	case discordgo.InteractionMessageComponent:
		if !g.bot.Allowed(i.GuildID, i.ChannelID) {
			r.whisper("comando indisponível neste canal.")
			return
		}
		g.magnet(r, i.MessageComponentData().CustomID)
	case discordgo.InteractionApplicationCommand:
		if !g.bot.Allowed(i.GuildID, i.ChannelID) {
			r.whisper("comando indisponível neste canal.")
			return
		}
		data := i.ApplicationCommandData()
		for _, o := range data.Options {
			r.options[o.Name] = o
		}
		switch data.Name {
		case "lista":
			g.listGames(r)
		case "baixar":
			g.download(r, data)
		case "gerar":
			g.draw(r)
		case "recomendar":
			g.recommend(r)
		case "cutucar":
			g.nudge(r)
		}
	}
}

// slow atende o que passa dos 3 s do Discord: avisa que está pensando, guarda o
// pedido no histórico e mostra o erro no lugar da resposta.
func (g *Gateway) slow(r request, body string, work func(ctx context.Context) error) {
	err := r.session.InteractionRespond(r.Interaction, &discordgo.InteractionResponse{Type: discordgo.InteractionResponseDeferredChannelMessageWithSource})
	if err != nil {
		slog.Warn("comando não aceito pelo Discord", "canal", r.ChannelID, "erro", err)
		return
	}
	m := g.messageOf(r, body)
	g.bot.Record(store.Message{ChannelID: m.ChannelID, MessageID: m.MessageID, AuthorID: m.AuthorID, AuthorName: m.AuthorName, Body: body})
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	if err := work(ctx); err != nil {
		slog.Warn("comando falhou", "canal", r.ChannelID, "comando", body, "erro", err)
		if err := r.say(text.Cut("não rolou: "+err.Error(), text.DiscordMax/2)); err != nil {
			slog.Warn("resposta de comando não entregue", "canal", r.ChannelID, "erro", err)
		}
	}
}

func (g *Gateway) messageOf(r request, body string) bot.Message {
	user := userOf(r.Interaction)
	return bot.Message{ChannelID: r.ChannelID, MessageID: r.ID, AuthorID: user.ID, AuthorName: displayName(r.Member, user), Text: body}
}

// deliver manda os arquivos prontos do canal: o primeiro na resposta (com o
// texto, se houver), os outros em seguida.
func (g *Gateway) deliver(r request, content string) error {
	sent := false
	g.bot.Media.Deliver(r.ChannelID, func(path string) error {
		return withFile(path, func(f *discordgo.File) error {
			files := []*discordgo.File{f}
			var err error
			if sent {
				_, err = r.session.FollowupMessageCreate(r.Interaction, true, &discordgo.WebhookParams{Files: files})
			} else {
				err = r.answer(&discordgo.WebhookEdit{Content: &content, Files: files})
				sent = err == nil
			}
			return err
		})
	})
	if !sent {
		return errors.New("o Discord recusou o anexo")
	}
	return nil
}

// nudge responde só para quem pediu e fica fora do histórico: não conta como fala no canal.
func (g *Gateway) nudge(r request) {
	var enabled *bool
	var minutes *int
	if o := r.options["ligado"]; o != nil {
		enabled = new(o.BoolValue())
	}
	if o := r.options["minutos"]; o != nil {
		minutes = new(int(o.IntValue()))
	}
	answer, err := g.bot.ConfigureNudge(userOf(r.Interaction).ID, enabled, minutes)
	if err != nil {
		answer = err.Error() + "."
	}
	r.whisper(answer)
}

func (g *Gateway) download(r request, data discordgo.ApplicationCommandInteractionData) {
	url := r.text("url")
	var file *discordgo.MessageAttachment
	if o := r.options["arquivo"]; o != nil && data.Resolved != nil {
		id, _ := o.Value.(string)
		file = data.Resolved.Attachments[id]
	}
	switch {
	case file == nil && url == "":
		r.whisper("manda um link ou anexa um vídeo no /baixar.")
	case file != nil && url != "":
		r.whisper("manda só um: link ou arquivo.")
	case file != nil:
		g.slow(r, "/baixar [arquivo "+file.Filename+"]", func(ctx context.Context) error {
			attachment := media.Attachment{URL: file.URL, Name: file.Filename, ContentType: file.ContentType, Size: int64(file.Size)}
			if _, err := g.bot.Media.FitAttachment(ctx, attachment, r.ChannelID); err != nil {
				return err
			}
			return g.deliver(r, "")
		})
	default:
		g.slow(r, "/baixar "+url, func(ctx context.Context) error {
			if _, err := g.bot.Media.Download(ctx, url, r.ChannelID); err != nil {
				return err
			}
			return g.deliver(r, "")
		})
	}
}

func (g *Gateway) draw(r request) {
	wish := r.text("prompt")
	g.slow(r, "/gerar "+wish, func(ctx context.Context) error {
		if err := g.bot.Draw(ctx, g.messageOf(r, wish)); err != nil {
			return err
		}
		return g.deliver(r, wish)
	})
}

func (g *Gateway) recommend(r request) {
	profile := r.text("perfil")
	g.slow(r, "/recomendar "+profile, func(ctx context.Context) error {
		answer, err := g.bot.Recommend(ctx, r.ChannelID, displayName(r.Member, userOf(r.Interaction)), profile)
		if err != nil {
			return err
		}
		for i, chunk := range text.SplitMessage(answer, text.DiscordMax) {
			if i == 0 {
				err = r.say(chunk)
			} else {
				_, err = r.session.FollowupMessageCreate(r.Interaction, true, &discordgo.WebhookParams{Content: chunk})
			}
			if err != nil {
				return err
			}
		}
		return nil
	})
}

func (g *Gateway) listGames(r request) {
	name := r.text("jogo")
	g.slow(r, "/lista "+name, func(ctx context.Context) error {
		found, err := g.bot.Games.Search(ctx, name)
		if err != nil {
			return err
		}
		if len(found.Hits) == 0 {
			return r.say(found.Text())
		}
		g.mu.Lock()
		g.lists[r.ChannelID] = gameList{found.Hits, time.Now()}
		g.mu.Unlock()
		embed, buttons := listMessage(found)
		return r.answer(&discordgo.WebhookEdit{Embeds: &[]*discordgo.MessageEmbed{embed}, Components: &[]discordgo.MessageComponent{buttons}})
	})
}

// magnet atende os botões 1/2/3 da última lista do canal.
func (g *Gateway) magnet(r request, buttonID string) {
	number, ok := strings.CutPrefix(buttonID, magnetPrefix)
	if !ok {
		return
	}
	at, err := strconv.Atoi(number)
	g.mu.Lock()
	list := g.lists[r.ChannelID]
	g.mu.Unlock()
	if err != nil || at < 0 || at >= len(list.hits) || time.Since(list.at) > listTTL {
		r.whisper("lista expirou — rode /lista de novo.")
		return
	}
	title := fmt.Sprintf("%d. %s", at+1, list.hits[at].Title)
	g.slow(r, "magnet "+title, func(ctx context.Context) error {
		link, err := g.bot.Games.Magnet(ctx, list.hits[at].URL)
		if err != nil {
			return err
		}
		return r.say(title + "\n" + link)
	})
}

// listMessage é o cartão do /lista: capa, os 3 primeiros com link e um botão por jogo.
func listMessage(found games.Results) (*discordgo.MessageEmbed, discordgo.ActionsRow) {
	name := text.Ellipsis(found.Name, 200)
	embed := &discordgo.MessageEmbed{
		Title: "🎮 " + name, Color: gameColor(name), Timestamp: time.Now().Format(time.RFC3339),
		Footer: &discordgo.MessageEmbedFooter{Text: "Top 3 · Skidrow Reloaded"},
	}
	if found.CorrectedFrom != "" {
		embed.Footer.Text = "Corrigido: " + found.CorrectedFrom + " → " + name + " · " + embed.Footer.Text
	}
	if cover := found.Hits[0].Cover; cover != "" {
		embed.Image = &discordgo.MessageEmbedImage{URL: cover}
	}
	var buttons discordgo.ActionsRow
	for i, h := range found.Hits {
		embed.Fields = append(embed.Fields, &discordgo.MessageEmbedField{
			Name: fmt.Sprintf("%d. %s", i+1, text.Ellipsis(h.Title, 200)), Value: "[🔗 Ver página](" + h.URL + ")",
		})
		buttons.Components = append(buttons.Components, discordgo.Button{
			Label: strconv.Itoa(i + 1), Style: discordgo.PrimaryButton, CustomID: magnetPrefix + strconv.Itoa(i),
		})
	}
	return embed, buttons
}

// gameColor dá a cada nome uma cor viva e sempre igual: o matiz sai do nome,
// com 70% de saturação e 50% de luz.
func gameColor(name string) int {
	hue := 0
	for _, r := range name {
		hue = (hue*31 + int(r)) % 360
	}
	channel := func(n float64) int {
		k := math.Mod(n+float64(hue)/30, 12)
		return int(math.Round(255 * (0.5 - 0.35*max(-1, min(k-3, 9-k, 1)))))
	}
	return channel(0)<<16 | channel(8)<<8 | channel(4)
}
