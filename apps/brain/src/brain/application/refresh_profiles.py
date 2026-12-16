"""Caso de uso: regenerar cartoes de perfil so para membros com fato novo."""

import logging
from collections.abc import Callable
from datetime import datetime, timedelta

from brain.application.ports import FactStore, MemberDirectory, ProfileStore, ProfileWriter
from brain.domain.facts import BOT_SUBJECT, is_group_subject
from brain.domain.profiles import (
	DEFAULT_GROUP_PROFILE_MAX_CHARS,
	DEFAULT_PROFILE_MAX_CHARS,
	DEFAULT_REFRESH_INTERVAL,
	Profile,
	compose_group_card,
	order_facts_for_profile,
	should_refresh,
)

logger = logging.getLogger(__name__)

MAX_FACTS_FOR_PROFILE = 30


class RefreshProfiles:
	def __init__(
		self,
		*,
		profiles: ProfileStore,
		facts: FactStore,
		members: MemberDirectory,
		writer: ProfileWriter,
		clock: Callable[[], datetime],
		min_interval: timedelta = DEFAULT_REFRESH_INTERVAL,
		max_chars: int = DEFAULT_PROFILE_MAX_CHARS,
		group_max_chars: int = DEFAULT_GROUP_PROFILE_MAX_CHARS,
	) -> None:
		self._profiles = profiles
		self._facts = facts
		self._members = members
		self._writer = writer
		self._clock = clock
		self._min_interval = min_interval
		self._max_chars = max_chars
		self._group_max_chars = group_max_chars

	async def run(self) -> int:
		"""Regenera os cartoes elegiveis; devolve quantos foram atualizados."""
		stale = await self._profiles.members_needing_refresh()
		updated = 0
		now = self._clock()
		for item in stale:
			current = await self._profiles.get(item.channel_id, item.member_id)
			if not should_refresh(
				current,
				current_facts_version=item.facts_version,
				now=now,
				min_interval=self._min_interval,
			):
				continue
			try:
				if is_group_subject(item.member_id):
					body = await self._group_card(item.channel_id, item.member_id)
					limit = self._group_max_chars
				else:
					body = await self._member_card(item.channel_id, item.member_id)
					limit = self._max_chars
			except Exception:
				logger.exception("falha ao gerar cartão canal=%s membro=%s", item.channel_id, item.member_id)
				continue
			if not body:
				continue
			await self._profiles.save(
				Profile(
					channel_id=item.channel_id,
					member_id=item.member_id,
					body=body[:limit],
					facts_version=item.facts_version,
					updated_at=now,
				)
			)
			updated += 1
		return updated

	async def _member_card(self, channel_id: str, member_id: str) -> str:
		active_facts = await self._facts.list_by_member(channel_id, member_id, limit=MAX_FACTS_FOR_PROFILE)
		ordered = order_facts_for_profile(active_facts)
		if not ordered:
			return ""
		entry = await self._members.resolve(channel_id, member_id)
		member_name = entry.display_name if entry else member_id
		return (await self._writer.write(member_name=member_name, facts=ordered, max_chars=self._max_chars)).strip()

	async def _group_card(self, channel_id: str, group_id: str) -> str:
		"""Licoes do bot literais no topo; o escritor resume so o que e do grupo."""
		lessons = await self._facts.list_by_member(channel_id, BOT_SUBJECT, limit=MAX_FACTS_FOR_PROFILE)
		group_facts = order_facts_for_profile(
			await self._facts.list_by_member(channel_id, group_id, limit=MAX_FACTS_FOR_PROFILE)
		)
		summary = ""
		if group_facts:
			summary = (await self._writer.write_group(facts=group_facts, max_chars=self._group_max_chars)).strip()
		return compose_group_card(lessons, summary, max_chars=self._group_max_chars)
