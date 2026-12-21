// Comando bot sobe o bot do Discord. É o único lugar que lê o ambiente.
//
//	bot                                    atende o Discord
//	bot backfill -channel ID [-limit 50]   põe conversas antigas na fila de aprendizado
package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	_ "time/tzdata" // o fuso do cutucão não depende da imagem

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/felipebrgs1/bot-discord/internal/bot"
	"github.com/felipebrgs1/bot-discord/internal/discord"
	"github.com/felipebrgs1/bot-discord/internal/games"
	"github.com/felipebrgs1/bot-discord/internal/judge"
	"github.com/felipebrgs1/bot-discord/internal/llm"
	"github.com/felipebrgs1/bot-discord/internal/media"
	"github.com/felipebrgs1/bot-discord/internal/memory"
	"github.com/felipebrgs1/bot-discord/internal/store"
	"github.com/felipebrgs1/bot-discord/internal/web"
)

// stopTimeout cabe nos 30 s que o Kubernetes dá ao pod.
const stopTimeout = 25 * time.Second

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	run := serve
	if len(os.Args) > 1 {
		if os.Args[1] != "backfill" {
			fmt.Fprintf(os.Stderr, "comando desconhecido: %s (existe só backfill)\n", os.Args[1])
			os.Exit(2)
		}
		run = backfill
	}
	if err := run(ctx, os.Getenv); err != nil {
		slog.Error("o bot parou", "erro", err)
		os.Exit(1)
	}
}

type config struct {
	discordToken string
	deps         bot.Deps // só os campos que vêm do ambiente
	databaseURL  string
	importSQLite string // bot.db da versão antiga, a trazer na primeira subida
	allowPrivate bool
	ytDlp        string

	openRouterKey, tavilyKey, firecrawlKey, typesafeKey, steamKey string

	memory memory.Options
}

func load(getenv func(string) string) (config, error) {
	c := config{
		discordToken: getenv("DISCORD_TOKEN"),
		databaseURL:  getenv("DATABASE_URL"),
		importSQLite: getenv("IMPORT_SQLITE"),
		allowPrivate: getenv("AGENT_ALLOW_PRIVATE") == "1",
		ytDlp:        cmp.Or(getenv("YTDLP_BIN"), "yt-dlp"),

		openRouterKey: getenv("OPENROUTER_API_KEY"),
		tavilyKey:     getenv("TAVILY_API_KEY"),
		firecrawlKey:  getenv("FIRECRAWL_API_KEY"),
		typesafeKey:   getenv("TYPESAFE_API_KEY"),
		steamKey:      getenv("STEAM_API_KEY"),

		memory: memory.Options{
			EmbedModel: cmp.Or(getenv("MEMORY_EMBED_MODEL"), "perplexity/pplx-embed-v2-context-0.6b"),
			ChatModel:  cmp.Or(getenv("MEMORY_CHAT_MODEL"), "z-ai/glm-5.3-flash"),
		},
		deps: bot.Deps{
			Effort:          "high",
			ImageModel:      cmp.Or(getenv("OPENROUTER_IMAGE_MODEL"), "inclusionai/ming-image-0.1-design"),
			PersonalityPath: cmp.Or(getenv("PERSONALITY_PATH"), "personality.md"),
			GuildID:         getenv("DISCORD_GUILD_ID"),
			ChannelIDs:      list(getenv("DISCORD_CHANNEL_IDS")),
			AdminIDs:        list(getenv("DISCORD_ADMIN_IDS")),
		},
	}
	// Formato provedor/modelo; o único provedor é o OpenRouter.
	provider, model, _ := strings.Cut(cmp.Or(getenv("AGENT_MODEL"), "openrouter/z-ai/glm-5.3-flash"), "/")
	if provider != "openrouter" || model == "" {
		return c, fmt.Errorf("AGENT_MODEL deve ser openrouter/<modelo>, veio %q", getenv("AGENT_MODEL"))
	}
	c.deps.ChatModel = model
	dims, err := strconv.Atoi(cmp.Or(getenv("MEMORY_EMBED_DIMS"), "1024"))
	if err != nil || dims < 1 {
		return c, fmt.Errorf("MEMORY_EMBED_DIMS inválido: %q", getenv("MEMORY_EMBED_DIMS"))
	}
	c.memory.EmbedDims = dims
	return c, nil
}

