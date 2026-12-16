"""Extracao e reconciliacao de fatos via chat model no OpenRouter (ChatOpenAI + saida estruturada)."""

from collections.abc import Mapping, Sequence
from typing import Any, Literal

import httpx
from langchain_core.messages import BaseMessage, HumanMessage, SystemMessage
from langchain_core.output_parsers import StrOutputParser
from langchain_core.prompts import ChatPromptTemplate
from langchain_core.runnables import Runnable
from langchain_openai import ChatOpenAI
from pydantic import BaseModel, Field, SecretStr

from brain.application.ports import MemberEntry
from brain.domain.episodes import Episode
from brain.domain.facts import Fact, FactCandidate, ReconcileDecision, ValidFactCandidate, group_subject

TIMEOUT_SECONDS = 60.0

EXTRACT_SYSTEM_PROMPT = """\
Você extrai fatos duráveis sobre membros de um grupo de Discord a partir de um trecho de conversa.

Retorne apenas fatos que valham para futuras conversas. Cada fato é de UMA pessoa, do GRUPO ou do BOT:
- de uma pessoa: gostos, opiniões, fatos pessoais, hábitos, relações, bordões;
- do grupo: o que pertence ao grupo todo, não a quem falou ("sextou é sagrado" é do grupo, não de quem escreveu);
- do bot: correção que alguém fez ao bot ("não chama o Caio de Kaio").
NÃO extraia:
- papo do dia ou assunto passageiro ("vou almoçar agora", "que calor hoje");
- notícias, links ou comentários sobre terceiros fora do grupo sem posição pessoal;
- zoeira óbvia, ironia ou sarcasmo sem fundo real ("o Bruno deve 500 reais pra todo mundo kkkk");
- perguntas pontuais ou reações vazias ("kkkk", "vdd", "boa").

Regras obrigatórias para cada fato:
- `subject_id`: id exato da pessoa sobre quem é o fato (use a lista de participantes e membros conhecidos);
  `{group_subject}` para fato do grupo; `bot` para correção feita ao bot. Nunca extraia fato sobre outros bots.
- `kind`: para pessoa, exatamente um entre `gosto`, `opiniao`, `fato`, `habito`, `relacao`, `bordao`;
  para o grupo, um entre `piada_interna`, `combinado`, `evento`; para o bot, `licao`.
  Não misture: tipo de pessoa só em pessoa, tipo de grupo só no grupo, `licao` só em `bot`.
- `statement`: frase curta e autocontida em português (máximo 200 caracteres). Fato de pessoa contém o nome dela
  (ex.: "Bruno acha Elden Ring difícil demais e largou no segundo chefe."); lição é uma instrução direta
  ("Não chamar o Caio de Kaio.").
- `source`: `self` se a própria pessoa falou isso de si; `other` se outra pessoa disse isso sobre ela.
- `evidence`: lista com 1 ou mais `message_id` humanos do trecho que comprovam o fato.
  Nunca use mensagem de bot como evidência.

Se o trecho não tiver nenhum fato durável, devolva `facts: []`.
"""
GROUP_PROFILE_SYSTEM_PROMPT = """\
Você escreve o cartão do grupo de um canal de Discord, em português: o que é de todos, não de uma pessoa.

Regras:
- Resuma em 1 ou 2 parágrafos curtos (no máximo {max_chars} caracteres), direto ao ponto, sem saudação nem título.
- Fale de piadas internas, combinados e eventos do grupo, dando o sentido de cada um para quem chega agora.
- Não invente nada além dos fatos fornecidos.
"""

RECONCILE_SYSTEM_PROMPT = """\
Você reconcilia fatos candidatos sobre membros de um canal do Discord com fatos parecidos já gravados.

Para cada candidato (identificado por `candidate_index`), escolha exatamente uma ação:
- `add`: informação nova que não está coberta pelos fatos parecidos listados.
- `noop`: o fato já existe nos parecidos com o mesmo sentido (mesmo escrito de outro jeito). Não duplique.
- `update`: refina ou completa um fato parecido que continua verdadeiro (ex.: adiciona detalhe). Informe
  `target_fact_id` (um dos ids mostrados para aquele candidato) e o `statement` consolidado (até 200 caracteres).
- `supersede`: substitui um fato parecido que deixou de ser verdade (ex.: "largou o LoL" depois de "joga LoL todo dia").
  Informe `target_fact_id` (um dos ids mostrados para aquele candidato) e o `statement` novo.

Nunca invente `target_fact_id`: use apenas ids presentes nos fatos parecidos daquele candidato.
"""

