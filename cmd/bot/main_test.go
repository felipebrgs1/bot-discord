package main

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const full = `
discord:
  guild_id: 100000000000000001
  channel_ids: [100000000000000002, "3"]
  admin_ids: ["9"]
models:
  chat: a/b
  chat_effort: low
  image: desenho
images:
  per_day: 3
memory:
  embed_model: vetor
  embed_dims: 8
  chat_model: resumo
web:
  allow_private: true
vps:
  host: ubuntu@10.0.0.1
  key_dir: /chaves
news:
  hour: 9
  time_zone: America/Sao_Paulo
  queries: [jogos]
personality_path: voz.md
ytdlp_bin: /bin/yt-dlp
`

func env(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

func write(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoad(t *testing.T) {
	c, err := load(write(t, full), env(map[string]string{
		"DISCORD_TOKEN": "token", "DATABASE_URL": "postgres://x", "OPENROUTER_API_KEY": "or", "TAVILY_API_KEY": "tv",
		"FIRECRAWL_API_KEY": "fc", "TYPESAFE_API_KEY": "ts", "STEAM_API_KEY": "st",
	}))
	if err != nil {
		t.Fatal(err)
	}
	want := config{
		PersonalityPath: "voz.md", YtDlpBin: "/bin/yt-dlp",
		discordToken: "token", databaseURL: "postgres://x", openRouterKey: "or", tavilyKey: "tv",
		firecrawlKey: "fc", typesafeKey: "ts", steamKey: "st",
	}
	want.Discord.GuildID = "100000000000000001"
	want.Discord.ChannelIDs = []string{"100000000000000002", "3"}
	want.Discord.AdminIDs = []string{"9"}
	want.Models.Chat, want.Models.ChatEffort, want.Models.Image = "a/b", "low", "desenho"
	want.Images.PerDay = 3
	want.Memory.EmbedModel, want.Memory.EmbedDims, want.Memory.ChatModel = "vetor", 8, "resumo"
	want.Web.AllowPrivate = true
	want.News.Hour, want.News.TimeZone, want.News.Queries = 9, "America/Sao_Paulo", []string{"jogos"}
	want.VPS.Host, want.VPS.KeyDir = "ubuntu@10.0.0.1", "/chaves"
	if !reflect.DeepEqual(c, want) {
		t.Errorf("veio %+v\nquero %+v", c, want)
	}
}

func TestLoadRejects(t *testing.T) {
	for name, c := range map[string]struct{ old, new, want string }{
		"chave desconhecida":        {"ytdlp_bin:", "ytdlp:", "ytdlp"},
		"segredo no arquivo":        {"models:", "openrouter_api_key: x\nmodels:", "openrouter_api_key"},
		"modelo ausente":            {"  chat: a/b\n", "", "models.chat"},
		"esforço ausente":           {"  chat_effort: low\n", "", "models.chat_effort"},
		"dimensão ausente":          {"  embed_dims: 8\n", "", "memory.embed_dims"},
		"limite de imagens ausente": {"images:\n  per_day: 3\n", "", "images.per_day"},
		"hora inválida":             {"hour: 9", "hour: 24", "news.hour"},
		"fuso inválido":             {"America/Sao_Paulo", "Marte/Base", "news.time_zone"},
		"vps sem chave":             {"  key_dir: /chaves\n", "", "vps.key_dir"},
		"dimensão inválida":         {"embed_dims: 8", "embed_dims: x", "line 14"},
	} {
		t.Run(name, func(t *testing.T) {
			content := strings.Replace(full, c.old, c.new, 1)
			if content == full {
				t.Fatal("a troca não mudou o arquivo")
			}
			if _, err := load(write(t, content), env(nil)); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("erro sem %q: %v", c.want, err)
			}
		})
	}
	if _, err := load(filepath.Join(t.TempDir(), "config.yaml"), env(nil)); err == nil {
		t.Error("arquivo ausente passou")
	}
}

// O config.yaml do repositório é o que vai para produção.
func TestRepositoryConfigLoads(t *testing.T) {
	if _, err := load("../../config.yaml", env(nil)); err != nil {
		t.Error(err)
	}
}

func TestServeNeedsTokenAndDatabase(t *testing.T) {
	for missing, c := range map[string]config{"DISCORD_TOKEN": {}, "DATABASE_URL": {discordToken: "x"}} {
		if err := serve(context.Background(), c); err == nil || !strings.Contains(err.Error(), missing) {
			t.Error(err)
		}
	}
}
