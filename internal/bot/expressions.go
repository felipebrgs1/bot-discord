package bot

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/felipebrgs1/bot-discord/internal/agent"
)

const (
	maxExpressionSource = 20 << 20
	markTimeout         = 2 * time.Second
)

var (
	emoteName = regexp.MustCompile(`^\w{2,32}$`)
	emoteCode = regexp.MustCompile(`^<(a?):(\w+):(\d+)>$`)
	// emoteUse acha :nome: no texto. Código e emote já pronto casam antes, para passarem intactos.
	emoteUse = regexp.MustCompile("(?s)```.*?```|`[^`\n]*`|<a?:\\w+:\\d+>|:\\w{2,32}:")
)

// setTurn guarda a mensagem que o canal está respondendo: as tools nascem com a
// sessão e precisam saber em qual mensagem reagir e de onde tirar a imagem.
func (b *Bot) setTurn(m Message) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.turns[m.ChannelID] = m
	delete(b.marked, m.ChannelID)
}

func (b *Bot) turn(channelID string) Message {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.turns[channelID]
}

// mark reage à mensagem que o canal está respondendo, uma vez por emoji. É enfeite:
// se o Discord recusar ou demorar, a tool segue.
func (b *Bot) mark(ctx context.Context, channelID, emoji string) {
	b.mu.Lock()
	messageID, repeated := b.turns[channelID].MessageID, slices.Contains(b.marked[channelID], emoji)
	if !repeated {
		b.marked[channelID] = append(b.marked[channelID], emoji)
	}
	b.mu.Unlock()
	if repeated || messageID == "" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, markTimeout)
	defer cancel()
	if err := b.Guild.React(ctx, channelID, messageID, emoji); err != nil {
		slog.Debug("reação de tool", "canal", channelID, "erro", err)
	}
}

// emotesPrompt diz ao modelo que emotes existem. Só os nomes: id comprido ele copia errado.
func (b *Bot) emotesPrompt(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, turnMemoryTimeout)
	defer cancel()
	emotes, err := b.Guild.Expressions(ctx, false)
	if err != nil {
		slog.Warn("emotes do servidor não lidos", "erro", err)
	}
	if len(emotes) == 0 {
		return ""
	}
	return "[emotes do servidor]\nPara usar, escreva o nome entre dois-pontos, igual à lista. Só quando combinar, sem exagero.\n" + names(emotes, ":")
}

func names(list []Expression, around string) string {
	var out []string
	for _, e := range list {
		out = append(out, around+e.Name+around)
	}
	return strings.Join(out, " ")
}

// withEmotes troca :nome: pelo código que o Discord mostra como imagem.
func (b *Bot) withEmotes(ctx context.Context, reply string) string {
	if !slices.ContainsFunc(emoteUse.FindAllString(reply, -1), func(s string) bool { return s[0] == ':' }) {
		return reply
	}
	emotes, err := b.Guild.Expressions(ctx, false)
	if err != nil {
		slog.Warn("emotes do servidor não lidos", "erro", err)
		return reply
	}
	return emoteUse.ReplaceAllStringFunc(reply, func(s string) string {
		at := slices.IndexFunc(emotes, func(e Expression) bool { return s == ":"+e.Name+":" })
		if at < 0 {
			return s
		}
		if emotes[at].Animated {
			return "<a" + s + emotes[at].ID + ">"
		}
		return "<" + s + emotes[at].ID + ">"
	})
}

type expressionArgs struct {
	Action  string `json:"action" desc:"list, add, remove ou rename"`
	Kind    string `json:"kind,omitempty" desc:"emote (padrão) ou sticker"`
	Name    string `json:"name,omitempty" desc:"Nome. Emote: 2 a 32 letras sem acento, números ou _. Sticker: 2 a 30 caracteres"`
	NewName string `json:"new_name,omitempty" desc:"Só no rename: o nome novo"`
	Image   string `json:"image,omitempty" desc:"Só no add. Vazio: a imagem da mensagem (ou da respondida). 2 ou 3: a segunda ou a terceira. gerada: a que generate_image acabou de fazer. Ou um link direto de imagem, ou o código <:nome:id> de um emote de outro servidor"`
}