PROFILE_SYSTEM_PROMPT = """\
Você escreve um cartão de perfil curto sobre um membro de um grupo de Discord, em português.

Regras:
- Resuma em 1 ou 2 parágrafos curtos (no máximo {max_chars} caracteres), direto ao ponto, sem saudação nem título.
- Fatos marcados como "(segundo outro membro)" devem continuar marcados como algo dito por outra pessoa.
- Priorize gostos, opiniões, fatos e hábitos; relações e bordões entram por último só se sobrar espaço.
- Não invente nada além dos fatos fornecidos.
"""


class ExtractedFactSchema(BaseModel):
	subject_id: str
	kind: Literal[
		"gosto", "opiniao", "fato", "habito", "relacao", "bordao", "piada_interna", "combinado", "evento", "licao"
	]
	statement: str = Field(max_length=200)
	source: Literal["self", "other"]
	evidence: list[str]


class ExtractionOutput(BaseModel):
	facts: list[ExtractedFactSchema]


class ReconcileDecisionSchema(BaseModel):
	candidate_index: int
	action: Literal["add", "update", "supersede", "noop"]
	target_fact_id: str | None = None
	statement: str | None = None


class ReconcileOutput(BaseModel):
	decisions: list[ReconcileDecisionSchema]


def _chat_model(
	*,
	base_url: str,
	model: str,
	api_key: str,
	http_async_client: httpx.AsyncClient | None = None,
) -> ChatOpenAI:
	return ChatOpenAI(
		model=model,
		api_key=SecretStr(api_key),
		base_url=base_url.rstrip("/"),
		temperature=0,
		max_retries=0,
		timeout=TIMEOUT_SECONDS,
		http_async_client=http_async_client,
	)


def _format_episode(episode: Episode, members: Sequence[MemberEntry]) -> str:
	known_lines = [f"- {m.author_id}: {', '.join(m.names)}" for m in members]
	msg_lines: list[str] = []
	for m in episode.messages:
		body = " ".join(m.body.split())
		if not body:
			continue
		tag = " [BOT]" if m.from_bot else ""
		msg_lines.append(f"[{m.message_id}] {m.author_name} (id={m.author_id}{tag}): {body}")
	parts: list[str] = []
	if known_lines:
		parts.append("Membros conhecidos do canal:\n" + "\n".join(known_lines))
	parts.append("Trecho da conversa:\n" + "\n".join(msg_lines))
	return "\n\n".join(parts)


def _format_reconcile_input(
	candidates: Sequence[ValidFactCandidate],
	similar: Mapping[int, Sequence[Fact]],
) -> str:
	blocks: list[str] = []
	for idx, candidate in enumerate(candidates):
		existing = similar.get(idx, ())
		if existing:
			existing_lines = "\n".join(
				f"  - id={f.id} | kind={f.kind} | observed_at={f.observed_at.date().isoformat()} | {f.statement}"
				for f in existing
			)
		else:
			existing_lines = "  (nenhum fato parecido)"
		blocks.append(
			f"Candidato {idx} (subject_id={candidate.subject_id}, kind={candidate.kind}, source={candidate.source}):\n"
			f"  {candidate.statement}\n"
			f"Fatos parecidos já gravados:\n{existing_lines}"
		)
	return "\n\n".join(blocks)


