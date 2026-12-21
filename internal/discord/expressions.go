package discord

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"strings"

	"github.com/bwmarrin/discordgo"

	"github.com/felipebrgs1/bot-discord/internal/bot"
	"github.com/felipebrgs1/bot-discord/internal/llm"
)

// Sem repetir no limite de pedidos: o de emotes pode durar uma hora, e a resposta ficaria presa.
func requestOptions(ctx context.Context) []discordgo.RequestOption {
	return []discordgo.RequestOption{discordgo.WithContext(ctx), discordgo.WithRetryOnRatelimit(false)}
}

// reason deixa só a mensagem do Discord; o erro da biblioteca traz o JSON inteiro.
func reason(err error) error {
	var rest *discordgo.RESTError
	if errors.As(err, &rest) && rest.Message != nil && rest.Message.Message != "" {
		return fmt.Errorf("o Discord recusou: %s", rest.Message.Message)
	}
	return err
}

func (g *Gateway) guildID() string { return g.bot.Settings().Discord.GuildID }

// Expressions lista os emotes ou os stickers que o servidor pode usar agora.
func (g *Gateway) Expressions(ctx context.Context, sticker bool) ([]bot.Expression, error) {
	guildID := g.guildID()
	var out []bot.Expression
	if !sticker {
		emojis, err := g.session.GuildEmojis(guildID, requestOptions(ctx)...)
		for _, e := range emojis {
			if e.Available {
				out = append(out, bot.Expression{ID: e.ID, Name: e.Name, Animated: e.Animated})
			}
		}
		return out, reason(err)
	}
	url := discordgo.EndpointGuildStickers(guildID)
	raw, err := g.session.RequestWithBucketID(http.MethodGet, url, nil, url, requestOptions(ctx)...)
	if err != nil {
		return nil, reason(err)
	}
	var stickers []discordgo.Sticker
	if err := json.Unmarshal(raw, &stickers); err != nil {
		return nil, err
	}
	for _, s := range stickers {
		if s.Available {
			out = append(out, bot.Expression{ID: s.ID, Name: s.Name, Sticker: true})
		}
	}
	return out, nil
}

func (g *Gateway) AddExpression(ctx context.Context, name string, sticker bool, image llm.Image) error {
	guildID := g.guildID()
	if !sticker {
		_, err := g.session.GuildEmojiCreate(guildID, &discordgo.EmojiParams{
			Name: name, Image: "data:" + image.MIME + ";base64," + base64.StdEncoding.EncodeToString(image.Data),
		}, requestOptions(ctx)...)
		return reason(err)
	}
	// O discordgo não cria sticker: o formulário é montado aqui.
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	form.WriteField("name", name)
	form.WriteField("description", "")
	form.WriteField("tags", name)
	part, err := form.CreatePart(textproto.MIMEHeader{
		"Content-Disposition": {`form-data; name="file"; filename="sticker.` + strings.TrimPrefix(image.MIME, "image/") + `"`},
		"Content-Type":        {image.MIME},
	})
	if err != nil {
		return err
	}
	part.Write(image.Data)
	if err := form.Close(); err != nil {
		return err
	}
	url := discordgo.EndpointGuildStickers(guildID)
	_, err = g.session.RequestWithLockedBucket(http.MethodPost, url, form.FormDataContentType(), body.Bytes(),
		g.session.Ratelimiter.LockBucket(url), 0, requestOptions(ctx)...)
	return reason(err)
}

func (g *Gateway) RenameExpression(ctx context.Context, e bot.Expression, name string) error {
	var err error
	if e.Sticker {
		url := discordgo.EndpointGuildSticker(g.guildID(), e.ID)
		_, err = g.session.RequestWithBucketID(http.MethodPatch, url, map[string]string{"name": name}, url, requestOptions(ctx)...)
	} else {
		_, err = g.session.GuildEmojiEdit(g.guildID(), e.ID, &discordgo.EmojiParams{Name: name}, requestOptions(ctx)...)
	}
	return reason(err)
}

func (g *Gateway) RemoveExpression(ctx context.Context, e bot.Expression) error {
	if e.Sticker {
		url := discordgo.EndpointGuildSticker(g.guildID(), e.ID)
		_, err := g.session.RequestWithBucketID(http.MethodDelete, url, nil, url, requestOptions(ctx)...)
		return reason(err)
	}
	return reason(g.session.GuildEmojiDelete(g.guildID(), e.ID, requestOptions(ctx)...))
}

func (g *Gateway) React(ctx context.Context, channelID, messageID, emoji string) error {
	return reason(g.session.MessageReactionAdd(channelID, messageID, emoji, requestOptions(ctx)...))
}
