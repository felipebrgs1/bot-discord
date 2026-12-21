// Package bot junta as peças: monta o que o modelo vê, enfileira as respostas de
// cada canal, dá as tools ao agente e cuida dos comandos. Não sabe do Discord.
package bot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/felipebrgs1/bot-discord/internal/agent"
	"github.com/felipebrgs1/bot-discord/internal/games"
	"github.com/felipebrgs1/bot-discord/internal/judge"
	"github.com/felipebrgs1/bot-discord/internal/llm"
	"github.com/felipebrgs1/bot-discord/internal/media"
	"github.com/felipebrgs1/bot-discord/internal/memory"
	"github.com/felipebrgs1/bot-discord/internal/store"
	"github.com/felipebrgs1/bot-discord/internal/text"
	"github.com/felipebrgs1/bot-discord/internal/web"
)

// Model conversa e desenha.
type Model interface {
	agent.Model
	Image(ctx context.Context, model, prompt string) (llm.Image, error)
}

// Memory é a memória de longo prazo.
type Memory interface {
	TurnContext(ctx context.Context, t memory.Turn) (string, error)
	GroupCard(ctx context.Context, channelID string) (string, error)
	SearchEpisodes(ctx context.Context, q memory.EpisodeQuery) ([]memory.Episode, error)
	About(ctx context.Context, channelID, person, query string, limit int) (string, error)
}

// Expression é um emote ou sticker do servidor.
type Expression struct {
	ID, Name          string
	Animated, Sticker bool
}

// Guild é o servidor do Discord: os emotes, os stickers e as reações.
type Guild interface {
	Expressions(ctx context.Context, sticker bool) ([]Expression, error)
	AddExpression(ctx context.Context, name string, sticker bool, image llm.Image) error
	RenameExpression(ctx context.Context, e Expression, name string) error
	RemoveExpression(ctx context.Context, e Expression) error
	// React reage com um emoji comum ou com nome:id de um emote.
	React(ctx context.Context, channelID, messageID, emoji string) error
}

// Deps são as peças que o bot usa.
type Deps struct {
	Store  *store.Store
	Model  Model
	Media  *media.Media
	Fetch  *web.Fetcher
	Search *web.Search
	Games  *games.Catalog
	Steam  *games.Steam
	Judge  *judge.Judge
	Memory Memory
	Guild  Guild

	ChatModel, ImageModel string
	// ImagesPerDay é quantas imagens cada pessoa gera por dia, no fuso de News.
	ImagesPerDay int
	// Effort é o esforço de raciocínio nas respostas.
	Effort string
	// PersonalityPath é o arquivo da personalidade, relido a cada sessão nova.
	PersonalityPath string
	// WorkDir é onde as tools de shell do admin rodam.
	WorkDir string
	// VPSHost (usuario@endereço) liga a tool vps do admin; a chave de SSH fica em VPSKeyDir.
	VPSHost, VPSKeyDir string
	// GuildID, ChannelIDs e AdminIDs, quando preenchidos, valem mais que os do banco.
	GuildID              string
	ChannelIDs, AdminIDs []string
	News                 News
	// Say manda uma mensagem num canal, sem ser resposta a ninguém.
	Say func(channelID, text string) error
}

type Bot struct {
	Deps
	agent *agent.Agent

	mu        sync.Mutex
	queues    map[string]*queue
	stopped   bool
	running   sync.WaitGroup
	nudged    map[string]string   // canal → última fala humana já cutucada
	lastCards map[string]string   // canal → último cartão do grupo que veio
	turns     map[string]Message  // canal → mensagem que está sendo respondida
	marked    map[string][]string // canal → reações de tool já postas nessa mensagem
	newsDay   string              // último dia com notícia; só o laço de RunNews usa
	newsNext  time.Time           // antes disso não tenta de novo
	newsBusy  sync.Mutex          // preso enquanto um !noticias está em andamento
	lastVoice string              // última personalidade lida
}

