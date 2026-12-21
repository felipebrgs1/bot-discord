package bot

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/felipebrgs1/bot-discord/internal/agent"
	"github.com/felipebrgs1/bot-discord/internal/memory"
	"github.com/felipebrgs1/bot-discord/internal/store"
	"github.com/felipebrgs1/bot-discord/internal/text"
)

const (
	// O modelo de decisão foi treinado em inglês e erra mais em português.
	judgeHint = " Escreva question e context em inglês (o modelo de decisão erra mais em português). No context vai o que se sabe de quem pergunta e do grupo que pesa na decisão. O bloco com as probabilidades é anexado sozinho no fim da sua resposta: não repita, comente o resultado do seu jeito."

	memorySearchTimeout = 15 * time.Second
	episodeChars        = 1200
)

// toolMarks é a reação que mostra, na mensagem de quem pediu, o que o bot está usando.
// Várias tools do mesmo assunto dividem a marca. emotes e react ficam sem: já mexem com emoji.
var toolMarks = map[string]string{
	"web_search": "🌐", "web_fetch": "🌐",
	"download_media": "🎬",
	"generate_image": "☁️",
	"search_history": "📜",
	"memory":         "🧠", "about_member": "🧠",
	"lista": "🎮", "magnet": "🎮",
	"choose": "⚖️", "yes_or_no": "⚖️",
	"read": "💻", "write": "💻", "edit": "💻", "bash": "💻",
	"vps": "🖥️",
}

