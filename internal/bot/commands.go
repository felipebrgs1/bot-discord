package bot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/felipebrgs1/bot-discord/internal/games"
	"github.com/felipebrgs1/bot-discord/internal/text"
)

// Command trata os comandos de texto: !lista, !cutucar, !noticias, !pesquisar, !soul e !souls. handled
// é false quando a mensagem não é comando; resposta vazia não precisa de envio.
func (b *Bot) Command(ctx context.Context, channelID, authorID, message string) (answer string, handled bool) {
	command, rest, _ := strings.Cut(text.OneLine(message), " ")
	var err error
	switch command {
	case "!lista", "/lista":
		if rest == "" {
			return "uso: /lista nome do jogo (ex.: /lista the sims)", true
		}
		var found games.Results
		found, err = b.Games.Search(ctx, rest)
		answer = found.Text()
	case "!cutucar":
		if !b.isAdmin(authorID) {
			return "só o dono cutuca o canal.", true
		}
		err = b.forceNudge(ctx, channelID)
	case "!noticias":
		// De qualquer um, mas um pedido por vez: cada um gasta crédito de busca.
		if !b.newsBusy.TryLock() {
			return "já estou preparando as notícias, segura aí.", true
		}
		defer b.newsBusy.Unlock()
		_, err = b.sendNews(ctx, []string{channelID})
	case "!pesquisar": // com assunto, vai para a fila de respostas (ver Research)
		return "uso: !pesquisar assunto (ex.: !pesquisar gta 6)", true
	case "!soul", "!souls":
		if !b.isAdmin(authorID) {
			return "só o dono troca a mente do bot.", true
		}
		name, _, _ := strings.Cut(rest, " ")
		if command == "!souls" || name == "" {
			return "souls: " + strings.Join(b.Store.Souls(), ", ") + " | aqui: " + b.Store.ChannelSoul(channelID), true
		}
		if err = b.Store.SetChannelSoul(channelID, name); err == nil {
			b.agent.Forget(channelID)
			answer = "mente trocada: agora sou **" + name + "** neste canal."
		}
	default:
		return "", false
	}
	if err != nil {
		return "não rolou: " + err.Error(), true
	}
	return answer, true
}

// Research é o pedido por trás de "!pesquisar assunto"; vazio se a mensagem não é
// isso. Ele segue como uma pergunta comum, então dá para continuar o assunto depois.
func Research(message string) string {
	command, topic, _ := strings.Cut(text.OneLine(message), " ")
	topic = strings.Trim(topic, "{} ")
	if command != "!pesquisar" || topic == "" {
		return ""
	}
	return "Pesquise agora na web com web_search: " + topic + `
Responda com um resumo curto do que há de mais recente e importante, com as datas quando houver. No fim, os links das fontes que você usou, copiados da pesquisa.`
}

// forceNudge cutuca agora, sem olhar silêncio, horário nem se está ligado.
func (b *Bot) forceNudge(ctx context.Context, channelID string) error {
	history, err := b.Store.Latest(channelID, nudgeHistory)
	if err != nil {
		return err
	}
	b.markNudged(channelID, history)
	return b.nudge(ctx, channelID, "Hora de agitar o canal.", history)
}

const imagePromptGuide = `Você escreve prompts para um modelo de geração de imagem. Recebe o pedido de alguém num grupo do Discord, com o que se sabe do grupo, de quem pediu e a conversa recente.

Regras:
- Resolva referências ao contexto ("o grupo", "eu", "aquele meme", nomes de pessoas) usando o que você sabe; o modelo de imagem não vê nada além do prompt.
- Descreva com detalhe: assunto, aparência das pessoas, cenário, estilo, cores, enquadramento e qualquer texto que deva aparecer (entre aspas).
- Se o pedido já for detalhado, preserve a intenção e só complete o que falta.
- Não invente aparência que contradiga o que se sabe; se não souber, escolha algo neutro.

Responda só com o prompt, em uma linha, sem aspas em volta e sem comentário.`

// Draw atende o /gerar: reescreve o pedido com o que se sabe do canal e gera a
// imagem, que fica pronta para entrega. Se a reescrita falha, vale o pedido original.
func (b *Bot) Draw(ctx context.Context, m Message) error {
	return b.draw(ctx, m.ChannelID, m.AuthorID, func() string {
		system := imagePromptGuide + "\n\n" + b.groupPrompt(ctx, m.ChannelID)
		prompt, err := b.agent.Once(ctx, system, text.JoinNonEmpty("\n", b.turnContext(ctx, m), turnMessage(m)))
		if err != nil {
			slog.Warn("prompt de imagem falhou; vai o pedido original", "canal", m.ChannelID, "erro", err)
			return m.Text
		}
		return prompt
	})
}

const recommendGuide = `Tarefa: recomendar jogos para alguém do grupo a partir da biblioteca da Steam dela.

Regras:
- Deduza o gosto pelas horas: o que a pessoa mais jogou pesa mais que o que só comprou; o que jogou nas últimas 2 semanas mostra a fase atual.
- Recomende 5 jogos que NÃO estão na biblioteca. Confira nas listas antes de citar; continuação ou edição nova de jogo que ela já tem vale.
- Depois, até 2 jogos que ela já tem e nunca ou quase nunca jogou e que combinam com o gosto dela.
- Em cada um, uma linha dizendo por que combina, citando o jogo da biblioteca que justifica.
- Só jogos que existem e estão à venda para PC. Na dúvida se existe, não cite.
- Comece com uma frase sobre o perfil de jogador que a biblioteca mostra. Sem introdução além disso, sem pergunta no fim.
- Responda no seu tom de sempre, em português, em até 1500 caracteres.`

// Recommend atende o /recomendar: lê a biblioteca do perfil da Steam e indica o que jogar.
func (b *Bot) Recommend(ctx context.Context, channelID, authorName, profileURL string) (string, error) {
	profile, ok := games.ParseProfile(profileURL)
	if !ok {
		return "", errors.New("manda o link do perfil da Steam, ex.: https://steamcommunity.com/id/seunome")
	}
	library, err := b.Steam.Library(ctx, profile)
	if err != nil {
		return "", err
	}
	return b.agent.Once(ctx, b.systemPrompt(ctx, channelID)+"\n\n"+recommendGuide,
		fmt.Sprintf("%s pediu recomendação de jogos para o perfil %s.\n\n%s", authorName, profile, games.Brief(library)))
}
