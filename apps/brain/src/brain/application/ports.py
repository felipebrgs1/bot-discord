"""Portas de saida: o que os casos de uso precisam, sem dizer a tecnologia."""

from collections.abc import Sequence
from dataclasses import dataclass
from datetime import datetime
from typing import Protocol

from brain.domain.episodes import Episode, Message


class MessageLog(Protocol):
	"""Historico bruto recebido do bot e ate onde cada canal ja virou episodio."""

	async def append(self, messages: Sequence[Message]) -> list[Message]:
		"""Grava as que ainda nao existem (por message_id) e devolve so as novas."""
		...

	async def cursor(self, channel_id: str) -> int:
		"""Maior seq recebido do canal; 0 se nada chegou."""
		...

	async def unindexed(self, channel_id: str, limit: int) -> list[Message]:
		"""Mensagens depois do ultimo episodio fechado, mais antigas primeiro."""
		...

	async def mark_indexed(self, channel_id: str, seq: int) -> None:
		"""Tudo ate `seq` ja virou episodio (ou foi descartado)."""
		...

	async def channels_with_unindexed(self) -> list[str]: ...


@dataclass(frozen=True)
class EpisodeQuery:
	channel_id: str
	text: str
	limit: int = 5
	author_id: str | None = None
	"""So episodios em que esta pessoa falou."""
	since: datetime | None = None
	"""So episodios que terminaram deste momento em diante."""


@dataclass(frozen=True)
class EpisodeHit:
	channel_id: str
	started_at: datetime
	ended_at: datetime
	transcript: str
	score: float
	"""Maior = mais relevante; so serve para ordenar."""


class EpisodeIndex(Protocol):
	"""Episodios buscaveis por significado e por palavra."""

	async def add(self, episodes: Sequence[Episode]) -> None:
		"""Indexa; o mesmo episodio (mesma `key`) de novo substitui o anterior."""
		...

	async def search(self, query: EpisodeQuery) -> list[EpisodeHit]:
		"""Mais relevantes primeiro, no maximo `query.limit`."""
		...
