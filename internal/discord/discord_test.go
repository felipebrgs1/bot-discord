package discord

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"

	"github.com/felipebrgs1/bot-discord/internal/bot"
	"github.com/felipebrgs1/bot-discord/internal/games"
	"github.com/felipebrgs1/bot-discord/internal/judge"
	"github.com/felipebrgs1/bot-discord/internal/llm"
	"github.com/felipebrgs1/bot-discord/internal/media"
	"github.com/felipebrgs1/bot-discord/internal/memory"
	"github.com/felipebrgs1/bot-discord/internal/pgtest"
	"github.com/felipebrgs1/bot-discord/internal/store"
	"github.com/felipebrgs1/bot-discord/internal/web"
)

// fakeDiscord faz o papel da API REST: guarda "MÉTODO caminho resumo" de cada pedido.
type fakeDiscord struct {
	mu     sync.Mutex
	log    []string
	bodies []map[string]any
	refuse string // trecho do caminho que devolve 403
	// emojis e stickers são as listas do servidor, em JSON; ler uma delas não entra no log.
	emojis, stickers string
}

var ids = regexp.MustCompile(`^/api/v\d+`)

func (f *fakeDiscord) RoundTrip(r *http.Request) (*http.Response, error) {
	raw, _ := io.ReadAll(cmpBody(r.Body))
	var body map[string]any
	files := ""
	if kind, params, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); kind == "multipart/form-data" {
		form, err := multipart.NewReader(bytes.NewReader(raw), params["boundary"]).ReadForm(1 << 20)
		if err != nil {
			return nil, err
		}
		if payload := form.Value["payload_json"]; payload != nil {
			raw = []byte(payload[0])
		} else {
			fields := map[string]string{}
			for name, values := range form.Value {
				fields[name] = values[0]
			}
			raw, _ = json.Marshal(fields)
		}
		for _, headers := range form.File {
			files += " +" + filepath.Ext(headers[0].Filename)
		}
	}
	json.Unmarshal(raw, &body)
	path, _ := url.PathUnescape(ids.ReplaceAllString(r.URL.Path, ""))
	f.mu.Lock()
	defer f.mu.Unlock()
	if list, ok := map[string]string{"/guilds/g/emojis": f.emojis, "/guilds/g/stickers": f.stickers}[path]; ok && r.Method == http.MethodGet {
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(cmp.Or(list, "[]"))), Request: r}, nil
	}
	line := r.Method + " " + path + files
	if content, ok := body["content"].(string); ok && content != "" {
		line += " " + content
	}
	if !strings.HasSuffix(path, "/typing") {
		f.log = append(f.log, line)
		f.bodies = append(f.bodies, body)
	}
	status, reply := 200, `{"id":"99"}`
	if f.refuse != "" && strings.Contains(path, f.refuse) {
		status, reply = 403, `{"message":"não","code":50013}`
	}
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(reply)), Request: r}, nil
}

func cmpBody(b io.ReadCloser) io.Reader {
	if b == nil {
		return strings.NewReader("")
	}
	return b
}

// take devolve e esquece o que chegou.
func (f *fakeDiscord) take() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	log := f.log
	f.log, f.bodies = nil, nil
	return log
}

type fakeModel struct {
	mu     sync.Mutex
	answer string
	got    []string
	images []int
}

func (m *fakeModel) Chat(_ context.Context, r llm.Request) (llm.Reply, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	last := r.Messages[len(r.Messages)-1]
	m.got, m.images = append(m.got, last.Text), append(m.images, len(last.Images))
	if m.answer == "" {
		return llm.Reply{}, errors.New("sem saldo")
	}
	return llm.Reply{Message: llm.Message{Role: "assistant", Text: m.answer}}, nil
}

func (m *fakeModel) Image(context.Context, string, string) (llm.Image, error) {
	return llm.Image{MIME: "image/png", Data: []byte("png")}, nil
}

