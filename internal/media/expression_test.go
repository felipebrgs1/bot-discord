package media

import (
	"bytes"
	"context"
	"image"
	"image/gif"
	_ "image/png"
	"os/exec"
	"testing"
)

func TestExpression(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("sem ffmpeg")
	}
	m := New(t.TempDir(), nil)
	source := func(args ...string) []byte {
		t.Helper()
		out, err := exec.Command("ffmpeg", append(append([]string{"-loglevel", "error", "-f", "lavfi", "-i"}, args...), "-")...).Output()
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	noise := "nullsrc=s=700x350:d=8:r=25,geq=random(1)*255:128:128"
	still := source(noise, "-frames:v", "1", "-f", "image2pipe", "-c:v", "png")
	moving := source(noise, "-f", "gif")
	for name, c := range map[string]struct {
		data          []byte
		sticker       bool
		mime          string
		width, height int
	}{
		"emote":           {still, false, "image/png", 128, 64},
		"sticker":         {still, true, "image/png", 320, 320},
		"emote animado":   {moving, false, "image/gif", 0, 0},
		"sticker animado": {moving, true, "image/gif", 320, 320},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, err := m.Expression(context.Background(), c.data, c.sticker)
			if err != nil || got.MIME != c.mime {
				t.Fatal(got.MIME, err)
			}
			limit := 256 << 10
			if c.sticker {
				limit = 512 << 10
			}
			if len(got.Data) > limit {
				t.Error("passou do teto do Discord:", len(got.Data))
			}
			size, _, err := image.DecodeConfig(bytes.NewReader(got.Data))
			if err != nil || c.width > 0 && (size.Width != c.width || size.Height != c.height) {
				t.Error(size.Width, size.Height, err)
			}
			if c.sticker {
				picture, _, err := image.Decode(bytes.NewReader(got.Data))
				if err != nil {
					t.Fatal(err)
				}
				// Fora do quadro é transparente: o ffmpeg recorta a borda vazia do GIF.
				border := image.Pt(160, 2)
				if _, _, _, alpha := picture.At(border.X, border.Y).RGBA(); border.In(picture.Bounds()) && alpha != 0 {
					t.Error("a sobra em volta da imagem devia ser transparente")
				}
			}
			if c.mime == "image/gif" {
				frames, err := gif.DecodeAll(bytes.NewReader(got.Data))
				if err != nil || len(frames.Image) < 2 {
					t.Error("perdeu a animação", err)
				}
			}
		})
	}
	if _, err := m.Expression(context.Background(), []byte("não é imagem"), false); err == nil {
		t.Error("lixo passou")
	}
}
