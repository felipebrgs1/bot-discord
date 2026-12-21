package memory

import (
	"context"
	"encoding/json"
	"errors"
	"hash/fnv"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/felipebrgs1/bot-discord/internal/llm"
	"github.com/felipebrgs1/bot-discord/internal/pgtest"
	"github.com/felipebrgs1/bot-discord/internal/store"
)

const dims = 64

// fakeModel faz embedding por palavra (textos com palavras em comum ficam perto) e responde o que o teste mandar.
type fakeModel struct {
	embedErr error
	json     func(name, user string) (any, error)
	chat     func(user string) (string, error)
	chats    int
}

func (f *fakeModel) Embed(_ context.Context, _ string, _ llm.EmbedKind, texts []string) ([][]float32, error) {
	var out [][]float32
	for _, s := range texts {
		v := make([]float32, dims)
		v[0] = 0.01
		for w := range strings.FieldsSeq(normalize(s)) {
			h := fnv.New32a()
			h.Write([]byte(w))
			v[h.Sum32()%dims]++
		}
		out = append(out, v)
	}
	return out, f.embedErr
}

func (f *fakeModel) Chat(_ context.Context, r llm.Request) (llm.Reply, error) {
	f.chats++
	text, err := f.chat(r.Messages[1].Text)
	return llm.Reply{Message: llm.Message{Text: text}}, err
}

func (f *fakeModel) ChatJSON(_ context.Context, _, _, user, name string, _ map[string]any, out any) error {
	reply, err := f.json(name, user)
	if err != nil {
		return err
	}
	raw, _ := json.Marshal(reply)
	return json.Unmarshal(raw, out)
}

