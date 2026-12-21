package memory

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/felipebrgs1/bot-discord/internal/store"
)

var start = time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)

func later(minutes int) time.Time { return start.Add(time.Duration(minutes) * time.Minute) }

// msg é uma fala do canal c1; o id da mensagem é m<seq> e o da pessoa, id-<nome>.
func msg(seq, minute int, body, author string) store.Message {
	return store.Message{
		Seq: int64(seq), ChannelID: "c1", MessageID: fmt.Sprintf("m%d", seq), AuthorID: "id-" + strings.ToLower(author),
		AuthorName: author, Body: body, CreatedAt: later(minute), FromBot: author == "Bot",
	}
}

func TestSegment(t *testing.T) {
	cut := func(now int, messages ...store.Message) []int {
		sizes := []int{}
		for _, e := range segment(messages, later(now)) {
			sizes = append(sizes, len(e.messages))
		}
		return sizes
	}
	if got := cut(100, msg(1, 0, "a", "Ana"), msg(2, 30, "b", "Ana"), msg(3, 61, "c", "Ana")); !reflect.DeepEqual(got, []int{2, 1}) {
		t.Error("silêncio de mais de 30 min fecha", got)
	}
	if got := cut(90, msg(1, 0, "a", "Ana"), msg(2, 61, "b", "Ana")); !reflect.DeepEqual(got, []int{1}) {
		t.Error("conversa em andamento fica de fora", got)
	}
	var many, long []store.Message
	for i := range 41 {
		many = append(many, msg(i+1, 0, "a", "Ana"))
	}
	for i := range 3 {
		long = append(long, msg(i+1, 0, strings.Repeat("é", 1400), "Ana"))
	}
	if got := cut(0, many...); !reflect.DeepEqual(got, []int{40}) {
		t.Error("teto de mensagens", got)
	}
	if got := cut(0, long...); !reflect.DeepEqual(got, []int{2}) {
		t.Error("teto de caracteres", got)
	}
	if got := cut(0); len(got) != 0 {
		t.Error(got)
	}
	e := episode{"c1", []store.Message{msg(7, 0, "oi\n gente", "Ana"), msg(8, 1, "", "Bruno"), msg(9, 1, "olá", "Bot"), msg(10, 2, "x", "Ana")}}
	if e.transcript() != "Ana: oi gente\nBot: olá\nAna: x" || !slices.Equal(e.participants(), []string{"id-ana", "id-bruno"}) || e.key() != "c1:7" {
		t.Error(e.transcript(), e.participants(), e.key())
	}
	if (episode{"c1", []store.Message{msg(1, 0, "cadê vocês", "Bot"), msg(2, 0, " ", "Ana")}}).worthIndexing() {
		t.Error("só o bot falou")
	}
}

func TestValidate(t *testing.T) {
	members := []member{{"id-bruno", "Bruno", []string{"Bruno"}}, {"id-caio", "Caio", []string{"Caio"}}, {"id-bot", "Bot", []string{"Bot"}}}
	e := episode{"c1", []store.Message{msg(1, 0, "o bruno largou Elden Ring. eu gosto de café", "Ana"), msg(2, 1, "kkk", "Bot")}}
	ok := candidate{"id-ana", "gosto", "Ana gosta de café.", "self", []string{"m1"}}
	with := func(change func(*candidate)) candidate { c := ok; change(&c); return c }
	cases := []struct {
		name string
		c    candidate
		want bool
	}{
		{"de quem falou", ok, true},
		{"de quem foi citado", candidate{"id-bruno", "opiniao", "Bruno largou Elden Ring.", "other", []string{"m1"}}, true},
		{"citado não fala de si", candidate{"id-bruno", "opiniao", "Bruno largou Elden Ring.", "self", []string{"m1"}}, false},
		{"de quem nem foi citado", candidate{"id-caio", "opiniao", "Caio largou Elden Ring.", "other", []string{"m1"}}, false},
		{"do próprio bot como pessoa", candidate{"id-bot", "gosto", "Bot gosta de café.", "other", []string{"m1"}}, false},
		{"evidência de fora", with(func(c *candidate) { c.Evidence = []string{"m1", "m9"} }), false},
		{"evidência do bot", with(func(c *candidate) { c.Evidence = []string{"m2"} }), false},
		{"sem evidência", with(func(c *candidate) { c.Evidence = nil }), false},
		{"tipo desconhecido", with(func(c *candidate) { c.Kind = "fofoca" }), false},
		{"sem o nome", with(func(c *candidate) { c.Statement = "Gosta de café." }), false},
		{"frase longa", with(func(c *candidate) { c.Statement = "Ana " + strings.Repeat("a", 200) }), false},
		{"origem que o modelo não pode criar", with(func(c *candidate) { c.Source = "legacy" }), false},
		{"do grupo", candidate{"group:c1", "piada_interna", "Sextou é sagrado.", "other", []string{"m1"}}, true},
		{"grupo com tipo de pessoa", candidate{"group:c1", "gosto", "O grupo gosta de sexta.", "other", []string{"m1"}}, false},
		{"pessoa com tipo de grupo", with(func(c *candidate) { c.Kind = "evento" }), false},
		{"grupo de outro canal", candidate{"group:c2", "combinado", "Sexta é sagrada.", "other", []string{"m1"}}, false},
		{"lição do bot", candidate{"bot", "licao", "Não chamar o Caio de Kaio.", "other", []string{"m1"}}, true},
		{"lição em pessoa", with(func(c *candidate) { c.Kind = "licao" }), false},
	}
	for _, c := range cases {
		if got := len(validate([]candidate{c.c}, e, members)) == 1; got != c.want {
			t.Errorf("%s: aceito=%v", c.name, got)
		}
	}
	if got := validate([]candidate{ok, with(func(c *candidate) { c.Statement = " ana  gosta de CAFÉ. " })}, e, members); len(got) != 1 {
		t.Error("repetido entra uma vez", got)
	}
}

