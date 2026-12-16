"""Caso de uso: receber mensagens do bot e transformar conversa parada em episodio buscavel."""

import logging
from collections.abc import Callable, Sequence
from dataclasses import dataclass
from datetime import datetime

from brain.application.ports import EpisodeIndex, LearningQueue, MemberDirectory, MessageLog
from brain.domain.episodes import Episode, Message, segment

Segmenter = Callable[..., tuple[list[Episode], list[Message]]]

logger = logging.getLogger(__name__)


@dataclass(frozen=True)
class IngestReport:
	stored: int
	"""Mensagens que ainda nao tinham chegado."""
	episodes: int
	"""Episodios que entraram no indice nesta chamada."""


class Ingest:
	def __init__(
		self,
		log: MessageLog,
		index: EpisodeIndex,
		clock: Callable[[], datetime],
		*,
		queue: LearningQueue | None = None,
		members: MemberDirectory | None = None,
		batch_size: int = 500,
		segmenter: Segmenter = segment,
	) -> None:
		self._log = log
		self._index = index
		self._clock = clock
		self._queue = queue
		self._members = members
		self._batch_size = batch_size
		self._segment = segmenter

	async def accept(self, messages: Sequence[Message]) -> IngestReport:
		"""Idempotente: o bot pode reenviar um lote sem duplicar nada."""
		stored = await self._log.append(messages)
		if self._members is not None and stored:
			await self._members.record(stored)
		episodes = 0
		for channel_id in dict.fromkeys(m.channel_id for m in stored):
			episodes += await self._index_channel(channel_id)
		return IngestReport(stored=len(stored), episodes=episodes)

	async def sweep(self) -> int:
		"""Fecha a conversa dos canais que pararam sem mensagem nova para dispara-lo."""
		episodes = 0
		for channel_id in await self._log.channels_with_unindexed():
			episodes += await self._index_channel(channel_id)
		return episodes

	async def cursor(self, channel_id: str) -> int:
		"""Ate onde o bot ja mandou: ele continua a partir daqui."""
		return await self._log.cursor(channel_id)

	async def _index_channel(self, channel_id: str) -> int:
		"""Indice fora do ar (embeddings caiu) nao derruba a ingestao: o trecho fica para a proxima rodada."""
		try:
			return await self._close_episodes(channel_id)
		except Exception:
			logger.exception("indexação falhou canal=%s; fica para a próxima rodada", channel_id)
			return 0

	async def _close_episodes(self, channel_id: str) -> int:
		indexed = 0
		while True:
			pending = await self._log.unindexed(channel_id, self._batch_size)
			closed, _still_open = self._segment(pending, now=self._clock())
			if not closed:
				return indexed
			worth = [e for e in closed if e.worth_indexing]
			await self._index.add(worth)
			if self._queue is not None and worth:
				await self._queue.enqueue(worth)
			# So depois de indexar: se o indice falhar, a proxima rodada tenta o mesmo trecho.
			await self._log.mark_indexed(channel_id, closed[-1].last_seq)
			indexed += len(worth)
			if len(pending) < self._batch_size:
				return indexed
