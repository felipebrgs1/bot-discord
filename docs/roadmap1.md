# Roadmap 1: fatos por membro

Tamanho: grande. Depende da fase 1 (episodios no `apps/brain`) estar no ar.

Objetivo: o bot saber coisas de qualquer membro, nao so de quem esta falando, e poder responder "o que o Bruno acha de Elden Ring?".

## Antes de comecar (pendencias da fase 1)

1. Subir o servico na VPS e conferir a primeira chamada real de embeddings no OpenRouter. O formato (`input_type` `search_document` e `search_query`) veio da documentacao e so foi testado com transporte falso.
2. Decidir como o bot alcanca o servico: mesma maquina, tunel ou proxy com TLS. A porta fica so em `127.0.0.1`.
3. Deixar a carga do historico antigo terminar (o bot manda ate 1000 mensagens por canal a cada 30s) e olhar no banco quantos episodios sairam: `SELECT channel_id, COUNT(*) FROM episodes GROUP BY 1;`.

## Problema

O bot so conhece quem esta falando. O bloco de memoria de uma pessoa entra apenas no turno dela, tem teto de 1375 caracteres e a tool `memory` so escreve.

Exemplo: a Ana pergunta "o que o Bruno acha de Elden Ring?". O bot nao tem como ler nada do Bruno. Com a fase 1 ele ate acha episodios em que o Bruno falou de Elden Ring, mas precisa ler trechos inteiros de conversa para tirar uma opiniao que caberia em uma linha.

## Solucao

Cada episodio fechado passa por uma extracao que tira fatos curtos sobre as pessoas que falaram nele. Cada fato tem tipo, dono, a mensagem de origem e um embedding. O bot ganha uma tool para consultar os fatos de um membro.

```
episodio fechado -> extrair -> validar -> buscar parecidos -> reconciliar -> gravar
```

Exemplo de fato:

```json
{
  "subject_id": "222",
  "kind": "opiniao",
  "statement": "Bruno acha Elden Ring dificil demais e largou no segundo chefe.",
  "source": "self",
  "evidence": ["c1-m4812", "c1-m4815"],
  "observed_at": "2026-11-03T22:14:00Z",
  "status": "active"
}
```

## Dominio (`src/brain/domain/facts.py`, puro)

- `Fact`: `id`, `subject_id`, `kind`, `statement`, `source`, `evidence`, `episode_key`, `observed_at`, `status`.
- `kind`: `gosto`, `opiniao`, `fato`, `habito`, `relacao`, `bordao`. Lista fechada: tipo desconhecido e descartado.
- `source`: `self` (a propria pessoa disse) ou `other` (outra pessoa disse dela).
- `status`: `active` ou `superseded` (trocado por um fato mais novo; nunca apagado, para ter historico).
- `validate_candidates(candidates, episode)`: regras que nao dependem de modelo.
  - Dono precisa ter falado no episodio (para `self`) ou ter sido citado (para `other`).
  - Bot nunca e dono de fato, e fala de bot nunca e evidencia.
  - Toda evidencia precisa ser `message_id` do episodio.
  - Frase autocontida, com o nome da pessoa, ate 200 caracteres.
- `apply_decision(decision, candidates, existing)`: aplica o que a reconciliacao decidiu (`add`, `update`, `supersede`, `noop`). `update` e `supersede` so valem para id que estava entre os parecidos mostrados ao modelo.

## Aplicacao

Portas novas em `application/ports.py`:

| Porta | Capacidade |
|---|---|
| `FactStore` | gravar, trocar status, listar por membro, buscar por membro + texto (hibrida, como os episodios) |
| `FactExtractor` | episodio -> fatos candidatos |
| `FactReconciler` | candidato + fatos parecidos ja gravados -> decisao |
| `LearningQueue` | fila de episodios a aprender: enfileirar, pegar o proximo, concluir, falhar com contagem de tentativas |
| `MemberDirectory` | nomes vistos de cada `author_id` por canal; resolve "Bruno" para o id |

Casos de uso:

- `LearnFromEpisode`: um passo por metodo (`extract`, `validate`, `recall_similar`, `reconcile`, `persist`). Cada passo recebe e devolve dados simples, para o grafo do adapter so encadear.
- `AboutMember`: `facts(channel_id, member, query=None, limit=8)`. `member` aceita id ou nome; com `query` busca por significado, sem `query` devolve os mais recentes por tipo.
- `Ingest` passa a enfileirar cada episodio que indexa. A chamada HTTP nao espera a extracao: modelo e lento e nao pode segurar o `/v1/messages`.

## Adapters

- `adapters/pipeline/learn_graph.py`: grafo do LangGraph (`StateGraph`) que encadeia os passos do `LearnFromEpisode`.
  - Aresta condicional: sem candidato valido, termina sem chamar a reconciliacao.
  - Politica de nova tentativa por no nos dois que chamam modelo.
  - O grafo e tecnologia de orquestracao, como o FastAPI e de entrada: a regra continua na `application`.
