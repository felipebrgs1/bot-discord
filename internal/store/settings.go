package store

import (
	"encoding/json"
	"log/slog"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Settings é a configuração viva do bot. Os nomes JSON são as chaves da tabela
// config: "discord.guild_id" troca um campo, "discord" troca a seção.
type Settings struct {
	Discord struct {
		GuildID    string   `json:"guild_id"`
		ChannelIDs []string `json:"channel_ids"`
		AdminIDs   []string `json:"admin_ids"`
	} `json:"discord"`
	Bot struct {
		ReplyCooldownMS int `json:"reply_cooldown_ms"`
	} `json:"bot"`
	Nudge Nudge `json:"nudge"`
	News  struct {
		// LastDay é o último dia (AAAA-MM-DD) em que as notícias saíram.
		LastDay string `json:"last_day"`
	} `json:"news"`
}

// Nudge configura o cutucão de canal parado; as horas são no fuso TimeZone.
type Nudge struct {
	Enabled        bool   `json:"enabled"`
	IdleMin        int    `json:"idle_min"`
	QuietStartHour int    `json:"quiet_start_hour"`
	QuietEndHour   int    `json:"quiet_end_hour"`
	TimeZone       string `json:"time_zone"`
}

func defaultSettings() Settings {
	var s Settings
	s.Bot.ReplyCooldownMS = 4000
	s.Nudge = Nudge{Enabled: true, IdleMin: 30, QuietEndHour: 9, TimeZone: "America/Sao_Paulo"}
	return s
}

// Settings lê a configuração por cima dos padrões. Entrada corrompida ou
// desconhecida é ignorada: configuração ruim não derruba o bot.
func (s *Store) Settings() Settings {
	type entry struct{ Key, Value string }
	ctx, cancel := timeout()
	defer cancel()
	// Seções primeiro (sem ponto), para a chave pontuada vencer.
	rows, _ := s.db.Query(ctx, "SELECT key, value FROM config ORDER BY strpos(key, '.') > 0, key")
	entries, err := pgx.CollectRows(rows, pgx.RowToStructByPos[entry])
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		slog.Warn("configuração não lida; vale a última", "erro", err)
		return s.settings
	}
	out := defaultSettings()
	for _, e := range entries {
		if !json.Valid([]byte(e.Value)) {
			continue
		}
		patch := e.Value
		for _, part := range slices.Backward(strings.Split(e.Key, ".")) {
			name, _ := json.Marshal(part)
			patch = "{" + string(name) + ":" + patch + "}"
		}
		next := out
		if json.Unmarshal([]byte(patch), &next) == nil {
			out = next
		}
	}
	s.settings = out
	return out
}

func (s *Store) SetSetting(key string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return s.exec(`INSERT INTO config (key, value) VALUES ($1, $2)
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now()`, key, string(raw))
}
