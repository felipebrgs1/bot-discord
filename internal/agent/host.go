package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

const (
	hostMaxLines = 2000
	hostMaxBytes = 50 << 10
)

// HostTools dá shell e arquivos da máquina onde o bot roda. Só para o admin:
// quem usa lê os segredos do processo.
func HostTools(dir string) []Tool {
	resolve := func(path string) string {
		if filepath.IsAbs(path) {
			return path
		}
		return filepath.Join(dir, path)
	}
	type readArgs struct {
		Path   string  `json:"path" desc:"Caminho do arquivo (relativo ou absoluto)"`
		Offset float64 `json:"offset,omitempty" desc:"Linha inicial (a primeira é 1)"`
		Limit  float64 `json:"limit,omitempty" desc:"Máximo de linhas"`
	}
	type writeArgs struct {
		Path    string `json:"path" desc:"Caminho do arquivo (relativo ou absoluto)"`
		Content string `json:"content" desc:"Conteúdo a gravar"`
	}
	type editArgs struct {
		Path  string     `json:"path" desc:"Caminho do arquivo (relativo ou absoluto)"`
		Edits []textEdit `json:"edits" desc:"Uma ou mais trocas, todas comparadas com o arquivo original"`
	}
	type bashArgs struct {
		Command string  `json:"command" desc:"Comando do shell"`
		Timeout float64 `json:"timeout,omitempty" desc:"Tempo limite em segundos (opcional)"`
	}
	tools := []Tool{
		NewTool("read", "Lê um arquivo de texto. A saída é cortada em 2000 linhas ou 50 KB; use offset e limit para continuar.",
			func(_ context.Context, a readArgs) (string, error) {
				raw, err := os.ReadFile(resolve(a.Path))
				if err != nil {
					return "", err
				}
				return window(string(raw), int(a.Offset), int(a.Limit))
			}),
		NewTool("write", "Grava um arquivo: cria se não existe, substitui se existe. Cria as pastas que faltam.",
			func(_ context.Context, a writeArgs) (string, error) {
				path := resolve(a.Path)
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					return "", err
				}
				if err := os.WriteFile(path, []byte(a.Content), 0o644); err != nil {
					return "", err
				}
				return fmt.Sprintf("ok: %d bytes em %s", len(a.Content), a.Path), nil
			}),
		NewTool("edit", "Edita um arquivo por troca exata de texto. Cada oldText precisa aparecer uma única vez no original e não pode se sobrepor a outro.",
			func(_ context.Context, a editArgs) (string, error) {
				path := resolve(a.Path)
				raw, err := os.ReadFile(path)
				if err != nil {
					return "", err
				}
				next, err := applyEdits(string(raw), a.Edits)
				if err != nil {
					return "", err
				}
				if err := os.WriteFile(path, []byte(next), 0o644); err != nil {
					return "", err
				}
				return fmt.Sprintf("ok: %d trocas em %s", len(a.Edits), a.Path), nil
			}),
		NewTool("bash", "Roda um comando no shell e devolve stdout e stderr. A saída é cortada nas últimas 2000 linhas ou 50 KB.",
			func(ctx context.Context, a bashArgs) (string, error) { return bash(ctx, dir, a.Command, a.Timeout) }),
	}
	for i := range tools {
		tools[i].Ordered = true
	}
	return tools
}

func window(content string, offset, limit int) (string, error) {
	lines := strings.Split(content, "\n")
	start := max(offset, 1) - 1
	if start >= len(lines) {
		return "", fmt.Errorf("offset %d passa do fim (%d linhas)", offset, len(lines))
	}
	if limit <= 0 || limit > hostMaxLines {
		limit = hostMaxLines
	}
	end, size := start, 0
	for end < len(lines) && end-start < limit && size+len(lines[end]) < hostMaxBytes {
		size += len(lines[end]) + 1
		end++
	}
	if end == start {
		return "", fmt.Errorf("a linha %d passa de 50 KB; use bash para ler um pedaço dela", start+1)
	}
	out := strings.Join(lines[start:end], "\n")
	if end < len(lines) {
		out += fmt.Sprintf("\n[linhas %d a %d de %d; use offset=%d para continuar]", start+1, end, len(lines), end+1)
	}
	return out, nil
}

type textEdit struct {
	Old string `json:"oldText" desc:"Trecho exato a trocar; único no arquivo"`
	New string `json:"newText" desc:"Texto novo"`
}

func applyEdits(content string, edits []textEdit) (string, error) {
	if len(edits) == 0 {
		return "", errors.New("nenhuma troca informada")
	}
	type span struct {
		start, end int
		text       string
	}
	var spans []span
	for i, e := range edits {
		if e.Old == "" {
			return "", fmt.Errorf("troca %d: oldText vazio", i+1)
		}
		if n := strings.Count(content, e.Old); n != 1 {
			return "", fmt.Errorf("troca %d: oldText aparece %d vezes no arquivo; precisa ser única", i+1, n)
		}
		at := strings.Index(content, e.Old)
		spans = append(spans, span{at, at + len(e.Old), e.New})
	}
	slices.SortFunc(spans, func(a, b span) int { return a.start - b.start })
	var out strings.Builder
	last := 0
	for _, s := range spans {
		if s.start < last {
			return "", errors.New("trocas sobrepostas: junte as duas numa só")
		}
		out.WriteString(content[last:s.start])
		out.WriteString(s.text)
		last = s.end
	}
	out.WriteString(content[last:])
	return out.String(), nil
}

func bash(ctx context.Context, dir, command string, timeout float64) (string, error) {
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(timeout*float64(time.Second)))
		defer cancel()
	}
	var buf bytes.Buffer
	cmd := exec.CommandContext(ctx, "bash", "-c", command)
	cmd.Dir, cmd.Stdout, cmd.Stderr = dir, &buf, &buf
	// Grupo próprio: no tempo limite morrem também os filhos do shell.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	err := cmd.Run()
	if errors.Is(err, exec.ErrWaitDelay) {
		err = nil // o comando terminou; só um filho em segundo plano ficou com a saída aberta
	}
	out := tail(strings.TrimRight(buf.String(), "\n"))
	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return out + "\n[tempo limite: o comando foi interrompido]", nil
	case errors.As(err, &exit):
		return fmt.Sprintf("%s\n[o comando saiu com código %d]", out, exit.ExitCode()), nil
	case err != nil:
		return "", err
	case out == "":
		return "(sem saída)", nil
	}
	return out, nil
}

func tail(s string) string {
	start := max(len(s)-hostMaxBytes, 0)
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	lines := strings.Split(s[start:], "\n")
	if start == 0 && len(lines) <= hostMaxLines {
		return s
	}
	return "[começo da saída cortado]\n" + strings.Join(lines[max(len(lines)-hostMaxLines, 0):], "\n")
}
