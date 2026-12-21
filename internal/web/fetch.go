// Package web lê a internet para o agente: páginas, arquivos e busca.
package web

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/felipebrgs1/bot-discord/internal/text"
)

const (
	// Sites barram cliente que não parece navegador.
	browserUA = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36"

	pageTimeout     = 20 * time.Second
	downloadTimeout = 2 * time.Minute
	maxPageBytes    = 2 << 20

	minLine   = 40
	pageChars = 8000
	pageMax   = 20000
)

var errPrivate = errors.New("destino interno bloqueado")

// Faixas que o netip considera globais mas não são internet: CGNAT (Tailscale), testes, reservadas e NAT64.
var reserved = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"), netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("240.0.0.0/4"), netip.MustParsePrefix("64:ff9b::/96"),
}

func isPublic(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	for _, p := range reserved {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

// Fetcher busca URLs vindas da conversa. A guarda contra a rede interna fica na
// conexão, então vale também para redirecionamento e DNS que muda de resposta.
type Fetcher struct{ client *http.Client }

// NewFetcher cria o Fetcher; allowPrivate libera a rede interna (só para teste local).
func NewFetcher(allowPrivate bool) *Fetcher {
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	if !allowPrivate {
		dialer.Control = func(_, address string, _ syscall.RawConn) error {
			to, err := netip.ParseAddrPort(address)
			if err != nil || !isPublic(to.Addr()) {
				return errPrivate
			}
			return nil
		}
	}
	return &Fetcher{&http.Client{Transport: &http.Transport{DialContext: dialer.DialContext, ForceAttemptHTTP2: true, IdleConnTimeout: time.Minute}}}
}

// ParseURL aceita só http e https com host.
func ParseURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("URL inválida (use http/https)")
	}
	return u, nil
}

// Page é uma resposta HTTP lida até o teto pedido.
type Page struct {
	Status      int
	ContentType string
	Body        []byte
	Truncated   bool
}

func (p Page) OK() bool { return p.Status >= 200 && p.Status < 300 }

// Get lê no máximo maxBytes do corpo. Status de erro não é erro: fica em Page.Status.
func (f *Fetcher) Get(ctx context.Context, rawURL string, maxBytes int64) (Page, error) {
	ctx, cancel := context.WithTimeout(ctx, pageTimeout)
	defer cancel()
	res, err := f.open(ctx, rawURL)
	if err != nil {
		return Page{}, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, maxBytes+1))
	if err != nil {
		return Page{}, err
	}
	kind, _, _ := strings.Cut(res.Header.Get("Content-Type"), ";")
	page := Page{Status: res.StatusCode, ContentType: strings.TrimSpace(kind), Body: body}
	if int64(len(body)) > maxBytes {
		page.Body, page.Truncated = body[:maxBytes], true
	}
	return page, nil
}

// Download grava o corpo em path e devolve o tamanho; acima de maxBytes desiste e apaga.
func (f *Fetcher) Download(ctx context.Context, rawURL, path string, maxBytes int64) (size int64, err error) {
	ctx, cancel := context.WithTimeout(ctx, downloadTimeout)
	defer cancel()
	res, err := f.open(ctx, rawURL)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("HTTP %d", res.StatusCode)
	}
	file, err := os.Create(path)
	if err != nil {
		return 0, err
	}
	defer func() {
		err = errors.Join(err, file.Close())
		if err != nil {
			os.Remove(path)
		}
	}()
	size, err = io.Copy(file, io.LimitReader(res.Body, maxBytes+1))
	if err == nil && size > maxBytes {
		err = fmt.Errorf("arquivo passa do teto de %d MB", maxBytes>>20)
	}
	return size, err
}

func (f *Fetcher) open(ctx context.Context, rawURL string) (*http.Response, error) {
	u, err := ParseURL(rawURL)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", browserUA)
	return f.client.Do(req)
}

var (
	titleTag = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)
	noise    = regexp.MustCompile(`(?is)<script[^>]*>.*?</script>|<style[^>]*>.*?</style>|<noscript[^>]*>.*?</noscript>`)
	anyTag   = regexp.MustCompile(`<[^>]+>`)
)

// ReadPage devolve o título e o texto legível da página, até maxChars (0 = 8000).
func (f *Fetcher) ReadPage(ctx context.Context, rawURL string, maxChars int) (string, error) {
	page, err := f.Get(ctx, rawURL, maxPageBytes)
	if err != nil {
		return "", err
	}
	if !page.OK() {
		return "", fmt.Errorf("HTTP %d", page.Status)
	}
	title, body := htmlText(strings.ToValidUTF8(string(page.Body), ""))
	if body == "" {
		return "", errors.New("página sem texto extraível")
	}
	if title != "" {
		body = "Título: " + title + "\n\n" + body
	}
	if maxChars <= 0 {
		maxChars = pageChars
	}
	return text.Cut(body, min(maxChars, pageMax)), nil
}

// htmlText tira título e linhas longas (as curtas são menu e botão). Regex basta para matéria.
func htmlText(page string) (title, body string) {
	if m := titleTag.FindStringSubmatch(page); m != nil {
		title = text.OneLine(html.UnescapeString(anyTag.ReplaceAllString(m[1], "")))
	}
	plain := html.UnescapeString(anyTag.ReplaceAllString(noise.ReplaceAllString(page, " "), " "))
	var lines []string
	for line := range strings.Lines(plain) {
		if line = text.OneLine(line); len([]rune(line)) > minLine {
			lines = append(lines, line)
		}
	}
	return title, strings.Join(lines, "\n")
}
