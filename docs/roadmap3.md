# Roadmap 3: a revisao de memoria sai do bot

Tamanho: media. Depende dos roadmaps 1 e 2. Remove funcionalidade do bot: so comeca depois de o dono confirmar.

Objetivo: uma extracao so, no servico, em vez de duas correndo em paralelo. Menos chamada de modelo e uma fonte unica de memoria derivada.

## Problema

Depois dos roadmaps 1 e 2 existem dois mecanismos fazendo o mesmo trabalho:

| | Revisao do bot (`ReviewMemory`) | Aprendizado do servico |
|---|---|---|
| Quando roda | a cada 90s, por canal com 3 ou mais mensagens novas | uma vez por episodio fechado |
| O que le | lote de ate 50 mensagens + blocos atuais | o episodio inteiro |
| O que grava | edicoes nos blocos com teto (2200 e 1375 caracteres) | fatos com evidencia, sem teto |

Exemplo: numa noite movimentada o canal tem mensagem nova a cada minuto. A revisao do bot chama o modelo ate 40 vezes por hora, quase sempre para responder `{"edits": []}`. O servico chama duas vezes por episodio e so quando a conversa parou.

A metrica `memory_review`, que entrou na fase 0, mede esse gasto. O primeiro passo deste roadmap e olhar o numero real.

## Solucao

1. O servico passa a cuidar tambem do que e do grupo (hoje so cuida de pessoas).
2. O prompt da sessao passa a usar o cartao do grupo vindo do servico.
3. O laco de revisao do bot e desligado e o codigo dele sai.

Os blocos de memoria nao somem: viram so memoria explicita, escrita pela tool `memory` e pelo painel. O que era derivado da conversa passa a morar no servico.

## Passos

### 1. Medir

- Deixar a fase 0 rodar uma ou duas semanas.
- No painel, comparar `memory_review` com `chat`: requisicoes, tokens de entrada e custo.
- Se a revisao for parte pequena do gasto, este roadmap perde prioridade. Registrar o numero aqui antes de seguir.

**Resultado (dez/2026):** nao ha o que medir. Em producao a revisao de memoria do bot falha com HTTP 403 a cada 90s (modelo `claude-haiku-5-5` em `https://opencode.ai/inference/go/v1`), ou seja, ja nao produz nada. O roadmap segue sem esperar a medicao.

### 2. Fatos e cartao do grupo (servico)

- `Fact.subject_id` aceita o grupo: `group:<channel_id>`.
- `kind` novos so para grupo: `piada_interna`, `combinado`, `evento`.
- O extrator ganha a instrucao de separar o que e de uma pessoa do que e do grupo ("sextou e sagrado" e do grupo).
- `RefreshProfiles` gera tambem o cartao do grupo (ate ~1500 caracteres).
- `GET /v1/channels/{channel_id}/profile` devolve o cartao do grupo.

### 3. Correcoes feitas ao bot

A revisao de hoje guarda "correcao que alguem fez ao bot". Isso nao pode se perder.

- `kind: licao`, com dono `bot`: "Nao chamar o Caio de Kaio."
- As licoes ativas entram no cartao do grupo, numa secao propria, antes do resto.

### 4. Bot usa o cartao do grupo

- `Persona.systemPromptFor` vira assincrono: soul + guias + bloco do grupo (explicito) + cartao do grupo (do servico).
- O prompt da sessao e congelado na criacao da sessao (ate 3h). Guardar o ultimo cartao bom em memoria: servico fora do ar na criacao da sessao usa o ultimo, ou so o bloco.
- Regra de dependencia: a porta e `GroupProfile`, implementada pelo `BrainClient`.

### 5. Migrar os blocos atuais

- Comando unico no bot: `bun scripts/export-blocks.ts` le `memory_blocks` e manda cada entrada ao servico como fato com `source: legacy`.
- Entrada de bloco de pessoa vira fato da pessoa; de bloco de grupo, fato do grupo.
- Os blocos ficam como estao. Depois da migracao o dono decide se limpa as entradas que eram derivadas.

### 6. Desligar e remover a revisao do bot

So com o servico estavel por um tempo e com o aval do dono. Sai:

- `application/review-memory.ts` e o teste.
- `adapters/in/scheduler/consolidation-loop.ts` e o teste.
- `adapters/out/llm/` (os dois extratores e `measured.ts`) e a porta `LearningExtractor`.
- `reviewPrompt` e `parseReviewEdits` em `domain/memory.ts`, e o cursor em `MemoryStore` (`cursor`, `setCursor`, tabela `memory_cursors` por migracao nova).
- Configuracao: `chat.base_url`, `chat.protocol`, `chat.model`, `memory.interval_ms`, `memory.batch_size`, e as variaveis `CHAT_API_KEY` e `OPENCODE_API_KEY`.
- Painel: o campo do modelo de consolidacao. Muda primeiro `packages/api`, depois servidor e front.
- `AGENTS.md`, `README.md` e `.env.example`.

Sem `BRAIN_URL` o bot fica sem aprendizado em segundo plano: so a tool `memory` e o painel escrevem. Isso precisa estar escrito no README.

## Tool `memory`

Duas opcoes:

- **Manter como esta (recomendado):** escreve nos blocos, que entram inteiros no contexto. E a memoria que o dono enxerga e edita no painel.
- **Escrever no servico:** vira fato com `source: explicit`, de confianca maxima. Unifica tudo, mas perde a edicao simples no painel ate existir tela de fatos.

## Testes (red primeiro)

Servico:

- `test_o_que_e_do_grupo_vira_fato_do_grupo_e_nao_de_quem_falou`
- `test_correcao_feita_ao_bot_vira_licao`
- `test_cartao_do_grupo_poe_as_licoes_primeiro`
- `test_fato_legado_importado_duas_vezes_nao_duplica`

Bot:

- `it("prompt da sessao junta o bloco do grupo e o cartao do servico")`
- `it("servico fora do ar na criacao da sessao usa o ultimo cartao bom")`
- `it("sem servico de memoria o prompt e o de hoje")`
- Teste de montagem: sem `CHAT_API_KEY` o bot sobe normalmente e nao ha laco de revisao.

Remocao e mudanca de comportamento: os testes do que sai sao apagados junto, e o teste de arquitetura continua verde.

## Decisoes em aberto

1. **Remover mesmo?** A alternativa e so desligar por configuracao e manter o codigo. O projeto nao guarda compatibilidade retroativa sem pedido, entao a recomendacao e remover.
2. **Licoes entram no prompt da sessao ou no contexto do turno?** Recomendacao: prompt da sessao, porque valem para toda resposta.
3. **O que fazer com as entradas antigas dos blocos** depois da migracao.

## Pronto quando

- `memory_review` para de aparecer na metrica e o total de chamadas de modelo por dia cai.
- Correcao feita ao bot numa conversa aparece no comportamento dele na sessao seguinte.
- O bot sobe e responde sem `BRAIN_URL`, so sem aprendizado em segundo plano.
