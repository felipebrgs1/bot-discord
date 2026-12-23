package bot

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/felipebrgs1/bot-discord/internal/agent"
	"github.com/felipebrgs1/bot-discord/internal/games"
	"github.com/felipebrgs1/bot-discord/internal/judge"
	"github.com/felipebrgs1/bot-discord/internal/llm"
	"github.com/felipebrgs1/bot-discord/internal/media"
	"github.com/felipebrgs1/bot-discord/internal/memory"
	"github.com/felipebrgs1/bot-discord/internal/pgtest"
	"github.com/felipebrgs1/bot-discord/internal/store"
	"github.com/felipebrgs1/bot-discord/internal/web"
)

var ctx = context.Background()

// fakeModel responde pela função chat ("oi" sem ela) e guarda os pedidos.
type fakeModel struct {
	mu    sync.Mutex
	chat  func(n int, r llm.Request) (llm.Reply, error)
	got   []llm.Request
	drawn []string
	image llm.Image
}

func (f *fakeModel) Chat(_ context.Context, r llm.Request) (llm.Reply, error) {
	f.mu.Lock()
	f.got = append(f.got, r)
	n, chat := len(f.got), f.chat
	f.mu.Unlock()
	if chat == nil {
		return say("oi"), nil
	}
	return chat(n, r)
}

func (f *fakeModel) Image(_ context.Context, _, prompt string) (llm.Image, error) {
	f.drawn = append(f.drawn, prompt)
	if f.image.MIME == "" {
		return llm.Image{}, errors.New("sem crédito")
	}
	return f.image, nil
}

func say(s string) llm.Reply { return llm.Reply{Message: llm.Message{Role: "assistant", Text: s}} }

func call(name, args string) llm.Reply {
	return llm.Reply{Message: llm.Message{Role: "assistant", ToolCalls: []llm.ToolCall{{ID: "1", Name: name, Args: args}}}}
}

type fakeMemory struct {
	card, context string
	episodes      []memory.Episode
	err           error
	turn          memory.Turn
	query         memory.EpisodeQuery
	limit         int
}

func (f *fakeMemory) TurnContext(_ context.Context, t memory.Turn) (string, error) {
	f.turn = t
	return f.context, f.err
}
func (f *fakeMemory) GroupCard(context.Context, string) (string, error) { return f.card, f.err }
func (f *fakeMemory) SearchEpisodes(_ context.Context, q memory.EpisodeQuery) ([]memory.Episode, error) {
	f.query = q
	return f.episodes, f.err
}
func (f *fakeMemory) About(_ context.Context, _, person, _ string, limit int) (string, error) {
	f.limit = limit
	return "sobre " + person, f.err
}

// fakeTarget guarda o que chegou ao canal, na ordem.
type fakeTarget struct {
	mu   sync.Mutex
	log  []string
	fail error
	done chan struct{}
}

func newTarget() *fakeTarget { return &fakeTarget{done: make(chan struct{}, 20)} }

func (f *fakeTarget) add(s string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.log = append(f.log, s)
	return nil
}
func (f *fakeTarget) Working() func(bool) {
	f.add("começo")
	return func(ok bool) { f.add(fmt.Sprint("fim ", ok)) }
}
func (f *fakeTarget) Reply(s string) error {
	f.add("reply " + s)
	err := f.fail
	f.fail = nil
	return err
}
func (f *fakeTarget) Send(s string) error     { return f.add("send " + s) }
func (f *fakeTarget) SendFile(p string) error { return f.add("file " + filepath.Ext(p)) }

