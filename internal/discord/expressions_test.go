package discord

import (
	"reflect"
	"strings"
	"testing"

	"github.com/felipebrgs1/bot-discord/internal/bot"
	"github.com/felipebrgs1/bot-discord/internal/llm"
)

func TestExpressions(t *testing.T) {
	f, ctx := start(t), t.Context()
	f.api.emojis = `[{"id":"1","name":"caio","available":true},{"id":"2","name":"danca","animated":true,"available":true},{"id":"3","name":"perdido","available":false}]`
	f.api.stickers = `[{"id":"4","name":"gato","available":true}]`

	if got, err := f.Expressions(ctx, false); err != nil || !reflect.DeepEqual(got, []bot.Expression{{ID: "1", Name: "caio"}, {ID: "2", Name: "danca", Animated: true}}) {
		t.Error(got, err)
	}
	if got, err := f.Expressions(ctx, true); err != nil || !reflect.DeepEqual(got, []bot.Expression{{ID: "4", Name: "gato", Sticker: true}}) {
		t.Error(got, err)
	}

	png := llm.Image{MIME: "image/png", Data: []byte("png")}
	if err := f.AddExpression(ctx, "novo", false, png); err != nil {
		t.Error(err)
	}
	if body := f.api.bodies[0]; body["name"] != "novo" || body["image"] != "data:image/png;base64,cG5n" {
		t.Error(body)
	}
	if err := f.AddExpression(ctx, "da casa", true, llm.Image{MIME: "image/gif", Data: []byte("gif")}); err != nil {
		t.Error(err)
	}
	if body := f.api.bodies[1]; body["name"] != "da casa" || body["tags"] != "da casa" {
		t.Error(body)
	}
	emote, sticker := bot.Expression{ID: "1", Name: "caio"}, bot.Expression{ID: "4", Name: "gato", Sticker: true}
	for _, err := range []error{
		f.RenameExpression(ctx, emote, "kaio"), f.RenameExpression(ctx, sticker, "gata"),
		f.RemoveExpression(ctx, emote), f.RemoveExpression(ctx, sticker),
		f.React(ctx, "c1", "m1", "caio:1"), f.React(ctx, "c1", "m1", "🔥"),
	} {
		if err != nil {
			t.Error(err)
		}
	}
	if f.api.bodies[2]["name"] != "kaio" || f.api.bodies[3]["name"] != "gata" {
		t.Error(f.api.bodies[2:4])
	}
	if got, want := f.api.take(), []string{
		"POST /guilds/g/emojis", "POST /guilds/g/stickers +.gif", "PATCH /guilds/g/emojis/1", "PATCH /guilds/g/stickers/4",
		"DELETE /guilds/g/emojis/1", "DELETE /guilds/g/stickers/4",
		"PUT /channels/c1/messages/m1/reactions/caio:1/@me", "PUT /channels/c1/messages/m1/reactions/🔥/@me",
	}; !reflect.DeepEqual(got, want) {
		t.Errorf("%q", got)
	}

	f.api.refuse = "/stickers"
	if err := f.AddExpression(ctx, "cheio", true, png); err == nil || !strings.Contains(err.Error(), "não") || strings.Contains(err.Error(), "{") {
		t.Error("o motivo do Discord chega limpo ao modelo:", err)
	}
}