type noMemory struct{}

func (noMemory) TurnContext(context.Context, memory.Turn) (string, error) { return "", nil }
func (noMemory) GroupCard(context.Context, string) (string, error)        { return "", nil }
func (noMemory) SearchEpisodes(context.Context, memory.EpisodeQuery) ([]memory.Episode, error) {
	return nil, nil
}
func (noMemory) About(context.Context, string, string, string, int) (string, error) { return "", nil }

type fixture struct {
	*Gateway
	api   *fakeDiscord
	model *fakeModel
}

func start(t *testing.T) *fixture {
	t.Helper()
	g, err := New("token")
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{g, &fakeDiscord{}, &fakeModel{answer: "oi"}}
	g.session.Client = &http.Client{Transport: f.api}
	g.session.State.User = &discordgo.User{ID: "eu", Username: "bot", Bot: true}
	g.session.State.GuildAdd(&discordgo.Guild{
		ID: "g", Channels: []*discordgo.Channel{{ID: "c1", GuildID: "g", Name: "geral"}},
		Roles: []*discordgo.Role{{ID: "7", Name: "galera", Mentionable: true}},
	})
	dir := t.TempDir()
	voice := filepath.Join(dir, "personality.md")
	os.WriteFile(voice, []byte("VOZ"), 0o600)
	db, err := store.New(t.Context(), pgtest.New(t))
	if err != nil {
		t.Fatal(err)
	}
	db.SetSetting("bot.reply_cooldown_ms", 0)
	fetch := web.NewFetcher(true)
	g.bot, err = bot.New(bot.Deps{
		Store: db, Model: f.model, Media: media.New(filepath.Join(dir, "outbox"), fetch), Fetch: fetch, Search: &web.Search{},
		Games: &games.Catalog{Fetch: fetch}, Steam: &games.Steam{}, Judge: judge.New(""), Memory: noMemory{},
		ImagesPerDay: 3, PersonalityPath: voice, WorkDir: dir, GuildID: "g", ChannelIDs: []string{"c1"}, AdminIDs: []string{"dono"}, Say: g.Say, Guild: g,
	})
	if err != nil {
		t.Fatal(err)
	}
	return f
}

