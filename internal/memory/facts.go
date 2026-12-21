package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/felipebrgs1/bot-discord/internal/llm"
	"github.com/felipebrgs1/bot-discord/internal/text"
)

const (
	maxStatement = 200
	// botSubject é o dono das lições: correções que o grupo fez ao bot.
	botSubject  = "bot"
	groupPrefix = "group:"

	selfSource  = "self"
	otherSource = "other"
	active      = "active"
	superseded  = "superseded"
)

var (
	personKinds = []string{"gosto", "opiniao", "fato", "habito", "relacao", "bordao"}
	groupKinds  = []string{"piada_interna", "combinado", "evento"}
	lessonKinds = []string{"licao"}
	kindLabels  = map[string]string{"opiniao": "opinião", "habito": "hábito", "relacao": "relação", "bordao": "bordão"}
)

// groupSubject é o dono dos fatos que são do grupo, e não de uma pessoa.
func groupSubject(channelID string) string { return groupPrefix + channelID }

func isPerson(subjectID string) bool {
	return subjectID != botSubject && !strings.HasPrefix(subjectID, groupPrefix)
}

// kindsOf são os tipos que o dono aceita; dono de outro canal não aceita nenhum.
func kindsOf(subjectID, channelID string) []string {
	switch {
	case subjectID == botSubject:
		return lessonKinds
	case subjectID == groupSubject(channelID):
		return groupKinds
	case isPerson(subjectID):
		return personKinds
	}
	return nil
}

// fact é um fato durável sobre alguém, o grupo ou o bot. Source diz se foi a própria pessoa que contou.
type fact struct {
	ID, SubjectID, Kind, Statement, Source, Status, EpisodeKey string
	Evidence                                                   []string
	ObservedAt                                                 time.Time
}

// byOther marca o fato contado por outra pessoa.
func (f fact) byOther() string {
	if f.Source == otherSource {
		return "segundo outro membro"
	}
	return ""
}

func (f fact) line() string {
	return "- " + f.Statement + " (" + text.JoinNonEmpty(", ", f.ObservedAt.Format(time.DateOnly), f.byOther()) + ")"
}

// candidate é um fato proposto pelo modelo.
type candidate struct {
	SubjectID string   `json:"subject_id"`
	Kind      string   `json:"kind"`
	Statement string   `json:"statement"`
	Source    string   `json:"source"`
	Evidence  []string `json:"evidence"`
}

// validate descarta o candidato que fere regra objetiva: tipo e dono que não
// combinam, evidência que não é fala humana do trecho, pessoa que não falou nem
// foi citada, frase longa ou sem o nome de quem trata.
func validate(candidates []candidate, e episode, members []member) []candidate {
	human := map[string]bool{}
	bots := map[string]bool{}
	names := map[string][]string{}
	var said strings.Builder
	for _, m := range e.messages {
		if m.FromBot {
			bots[m.AuthorID] = true
			continue
		}
		human[m.MessageID] = true
		names[m.AuthorID] = append(names[m.AuthorID], m.AuthorName)
		said.WriteString(m.Body + "\n")
	}
	for _, m := range members {
		names[m.ID] = append(names[m.ID], m.Names...)
	}
	participants := e.participants()

	var valid []candidate
	seen := map[string]bool{}
	for _, c := range candidates {
		c.SubjectID, c.Statement = strings.TrimSpace(c.SubjectID), text.OneLine(c.Statement)
		c.Evidence = unique(c.Evidence)
		if c.SubjectID == "" || c.Statement == "" || utf8.RuneCountInString(c.Statement) > maxStatement ||
			!slices.Contains(kindsOf(c.SubjectID, e.channelID), c.Kind) || (c.Source != selfSource && c.Source != otherSource) ||
			len(c.Evidence) == 0 || slices.ContainsFunc(c.Evidence, func(id string) bool { return !human[id] }) {
			continue
		}
		if isPerson(c.SubjectID) {
			known := names[c.SubjectID]
			spoke := slices.Contains(participants, c.SubjectID)
			cited := strings.Contains(said.String(), "<@"+c.SubjectID+">") || containsAny(said.String(), known)
			if bots[c.SubjectID] || !(spoke || c.Source == otherSource && cited) || !containsAny(c.Statement, known) {
				continue
			}
		}
		key := c.SubjectID + "\n" + c.Kind + "\n" + strings.ToLower(c.Statement)
		if !seen[key] {
			seen[key] = true
			valid = append(valid, c)
		}
	}
	return valid
}

func containsAny(s string, names []string) bool {
	s = strings.ToLower(s)
	return slices.ContainsFunc(names, func(n string) bool {
		n = strings.ToLower(strings.TrimSpace(n))
		return n != "" && strings.Contains(s, n)
	})
}

func unique(items []string) []string {
	var out []string
	for _, item := range items {
		if item != "" && !slices.Contains(out, item) {
			out = append(out, item)
		}
	}
	return out
}

