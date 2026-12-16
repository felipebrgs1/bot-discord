"""Caso de uso: cartao do grupo (licoes do bot + o que e do grupo) para o prompt da sessao do bot."""

from brain.application.ports import ProfileStore
from brain.domain.facts import group_subject


class GroupProfileLookup:
	def __init__(self, profiles: ProfileStore) -> None:
		self._profiles = profiles

	async def get(self, channel_id: str) -> str | None:
		"""Corpo do cartao do grupo, ou None se ainda nao foi gerado."""
		card = await self._profiles.get(channel_id, group_subject(channel_id))
		return card.body if card is not None else None