class OpenRouterFactExtractor:
	def __init__(
		self,
		*,
		base_url: str,
		model: str,
		api_key: str,
		http_async_client: httpx.AsyncClient | None = None,
	) -> None:
		chat = _chat_model(base_url=base_url, model=model, api_key=api_key, http_async_client=http_async_client)
		self._runner: Runnable[list[BaseMessage], Any] = chat.with_structured_output(  # pyright: ignore[reportUnknownMemberType]
			ExtractionOutput, method="json_schema", strict=True
		)

	async def extract(self, episode: Episode, members: Sequence[MemberEntry]) -> list[FactCandidate]:
		result: object = await self._runner.ainvoke(
			[
				SystemMessage(
					content=EXTRACT_SYSTEM_PROMPT.replace("{group_subject}", group_subject(episode.channel_id))
				),
				HumanMessage(content=_format_episode(episode, members)),
			]
		)
		if not isinstance(result, ExtractionOutput):
			raise ValueError("resposta inesperada do extrator de fatos")
		return [
			FactCandidate(
				subject_id=item.subject_id,
				kind=item.kind,
				statement=item.statement,
				source=item.source,
				evidence=tuple(item.evidence),
			)
			for item in result.facts
		]


class OpenRouterFactReconciler:
	def __init__(
		self,
		*,
		base_url: str,
		model: str,
		api_key: str,
		http_async_client: httpx.AsyncClient | None = None,
	) -> None:
		chat = _chat_model(base_url=base_url, model=model, api_key=api_key, http_async_client=http_async_client)
		self._runner: Runnable[list[BaseMessage], Any] = chat.with_structured_output(  # pyright: ignore[reportUnknownMemberType]
			ReconcileOutput, method="json_schema", strict=True
		)

	async def reconcile(
		self,
		episode: Episode,
		candidates: Sequence[ValidFactCandidate],
		similar: Mapping[int, Sequence[Fact]],
	) -> list[ReconcileDecision]:
		del episode
		result: object = await self._runner.ainvoke(
			[
				SystemMessage(content=RECONCILE_SYSTEM_PROMPT),
				HumanMessage(content=_format_reconcile_input(candidates, similar)),
			]
		)
		if not isinstance(result, ReconcileOutput):
			raise ValueError("resposta inesperada do reconciliador de fatos")
		return [
			ReconcileDecision(
				candidate_index=item.candidate_index,
				action=item.action,
				target_fact_id=item.target_fact_id,
				statement=item.statement,
			)
			for item in result.decisions
		]


class OpenRouterProfileWriter:
	"""Cadeia LCEL simples (prompt | modelo | texto) para resumir os fatos de um membro."""

	def __init__(
		self,
		*,
		base_url: str,
		model: str,
		api_key: str,
		http_async_client: httpx.AsyncClient | None = None,
	) -> None:
		prompt = ChatPromptTemplate.from_messages(
			[
				("system", PROFILE_SYSTEM_PROMPT),
				("human", "Membro: {member_name}\n\nFatos ativos (em ordem de prioridade):\n{facts_list}"),
			]
		)
		chat = _chat_model(base_url=base_url, model=model, api_key=api_key, http_async_client=http_async_client)
		self._chain: Runnable[dict[str, object], str] = prompt | chat | StrOutputParser()  # pyright: ignore[reportUnknownVariableType]
		group_prompt = ChatPromptTemplate.from_messages(
			[
				("system", GROUP_PROFILE_SYSTEM_PROMPT),
				("human", "Fatos ativos do grupo (em ordem de prioridade):\n{facts_list}"),
			]
		)
		self._group_chain: Runnable[dict[str, object], str] = group_prompt | chat | StrOutputParser()  # pyright: ignore[reportUnknownVariableType]

	async def write(self, *, member_name: str, facts: Sequence[Fact], max_chars: int = 600) -> str:
		lines = [
			f"- [{f.kind}] {f.statement}" + (" (segundo outro membro)" if f.source == "other" else "") for f in facts
		]
		text = await self._chain.ainvoke(
			{
				"member_name": member_name,
				"facts_list": "\n".join(lines),
				"max_chars": max_chars,
			}
		)
		return text.strip()

	async def write_group(self, *, facts: Sequence[Fact], max_chars: int = 1500) -> str:
		lines = [f"- [{f.kind}] {f.statement}" for f in facts]
		text = await self._group_chain.ainvoke({"facts_list": "\n".join(lines), "max_chars": max_chars})
		return text.strip()