// decision é o que o modelo mandou fazer com um candidato frente aos fatos parecidos.
type decision struct {
	Index     int     `json:"candidate_index"`
	Action    string  `json:"action"`
	Target    *string `json:"target_fact_id"`
	Statement *string `json:"statement"`
}

// apply devolve o fato a gravar e o id do que ele substitui; nil se não há o
// que mudar. Alterar só vale para fato que foi mostrado ao modelo.
func (d decision) apply(c candidate, shown []fact, e episode) (save *fact, supersede string) {
	statement := c.Statement
	if d.Statement != nil {
		statement = text.OneLine(*d.Statement)
	}
	if statement == "" || utf8.RuneCountInString(statement) > maxStatement {
		return nil, ""
	}
	next := fact{
		ID: uuid.NewString(), SubjectID: c.SubjectID, Kind: c.Kind, Statement: statement, Source: c.Source,
		Status: active, EpisodeKey: e.key(), Evidence: c.Evidence,
	}
	for _, m := range e.messages {
		if slices.Contains(c.Evidence, m.MessageID) && m.CreatedAt.After(next.ObservedAt) {
			next.ObservedAt = m.CreatedAt
		}
	}
	if d.Action == "add" {
		return &next, ""
	}
	at := slices.IndexFunc(shown, func(f fact) bool { return d.Target != nil && f.ID == *d.Target && f.SubjectID == c.SubjectID })
	if at < 0 {
		return nil, ""
	}
	switch target := shown[at]; d.Action {
	case "update":
		next.ID = target.ID
		next.Evidence = unique(slices.Concat(target.Evidence, c.Evidence))
		if target.ObservedAt.After(next.ObservedAt) {
			next.ObservedAt = target.ObservedAt
		}
		return &next, ""
	case "supersede":
		return &next, target.ID
	}
	return nil, ""
}

// saveFacts grava os fatos, aposenta os substituídos e avisa os cartões afetados.
func (m *Memory) saveFacts(ctx context.Context, channelID string, facts []fact, replaced []string) error {
	if len(facts) == 0 {
		return nil
	}
	var statements []string
	owners := map[string]bool{}
	for _, f := range facts {
		statements = append(statements, f.Statement)
		if f.SubjectID == botSubject {
			owners[groupSubject(channelID)] = true // as lições ficam no cartão do grupo
		} else {
			owners[f.SubjectID] = true
		}
	}
	vectors, err := m.opts.Model.Embed(ctx, m.opts.EmbedModel, llm.ForDocument, statements)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, m.db, func(tx pgx.Tx) error {
		var batch pgx.Batch
		for i, f := range facts {
			evidence, err := json.Marshal(f.Evidence)
			if err != nil {
				return err
			}
			batch.Queue(`INSERT INTO facts (langchain_id, content, embedding, content_tsv, channel_id, subject_id, kind, source, status, observed_at, episode_key, evidence, langchain_metadata)
				VALUES ($1, $2, $3::vector, to_tsvector('pg_catalog.portuguese', $2), $4, $5, $6, $7, $8, $9, $10, $11, '{}')
				ON CONFLICT (langchain_id) DO UPDATE SET content = EXCLUDED.content, embedding = EXCLUDED.embedding, content_tsv = EXCLUDED.content_tsv,
					kind = EXCLUDED.kind, source = EXCLUDED.source, status = EXCLUDED.status, observed_at = EXCLUDED.observed_at,
					episode_key = EXCLUDED.episode_key, evidence = EXCLUDED.evidence`,
				f.ID, f.Statement, vectorLiteral(vectors[i]), channelID, f.SubjectID, f.Kind, f.Source, f.Status, f.ObservedAt.Unix(), f.EpisodeKey, string(evidence))
		}
		batch.Queue("UPDATE facts SET status = $1 WHERE langchain_id = ANY($2)", superseded, replaced)
		for _, owner := range slices.Sorted(maps.Keys(owners)) {
			batch.Queue(`INSERT INTO member_fact_versions (channel_id, member_id, facts_version) VALUES ($1, $2, 1)
				ON CONFLICT (channel_id, member_id) DO UPDATE SET facts_version = member_fact_versions.facts_version + 1`, channelID, owner)
		}
		return tx.SendBatch(ctx, &batch).Close()
	})
}

const factColumns = "t.langchain_id, t.subject_id, t.kind, t.content, t.source, t.status, t.episode_key, t.evidence, t.observed_at"

func scanFact(row pgx.CollectableRow, extra ...any) (fact, error) {
	var f fact
	var evidence string
	var at int64
	if err := row.Scan(append([]any{&f.ID, &f.SubjectID, &f.Kind, &f.Statement, &f.Source, &f.Status, &f.EpisodeKey, &evidence, &at}, extra...)...); err != nil {
		return f, err
	}
	f.ObservedAt = time.Unix(at, 0).UTC()
	return f, json.Unmarshal([]byte(evidence), &f.Evidence)
}

