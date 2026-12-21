package main

import (
	"fmt"
	"os"
	"time"

	"go.yaml.in/yaml/v4"
)

// config junta o config.yaml (campos exportados) e os segredos do ambiente (os demais).
// Os padrões ficam só no config.yaml, para não haver dois lugares dizendo coisas diferentes.
type config struct {
	Discord struct {
		GuildID    string   `yaml:"guild_id"`
		ChannelIDs []string `yaml:"channel_ids"`
		AdminIDs   []string `yaml:"admin_ids"`
	} `yaml:"discord"`
	Models struct {
		Chat       string `yaml:"chat"`
		ChatEffort string `yaml:"chat_effort"`
		Image      string `yaml:"image"`
	} `yaml:"models"`
	Images struct {
		PerDay int `yaml:"per_day"`
	} `yaml:"images"`
	Memory struct {
		EmbedModel string `yaml:"embed_model"`
		EmbedDims  int    `yaml:"embed_dims"`
		ChatModel  string `yaml:"chat_model"`
	} `yaml:"memory"`
	Web struct {
		AllowPrivate bool `yaml:"allow_private"`
	} `yaml:"web"`
	News struct {
		Hour     int      `yaml:"hour"`
		TimeZone string   `yaml:"time_zone"`
		Queries  []string `yaml:"queries"`
	} `yaml:"news"`
	VPS struct {
		Host   string `yaml:"host"`
		KeyDir string `yaml:"key_dir"`
	} `yaml:"vps"`
	PersonalityPath string `yaml:"personality_path"`
	YtDlpBin        string `yaml:"ytdlp_bin"`

	discordToken, databaseURL                                     string
	openRouterKey, tavilyKey, firecrawlKey, typesafeKey, steamKey string
}

func load(path string, getenv func(string) string) (config, error) {
	c := config{
		discordToken:  getenv("DISCORD_TOKEN"),
		databaseURL:   getenv("DATABASE_URL"),
		openRouterKey: getenv("OPENROUTER_API_KEY"),
		tavilyKey:     getenv("TAVILY_API_KEY"),
		firecrawlKey:  getenv("FIRECRAWL_API_KEY"),
		typesafeKey:   getenv("TYPESAFE_API_KEY"),
		steamKey:      getenv("STEAM_API_KEY"),
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	// Chave desconhecida é erro: um nome digitado errado não pode passar calado.
	if err := yaml.Load(raw, &c, yaml.WithKnownFields()); err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	for _, field := range []struct{ name, value string }{
		{"models.chat", c.Models.Chat},
		{"models.chat_effort", c.Models.ChatEffort},
		{"models.image", c.Models.Image},
		{"memory.embed_model", c.Memory.EmbedModel},
		{"memory.chat_model", c.Memory.ChatModel},
		{"personality_path", c.PersonalityPath},
		{"ytdlp_bin", c.YtDlpBin},
	} {
		if field.value == "" {
			return c, fmt.Errorf("%s: falta %s", path, field.name)
		}
	}
	if c.Memory.EmbedDims < 1 {
		return c, fmt.Errorf("%s: memory.embed_dims deve ser maior que zero", path)
	}
	if c.Images.PerDay < 1 {
		return c, fmt.Errorf("%s: images.per_day deve ser maior que zero", path)
	}
	if c.News.Hour < 0 || c.News.Hour > 23 {
		return c, fmt.Errorf("%s: news.hour vai de 0 a 23", path)
	}
	if _, err := time.LoadLocation(c.News.TimeZone); err != nil {
		return c, fmt.Errorf("%s: news.time_zone: %w", path, err)
	}
	if c.VPS.Host != "" && c.VPS.KeyDir == "" {
		return c, fmt.Errorf("%s: falta vps.key_dir", path)
	}
	return c, nil
}
