package media

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/felipebrgs1/bot-discord/internal/text"
	"github.com/felipebrgs1/bot-discord/internal/web"
)

const (
	minHeight = 240
	// Tamanho desconhecido: até 720p, que é onde a recompressão começa.
	fallbackFormat = "bv*[height<=720]+ba/b[height<=720]/bv*+ba/b"
)

// De onde o bot baixa vídeo: lista fechada.
var (
	supported   = []string{"x.com", "twitter.com", "tiktok.com", "instagram.com", "twitch.tv", "kick.com"}
	unsupported = []string{
		"youtu.be", "youtube.com", "facebook.com", "fb.watch", "reddit.com", "redd.it", "vimeo.com", "dailymotion.com",
		"soundcloud.com", "threads.net", "snapchat.com", "pinterest.com", "streamable.com",
	}
)

func hostIn(host string, domains []string) bool {
	host = strings.ToLower(host)
	return slices.ContainsFunc(domains, func(d string) bool { return host == d || strings.HasSuffix(host, "."+d) })
}

func hostAllowed(host string) bool { return hostIn(host, supported) }

// unmerged é a parte que o yt-dlp grava antes de juntar: <id>.f<formato>.<ext>.
var unmerged = regexp.MustCompile(`\.f[^.]+\.[^.]+$`)

// Download baixa o vídeo para o outbox do canal, recomprimido se preciso, e conta o que fez.
func (m *Media) Download(ctx context.Context, rawURL, channelID string) (string, error) {
	u, err := web.ParseURL(rawURL)
	if err != nil {
		return "", errors.New("só aceito URL http/https")
	}
	if host := u.Hostname(); !hostAllowed(host) {
		if hostIn(host, unsupported) {
			return "", fmt.Errorf("só tenho suporte pra X/Twitter, TikTok, Instagram, Twitch e Kick; %s não dá pra baixar daqui", host)
		}
		return "", errors.New("plataforma sem suporte")
	}
	work, done, err := m.workDir(channelID)
	if err != nil {
		return "", err
	}
	defer done()
	if err := m.ytdlp(ctx, u.String(), work); err != nil {
		slog.Error("download de mídia falhou", "url", text.Cut(rawURL, 120), "erro", err)
		return "", fmt.Errorf("download falhou: %s", text.Cut(err.Error(), 2000))
	}
	entries, err := os.ReadDir(work)
	if err != nil {
		return "", err
	}
	var files, dropped []string
	for _, e := range entries {
		if unmerged.MatchString(e.Name()) {
			return "", errors.New("vídeo e áudio vieram separados e não foram juntados (ffmpeg ausente?)")
		}
		before, after, err := m.fit(ctx, filepath.Join(work, e.Name()))
		if err != nil {
			dropped = append(dropped, fmt.Sprintf("%s (%s MB, não coube: %v)", e.Name(), megabytes(before), err))
			continue
		}
		name, err := m.publish(channelID, filepath.Join(work, e.Name()))
		if err != nil {
			return "", err
		}
		if after < before {
			files = append(files, fmt.Sprintf("%s (comprimido de %s MB p/ %s MB)", name, megabytes(before), megabytes(after)))
		} else {
			files = append(files, fmt.Sprintf("%s (%s MB)", name, megabytes(before)))
		}
	}
	if len(files) == 0 {
		if len(dropped) > 0 {
			return "", fmt.Errorf("vídeo grande demais: %s; o teto de anexo aqui é 20 MB", strings.Join(dropped, ", "))
		}
		return "", errors.New("download terminou mas nenhum arquivo novo apareceu")
	}
	out := "ok: baixado " + strings.Join(files, ", ")
	if len(dropped) > 0 {
		out += "; descartei por tamanho: " + strings.Join(dropped, ", ")
	}
	return out + ". O arquivo será enviado ao canal como anexo.", nil
}

func (m *Media) ytdlp(ctx context.Context, url, dir string) error {
	probe, err := run(ctx, time.Minute, m.YtDlp, "-J", "--no-playlist", "--", url)
	if err != nil {
		return err
	}
	var info struct {
		Duration float64  `json:"duration"`
		Formats  []format `json:"formats"`
	}
	choice := fallbackFormat
	if json.Unmarshal(probe, &info) == nil {
		choice = cmp.Or(pickFormat(info.Formats, info.Duration, maxAttachment), fallbackFormat)
	}
	_, err = run(ctx, 5*time.Minute, m.YtDlp, "--no-playlist", "-f", choice, "--merge-output-format", "mp4",
		"--max-filesize", strconv.Itoa(maxSource), "-o", filepath.Join(dir, "%(id)s.%(ext)s"), "--", url)
	return err
}