func (b *Bot) expressionTools(channelID string, admin bool) []agent.Tool {
	type reactArgs struct {
		Emoji string `json:"emoji" desc:"Um emoji comum ou o nome de um emote do servidor"`
	}
	emotes := agent.NewTool("emotes",
		`Cuida dos emotes e stickers do servidor: list, add, remove e rename. A imagem é ajustada sozinha ao tamanho do Discord, e GIF continua animado. Qualquer um pode adicionar; remover e renomear, só o admin. Apagar não tem volta: antes de remove, diga o que vai apagar e só chame depois que a pessoa confirmar. Se o Discord disser que não há vaga, explique que é preciso remover um ou dar boost no servidor.`,
		func(ctx context.Context, a expressionArgs) (string, error) {
			return b.editExpression(ctx, channelID, admin, a)
		})
	emotes.Ordered = true // dois add do mesmo nome ao mesmo tempo passariam os dois
	return []agent.Tool{emotes,
		agent.NewTool("react",
			"Reage à mensagem que você está respondendo. Use quando pedirem ou quando uma reação disser mais que texto; você ainda precisa responder.",
			func(ctx context.Context, a reactArgs) (string, error) {
				emoji, err := b.reaction(ctx, a.Emoji)
				if err != nil {
					return "", err
				}
				return "ok: reagiu", b.Guild.React(ctx, channelID, b.turn(channelID).MessageID, emoji)
			}),
	}
}

// reaction traduz o que o modelo escreveu para o que o Discord espera: nome:id ou o próprio emoji.
func (b *Bot) reaction(ctx context.Context, emoji string) (string, error) {
	emoji = strings.TrimSpace(emoji)
	if code := emoteCode.FindStringSubmatch(emoji); code != nil {
		return code[2] + ":" + code[3], nil
	}
	name := strings.Trim(emoji, ":")
	if !emoteName.MatchString(name) {
		return emoji, nil
	}
	e, err := b.expression(ctx, name, false)
	return e.Name + ":" + e.ID, err
}

// expression acha pelo nome; maiúscula só desempata.
func (b *Bot) expression(ctx context.Context, name string, sticker bool) (Expression, error) {
	list, err := b.Guild.Expressions(ctx, sticker)
	if err != nil {
		return Expression{}, err
	}
	var exact, similar []Expression
	for _, e := range list {
		if e.Name == name {
			exact = append(exact, e)
		} else if strings.EqualFold(e.Name, name) {
			similar = append(similar, e)
		}
	}
	if len(exact) > 0 {
		similar = exact
	}
	switch len(similar) {
	case 0:
		return Expression{}, fmt.Errorf("não existe %q; os que existem: %s", name, names(list, ""))
	case 1:
		return similar[0], nil
	}
	return Expression{}, fmt.Errorf("há %d com o nome %q; escolha pelas configurações do Discord", len(similar), name)
}