// list separa por vírgula ou espaço.
func list(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' })
}

// connect espera o Postgres por até um minuto: num reinício da máquina ele pode subir depois do bot.
func connect(ctx context.Context, url string) (*pgxpool.Pool, error) {
	if url == "" {
		return nil, errors.New("DATABASE_URL não definida no ambiente")
	}
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, fmt.Errorf("DATABASE_URL inválida: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	for {
		err := pool.Ping(ctx)
		if err == nil {
			return pool, nil
		}
		slog.Warn("Postgres fora do ar; tenta de novo", "erro", err)
		select {
		case <-ctx.Done():
			pool.Close()
			return nil, fmt.Errorf("Postgres fora do ar: %w", err)
		case <-time.After(2 * time.Second):
		}
	}
}

func serve(ctx context.Context, getenv func(string) string) error {
	c, err := load(getenv)
	if err != nil {
		return err
	}
	if c.discordToken == "" {
		return errors.New("DISCORD_TOKEN não definido no ambiente")
	}
	pool, err := connect(ctx, c.databaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	db, err := store.New(ctx, pool)
	if err != nil {
		return err
	}
	if c.importSQLite != "" {
		imported, err := db.ImportSQLite(ctx, c.importSQLite)
		if err != nil {
			return err
		}
		if imported {
			slog.Info("dados da versão antiga importados", "arquivo", c.importSQLite)
		}
	}
	gateway, err := discord.New(c.discordToken)
	if err != nil {
		return err
	}

	model := &llm.Client{APIKey: c.openRouterKey}
	fetch := web.NewFetcher(c.allowPrivate)
	deps := c.deps
	deps.Store, deps.Model, deps.Fetch, deps.Say = db, model, fetch, gateway.Say
	deps.Media = media.New(filepath.Join(os.TempDir(), "elmatadore-outbox"), fetch)
	deps.Media.YtDlp = c.ytDlp
	deps.Search = &web.Search{TavilyKey: c.tavilyKey, FirecrawlKey: c.firecrawlKey}
	deps.Games = &games.Catalog{Fetch: fetch}
	deps.Steam = &games.Steam{Key: c.steamKey}
	deps.Judge = judge.New(c.typesafeKey)
	if deps.WorkDir, err = os.Getwd(); err != nil {
		return err
	}
	c.memory.Model = model
	mem, err := memory.New(ctx, pool, c.memory)
	if err != nil {
		return err
	}
	deps.Memory = mem
	b, err := bot.New(deps)
	if err != nil {
		return err
	}

	var background sync.WaitGroup
	defer background.Wait() // antes de fechar o banco
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if err := gateway.Open(b); err != nil {
		return fmt.Errorf("Discord: %w", err)
	}
	background.Go(func() { b.RunNudges(ctx) })
	background.Go(func() { mem.Run(ctx) })
	slog.Info("bot no ar", "modelo", c.deps.ChatModel)

	<-ctx.Done()
	slog.Info("desligando")
	limited, done := context.WithTimeout(context.Background(), stopTimeout)
	defer done()
	gateway.Close(limited)
	b.Stop(limited)
	return nil
}

func backfill(ctx context.Context, getenv func(string) string) error {
	flags := flag.NewFlagSet("backfill", flag.ExitOnError)
	channel := flags.String("channel", "", "id do canal")
	limit := flags.Int("limit", 50, "máximo de conversas")
	flags.Parse(os.Args[2:])
	c, err := load(getenv)
	if err != nil {
		return err
	}
	if *channel == "" {
		return errors.New("backfill precisa de -channel")
	}
	pool, err := connect(ctx, c.databaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	mem, err := memory.New(ctx, pool, c.memory)
	if err != nil {
		return err
	}
	n, err := mem.Backfill(ctx, *channel, *limit)
	if err != nil {
		return err
	}
	fmt.Printf("%d conversas na fila\n", n)
	return nil
}
