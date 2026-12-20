#!/usr/bin/env bash
# Lado do servidor do deploy: leva o clone ate o commit pedido, instala
# dependencias, builda o painel, instala a unit do systemd, sobe o servico de
# memoria (Docker) e reinicia o bot.
#
# Quem chama:
# - o workflow .github/workflows/deploy.yml, por uma chave SSH presa a este
#   script (command= no authorized_keys). O unico dado que o cliente manda e o
#   SHA do commit, que chega em SSH_ORIGINAL_COMMAND.
# - voce, pelo seu SSH: `bot-discord/deploy/remote.sh` leva ao origin/main.
#
# O repositorio e publico e o log do workflow tambem: chamado pelo workflow,
# este script nao imprime log do bot nem do servico de memoria.

set -euo pipefail

SERVICE="elmatadore-bot"
UNIT="deploy/$SERVICE.service"

# O corpo fica numa funcao para o bash ler o arquivo inteiro antes de executar:
# o pull troca este arquivo no meio do caminho.
main() {
	export PATH="$HOME/.bun/bin:$PATH"
	cd "$(dirname "$0")/.."
	local from_ci=0
	[[ -n "${SSH_ORIGINAL_COMMAND:-}" ]] && from_ci=1

	if [[ "${1:-}" != "--pulled" ]]; then
		local sha="${SSH_ORIGINAL_COMMAND:-}"
		if [[ -n "$sha" && ! "$sha" =~ ^[0-9a-f]{40}$ ]]; then
			echo "pedido recusado: esperava o SHA do commit" >&2
			exit 1
		fi
		# O bot roda direto desta arvore: trabalho editado aqui e nao commitado esta em
		# producao e so existe aqui. O pull nao pode passar por cima dele.
		if [[ -n "$(git status --porcelain)" ]]; then
			echo "o clone do servidor tem trabalho nao commitado; leve para o main antes do deploy:" >&2
			git status --short >&2
			exit 1
		fi
		git fetch -q origin main
		sha="${sha:-$(git rev-parse origin/main)}"
		if ! git merge-base --is-ancestor "$sha" origin/main; then
			echo "commit $sha nao esta no main" >&2
			exit 1
		fi
		git merge -q --ff-only "$sha"
		# O resto roda com a versao recem-puxada deste script.
		exec bash deploy/remote.sh --pulled
	fi

	bun install --frozen-lockfile
	bun run build

	if ! sudo cmp -s "$UNIT" "/etc/systemd/system/$SERVICE.service"; then
		sudo install -m 644 "$UNIT" "/etc/systemd/system/$SERVICE.service"
		sudo systemctl daemon-reload
		echo "unit do systemd atualizada"
	fi

	# Servico de memoria (apps/brain): so onde esta instalado (BRAIN_URL no .env da raiz).
	if grep -q '^BRAIN_URL=.' .env 2>/dev/null; then
		# Todo build gera imagem nova, mesmo sem mudanca, e imagem nova recria o container
		# (interrompe a extracao de fatos em curso). Entao so reconstroi quando o codigo do
		# servico mudou desde o ultimo build que subiu; o marcador fica fora do clone.
		local marker="$HOME/.cache/elmatadore/brain-built"
		local source_id brain
		source_id="$(git rev-parse HEAD:apps/brain)"
		if [[ "$(cat "$marker" 2>/dev/null)" != "$source_id" ]]; then
			docker compose build --quiet brain
		fi
		# Sem imagem nova nem mudanca no compose ou no .env, o up nao recria nada.
		docker compose up -d --quiet-pull
		brain="$(docker compose port brain 8000)"
		for _ in $(seq 1 30); do
			curl -fsS --max-time 2 "http://$brain/healthz" >/dev/null 2>&1 && break
			sleep 2
		done
		if ! curl -fsS --max-time 2 "http://$brain/healthz" >/dev/null 2>&1; then
			echo "servico de memoria nao respondeu ao healthz" >&2
			if ((from_ci)); then echo "log: docker compose logs brain (no servidor)" >&2; else docker compose logs brain --tail 40 >&2; fi
			exit 1
		fi
		mkdir -p "$(dirname "$marker")"
		echo "$source_id" > "$marker"
		echo "memoria no ar: $(docker compose ps --format '{{.Service}} {{.Status}}' | tr '\n' ';')"
	fi

	sudo systemctl restart "$SERVICE"
	sleep 5
	if ! systemctl is-active --quiet "$SERVICE"; then
		echo "servico nao subiu" >&2
		if ((from_ci)); then echo "log: journalctl -u $SERVICE (no servidor)" >&2; else sudo journalctl -u "$SERVICE" -n 40 --no-pager >&2; fi
		exit 1
	fi
	echo "no ar: $(git log --oneline -1)"
	((from_ci)) || sudo journalctl -u "$SERVICE" -n 10 --no-pager
}

main "$@"
