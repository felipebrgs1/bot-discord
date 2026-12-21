// Package media baixa, converte e entrega arquivos. O que é para o canal vai
// para o outbox (uma pasta por canal) e segue como anexo da próxima resposta.
package media

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/felipebrgs1/bot-discord/internal/web"
)

const (
	maxAttachment = 20 << 20  // teto de anexo do Discord
	maxSource     = 200 << 20 // teto do arquivo aceito para recomprimir
	maxPerReply   = 3
)

// Media usa programas externos: yt-dlp, ffmpeg e ffprobe.
type Media struct {
	YtDlp, FFmpeg, FFprobe string

	outbox string
	fetch  *web.Fetcher
}

func New(outbox string, fetch *web.Fetcher) *Media {
	return &Media{YtDlp: "yt-dlp", FFmpeg: "ffmpeg", FFprobe: "ffprobe", outbox: outbox, fetch: fetch}
}

var unsafeName = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

func (m *Media) dir(channelID string) string {
	return filepath.Join(m.outbox, unsafeName.ReplaceAllString(channelID, "_"))
}

// Pending lista os arquivos prontos do canal; oculto é trabalho em andamento.
func (m *Media) Pending(channelID string) []string {
	dir := m.dir(channelID)
	entries, _ := os.ReadDir(dir)
	var out []string
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), ".") {
			out = append(out, filepath.Join(dir, e.Name()))
		}
	}
	return out
}

// Deliver envia até 3 arquivos do canal e descarta cada um, enviado ou não.
func (m *Media) Deliver(channelID string, send func(path string) error) {
	files := m.Pending(channelID)
	for _, path := range files[:min(maxPerReply, len(files))] {
		err := send(path)
		os.Remove(path)
		if err != nil {
			slog.Warn("anexo não enviado", "canal", channelID, "erro", err)
			return
		}
	}
}

// Save põe um arquivo pronto no outbox do canal.
func (m *Media) Save(channelID, name string, data []byte) error {
	work, done, err := m.workDir(channelID)
	if err != nil {
		return err
	}
	defer done()
	path := filepath.Join(work, filepath.Base(name))
	if err := os.WriteFile(path, data, 0o644); err != nil {
		return err
	}
	_, err = m.publish(channelID, path)
	return err
}

// workDir é uma pasta oculta dentro do outbox do canal: o arquivo só aparece
// para a entrega quando está inteiro, movido por publish.
func (m *Media) workDir(channelID string) (dir string, done func(), err error) {
	parent := m.dir(channelID)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return "", nil, err
	}
	dir, err = os.MkdirTemp(parent, ".tmp-")
	return dir, func() { os.RemoveAll(dir) }, err
}

// publish move o arquivo pronto para o outbox; nome já usado ganha -2, -3...
func (m *Media) publish(channelID, path string) (name string, err error) {
	name = filepath.Base(path)
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for i := 2; ; i++ {
		target := filepath.Join(m.dir(channelID), name)
		if _, err := os.Lstat(target); os.IsNotExist(err) {
			return name, os.Rename(path, target)
		}
		name = fmt.Sprintf("%s-%d%s", stem, i, ext)
	}
}
