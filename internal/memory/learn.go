package memory

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/felipebrgs1/bot-discord/internal/text"
)

const (
	learnAttempts = 3
	similarFacts  = 5
	learnTimeout  = 5 * time.Minute

	extractPrompt = `Você extrai fatos duráveis sobre membros de um grupo de Discord a partir de um trecho de conversa.

Retorne apenas fatos que valham para futuras conversas. Cada fato é de UMA pessoa, do GRUPO ou do BOT:
- de uma pessoa: gostos, opiniões, fatos pessoais, hábitos, relações, bordões;
- do grupo: o que pertence ao grupo todo, não a quem falou ("sextou é sagrado" é do grupo, não de quem escreveu);
- do bot: correção que alguém fez ao bot ("não chama o Caio de Kaio").
NÃO extraia:
- papo do dia ou assunto passageiro ("vou almoçar agora", "que calor hoje");
- notícias, links ou comentários sobre terceiros fora do grupo sem posição pessoal;
- zoeira óbvia, ironia ou sarcasmo sem fundo real ("o Bruno deve 500 reais pra todo mundo kkkk");
- perguntas pontuais ou reações vazias ("kkkk", "vdd", "boa").

Regras obrigatórias para cada fato:
- ` + "`subject_id`" + `: id exato da pessoa sobre quem é o fato (use a lista de participantes e membros conhecidos);
  ` + "`{group}`" + ` para fato do grupo; ` + "`bot`" + ` para correção feita ao bot. Nunca extraia fato sobre outros bots.
- ` + "`kind`" + `: para pessoa, exatamente um entre ` + "`gosto`, `opiniao`, `fato`, `habito`, `relacao`, `bordao`" + `;
  para o grupo, um entre ` + "`piada_interna`, `combinado`, `evento`; para o bot, `licao`" + `.
  Não misture: tipo de pessoa só em pessoa, tipo de grupo só no grupo, ` + "`licao` só em `bot`" + `.
- ` + "`statement`" + `: frase curta e autocontida em português (máximo 200 caracteres). Fato de pessoa contém o nome dela
  (ex.: "Bruno acha Elden Ring difícil demais e largou no segundo chefe."); lição é uma instrução direta
  ("Não chamar o Caio de Kaio.").
- ` + "`source`: `self` se a própria pessoa falou isso de si; `other`" + ` se outra pessoa disse isso sobre ela.
- ` + "`evidence`: lista com 1 ou mais `message_id`" + ` humanos do trecho que comprovam o fato.
  Nunca use mensagem de bot como evidência.

Se o trecho não tiver nenhum fato durável, devolva ` + "`facts: []`" + `.
`

	reconcilePrompt = `Você reconcilia fatos candidatos sobre membros de um canal do Discord com fatos parecidos já gravados.

Para cada candidato (identificado por ` + "`candidate_index`" + `), escolha exatamente uma ação:
- ` + "`add`" + `: informação nova que não está coberta pelos fatos parecidos listados.
- ` + "`noop`" + `: o fato já existe nos parecidos com o mesmo sentido (mesmo escrito de outro jeito). Não duplique.
- ` + "`update`" + `: refina ou completa um fato parecido que continua verdadeiro (ex.: adiciona detalhe). Informe
  ` + "`target_fact_id` (um dos ids mostrados para aquele candidato) e o `statement`" + ` consolidado (até 200 caracteres).
- ` + "`supersede`" + `: substitui um fato parecido que deixou de ser verdade (ex.: "largou o LoL" depois de "joga LoL todo dia").
  Informe ` + "`target_fact_id` (um dos ids mostrados para aquele candidato) e o `statement`" + ` novo.

Nunca invente ` + "`target_fact_id`" + `: use apenas ids presentes nos fatos parecidos daquele candidato.
`
)

type object = map[string]any

// strictObject é o objeto do modo estrito: todos os campos obrigatórios e nenhum a mais.
func strictObject(properties object) object {
	required := []string{}
	for name := range properties {
		required = append(required, name)
	}
	return object{"type": "object", "properties": properties, "required": required, "additionalProperties": false}
}

func listOf(name string, item object) object {
	return strictObject(object{name: object{"type": "array", "items": item}})
}

var (
	textType     = object{"type": "string"}
	optionalText = object{"anyOf": []object{textType, {"type": "null"}}}

	extractSchema = listOf("facts", strictObject(object{
		"subject_id": textType,
		"kind":       object{"type": "string", "enum": append(append(append([]string{}, personKinds...), groupKinds...), lessonKinds...)},
		"statement":  textType,
		"source":     object{"type": "string", "enum": []string{selfSource, otherSource}},
		"evidence":   object{"type": "array", "items": textType},
	}))
	reconcileSchema = listOf("decisions", strictObject(object{
		"candidate_index": object{"type": "integer"},
		"action":          object{"type": "string", "enum": []string{"add", "update", "supersede", "noop"}},
		"target_fact_id":  optionalText,
		"statement":       optionalText,
	}))
)

