package bot

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/felipebrgs1/bot-discord/internal/agent"
	"github.com/felipebrgs1/bot-discord/internal/llm"
)

// fakeGuild é um servidor em memória; log guarda o que foi pedido.
type fakeGuild struct {
	list []Expression
	log  []string
	err  error
}

func (f *fakeGuild) Expressions(_ context.Context, sticker bool) ([]Expression, error) {
	var out []Expression
	for _, e := range f.list {
		if e.Sticker == sticker {
			out = append(out, e)
		}
	}
	return out, f.err
}
func (f *fakeGuild) AddExpression(_ context.Context, name string, sticker bool, image llm.Image) error {
	f.log = append(f.log, fmt.Sprintf("add %s %v %s", name, sticker, image.MIME))
	return f.err
}
func (f *fakeGuild) RenameExpression(_ context.Context, e Expression, name string) error {
	f.log = append(f.log, "rename "+e.ID+" "+name)
	return f.err
}
func (f *fakeGuild) RemoveExpression(_ context.Context, e Expression) error {
	f.log = append(f.log, "remove "+e.ID)
	return f.err
}
func (f *fakeGuild) React(_ context.Context, channelID, messageID, emoji string) error {
	f.log = append(f.log, "react "+channelID+" "+messageID+" "+emoji)
	return f.err
}

func (f *fakeGuild) take() string {
	log := strings.Join(f.log, "|")
	f.log = nil
	return log
}

func newGuild() *fakeGuild {
	return &fakeGuild{list: []Expression{
		{ID: "1", Name: "caio"}, {ID: "2", Name: "danca", Animated: true}, {ID: "3", Name: "gato", Sticker: true},
	}}
}

func TestEmotesInReplies(t *testing.T) {
	guild := newGuild()
	m := &fakeModel{}
	b := newBot(t, m, func(d *Deps) { d.Guild = guild })
	reply := func(said string) string {
		t.Helper()
		m.chat = func(int, llm.Request) (llm.Reply, error) { return say(said), nil }
		got, err := b.answer(message("1", "oi"))
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	for said, want := range map[string]string{
		"boa :caio: e :danca:":          "boa <:caio:1> e <a:danca:2>",
		"já pronto <:caio:1>":           "já pronto <:caio:1>",
		"às 12:30:45 :naoexiste:":       "às 12:30:45 :naoexiste:",
		"código `:caio:` fica":          "código `:caio:` fica",
		"```\n:caio:\n```\nfora :caio:": "```\n:caio:\n```\nfora <:caio:1>",
	} {
		if got := reply(said); got != want {
			t.Errorf("%q virou %q; quero %q", said, got, want)
		}
	}
	system := m.got[0].Messages[0].Text
	if !strings.Contains(system, ":caio: :danca:") || strings.Contains(system, "gato") {
		t.Error("o modelo precisa conhecer os emotes, e só eles:", system)
	}
	guild.err = errors.New("fora do ar")
	if got := reply("boa :caio:"); got != "boa :caio:" {
		t.Error("sem a lista a resposta segue como veio", got)
	}
}

func TestReactTool(t *testing.T) {
	guild := newGuild()
	b := newBot(t, &fakeModel{}, func(d *Deps) { d.Guild = guild })
	for emoji, want := range map[string]string{
		"caio": "react c1 t caio:1", ":danca:": "react c1 t danca:2", "🔥": "react c1 t 🔥", "<:fora:55>": "react c1 t fora:55",
	} {
		if out := runTool(t, b, "ana", "react", fmt.Sprintf(`{"emoji":%q}`, emoji)); strings.HasPrefix(out, "erro") || guild.take() != want {
			t.Error(emoji, out)
		}
	}
	if out := runTool(t, b, "ana", "react", `{"emoji":"sumido"}`); !strings.HasPrefix(out, "erro") || guild.take() != "" {
		t.Error("emote que não existe é erro", out)
	}
}

func TestEmotesTool(t *testing.T) {
	guild := newGuild()
	b := newBot(t, &fakeModel{}, func(d *Deps) { d.Guild = guild })
	refused := func(author, args string) {
		t.Helper()
		if out := runTool(t, b, author, "emotes", args); !strings.HasPrefix(out, "erro") || guild.take() != "" {
			t.Errorf("%s devia ser recusado: %s", args, out)
		}
	}
	if out := runTool(t, b, "ana", "emotes", `{"action":"list"}`); !strings.Contains(out, "caio") || !strings.Contains(out, "gato") || !strings.Contains(out, "danca") {
		t.Error(out)
	}
	t.Run("só o admin remove e renomeia", func(t *testing.T) {
		refused("ana", `{"action":"remove","name":"caio"}`)
		refused("ana", `{"action":"rename","name":"caio","new_name":"kaio"}`)
		runTool(t, b, "dono", "emotes", `{"action":"remove","name":":CAIO:"}`)
		runTool(t, b, "dono", "emotes", `{"action":"remove","kind":"sticker","name":"gato"}`)
		runTool(t, b, "dono", "emotes", `{"action":"rename","name":"caio","new_name":"kaio"}`)
		if got := guild.take(); got != "remove 1|remove 3|rename 1 kaio" {
			t.Error(got)
		}
		refused("dono", `{"action":"remove","name":"gato"}`) // é sticker, não emote
		refused("dono", `{"action":"rename","name":"caio","new_name":"com espaço"}`)
		guild.list = append(guild.list, Expression{ID: "9", Name: "caio"})
		refused("dono", `{"action":"remove","name":"caio"}`) // dois com o mesmo nome: qual?
		guild.list = guild.list[:3]
	})
	t.Run("add", func(t *testing.T) {
		refused("ana", `{"action":"add","name":"novo"}`)              // sem imagem
		refused("ana", `{"action":"add","name":"caio"}`)              // já existe
		refused("ana", `{"action":"add","name":"a b"}`)               // nome inválido
		refused("ana", `{"action":"voa","name":"novo"}`)              // ação desconhecida
		refused("ana", `{"action":"add","kind":"gif","name":"novo"}`) // tipo desconhecido
		if _, err := exec.LookPath("ffmpeg"); err != nil {
			t.Skip("sem ffmpeg")
		}
		png, err := exec.Command("ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=size=300x200", "-frames:v", "1", "-f", "image2pipe", "-c:v", "png", "-").Output()
		if err != nil {
			t.Fatal(err)
		}
		var asked []string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			asked = append(asked, r.URL.Path)
			if r.URL.Path == "/texto" {
				w.Header().Set("Content-Type", "text/html")
			}
			w.Write(png)
		}))
		defer server.Close()
		refused("ana", `{"action":"add","name":"novo","image":"`+server.URL+`/texto"}`)
		if out := runTool(t, b, "ana", "emotes", `{"action":"add","name":"novo","image":"`+server.URL+`/link"}`); !strings.Contains(out, ":novo:") {
			t.Error(out)
		}
		b.Media.Save("c1", "gerada.png", png)
		b.setTurn(Message{ChannelID: "c1", ImageURLs: []string{server.URL + "/um", server.URL + "/dois"}})
		tools := b.tools("c1", false)
		emotes := tools[slices.IndexFunc(tools, func(tool agent.Tool) bool { return tool.Name == "emotes" })]
		for _, args := range []string{
			`{"action":"add","name":"anexo"}`, `{"action":"add","name":"segundo","image":"2"}`,
			`{"action":"add","kind":"sticker","name":"da casa","image":"gerada"}`,
		} {
			if _, err := emotes.Run(ctx, []byte(args)); err != nil {
				t.Error(args, err)
			}
		}
		if _, err := emotes.Run(ctx, []byte(`{"action":"add","name":"tres","image":"3"}`)); err == nil {
			t.Error("não há terceira imagem")
		}
		if got := strings.Join(asked, " "); got != "/texto /link /um /dois" {
			t.Error(got)
		}
		if got := guild.take(); got != "add novo false image/png|add anexo false image/png|add segundo false image/png|add da casa true image/png" {
			t.Error(got)
		}
	})
	t.Run("código de emote de outro servidor vira o endereço da imagem", func(t *testing.T) {
		for code, want := range map[string]string{
			"<:x:55>": "https://cdn.discordapp.com/emojis/55.png", "<a:x:56>": "https://cdn.discordapp.com/emojis/56.gif",
		} {
			if got := emoteURL(code); got != want {
				t.Error(got)
			}
		}
	})
}