func newBot(t *testing.T, m *fakeModel, change ...func(*Deps)) *Bot {
	t.Helper()
	dir := t.TempDir()
	voice := filepath.Join(dir, "personality.md")
	os.WriteFile(voice, []byte("VOZ\n"), 0o600)
	db, err := store.New(ctx, pgtest.New(t))
	if err != nil {
		t.Fatal(err)
	}
	fetch := web.NewFetcher(true)
	deps := Deps{
		Store: db, Model: m, Media: media.New(filepath.Join(dir, "outbox"), fetch), Fetch: fetch,
		Search: &web.Search{}, Games: &games.Catalog{Fetch: fetch}, Steam: &games.Steam{}, Judge: judge.New(""), Memory: &fakeMemory{},
		ChatModel: "chat", ImageModel: "desenho", ImagesPerDay: 3, PersonalityPath: voice, WorkDir: dir,
		GuildID: "g", ChannelIDs: []string{"c1"}, AdminIDs: []string{"dono"},
		Say: func(string, string) error { return nil }, Guild: &fakeGuild{},
	}
	for _, f := range change {
		f(&deps)
	}
	b, err := New(deps)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func record(b *Bot, id, author, body string, at time.Time) {
	b.Record(store.Message{ChannelID: "c1", MessageID: id, AuthorID: author, AuthorName: strings.ToUpper(author), Body: body, CreatedAt: at, FromBot: author == "bot"})
}

func message(id, said string) Message {
	return Message{ChannelID: "c1", MessageID: id, AuthorID: "ana", AuthorName: "ANA", Text: said}
}

func ask(b *Bot, m Message) []string {
	target := newTarget()
	b.reply(job{m, target})
	return target.log
}

func TestPersonality(t *testing.T) {
	b := newBot(t, &fakeModel{})
	os.WriteFile(b.PersonalityPath, []byte("NOVA"), 0o600)
	if b.personality() != "NOVA" {
		t.Error("a edição do arquivo vale na próxima sessão")
	}
	os.Remove(b.PersonalityPath)
	if b.personality() != "NOVA" {
		t.Error("arquivo sumiu: vale a última leitura")
	}
	deps := b.Deps
	if _, err := New(deps); err == nil {
		t.Error("sem personalidade o bot não sobe")
	}
}

func TestAllowed(t *testing.T) {
	b := newBot(t, &fakeModel{})
	for place, want := range map[[2]string]bool{{"g", "c1"}: true, {"g", "c2"}: false, {"outra", "c1"}: false, {"", "c1"}: false} {
		if b.Allowed(place[0], place[1]) != want {
			t.Error(place)
		}
	}
	b.ChannelIDs = nil
	b.Store.SetSetting("discord.channel_ids", []string{"c9"})
	if !b.Allowed("g", "c9") || b.Allowed("g", "c1") {
		t.Error("sem a variável de ambiente valem os canais do banco")
	}
}

func TestPrompt(t *testing.T) {
	mem := &fakeMemory{card: "gostam de RPG", context: "[perfil de ANA]\nmédica"}
	m := &fakeModel{}
	b := newBot(t, m, func(d *Deps) { d.Memory = mem })
	b.Store.SaveBlock(store.BlockRef{Scope: "group", OwnerID: "c1"}, []string{"sexta tem jogo", "sem spoiler"}, "t")
	b.Store.SaveBlock(store.BlockRef{Scope: "user", OwnerID: "ana"}, []string{"vegetariana"}, "t")
	now := time.Now()
	record(b, "1", "bia", "primeira", now)
	record(b, "2", "bot", strings.Repeat("x", 400), now)
	record(b, "3", "ana", "e aí?", now)

	said := message("3", "e aí?")
	said.RepliedTo = &Line{AuthorName: "Bot", Body: "disse isso", FromBot: true}
	said.MentionedIDs = []string{"bia"}
	ask(b, said)

	system := m.got[0].Messages[0].Text
	at := -1
	for _, part := range []string{"VOZ\n\n", "[quando você fala]", "mesmo sem @", "vai inteiro para o canal", "[como usar sua memória]", judge.Guidance,
		"[memória do grupo] (26/2200)\n- sexta tem jogo\n- sem spoiler", "[cartão do grupo, do serviço de memória]\ngostam de RPG"} {
		next := strings.Index(system, part)
		if next <= at {
			t.Errorf("faltou ou fora de ordem: %q", part)
		}
		at = next
	}
	want := "[memória de ANA] (11/1375)\n- vegetariana\n[perfil de ANA]\nmédica\n" +
		"[conversa recente no canal: só contexto, não é pergunta para você]\nBIA: primeira\nvocê: " + strings.Repeat("x", 300) + "…\n" +
		"[ANA está respondendo a uma mensagem sua]\nvocê: disse isso\n[responda só à mensagem de ANA abaixo; ela é para você, mesmo sem @]"
	turn := m.got[0].Messages[len(m.got[0].Messages)-1].Text
	if !strings.Contains(turn, want) || !strings.HasSuffix(turn, "[mensagem de ANA (id ana)]\ne aí?") {
		t.Errorf("turno:\n%s", turn)
	}
	if mem.turn.RepliedText != "disse isso" || !reflect.DeepEqual(mem.turn.MentionedIDs, []string{"bia"}) ||
		mem.turn.RecentFrom != 1 || len(mem.turn.Recent) != 2 || mem.turn.Recent[0] != "BIA: primeira" {
		t.Errorf("%+v", mem.turn)
	}

	t.Run("com a memória fora do ar vale o último cartão, e resposta vazia o apaga", func(t *testing.T) {
		mem.err, mem.card = errors.New("caiu"), ""
		if !strings.Contains(b.systemPrompt(ctx, "c1"), "gostam de RPG") {
			t.Error("perdeu o cartão")
		}
		mem.err = nil
		if strings.Contains(b.systemPrompt(ctx, "c1"), "gostam de RPG") {
			t.Error("cartão velho")
		}
	})
	t.Run("sem nada a dizer não há contexto", func(t *testing.T) {
		if got := newBot(t, m).turnContext(ctx, message("9", "oi")); got != "" {
			t.Error(got)
		}
	})
	t.Run("a conversa recente para no teto, ficando com as últimas", func(t *testing.T) {
		b := newBot(t, m)
		for i := range 20 {
			record(b, fmt.Sprint(i), "bia", fmt.Sprintf("%02d %s", i, strings.Repeat("y", 290)), now)
		}
		got := b.turnContext(ctx, message("20", "oi"))
		if strings.Contains(got, "BIA: 12 ") || !strings.Contains(got, "BIA: 14 ") || strings.Index(got, "BIA: 18") > strings.Index(got, "BIA: 19") {
			t.Error(got)
		}
	})
}

func TestReply(t *testing.T) {
	t.Run("divide a resposta longa e manda os arquivos no fim", func(t *testing.T) {
		b := newBot(t, &fakeModel{chat: func(int, llm.Request) (llm.Reply, error) { return say(strings.Repeat("a", 2500)), nil }})
		b.Media.Save("c1", "x.png", []byte("x"))
		want := []string{"começo", "fim true", "reply " + strings.Repeat("a", 2000), "send " + strings.Repeat("a", 500), "file .png"}
		if got := ask(b, message("1", "oi")); !reflect.DeepEqual(got, want) {
			t.Error(got)
		}
	})
	t.Run("falha vira aviso no canal", func(t *testing.T) {
		b := newBot(t, &fakeModel{chat: func(int, llm.Request) (llm.Reply, error) { return llm.Reply{}, errors.New("sem saldo") }})
		got := ask(b, message("1", "oi"))
		if len(got) != 3 || got[1] != "fim false" || !strings.HasPrefix(got[2], "reply falhei aqui: ") || !strings.Contains(got[2], "sem saldo") {
			t.Error(got)
		}
	})
	t.Run("imagem sem texto e arquivo de texto", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/foto" {
				w.Header().Set("Content-Type", "image/png")
			}
			io.WriteString(w, "conteúdo")
		}))
		defer srv.Close()
		m := &fakeModel{}
		b := newBot(t, m)
		photo := message("1", "")
		photo.ImageURLs = []string{srv.URL + "/foto"}
		ask(b, photo)
		note := message("2", "resume")
		note.Files = []media.File{{Name: "nota.txt", URL: srv.URL + "/nota"}}
		ask(b, note)
		first, second := m.got[0].Messages, m.got[1].Messages
		if last := first[len(first)-1]; !strings.HasSuffix(last.Text, "\n(imagem anexada)") || len(last.Images) != 1 {
			t.Error(last.Text, len(last.Images))
		}
		if last := second[len(second)-1].Text; !strings.Contains(last, "resume\n\n") || !strings.Contains(last, "conteúdo") {
			t.Error(last)
		}
	})
	t.Run("o veredito do modelo de decisão é anexado uma vez", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			io.WriteString(w, `{"answers":{"verdict":{"type":"noul","noul":0.9}}}`)
		}))
		defer srv.Close()
		b := newBot(t, &fakeModel{chat: func(n int, _ llm.Request) (llm.Reply, error) {
			if n == 1 {
				return call("yes_or_no", `{"question":"go?"}`), nil
			}
			return say("bora"), nil
		}}, func(d *Deps) { d.Judge = judge.New("k"); d.Judge.URL = srv.URL })
		if got := ask(b, message("1", "vou?")); !strings.HasPrefix(got[2], "reply bora\n\nveredito: sim (90%)") {
			t.Error(got)
		}
		if got := ask(b, message("2", "ok")); got[2] != "reply bora" {
			t.Error(got)
		}
	})
}