// tools são as da conversa; o admin ganha também as da máquina onde o bot roda.
func (b *Bot) tools(channelID string, admin bool) []agent.Tool {
	type searchArgs struct {
		Query string  `json:"query" desc:"O que pesquisar"`
		Max   float64 `json:"max_results,omitempty" desc:"Máximo de resultados (1-10, padrão 5)"`
	}
	type fetchArgs struct {
		URL string  `json:"url" desc:"URL http/https pública"`
		Max float64 `json:"max_bytes,omitempty" desc:"Teto do texto (padrão 8000, máx 20000)"`
	}
	type videoArgs struct {
		URL string `json:"url" desc:"URL do vídeo"`
	}
	type imageArgs struct {
		Prompt string `json:"prompt" desc:"Descrição detalhada da imagem"`
	}
	type gameArgs struct {
		Name string `json:"jogo" desc:"Nome do jogo com espaços, ex.: the sims"`
	}
	type magnetArgs struct {
		URL string `json:"url" desc:"URL da postagem do top 3"`
	}
	type chooseArgs struct {
		Question string   `json:"question" desc:"A pergunta, em inglês"`
		Options  []string `json:"options" desc:"De 2 a 10 opções, como o usuário escreveu"`
		Context  string   `json:"context,omitempty" desc:"Contexto relevante, em inglês"`
	}
	type oddsArgs struct {
		Question string `json:"question" desc:"A pergunta de sim ou não, em inglês"`
		Context  string `json:"context,omitempty" desc:"Contexto relevante, em inglês"`
	}
	type aboutArgs struct {
		Person string  `json:"person" desc:"Nome ou id do Discord da pessoa"`
		Query  string  `json:"query,omitempty" desc:"Assunto para filtrar por significado (opcional)"`
		Limit  float64 `json:"limit,omitempty" desc:"Máximo de fatos (padrão 8, máx 20)"`
	}
	memoryTool := agent.NewTool("memory",
		"Escreve na sua memória durável, que entra inteira em toda conversa: o bloco do grupo (target group) ou o de uma pessoa (target user + person_id, o id que vem em [mensagem de ...]). Salve correção feita a você, preferência que vale para sempre e fato durável; nada de papo do dia. add cria uma entrada; replace troca a entrada que contém old_text; remove apaga a que contém old_text. O bloco tem teto: se der memória cheia, junte entradas (replace) ou apague a de menor valor (remove) e tente de novo.",
		func(_ context.Context, a memoryArgs) (string, error) { return b.editMemory(channelID, a) })
	memoryTool.Ordered = true // duas edições do mesmo bloco ao mesmo tempo perderiam uma

	list := []agent.Tool{
		agent.NewTool("web_search",
			"Pesquisa na web (notícias recentes e conhecimento geral). Use para fatos atuais (jogos, placares, notícias). Retorna resposta direta quando houver, títulos, links, datas e trechos.",
			func(ctx context.Context, a searchArgs) (string, error) {
				return b.Search.Run(ctx, a.Query, int(a.Max))
			}),
		agent.NewTool("web_fetch",
			"Baixa uma página pública e devolve o texto legível. Use para ler a matéria completa após web_search.",
			func(ctx context.Context, a fetchArgs) (string, error) {
				return b.Fetch.ReadPage(ctx, a.URL, int(a.Max))
			}),
		agent.NewTool("download_media",
			"Baixa vídeo de X/Twitter, TikTok, Instagram, Twitch ou Kick por URL e ENVIA como anexo ao canal automaticamente. OUTRAS PLATAFORMAS (YouTube, Facebook, Vimeo...) não têm suporte — avise antes de tentar.",
			func(ctx context.Context, a videoArgs) (string, error) {
				return b.Media.Download(ctx, a.URL, channelID)
			}),
		agent.NewTool("generate_image",
			"Gera uma imagem a partir de uma descrição e ENVIA como anexo ao canal automaticamente. Descreva com detalhe: assunto, estilo, cores, enquadramento e qualquer texto que deva aparecer. Demora até um minuto. Cada pessoa tem um limite por dia, que a própria tool confere: chame sempre que pedirem e, se ela disser que acabou, avise.",
			func(ctx context.Context, a imageArgs) (string, error) {
				err := b.draw(ctx, channelID, b.turn(channelID).AuthorID, func() string { return a.Prompt })
				return "ok: imagem gerada. Ela será enviada ao canal como anexo junto com a sua resposta.", err
			}),
		agent.NewTool("search_history",
			`Procura no histórico de conversas do canal por texto, período e pessoas — tudo o que foi dito, incluindo o que não está na sua memória. Retorna trechos com autor e data mais o que estava em volta. Use para "lembra quando...", links, piadas ou fatos antigos.`,
			func(ctx context.Context, a historyArgs) (string, error) { return b.searchHistory(ctx, channelID, a) }),
		memoryTool,
		agent.NewTool("lista",
			"Pesquisa o jogo no Skidrow Reloaded e retorna as 3 primeiras opções com nome e link. Passe o nome COM espaços (ex.: 'the sims'); se o usuário digitar grudado ('thesims'), separe em palavras antes de chamar — a tool também corrige sozinha via catálogo quando a busca volta vazia.",
			func(ctx context.Context, a gameArgs) (string, error) {
				found, err := b.Games.Search(ctx, a.Name)
				return found.Text(), err
			}),
		agent.NewTool("magnet",
			"Traz o link magnético de uma das 3 opções listadas pela tool lista. Passe a URL da postagem (a que veio no top 3). Retorna o magnet:?xt=... pronto p/ o cliente torrent.",
			func(ctx context.Context, a magnetArgs) (string, error) { return b.Games.Magnet(ctx, a.URL) }),
		agent.NewTool("choose",
			`Escolhe entre opções ("paprika ou inception?", "pizza, sushi ou hambúrguer?") com um modelo de decisão que devolve a opção vencedora e a probabilidade de cada uma.`+judgeHint,
			func(ctx context.Context, a chooseArgs) (string, error) {
				return b.Judge.Choose(ctx, channelID, a.Question, a.Options, a.Context)
			}),
		agent.NewTool("yes_or_no",
			`Responde pergunta de sim ou não ("devo ir pra academia hoje?") com um modelo de decisão que devolve a probabilidade de sim, de 0 a 1.`+judgeHint,
			func(ctx context.Context, a oddsArgs) (string, error) {
				return b.Judge.YesOrNo(ctx, channelID, a.Question, a.Context)
			}),
		agent.NewTool("about_member",
			`Consulta fatos duráveis conhecidos sobre um membro do canal (gostos, opiniões, hábitos, relações, bordões), com data de origem. Use para perguntas como "o que o Bruno acha de Elden Ring?" mesmo sem a pessoa estar na conversa.`,
			func(ctx context.Context, a aboutArgs) (string, error) {
				ctx, cancel := context.WithTimeout(ctx, memorySearchTimeout)
				defer cancel()
				return b.Memory.About(ctx, channelID, a.Person, a.Query, clamp(a.Limit, 8, 20))
			}),
	}
	list = append(list, b.expressionTools(channelID, admin)...)
	if admin {
		list = append(list, agent.HostTools(b.WorkDir)...)
		if b.VPSHost != "" {
			list = append(list, agent.VPSTool(b.VPSHost, b.VPSKeyDir))
		}
	}
	for i, tool := range list {
		if emoji := toolMarks[tool.Name]; emoji != "" {
			list[i].Run = func(ctx context.Context, args json.RawMessage) (string, error) {
				b.mark(ctx, channelID, emoji)
				return tool.Run(ctx, args)
			}
		}
	}
	return list
}

