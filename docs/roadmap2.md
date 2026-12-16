# Roadmap 2: cartao de perfil e contexto recuperado no turno

Tamanho: grande. Depende do roadmap 1 (fatos por membro).

Objetivo: o bot chegar em cada turno ja sabendo o que importa sobre quem fala, sobre quem foi citado e sobre o assunto, sem precisar chamar tool.

## Problema

Hoje o contexto do turno (`Persona.turn`) tem duas fontes fixas: o bloco de memoria de quem fala e as ultimas 15 mensagens do canal. Nada e escolhido pelo assunto.

Exemplo: a Ana escreve "@bot o Bruno vai gostar desse jogo?" com o link de um soulslike. O bot recebe o bloco da Ana e a conversa recente. Para responder bem ele precisaria decidir sozinho chamar `about_member` e `search_history`, gastando dois passos de tool e tokens, e na pratica quase nunca chama.

Segundo problema: uma lista de 30 fatos soltos do Bruno e pior de ler (e mais cara) do que um paragrafo que resume quem ele e.

## Solucao

Duas pecas:

1. **Cartao de perfil:** um resumo curto por membro (ate ~600 caracteres), regenerado quando os fatos dele mudam.
2. **Contexto do turno:** um endpoint que recebe o turno e devolve o que cabe num orcamento fixo: cartao de quem fala, cartao de quem foi citado, fatos e episodios proximos da mensagem.

O bot ja separa `text` (fica na conversa) de `context` (vale so no turno) desde a fase 0. O que este roadmap muda e de onde vem o `context`.

```
[perfil de Ana]
Joga Terraria com o Bruno as sextas. Odeia spoiler. Estuda calculo...
[perfil de Bruno, citado na mensagem]
Largou Elden Ring no segundo chefe, diz que soulslike nao e pra ele...
[o que voce sabe sobre o assunto]
- Bruno disse em 2026-11-03 que so joga coisa dificil se for coop.
[conversa antiga parecida, 2026-10-12]
Bruno: tentei o Hollow Knight, desisti
[conversa recente no canal: so contexto, nao e pergunta para voce]
...
```

## Servico (`apps/brain`)

### Cartao de perfil

- Dominio `domain/profiles.py`: `Profile(member_id, body, facts_version, updated_at)` e a regra de quando regenerar.
  - `facts_version` e um contador que sobe a cada fato gravado ou trocado do membro.
  - Regenerar quando `facts_version` passou do que o cartao viu e o ultimo cartao tem mais de N minutos (para nao regenerar a cada mensagem de uma conversa longa).
- Porta `ProfileStore` e porta `ProfileWriter` (fatos ativos -> texto do cartao).
- Caso de uso `RefreshProfiles`: roda no laco do worker, depois da fila de aprendizado, so para membros com fato novo.
- Adapter de modelo: cadeia simples (prompt | modelo | texto). Fatos `source: other` entram marcados; bordoes e relacoes entram por ultimo se sobrar espaco.
- Sem cartao (membro novo, modelo fora do ar): valem os fatos mais recentes por tipo.

### Contexto do turno

- Dominio `domain/context.py` (puro): `assemble(sections, budget)`.
  - Orcamento em caracteres por secao, com teto total. Sugestao inicial: quem fala 600, ate 2 citados com 400 cada, fatos 600, episodios 800.
  - Corta em linha inteira, nunca no meio.
  - Tira duplicata: fato que ja esta no cartao nao repete, episodio que ja esta na conversa recente nao entra.
  - Secao vazia nao aparece.
- Caso de uso `TurnContext.build(request)`:
  1. Cartao de quem fala.
  2. Citados: ids que o bot mandou (mencoes do Discord) mais nomes do diretorio do canal que aparecem no texto.
  3. Fatos: busca hibrida com o texto da mensagem (e o da mensagem respondida, se houver), filtrada pelos membros envolvidos.
  4. Episodios: mesma busca da fase 1, com menos resultados.
  5. `assemble`.
- `POST /v1/context` com `{channel_id, author_id, text, replied_text?, mentioned_ids?, recent_message_ids?}` devolve `{context, sections: [{kind, chars}]}`. O `sections` existe para o painel e para o roadmap 4 medirem o que entrou.
- Os passos 1 a 4 rodam em paralelo (`asyncio.gather`): a resposta precisa caber no tempo que o bot espera.

