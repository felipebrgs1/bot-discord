// Comando bot sobe o bot do Discord. É o único lugar que lê o ambiente e o config.yaml.
//
//	bot                                    atende o Discord
//	bot backfill -channel ID [-limit 50]   põe conversas antigas na fila de aprendizado
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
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
	c, err := load("config.yaml", os.Getenv)
	if err == nil {
		err = run(ctx, c)
	}
	if err != nil {
		slog.Error("o bot parou", "erro", err)
		os.Exit(1)
	}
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

func memoryOptions(c config, model memory.Model) memory.Options {
	return memory.Options{Model: model, EmbedModel: c.Memory.EmbedModel, EmbedDims: c.Memory.EmbedDims, ChatModel: c.Memory.ChatModel}
}

func serve(ctx context.Context, c config) error {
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
	gateway, err := discord.New(c.discordToken)
	if err != nil {
		return err
	}

	model := &llm.Client{APIKey: c.openRouterKey}
	fetch := web.NewFetcher(c.Web.AllowPrivate)
	deps := bot.Deps{
		Store: db, Model: model, Fetch: fetch, Say: gateway.Say, Guild: gateway,
		ChatModel: c.Models.Chat, ImageModel: c.Models.Image, Effort: c.Models.ChatEffort,
		ImagesPerDay: c.Images.PerDay, PersonalityPath: c.PersonalityPath,
		VPSHost: c.VPS.Host, VPSKeyDir: c.VPS.KeyDir,
		GuildID: c.Discord.GuildID, ChannelIDs: c.Discord.ChannelIDs, AdminIDs: c.Discord.AdminIDs,
		News: bot.News(c.News),
	}
	deps.Media = media.New(filepath.Join(os.TempDir(), "elmatadore-outbox"), fetch)
	deps.Media.YtDlp = c.YtDlpBin
	deps.Search = &web.Search{TavilyKey: c.tavilyKey, FirecrawlKey: c.firecrawlKey}
	deps.Games = &games.Catalog{Fetch: fetch}
	deps.Steam = &games.Steam{Key: c.steamKey}
	deps.Judge = judge.New(c.typesafeKey)
	if deps.WorkDir, err = os.Getwd(); err != nil {
		return err
	}
	mem, err := memory.New(ctx, pool, memoryOptions(c, model))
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
	background.Go(func() { b.RunNews(ctx) })
	background.Go(func() { mem.Run(ctx) })
	slog.Info("bot no ar", "modelo", c.Models.Chat)

	<-ctx.Done()
	slog.Info("desligando")
	limited, done := context.WithTimeout(context.Background(), stopTimeout)
	defer done()
	gateway.Close(limited)
	b.Stop(limited)
	return nil
}

func backfill(ctx context.Context, c config) error {
	flags := flag.NewFlagSet("backfill", flag.ExitOnError)
	channel := flags.String("channel", "", "id do canal")
	limit := flags.Int("limit", 50, "máximo de conversas")
	flags.Parse(os.Args[2:])
	if *channel == "" {
		return errors.New("backfill precisa de -channel")
	}
	pool, err := connect(ctx, c.databaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	mem, err := memory.New(ctx, pool, memoryOptions(c, nil))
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
