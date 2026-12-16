# Roadmap 4: avaliacao e observabilidade

Tamanho: media. A parte de avaliacao da busca pode comecar logo depois da fase 1; a de fatos depende do roadmap 1.

Objetivo: trocar "parece que melhorou" por numero, e conseguir abrir uma resposta ruim e ver o que foi recuperado, o que foi extraido e quanto custou.

## Problema

Tudo que foi construido ate aqui foi testado com fakes e embedding falso. Isso prova que o encanamento funciona, nao que a busca acha a conversa certa.

Exemplos do que hoje ninguem sabe responder:

- "raiva no jogo de tiro" acha mesmo o episodio do Valorant com o modelo de embedding real, entre milhares de episodios?
- Episodio de ate 3000 caracteres e o tamanho certo, ou 1500 acha melhor?
- A busca sempre devolve vizinhos, mesmo fracos. A partir de que pontuacao o resultado e lixo?
- Os fatos extraidos sao verdadeiros, ou o modelo inventa?

## Solucao

Tres pecas, nesta ordem:

1. Conjunto de perguntas com gabarito e um avaliador de busca.
2. Experimentos comparando configuracoes, com o resultado registrado.
3. Trace de cada chamada e painel de custo.

## 1. Perguntas com gabarito

Formato (`evals/golden.jsonl`, uma por linha):

```json
{"id": "q017", "channel_id": "c1", "question": "quando o Bruno rageou no jogo de tiro?", "expected_episodes": ["c1:48120"], "author_id": null}
{"id": "q018", "channel_id": "c1", "question": "o que a Ana acha de spoiler?", "expected_facts": ["odeia spoiler"], "member": "111"}
```

Como montar sem escrever tudo na mao:

1. Script sorteia episodios do banco real.
2. Um modelo propoe 2 perguntas por episodio, do jeito que um amigo perguntaria (sem repetir as palavras do trecho).
3. O dono aprova, corrige ou descarta cada uma. So pergunta aprovada entra.
4. Meta inicial: 50 perguntas de episodio e 30 de fato, incluindo 10 sem resposta no historico (para medir se o corte por relevancia funciona).

O gabarito tem conversa real de amigos: fica fora do git (`apps/brain/evals/` no `.gitignore`), junto do banco.

## 2. Avaliador e experimentos

`uv run python -m brain.evals retrieval --golden evals/golden.jsonl`

Roda contra o banco real com o embedding real. Custa token e nao e deterministico, entao fica fora do `pytest`. As contas (recall, MRR) sao funcoes puras em `domain/evals.py`, essas sim com teste.

Metricas de busca:

| Metrica | Pergunta que responde |
|---|---|
| recall@5 | o episodio certo aparece entre os 5? |
| MRR | em que posicao ele aparece? |
| taxa de vazio certo | nas perguntas sem resposta, a busca devolve nada? |
| latencia p50 e p95 | cabe no tempo do turno? |

Experimentos, um de cada vez contra a mesma base:

1. **Hibrida contra so vetor contra so texto.** Confirma (ou nao) que a fusao vale a pena.
2. **Tamanho do episodio:** teto de 1500, 3000 e 5000 caracteres. Exige reindexar numa tabela separada.
3. **Embedding contextual.** O modelo escolhido aceita o documento como lista de pedacos e codifica cada pedaco vendo os outros. Testar "um dia de conversa do canal = um documento, cada episodio = um pedaco".
4. **Rerank.** Pegar os 20 primeiros e reordenar com um modelo de rerank pelo OpenRouter. Medir ganho contra custo e latencia.
5. **Corte por relevancia.** Com as perguntas sem resposta, achar a pontuacao abaixo da qual o resultado e descartado. Fecha a pendencia da fase 1.
6. **Consulta com contexto:** pergunta sozinha contra pergunta + duas ultimas falas (decisao 2 do roadmap 2).

Cada experimento vira uma linha numa tabela em `apps/brain/docs/experimentos.md`: data, configuracao, numeros e decisao. Sem isso o mesmo teste e refeito daqui a tres meses.

