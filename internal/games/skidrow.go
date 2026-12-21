// Package games procura jogos no Skidrow e lê bibliotecas da Steam.
package games

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strings"

	"github.com/felipebrgs1/bot-discord/internal/text"
	"github.com/felipebrgs1/bot-discord/internal/web"
)

const (
	pageBytes = 2 << 20
	maxHits   = 3
)

// Catalog busca no Skidrow Reloaded; o catálogo da Steam corrige nome grudado ("thesims" → "The Sims 4").
type Catalog struct {
	Fetch *web.Fetcher

	skidrowURL, steamURL string
}

type Hit struct{ Title, URL, Cover string }

// Results é uma busca feita; CorrectedFrom é o nome pedido, quando foi preciso corrigir.
type Results struct {
	Name, CorrectedFrom, SearchURL string
	Hits                           []Hit
}

// Text é a lista numerada; sem resultado, o link da busca.
func (r Results) Text() string {
	if len(r.Hits) == 0 {
		return "(nada encontrado; busca: " + r.SearchURL + ")"
	}
	var lines []string
	if r.CorrectedFrom != "" {
		lines = append(lines, "Nome corrigido: "+r.CorrectedFrom+" → "+r.Name)
	}
	for i, h := range r.Hits {
		lines = append(lines, fmt.Sprintf("%d. %s\n%s", i+1, h.Title, h.URL))
	}
	return strings.Join(lines, "\n")
}

// Search traz os 3 primeiros resultados.
func (c *Catalog) Search(ctx context.Context, name string) (Results, error) {
	name = text.OneLine(name)
	if name == "" {
		return Results{}, errors.New("informe o nome do jogo (ex.: the sims)")
	}
	direct, err := c.search(ctx, name)
	if err != nil || len(direct.Hits) > 0 {
		return direct, err
	}
	official := c.officialName(ctx, name)
	if official == "" || strings.EqualFold(official, name) {
		return direct, nil
	}
	fixed, err := c.search(ctx, official)
	if err != nil {
		return Results{}, err
	}
	if len(fixed.Hits) == 0 {
		return direct, nil
	}
	fixed.CorrectedFrom = name
	return fixed, nil
}

func (c *Catalog) search(ctx context.Context, name string) (Results, error) {
	// A ordem dos parâmetros é a do formulário do site.
	searchURL := cmp.Or(c.skidrowURL, "https://www.skidrowreloaded.com/") + "?s=" + url.QueryEscape(name) + "&x=15&y=25"
	page, err := c.page(ctx, searchURL)
	if err != nil {
		return Results{}, err
	}
	return Results{Name: name, SearchURL: searchURL, Hits: parseHits(page)}, nil
}

func (c *Catalog) page(ctx context.Context, rawURL string) (string, error) {
	page, err := c.Fetch.Get(ctx, rawURL, pageBytes)
	if err != nil {
		return "", err
	}
	if !page.OK() {
		return "", fmt.Errorf("HTTP %d no Skidrow", page.Status)
	}
	return string(page.Body), nil
}

var (
	imgTag    = regexp.MustCompile(`(?i)<img[^>]+>`)
	srcAttr   = regexp.MustCompile(`(?i)\ssrc="([^"]+)"`)
	altAttr   = regexp.MustCompile(`(?i)\salt="([^"]*)"`)
	postLink  = regexp.MustCompile(`(?is)<h2[^>]*>\s*<a\s+href="([^"]*)"[^>]*>(.*?)</a>\s*</h2>`)
	anyTag    = regexp.MustCompile(`<[^>]+>`)
	magnetURI = regexp.MustCompile(`magnet:\?[^"<>\s]+`)
	marks     = strings.NewReplacer("™", "", "®", "", "©", "")
)

func parseHits(page string) []Hit {
	covers := map[string]string{}
	for _, tag := range imgTag.FindAllString(page, -1) {
		src, alt := srcAttr.FindStringSubmatch(tag), altAttr.FindStringSubmatch(tag)
		if src == nil || alt == nil {
			continue
		}
		if title := html.UnescapeString(strings.TrimSpace(alt[1])); covers[title] == "" {
			covers[title] = strings.TrimSpace(src[1])
		}
	}
	var hits []Hit
	for _, m := range postLink.FindAllStringSubmatch(page, -1) {
		link, title := strings.TrimSpace(m[1]), html.UnescapeString(strings.TrimSpace(anyTag.ReplaceAllString(m[2], "")))
		if link == "" || title == "" {
			continue
		}
		if hits = append(hits, Hit{title, link, covers[title]}); len(hits) == maxHits {
			break
		}
	}
	return hits
}

// officialName é o primeiro resultado da loja da Steam; vazio se não achou.
func (c *Catalog) officialName(ctx context.Context, name string) string {
	page, err := c.Fetch.Get(ctx, cmp.Or(c.steamURL, "https://store.steampowered.com")+"/api/storesearch/?l=english&cc=BR&term="+url.QueryEscape(name), pageBytes)
	var found struct {
		Items []struct{ Name string } `json:"items"`
	}
	if err != nil || json.Unmarshal(page.Body, &found) != nil || len(found.Items) == 0 {
		return ""
	}
	return text.OneLine(marks.Replace(found.Items[0].Name))
}

// Magnet tira o link magnet da página de uma postagem.
func (c *Catalog) Magnet(ctx context.Context, postURL string) (string, error) {
	page, err := c.page(ctx, postURL)
	if err != nil {
		return "", err
	}
	magnet := magnetURI.FindString(page)
	if magnet == "" {
		return "", errors.New("magnet não encontrado na página")
	}
	return html.UnescapeString(magnet), nil
}