func TestDecision(t *testing.T) {
	e := episode{"c1", []store.Message{msg(10, 50, "larguei o LoL", "Bruno")}}
	c := candidate{"id-bruno", "habito", "Bruno largou o LoL.", "self", []string{"m10"}}
	old := fact{ID: "f1", SubjectID: "id-bruno", Kind: "fato", Statement: "Bruno joga LoL.", Status: active, Evidence: []string{"m1"}, ObservedAt: later(60)}
	do := func(action, target, statement string) (*fact, string) {
		d := decision{Action: action}
		if target != "" {
			d.Target = &target
		}
		if statement != "" {
			d.Statement = &statement
		}
		return d.apply(c, []fact{old, {ID: "f2", SubjectID: "id-ana"}}, e)
	}
	if save, old := do("add", "", ""); save == nil || save.ID == "" || save.Statement != c.Statement || !save.ObservedAt.Equal(later(50)) || save.EpisodeKey != "c1:10" || old != "" {
		t.Error("add", save, old)
	}
	if save, replaced := do("update", "f1", "Bruno largou o LoL de vez."); save == nil || save.ID != "f1" || save.Statement != "Bruno largou o LoL de vez." ||
		save.Kind != "habito" || !slices.Equal(save.Evidence, []string{"m1", "m10"}) || !save.ObservedAt.Equal(later(60)) || replaced != "" {
		t.Error("update", save, replaced)
	}
	if save, replaced := do("supersede", "f1", ""); save == nil || save.ID == "f1" || replaced != "f1" {
		t.Error("supersede", save, replaced)
	}
	for _, d := range [][3]string{{"noop", "", ""}, {"noop", "f1", ""}, {"update", "inventado", ""}, {"supersede", "f2", ""}, {"update", "", ""}, {"add", "", strings.Repeat("a", 201)}} {
		if save, replaced := do(d[0], d[1], d[2]); save != nil || replaced != "" {
			t.Error("não devia mudar nada:", d[:2], save, replaced)
		}
	}
}

func TestCards(t *testing.T) {
	facts := []fact{
		{Statement: "Bruno fala 'é isso aí'.", Kind: "bordao", ObservedAt: later(30)},
		{Statement: "Bruno acha Elden Ring difícil.", Kind: "opiniao", ObservedAt: later(10)},
		{Statement: "Bruno adora café.", Kind: "gosto", Source: otherSource, ObservedAt: later(20)},
	}
	all := []string{"- Bruno adora café. (segundo outro membro)", "- Bruno acha Elden Ring difícil.", "- Bruno fala 'é isso aí'."}
	if got := factLines(facts, 200); !slices.Equal(got, all) {
		t.Errorf("%q", got)
	}
	if got := factLines(facts, 80); !slices.Equal(got, all[:2]) {
		t.Errorf("corta em linha inteira: %q", got)
	}
	lessons := []fact{{Statement: "Não chamar o Caio de Kaio."}}
	got := groupCard(lessons, strings.Repeat("O grupo adora sextou. ", 100))
	if !strings.HasPrefix(got, lessonsTitle+"\n- Não chamar o Caio de Kaio.\n\nO grupo adora") || utf8.RuneCountInString(got) > groupCardChars {
		t.Error(got)
	}
	if got := groupCard(nil, "Sextou é sagrado."); got != "Sextou é sagrado." {
		t.Error(got)
	}
	if got := groupCard(lessons, ""); got != lessonsTitle+"\n- Não chamar o Caio de Kaio." {
		t.Error(got)
	}
}

func TestMentioned(t *testing.T) {
	members := []member{{"id-ana", "Ana", []string{"Ana"}}, {"id-bruno", "Bruno", []string{"Bruno", "Brunão"}}, {"id-caio", "Caio", []string{"Caio"}}, {"id-x", "X", []string{"x"}}}
	for message, want := range map[string][]string{
		"comprei banana pro BRUNÃO jogar": {"id-bruno"},
		"x ana_1 anã":                     nil,
		"banana da Ana":                   {"id-ana"},
		"Ana, Bruno e Caio":               {"id-ana", "id-bruno"},
	} {
		if got := mentioned(message, members, "id-0", nil, 2); !slices.Equal(got, want) {
			t.Errorf("%q: %v", message, got)
		}
	}
	if got := mentioned("Bruno e Ana", members, "id-ana", []string{"id-ana", "id-caio"}, 2); !slices.Equal(got, []string{"id-caio", "id-bruno"}) {
		t.Error("menção primeiro, quem fala nunca", got)
	}
}

func TestAssemble(t *testing.T) {
	got := assemble([]section{
		{"[a]", []string{"um", "  ", "dois", "três"}, 11},
		{"[vazia]", []string{" "}, 100},
		{"[b]", []string{"quatro"}, 100},
	})
	if got != "[a]\num\ndois\n[b]\nquatro" {
		t.Errorf("%q", got)
	}
	long := []string{strings.Repeat("x", 990)}
	if got := assemble([]section{{"[1]", long, 1000}, {"[2]", long, 1000}, {"[3]", long, 1000}}); strings.Contains(got, "[3]") || len(got) > turnChars {
		t.Error("teto total", len(got))
	}
}
