# elmatadore-bot

Bot de Discord sobre o SDK do pi (`@earendil-works/pi-coding-agent`), com um servico de memoria em Python (LangChain + pgvector). Arquitetura hexagonal, TDD obrigatorio.

## Monorepo

Workspaces do Bun orquestrados pelo Turborepo. O `apps/brain` e Python (uv); o `package.json` dele so liga `check` e `test` ao turbo.

```
apps/
  bot/        o bot (hexagonal, abaixo). Caminhos `src/...` deste arquivo sao relativos a apps/bot.
  web/        painel React (Vite) + worker.ts (Cloudflare: login e proxy de /api)
  brain/      servico de memoria em Python: episodios de conversa com busca hibrida (secao propria abaixo)
packages/
  api/        contrato HTTP do painel: so tipos, importados pelo bot, pelo worker e pelo front
  tsconfig/   base estrita compartilhada (base.json)
```

- Mudou uma rota ou resposta do painel: muda primeiro `packages/api`, depois servidor (`apps/bot/src/adapters/in/http-panel`) e front. O `check` pega o lado que ficou para tras.
- Nenhum app importa outro app. Codigo compartilhado vira pacote em `packages/`.
- Do ponto de vista do bot, `@elmatadore/api` e um pacote externo: so `adapters` importam.

### Painel (apps/web)

```
src/
  lib/        logica pura com teste: cliente da API (fetch injetado), SSE, filtros, formatacao, nav
  app/        App, login, contexto da API
  features/   uma pasta por tela: chat, memory, logs, metrics, config
  components/ ui/ (shadcn), shell/ (trilho, cabecalho, barra de status) e primitivas
  hooks/      polling, hash, atalhos
```

- Regra de tela nasce em `lib/` com teste (`bun:test`, sem DOM). Componente so liga estado e `lib`.
- O cliente recebe `fetch` por parametro; teste usa fetch falso escrito a mao. Proibido stub de `globalThis.fetch`.
- Cor so por token de `index.css` (tema escuro e o padrao); nada de hex em componente.

### Memoria (apps/brain)

Problema: mensagem solta com busca por palavra nao acha "aquela vez que o Bruno rageou no jogo de tiro". Solucao: o bot copia o historico para este servico, que corta a conversa em episodios (trechos que fecham no silencio), indexa cada um com embedding + texto e responde busca hibrida.

```
src/brain/
  domain/        episodes.py (Message, Episode, segment()), facts.py (Fact, validate_candidates, apply_decision; dono pessoa, `group:<canal>` ou `bot`),
                 profiles.py (Profile, should_refresh, compose_group_card), context.py (assemble, extract_mentioned_ids)
  application/   ports.py, ingest.py, search.py, learn.py (LearnFromEpisode, LearnWorker), about_member.py,
                 refresh_profiles.py (RefreshProfiles: cartoes de pessoa e do grupo), turn_context.py (TurnContext),
                 group_profile.py (cartao do grupo), import_facts.py (fatos legados dos blocos do bot)
  adapters/      api.py (FastAPI), postgres.py (SQL + PGVectorStore), embeddings.py, llm.py,
                 retrievers.py (FactRetriever, EpisodeRetriever), pipeline/learn_graph.py (LangGraph)
  settings.py    unico lugar que le o ambiente (BRAIN_*)
  main.py        composition root (HTTP + sweep + worker de aprendizado e perfis)
  backfill_facts.py  carga inicial de episodios antigos na fila de fatos
tests/           fakes.py, contracts.py (mesma suite no fake e no Postgres), integration/ (Docker)
```

- Mesmas regras do bot: setas de import para dentro, TDD, fakes escritos a mao, tempo por `clock` injetado.
- LangChain, SQLAlchemy, FastAPI e httpx so em `adapters` e `main`. `domain` e `application` usam so a biblioteca padrao.
- `uv run pytest` nao usa rede nem Docker. Adapter do Postgres roda as suites de contrato com `-m integration` (container `pgvector/pgvector` via testcontainers). Mexeu em `adapters/postgres.py` ou `main.py`: rodar a integracao.
- Embedding em teste: `DeterministicFakeEmbedding` do LangChain ou `httpx.MockTransport`. Nunca o provedor real.
- Contrato HTTP entre bot e servico: `apps/brain/src/brain/adapters/api.py` e `apps/bot/src/adapters/out/brain/brain-client.ts`. Mudou um, muda o outro e o servidor falso do teste do cliente.
- A memoria derivada da conversa mora so aqui (fatos de pessoa, do grupo `group:<canal>` e licoes do dono `bot`, mais os cartoes). O bot nao tem revisao em segundo plano: os blocos do SQLite (`memory_blocks`) sao so memoria explicita, escrita pela tool `memory` e pelo painel. `Persona.systemPromptFor` junta soul + guias + bloco do grupo + cartao do grupo (`GET /v1/channels/{id}/profile`, porta `GroupProfile`). Migracao dos blocos antigos: `cd apps/bot && bun scripts/export-blocks.ts` (fatos `source: legacy`, idempotente).
- Esquema do banco: migracoes append-only em `adapters/postgres.py`. A tabela `episodes` e do PGVectorStore; trocar o modelo de embedding por um de outra dimensao exige recria-la.