func TestQueue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		var mu sync.Mutex
		var at []time.Duration
		var said []string
		m := &fakeModel{chat: func(n int, r llm.Request) (llm.Reply, error) {
			mu.Lock()
			at = append(at, time.Since(start))
			said = append(said, r.Messages[len(r.Messages)-1].Text)
			mu.Unlock()
			time.Sleep(time.Second)
			if n == 2 {
				return llm.Reply{}, errors.New("falhou")
			}
			return say("ok"), nil
		}}
		b := newBot(t, m)
		for i := range 10 {
			accepted := b.Submit(message(fmt.Sprint(i), fmt.Sprintf("fala %d", i)), newTarget())
			if synctest.Wait(); accepted != (i < 9) {
				t.Errorf("mensagem %d: aceita=%v", i, accepted)
			}
		}
		time.Sleep(12 * time.Second)
		synctest.Wait()
		mu.Lock()
		// 4 s depois da resposta que deu certo; a que falhou não conta.
		if want := []time.Duration{0, 5 * time.Second, 6 * time.Second, 11 * time.Second}; !reflect.DeepEqual(at, want) {
			t.Error(at)
		}
		if !strings.HasSuffix(said[2], "fala 2") {
			t.Error("fora de ordem", said[2])
		}
		mu.Unlock()
		b.Stop(ctx)
		if len(at) != 4 {
			t.Error("o que esperava na fila devia ser descartado", len(at))
		}
		if b.Submit(message("x", "x"), newTarget()) {
			t.Error("desligando não aceita mais")
		}
	})
}

func TestStopWaitsOnlyUntilTheDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := newBot(t, &fakeModel{chat: func(int, llm.Request) (llm.Reply, error) { time.Sleep(time.Minute); return say("ok"), nil }})
		target := newTarget()
		b.Submit(message("1", "oi"), target)
		synctest.Wait()
		limited, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		start := time.Now()
		b.Stop(limited)
		if time.Since(start) != 10*time.Second {
			t.Error(time.Since(start))
		}
		b.Stop(ctx)
		target.mu.Lock()
		defer target.mu.Unlock()
		if len(target.log) != 3 {
			t.Error("a resposta em andamento termina", target.log)
		}
	})
}

func TestEditBlock(t *testing.T) {
	entries := []string{"gosta de RPG", "gosta de café"}
	for name, c := range map[string]struct {
		args memoryArgs
		want []string
		err  string
	}{
		"add":              {memoryArgs{Action: "add", Content: " mora  em SP\n"}, []string{"gosta de RPG", "gosta de café", "mora em SP"}, ""},
		"add repetida":     {memoryArgs{Action: "add", Content: "Gosta de rpg"}, nil, "essa entrada já existe"},
		"add vazia":        {memoryArgs{Action: "add"}, nil, "add precisa de content"},
		"replace":          {memoryArgs{Action: "replace", OldText: "rpg", Content: "odeia RPG"}, []string{"odeia RPG", "gosta de café"}, ""},
		"replace vazia":    {memoryArgs{Action: "replace", OldText: "rpg"}, nil, "replace precisa de content"},
		"remove":           {memoryArgs{Action: "remove", OldText: "café"}, []string{"gosta de RPG"}, ""},
		"trecho ambíguo":   {memoryArgs{Action: "remove", OldText: "gosta"}, nil, "trecho ambíguo: 2 entradas"},
		"trecho ausente":   {memoryArgs{Action: "remove", OldText: "chá"}, nil, `nenhuma entrada contém "chá"`},
		"trecho vazio":     {memoryArgs{Action: "remove"}, nil, "old_text vazio"},
		"ação inexistente": {memoryArgs{Action: "apaga"}, nil, "action deve ser"},
		"passa do teto":    {memoryArgs{Action: "add", Content: "01234567890"}, nil, "memória cheia: ficaria com 38/37"},
	} {
		got, err := editBlock(entries, c.args, 37)
		if c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)) || c.err == "" && (err != nil || !reflect.DeepEqual(got, c.want)) {
			t.Errorf("%s: %v %v", name, got, err)
		}
	}
	if !reflect.DeepEqual(entries, []string{"gosta de RPG", "gosta de café"}) {
		t.Error("a edição não mexe no original", entries)
	}
	if _, err := editBlock(entries, memoryArgs{Action: "remove", OldText: "café"}, 5); err != nil {
		t.Error("encolher bloco acima do teto sempre pode", err)
	}
}

