// Package text reúne os cortes e a normalização de texto usados pelo bot todo.
package text

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf16"

	"golang.org/x/text/unicode/norm"
)

// DiscordMax é o teto de uma mensagem do Discord.
const DiscordMax = 2000

// Cut devolve no máximo limit caracteres.
func Cut(s string, limit int) string {
	n := 0
	for i := range s {
		if n == limit {
			return s[:i]
		}
		n++
	}
	return s
}

// Ellipsis corta como Cut e marca o corte com reticências.
func Ellipsis(s string, limit int) string {
	if cut := Cut(s, limit); len(cut) < len(s) {
		return cut + "…"
	}
	return s
}

// OneLine troca qualquer sequência de espaços e quebras por um espaço.
func OneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// JoinNonEmpty junta as partes que têm texto.
func JoinNonEmpty(sep string, parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(p string) bool { return p == "" }), sep)
}

// SplitMessage quebra a resposta em pedaços que cabem numa mensagem, de
// preferência na quebra de linha. Conta em UTF-16, a conta mais apertada do Discord.
func SplitMessage(s string, limit int) []string {
	var chunks []string
	for {
		end := utf16Prefix(s, limit)
		if end == len(s) {
			if s != "" || len(chunks) == 0 {
				chunks = append(chunks, s)
			}
			return chunks
		}
		// A quebra logo depois do limite também serve: ela não entra no pedaço.
		if nl := strings.LastIndexByte(s[:end+1], '\n'); nl > 0 {
			end = nl
		}
		chunks = append(chunks, s[:end])
		s = strings.TrimPrefix(s[end:], "\n")
	}
}

// utf16Prefix é o tamanho em bytes do maior prefixo com até limit unidades UTF-16.
func utf16Prefix(s string, limit int) int {
	n := 0
	for i, r := range s {
		n += max(utf16.RuneLen(r), 1)
		if n > limit {
			return i
		}
	}
	return len(s)
}

var stopwords = func() map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields(`que qual quais quem onde quando como porque por pra pro para
		com sem uma uns umas dos das nos nas num numa pelo pela
		isso isto esse essa este esta aquele aquela ele ela eles elas
		meu minha seu sua nosso nossa voce vcs mais mas muito sobre
		foi era tem ter ser sao estao the and lembra`) {
		out[w] = true
	}
	return out
}()

// SearchTerms tira os termos de busca de um texto livre: sem acento, sem
// palavras vazias do português e com o plural simples cortado.
func SearchTerms(s string) []string {
	plain := strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Mn, r) {
			return -1
		}
		return r
	}, norm.NFD.String(strings.ToLower(s)))
	var out []string
	for _, term := range strings.FieldsFunc(plain, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) }) {
		number := strings.IndexFunc(term, func(r rune) bool { return !unicode.IsNumber(r) }) < 0
		size := len([]rune(term))
		if (size < 3 && !number) || stopwords[term] {
			continue
		}
		if size > 3 {
			term = strings.TrimSuffix(term, "s")
		}
		if !stopwords[term] && !slices.Contains(out, term) {
			out = append(out, term)
		}
	}
	return out
}