// settle devolve o que o Discord recebeu: com resposta, depois que ela chega.
func (f *fixture) settle(answered bool) []string {
	f.working.Wait()
	if !answered {
		time.Sleep(30 * time.Millisecond)
	}
	for range 1000 {
		f.api.mu.Lock()
		n := len(f.api.log)
		done := !answered || n > 0 && strings.HasPrefix(f.api.log[n-1], "POST /channels/")
		f.api.mu.Unlock()
		if done {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	return f.api.take()
}

func (f *fixture) history(t *testing.T) []string {
	t.Helper()
	messages, err := f.bot.Store.Latest("c1", 50)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, m := range messages {
		out = append(out, m.AuthorName+": "+m.Body)
	}
	return out
}

var ana = &discordgo.User{ID: "ana", Username: "ana_", GlobalName: "Ana"}

func post(id, content string, change ...func(*discordgo.Message)) *discordgo.Message {
	m := &discordgo.Message{ID: id, ChannelID: "c1", GuildID: "g", Content: content, Author: ana}
	for _, f := range change {
		f(m)
	}
	return m
}

func mention(m *discordgo.Message) {
	m.Mentions = append(m.Mentions, &discordgo.User{ID: "eu", Username: "bot", Bot: true})
}

func TestMessageIsAnswered(t *testing.T) {
	f := start(t)
	f.onMessage(post("1", "<@eu> e o <@bia>, <#c1>, <@&7>?", mention, func(m *discordgo.Message) {
		m.Member = &discordgo.Member{Nick: "Aninha"}
		m.Mentions = append(m.Mentions, &discordgo.User{ID: "bia", Username: "bia_", GlobalName: "Bia"})
		m.MentionRoles = []string{"7"}
	}))
	want := []string{
		"PUT /channels/c1/messages/1/reactions/⏱️/@me",
		"DELETE /channels/c1/messages/1/reactions/⏱️/@me",
		"PUT /channels/c1/messages/1/reactions/✅/@me",
		"POST /channels/c1/messages oi",
	}
	if got := f.settle(true); !reflect.DeepEqual(got, want) {
		t.Errorf("%q", got)
	}
	if got := f.model.got[0]; !strings.HasSuffix(got, "[mensagem de Aninha (id ana)]\n@bot e o @Bia, #geral, @galera?") {
		t.Error(got)
	}
	if got := f.history(t); !reflect.DeepEqual(got, []string{"Aninha: @bot e o @Bia, #geral, @galera?"}) {
		t.Error(got)
	}
}

func TestReplyPointsToTheMessage(t *testing.T) {
	f := start(t)
	m := post("1", "x")
	if err := (target{f.session, m}).Reply("oi"); err != nil {
		t.Fatal(err)
	}
	reference := f.api.bodies[0]["message_reference"].(map[string]any)
	if reference["message_id"] != "1" || reference["fail_if_not_exists"] != false {
		t.Error(reference)
	}
}

func TestTrigger(t *testing.T) {
	reply := func(author string) func(*discordgo.Message) {
		return func(m *discordgo.Message) {
			m.MessageReference = &discordgo.MessageReference{MessageID: "0"}
			m.ReferencedMessage = &discordgo.Message{ID: "0", Content: "antes", Author: &discordgo.User{ID: author, Username: author}}
		}
	}
	for name, c := range map[string]struct {
		message          *discordgo.Message
		answers, records bool
	}{
		"menção":              {post("1", "oi", mention), true, true},
		"todos":               {post("1", "oi", func(m *discordgo.Message) { m.MentionEveryone = true }), true, true},
		"resposta ao bot":     {post("1", "oi", reply("eu")), true, true},
		"resposta a outro":    {post("1", "oi", reply("bia")), false, true},
		"conversa":            {post("1", "oi"), false, true},
		"barra que não é cmd": {post("1", "/oi", mention), true, true},
		"outro bot":           {post("1", "oi", mention, func(m *discordgo.Message) { m.Author = &discordgo.User{ID: "b", Bot: true} }), false, true},
		"webhook":             {post("1", "oi", mention, func(m *discordgo.Message) { m.WebhookID = "w" }), false, true},
		"outro canal":         {post("1", "oi", mention, func(m *discordgo.Message) { m.ChannelID = "c2" }), false, false},
		"DM":                  {post("1", "oi", mention, func(m *discordgo.Message) { m.GuildID = "" }), false, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := start(t)
			f.onMessage(c.message)
			got := f.settle(c.answers)
			if answered := len(got) > 0; answered != c.answers {
				t.Errorf("%q", got)
			}
			if recorded := len(f.history(t)) > 0; recorded != c.records {
				t.Error("histórico", f.history(t))
			}
		})
	}
}

func TestAttachments(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, ".png") {
			w.Header().Set("Content-Type", "image/png")
		}
		io.WriteString(w, "conteúdo de "+r.URL.Path)
	}))
	defer srv.Close()
	f := start(t)
	f.onMessage(post("2", "olha", mention, func(m *discordgo.Message) {
		m.Attachments = []*discordgo.MessageAttachment{{URL: srv.URL + "/a.png?ex=1", Filename: "a.png"}, {URL: srv.URL + "/n", Filename: "nota.txt"}}
		m.MessageReference = &discordgo.MessageReference{MessageID: "1"}
		m.ReferencedMessage = &discordgo.Message{ID: "1", Author: &discordgo.User{ID: "bia", Username: "bia"},
			Embeds: []*discordgo.MessageEmbed{{Image: &discordgo.MessageEmbedImage{URL: srv.URL + "/b.png"}}}}
	}))
	f.settle(true)
	if f.model.images[0] != 2 || !strings.Contains(f.model.got[0], "conteúdo de /n") ||
		!strings.Contains(f.model.got[0], "[Ana está respondendo a esta mensagem de bia]\nbia: [imagem]") {
		t.Error(f.model.images, f.model.got)
	}
	if got := f.history(t); got[0] != "Ana: olha [imagem] [arquivo nota.txt]" {
		t.Error(got)
	}

	got := imageURLs(&discordgo.Message{
		Attachments:  []*discordgo.MessageAttachment{{URL: "http://x/v.mp4", ContentType: "video/mp4"}, {URL: "http://x/semnome", ContentType: "image/heic"}},
		StickerItems: []*discordgo.StickerItem{{ID: "1", FormatType: discordgo.StickerFormatTypeLottie}, {ID: "2", FormatType: discordgo.StickerFormatTypePNG}, {ID: "3", FormatType: discordgo.StickerFormatTypeGIF}},
		Embeds:       []*discordgo.MessageEmbed{{Thumbnail: &discordgo.MessageEmbedThumbnail{URL: "http://x/4"}}},
	})
	if want := []string{"http://x/semnome", "https://cdn.discordapp.com/stickers/2.png", "https://media.discordapp.net/stickers/3.gif"}; !reflect.DeepEqual(got, want) {
		t.Error(got)
	}
}