// runTool chama a tool como o modelo chamaria e devolve o que ele leria.
func runTool(t *testing.T, b *Bot, author, name, args string) string {
	t.Helper()
	m := b.Model.(*fakeModel)
	m.mu.Lock()
	m.got = nil
	m.chat = func(n int, _ llm.Request) (llm.Reply, error) {
		if n == 1 {
			return call(name, args), nil
		}
		return say("fim"), nil
	}
	m.mu.Unlock()
	said := message("t", "faz")
	said.AuthorID = author
	ask(b, said)
	last := m.got[1].Messages
	return last[len(last)-1].Text
}

func TestTools(t *testing.T) {
	mem := &fakeMemory{}
	m := &fakeModel{image: llm.Image{MIME: "image/jpeg", Data: []byte("jpg")}}
	b := newBot(t, m, func(d *Deps) { d.Memory = mem })

	t.Run("memory", func(t *testing.T) {
		if got := runTool(t, b, "ana", "memory", `{"action":"add","target":"user","person_id":"bia","content":"toca baixo"}`); got != "ok. [memória da pessoa bia] (10/1375)\n- toca baixo" {
			t.Error(got)
		}
		if got := runTool(t, b, "ana", "memory", `{"action":"remove","target":"user","person_id":"bia","old_text":"violão"}`); !strings.HasPrefix(got, "erro: nenhuma entrada") || !strings.HasSuffix(got, "\n- toca baixo") {
			t.Error("o erro leva o bloco atual:", got)
		}
		for _, args := range []string{`{"action":"add","target":"user","content":"x"}`, `{"action":"add","target":"todos","content":"x"}`} {
			if got := runTool(t, b, "ana", "memory", args); !strings.HasPrefix(got, "erro: target") {
				t.Error(got)
			}
		}
	})
	t.Run("generate_image segue com a resposta", func(t *testing.T) {
		if got := runTool(t, b, "ana", "generate_image", `{"prompt":" um gato "}`); !strings.HasPrefix(got, "ok: imagem gerada") || m.drawn[0] != "um gato" {
			t.Error(got, m.drawn)
		}
		if got := runTool(t, b, "ana", "generate_image", `{"prompt":" "}`); got != "erro: descreva a imagem" {
			t.Error(got)
		}
		m.image = llm.Image{}
		if got := runTool(t, b, "ana", "generate_image", `{"prompt":"x"}`); got != "erro: sem crédito" {
			t.Error(got)
		}
	})
	t.Run("search_history", func(t *testing.T) {
		day := time.Now().Add(-time.Hour)
		record(b, "1", "bia", "o bolo de cenoura", day)
		record(b, "2", "ana", "delícia", day)
		byWord := "• BIA (" + day.UTC().Format(minuteLayout) + "): o bolo de cenoura\n   │ ANA: delícia"
		if got := runTool(t, b, "ana", "search_history", `{"query":"cenoura"}`); got != byWord {
			t.Errorf("%s\nquero %s", got, byWord)
		}
		if mem.query.Limit != 5 || mem.query.Text != "cenoura" || mem.query.ChannelID != "c1" {
			t.Errorf("%+v", mem.query)
		}
		if got := runTool(t, b, "ana", "search_history", `{"query":"abacate","limit":99}`); got != "(nada encontrado no histórico)" || mem.query.Limit != 10 {
			t.Error(got, mem.query.Limit)
		}
		start := time.Date(2026, 9, 18, 22, 10, 0, 0, time.UTC)
		mem.episodes = []memory.Episode{{StartedAt: start, EndedAt: start.Add(30 * time.Minute), Transcript: "BIA: a\nANA: b"},
			{StartedAt: start, EndedAt: start.Add(3 * time.Hour), Transcript: strings.Repeat("z", 1300)}}
		got := runTool(t, b, "ana", "search_history", `{"query":"cenoura"}`)
		if !strings.HasPrefix(got, "• conversa de 2026-09-18 22:10 a 22:40:\n   │ BIA: a\n   │ ANA: b\n\n• conversa de 2026-09-18 22:10 a 2026-09-19 01:10:") || !strings.HasSuffix(got, "z…") {
			t.Error(got)
		}
		mem.err = errors.New("caiu")
		mem.episodes = nil
		if got := runTool(t, b, "ana", "search_history", `{"query":"cenoura"}`); got != byWord {
			t.Error("memória fora do ar: vai por palavra", got)
		}
		mem.err = nil
	})
	t.Run("about_member", func(t *testing.T) {
		if got := runTool(t, b, "ana", "about_member", `{"person":"Bruno"}`); got != "sobre Bruno" || mem.limit != 8 {
			t.Error(got, mem.limit)
		}
	})
	t.Run("só o admin tem a tool da vps, e só com o servidor configurado", func(t *testing.T) {
		has := func(b *Bot, author string) bool {
			return slices.ContainsFunc(b.tools("c1", b.isAdmin(author)), func(tool agent.Tool) bool { return tool.Name == "vps" })
		}
		on := newBot(t, &fakeModel{}, func(d *Deps) { d.VPSHost, d.VPSKeyDir = "ubuntu@10.0.0.1", "/chaves" })
		if !has(on, "dono") || has(on, "ana") || has(on, "") {
			t.Error("a tool vps é só do admin")
		}
		if has(newBot(t, &fakeModel{}), "dono") {
			t.Error("sem servidor configurado não há tool vps")
		}
	})
	t.Run("só o admin tem as tools da máquina", func(t *testing.T) {
		names := func(admin bool, b *Bot) string {
			var out []string
			for _, tool := range b.tools("c1", admin) {
				out = append(out, tool.Name)
			}
			return strings.Join(out, " ")
		}
		common := "web_search web_fetch download_media generate_image search_history memory lista magnet choose yes_or_no about_member emotes react"
		if got := names(false, newBot(t, m)); got != common {
			t.Error(got)
		}
		if got := names(true, b); got != common+" read write edit bash" {
			t.Error(got)
		}
		if got := runTool(t, b, "ana", "bash", `{"command":"echo oi"}`); !strings.HasPrefix(got, "erro") {
			t.Error("rodou shell para quem não é admin", got)
		}
		if got := runTool(t, b, "dono", "bash", `{"command":"echo oi"}`); !strings.Contains(got, "oi") || strings.HasPrefix(got, "erro") {
			t.Error(got)
		}
	})
}

