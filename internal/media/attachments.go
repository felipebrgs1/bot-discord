package media

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/felipebrgs1/bot-discord/internal/llm"
	"github.com/felipebrgs1/bot-discord/internal/text"
	"github.com/felipebrgs1/bot-discord/internal/web"
)

const (
	// MaxImages é quantas imagens entram num turno.
	MaxImages        = 3
	maxImageBytes    = 3 << 20
	maxImageDownload = 20 << 20

	maxTextFiles = 3
	maxTextBytes = 512 << 10
	maxTextChars = 20_000
)

var (
	videoExtensions = strings.Fields("mp4 mov mkv webm m4v avi mpg mpeg wmv flv ts 3gp")
	textExtensions  = strings.Fields(`txt md markdown csv tsv json jsonl log yaml yml xml ini toml env html css js ts jsx tsx
		py go rs java kt c h cpp cs rb php lua sh sql srt vtt`)
)

func hasExtension(name string, extensions []string) bool {
	dot := strings.LastIndexByte(name, '.')
	return dot > 0 && slices.Contains(extensions, strings.ToLower(name[dot+1:]))
}

// IsText diz se o anexo é arquivo de texto (message.txt, código...).
func IsText(name, contentType string) bool {
	return strings.HasPrefix(contentType, "text/") || hasExtension(name, textExtensions)
}

// Attachment é um arquivo que alguém subiu no Discord.
type Attachment struct {
	URL, Name, ContentType string
	Size                   int64
}

// FitAttachment leva o vídeo que a pessoa subiu para o outbox do canal, comprimido se passar do teto.
func (m *Media) FitAttachment(ctx context.Context, a Attachment, channelID string) (string, error) {
	if _, err := web.ParseURL(a.URL); err != nil {
		return "", errors.New("URL do anexo inválida")
	}
	if !strings.HasPrefix(a.ContentType, "video/") && !hasExtension(a.Name, videoExtensions) {
		return "", errors.New("só aceito arquivo de vídeo (mp4, mov, webm, mkv...)")
	}
	if a.Size > maxSource {
		return "", fmt.Errorf("arquivo de %d MB; o teto de fonte é 200 MB", a.Size>>20)
	}
	work, done, err := m.workDir(channelID)
	if err != nil {
		return "", err
	}
	defer done()
	path := filepath.Join(work, safeName(a.Name))
	if _, err := m.fetch.Download(ctx, a.URL, path, maxSource); err != nil {
		slog.Error("download de anexo falhou", "canal", channelID, "erro", err)
		return "", fmt.Errorf("download falhou: %w", err)
	}
	before, after, err := m.fit(ctx, path)
	if err != nil {
		return "", fmt.Errorf("%s não coube no teto de anexo (%w)", filepath.Base(path), err)
	}
	name, err := m.publish(channelID, path)
	if err != nil {
		return "", err
	}
	if after < before {
		return fmt.Sprintf("ok: %s comprimido de %s MB para %s MB; será enviado como anexo.", name, megabytes(before), megabytes(after)), nil
	}
	return fmt.Sprintf("ok: %s (%s MB) será enviado como anexo.", name, megabytes(before)), nil
}

// safeName tira o caminho (também o do Windows) e os pontos do começo.
func safeName(name string) string {
	name = name[strings.LastIndexAny(name, `/\`)+1:]
	if name = strings.TrimSpace(strings.TrimLeft(name, ".")); name == "" {
		return "video.mp4"
	}
	return name
}

// Images baixa as imagens para o modelo ver; a que falhar fica de fora.
func (m *Media) Images(ctx context.Context, urls []string) []llm.Image {
	return parallel(urls, MaxImages, func(url string) (llm.Image, bool) {
		page, err := m.fetch.Get(ctx, url, maxImageDownload)
		if err != nil || !page.OK() || page.Truncated || len(page.Body) == 0 || !strings.HasPrefix(page.ContentType, "image/") {
			return llm.Image{}, false
		}
		if len(page.Body) <= maxImageBytes {
			return llm.Image{MIME: page.ContentType, Data: page.Body}, true
		}
		small, err := m.shrink(ctx, page.Body, maxImageBytes)
		if err != nil {
			slog.Warn("imagem grande não coube", "erro", err)
			return llm.Image{}, false
		}
		return llm.Image{MIME: "image/jpeg", Data: small}, true
	})
}

// shrink refaz a imagem em JPEG, do maior para o menor, até caber. De GIF sai só o primeiro quadro.
func (m *Media) shrink(ctx context.Context, data []byte, maxBytes int) ([]byte, error) {
	dir, err := os.MkdirTemp("", "shrink-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	in, out := filepath.Join(dir, "in"), filepath.Join(dir, "out.jpg")
	if err := os.WriteFile(in, data, 0o600); err != nil {
		return nil, err
	}
	for _, step := range []struct{ side, quality int }{{1600, 4}, {1280, 6}, {1024, 9}, {800, 12}, {640, 16}, {480, 20}} {
		scale := fmt.Sprintf("scale='min(%[1]d,iw)':'min(%[1]d,ih)':force_original_aspect_ratio=decrease", step.side)
		if _, err := run(ctx, 30*time.Second, m.FFmpeg, "-loglevel", "error", "-y", "-i", in, "-frames:v", "1", "-vf", scale,
			"-q:v", fmt.Sprint(step.quality), out); err != nil {
			return nil, err
		}
		if small, err := os.ReadFile(out); err != nil || len(small) <= maxBytes {
			return small, err
		}
	}
	return nil, errors.New("não coube nem reduzida")
}

// File é um anexo de texto.
type File struct{ Name, URL string }

// TextFiles lê os anexos de texto, cada um com o nome antes do conteúdo; o que falhar fica de fora.
func (m *Media) TextFiles(ctx context.Context, files []File) string {
	return strings.Join(parallel(files, maxTextFiles, func(f File) (string, bool) {
		page, err := m.fetch.Get(ctx, f.URL, maxTextBytes)
		body := strings.TrimSpace(strings.ToValidUTF8(string(page.Body), ""))
		if err != nil || !page.OK() || body == "" {
			return "", false
		}
		if cut := text.Cut(body, maxTextChars); page.Truncated || len(cut) < len(body) {
			body = cut + "\n[... cortado]"
		}
		return "[arquivo " + f.Name + "]\n" + body, true
	}), "\n\n")
}

// parallel aplica work aos primeiros limit itens e devolve os que deram certo, na ordem.
func parallel[In, Out any](items []In, limit int, work func(In) (Out, bool)) []Out {
	items = items[:min(limit, len(items))]
	results, ok := make([]Out, len(items)), make([]bool, len(items))
	var wg sync.WaitGroup
	for i, item := range items {
		wg.Go(func() { results[i], ok[i] = work(item) })
	}
	wg.Wait()
	var out []Out
	for i := range results {
		if ok[i] {
			out = append(out, results[i])
		}
	}
	return out
}