## Estilo

- Respostas curtas e diretas. Sem emojis em codigo, commits ou docs.
- Pergunta do usuario: responder antes de editar.
- Feedback do usuario: dizer se concorda ou discorda antes de mudar algo.
- Design ou bug nao trivial: problema, exemplo concreto, solucao.
- Identificadores em ingles. Comentarios, docs e commits em portugues.

## TDD (obrigatorio)

Todo codigo de producao nasce de um teste que falhou antes.

1. **Red:** escrever o teste do comportamento. Rodar e ver falhar pelo motivo certo (nao por erro de import ou de digitacao).
2. **Green:** o minimo de codigo para passar.
3. **Refactor:** limpar com os testes verdes. Rodar de novo.

Regras:

- Bug: primeiro um teste que reproduz o bug e falha; depois o fix.
- Nao existe "teste depois". Se o codigo foi escrito sem teste, apagar e refazer pelo ciclo.
- Mudanca so de refactor nao muda testes de comportamento. Se precisou mudar, era mudanca de comportamento.
- Teste descreve comportamento, nao implementacao. Nomes em frases: `it("ignora mensagens de bots")`.
- Testes usam `bun:test`. Proibido `mock.module`/`vi.mock` e stub de global (inclusive `globalThis.fetch`): dependencias entram por porta e sao trocadas por fakes escritos a mao.
- Testes nao usam rede, Discord real, LLM real nem o relogio real. Tempo entra pela porta `Clock`.
- Ao final de cada tarefa: `bun run check` e `bun run test` na raiz verdes (todos os pacotes), saida completa, sem warnings.

Onde testar cada camada:

| Camada | Tipo de teste | Dependencias no teste |
|---|---|---|
| `domain` | unitario puro | nenhuma |
| `application` | unitario do caso de uso | fakes das portas (`src/test-support/fakes/`) |
| `adapters/out` | contrato da porta + integracao | SQLite `:memory:`, servidor `node:http` local, fixtures em disco |
| `adapters/in` | traducao entrada -> caso de uso | objetos simples no formato do Discord/HTTP + casos de uso com fakes |
| `main` | smoke de montagem | fakes onde houver rede |

**Teste de contrato:** porta de saida com estado (stores, outbox, fetcher) tem uma suite em `src/application/ports/<porta>.contract.ts` que recebe uma fabrica. A mesma suite roda contra o fake e contra o adapter real. Assim o fake nao mente.

**Adapter de rede:** nunca rede real. O adapter recebe `fetch` injetado (`HttpPageFetcher`, `TavilySearch`, `FirecrawlSearch`, `OpenRouterImageGenerator`, `TypeSafeJudge`, `TseElectionResults`, `SteamGameLibrary`, `BrainClient`) ou a porta `PageFetcher` (`SkidrowCatalog`), e o teste usa `FakePageFetcher` com rotas por regex. Processo externo (yt-dlp) e testado com binario falso em pasta temporaria.

**Sessao do pi:** o que vai ao modelo e testado com a sessao real do SDK e o provedor falso dele (`fauxProvider`, ver `adapters/out/pi-agent/turn-history.test.ts`). Stub de `AgentSession` nao prova nada sobre o historico: a sessao monta o contexto a partir do `SessionManager`, e reescrever `agent.state.messages` nao tem efeito. Para mudar o que e reenviado, usar o evento `context` (extensao inline).

```ts
// src/application/ports/memory-store.contract.ts
export function memoryStoreContract(make: () => MemoryStore) {
  it("busca so no escopo do canal", async () => { ... });
}
// src/adapters/out/sqlite/memory-store.test.ts
memoryStoreContract(() => new SqliteMemoryStore(openDatabase(":memory:")));
// src/test-support/fakes/memory-store.test.ts
memoryStoreContract(() => new FakeMemoryStore());
```

## Arquitetura hexagonal

Problema que resolve: com Discord, painel, tools do agente e agendador chamando as mesmas regras, cada entrada nova duplicaria regra e cada teste precisaria simular a tecnologia inteira. Solucao: regras no centro, tecnologia na borda, ligadas por interfaces (portas).