func TestToolMarks(t *testing.T) {
	guild := newGuild()
	m := &fakeModel{image: llm.Image{MIME: "image/png", Data: []byte("x")}}
	b := newBot(t, m, func(d *Deps) { d.Guild = guild; d.VPSHost, d.VPSKeyDir = "ubuntu@10.0.0.1", "/chaves" })

	calls := []llm.Reply{
		call("generate_image", `{"prompt":"um gato"}`), call("generate_image", `{"prompt":"outro"}`),
		call("bash", `{"command":"true"}`), call("emotes", `{"action":"list"}`), say("pronto"),
	}
	m.chat = func(n int, _ llm.Request) (llm.Reply, error) { return calls[(n-1)%len(calls)], nil }
	for _, id := range []string{"1", "2"} {
		said := message(id, "faz")
		said.AuthorID = "dono"
		ask(b, said)
		if got, want := guild.take(), "react c1 "+id+" ☁️|react c1 "+id+" 💻"; got != want {
			t.Errorf("uma reação por assunto em cada mensagem: %q; quero %q", got, want)
		}
	}

	t.Run("sem poder reagir a tool roda igual", func(t *testing.T) {
		guild.err = errors.New("sem permissão")
		if got := runTool(t, b, "dono", "bash", `{"command":"echo oi"}`); !strings.Contains(got, "oi") || strings.HasPrefix(got, "erro") {
			t.Error(got)
		}
	})
	t.Run("toda marca é de uma tool que existe", func(t *testing.T) {
		tools := b.tools("c1", true)
		for name := range toolMarks {
			if !slices.ContainsFunc(tools, func(tool agent.Tool) bool { return tool.Name == name }) {
				t.Error(name)
			}
		}
	})
}
