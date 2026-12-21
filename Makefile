.PHONY: bot check image run test

# Binário estático, igual ao da imagem.
bot:
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bot ./cmd/bot

image: bot
	docker build -t elmatadore-bot .

check:
	@test -z "$$(gofmt -l .)" || { gofmt -l .; exit 1; }
	go vet ./...

# Os testes usam um Postgres descartável em container.
test:
	docker run --rm -d --name elmatadore-test-db -e POSTGRES_PASSWORD=t -p 127.0.0.1:55433:5432 pgvector/pgvector:1.0.0-pg18 >/dev/null
	trap 'docker stop elmatadore-test-db >/dev/null' EXIT; \
	until docker exec elmatadore-test-db pg_isready -h 127.0.0.1 -U postgres -q; do sleep 1; done; \
	TEST_DATABASE_URL=postgres://postgres:t@127.0.0.1:55433/postgres go test ./...

run:
	set -a; . ./.env; set +a; go run ./cmd/bot
