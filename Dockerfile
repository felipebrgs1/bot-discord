# Imagem do bot: binário Go estático sobre o Debian, com ffmpeg e yt-dlp.
FROM golang:1.27.5-trixie AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd cmd
COPY internal internal
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /bot ./cmd/bot

FROM debian:trixie-slim

ARG TARGETARCH
ARG YTDLP_VERSION=2026.08.19

# ffmpeg: compressão do /baixar. curl e bash: tools de shell do admin.
# yt-dlp: binário oficial, conferido pelo SHA-256 da release.
RUN set -eux; \
	apt-get update; \
	apt-get install -y --no-install-recommends bash ca-certificates curl ffmpeg; \
	case "$TARGETARCH" in arm64) asset=yt-dlp_linux_aarch64 ;; amd64) asset=yt-dlp_linux ;; *) echo "arquitetura sem yt-dlp: $TARGETARCH" >&2; exit 1 ;; esac; \
	base="https://github.com/yt-dlp/yt-dlp/releases/download/$YTDLP_VERSION"; \
	curl -fsSL -o /tmp/SHA2-256SUMS "$base/SHA2-256SUMS"; \
	curl -fsSL -o "/tmp/$asset" "$base/$asset"; \
	(cd /tmp && grep " $asset\$" SHA2-256SUMS | sha256sum -c -); \
	install -m 755 "/tmp/$asset" /usr/local/bin/yt-dlp; \
	rm -rf /tmp/* /var/lib/apt/lists/*; \
	useradd --uid 1000 --create-home bot

COPY --from=build /bot /usr/local/bin/bot
WORKDIR /app
COPY personality.md .

USER bot
CMD ["bot"]
