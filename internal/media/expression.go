package media

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/felipebrgs1/bot-discord/internal/llm"
)

// Tetos do Discord. O sticker tem que ter exatamente 320x320 e no máximo 5 s.
const (
	maxEmoteBytes   = 256 << 10
	maxStickerBytes = 512 << 10
)

// Expression ajusta uma imagem para virar emote ou sticker: PNG, ou GIF se a
// original é um GIF. A transparência fica. Animação é cortada em 5 s, ou em 2 s
// se nem com menos quadros e cores ela coube.
func (m *Media) Expression(ctx context.Context, data []byte, sticker bool) (llm.Image, error) {
	dir, err := os.MkdirTemp("", "expression-")
	if err != nil {
		return llm.Image{}, err
	}
	defer os.RemoveAll(dir)
	in := filepath.Join(dir, "in")
	if err := os.WriteFile(in, data, 0o600); err != nil {
		return llm.Image{}, err
	}
	size := func(side int) string {
		if sticker {
			return "format=rgba,scale=320:320:force_original_aspect_ratio=decrease,pad=320:320:(ow-iw)/2:(oh-ih)/2:color=black@0"
		}
		return fmt.Sprintf("format=rgba,scale=%[1]d:%[1]d:force_original_aspect_ratio=decrease", side)
	}
	limit := maxEmoteBytes
	if sticker {
		limit = maxStickerBytes
	}
	if !bytes.HasPrefix(data, []byte("GIF8")) {
		out := filepath.Join(dir, "out.png")
		if _, err := run(ctx, 30*time.Second, m.FFmpeg, "-loglevel", "error", "-y", "-i", in, "-frames:v", "1", "-vf", size(128), out); err != nil {
			return llm.Image{}, err
		}
		small, err := os.ReadFile(out)
		if err == nil && len(small) > limit {
			err = errors.New("não coube nem reduzida")
		}
		return llm.Image{MIME: "image/png", Data: small}, err
	}
	out := filepath.Join(dir, "out.gif")
	for _, step := range []struct{ seconds, side, fps, colors int }{
		{5, 128, 20, 256}, {5, 128, 12, 128}, {5, 96, 10, 64}, {5, 64, 8, 32}, {2, 48, 4, 16},
	} {
		filter := fmt.Sprintf("fps=%d,%s,split[a][b];[a]palettegen=max_colors=%d[p];[b][p]paletteuse", step.fps, size(step.side), step.colors)
		if _, err := run(ctx, time.Minute, m.FFmpeg, "-loglevel", "error", "-y", "-t", fmt.Sprint(step.seconds), "-i", in, "-vf", filter, out); err != nil {
			return llm.Image{}, err
		}
		if small, err := os.ReadFile(out); err != nil || len(small) <= limit {
			return llm.Image{MIME: "image/gif", Data: small}, err
		}
	}
	return llm.Image{}, errors.New("animação pesada demais; mande uma mais curta ou mais simples")
}
