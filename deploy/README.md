# Deploy (GitOps com Argo CD no k3s)

O bot e o Postgres dele rodam num cluster k3s de um no so, na VPS. Ninguem faz deploy: o que esta no git e o que roda.

```
push no main
  -> GitHub Actions (.github/workflows/deploy.yml)
       verify   vet + testes
       image    (em paralelo) ghcr.io/felipebrgs1/bot-discord/bot:<sha do commit>
       promote  com os dois verdes, avanca o branch `deploy` ate o commit (fast-forward)
  -> Argo CD (no cluster) ve o branch `deploy` mudar
       renderiza deploy/chart com image.tag = <sha> e aplica no namespace `elmatadore`
```

- O workflow nunca fala com o servidor. E o Argo que puxa do git (a cada minuto) e reconcilia.
- `selfHeal`: mudanca feita a mao no cluster (`kubectl edit`, `kubectl scale`) e desfeita. Para mudar algo, mude o chart.
- `prune`: recurso que sai do chart sai do cluster. Os volumes de dados nao sao apagados (anotacao no PVC do bot; o do Postgres nasce do StatefulSet).
- Commit que falha em `verify` ou `image` nunca chega ao branch `deploy`, entao nunca chega ao cluster.

## O que tem aqui

| Caminho | O que e |
|---|---|
| `chart/` | Chart Helm: `bot` (Deployment + PVC), `db` (StatefulSet do Postgres com pgvector), `db-backup` (dump diario) |
| `argocd/application.yaml` | Application do Argo: repositorio, branch `deploy`, chart e politica de sync |
| `../Dockerfile` | A imagem do bot |

## O que fica fora do git

O repositorio e publico, entao segredo nao entra aqui nem cifrado.

- **Secret `elmatadore-env`** (namespace `elmatadore`): os segredos do `.env`. A fonte e o `.env` da raiz do clone no servidor (`~/bot-discord/.env`). O resto da configuracao fica no `config.yaml`, vai na imagem e muda com push no `main`. Para mudar um segredo, edite o arquivo e rode no servidor:

  ```bash
  cd ~/bot-discord
  kubectl -n elmatadore create secret generic elmatadore-env --from-env-file=.env --dry-run=client -o yaml | kubectl apply -f -
  kubectl -n elmatadore rollout restart deploy/bot   # pod so le o Secret ao subir
  ```

  `--from-env-file` nao tira aspas: no `.env`, `CHAVE=valor`, sem aspas.
- **Secret `elmatadore-ssh`**: a chave da tool `vps`, com que o admin do bot (`admin_ids`) manda no servidor. Da root: entra como `ubuntu`, que tem sudo sem senha. So vale vinda da rede dos pods. Criar ou trocar, no servidor:

  ```bash
  D=$(mktemp -d); ssh-keygen -q -t ed25519 -N '' -C elmatadore-bot-vps -f "$D/id_ed25519"
  echo "10.42.0.1 $(cut -d' ' -f1,2 /etc/ssh/ssh_host_ed25519_key.pub)" > "$D/known_hosts"
  echo "from=\"10.42.0.0/16\",no-port-forwarding,no-agent-forwarding,no-X11-forwarding $(cat "$D/id_ed25519.pub")" >> ~/.ssh/authorized_keys
  kubectl -n elmatadore create secret generic elmatadore-ssh --from-file="$D/id_ed25519" --from-file="$D/known_hosts" --dry-run=client -o yaml | kubectl apply -f -
  rm -r "$D"
  ```

  Cortar o acesso: apagar a linha `elmatadore-bot-vps` de `~/.ssh/authorized_keys`.
- **Volume `data-db-0`**: o Postgres, com todo o estado do bot.
- **Volume `bot-data`** (`/data` no pod): `bot.db` (SQLite) da versao antiga, ja importado. Nenhum pod usa; fica como copia.
- **Volume `db-backup`**: um dump do Postgres por dia, dos ultimos 14 dias.

## Dia a dia (no servidor, por SSH)

