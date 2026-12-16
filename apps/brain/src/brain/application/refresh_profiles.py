"""Caso de uso: regenerar cartoes de perfil so para membros com fato novo."""

import logging
from collections.abc import Callable
from datetime import datetime, timedelta

from brain.application.ports import FactStore, MemberDirectory, ProfileStore, ProfileWriter
from brain.domain.profiles import (
	DEFAULT_PROFILE_MAX_CHARS,
	DEFAULT_REFRESH_INTERVAL,
	Profile,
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
	) -> None:
		self._profiles = profiles
		self._facts = facts
		self._members = members
		self._writer = writer
		self._clock = clock
		self._min_interval = min_interval
		self._max_chars = max_chars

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
			active_facts = await self._facts.list_by_member(
				item.channel_id, item.member_id, limit=MAX_FACTS_FOR_PROFILE
			)
			ordered = order_facts_for_profile(active_facts)
			if not ordered:
				continue
			entry = await self._members.resolve(item.channel_id, item.member_id)
			member_name = entry.display_name if entry else item.member_id
			try:
				body = (
					await self._writer.write(member_name=member_name, facts=ordered, max_chars=self._max_chars)
				).strip()
			except Exception:
				logger.exception("falha ao gerar cartão canal=%s membro=%s", item.channel_id, item.member_id)
				continue
			if not body:
				continue
			await self._profiles.save(
				Profile(
					channel_id=item.channel_id,
					member_id=item.member_id,
					body=body[: self._max_chars],
					facts_version=item.facts_version,
					updated_at=now,
				)
			)
			updated += 1
		return updated