// facts lista os fatos ativos do dono, mais recentes primeiro.
func (m *Memory) facts(ctx context.Context, channelID, subjectID string, limit int) ([]fact, error) {
	rows, _ := m.db.Query(ctx, "SELECT "+factColumns+` FROM facts t WHERE channel_id = $1 AND subject_id = $2 AND status = 'active'
		ORDER BY observed_at DESC, langchain_id LIMIT $3`, channelID, subjectID, limit)
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (fact, error) { return scanFact(row) })
}

type scoredFact struct {
	fact
	score float64
}

// searchFacts acha fatos ativos do dono, mais relevantes primeiro.
func (m *Memory) searchFacts(ctx context.Context, channelID, subjectID string, q searchQuery, limit int) ([]scoredFact, error) {
	rows, err := m.hybrid(ctx, "facts", factColumns, q, "channel_id = ? AND subject_id = ? AND status = 'active'", []any{channelID, subjectID}, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (scoredFact, error) {
		var s scoredFact
		var err error
		s.fact, err = scanFact(row, &s.score)
		return s, err
	})
}

// member é alguém visto no canal, com todos os nomes que já usou.
type member struct {
	ID, Name string
	Names    []string
}

// members são os conhecidos do canal, mais recentemente ativos primeiro.
func (m *Memory) members(ctx context.Context, channelID string) ([]member, error) {
	rows, _ := m.db.Query(ctx, "SELECT author_id, display_name, names FROM members WHERE channel_id = $1 ORDER BY last_seen DESC, author_id", channelID)
	return pgx.CollectRows(rows, pgx.RowToStructByPos[member])
}

// About conta em texto o que se sabe de uma pessoa do canal, pelo nome ou id; query filtra por assunto.
func (m *Memory) About(ctx context.Context, channelID, person, query string, limit int) (string, error) {
	person = strings.TrimSpace(person)
	id := strings.Trim(person, "<@!>")
	if id == "" {
		return "", fmt.Errorf("informe o nome ou id da pessoa")
	}
	members, err := m.members(ctx, channelID)
	if err != nil {
		return "", err
	}
	if !slices.ContainsFunc(members, func(k member) bool { return k.ID == id }) {
		at := slices.IndexFunc(members, func(k member) bool {
			return slices.ContainsFunc(k.Names, func(n string) bool { return strings.EqualFold(n, person) })
		})
		if at >= 0 {
			id = members[at].ID
		}
	}
	var facts []fact
	if query = strings.TrimSpace(query); query == "" {
		facts, err = m.facts(ctx, channelID, id, limit)
	} else {
		var q searchQuery
		if q, err = m.embedQuery(ctx, query); err != nil {
			return "", err
		}
		var found []scoredFact
		found, err = m.searchFacts(ctx, channelID, id, q, limit)
		for _, f := range found {
			facts = append(facts, f.fact)
		}
	}
	if err != nil {
		return "", err
	}
	if len(facts) == 0 {
		return "(nada registrado sobre " + person + ")", nil
	}
	var kinds []string
	byKind := map[string][]string{}
	for _, f := range facts {
		if byKind[f.Kind] == nil {
			kinds = append(kinds, f.Kind)
		}
		byKind[f.Kind] = append(byKind[f.Kind], f.line())
	}
	var out []string
	for _, kind := range kinds {
		label := kindLabels[kind]
		if label == "" {
			label = kind
		}
		out = append(append(out, label+":"), byKind[kind]...)
	}
	return strings.Join(out, "\n"), nil
}

// mentioned resolve até limit pessoas citadas: as menções do Discord e depois os nomes conhecidos no texto.
func mentioned(message string, members []member, speakerID string, explicit []string, limit int) []string {
	var found []string
	for _, id := range explicit {
		if id != "" && id != speakerID && !slices.Contains(found, id) {
			found = append(found, id)
		}
	}
	message = strings.ToLower(message)
	for _, m := range members {
		if m.ID != speakerID && !slices.Contains(found, m.ID) && slices.ContainsFunc(m.Names, func(n string) bool { return hasWord(message, strings.ToLower(strings.TrimSpace(n))) }) {
			found = append(found, m.ID)
		}
	}
	return found[:min(limit, len(found))]
}

// hasWord acha word como palavra inteira: "banana" não cita a Ana.
func hasWord(s, word string) bool {
	if utf8.RuneCountInString(word) < 2 {
		return false
	}
	inWord := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsNumber(r) || r == '_' }
	for from := 0; ; {
		at := strings.Index(s[from:], word)
		if at < 0 {
			return false
		}
		start, end := from+at, from+at+len(word)
		before, _ := utf8.DecodeLastRuneInString(s[:start])
		after, _ := utf8.DecodeRuneInString(s[end:])
		if !inWord(before) && !inWord(after) {
			return true
		}
		from = end
	}
}
