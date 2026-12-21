package text

import (
	"reflect"
	"strings"
	"testing"
)

func TestCut(t *testing.T) {
	if got := Cut("ação", 3); got != "açã" {
		t.Fatalf("corta por caractere, não por byte: %q", got)
	}
	if got := Cut("oi", 10); got != "oi" {
		t.Fatalf("curto passa inteiro: %q", got)
	}
	if got := Ellipsis("abcdef", 3); got != "abc…" {
		t.Fatalf("longo ganha reticências: %q", got)
	}
	if got := Ellipsis("abc", 3); got != "abc" {
		t.Fatalf("no limite passa inteiro: %q", got)
	}
}

func TestSplitMessage(t *testing.T) {
	t.Run("texto curto vira um pedaço só", func(t *testing.T) {
		if got := SplitMessage("oi", 10); !reflect.DeepEqual(got, []string{"oi"}) {
			t.Fatal(got)
		}
	})
	t.Run("prefere quebrar na linha", func(t *testing.T) {
		if got := SplitMessage("aaaa\nbbbb\ncccc", 10); !reflect.DeepEqual(got, []string{"aaaa\nbbbb", "cccc"}) {
			t.Fatalf("%q", got)
		}
	})
	t.Run("linha gigante é cortada no limite", func(t *testing.T) {
		if got := SplitMessage(strings.Repeat("a", 25), 10); len(got) != 3 || len(got[2]) != 5 {
			t.Fatalf("%q", got)
		}
	})
	t.Run("emoji conta como o Discord conta e nunca é partido", func(t *testing.T) {
		got := SplitMessage(strings.Repeat("😀", 6), 5)
		if len(got) != 3 || got[0] != "😀😀" {
			t.Fatalf("%q", got)
		}
	})
}

func TestSearchTerms(t *testing.T) {
	cases := map[string][]string{
		"Lembra quando o Bruno jogou Valorant?": {"bruno", "jogou", "valorant"},
		"ação ações":                            {"acao", "acoe"},
		"os jogos do jogo":                      {"jogo"},
		"gol 7 a 1":                             {"gol", "7", "1"},
		"o que é isso":                          {},
	}
	for in, want := range cases {
		got := SearchTerms(in)
		if len(got) == 0 && len(want) == 0 {
			continue
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%q: veio %q, queria %q", in, got, want)
		}
	}
}
