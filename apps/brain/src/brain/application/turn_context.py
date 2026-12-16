"""Caso de uso: montar o contexto do turno em paralelo com orcamento fixo."""

import asyncio
import logging
from collections.abc import Sequence
from dataclasses import dataclass

from brain.application.ports import (
	EpisodeHit,
	EpisodeIndex,
	EpisodeQuery,
	FactQuery,
	FactStore,
	MemberDirectory,
	ProfileStore,
)
from brain.domain.context import (
	DEFAULT_BUDGET,
	ContextSection,
	SectionBudget,
	SectionStat,
	assemble,
	extract_mentioned_ids,
)
from brain.domain.facts import Fact
from brain.domain.profiles import fallback_profile_text

logger = logging.getLogger(__name__)

MAX_MENTIONED = 2
FACTS_PER_MEMBER = 4
EPISODE_LIMIT = 1


@dataclass(frozen=True)
class TurnContextRequest:
	channel_id: str
	author_id: str
	text: str
	replied_text: str | None = None
	mentioned_ids: tuple[str, ...] = ()
	recent_message_ids: tuple[str, ...] = ()
	recent_texts: tuple[str, ...] = ()


@dataclass(frozen=True)
class TurnContextResult:
	context: str
	sections: tuple[SectionStat, ...]


def _build_query(request: TurnContextRequest) -> str:
	parts = [
		p.strip() for p in (request.text, request.replied_text or "", *request.recent_texts[-2:]) if p and p.strip()
	]
	return "\n".join(parts)


def _format_fact_line(fact: Fact) -> str:
	day = fact.observed_at.date().isoformat()
	meta = f"{day}, segundo outro membro" if fact.source == "other" else day
	return f"- {fact.statement} ({meta})"


class TurnContext:
	def __init__(
		self,
		*,
		profiles: ProfileStore,
		facts: FactStore,
		episodes: EpisodeIndex,
		members: MemberDirectory,
		budget: SectionBudget = DEFAULT_BUDGET,
	) -> None:
		self._profiles = profiles
		self._facts = facts
		self._episodes = episodes
		self._members = members
		self._budget = budget

	async def build(self, request: TurnContextRequest) -> TurnContextResult:
		try:
			channel_members = await self._members.list_channel(request.channel_id)
		except Exception:
			logger.exception("falha ao listar membros canal=%s", request.channel_id)
			channel_members = []

		name_by_id = {m.author_id: m.display_name for m in channel_members}
		member_names = [(m.author_id, m.names) for m in channel_members]
		search_corpus = "\n".join(p for p in (request.text, request.replied_text or "") if p)
		mentioned = extract_mentioned_ids(
			search_corpus,
			member_names,
			exclude_ids={request.author_id},
			explicit_ids=request.mentioned_ids,
			max_mentioned=MAX_MENTIONED,
		)
		involved = [request.author_id, *mentioned]
		query_text = _build_query(request)

		speaker_task = self._load_profile_lines(
			request.channel_id, request.author_id, max_chars=self._budget.speaker_profile
		)
		mentioned_task = asyncio.gather(
			*(
				self._load_profile_lines(request.channel_id, uid, max_chars=self._budget.mentioned_profile)
				for uid in mentioned
			),
			return_exceptions=True,
		)
		facts_task = self._search_facts(request.channel_id, involved, query_text)
		episodes_task = self._search_episodes(request.channel_id, query_text, set(request.recent_message_ids))

		speaker_res, mentioned_res, facts_res, episodes_res = await asyncio.gather(
			speaker_task,
			mentioned_task,
			facts_task,
			episodes_task,
			return_exceptions=True,
		)

		sections: list[ContextSection] = []
		if isinstance(speaker_res, BaseException):
			logger.warning("busca do perfil de quem fala falhou: %s", speaker_res)
		elif speaker_res:
			name = name_by_id.get(request.author_id, request.author_id)
			sections.append(ContextSection("speaker_profile", f"[perfil de {name}]", speaker_res))

		if isinstance(mentioned_res, BaseException):
			logger.warning("busca dos perfis citados falhou: %s", mentioned_res)
		else:
			for uid, m_res in zip(mentioned, mentioned_res, strict=True):
				if isinstance(m_res, BaseException):
					logger.warning("busca do perfil do citado=%s falhou: %s", uid, m_res)
				elif m_res:
					name = name_by_id.get(uid, uid)
					sections.append(
						ContextSection("mentioned_profile", f"[perfil de {name}, citado na mensagem]", m_res)
					)

		if isinstance(facts_res, BaseException):
			logger.warning("busca de fatos do turno falhou: %s", facts_res)
		elif facts_res:
			sections.append(
				ContextSection(
					"facts",
					"[o que você sabe sobre o assunto]",
					tuple(_format_fact_line(f) for f in facts_res),
				)
			)

		if isinstance(episodes_res, BaseException):
			logger.warning("busca de episódios do turno falhou: %s", episodes_res)
		elif episodes_res:
			hit = episodes_res[0]
			day = hit.started_at.date().isoformat()
			sections.append(
				ContextSection(
					"episodes",
					f"[conversa antiga parecida, {day}]",
					tuple(hit.transcript.splitlines()),
				)
			)

		assembled = assemble(sections, budget=self._budget, recent_texts=request.recent_texts)
		return TurnContextResult(context=assembled.text, sections=assembled.sections)

	async def _load_profile_lines(self, channel_id: str, member_id: str, *, max_chars: int) -> tuple[str, ...]:
		profile = await self._profiles.get(channel_id, member_id)
		if profile is not None and profile.body.strip():
			return tuple(line for line in profile.body.splitlines() if line.strip())
		recent_facts = await self._facts.list_by_member(channel_id, member_id, limit=8)
		if not recent_facts:
			return ()
		fallback = fallback_profile_text(recent_facts, max_chars=max_chars)
		return tuple(line for line in fallback.splitlines() if line.strip())

	async def _search_facts(
		self,
		channel_id: str,
		member_ids: Sequence[str],
		query_text: str,
	) -> list[Fact]:
		if not query_text.strip() or not member_ids:
			return []
		tasks = [
			self._facts.search(
				FactQuery(channel_id=channel_id, subject_id=uid, text=query_text, limit=FACTS_PER_MEMBER)
			)
			for uid in member_ids
		]
		found = await asyncio.gather(*tasks, return_exceptions=True)
		scored: list[tuple[float, Fact]] = []
		seen_ids: set[str] = set()
		for item in found:
			if isinstance(item, BaseException):
				logger.warning("busca de fatos por membro falhou: %s", item)
				continue
			for hit in item:
				if hit.fact.id not in seen_ids:
					seen_ids.add(hit.fact.id)
					scored.append((hit.score, hit.fact))
		scored.sort(key=lambda pair: (-pair[0], -pair[1].observed_at.timestamp(), pair[1].id))
		return [fact for _, fact in scored]

	async def _search_episodes(
		self,
		channel_id: str,
		query_text: str,
		recent_message_ids: set[str],
	) -> list[EpisodeHit]:
		if not query_text.strip():
			return []
		hits = await self._episodes.search(
			EpisodeQuery(channel_id=channel_id, text=query_text, limit=EPISODE_LIMIT + 2)
		)
		filtered = [h for h in hits if not (recent_message_ids and recent_message_ids.intersection(h.message_ids))]
		return filtered[:EPISODE_LIMIT]