// learnNext aprende um episódio da fila; false se não havia nenhum.
func (m *Memory) learnNext(ctx context.Context) (bool, error) {
	var key, channelID string
	var first, last int64
	// Só este laço aprende, então "processing" (do serviço antigo) também está livre.
	err := m.db.QueryRow(ctx, `SELECT episode_key, channel_id, first_seq, last_seq FROM learning_jobs
		WHERE status IN ('pending', 'processing') AND attempts < $1 ORDER BY created_at, episode_key LIMIT 1`, learnAttempts).Scan(&key, &channelID, &first, &last)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	saved, failure := m.learn(ctx, channelID, first, last)
	if ctx.Err() != nil {
		return false, ctx.Err() // desligando: o episódio continua na fila, sem gastar tentativa
	}
	if failure != nil {
		slog.Warn("episódio não aprendido", "episodio", key, "erro", failure)
		_, err = m.db.Exec(ctx, `UPDATE learning_jobs SET attempts = attempts + 1, last_error = $2, updated_at = now(),
			status = CASE WHEN attempts + 1 >= $3 THEN 'failed' ELSE 'pending' END WHERE episode_key = $1`, key, text.Cut(failure.Error(), 1000), learnAttempts)
		return true, err
	}
	if saved > 0 {
		slog.Info("episódio aprendido", "episodio", key, "fatos", saved)
	}
	_, err = m.db.Exec(ctx, "UPDATE learning_jobs SET status = 'done', last_error = NULL, updated_at = now() WHERE episode_key = $1", key)
	return true, err
}

// learn extrai fatos do trecho, confere cada um com os parecidos já gravados e salva a diferença.
func (m *Memory) learn(ctx context.Context, channelID string, first, last int64) (saved int, err error) {
	ctx, cancel := context.WithTimeout(ctx, learnTimeout)
	defer cancel()
	messages, err := m.messages(ctx, "channel_id = $1 AND seq BETWEEN $2 AND $3 ORDER BY seq", channelID, first, last)
	if err != nil || len(messages) == 0 {
		return 0, err
	}
	e := episode{channelID, messages}
	members, err := m.members(ctx, channelID)
	if err != nil {
		return 0, err
	}
	var extracted struct {
		Facts []candidate `json:"facts"`
	}
	system := strings.ReplaceAll(extractPrompt, "{group}", groupSubject(channelID))
	if err := m.opts.Model.ChatJSON(ctx, m.opts.ChatModel, system, episodeText(e, members), "ExtractionOutput", extractSchema, &extracted); err != nil {
		return 0, err
	}
	candidates := validate(extracted.Facts, e, members)
	if len(candidates) == 0 {
		return 0, nil
	}
	similar := make([][]fact, len(candidates))
	for i, c := range candidates {
		q, err := m.embedQuery(ctx, c.Statement)
		if err != nil {
			return 0, err
		}
		found, err := m.searchFacts(ctx, channelID, c.SubjectID, q, similarFacts)
		if err != nil {
			return 0, err
		}
		for _, f := range found {
			similar[i] = append(similar[i], f.fact)
		}
	}
	var reconciled struct {
		Decisions []decision `json:"decisions"`
	}
	if err := m.opts.Model.ChatJSON(ctx, m.opts.ChatModel, reconcilePrompt, candidatesText(candidates, similar), "ReconcileOutput", reconcileSchema, &reconciled); err != nil {
		return 0, err
	}
	var facts []fact
	var replaced []string
	for _, d := range reconciled.Decisions {
		if d.Index < 0 || d.Index >= len(candidates) {
			continue
		}
		save, old := d.apply(candidates[d.Index], similar[d.Index], e)
		if save != nil {
			facts = append(facts, *save)
		}
		if old != "" {
			replaced = append(replaced, old)
		}
	}
	return len(facts), m.saveFacts(ctx, channelID, facts, replaced)
}

func episodeText(e episode, members []member) string {
	var out strings.Builder
	if len(members) > 0 {
		out.WriteString("Membros conhecidos do canal:\n")
		for _, m := range members {
			fmt.Fprintf(&out, "- %s: %s\n", m.ID, strings.Join(m.Names, ", "))
		}
		out.WriteString("\n")
	}
	out.WriteString("Trecho da conversa:")
	for _, m := range e.messages {
		if body := text.OneLine(m.Body); body != "" {
			tag := ""
			if m.FromBot {
				tag = " [BOT]"
			}
			fmt.Fprintf(&out, "\n[%s] %s (id=%s%s): %s", m.MessageID, m.AuthorName, m.AuthorID, tag, body)
		}
	}
	return out.String()
}

func candidatesText(candidates []candidate, similar [][]fact) string {
	var blocks []string
	for i, c := range candidates {
		block := fmt.Sprintf("Candidato %d (subject_id=%s, kind=%s, source=%s):\n  %s\nFatos parecidos já gravados:", i, c.SubjectID, c.Kind, c.Source, c.Statement)
		for _, f := range similar[i] {
			block += fmt.Sprintf("\n  - id=%s | kind=%s | observed_at=%s | %s", f.ID, f.Kind, f.ObservedAt.Format(time.DateOnly), f.Statement)
		}
		if len(similar[i]) == 0 {
			block += "\n  (nenhum fato parecido)"
		}
		blocks = append(blocks, block)
	}
	return strings.Join(blocks, "\n\n")
}

// Backfill põe na fila até limit episódios do canal que nunca foram aprendidos; devolve quantos.
func (m *Memory) Backfill(ctx context.Context, channelID string, limit int) (int64, error) {
	done, err := m.db.Exec(ctx, `INSERT INTO learning_jobs (episode_key, channel_id, first_seq, last_seq)
		SELECT e.channel_id || ':' || e.first_seq, e.channel_id, e.first_seq, e.last_seq FROM episodes e
		WHERE e.channel_id = $1 AND NOT EXISTS (SELECT 1 FROM learning_jobs j WHERE j.episode_key = e.channel_id || ':' || e.first_seq)
		ORDER BY e.first_seq LIMIT $2`, channelID, limit)
	return done.RowsAffected(), err
}