func TestNudgeDue(t *testing.T) {
	rules := store.Nudge{IdleMin: 30, QuietStartHour: 0, QuietEndHour: 9, TimeZone: "America/Sao_Paulo"}
	spoke := time.Date(2026, 9, 18, 18, 0, 0, 0, time.UTC) // 15h em São Paulo
	human := store.Message{CreatedAt: spoke}
	bot := func(after time.Duration) store.Message {
		return store.Message{FromBot: true, CreatedAt: spoke.Add(after)}
	}
	night := rules
	night.QuietStartHour, night.QuietEndHour = 22, 15
	afternoon := rules
	afternoon.QuietStartHour, afternoon.QuietEndHour = 15, 16
	for name, c := range map[string]struct {
		history []store.Message
		after   time.Duration
		rules   store.Nudge
		want    bool
	}{
		"no prazo":                       {[]store.Message{human}, 30 * time.Minute, rules, true},
		"antes do prazo":                 {[]store.Message{human}, 29 * time.Minute, rules, false},
		"silêncio velho":                 {[]store.Message{human}, 60 * time.Minute, rules, false},
		"bot respondeu antes do prazo":   {[]store.Message{human, bot(time.Minute)}, 31 * time.Minute, rules, true},
		"bot já puxou assunto":           {[]store.Message{human, bot(30 * time.Minute)}, 31 * time.Minute, rules, false},
		"só o bot falou":                 {[]store.Message{bot(0)}, 31 * time.Minute, rules, false},
		"sossego":                        {[]store.Message{human}, 31 * time.Minute, afternoon, false},
		"sossego que cruza a meia-noite": {[]store.Message{human}, 31 * time.Minute, night, true},
	} {
		if got, err := nudgeDue(c.history, spoke.Add(c.after), c.rules); got != c.want || err != nil {
			t.Error(name, got, err)
		}
	}
	late := store.Message{CreatedAt: spoke.Add(8 * time.Hour)} // 23h
	if got, _ := nudgeDue([]store.Message{late}, late.CreatedAt.Add(31*time.Minute), night); got {
		t.Error("23h31 é sossego de 22h às 15h")
	}
}