```
src/
  domain/          regras puras: settings, roles, trigger, cooldown, reply-split,
                   memory (blocos com teto, edicao, turno), soul, game, media-policy,
                   html-text, http-url, image, media-quality (teto de anexo, video, nome seguro), message, turn, swarm,
                   idle-nudge (cutucao de canal parado), verdict (escolha, sim ou nao),
                   text-file (anexo de texto), election (apuracao de presidente),
                   steam (link de perfil e resumo da biblioteca do /recomendar)
  application/
    ports/         interfaces das portas de saida + suites de contrato
    *.ts           casos de uso: ReplyToMessage, TextCommands, Persona, MessageLog,
                   AgentMemory, Recall, AboutMember, FeedMemory, ExportBlocks, WebResearch, SearchGames, DownloadMedia,
                   FitAttachment, DownloadImages, ReadTextFiles, GenerateImage, ImagePromptWriter, OutboxDelivery, WebChat, Swarm, Panel,
                   IdleNudge, NudgeControl, Decide, ElectionWatch, ElectionControl, RecommendGames
  adapters/
    in/            discord (gateway, anexos, /lista, /baixar, /gerar, /recomendar, /cutucar, /apuracao, ReplyTarget), http-panel,
                   pi-tools (tools do agente), scheduler (laco de tick)
    out/           sqlite, pi-agent, web (fetcher e file-downloader, guarda SSRF, busca Tavily/Firecrawl, Skidrow),
                   ffmpeg (compressor de video),
                   brain (servico de memoria), codex (GPT Image pela assinatura),
                   openrouter (imagem do /gerar), typesafe (decisao do choose/yes_or_no), tse (resultado da eleicao),
                   steam (biblioteca de jogos do /recomendar), ytdlp,
                   fs (outbox), log, clock
  main/            compose.ts (composition root) e run.ts (le .env e sobe)
  test-support/    fakes das portas + teste de arquitetura
```

### Regra de dependencia

As setas de import so apontam para dentro:

```
main -> adapters -> application -> domain
```

- Todo arquivo de `src/` esta numa dessas camadas (ou em `test-support`).
- `domain` nao importa nada fora de `domain`. Sem `node:*`, sem npm.
- `application` importa so `domain` e `application`. Sem `node:*`, sem `discord.js`, sem `@earendil-works/*`, sem `node:sqlite`.
- `adapters` importam `application` e `domain`, nunca outro adapter (nem nos testes). Codigo compartilhado entre adapters vai para `application` (se for regra) ou para um modulo do proprio adapter.
- So `main` conhece todos os adapters e le o ambiente (`process.env`, `.env`).
- Tipos do pi, do discord.js e do SQLite nao atravessam a borda. O adapter traduz para tipos do dominio.

`src/test-support/architecture.test.ts` verifica essas regras lendo os imports. Se ele falha, a correcao e mover codigo, nunca afrouxar o teste.

### Portas

- **Porta de entrada:** o caso de uso em si (classe em `application/`). Adapters de entrada so traduzem e chamam.
- **Porta de saida:** interface em `application/ports/`, nomeada pela capacidade, nao pela tecnologia: `MemoryStore`, nao `SqliteMemory`.
- Uma porta por capacidade, pequena. Leitura do painel e escrita da memoria sao portas separadas (`MemoryAdmin`, `MemoryStore`), mesmo com um adapter implementando as duas.
- Turno do agente em duas partes (`ChatRequest`): `text` fica na conversa (quem fala e o que disse); `context` vale so naquele turno (memoria de quem fala, conversa recente) e o adapter nao o reenvia nos seguintes.
- O pi e um adapter como outro qualquer: `adapters/out/pi-agent` implementa `ChatAgent`, `ChatSessions` e `SubAgents` (sessoes efemeras do `/swarm`); `adapters/in/pi-tools` expoe casos de uso como tools do agente (`defineTool`).

Portas de saida: `ChatAgent`, `ChatSessions`, `Clock`, `ConfigStore`, `ElectionResults`, `EpisodeSearch`, `FileDownloader`, `GameCatalog`, `GameLibrary`, `GroupProfile`, `HistorySearch`, `HostGuard`, `ImageGenerator`, `Judge`, `LegacyFactImport`, `LogFeed`, `Logger`, `MediaCompressor`, `MediaDownloader`, `MemberKnowledge`, `MemoryAdmin`, `MemoryStore`, `MessageFeed`, `MessageStore`, `MetricsQuery`, `MetricsSink`, `Outbox`, `PageFetcher`, `SoulStore`, `SubAgents`, `TurnContext`, `WebSearch`.

### Nova porta ou adapter (roteiro)

