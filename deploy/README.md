# Deploy (GitOps com Argo CD no k3s)

O bot, o servico de memoria e o Postgres rodam num cluster k3s de um no so, na VPS. Ninguem faz deploy: o que esta no git e o que roda.

```
push no main
  -> GitHub Actions (.github/workflows/deploy.yml)
       verify   check + test
       images   ghcr.io/felipebrgs1/bot-discord/{bot,brain}:<sha do commit>
       promote  avanca o branch `deploy` ate o commit (fast-forward)
  -> Argo CD (no cluster) ve o branch `deploy` mudar
       renderiza deploy/chart com image.tag = <sha> e aplica no namespace `elmatadore`
```

- O workflow nunca fala com o servidor. E o Argo que puxa do git (a cada 3 minutos) e reconcilia.
- `selfHeal`: mudanca feita a mao no cluster (`kubectl edit`, `kubectl scale`) e desfeita. Para mudar algo, mude o chart.
- `prune`: recurso que sai do chart sai do cluster. Os volumes de dados nao sao apagados (anotacao no PVC do bot; o do Postgres nasce do StatefulSet).
- Commit que falha em `verify` ou `images` nunca chega ao branch `deploy`, entao nunca chega ao cluster.

## O que tem aqui

| Caminho | O que e |
|---|---|
| `chart/` | Chart Helm: `bot` (Deployment + PVC), `brain` (Deployment + Service), `db` (StatefulSet do Postgres com pgvector) |
| `argocd/application.yaml` | Application do Argo: repositorio, branch `deploy`, chart e politica de sync |
| `../apps/bot/Dockerfile`, `../apps/brain/Dockerfile` | As duas imagens |

## O que fica fora do git

O repositorio e publico, entao segredo nao entra aqui nem cifrado.

- **Secret `elmatadore-env`** (namespace `elmatadore`): as variaveis do `.env`. A fonte e o `.env` da raiz do clone no servidor (`~/bot-discord/.env`). Para mudar uma variavel, edite o arquivo e rode no servidor:

  ```bash
  cd ~/bot-discord
  kubectl -n elmatadore create secret generic elmatadore-env --from-env-file=.env --dry-run=client -o yaml | kubectl apply -f -
  kubectl -n elmatadore rollout restart deploy/bot deploy/brain   # pod so le o Secret ao subir
  ```

  `--from-env-file` nao tira aspas: no `.env`, `CHAVE=valor`, sem aspas.
- **Volume `bot-data`** (`/data` no pod): `bot.db` (SQLite) e `pi-agent/` (`auth.json`, `settings.json` e catalogo de modelos do pi).
- **Volume `data-db-0`**: dados do Postgres.

## Dia a dia (no servidor, por SSH)

```bash
kubectl -n elmatadore get pods
kubectl -n elmatadore logs deploy/bot -f
kubectl -n elmatadore logs deploy/brain -f
kubectl -n argocd get app elmatadore          # Synced / Healthy e o commit aplicado

# Nao esperar os 3 minutos do Argo:
kubectl -n argocd annotate app elmatadore argocd.argoproj.io/refresh=normal --overwrite
```

Painel do Argo CD (nao e exposto na internet; tunel por SSH):

```bash
ssh -L 8080:localhost:8080 <usuario>@<servidor> kubectl -n argocd port-forward svc/argocd-server 8080:443
# https://localhost:8080, usuario admin, senha:
kubectl -n argocd get secret argocd-initial-admin-secret -o jsonpath='{.data.password}' | base64 -d
```

Voltar para um commit anterior: `git revert` no main e push. O Argo aplica o revert como qualquer outro commit.

## Montar do zero (servidor novo)

1. Firewall: a imagem Ubuntu da Oracle termina `INPUT` e `FORWARD` com `REJECT`. Liberar a ponte dos pods em `/etc/iptables/rules.v4`, antes dos `REJECT`: `-A INPUT -i cni0 -j ACCEPT`, `-A FORWARD -i cni0 -j ACCEPT`, `-A FORWARD -o cni0 -j ACCEPT`.
2. k3s sem ingress nem load balancer embutidos (nada exposto): `/etc/rancher/k3s/config.yaml` com `disable: [traefik, servicelb]`, depois `curl -sfL https://get.k3s.io | INSTALL_K3S_VERSION=v1.37.4+k3s1 sh -`.
3. Argo CD: `kubectl create namespace argocd` e `kubectl apply -n argocd --server-side -f https://raw.githubusercontent.com/argoproj/argo-cd/v3.6.7/manifests/install.yaml`.
4. Namespace e Secret: `kubectl create namespace elmatadore` e o comando do Secret acima.
5. Dados: restaurar `bot.db` e `pi-agent/` no volume `bot-data` e o dump do Postgres em `data-db-0` antes do passo 6 (o bot nao deve subir com banco vazio).
6. `kubectl apply -f deploy/argocd/application.yaml`.

## Armadilhas ja encontradas

- Service chamado `brain` faz o Kubernetes injetar `BRAIN_PORT=tcp://...` nos pods, e o brain le `BRAIN_*` como configuracao. Por isso os pods usam `enableServiceLinks: false`.
- O bot tem uma replica e estrategia `Recreate`: dois pods com o mesmo token do Discord responderiam em dobro e disputariam o SQLite.
- A tag das imagens e o SHA do commit, entao todo deploy reinicia tambem o brain, mesmo sem mudanca em `apps/brain`. Os jobs de aprendizado interrompidos voltam para a fila.