// format é um formato do `yt-dlp -J`. Codec "none" é ausente; desconhecido conta como presente.
type format struct {
	ID     string  `json:"format_id"`
	Height float64 `json:"height"`
	VCodec string  `json:"vcodec"`
	ACodec string  `json:"acodec"`
	Size   float64 `json:"filesize"`
	Approx float64 `json:"filesize_approx"`
	TBR    float64 `json:"tbr"`
}

func (f format) bytes(duration float64) float64 {
	return cmp.Or(f.Size, f.Approx, f.TBR*1000*duration/8)
}

// pickFormat escolhe o seletor (`video+audio` ou formato único) da maior
// resolução que cabe em maxBytes, a partir de 240p; vazio se nenhum cabe.
func pickFormat(formats []format, duration, maxBytes float64) string {
	type candidate struct {
		id            string
		height, bytes float64
	}
	var audios []format
	for _, f := range formats {
		if f.VCodec == "none" && f.ACodec != "none" && f.bytes(duration) > 0 {
			audios = append(audios, f)
		}
	}
	var best candidate
	consider := func(c candidate) {
		if c.bytes <= maxBytes && (c.height > best.height || c.height == best.height && c.bytes > best.bytes) {
			best = c
		}
	}
	for _, f := range formats {
		size := f.bytes(duration)
		if f.VCodec == "none" || f.Height < minHeight || size <= 0 {
			continue
		}
		if f.ACodec != "none" || len(audios) == 0 {
			consider(candidate{f.ID, f.Height, size})
			continue
		}
		for _, a := range audios {
			consider(candidate{f.ID + "+" + a.ID, f.Height, size + a.bytes(duration)})
		}
	}
	return best.id
}

// fit deixa o arquivo dentro do teto de anexo, no próprio caminho.
func (m *Media) fit(ctx context.Context, path string) (before, after int64, err error) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, 0, err
	}
	if info.Size() <= maxAttachment {
		return info.Size(), info.Size(), nil
	}
	after, err = m.compress(ctx, path, maxAttachment)
	return info.Size(), after, err
}

// compress desce a resolução (720p até 240p) até o vídeo caber em maxBytes.
func (m *Media) compress(ctx context.Context, path string, maxBytes int64) (int64, error) {
	out, err := run(ctx, 30*time.Second, m.FFprobe, "-v", "error", "-show_entries", "format=duration", "-of", "default=nw=1:nk=1", path)
	duration, parseErr := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
	if err != nil || parseErr != nil || duration <= 0 {
		return 0, errors.New("duração ilegível")
	}
	target := path + ".fit.mp4"
	defer os.Remove(target)
	for _, step := range []struct{ height, audioK, minVideoK int }{{720, 96, 150}, {480, 64, 120}, {360, 48, 80}, {minHeight, 32, 50}} {
		videoK := max(step.minVideoK, int(float64(maxBytes)*0.92*8/duration/1000)-step.audioK)
		_, err := run(ctx, 4*time.Minute, m.FFmpeg, "-y", "-hide_banner", "-loglevel", "error", "-i", path,
			// A vírgula dentro de min(h,ih) separa filtros: o ffmpeg exige escapada.
			"-vf", fmt.Sprintf(`scale=-2:min(%d\,ih)`, step.height),
			"-c:v", "libx264", "-preset", "veryfast",
			"-b:v", fmt.Sprintf("%dk", videoK), "-maxrate", fmt.Sprintf("%dk", videoK), "-bufsize", fmt.Sprintf("%dk", videoK*2),
			"-c:a", "aac", "-b:a", fmt.Sprintf("%dk", step.audioK), "-movflags", "+faststart", target)
		if err != nil {
			slog.Warn("compressão falhou", "altura", step.height, "erro", err)
			continue
		}
		if info, err := os.Stat(target); err == nil && info.Size() <= maxBytes {
			return info.Size(), os.Rename(target, path)
		}
	}
	return 0, errors.New("não coube nem comprimido")
}

func megabytes(n int64) string { return fmt.Sprintf("%.1f", float64(n)/(1<<20)) }

// run devolve o stdout; no erro, a mensagem traz o que o programa escreveu.
func run(ctx context.Context, timeout time.Duration, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	// Grupo próprio: no tempo limite morre também o ffmpeg que o yt-dlp abriu.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, fmt.Errorf("%s passou do tempo limite", filepath.Base(name))
		}
		return nil, errors.New(cmp.Or(strings.TrimSpace(stderr.String()), err.Error()))
	}
	return stdout.Bytes(), nil
}
