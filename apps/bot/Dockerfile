# Imagem do bot. Contexto: a raiz do repositorio (workspaces do Bun).
#   docker build -f apps/bot/Dockerfile -t bot .
# O Bun roda o .ts direto; o unico build e o do painel (apps/web/dist).
FROM oven/bun:1.4.2-slim

ARG TARGETARCH
ARG YTDLP_VERSION=2026.08.19

# ffmpeg: compressao do /baixar e reducao de imagem. yt-dlp: binario oficial, conferido pelo SHA-256 da release.
RUN set -eux; \
	apt-get update; \
	apt-get install -y --no-install-recommends ca-certificates curl ffmpeg; \
	case "$TARGETARCH" in arm64) asset=yt-dlp_linux_aarch64 ;; amd64) asset=yt-dlp_linux ;; *) echo "arquitetura sem yt-dlp: $TARGETARCH" >&2; exit 1 ;; esac; \
	base="https://github.com/yt-dlp/yt-dlp/releases/download/$YTDLP_VERSION"; \
	curl -fsSL -o /tmp/SHA2-256SUMS "$base/SHA2-256SUMS"; \
	curl -fsSL -o "/tmp/$asset" "$base/$asset"; \
	(cd /tmp && grep " $asset\$" SHA2-256SUMS | sha256sum -c -); \
	install -m 755 "/tmp/$asset" /usr/local/bin/yt-dlp; \
	rm -rf /tmp/* /var/lib/apt/lists/*

WORKDIR /app

# Dependencias primeiro: a camada so muda quando um package.json ou o lockfile muda.
COPY package.json bun.lock turbo.json ./
COPY apps/bot/package.json apps/bot/
COPY apps/web/package.json apps/web/
COPY packages/api/package.json packages/api/
COPY packages/tsconfig/package.json packages/tsconfig/
RUN bun install --frozen-lockfile

COPY packages packages
COPY apps/web apps/web
COPY apps/bot apps/bot
RUN bun run build

# Estado fica fora da imagem: /data (volume) guarda o SQLite e o diretorio do pi.
RUN mkdir -p /data apps/bot/outbox && chown bun:bun /data apps/bot/outbox
ENV NODE_ENV=production \
	BOT_DB=/data/bot.db \
	PI_CODING_AGENT_DIR=/data/pi-agent \
	YTDLP_BIN=/usr/local/bin/yt-dlp

USER bun
WORKDIR /app/apps/bot
CMD ["bun", "src/main/run.ts"]
