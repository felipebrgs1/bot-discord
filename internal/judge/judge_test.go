package judge

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

var ctx = context.Background()

func serve(t *testing.T, reply string) (*Judge, *map[string]any) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer k" {
			t.Error("sem chave")
		}
		got = nil
		json.NewDecoder(r.Body).Decode(&got)
		if reply == "erro" {
			w.WriteHeader(500)
		}
		io.WriteString(w, reply)
	}))
	t.Cleanup(srv.Close)
	j := New("k")
	j.URL = srv.URL
	return j, &got
}

func TestChoose(t *testing.T) {
	j, got := serve(t, `{"answers":{"verdict":{"type":"choice","choice":"pizza","confidence":0.8,"probabilities":{"pizza":0.8,"açaí":0.2}}}}`)
	out, err := j.Choose(ctx, "c1", " o que comer? ", []string{" açaí", "pizza", "Pizza", ""}, "com fome")
	if err != nil {
		t.Fatal(err)
	}
	block := "veredito: pizza (confiança 80%)\n```\npizza ████████░░ 80%\naçaí  ██░░░░░░░░ 20%\n```"
	if !strings.HasSuffix(out, "\n"+block) || !strings.HasPrefix(out, "ok: o bloco") {
		t.Fatal(out)
	}
	if taken := j.Take("c1"); !reflect.DeepEqual(taken, []string{block}) || len(j.Take("c1")) != 0 {
		t.Fatal("o veredito sai uma vez só", taken)
	}
	if !reflect.DeepEqual((*got)["state"], map[string]any{"question": "o que comer?", "context": "com fome"}) {
		t.Fatal((*got)["state"])
	}
	verdict := (*got)["questions"].(map[string]any)["verdict"].(map[string]any)
	if verdict["instructions"] != "Pick the best answer to `question`, taking `context` into account." ||
		!reflect.DeepEqual(verdict["criteria"], map[string]any{"açaí": nil, "pizza": nil}) {
		t.Fatal(verdict)
	}
	for name, options := range map[string][]string{"uma": {"a", "A "}, "muitas": strings.Split("abcdefghijk", "")} {
		if _, err := j.Choose(ctx, "c1", "x", options, ""); err == nil {
			t.Error(name)
		}
	}
	if _, err := j.Choose(ctx, "c1", " ", []string{"a", "b"}, ""); err == nil {
		t.Error("pergunta vazia")
	}
}

func TestYesOrNo(t *testing.T) {
	for reply, want := range map[string]string{
		"0.65": "veredito: sim (65%)", "0.5": "veredito: dividido (50%)", "0.35": "veredito: não (35%)", "0": "veredito: não (0%)",
	} {
		j, got := serve(t, `{"answers":{"verdict":{"type":"noul","noul":`+reply+`}}}`)
		out, err := j.YesOrNo(ctx, "c1", "vai?", "")
		if err != nil || !strings.Contains(out, want) {
			t.Error(out, err)
		}
		if !reflect.DeepEqual((*got)["state"], map[string]any{"question": "vai?"}) {
			t.Error((*got)["state"])
		}
	}
	for _, reply := range []string{"erro", "{}", `{"answers":{"verdict":{"type":"choice","choice":"a","confidence":1}}}`} {
		j, _ := serve(t, reply)
		if _, err := j.YesOrNo(ctx, "c1", "vai?", ""); err == nil || len(j.Take("c1")) != 0 {
			t.Error(reply, err)
		}
	}
	if _, err := New("").YesOrNo(ctx, "c1", "vai?", ""); err == nil || !strings.Contains(err.Error(), "TYPESAFE_API_KEY") {
		t.Error(err)
	}
}

func TestPrejudge(t *testing.T) {
	quiz := "Capital do Brasil?\nA) Rio\nb. Brasília\nque é nova\n(C) Salvador"
	j, got := serve(t, `{"answers":{"verdict":{"type":"choice","choice":"B","confidence":0.9,"probabilities":{"B":0.9}}}}`)
	if note := j.Prejudge(ctx, "c1", quiz); !strings.Contains(note, "alternativa B (confiança 90%)") || len(j.Take("c1")) != 1 {
		t.Fatal(note)
	}
	criteria := (*got)["questions"].(map[string]any)["verdict"].(map[string]any)["criteria"]
	if !reflect.DeepEqual(criteria, map[string]any{"A": "Rio", "B": "Brasília\nque é nova", "C": "Salvador"}) {
		t.Fatal(criteria)
	}
	for _, not := range []string{"A) sem enunciado\nB) x", "só uma\nA) x", "conversa normal\na gente vai", "pula\nB) x\nC) y"} {
		if note := j.Prejudge(ctx, "c1", not); note != "" {
			t.Errorf("%q não é questão: %s", not, note)
		}
	}
	if New("").Prejudge(ctx, "c1", quiz) != "" {
		t.Fatal("sem chave não julga")
	}
}