func TestRunNudges(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := &fakeModel{}
		sent := make(chan string, 10)
		b := newBot(t, m, func(d *Deps) {
			d.Say = func(channel, text string) error { sent <- channel + " " + text; return nil }
		})
		time.Sleep(20 * time.Hour) // o relógio do teste começa à meia-noite UTC; vai para 17h em São Paulo
		record(b, "1", "bia", "tchau", time.Now())
		record(b, "2", "bia", "!lista x", time.Now())
		running, cancel := context.WithCancel(ctx)
		go b.RunNudges(running)
		time.Sleep(29*time.Minute + 30*time.Second)
		if synctest.Wait(); len(sent) != 0 {
			t.Error("cedo demais", <-sent)
		}
		time.Sleep(3 * time.Hour)
		synctest.Wait()
		if len(sent) != 1 {
			t.Fatal("uma vez por silêncio", len(sent))
		}
		if got := <-sent; got != "c1 oi" {
			t.Error(got)
		}
		prompt := m.got[0].Messages[len(m.got[0].Messages)-1].Text
		if !strings.Contains(prompt, "parado ha 30 minutos") || !strings.HasSuffix(prompt, "Conversa recente:\nBIA: tchau") {
			t.Error(prompt)
		}
		off := false
		b.ConfigureNudge("dono", &off, nil)
		record(b, "3", "bia", "voltei", time.Now())
		time.Sleep(time.Hour)
		synctest.Wait()
		if cancel(); len(sent) != 0 {
			t.Error("desligado", <-sent)
		}
		synctest.Wait()
	})
}

func TestConfigureNudge(t *testing.T) {
	b := newBot(t, &fakeModel{})
	on, off, ten, few, many := true, false, 10, 4, 1441
	for _, c := range []struct {
		author  string
		enabled *bool
		minutes *int
		want    string
	}{
		{"dono", nil, nil, "depois de 30 min"}, {"dono", &off, nil, "desligado"}, {"dono", &on, &ten, "depois de 10 min"},
		{"dono", nil, &few, "entre 5 e 1440"}, {"dono", nil, &many, "entre 5 e 1440"}, {"ana", &off, nil, "só o dono"}, {"dono", nil, nil, "depois de 10 min"},
	} {
		got, err := b.ConfigureNudge(c.author, c.enabled, c.minutes)
		if err != nil {
			got = err.Error()
		}
		if !strings.Contains(got, c.want) {
			t.Errorf("%q, quero %q", got, c.want)
		}
	}
}

func TestCommands(t *testing.T) {
	var sent []string
	m := &fakeModel{}
	b := newBot(t, m, func(d *Deps) { d.Say = func(_, text string) error { sent = append(sent, text); return nil } })
	run := func(author, text string) string {
		answer, handled := b.Command(ctx, "c1", author, text)
		if !handled {
			return "não é comando"
		}
		return answer
	}
	for _, c := range [][3]string{
		{"ana", "!lista", "uso: /lista nome do jogo (ex.: /lista the sims)"},
		{"ana", "!outra", "não é comando"}, {"ana", "/listagem x", "não é comando"},
		{"ana", "!cutucar", "só o dono cutuca o canal."}, {"ana", "!noticias", "não rolou: nenhuma notícia encontrada"}, {"ana", "!pesquisar", "uso: !pesquisar assunto (ex.: !pesquisar gta 6)"}, {"ana", "!soul x", "só o dono troca a mente do bot."},
		{"dono", "!souls", "souls: elmatadore | aqui: elmatadore"}, {"dono", "!soul", "souls: elmatadore | aqui: elmatadore"},
		{"dono", "!cutucar", ""}, {"dono", " !soul  elmatadore ", "mente trocada: agora sou **elmatadore** neste canal."},
	} {
		if got := run(c[0], c[1]); got != c[2] {
			t.Errorf("%s: %q", c[1], got)
		}
	}
	if !reflect.DeepEqual(sent, []string{"oi"}) {
		t.Error("o cutucão vai direto ao canal", sent)
	}
	if got := run("dono", "!soul inexistente"); !strings.HasPrefix(got, "não rolou: ") {
		t.Error(got)
	}
	t.Run("trocar a mente começa outra conversa", func(t *testing.T) {
		ask(b, message("1", "um"))
		ask(b, message("2", "dois"))
		if n := len(m.got[len(m.got)-1].Messages); n != 4 {
			t.Fatal("devia continuar a conversa", n)
		}
		run("dono", "!soul elmatadore")
		ask(b, message("3", "três"))
		if n := len(m.got[len(m.got)-1].Messages); n != 2 {
			t.Error("conversa velha continuou", n)
		}
	})
}