type fixture struct {
	*Memory
	store *store.Store
	t     *testing.T
	model *fakeModel
	clock time.Time
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db := pgtest.New(t)
	f := &fixture{t: t, model: &fakeModel{}, clock: later(0)}
	var err error
	if f.store, err = store.New(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	for range 2 { // a segunda vez não pode falhar nem mudar nada
		if f.Memory, err = New(t.Context(), db, Options{Model: f.model, EmbedDims: dims, Now: func() time.Time { return f.clock }}); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

// say grava as mensagens no histórico e fecha os episódios.
func (f *fixture) say(messages ...store.Message) {
	f.t.Helper()
	f.append(messages...)
	if err := f.Index(f.t.Context()); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) append(messages ...store.Message) {
	f.t.Helper()
	for _, m := range messages {
		if err := f.store.Append(m); err != nil {
			f.t.Fatal(err)
		}
	}
}

func (f *fixture) count(query string) (n int) {
	f.t.Helper()
	if err := f.db.QueryRow(f.t.Context(), query).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func (f *fixture) addFacts(facts ...fact) {
	f.t.Helper()
	for i := range facts {
		if facts[i].Status == "" {
			facts[i].Status = active
		}
	}
	if err := f.saveFacts(f.t.Context(), "c1", facts, nil); err != nil {
		f.t.Fatal(err)
	}
}

func TestIndexAndSearch(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	talk := []store.Message{
		msg(1, 0, "fiquei puto no valorant ontem", "Bruno"),
		msg(2, 1, "normal", "Ana"),
		msg(3, 60, "bora pedir pizza", "Ana"),
		msg(4, 120, "ainda falando", "Ana"),
	}
	f.clock = later(125)
	f.model.embedErr = errors.New("embeddings fora do ar")
	f.append(talk...)
	if err := f.Index(ctx); err == nil {
		t.Fatal("queria erro")
	}
	f.model.embedErr = nil
	f.say(talk...)
	f.say(talk...)
	if n := f.count("SELECT count(*) FROM episodes"); n != 2 {
		t.Fatal("a conversa em andamento espera; repetir não duplica", n)
	}
	if n := f.count("SELECT count(*) FROM learning_jobs"); n != 2 {
		t.Fatal(n)
	}

	search := func(q EpisodeQuery) []string {
		t.Helper()
		q.ChannelID, q.Limit = "c1", 5
		found, err := f.SearchEpisodes(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, e := range found {
			out = append(out, e.Transcript)
		}
		return out
	}
	valorant, pizza := "Bruno: fiquei puto no valorant ontem\nAna: normal", "Ana: bora pedir pizza"
	if got := search(EpisodeQuery{Text: "pizza"}); !slices.Equal(got, []string{pizza, valorant}) {
		t.Fatalf("%q", got)
	}
	if got := search(EpisodeQuery{Text: "putos"}); len(got) == 0 || got[0] != valorant {
		t.Fatalf("o texto acha pela raiz da palavra, que o embedding do teste não vê: %q", got)
	}
	if n := f.count("SELECT count(*) FROM episodes WHERE langchain_id = '03c473a5-6440-5d43-9985-4e3264770b9b'"); n != 1 {
		t.Fatal("o id do episódio c1:1 é o mesmo que o serviço em Python gerava")
	}
	if got := search(EpisodeQuery{Text: "pizza", AuthorID: "id-bruno"}); !slices.Equal(got, []string{valorant}) {
		t.Fatalf("só onde a pessoa falou: %q", got)
	}
	if got := search(EpisodeQuery{Text: "pizza", AuthorID: "id-brun"}); len(got) != 0 {
		t.Fatalf("prefixo de id não vale: %q", got)
	}
	f.clock = later(60 + 24*60)
	if got := search(EpisodeQuery{Text: "valorant", Days: 1}); !slices.Equal(got, []string{pizza}) {
		t.Fatalf("só do período: %q", got)
	}
	f.say(talk...)
	if n := f.count("SELECT count(*) FROM episodes"); n != 3 {
		t.Fatal("parou de falar, o episódio fecha", n)
	}
}

func TestLearn(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	f.clock = later(500)
	f.addFacts(fact{ID: "velho", SubjectID: "id-bruno", Kind: "habito", Statement: "Bruno joga LoL todo dia.", Source: selfSource, Evidence: []string{"m0"}, ObservedAt: later(-60)})
	f.say(msg(1, 0, "larguei o LoL", "Bruno"), msg(2, 1, "não é Kaio, é Caio", "Ana"))

	var reconcileInput string
	f.model.json = func(name, user string) (any, error) {
		if name == "ExtractionOutput" {
			if !strings.Contains(user, "- id-bruno: Bruno") || !strings.Contains(user, "[m1] Bruno (id=id-bruno): larguei o LoL") {
				t.Error(user)
			}
			return map[string]any{"facts": []candidate{
				{"id-bruno", "habito", "Bruno largou o LoL.", "self", []string{"m1"}},
				{"bot", "licao", "Não chamar o Caio de Kaio.", "other", []string{"m2"}},
				{"id-ana", "gosto", "Sem nome, descartado.", "self", []string{"m2"}},
			}}, nil
		}
		reconcileInput = user
		return map[string]any{"decisions": []map[string]any{
			{"candidate_index": 0, "action": "supersede", "target_fact_id": "velho", "statement": nil},
			{"candidate_index": 1, "action": "add"},
			{"candidate_index": 7, "action": "add"},
		}}, nil
	}
	if worked, err := f.learnNext(ctx); !worked || err != nil {
		t.Fatal(worked, err)
	}
	if !strings.Contains(reconcileInput, "id=velho | kind=habito | observed_at=2026-11-03 | Bruno joga LoL todo dia.") || !strings.Contains(reconcileInput, "(nenhum fato parecido)") {
		t.Error(reconcileInput)
	}
	facts, err := f.facts(ctx, "c1", "id-bruno", 10)
	if err != nil || len(facts) != 1 || facts[0].Statement != "Bruno largou o LoL." || !facts[0].ObservedAt.Equal(later(0)) || !slices.Equal(facts[0].Evidence, []string{"m1"}) {
		t.Fatalf("%+v %v", facts, err)
	}
	if n := f.count("SELECT count(*) FROM facts WHERE langchain_id = 'velho' AND status = 'superseded'"); n != 1 {
		t.Fatal("o antigo fica no histórico")
	}
	if n := f.count("SELECT facts_version FROM member_fact_versions WHERE member_id = 'group:c1'"); n != 1 {
		t.Fatal("lição mexe no cartão do grupo")
	}
	if worked, err := f.learnNext(ctx); worked || err != nil {
		t.Fatal("fila vazia", worked, err)
	}
}

func TestLearnFailure(t *testing.T) {
	f := newFixture(t)
	f.clock = later(500)
	f.say(msg(1, 0, "oi", "Ana"))
	calls := 0
	f.model.json = func(string, string) (any, error) { calls++; return nil, errors.New("modelo caiu") }
	for range 5 {
		if _, err := f.learnNext(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if n := f.count("SELECT count(*) FROM learning_jobs WHERE status = 'failed' AND attempts = 3 AND last_error = 'modelo caiu'"); n != 1 || calls != 3 {
		t.Fatal("desiste depois de 3", n, calls)
	}
}

func TestBackfill(t *testing.T) {
	f := newFixture(t)
	f.clock = later(500)
	f.say(msg(1, 0, "a", "Ana"), msg(2, 100, "b", "Ana"), msg(3, 200, "c", "Ana"))
	if _, err := f.db.Exec(t.Context(), "DELETE FROM learning_jobs WHERE first_seq > 1"); err != nil {
		t.Fatal(err)
	}
	for _, want := range []int64{1, 1, 0} {
		if n, err := f.Backfill(t.Context(), "c1", 1); err != nil || n != want {
			t.Fatal(n, want, err)
		}
	}
}

func TestRefreshCards(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	f.say(msg(1, 0, "oi", "Bruno"))
	f.addFacts(
		fact{ID: "1", SubjectID: "id-bruno", Kind: "gosto", Statement: "Bruno adora café.", Source: otherSource},
		fact{ID: "2", SubjectID: "bot", Kind: "licao", Statement: "Não chamar o Caio de Kaio."},
	)
	var asked []string
	f.model.chat = func(user string) (string, error) { asked = append(asked, user); return " cartão ", nil }
	refresh := func() {
		t.Helper()
		if err := f.refreshCards(ctx); err != nil {
			t.Fatal(err)
		}
	}
	refresh()
	if len(asked) != 1 || asked[0] != "Membro: Bruno\n\nFatos ativos (em ordem de prioridade):\n- [gosto] Bruno adora café. (segundo outro membro)" {
		t.Fatalf("%q", asked)
	}
	if card, err := f.GroupCard(ctx, "c1"); err != nil || card != lessonsTitle+"\n- Não chamar o Caio de Kaio." {
		t.Fatal(card, err)
	}
	if card, err := f.GroupCard(ctx, "c2"); err != nil || card != "" {
		t.Fatal(card, err)
	}
	f.addFacts(fact{ID: "3", SubjectID: "id-bruno", Kind: "gosto", Statement: "Bruno adora chá."})
	refresh()
	if len(asked) != 1 {
		t.Fatal("dentro do intervalo espera")
	}
	f.clock = later(31)
	f.model.chat = func(string) (string, error) { return "", errors.New("caiu") }
	refresh()
	refresh()
	if f.model.chats != 2 {
		t.Fatal("cartão que falhou espera o próximo intervalo", f.model.chats)
	}
	f.clock = later(62)
	f.model.chat = func(string) (string, error) { return "novo", nil }
	refresh()
	if card, _ := f.card(ctx, "c1", "id-bruno"); card != "novo" {
		t.Fatal(card)
	}
}

func TestTurnContext(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	f.clock = later(500)
	f.say(
		msg(1, 0, "tentei hollow knight e desisti", "Bruno"),
		msg(2, 100, "hollow knight de novo", "Ana"),
	)
	f.addFacts(
		fact{ID: "1", SubjectID: "id-bruno", Kind: "opiniao", Statement: "Bruno acha hollow knight difícil.", ObservedAt: later(0)},
		fact{ID: "2", SubjectID: "id-ana", Kind: "gosto", Statement: "Ana adora hollow knight.", Source: otherSource, ObservedAt: later(0)},
	)
	if _, err := f.db.Exec(ctx, "INSERT INTO member_profiles VALUES ('c1', 'id-ana', 'Ana joga de noite.', 1, now())"); err != nil {
		t.Fatal(err)
	}
	turn := Turn{ChannelID: "c1", AuthorID: "id-ana", Text: "o Bruno zerou hollow knight?", RecentFrom: 2}
	got, err := f.TurnContext(ctx, turn)
	want := `[perfil de Ana]
Ana joga de noite.
[perfil de Bruno, citado na mensagem]
- Bruno acha hollow knight difícil.
[o que você sabe sobre o assunto]
- Ana adora hollow knight. (2026-11-03, segundo outro membro)
[conversa antiga parecida, 2026-11-03]
Bruno: tentei hollow knight e desisti`
	if err != nil || got != want {
		t.Fatalf("%v\n%s", err, got)
	}
	f.model.embedErr = errors.New("caiu")
	if got, err = f.TurnContext(ctx, turn); err != nil || !strings.HasPrefix(want, got) || !strings.Contains(got, "perfil de Bruno") || strings.Contains(got, "assunto") {
		t.Fatalf("sem embedding vão os cartões: %v\n%s", err, got)
	}
}

func TestAbout(t *testing.T) {
	f := newFixture(t)
	f.say(msg(1, 0, "oi", "Bruno"))
	f.addFacts(
		fact{ID: "1", SubjectID: "id-bruno", Kind: "opiniao", Statement: "Bruno acha LoL ruim.", ObservedAt: later(2)},
		fact{ID: "2", SubjectID: "id-bruno", Kind: "gosto", Statement: "Bruno adora café.", Source: otherSource, ObservedAt: later(1)},
		fact{ID: "3", SubjectID: "id-bruno", Kind: "opiniao", Statement: "Bruno odeia spoiler.", ObservedAt: later(0)},
	)
	all := "opinião:\n- Bruno acha LoL ruim. (2026-11-03)\n- Bruno odeia spoiler. (2026-11-03)\ngosto:\n- Bruno adora café. (2026-11-03, segundo outro membro)"
	for _, person := range []string{" bruno ", "id-bruno", "<@id-bruno>"} {
		if got, err := f.About(t.Context(), "c1", person, "", 8); err != nil || got != all {
			t.Errorf("%s: %q %v", person, got, err)
		}
	}
	if got, err := f.About(t.Context(), "c1", "bruno", "café", 1); err != nil || !strings.HasPrefix(got, "gosto:\n- Bruno adora café.") {
		t.Error(got, err)
	}
	if got, err := f.About(t.Context(), "c1", "Zé", "", 8); err != nil || got != "(nada registrado sobre Zé)" {
		t.Error(got, err)
	}
	if _, err := f.About(t.Context(), "c1", " ", "", 8); err == nil {
		t.Error("queria erro")
	}
}