// clamp aplica o padrão (campo ausente) e a faixa de 1 a limit.
func clamp(n float64, fallback, limit int) int {
	return min(max(cmp.Or(int(n), fallback), 1), limit)
}

type historyArgs struct {
	Query    string  `json:"query,omitempty" desc:"O que procurar, em português (assunto, pergunta ou palavras)"`
	Days     float64 `json:"days,omitempty" desc:"Só dos últimos N dias"`
	AuthorID string  `json:"author_id,omitempty" desc:"Só mensagens deste autor (id do Discord)"`
	Limit    float64 `json:"limit,omitempty" desc:"Máximo de trechos (padrão 5, máx 10)"`
}

// searchHistory busca conversas por significado; sem resultado ou com a busca
// falhando, procura mensagens por palavra.
func (b *Bot) searchHistory(ctx context.Context, channelID string, a historyArgs) (string, error) {
	query, days, limit := strings.TrimSpace(a.Query), int(a.Days), clamp(a.Limit, 5, 10)
	if query != "" {
		ctx, cancel := context.WithTimeout(ctx, memorySearchTimeout)
		defer cancel()
		episodes, err := b.Memory.SearchEpisodes(ctx, memory.EpisodeQuery{ChannelID: channelID, Text: query, AuthorID: a.AuthorID, Days: days, Limit: limit})
		if err != nil {
			slog.Warn("busca na memória falhou; vai por palavra", "canal", channelID, "erro", err)
		}
		if len(episodes) > 0 {
			var out []string
			for _, e := range episodes {
				out = append(out, episodeText(e))
			}
			return strings.Join(out, "\n\n"), nil
		}
	}
	hits, err := b.Store.Search(store.HistoryQuery{ChannelID: channelID, Text: query, AuthorID: a.AuthorID, Days: days, Limit: limit})
	if err != nil {
		return "", err
	}
	if len(hits) == 0 {
		return "(nada encontrado no histórico)", nil
	}
	var out []string
	for _, h := range hits {
		block := fmt.Sprintf("• %s (%s): %s", h.AuthorName, h.CreatedAt.Format(minuteLayout), text.Cut(h.Body, 500))
		for _, c := range h.Context {
			block += fmt.Sprintf("\n   │ %s: %s", c.AuthorName, text.Cut(c.Body, 200))
		}
		out = append(out, block)
	}
	return strings.Join(out, "\n\n"), nil
}

const minuteLayout = "2006-01-02 15:04"

func episodeText(e memory.Episode) string {
	period := e.StartedAt.Format(minuteLayout)
	if end := e.EndedAt.Format(minuteLayout); end != period {
		if e.EndedAt.Format(time.DateOnly) == e.StartedAt.Format(time.DateOnly) {
			end = e.EndedAt.Format("15:04")
		}
		period += " a " + end
	}
	return "• conversa de " + period + ":\n   │ " + strings.ReplaceAll(text.Ellipsis(e.Transcript, episodeChars), "\n", "\n   │ ")
}
