# Imagem do bot: o binário Go estático (make bot) sobre o Debian, com ffmpeg e yt-dlp.
# Local: make image.
FROM debian:trixie-slim

ARG TARGETARCH
ARG YTDLP_VERSION=2026.08.19

# ffmpeg: compressão do /baixar. curl e bash: tools de shell do admin. openssh-client: tool vps.
# yt-dlp: binário oficial, conferido pelo SHA-256 da release.
RUN set -eux; \
	apt-get update; \
	apt-get install -y --no-install-recommends bash ca-certificates curl ffmpeg openssh-client; \
	case "$TARGETARCH" in arm64) asset=yt-dlp_linux_aarch64 ;; amd64) asset=yt-dlp_linux ;; *) echo "arquitetura sem yt-dlp: $TARGETARCH" >&2; exit 1 ;; esac; \
	base="https://github.com/yt-dlp/yt-dlp/releases/download/$YTDLP_VERSION"; \
	curl -fsSL -o /tmp/SHA2-256SUMS "$base/SHA2-256SUMS"; \
	curl -fsSL -o "/tmp/$asset" "$base/$asset"; \
	(cd /tmp && grep " $asset\$" SHA2-256SUMS | sha256sum -c -); \
	install -m 755 "/tmp/$asset" /usr/local/bin/yt-dlp; \
	rm -rf /tmp/* /var/lib/apt/lists/*; \
	useradd --uid 1000 --create-home bot

WORKDIR /app
COPY config.yaml personality.md ./
COPY bot /usr/local/bin/bot

USER bot
CMD ["bot"]
