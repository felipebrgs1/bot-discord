package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func runHost(t *testing.T, dir, name string, args map[string]any) (string, error) {
	t.Helper()
	raw, _ := json.Marshal(args)
	for _, tool := range HostTools(dir) {
		if tool.Name == name {
			return tool.Run(context.Background(), raw)
		}
	}
	t.Fatalf("tool %s não existe", name)
	return "", nil
}

func TestHostTools(t *testing.T) {
	dir := t.TempDir()
	must := func(name string, args map[string]any) string {
		t.Helper()
		out, err := runHost(t, dir, name, args)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	t.Run("write cria pastas e read lê de volta, com janela de linhas", func(t *testing.T) {
		must("write", map[string]any{"path": "a/b.txt", "content": "l1\nl2\nl3\nl4"})
		if got := must("read", map[string]any{"path": "a/b.txt"}); got != "l1\nl2\nl3\nl4" {
			t.Fatal(got)
		}
		got := must("read", map[string]any{"path": filepath.Join(dir, "a/b.txt"), "offset": 2, "limit": 2})
		if !strings.HasPrefix(got, "l2\nl3\n") || !strings.Contains(got, "offset=4") {
			t.Fatal(got)
		}
		if _, err := runHost(t, dir, "read", map[string]any{"path": "a/b.txt", "offset": 9}); err == nil {
			t.Fatal("offset além do fim é erro")
		}
	})
	t.Run("read corta arquivo grande e diz como continuar", func(t *testing.T) {
		must("write", map[string]any{"path": "g.txt", "content": strings.Repeat("x\n", 5000)})
		if got := must("read", map[string]any{"path": "g.txt"}); !strings.Contains(got, "offset=2001") {
			t.Fatal(got[len(got)-100:])
		}
	})
	t.Run("edit aplica trocas únicas sobre o original e recusa o resto sem gravar", func(t *testing.T) {
		must("write", map[string]any{"path": "e.txt", "content": "um dois três dois"})
		edit := func(pairs ...string) error {
			var edits []map[string]string
			for i := 0; i < len(pairs); i += 2 {
				edits = append(edits, map[string]string{"oldText": pairs[i], "newText": pairs[i+1]})
			}
			_, err := runHost(t, dir, "edit", map[string]any{"path": "e.txt", "edits": edits})
			return err
		}
		for name, err := range map[string]error{
			"repetido":  edit("dois", "2"),
			"ausente":   edit("um", "1", "zero", "0"),
			"sobrepõe":  edit("um dois t", "a", "dois três", "b"),
			"vazio":     edit("", "x"),
			"sem troca": edit(),
		} {
			if err == nil {
				t.Errorf("%s: queria erro", name)
			}
		}
		if err := edit("três", "um", "um", "1"); err != nil {
			t.Fatal(err)
		}
		if got := must("read", map[string]any{"path": "e.txt"}); got != "1 dois um dois" {
			t.Fatal(got)
		}
	})
	t.Run("bash roda na pasta, junta stderr e informa o código de saída", func(t *testing.T) {
		if got := must("bash", map[string]any{"command": "ls a; echo erro >&2"}); got != "b.txt\nerro" {
			t.Fatalf("%q", got)
		}
		if got := must("bash", map[string]any{"command": "echo x; exit 3"}); !strings.Contains(got, "código 3") {
			t.Fatal(got)
		}
		if got := must("bash", map[string]any{"command": "true"}); got != "(sem saída)" {
			t.Fatal(got)
		}
	})
	t.Run("bash devolve a saída mesmo com processo deixado em segundo plano", func(t *testing.T) {
		if got := must("bash", map[string]any{"command": "sleep 20 & echo subiu"}); got != "subiu" {
			t.Fatal(got)
		}
	})
	t.Run("bash guarda o fim da saída longa", func(t *testing.T) {
		got := must("bash", map[string]any{"command": "seq 1 5000"})
		if !strings.HasSuffix(got, "\n5000") || strings.Contains(got, "\n100\n") || !strings.Contains(got, "cortado") {
			t.Fatal(got[:100])
		}
	})
	t.Run("bash mata o processo e os filhos no tempo limite", func(t *testing.T) {
		start := time.Now()
		got := must("bash", map[string]any{"command": "sleep 30 & sleep 30; echo fim", "timeout": 0.2})
		if time.Since(start) > 5*time.Second || !strings.Contains(got, "tempo limite") {
			t.Fatal(time.Since(start), got)
		}
	})
	if _, err := os.Stat(filepath.Join(dir, "a", "b.txt")); err != nil {
		t.Fatal(err)
	}
}

func TestVPSTool(t *testing.T) {
	bin := t.TempDir()
	// ssh falso: mostra um argumento por linha e roda o último, que é o comando.
	script := "#!/bin/bash\nprintf 'arg:%s\\n' \"$@\"\nexec bash -c \"${@: -1}\"\n"
	if err := os.WriteFile(filepath.Join(bin, "ssh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	run := func(args map[string]any) string {
		t.Helper()
		raw, _ := json.Marshal(args)
		tool := VPSTool("ubuntu@10.0.0.1", "/chaves")
		if tool.Name != "vps" || !tool.Ordered {
			t.Fatalf("%+v", tool)
		}
		out, err := tool.Run(context.Background(), raw)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	t.Run("roda o comando no destino, com a chave e o servidor conferido", func(t *testing.T) {
		command := `echo "a b" | tr a c; exit 4`
		got := run(map[string]any{"command": command})
		for _, want := range []string{
			"arg:ubuntu@10.0.0.1\narg:" + command + "\n", "arg:/chaves/id_ed25519\n", "arg:UserKnownHostsFile=/chaves/known_hosts\n",
			"arg:StrictHostKeyChecking=yes\n", "arg:BatchMode=yes\n", "\nc b\n", "código 4",
		} {
			if !strings.Contains(got, want) {
				t.Errorf("faltou %q em:\n%s", want, got)
			}
		}
	})
	t.Run("respeita o tempo limite e avisa que o comando pode continuar", func(t *testing.T) {
		start := time.Now()
		got := run(map[string]any{"command": "sleep 30", "timeout": 0.2})
		if time.Since(start) > 5*time.Second || !strings.Contains(got, "pode continuar") {
			t.Fatal(time.Since(start), got)
		}
	})
}