func TestDraw(t *testing.T) {
	m := &fakeModel{image: llm.Image{MIME: "image/webp", Data: []byte("x")}}
	b := newBot(t, m)
	if err := b.Draw(ctx, message("1", "desenha o grupo")); err != nil {
		t.Fatal(err)
	}
	if system := m.got[0].Messages[0].Text; m.drawn[0] != "oi" || strings.Contains(system, "VOZ") || !strings.Contains(system, "[memória do grupo]") {
		t.Error(m.drawn, system)
	}
	if files := b.Media.Pending("c1"); len(files) != 1 || filepath.Ext(files[0]) != ".webp" {
		t.Error(files)
	}
	m.chat = func(int, llm.Request) (llm.Reply, error) { return llm.Reply{}, errors.New("caiu") }
	b.Draw(ctx, message("2", "um gato"))
	if m.drawn[1] != "um gato" {
		t.Error("sem a reescrita vale o pedido original", m.drawn)
	}
}

func TestImageCredits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := &fakeModel{image: llm.Image{MIME: "image/png", Data: []byte("x")}}
		b := newBot(t, m, func(d *Deps) { d.News.TimeZone = "America/Sao_Paulo" })
		const over = "acabaram suas 3 imagens de hoje; amanhã tem mais"
		tool := func(author string) string {
			t.Helper()
			return runTool(t, b, author, "generate_image", `{"prompt":"um gato"}`)
		}
		// O relógio do teste começa à meia-noite UTC de 1/1/2000: 22h em São Paulo, que tinha horário de verão.
		m.image.MIME = ""
		for range 4 {
			if got := tool("ana"); got != "erro: sem crédito" {
				t.Fatal("geração que falha não gasta crédito:", got)
			}
		}
		m.image.MIME = "image/png"
		m.chat = nil
		if err := b.Draw(ctx, message("1", "um gato")); err != nil {
			t.Fatal(err)
		}
		for range 2 {
			if got := tool("ana"); !strings.HasPrefix(got, "ok") {
				t.Fatal(got)
			}
		}
		drawn := len(m.drawn)
		if got := tool("ana"); got != "erro: "+over {
			t.Error("a tool e o /gerar gastam do mesmo limite:", got)
		}
		asked := len(m.got)
		if err := b.Draw(ctx, message("2", "um gato")); err == nil || err.Error() != over {
			t.Error(err)
		}
		if len(m.drawn) != drawn || len(m.got) != asked {
			t.Error("sem crédito não chama nenhum modelo")
		}
		for _, other := range []string{"bia", "dono"} {
			if got := tool(other); !strings.HasPrefix(got, "ok") {
				t.Error("o limite é de cada pessoa:", other, got)
			}
		}
		time.Sleep(time.Hour + 50*time.Minute)
		if got := tool("ana"); got != "erro: "+over {
			t.Error("ainda é o mesmo dia em São Paulo:", got)
		}
		time.Sleep(10 * time.Minute)
		if got := tool("ana"); !strings.HasPrefix(got, "ok") {
			t.Error("o dia virou:", got)
		}
	})
}

func TestRecommend(t *testing.T) {
	b := newBot(t, &fakeModel{})
	if _, err := b.Recommend(ctx, "c1", "ANA", "https://example.com"); err == nil || !strings.HasPrefix(err.Error(), "manda o link do perfil") {
		t.Error(err)
	}
}