func TestTextCommand(t *testing.T) {
	f := start(t)
	f.onMessage(post("1", "!cutucar"))
	if got := f.settle(true); !reflect.DeepEqual(got, []string{"POST /channels/c1/messages só o dono cutuca o canal."}) {
		t.Errorf("%q", got)
	}
}

func TestFailure(t *testing.T) {
	f := start(t)
	f.model.answer = ""
	f.onMessage(post("1", "oi", mention))
	got := f.settle(true)
	if len(got) != 4 || !strings.Contains(got[2], "❌") || !strings.HasPrefix(got[3], "POST /channels/c1/messages falhei aqui: ") {
		t.Errorf("%q", got)
	}
}

func slash(name string, options ...*discordgo.ApplicationCommandInteractionDataOption) *discordgo.Interaction {
	return &discordgo.Interaction{
		ID: "i1", AppID: "app", Token: "tk", Type: discordgo.InteractionApplicationCommand, GuildID: "g", ChannelID: "c1",
		Member: &discordgo.Member{User: ana}, Data: discordgo.ApplicationCommandInteractionData{Name: name, Options: options},
	}
}

func opt(name string, value any) *discordgo.ApplicationCommandInteractionDataOption {
	kind := discordgo.ApplicationCommandOptionString
	switch value.(type) {
	case bool:
		kind = discordgo.ApplicationCommandOptionBoolean
	case float64:
		kind = discordgo.ApplicationCommandOptionInteger
	}
	return &discordgo.ApplicationCommandInteractionDataOption{Name: name, Type: kind, Value: value}
}

const (
	callback = "POST /interactions/i1/tk/callback"
	original = "PATCH /webhooks/app/tk/messages/@original"
	followup = "POST /webhooks/app/tk"
)

// whispered é o texto da resposta que só quem pediu vê.
func (f *fixture) whispered(t *testing.T, i *discordgo.Interaction) string {
	t.Helper()
	f.onInteraction(i)
	defer f.api.take()
	if len(f.api.bodies) != 1 {
		t.Fatalf("%q", f.api.log)
	}
	data, _ := f.api.bodies[0]["data"].(map[string]any)
	if data["flags"] != float64(discordgo.MessageFlagsEphemeral) {
		t.Error("todo mundo viu", data)
	}
	return data["content"].(string)
}