func New(deps Deps) (*Bot, error) {
	b := &Bot{Deps: deps, queues: map[string]*queue{}, nudged: map[string]string{}, lastCards: map[string]string{}, turns: map[string]Message{}, marked: map[string][]string{}}
	b.agent = agent.New(agent.Options{Model: deps.Model, ModelID: deps.ChatModel, Effort: deps.Effort, Tools: b.tools})
	if b.personality() == "" {
		return nil, fmt.Errorf("personalidade ausente ou vazia em %s", deps.PersonalityPath)
	}
	return b, nil
}

// personality lê o arquivo; se ele sumiu depois do início, vale a última leitura boa.
func (b *Bot) personality() string {
	raw, err := os.ReadFile(b.PersonalityPath)
	b.mu.Lock()
	defer b.mu.Unlock()
	if voice := strings.TrimSpace(string(raw)); err == nil && voice != "" {
		b.lastVoice = voice
	}
	return b.lastVoice
}

// Settings é a configuração do banco com o que veio do ambiente por cima.
func (b *Bot) Settings() store.Settings {
	s := b.Store.Settings()
	if b.GuildID != "" {
		s.Discord.GuildID = b.GuildID
	}
	if len(b.ChannelIDs) > 0 {
		s.Discord.ChannelIDs = b.ChannelIDs
	}
	if len(b.AdminIDs) > 0 {
		s.Discord.AdminIDs = b.AdminIDs
	}
	return s
}

// Allowed diz se o bot atua no canal: só os da lista, na guild configurada, nunca em DM.
func (b *Bot) Allowed(guildID, channelID string) bool {
	s := b.Settings().Discord
	return guildID != "" && (s.GuildID == "" || s.GuildID == guildID) && slices.Contains(s.ChannelIDs, channelID)
}

func (b *Bot) isAdmin(userID string) bool {
	return userID != "" && slices.Contains(b.Settings().Discord.AdminIDs, userID)
}

// Record guarda a mensagem no histórico; falha aqui nunca impede a resposta.
func (b *Bot) Record(m store.Message) {
	if err := b.Store.Append(m); err != nil {
		slog.Warn("histórico não gravado", "canal", m.ChannelID, "erro", err)
	}
}

// draw gasta um crédito de imagem de quem pediu, gera a imagem e a deixa pronta para
// seguir com a resposta do canal. O crédito sai antes de tudo, para pedidos ao mesmo
// tempo não passarem do limite, e volta se a imagem não sair. write dá o prompt e só
// roda com crédito, porque pode custar uma chamada ao modelo.
func (b *Bot) draw(ctx context.Context, channelID, authorID string, write func() string) (err error) {
	zone, err := time.LoadLocation(b.News.TimeZone)
	if err != nil {
		return err
	}
	day := time.Now().In(zone).Format(time.DateOnly)
	ok, err := b.Store.SpendImage(authorID, day, b.ImagesPerDay)
	if err != nil {
		return fmt.Errorf("limite de imagens não conferido: %w", err)
	}
	if !ok {
		return fmt.Errorf("acabaram suas %d imagens de hoje; amanhã tem mais", b.ImagesPerDay)
	}
	defer func() {
		if err == nil {
			return
		}
		if err := b.Store.RefundImage(authorID, day); err != nil {
			slog.Warn("crédito de imagem não devolvido", "pessoa", authorID, "erro", err)
		}
	}()
	prompt := text.Cut(strings.TrimSpace(write()), 4000)
	if prompt == "" {
		return errors.New("descreva a imagem")
	}
	image, err := b.Model.Image(ctx, b.ImageModel, prompt)
	if err != nil {
		slog.Error("imagem não gerada", "canal", channelID, "erro", err)
		return err
	}
	extension := map[string]string{"image/jpeg": "jpg", "image/webp": "webp"}[image.MIME]
	if extension == "" {
		extension = "png"
	}
	return b.Media.Save(channelID, fmt.Sprintf("imagem-%d.%s", time.Now().UnixMilli(), extension), image.Data)
}