- `adapters/llm.py`: `FactExtractor` e `FactReconciler` com chat model pelo OpenRouter e saida estruturada (`with_structured_output` com modelos Pydantic). Prompt em portugues, com exemplos do que nao e fato (papo do dia, noticia, zoeira).
- `adapters/postgres.py`: migracao 2 com `facts` (tabela do PGVectorStore, colunas `subject_id`, `channel_id`, `kind`, `source`, `status`, `observed_at`), `learning_jobs` e `members`.
- `main.py`: laco de worker que consome a fila, um episodio por vez, ao lado do `sweep_forever`.
- `adapters/api.py`:
  - `GET /v1/channels/{channel_id}/members`
  - `POST /v1/members/facts/search` com `{channel_id, member, query?, limit?}`

Configuracao nova no `.env` da raiz: `BRAIN_CHAT_MODEL` (modelo barato no OpenRouter para extracao). A chave e a `OPENROUTER_API_KEY` que ja existe.

Dependencias novas no `pyproject.toml` (versao exata, conferir a API no pacote instalado): `langgraph` e `langchain-openai`.

## Bot

- Porta `MemberKnowledge` em `application/ports/`: `facts(query): Promise<MemberFact[]>`.
- `BrainClient` implementa a porta. Atualizar o servidor falso do teste dele.
- Caso de uso `AboutMember` (texto para o modelo) e tool `about_member` em `adapters/in/pi-tools`: parametros `person` (nome ou id) e `query` opcional.
- Sem `BRAIN_URL` a tool nao e registrada (hoje sao 10 tools; o teste de montagem que conta as tools muda).

## Carga do que ja existe

Os episodios indexados na fase 1 nao tem fatos. A tabela `episodes` guarda `first_seq` e `last_seq`, e `messages` guarda tudo, entao da para remontar cada episodio e enfileirar. Comando unico: `uv run python -m brain.backfill_facts --channel <id>`, com limite por execucao para controlar custo.

## Conceitos de LangChain exercitados

- LangGraph: `StateGraph`, estado tipado, aresta condicional, nova tentativa por no.
- Saida estruturada com Pydantic (`with_structured_output`).
- Padrao extrair e reconciliar (o mesmo do Mem0): o modelo decide entre criar, atualizar ou ignorar olhando os fatos parecidos.
- Segundo indice no `PGVectorStore` com filtros por metadado.

## Testes (red primeiro)

Dominio:

- `test_fato_de_quem_nao_falou_no_episodio_e_descartado`
- `test_bot_nunca_e_dono_de_fato`
- `test_evidencia_fora_do_episodio_invalida_o_fato`
- `test_update_em_id_que_nao_foi_mostrado_ao_modelo_e_descartado`
- `test_supersede_mantem_o_antigo_com_status_trocado`

Aplicacao (fakes das portas):

- `test_episodio_sem_candidato_valido_nao_chama_a_reconciliacao`
- `test_fato_repetido_vira_noop_e_nao_duplica`
- `test_fato_que_mudou_troca_o_antigo` ("larguei o LoL" depois de "joga LoL todo dia")
- `test_extrator_fora_do_ar_devolve_o_episodio_para_a_fila`
- `test_depois_de_n_tentativas_o_episodio_e_marcado_como_falho_e_a_fila_anda`
- `test_consulta_por_nome_resolve_o_id_pelo_diretorio_do_canal`

Contrato (fake e Postgres): `FactStoreContract`, `LearningQueueContract`, `MemberDirectoryContract`.

Adapter de modelo: transporte falso do httpx devolvendo JSON de saida estruturada; resposta malformada vira erro, nao fato.

Bot: `it("about_member devolve os fatos do membro pedido, por tipo")`, `it("sem servico de memoria a tool nao existe")`.

## Decisoes em aberto

1. **Fato dito por outra pessoa entra?** Recomendacao: entra com `source: other` e so aparece na resposta marcado como "segundo fulano". O bot de hoje so aceita o que a pessoa disse de si, para evitar trollagem ("o Bruno deve 50 reais").
2. **Qual modelo extrai?** Recomendacao: comecar pelo mais barato que suporte saida estruturada no OpenRouter e medir no roadmap 4.
3. **Esquecer:** quem pode apagar um fato? Recomendacao: a propria pessoa apaga os dela (`!esquece`), admin apaga qualquer um.
4. **Custo da carga inicial:** um episodio custa duas chamadas de modelo. Rodar por canal, com teto por execucao.

## Pronto quando

- "o que o Bruno acha de Elden Ring?" responde com fato e data de origem, sem o Bruno estar na conversa.
- Mesmo episodio processado duas vezes nao duplica fato.
- `bun run check` e `bun run test` verdes na raiz, e `uv run pytest -m integration` verde.
