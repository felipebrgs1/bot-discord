"""Caso de uso: consultar fatos e membros conhecidos de um canal."""

from dataclasses import dataclass

from brain.application.ports import FactQuery, FactStore, MemberDirectory, MemberEntry
from brain.domain.facts import Fact

DEFAULT_FACT_LIMIT = 8
MAX_FACT_LIMIT = 20


@dataclass(frozen=True)
class MemberFactsResult:
	subject_id: str | None
	display_name: str | None
	facts: tuple[Fact, ...]


class AboutMember:
	def __init__(self, *, facts: FactStore, members: MemberDirectory) -> None:
		self._facts = facts
		self._members = members

	async def members_in_channel(self, channel_id: str) -> list[MemberEntry]:
		return await self._members.list_channel(channel_id)

	async def facts(
		self,
		channel_id: str,
		member: str,
		*,
		query: str | None = None,
		limit: int = DEFAULT_FACT_LIMIT,
	) -> MemberFactsResult:
		needle = member.strip()
		if not needle:
			return MemberFactsResult(subject_id=None, display_name=None, facts=())
		clamped = min(max(limit, 1), MAX_FACT_LIMIT)
		resolved = await self._members.resolve(channel_id, needle)
		subject_id = resolved.author_id if resolved else needle
		display_name = resolved.display_name if resolved else None
		clean_query = query.strip() if query else ""
		if clean_query:
			hits = await self._facts.search(
				FactQuery(channel_id=channel_id, subject_id=subject_id, text=clean_query, limit=clamped)
			)
			found = [h.fact for h in hits]
		else:
			found = await self._facts.list_by_member(channel_id, subject_id, limit=clamped)
		if resolved is None and not found:
			return MemberFactsResult(subject_id=None, display_name=None, facts=())
		return MemberFactsResult(subject_id=subject_id, display_name=display_name, facts=tuple(found))