func TestNudgeCommand(t *testing.T) {
	f := start(t)
	i := slash("cutucar", opt("ligado", true), opt("minutos", 45.0))
	if got := f.whispered(t, i); got != "só o dono mexe no cutucão." {
		t.Error(got)
	}
	i.Member = &discordgo.Member{User: &discordgo.User{ID: "dono"}}
	if got := f.whispered(t, i); got != "cutucão ligado: puxo assunto depois de 45 min de canal parado." {
		t.Error(got)
	}
	if len(f.history(t)) != 0 {
		t.Error("não conta como fala no canal")
	}
	i.ChannelID = "c2"
	if got := f.whispered(t, i); got != "comando indisponível neste canal." {
		t.Error(got)
	}
}

func TestDrawCommand(t *testing.T) {
	f := start(t)
	f.onInteraction(slash("gerar", opt("prompt", " um gato ")))
	if got := f.api.take(); !reflect.DeepEqual(got, []string{callback, original + " +.png um gato"}) {
		t.Errorf("%q", got)
	}
	if got := f.history(t); !reflect.DeepEqual(got, []string{"Ana: /gerar um gato"}) {
		t.Error(got)
	}
	f.api.refuse = "@original"
	f.onInteraction(slash("gerar", opt("prompt", "x")))
	if got := f.api.take(); got[len(got)-1] != original+" não rolou: o Discord recusou o anexo" {
		t.Errorf("%q", got)
	}
}

func TestDownloadCommand(t *testing.T) {
	f := start(t)
	for want, options := range map[string][]*discordgo.ApplicationCommandInteractionDataOption{
		"manda um link ou anexa um vídeo no /baixar.": nil,
		"manda só um: link ou arquivo.":               {opt("url", "http://x"), opt("arquivo", "5")},
	} {
		i := slash("baixar", options...)
		data := i.Data.(discordgo.ApplicationCommandInteractionData)
		data.Resolved = &discordgo.ApplicationCommandInteractionDataResolved{Attachments: map[string]*discordgo.MessageAttachment{"5": {Filename: "v.mp4"}}}
		i.Data = data
		if got := f.whispered(t, i); got != want {
			t.Error(got)
		}
	}
	f.onInteraction(slash("baixar", opt("url", "https://youtube.com/watch?v=1")))
	if got := f.api.take(); len(got) != 2 || !strings.HasPrefix(got[1], original+" não rolou: ") {
		t.Errorf("%q", got)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "vídeo") }))
	defer srv.Close()
	i := slash("baixar", opt("arquivo", "5"))
	data := i.Data.(discordgo.ApplicationCommandInteractionData)
	data.Resolved = &discordgo.ApplicationCommandInteractionDataResolved{Attachments: map[string]*discordgo.MessageAttachment{
		"5": {Filename: "v.mp4", ContentType: "video/mp4", URL: srv.URL + "/v.mp4", Size: 6}}}
	i.Data = data
	f.onInteraction(i)
	if got := f.api.take(); !reflect.DeepEqual(got, []string{callback, original + " +.mp4"}) {
		t.Errorf("%q", got)
	}
}

func TestDeliverSendsTheRestAsFollowUps(t *testing.T) {
	f := start(t)
	f.bot.Media.Save("c1", "a.png", []byte("a"))
	f.bot.Media.Save("c1", "b.jpg", []byte("b"))
	if err := f.deliver(request{Interaction: slash("x"), session: f.session}, ""); err != nil {
		t.Fatal(err)
	}
	if got := f.api.take(); !reflect.DeepEqual(got, []string{original + " +.png", followup + " +.jpg"}) {
		t.Errorf("%q", got)
	}
}

func TestRecommendCommand(t *testing.T) {
	f := start(t)
	f.onInteraction(slash("recomendar", opt("perfil", "abc?")))
	if got := f.api.take(); len(got) != 2 || !strings.HasPrefix(got[1], original+" não rolou: manda o link do perfil da Steam") {
		t.Errorf("%q", got)
	}
}

