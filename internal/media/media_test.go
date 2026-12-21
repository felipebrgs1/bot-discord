package media

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/felipebrgs1/bot-discord/internal/web"
)

const mb = 1 << 20

var ctx = context.Background()

func script(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func read(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// ffmpegAt monta ffprobe e ffmpeg falsos: só cabe na altura fitsAt; antes disso sai um arquivo de 30 MB.
func ffmpegAt(t *testing.T, m *Media, dir string, fitsAt int) {
	m.FFprobe = script(t, dir, "ffprobe", "echo 60\n")
	m.FFmpeg = script(t, dir, "ffmpeg", fmt.Sprintf(`for a; do out="$a"; case "$a" in scale=*) echo "$a" >> "%s/scales";; esac; done
case " $* " in *"min(%d\\,ih)"*) head -c 1000 /dev/zero > "$out";; *) head -c %d /dev/zero > "$out";; esac
`, dir, fitsAt, 30*mb))
}

// ytdlp falso: com -J imprime probe; senão grava v.mp4 com size bytes na pasta do -o.
func ytdlp(t *testing.T, dir, probe string, size int) string {
	if err := os.WriteFile(filepath.Join(dir, "probe.json"), []byte(probe), 0o644); err != nil {
		t.Fatal(err)
	}
	return script(t, dir, "yt-dlp", fmt.Sprintf(`echo "$*" >> "%[1]s/args"
case " $* " in *" -J "*) echo "WARNING: aviso" >&2; cat "%[1]s/probe.json"; exit 0;; esac
while [ "$1" != "-o" ]; do shift; done
head -c %[2]d /dev/zero > "$(dirname "$2")/v.mp4"
`, dir, size))
}

const probe = `{"duration":60,"formats":[
	{"format_id":"1080","height":1080,"vcodec":"avc1","acodec":"none","filesize":41943040},
	{"format_id":"720","height":720,"vcodec":"avc1","acodec":"none","filesize_approx":15728640},
	{"format_id":"144","height":144,"vcodec":"avc1","acodec":"none","filesize":10},
	{"format_id":"a","vcodec":"none","acodec":"mp4a","filesize":2097152}]}`

func newMedia(t *testing.T) (*Media, string) {
	return New(t.TempDir(), web.NewFetcher(true)), t.TempDir()
}

func names(m *Media, channel string) []string {
	out := []string{}
	for _, p := range m.Pending(channel) {
		out = append(out, filepath.Base(p))
	}
	return out
}

func TestDownload(t *testing.T) {
	t.Run("baixa a maior resolução que cabe para o outbox do canal", func(t *testing.T) {
		m, dir := newMedia(t)
		m.YtDlp = ytdlp(t, dir, probe, 5)
		got, err := m.Download(ctx, "https://x.com/a", "c1")
		if err != nil || !strings.Contains(got, "ok: baixado v.mp4 (0.0 MB)") {
			t.Fatal(got, err)
		}
		if !reflect.DeepEqual(names(m, "c1"), []string{"v.mp4"}) || len(names(m, "c2")) != 0 {
			t.Fatal(names(m, "c1"))
		}
		if args := read(t, dir+"/args"); !strings.Contains(args, "-f 720+a ") {
			t.Fatal(args)
		}
	})
	t.Run("sem tamanho conhecido baixa até 720p e recomprime o que passou", func(t *testing.T) {
		m, dir := newMedia(t)
		m.YtDlp = ytdlp(t, dir, `{"formats":[{"format_id":"h","height":1080}]}`, 25*mb)
		ffmpegAt(t, m, dir, 480)
		got, err := m.Download(ctx, "https://x.com/a", "c1")
		if err != nil || !strings.Contains(got, "comprimido de 25.0 MB p/ 0.0 MB") {
			t.Fatal(got, err)
		}
		if args := read(t, dir+"/args"); !strings.Contains(args, "-f bv*[height<=720]+ba/b[height<=720]/bv*+ba/b ") {
			t.Fatal(args)
		}
		if scales := read(t, dir+"/scales"); scales != "scale=-2:min(720\\,ih)\nscale=-2:min(480\\,ih)\n" {
			t.Fatal(scales)
		}
	})
	t.Run("o que não cabe nem comprimido é descartado", func(t *testing.T) {
		m, dir := newMedia(t)
		m.YtDlp = ytdlp(t, dir, probe, 25*mb)
		ffmpegAt(t, m, dir, 1)
		if _, err := m.Download(ctx, "https://x.com/a", "c1"); err == nil || !strings.Contains(err.Error(), "grande demais") || len(names(m, "c1")) != 0 {
			t.Fatal(err, names(m, "c1"))
		}
	})
	t.Run("falha do yt-dlp e partes não juntadas são erro e não sobram no canal", func(t *testing.T) {
		m, dir := newMedia(t)
		m.YtDlp = script(t, dir, "yt-dlp", "echo 'ERROR: privado' >&2; exit 1")
		if _, err := m.Download(ctx, "https://x.com/a", "c1"); err == nil || !strings.Contains(err.Error(), "privado") {
			t.Fatal(err)
		}
		m.YtDlp = script(t, dir, "yt-dlp", `[ "$1" = "-J" ] && exit 0; while [ "$1" != "-o" ]; do shift; done; echo x > "$(dirname "$2")/v.f137.mp4"`)
		if _, err := m.Download(ctx, "https://x.com/a", "c1"); err == nil || !strings.Contains(err.Error(), "separados") || len(names(m, "c1")) != 0 {
			t.Fatal(err)
		}
	})
	t.Run("só plataformas da lista", func(t *testing.T) {
		m, _ := newMedia(t)
		for url, want := range map[string]string{
			"nada":                      "http/https",
			"https://m.youtube.com/w":   "m.youtube.com não dá",
			"https://exemplo.com/v":     "plataforma sem suporte",
			"https://x.com.evil.test/v": "plataforma sem suporte",
			"https://notx.com/v":        "plataforma sem suporte",
		} {
			if _, err := m.Download(ctx, url, "c1"); err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("%s: %v", url, err)
			}
		}
		if !hostAllowed("VM.TikTok.com") {
			t.Error("subdomínio vale")
		}
	})
}

func TestPickFormat(t *testing.T) {
	video := func(id string, h, kbps float64) format {
		return format{ID: id, Height: h, VCodec: "avc1", ACodec: "none", TBR: kbps}
	}
	audio := format{ID: "a", VCodec: "none", TBR: 128}
	if got := pickFormat([]format{video("v", 720, 2176), audio}, 60, 20*mb); got != "v+a" {
		t.Error("codec desconhecido conta como presente:", got)
	}
	if got := pickFormat([]format{video("v", 720, 2176), audio}, 6000, 20*mb); got != "" {
		t.Error("nada cabe:", got)
	}
	if got := pickFormat([]format{video("v", 144, 100)}, 60, 20*mb); got != "" {
		t.Error("abaixo de 240p não serve:", got)
	}
	if got := pickFormat([]format{video("p", 720, 100), video("g", 720, 900)}, 60, 20*mb); got != "g" {
		t.Error("mesma altura: o maior:", got)
	}
}

func TestFitAttachment(t *testing.T) {
	size := 5
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write(make([]byte, size)) }))
	defer srv.Close()
	m, dir := newMedia(t)
	in := Attachment{URL: srv.URL, Name: `C:\x\..clip.mp4`}
	for range 3 {
		if _, err := m.FitAttachment(ctx, in, "c1"); err != nil {
			t.Fatal(err)
		}
	}
	if got := names(m, "c1"); !reflect.DeepEqual(got, []string{"clip-2.mp4", "clip-3.mp4", "clip.mp4"}) {
		t.Fatal("nome repetido ganha sufixo", got)
	}
	size = 21 * mb
	ffmpegAt(t, m, dir, 720)
	if got, err := m.FitAttachment(ctx, in, "c2"); err != nil || !strings.Contains(got, "comprimido de 21.0 MB para 0.0 MB") {
		t.Fatal(got, err)
	}
	for _, bad := range []Attachment{
		{URL: srv.URL, Name: "a.exe"},
		{URL: "x", Name: "a.mp4"},
		{URL: srv.URL, Name: "a.mp4", Size: 201 * mb},
	} {
		if _, err := m.FitAttachment(ctx, bad, "c3"); err == nil {
			t.Errorf("%+v devia falhar", bad)
		}
	}
}

