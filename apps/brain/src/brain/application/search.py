"""Caso de uso: "lembra quando...": episodios do canal mais proximos da pergunta."""

from collections.abc import Callable
from datetime import datetime, timedelta

from brain.application.ports import EpisodeHit, EpisodeIndex, EpisodeQuery

DEFAULT_LIMIT = 5
MAX_LIMIT = 10


class Search:
	def __init__(self, index: EpisodeIndex, clock: Callable[[], datetime]) -> None:
		self._index = index
		self._clock = clock

	async def run(
		self,
		channel_id: str,
		text: str,
		*,
		author_id: str | None = None,
		days: int | None = None,
		limit: int = DEFAULT_LIMIT,
	) -> list[EpisodeHit]:
		text = text.strip()
		if not text:
			return []
		since = self._clock() - timedelta(days=days) if days and days > 0 else None
		return await self._index.search(
			EpisodeQuery(
				channel_id=channel_id,
				text=text,
				limit=min(max(limit, 1), MAX_LIMIT),
				author_id=author_id or None,
				since=since,
			)
		)
