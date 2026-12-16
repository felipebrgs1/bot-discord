"""Fakes das portas, escritos a mao. As suites de contrato garantem que nao mentem."""

from collections.abc import Sequence
from datetime import datetime

from brain.application.ports import EpisodeHit, EpisodeQuery
from brain.domain.episodes import Episode, Message


class FakeMessageLog:
	def __init__(self) -> None:
		self.messages: dict[str, Message] = {}
		self.indexed: dict[str, int] = {}

	def _channel(self, channel_id: str) -> list[Message]:
		return sorted((m for m in self.messages.values() if m.channel_id == channel_id), key=lambda m: m.seq)

	async def append(self, messages: Sequence[Message]) -> list[Message]:
		fresh: list[Message] = []
		for message in messages:
			if message.message_id not in self.messages:
				self.messages[message.message_id] = message
				fresh.append(message)
		return fresh

	async def cursor(self, channel_id: str) -> int:
		return max((m.seq for m in self._channel(channel_id)), default=0)

	async def unindexed(self, channel_id: str, limit: int) -> list[Message]:
		done = self.indexed.get(channel_id, 0)
		return [m for m in self._channel(channel_id) if m.seq > done][:limit]

	async def mark_indexed(self, channel_id: str, seq: int) -> None:
		self.indexed[channel_id] = max(seq, self.indexed.get(channel_id, 0))

	async def channels_with_unindexed(self) -> list[str]:
		channels = sorted({m.channel_id for m in self.messages.values()})
		return [c for c in channels if any(m.seq > self.indexed.get(c, 0) for m in self._channel(c))]


class FakeEpisodeIndex:
	"""Busca por palavra: pontua pelo numero de palavras da pergunta presentes na transcricao."""

	def __init__(self) -> None:
		self.episodes: dict[str, Episode] = {}
		self.failing = False
		"""Simula o indice fora do ar (servidor de embeddings caiu)."""

	async def add(self, episodes: Sequence[Episode]) -> None:
		if self.failing:
			raise RuntimeError("embeddings fora do ar")
		for episode in episodes:
			self.episodes[episode.key] = episode

	async def search(self, query: EpisodeQuery) -> list[EpisodeHit]:
		words = [w for w in query.text.lower().split() if w]
		hits: list[EpisodeHit] = []
		for episode in self.episodes.values():
			if episode.channel_id != query.channel_id:
				continue
			if query.author_id and query.author_id not in episode.participants:
				continue
			if query.since and episode.ended_at < query.since:
				continue
			text = episode.transcript.lower()
			score = sum(1 for w in words if w in text)
			if score > 0:
				hits.append(
					EpisodeHit(
						channel_id=episode.channel_id,
						started_at=episode.started_at,
						ended_at=episode.ended_at,
						transcript=episode.transcript,
						score=float(score),
					)
				)
		return sorted(hits, key=lambda h: (-h.score, h.started_at))[: query.limit]


class FakeClock:
	def __init__(self, now: datetime) -> None:
		self.now = now

	def __call__(self) -> datetime:
		return self.now