func (b *Bot) editExpression(ctx context.Context, channelID string, admin bool, a expressionArgs) (string, error) {
	kind := cmp.Or(a.Kind, "emote")
	sticker := kind == "sticker"
	if !sticker && kind != "emote" {
		return "", fmt.Errorf("kind deve ser emote ou sticker, veio %q", a.Kind)
	}
	clean := func(name string) string {
		name = strings.TrimSpace(name)
		if !sticker {
			name = strings.Trim(name, ":")
		}
		return name
	}
	valid := func(name string) error {
		if n := utf8.RuneCountInString(name); sticker && (n < 2 || n > 30) {
			return errors.New("nome de sticker tem de 2 a 30 caracteres")
		}
		if !sticker && !emoteName.MatchString(name) {
			return errors.New("nome de emote tem de 2 a 32 letras sem acento, números ou _")
		}
		return nil
	}
	name := clean(a.Name)
	switch a.Action {
	case "list":
		emotes, err := b.Guild.Expressions(ctx, false)
		if err != nil {
			return "", err
		}
		stickers, err := b.Guild.Expressions(ctx, true)
		return fmt.Sprintf("%d emotes: %s\n%d stickers: %s", len(emotes), names(emotes, ":"), len(stickers), names(stickers, `"`)), err
	case "add":
		if err := valid(name); err != nil {
			return "", err
		}
		list, err := b.Guild.Expressions(ctx, sticker)
		if err != nil {
			return "", err
		}
		if slices.ContainsFunc(list, func(e Expression) bool { return strings.EqualFold(e.Name, name) }) {
			return "", fmt.Errorf("já existe %s %q", kind, name)
		}
		data, err := b.expressionSource(ctx, channelID, a.Image)
		if err != nil {
			return "", err
		}
		image, err := b.Media.Expression(ctx, data, sticker)
		if err != nil {
			return "", fmt.Errorf("imagem não convertida: %w", err)
		}
		if err := b.Guild.AddExpression(ctx, name, sticker, image); err != nil {
			return "", err
		}
		if sticker {
			return fmt.Sprintf("ok: sticker %q criado", name), nil
		}
		return "ok: emote criado; já dá para usar :" + name + ":", nil
	case "remove", "rename":
		if !admin {
			return "", errors.New("só o admin remove ou renomeia")
		}
		next := clean(a.NewName)
		if a.Action == "rename" {
			if err := valid(next); err != nil {
				return "", err
			}
		}
		e, err := b.expression(ctx, name, sticker)
		if err != nil {
			return "", err
		}
		if a.Action == "rename" {
			return fmt.Sprintf("ok: %s %q agora é %q", kind, e.Name, next), b.Guild.RenameExpression(ctx, e, next)
		}
		return fmt.Sprintf("ok: %s %q apagado", kind, e.Name), b.Guild.RemoveExpression(ctx, e)
	}
	return "", fmt.Errorf("action deve ser list, add, remove ou rename, veio %q", a.Action)
}

// expressionSource traz a imagem que vai virar emote ou sticker.
func (b *Bot) expressionSource(ctx context.Context, channelID, source string) ([]byte, error) {
	source = strings.TrimSpace(source)
	if source == "gerada" {
		files := slices.DeleteFunc(b.Media.Pending(channelID), func(path string) bool {
			return !slices.Contains([]string{".png", ".jpg", ".jpeg", ".webp"}, filepath.Ext(path))
		})
		if len(files) == 0 {
			return nil, errors.New("não há imagem gerada nesta resposta; chame generate_image antes")
		}
		return os.ReadFile(files[len(files)-1])
	}
	url := emoteURL(source)
	if n, err := strconv.Atoi(cmp.Or(source, "1")); err == nil {
		images := b.turn(channelID).ImageURLs
		if n < 1 || n > len(images) {
			return nil, fmt.Errorf("a mensagem tem %d imagens; peça para anexar a imagem ou responder à mensagem que tem ela", len(images))
		}
		url = images[n-1]
	}
	page, err := b.Fetch.Get(ctx, url, maxExpressionSource)
	if err != nil {
		return nil, err
	}
	if !page.OK() || page.Truncated || !strings.HasPrefix(page.ContentType, "image/") {
		return nil, fmt.Errorf("o endereço não trouxe uma imagem de até 20 MB (status %d, tipo %q)", page.Status, page.ContentType)
	}
	return page.Body, nil
}

// emoteURL troca o código de um emote pelo endereço da imagem dele; o resto volta como veio.
func emoteURL(source string) string {
	code := emoteCode.FindStringSubmatch(source)
	if code == nil {
		return source
	}
	extension := ".png"
	if code[1] == "a" {
		extension = ".gif"
	}
	return "https://cdn.discordapp.com/emojis/" + code[3] + extension
}