```bash
kubectl -n elmatadore get pods
kubectl -n elmatadore logs deploy/bot -f
kubectl -n argocd get app elmatadore          # Synced / Healthy e o commit aplicado

# Nao esperar o minuto do Argo:
kubectl -n argocd annotate app elmatadore argocd.argoproj.io/refresh=normal --overwrite
```

Backup do Postgres: o CronJob `db-backup` roda todo dia as 4h (Sao Paulo). O volume fica no mesmo disco da VPS: protege de erro no banco, nao da perda da maquina.

```bash
kubectl -n elmatadore create job backup-manual --from=cronjob/db-backup    # fazer um agora
kubectl -n elmatadore logs job/backup-manual                               # lista os dumps guardados
D=$(kubectl -n elmatadore get pvc db-backup -o jsonpath='{.spec.volumeName}')
sudo ls /var/lib/rancher/k3s/storage/${D}_elmatadore_db-backup             # os arquivos, no servidor

# Restaurar: parar o bot antes. O Argo religa o deployment sozinho, entao desligue o selfHeal
# (kubectl -n argocd patch app elmatadore --type merge -p '{"spec":{"syncPolicy":{"automated":null}}}')
# e reaplique deploy/argocd/application.yaml no fim.
kubectl -n elmatadore scale deploy/bot --replicas=0
kubectl -n elmatadore exec -i db-0 -- pg_restore -U brain -d brain --clean --if-exists --no-owner < brain-AAAA-MM-DD.dump
```

Painel do Argo CD: `https://<nome-da-vps>` de qualquer aparelho da rede Tailscale (certificado autoassinado). Nao e exposto na internet. Publicado uma vez, no servidor; refazer se o Service `argocd-server` for recriado, porque o IP dele muda:

```bash
sudo tailscale serve --bg --tcp 443 tcp://$(kubectl -n argocd get svc argocd-server -o jsonpath='{.spec.clusterIP}'):443
sudo tailscale serve --tcp=443 off    # tirar do ar
```

Sem o Tailscale, por tunel SSH:

```bash
ssh -L 8080:localhost:8080 <usuario>@<servidor> kubectl -n argocd port-forward svc/argocd-server 8080:443
# https://localhost:8080, usuario admin, senha:
kubectl -n argocd get secret argocd-initial-admin-secret -o jsonpath='{.data.password}' | base64 -d
```

Voltar para um commit anterior: `git revert` no main e push. O Argo aplica o revert como qualquer outro commit.

## Montar do zero (servidor novo)

1. Firewall: a imagem Ubuntu da Oracle termina `INPUT` e `FORWARD` com `REJECT`. Liberar a ponte dos pods em `/etc/iptables/rules.v4`, antes dos `REJECT`: `-A INPUT -i cni0 -j ACCEPT`, `-A FORWARD -i cni0 -j ACCEPT`, `-A FORWARD -o cni0 -j ACCEPT`.
2. k3s sem ingress nem load balancer embutidos (nada exposto): `/etc/rancher/k3s/config.yaml` com `disable: [traefik, servicelb]`, depois `curl -sfL https://get.k3s.io | INSTALL_K3S_VERSION=v1.37.4+k3s1 sh -`.
3. Argo CD: `kubectl create namespace argocd` e `kubectl apply -n argocd --server-side -f https://raw.githubusercontent.com/argoproj/argo-cd/v3.6.7/manifests/install.yaml`. Para olhar o git a cada minuto em vez de 3: no ConfigMap `argocd-cm`, `timeout.reconciliation: 60s` e `timeout.reconciliation.jitter: 10s`, e reiniciar `sts/argocd-application-controller` e `deploy/argocd-repo-server`.
4. Namespace e Secret: `kubectl create namespace elmatadore` e os comandos dos dois Secrets acima.
5. Dados: restaurar o dump do Postgres em `data-db-0` antes do passo 6 (o bot nao deve subir com banco vazio).
6. `kubectl apply -f deploy/argocd/application.yaml`.

## Armadilhas ja encontradas

- O bot tem uma replica e estrategia `Recreate`: dois pods com o mesmo token do Discord responderiam em dobro.
- O usuario e o banco do Postgres se chamam `brain` por causa da versao antiga; renomear exigiria migrar o volume.
