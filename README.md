# elmatadore-bot

Bot de Discord com IA. Conversa nos canais, lembra do que aprende, pesquisa na web
e baixa midia, com um painel web para configurar e acompanhar.

Construido sobre o SDK do pi (`@earendil-works/pi-coding-agent`), com arquitetura
hexagonal e TDD. Regras de trabalho em `AGENTS.md`.

## Funcionalidades

- Respostas com agente de IA, com gatilhos, cooldown e papeis configuraveis
- Memoria de longo prazo: blocos explicitos (tool `memory` e painel) e, com o servico de memoria, fatos e cartoes aprendidos da conversa
- Busca no historico por significado (opcional): servico em Python com LangChain e pgvector
- Ferramentas do agente: busca na web, leitura de paginas, download de midia e imagens
- Painel web: chat, logs, memorias, metricas e configuracao

## Requisitos

- [Bun](https://bun.sh) >= 1.4
- Token de bot do Discord
- `yt-dlp` (opcional, para download de midia)
- Docker e [uv](https://docs.astral.sh/uv/) (opcional, para o servico de memoria e os testes dele)

## Estrutura

Monorepo (workspaces do Bun + Turborepo):

- `apps/bot`: o bot
- `apps/web`: painel web (React + Vite) e o Worker da Cloudflare
- `apps/brain`: servico de memoria em Python (FastAPI, LangChain, Postgres com pgvector)
- `packages/api`: contrato HTTP do painel, compartilhado entre bot, Worker e painel
- `packages/tsconfig`: configuracao estrita do TypeScript

## Uso

```bash
bun install
cp .env.example .env                      # preencher DISCORD_TOKEN
bun run build                             # build do painel (servido pelo bot)
bun start
```

O `.env` e um so, na raiz: o bot e o compose da memoria leem dele.

Semear configuracao a partir de JSON:

```bash
cd apps/bot && bun scripts/seed.ts seed.json data/bot.db
```

## Personalidade

`apps/bot/personality.md` e obrigatorio: e o prompt base do bot (sem ele o bot nao sobe).
E relido a cada sessao nova, entao editar vale sem restart. As souls do painel entram
como complemento por canal. O bot nao carrega `AGENTS.md`, skills nem extensions do pi.

## Ambiente

Arquivo `.env` na raiz (modelo em `.env.example`):

| Variavel | Descricao |
|---|---|
| `DISCORD_TOKEN` | Obrigatorio. Token do bot. |
| `AGENT_MODEL` | Modelo da conversa, `provider/id` do pi (ex.: `openai-codex/gpt-6-luna`). Vazio = padrao do pi. Vale ao reiniciar. |
| `DASHBOARD_PASSWORD` | Senha do painel. |
| `DASHBOARD_PORT` | Porta do painel (padrao 8080; 0 desliga). |
| `DASHBOARD_HOST` | Host do painel (padrao `127.0.0.1`). |
| `BOT_DB` | Caminho do SQLite (padrao `apps/bot/data/bot.db`). |
| `YTDLP_BIN` | Caminho do binario do yt-dlp. |
| `CODEX_IMAGE_MODEL` | Modelo de chat que chama o GPT Image na tool `generate_image` (padrao `gpt-5.5`). Usa a assinatura do ChatGPT: exige `/login` do openai-codex no pi. |
| `AGENT_ALLOW_PRIVATE` | `1` libera hosts privados nas ferramentas web (so para teste local). |
| `OPENROUTER_API_KEY` | Imagem (`generate_image`, `/gerar`) e embeddings do servico de memoria. |
| `BRAIN_URL` | Onde o bot acha o servico de memoria (ex.: `http://127.0.0.1:8000`). Vazio = so a busca por palavra do SQLite. |
| `BRAIN_API_KEY` | Chave entre o bot e o servico (minimo 16 caracteres). Obrigatoria com `BRAIN_URL`. |
| `BRAIN_DB_PASSWORD` | Senha do Postgres do compose. |
| `BRAIN_EMBEDDINGS_MODEL`, `BRAIN_EMBEDDINGS_DIMENSIONS` | Modelo de embeddings no OpenRouter e a dimensao dele (padrao `perplexity/pplx-embed-v2-context-0.6b`, 1024). |
| `BRAIN_BIND`, `BRAIN_PORT` | Onde o compose expoe o servico (padrao `127.0.0.1:8000`). |

## Memoria (apps/brain)

Opcional. O bot copia o historico dos canais para o servico, que corta a conversa em
episodios e indexa cada um por significado (embedding) e por palavra. A tool
`search_history` passa a achar "raiva no jogo de tiro" em "ficou puto no Valorant".
Com o servico fora do ar o bot volta sozinho para a busca por palavra.

O servico tambem e a unica fonte de memoria aprendida: extrai fatos de cada pessoa e do grupo
(piadas internas, combinados, eventos) e as correcoes feitas ao bot (licoes), e gera os cartoes
que entram no prompt. O bot nao tem mais revisao de memoria em segundo plano. **Sem `BRAIN_URL`
o bot responde normalmente, mas nao aprende nada sozinho**: so a tool `memory` e o painel escrevem
nos blocos de memoria.

Migrar os blocos antigos (uma vez, idempotente; os blocos ficam como estao):

```bash
cd apps/bot && bun scripts/export-blocks.ts
```

```bash
docker compose up -d --build        # na raiz: Postgres com pgvector + servico
```

Preencher antes no `.env`: `BRAIN_DB_PASSWORD`, `BRAIN_API_KEY`, `OPENROUTER_API_KEY` e,
para o bot, `BRAIN_URL`. O historico antigo sobe sozinho aos poucos depois que o bot liga.
A porta fica so em `127.0.0.1`; com o bot em outra maquina use um tunel ou proxy com TLS.

## Desenvolvimento

```bash
bun run check               # tsc em todos os pacotes; ruff e pyright no brain
bun run test                # testes de todos os pacotes (pytest no brain, sem Docker)
bun run dev                 # painel em modo dev (vite, proxy /api para :8080)
```

Os testes TypeScript usam `bun:test`; o `apps/brain` usa pytest (`uv run pytest -m integration`
roda os testes contra um Postgres em container).

Atualizar o pi: subir `@earendil-works/pi-ai` e `@earendil-works/pi-coding-agent` juntos
para a mesma versao em `apps/bot/package.json`, `bun install`, `bun run check && bun run test`.

## Licenca

MIT