func TestMagnetButtons(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `<a href="magnet:?xt=urn:btih:abc">m</a>`)
	}))
	defer srv.Close()
	f := start(t)
	press := func(id string) *discordgo.Interaction {
		i := slash("")
		i.Type, i.Data = discordgo.InteractionMessageComponent, discordgo.MessageComponentInteractionData{CustomID: id}
		return i
	}
	const expired = "lista expirou — rode /lista de novo."
	if got := f.whispered(t, press("skr:0")); got != expired {
		t.Error(got)
	}
	hits := []games.Hit{{Title: "Um", URL: srv.URL}, {Title: "Dois", URL: srv.URL}}
	f.lists["c1"] = gameList{hits, time.Now()}
	f.onInteraction(press("skr:1"))
	if got := f.api.take(); !reflect.DeepEqual(got, []string{callback, original + " 2. Dois\nmagnet:?xt=urn:btih:abc"}) {
		t.Errorf("%q", got)
	}
	if got := f.whispered(t, press("skr:2")); got != expired {
		t.Error(got)
	}
	f.lists["c1"] = gameList{hits, time.Now().Add(-listTTL - time.Second)}
	if got := f.whispered(t, press("skr:0")); got != expired {
		t.Error(got)
	}
}

func TestListMessage(t *testing.T) {
	embed, buttons := listMessage(games.Results{Name: "The Sims 4", CorrectedFrom: "thesims", Hits: []games.Hit{{Title: "A", URL: "http://a", Cover: "http://c"}, {Title: "B", URL: "http://b"}}})
	if embed.Title != "🎮 The Sims 4" || embed.Image.URL != "http://c" || embed.Footer.Text != "Corrigido: thesims → The Sims 4 · Top 3 · Skidrow Reloaded" ||
		len(embed.Fields) != 2 || embed.Fields[1].Name != "2. B" || embed.Fields[1].Value != "[🔗 Ver página](http://b)" || len(buttons.Components) != 2 {
		t.Errorf("%+v", embed)
	}
	// Mesmas cores do bot antigo.
	for name, want := range map[string]int{"The Sims 4": 0x3b26d9, "GTA V": 0x2668d9, "": 0xd92626} {
		if got := gameColor(name); got != want {
			t.Errorf("%s: %#x", name, got)
		}
	}
}

func TestRegisterCommands(t *testing.T) {
	f := start(t)
	f.session.Client.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		var commands []discordgo.ApplicationCommand
		json.NewDecoder(r.Body).Decode(&commands)
		var names []string
		for _, c := range commands {
			names = append(names, c.Name)
		}
		if !strings.HasSuffix(r.URL.Path, "/applications/app/guilds/g/commands") || strings.Join(names, " ") != "lista baixar gerar recomendar cutucar" {
			t.Error(r.URL.Path, names)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("[]")), Request: r}, nil
	})
	f.registerCommands("app")
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestResearchAndNewsAreForEveryone(t *testing.T) {
	f := start(t)
	f.onMessage(post("1", "!pesquisar gta 6")) // sem mencionar o bot
	log := strings.Join(f.settle(true), "|")
	if !strings.Contains(log, "/messages oi") || !strings.Contains(log, workingEmoji) {
		t.Error("a pesquisa entra na fila de respostas:", log)
	}
	if len(f.model.got) != 1 || !strings.Contains(f.model.got[0], "gta 6") || !strings.Contains(f.model.got[0], "web_search") {
		t.Error(f.model.got)
	}
	if got := f.history(t); len(got) != 1 || got[0] != "Ana: !pesquisar gta 6" {
		t.Error("o histórico guarda o que a pessoa escreveu:", got)
	}
	f.onMessage(post("2", "!noticias"))
	log = strings.Join(f.settle(true), "|")
	if !strings.Contains(log, workingEmoji) || !strings.Contains(log, errorEmoji) || !strings.Contains(log, "nenhuma notícia") {
		t.Error("demora, então mostra que está trabalhando:", log)
	}
}