Aqui entra um `BaseRetriever` proprio do LangChain: um retriever de fatos e um de episodios, cada um devolvendo `Document`, para o roadmap 4 poder trocar e avaliar cada um isolado.

## Bot

- Porta `TurnContext` em `application/ports/`: `build(request): Promise<string>`.
- `BrainClient` implementa, com tempo limite curto (sugestao: 1500 ms). Passou do tempo, e erro.
- `Persona.turn` vira assincrono:
  - Com o servico: `context` = o que o servico devolveu + conversa recente + mensagem respondida.
  - Sem o servico, com erro ou estouro de tempo: o comportamento de hoje (bloco de quem fala + conversa recente), com um aviso no log.
- `ReplyToMessage`, `WebChat` e `ImagePromptWriter` passam a esperar o turno.
- Gateway do Discord: mandar os ids mencionados na mensagem (`IncomingMessage.mentionedIds`).
- Os blocos de memoria continuam: sao a memoria explicita (correcao feita ao bot, "lembra que..."). O bloco de quem fala entra antes do cartao, dentro do mesmo orcamento.
- Guia do prompt (`MEMORY_GUIDANCE`): explicar as secoes novas e que perfil e fato sao contexto, nao assunto obrigatorio.

Mudanca de contrato do painel: se o chat do painel mostrar o que entrou no contexto, muda primeiro `packages/api`.

## Custo e latencia

- Um embedding de consulta por turno (centavos por milhao de tokens) e duas buscas no Postgres.
- Nenhuma chamada de modelo de chat no caminho do turno. Cartao e gerado fora, pelo worker.
- O orcamento fixo e o que garante que o turno nao cresce com o tamanho do historico.

## Conceitos de LangChain exercitados

- `BaseRetriever` proprio e composicao de retrievers.
- Cadeia de sumarizacao em LCEL.
- Montagem de contexto com orcamento (o "context engineering" de RAG).
- Paralelismo de recuperacao.

## Testes (red primeiro)

Dominio:

- `test_secao_que_estoura_o_orcamento_e_cortada_em_linha_inteira`
- `test_fato_que_ja_esta_no_cartao_nao_repete`
- `test_episodio_que_ja_esta_na_conversa_recente_nao_entra`
- `test_secao_vazia_nao_aparece`
- `test_cartao_so_regenera_com_fato_novo_e_depois_do_intervalo`

Aplicacao:

- `test_contexto_traz_o_cartao_de_quem_fala_e_de_quem_foi_citado_por_id`
- `test_nome_no_texto_resolve_o_citado_pelo_diretorio_do_canal`
- `test_sem_cartao_usa_os_fatos_mais_recentes`
- `test_falha_numa_das_buscas_nao_derruba_as_outras_secoes`
- `test_so_regenera_perfil_de_quem_teve_fato_alterado`

Bot:

- `it("contexto do turno vem do servico de memoria, mais a conversa recente")`
- `it("servico lento ou fora do ar: turno sai com o bloco de memoria, como antes")`
- `it("mencoes do Discord chegam ao servico como ids")`
- `it("contexto do servico nao fica no historico da sessao")` (ja coberto pela fase 0; conferir que continua)

## Decisoes em aberto

1. **Buscar em todo turno ou so quando faz sentido?** Recomendacao: todo turno, porque e barato e sem modelo. Rever se a latencia incomodar.
2. **Reescrever a consulta com a conversa recente?** "e o outro?" sozinho nao busca nada util. Recomendacao: comecar concatenando as duas ultimas falas na consulta; reescrita por modelo so se o roadmap 4 mostrar que precisa.
3. **Corte por relevancia:** a busca sempre devolve vizinhos, mesmo fracos. Ate o roadmap 4 calibrar um limite, entra so o primeiro episodio.
4. **Cartao mostra `source: other`?** Segue a decisao 1 do roadmap 1.

## Pronto quando

- "@bot o Bruno vai gostar desse jogo?" responde usando o que se sabe do Bruno, sem chamar tool.
- Tokens de entrada por turno ficam estaveis com o historico crescendo (conferir na metrica do painel).
- Com o servico parado o bot responde igual a hoje.