Avaliacao de fatos (depois do roadmap 1):

- Amostra de 100 fatos extraidos.
- Um modelo juiz recebe o fato e as mensagens de evidencia e responde: sustentado, parcialmente, nao sustentado.
- O dono confere 20 dos 100 a mao para saber se o juiz presta.
- Metrica: fracao sustentada. Abaixo de um limite combinado, o prompt de extracao volta para ajuste.

## 3. Observabilidade

### Trace

Cada execucao do grafo de aprendizado e cada montagem de contexto viram um trace: entradas, documentos recuperados com pontuacao, prompt, saida, tokens, tempo.

| | LangSmith | Langfuse |
|---|---|---|
| Hospedagem | servico da LangChain, plano gratuito | aberto, roda no compose (precisa de mais containers) |
| Integracao | variaveis de ambiente, sem codigo | callback handler |
| Pedido em vaga | o mais citado junto de LangChain | comum em times que hospedam tudo |

Recomendacao: LangSmith, pela linha do dono de preferir servico hospedado e pelo peso em vaga. Ponto de atencao: o trace leva conversa real do grupo para um terceiro. Se isso incomodar, Langfuse na VPS.

Regra: trace ligado por variavel de ambiente (`.env` da raiz), desligado por padrao e nos testes.

### Custo

- Tabela `llm_calls` no Postgres do servico: operacao (`extract`, `reconcile`, `profile`, `embed_documents`, `embed_query`, `rerank`), modelo, tokens, custo, latencia, episodio ou membro.
- `GET /v1/metrics` devolve totais por operacao e por dia.
- Painel do bot: uma secao "memoria" na tela de metricas. Muda primeiro `packages/api`, depois o servidor do painel e o front.

### Saude

- `GET /healthz` passa a dizer o tamanho da fila de aprendizado e a idade do item mais velho.
- Log estruturado no worker: episodio, passos, resultado.
- Painel mostra "memoria fora do ar" quando o bot cai para a busca por palavra.

## Portao antes do deploy

Depois que houver numero de base:

- Mudou segmentacao, embedding, fusao ou prompt de extracao: rodar o avaliador antes de subir.
- Recall@5 nao pode cair mais que um limite combinado em relacao a ultima linha do `experimentos.md`.
- Manual, no `deploy.sh` ou num comando a parte. Nao entra no `bun run test`, que nao usa rede.

## Conceitos de LangChain exercitados

- Avaliacao de RAG: recall, MRR, modelo como juiz, conjunto com gabarito.
- Rerank como segundo estagio.
- Trace com LangSmith ou Langfuse.
- Experimento controlado de chunking e de embedding contextual.

## Testes (red primeiro)

So o que e deterministico entra no `pytest`:

- `test_recall_conta_acerto_quando_o_esperado_esta_entre_os_k`
- `test_mrr_usa_a_posicao_do_primeiro_acerto`
- `test_pergunta_sem_resposta_acerta_quando_a_busca_volta_vazia`
- `test_resultado_abaixo_do_corte_e_descartado` (o corte entra no caso de uso `Search`)
- `test_chamada_de_modelo_fica_registrada_com_operacao_tokens_e_custo` (contrato do registro de chamadas)
- `test_healthz_informa_tamanho_e_idade_da_fila`

## Decisoes em aberto

1. **LangSmith ou Langfuse** (privacidade contra praticidade).
2. **Quem responde o gabarito.** So o dono conhece o grupo o bastante para aprovar as perguntas; reservar umas duas horas.
3. **Limites do portao:** quanto de queda de recall bloqueia um deploy.
4. **Rerank vale o custo?** So o experimento 4 responde.

## Pronto quando

- Existe uma linha de base em `experimentos.md` com recall@5 e MRR da configuracao atual.
- O corte por relevancia esta calibrado e a busca devolve vazio quando nao ha nada.
- Da para abrir o trace de uma resposta ruim e ver o que foi recuperado.
- O painel mostra o custo da memoria por operacao.