func TestOutbox(t *testing.T) {
	m, _ := newMedia(t)
	for i := range 5 {
		if err := m.Save("a/../b", fmt.Sprintf("%d.png", i), []byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	var sent []string
	m.Deliver("a/../b", func(path string) error { sent = append(sent, filepath.Base(path)); return nil })
	if !reflect.DeepEqual(sent, []string{"0.png", "1.png", "2.png"}) || len(names(m, "a/../b")) != 2 {
		t.Fatal(sent)
	}
	m.Deliver("a/../b", func(string) error { return io.EOF })
	if got := names(m, "a/../b"); !reflect.DeepEqual(got, []string{"4.png"}) {
		t.Fatal("falhou: descarta aquele e para", got)
	}
}

func TestImagesAndTextFiles(t *testing.T) {
	big := bytes.Repeat([]byte("x"), maxImageBytes+1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/img":
			w.Header().Set("Content-Type", "image/png")
			io.WriteString(w, "png")
		case "/grande":
			w.Header().Set("Content-Type", "image/gif")
			w.Write(big)
		case "/txt":
			w.Header().Set("Content-Type", "text/plain")
			io.WriteString(w, "olá\n")
		case "/longo":
			io.WriteString(w, strings.Repeat("é", maxTextChars+1))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	m, dir := newMedia(t)
	m.FFmpeg = script(t, dir, "ffmpeg", `for a; do out="$a"; done; printf jpg > "$out"`)

	got := m.Images(ctx, []string{srv.URL + "/img", srv.URL + "/txt", srv.URL + "/grande", srv.URL + "/img"})
	if len(got) != 2 || string(got[0].Data) != "png" || got[0].MIME != "image/png" || string(got[1].Data) != "jpg" || got[1].MIME != "image/jpeg" {
		t.Fatalf("%v", got)
	}
	files := m.TextFiles(ctx, []File{{"a.txt", srv.URL + "/txt"}, {"b.txt", srv.URL + "/404"}, {"c.md", srv.URL + "/longo"}, {"d", srv.URL + "/txt"}})
	if want := "[arquivo a.txt]\nolá\n\n[arquivo c.md]\n" + strings.Repeat("é", maxTextChars) + "\n[... cortado]"; files != want {
		t.Fatal(len(files), len(want))
	}
	for name, want := range map[string]bool{"a.MD": true, "a.exe": false, ".env": false} {
		if IsText(name, "") != want {
			t.Error(name)
		}
	}
}

func TestRealFFmpeg(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("sem ffmpeg")
	}
	m, dir := newMedia(t)
	video := filepath.Join(dir, "v.mp4")
	if out, err := exec.Command("ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc2=size=1280x720:rate=30:duration=3", "-c:v", "libx264", "-b:v", "8M", video).CombinedOutput(); err != nil {
		t.Fatal(string(out))
	}
	size, err := m.compress(ctx, video, 300<<10)
	if err != nil || size > 300<<10 || size == 0 {
		t.Fatal(size, err)
	}
	noise := filepath.Join(dir, "n.png")
	if out, err := exec.Command("ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i", "nullsrc=s=1500x1500,geq=random(1)*255:128:128", "-frames:v", "1", noise).CombinedOutput(); err != nil {
		t.Fatal(string(out))
	}
	img, err := m.shrink(ctx, []byte(read(t, noise)), 200<<10)
	if err != nil || len(img) > 200<<10 || !bytes.HasPrefix(img, []byte{0xff, 0xd8}) {
		t.Fatal(len(img), err)
	}
}
