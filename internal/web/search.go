package web

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

const searchTimeout = 30 * time.Second

// Search pesquisa no Tavily e, se ele falhar ou não achar nada, no Firecrawl. Só entra quem tem chave.
type Search struct {
	TavilyKey, FirecrawlKey string

	// FirecrawlURL só muda em teste.
	FirecrawlURL string
	tavilyURL    string
}

type result struct {
	Title       string `json:"title"`
	URL         string `json:"url"`
	Content     string `json:"content"`
	Snippet     string `json:"snippet"`
	Description string `json:"description"`
	Published   string `json:"published_date"`
	Date        string `json:"date"`
}

// Run devolve os resultados em texto para o modelo. limit vai de 1 a 10 (0 = 5).
func (s *Search) Run(ctx context.Context, query string, limit int) (string, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return "", errors.New("query vazia")
	}
	limit = min(max(cmp.Or(limit, 5), 1), 10)
	var providers []func(context.Context, string, int) (string, error)
	if s.TavilyKey != "" {
		providers = append(providers, s.tavily)
	}
	if s.FirecrawlKey != "" {
		providers = append(providers, s.firecrawl)
	}
	if len(providers) == 0 {
		return "", errors.New("nenhum buscador configurado (TAVILY_API_KEY ou FIRECRAWL_API_KEY)")
	}
	var failures []error
	for _, search := range providers {
		found, err := search(ctx, query, limit)
		if err != nil {
			failures = append(failures, err)
		} else if found != "" {
			return found, nil
		}
	}
	if len(failures) == len(providers) {
		return "", errors.Join(failures...)
	}
	return "(sem resultados para essa busca)", nil
}

func (s *Search) tavily(ctx context.Context, query string, limit int) (string, error) {
	var out struct {
		Answer  string   `json:"answer"`
		Results []result `json:"results"`
	}
	err := postJSON(ctx, "tavily", cmp.Or(s.tavilyURL, "https://api.tavily.com")+"/search", s.TavilyKey, map[string]any{
		"query": query, "max_results": limit, "search_depth": "basic", "include_answer": true, "include_published_date": true,
	}, &out)
	if err != nil || len(out.Results) == 0 {
		return "", err
	}
	list := format(out.Results, limit)
	if out.Answer != "" {
		list = "Resposta direta: " + out.Answer + "\n" + list
	}
	return list, nil
}

func (s *Search) firecrawl(ctx context.Context, query string, limit int) (string, error) {
	var out struct {
		Data struct {
			Web  []result `json:"web"`
			News []result `json:"news"`
		} `json:"data"`
	}
	err := postJSON(ctx, "firecrawl", s.firecrawlSearch(), s.FirecrawlKey, map[string]any{
		"query": query, "limit": limit, "sources": []string{"web", "news"}, "country": "BR",
	}, &out)
	if err != nil {
		return "", err
	}
	var sections []string
	if len(out.Data.News) > 0 {
		sections = append(sections, "Notícias:", format(out.Data.News, limit))
	}
	if len(out.Data.Web) > 0 {
		sections = append(sections, "Web:", format(out.Data.Web, limit))
	}
	return strings.Join(sections, "\n"), nil
}

func (s *Search) firecrawlSearch() string {
	return cmp.Or(s.FirecrawlURL, "https://api.firecrawl.dev") + "/v2/search"
}

type NewsItem struct{ Title, URL, Excerpt, Date string }

// News traz as notícias das últimas 24 horas, pelo Firecrawl, da mais nova para a mais velha.
func (s *Search) News(ctx context.Context, query string, limit int) ([]NewsItem, error) {
	if s.FirecrawlKey == "" {
		return nil, errors.New("FIRECRAWL_API_KEY não definido")
	}
	var out struct {
		Data struct {
			News []result `json:"news"`
		} `json:"data"`
	}
	err := postJSON(ctx, "firecrawl", s.firecrawlSearch(), s.FirecrawlKey, map[string]any{
		"query": query, "limit": limit, "sources": []string{"news"}, "tbs": "sbd:1,qdr:d", "country": "BR",
	}, &out)
	var items []NewsItem
	for _, r := range out.Data.News {
		items = append(items, NewsItem{Title: r.Title, URL: r.URL, Excerpt: r.Snippet, Date: r.Date})
	}
	return items, err
}

func format(results []result, limit int) string {
	var lines []string
	for i, r := range results[:min(limit, len(results))] {
		line := fmt.Sprintf("%d. %s\n   Link: %s", i+1, r.Title, r.URL)
		if date := cmp.Or(r.Published, r.Date); date != "" {
			line += " | " + date
		}
		if excerpt := cmp.Or(r.Content, r.Snippet, r.Description); excerpt != "" {
			line += "\n   " + excerpt
		}
		lines = append(lines, line)
	}
	return strings.Join(lines, "\n")
}

func postJSON(ctx context.Context, name, url, key string, body, out any) error {
	ctx, cancel := context.WithTimeout(ctx, searchTimeout)
	defer cancel()
	payload, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("%s HTTP %d", name, res.StatusCode)
	}
	return json.NewDecoder(res.Body).Decode(out)
}
