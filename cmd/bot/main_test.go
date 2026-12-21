package main

import (
	"context"
	"reflect"
	"strings"
	"testing"
)

func env(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

func TestLoad(t *testing.T) {
	t.Run("padrões", func(t *testing.T) {
		c, err := load(env(nil))
		if err != nil {
			t.Fatal(err)
		}
		if c.deps.ChatModel != "z-ai/glm-5.3-flash" || c.ytDlp != "yt-dlp" || c.allowPrivate ||
			c.memory.EmbedDims != 1024 || c.databaseURL != "" || len(c.deps.ChannelIDs) != 0 {
			t.Errorf("%+v", c)
		}
	})
	t.Run("ambiente", func(t *testing.T) {
		c, err := load(env(map[string]string{
			"AGENT_MODEL": "openrouter/a/b", "DISCORD_CHANNEL_IDS": "1, 2,3", "DISCORD_ADMIN_IDS": "9", "DATABASE_URL": "postgres://x", "MEMORY_EMBED_DIMS": "8",
		}))
		if err != nil || c.deps.ChatModel != "a/b" || !reflect.DeepEqual(c.deps.ChannelIDs, []string{"1", "2", "3"}) ||
			!reflect.DeepEqual(c.deps.AdminIDs, []string{"9"}) || c.databaseURL != "postgres://x" || c.memory.EmbedDims != 8 {
			t.Errorf("%+v %v", c, err)
		}
	})
	for name, values := range map[string]map[string]string{
		"outro provedor": {"AGENT_MODEL": "openai/gpt"}, "sem modelo": {"AGENT_MODEL": "openrouter"}, "dimensão": {"MEMORY_EMBED_DIMS": "x"},
	} {
		if _, err := load(env(values)); err == nil {
			t.Error(name)
		}
	}
}

func TestServeNeedsTokenAndDatabase(t *testing.T) {
	for missing, values := range map[string]map[string]string{"DISCORD_TOKEN": nil, "DATABASE_URL": {"DISCORD_TOKEN": "x"}} {
		if err := serve(context.Background(), env(values)); err == nil || !strings.Contains(err.Error(), missing) {
			t.Error(err)
		}
	}
}
