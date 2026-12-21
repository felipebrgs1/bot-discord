# elmatadore-bot

Bot de Discord com IA, em Go. Conversa nos canais, lembra do que aprende, pesquisa
na web, baixa vídeo e gera imagem. Um binário só; regras de trabalho em `AGENTS.md`.

## O que faz

- Responde quando é mencionado ou respondido, com um agente que usa tools: pesquisa na web, leitura de página, download de vídeo, imagem, histórico, memória, jogos e decisões. O admin ganha também o shell de onde o bot roda e, por SSH, o do servidor (tool `vps`).
- Lembra: blocos explícitos do grupo e de cada pessoa (tool `memory`) e fatos e cartões aprendidos da conversa.
- Acha conversa antiga por significado ou por palavra.
- Puxa assunto em canal parado.
- Manda notícias de jogos todo dia às 9h (`news` no `config.yaml`).
- Marca a mensagem com o que está usando para responder: ☁️ imagem, 🌐 web, 🎬 vídeo, 🧠 memória, 📜 histórico, 🎮 jogos, ⚖️ decisão, 💻 shell do bot, 🖥️ VPS.
- Usa os emotes do servidor, reage a mensagens e cria emotes e stickers a partir de imagem. Remover e renomear é só do admin.

| Comando | O que faz |
|---|---|
| `/lista` | Procura um jogo no Skidrow; botões 1/2/3 trazem o magnet |
| `/baixar` | Vídeo por link (X, TikTok, Instagram, Twitch, Kick) ou anexo, em até 20 MB |
| `/gerar` | Gera uma imagem; cada pessoa tem 3 por dia, contando as pedidas na conversa (`images` no `config.yaml`) |
| `/recomendar` | Indica jogos a partir de um perfil da Steam |
| `/cutucar` | Liga, desliga e ajusta o puxa-assunto (admin) |
| `!pesquisar <assunto>` | Pesquisa na web e responde com resumo e links |
| `!noticias` | Manda as notícias de jogos agora |
| `!cutucar`, `!soul [nome]`, `!souls` | Puxa assunto agora; troca ou lista as mentes do bot (admin) |

## Rodar

Precisa de Go (versão no `go.mod`), de Docker para o Postgres e, para vídeo, de `yt-dlp` e `ffmpeg`.

```bash
cp .env.example .env     # preencher DISCORD_TOKEN, OPENROUTER_API_KEY e o banco
docker compose up -d     # Postgres
make run
```

No portal do Discord, ligar o "Message Content Intent".

O `.env` guarda só segredos. O resto (modelos, canais, memória) fica no `config.yaml`, que vai no git.

`personality.md` é obrigatório: é o prompt base do bot. É relido a cada conversa nova.

Conversas que nunca passaram pelo aprendizado entram na fila com
`bot backfill -channel <id> -limit 50`.

## Desenvolver

```bash
make check      # gofmt e go vet
make test       # testes, com um Postgres descartável em container
```

Deploy: push no `main`. Ver `deploy/README.md`.

## Licença

MIT