1. Teste do caso de uso com fake da porta (red).
2. Interface da porta em `application/ports/` + fake em `test-support/fakes/`.
3. Caso de uso (green).
4. Suite de contrato da porta; rodar contra o fake.
5. Adapter real; rodar a mesma suite de contrato contra ele.
6. Ligar em `main/compose.ts` e cobrir no teste de montagem (`main/compose.test.ts`).

## Codigo

- TypeScript estrito. Sem `any`; se for inevitavel, comentar o motivo.
- Imports so no topo. Sem `await import()` nem `import("pkg").Type`.
- Import entre pastas pelo alias `@/` (= `src/`, nos dois apps): `@/domain/memory.ts`, nunca `../`. Relativo so `./`, na mesma pasta ou abaixo. O teste de arquitetura barra `../` no bot.
- So sintaxe apagavel (`erasableSyntaxOnly`): sem `enum`, `namespace`, parameter properties. Campos explicitos + atribuicao no construtor.
- `tsconfig.json` e estrito (`noUncheckedIndexedAccess`, `noPropertyAccessFromIndexSignature`, `noUnused*`...). Nao afrouxar flag para passar no check.
- APIs do Bun (`Bun.*`, `bun:sqlite`) so em `adapters` e `main`.
- Ambiente (`process.env`, `.env`) so em `main`; o resto recebe valores por construtor. O `.env` e um so, na raiz do repositorio: o bot e o `compose.yaml` da memoria leem dele.
- Helper de uma linha com um so uso: inline.
- Tipos de libs externas: conferir em `node_modules`, nao adivinhar.
- Perguntar antes de remover funcionalidade que parece intencional.
- Sem compatibilidade retroativa, a menos que pedida.

## Comandos

Runtime, gerenciador de pacotes e test runner: Bun. O Bun roda o `.ts` direto, sem build.

Na raiz (turbo roda em todos os pacotes):

```bash
bun install
bun run check                      # tsc --noEmit em cada pacote (TypeScript 7); ruff + pyright no brain
bun run test                       # bun test em cada pacote; pytest (sem Docker) no brain
bun run build                      # build do painel (apps/web/dist)
bun run dev                        # painel em modo dev (vite, proxy /api -> :8080)
bun start                          # sobe o bot (apps/bot)
```

Dentro de um pacote:

```bash
cd apps/bot && bun test src/caminho.test.ts
cd apps/bot && bun test -t "nome do teste"
cd apps/web && bun test
cd apps/brain && uv run pytest tests/test_ingest.py
cd apps/brain && uv run pytest -m integration    # Postgres com pgvector em container (precisa de Docker)
docker compose up -d --build                     # na raiz: sobe a memoria (db + brain) com o .env da raiz
```

- Script ad-hoc: arquivo temporario, rodar, apagar.

## Deploy

GitOps: push no `main` e o deploy. O workflow roda check e test, publica as imagens e avanca o branch `deploy`; o Argo CD no k3s da VPS aplica `deploy/chart`. Detalhes, segredos e operacao em `deploy/README.md`.

- Mudanca de infra (recursos, variaveis nao secretas, volumes) e mudanca em `deploy/chart`, nunca `kubectl` a mao: o Argo desfaz.
- Variavel nova no bot ou no brain: `.env.example`, e se o pod precisar dela, o Secret do servidor (ver `deploy/README.md`).
- `compose.yaml` e so para desenvolvimento local da memoria.

## Dependencias

- Versoes exatas. `@earendil-works/pi-ai` e `@earendil-works/pi-coding-agent` sempre na mesma versao.
- Mudanca de dependencia ou lockfile e codigo revisado: dizer o que mudou e por que.
- Atualizar o pi: subir as duas versoes em `apps/bot/package.json`, `bun install`, `bun run check && bun run test`, ler o CHANGELOG do pi no intervalo.
- O Bun nao roda scripts de lifecycle de dependencias fora de `trustedDependencies`. Adicionar la so com revisao.
- Python (`apps/brain`): versoes exatas no `pyproject.toml`, `uv.lock` versionado, `uv sync` depois de mudar. API de lib (LangChain muda rapido): conferir no pacote instalado em `.venv`, nao adivinhar.

## Git

- Commit so quando o usuario pedir.
- Stage por caminho explicito. Nunca `git add -A`, `git reset --hard`, `git push --force`, `--no-verify`.
- Mensagem: `tipo(escopo): descricao`, tipos `feat|fix|refactor|test|docs|chore`. Ex.: `refactor(memory): extrai porta MemoryStore`.
- Segredos (`.env` na raiz, tokens) e `data/` (em `apps/bot/`) nunca entram no git.
