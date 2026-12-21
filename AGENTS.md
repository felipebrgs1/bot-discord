# elmatadore-bot

Bot de Discord em Go: um binário e um Postgres com pgvector. Usado por um grupo fechado de amigos.

## Estrutura

```
cmd/bot/            main: lê o config.yaml e o ambiente, monta as peças, sobe e desliga; subcomando backfill
internal/
  discord/          gateway, slash commands e entrega das respostas
  bot/              o que o modelo vê (persona.go), fila de respostas (reply.go), tools (tools.go),
                    blocos de memória (blocks.go), cutucão (nudge.go), comandos (commands.go)
  agent/            laço do agente: sessões por canal, rodadas de tools, tools de shell do admin (host.go)
  llm/              cliente do OpenRouter: chat, JSON, embeddings e imagem
  memory/           memória de longo prazo: episódios, fatos, cartões, busca híbrida
  store/            histórico, configuração, souls e blocos de memória
  media/            outbox, yt-dlp, ffmpeg e anexos
  web/              fetcher com guarda de SSRF e pesquisa (Tavily, Firecrawl)
  games/            Skidrow e Steam
  judge/            decisões pelo TypeSafe (choose, yes_or_no)
  text/             corte e divisão de texto
  pgtest/           banco descartável para os testes
config.yaml         configuração sem segredos; os padrões ficam só aqui
personality.md      prompt base do bot
deploy/             chart Helm e Argo CD
```

Imports seguem numa direção: `discord -> bot -> (agent, memory, store, web, media, games, judge) -> llm, text`. Só `cmd/bot` lê o ambiente e o `config.yaml`.

### Regras de desenho

- Sem camada de portas e adapters. Pacote por assunto, tipos concretos.
- Interface só quando um teste precisa trocar a peça ou há mais de uma implementação; pequena e declarada em quem usa (`bot.Memory`, `agent.Model`).
- Função ou pacote novo precisa de um uso real hoje. Helper de um uso só: inline.
- Dependência nova precisa de motivo; a biblioteca padrão vem primeiro.

### Como as partes se encaixam

- **Turno do agente** (`agent.Turn`): `Text` fica na conversa; `Context` (memória de quem fala, conversa recente) vale só naquele turno. O prompt de sistema é montado quando a sessão nasce e fica congelado enquanto ela vive.
- **Canal:** uma resposta por vez, na ordem de chegada (`bot.Submit`). O `agent` conta com isso.
- **Anexos:** toda mídia vai para o outbox do canal e segue com a próxima resposta (`media.Deliver`).
- **Banco:** `store` é dono do que não se refaz (`messages`, `members`, configuração, souls, blocos); `memory` é dono do que deriva do histórico (episódios, fatos, cartões). O `seq` da mensagem é a referência dos episódios: nunca renumerar. Os blocos são só memória explícita, escrita pela tool `memory`.
- **Esquemas:** `store/schema.sql` e `memory/schema.sql`, nessa ordem, são idempotentes e rodam a cada subida. Trocar o modelo de embedding por um de outra dimensão exige recriar `episodes` e `facts`.
- **Tool nova:** `agent.NewTool` com uma struct de argumentos (`json` e `desc` viram o esquema; `omitempty` é opcional) na lista de `bot/tools.go`. Erro devolvido vira texto para o modelo.

## Estilo

- Respostas curtas e diretas. Sem emojis em código, commits ou docs.
- Pergunta do usuário: responder antes de editar.
- Feedback do usuário: dizer se concorda ou discorda antes de mudar algo.
- Design ou bug não trivial: problema, exemplo concreto, solução.
- Identificadores em inglês. Comentários, docs e commits em português.
- Comentário explica o porquê, não o que a linha faz.

## Testes (TDD)

Código de produção nasce de um teste que falhou antes.

1. **Red:** teste do comportamento, falhando pelo motivo certo.
2. **Green:** o mínimo para passar.
3. **Refactor:** limpar com os testes verdes.

- Bug: primeiro um teste que o reproduz; depois o fix.
- Teste descreve comportamento, não implementação.
- Sem rede, Discord, LLM ou relógio reais. HTTP: `httptest` ou `RoundTripper` falso. Banco: `pgtest.New`, um por teste. Tempo: `testing/synctest` ou `Now` injetado. Fakes escritos à mão, no `_test.go` do pacote.
- `make test` sobe um Postgres descartável em container. Num `go test` sem `TEST_DATABASE_URL`, os testes que usam banco são pulados.
- Ao fim de cada tarefa: `make check` e `make test` verdes.

## Deploy

GitOps: push no `main` é o deploy. O workflow roda os testes, publica a imagem e avança o branch `deploy`; o Argo CD no k3s da VPS aplica `deploy/chart`. Detalhes e segredos em `deploy/README.md`.

- Mudança de infra é mudança em `deploy/chart`, nunca `kubectl` à mão: o Argo desfaz.
- Configuração nova: `cmd/bot/config.go` e `config.yaml` (público, vai na imagem). Segredo novo: `cmd/bot/config.go`, `.env.example` e o Secret do servidor.
- `compose.yaml` é só para desenvolvimento local.

## Git

- Commit só quando o usuário pedir.
- Stage por caminho explícito. Nunca `git add -A`, `git reset --hard`, `git push --force`, `--no-verify`.
- Mensagem: `tipo(escopo): descrição`, tipos `feat|fix|refactor|test|docs|chore`.
- Segredos (`.env`, tokens) nunca entram no git: o repositório é público.
- Mudança de dependência: dizer o que mudou e por quê. Perguntar antes de remover funcionalidade que parece intencional.
