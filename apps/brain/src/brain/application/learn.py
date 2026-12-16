"""Caso de uso: aprender fatos de um episodio fechado (extrair -> validar -> buscar -> reconciliar -> gravar)."""

import logging
import uuid
from collections.abc import Awaitable, Callable, Mapping, Sequence

from brain.application.ports import (
	FactExtractor,
	FactQuery,
	FactReconciler,
	FactStore,
	LearningQueue,
	MemberDirectory,
	MemberEntry,
	MessageLog,
	ProfileStore,
)
from brain.domain.episodes import Episode
from brain.domain.facts import (
	Fact,
	FactCandidate,
	ReconcileDecision,
	ValidFactCandidate,
	apply_decision,
	profile_owner,
	validate_candidates,
)

logger = logging.getLogger(__name__)

SIMILAR_LIMIT = 5


class LearnFromEpisode:
	"""Cinco passos puros de orquestracao: o grafo do LangGraph so encadeia estes metodos."""

	def __init__(
		self,
		*,
		facts: FactStore,
		members: MemberDirectory,
		extractor: FactExtractor,
		reconciler: FactReconciler,
		profiles: ProfileStore | None = None,
		new_id: Callable[[], str] = lambda: str(uuid.uuid4()),
		similar_limit: int = SIMILAR_LIMIT,
	) -> None:
		self._facts = facts
		self._members = members
		self._extractor = extractor
		self._reconciler = reconciler
		self._profiles = profiles
		self._new_id = new_id
		self._similar_limit = similar_limit

	async def extract(self, episode: Episode) -> tuple[list[FactCandidate], list[MemberEntry]]:
		members = await self._members.list_channel(episode.channel_id)
		candidates = await self._extractor.extract(episode, members)
		return candidates, members

	def validate(
		self,
		episode: Episode,
		candidates: Sequence[FactCandidate],
		members: Sequence[MemberEntry],
	) -> list[ValidFactCandidate]:
		known = {m.author_id: m.names for m in members}
		return validate_candidates(candidates, episode, known_members=known)

	async def recall_similar(
		self,
		episode: Episode,
		candidates: Sequence[ValidFactCandidate],
	) -> dict[int, list[Fact]]:
		similar: dict[int, list[Fact]] = {}
		for idx, candidate in enumerate(candidates):
			hits = await self._facts.search(
				FactQuery(
					channel_id=episode.channel_id,
					subject_id=candidate.subject_id,
					text=candidate.statement,
					limit=self._similar_limit,
				)
			)
			similar[idx] = [h.fact for h in hits]
		return similar

	async def reconcile(
		self,
		episode: Episode,
		candidates: Sequence[ValidFactCandidate],
		similar: Mapping[int, Sequence[Fact]],
	) -> list[ReconcileDecision]:
		if not candidates:
			return []
		return await self._reconciler.reconcile(episode, candidates, similar)

	async def persist(
		self,
		episode: Episode,
		candidates: Sequence[ValidFactCandidate],
		similar: Mapping[int, Sequence[Fact]],
		decisions: Sequence[ReconcileDecision],
	) -> int:
		to_save: list[Fact] = []
		to_supersede: list[str] = []
		for decision in decisions:
			shown = similar.get(decision.candidate_index, ())
			plan = apply_decision(decision, candidates, shown, episode=episode, new_id=self._new_id)
			to_save.extend(plan.upsert)
			to_supersede.extend(f.id for f in plan.supersede)
		for fact_id in dict.fromkeys(to_supersede):
			await self._facts.set_status(fact_id, "superseded")
		if to_save:
			await self._facts.save(to_save)
		if self._profiles is not None and to_save:
			for owner in dict.fromkeys(profile_owner(episode.channel_id, f.subject_id) for f in to_save):
				await self._profiles.bump_facts_version(episode.channel_id, owner)
		return len(to_save)

	async def run(self, episode: Episode) -> int:
		"""Executa os cinco passos em sequencia (sem LangGraph, para testes e fallback)."""
		candidates, members = await self.extract(episode)
		valid = self.validate(episode, candidates, members)
		if not valid:
			return 0
		similar = await self.recall_similar(episode, valid)
		decisions = await self.reconcile(episode, valid, similar)
		return await self.persist(episode, valid, similar, decisions)


class LearnWorker:
	"""Consome um episodio por vez da fila de aprendizado com contagem de tentativas."""

	def __init__(
		self,
		*,
		queue: LearningQueue,
		log: MessageLog,
		run_episode: Callable[[Episode], Awaitable[int]],
		max_attempts: int = 3,
	) -> None:
		self._queue = queue
		self._log = log
		self._run_episode = run_episode
		self._max_attempts = max_attempts

	async def step(self) -> bool:
		"""Processa um job da fila. Devolve False se nao havia nada pendente."""
		job = await self._queue.claim_next(max_attempts=self._max_attempts)
		if job is None:
			return False
		messages = await self._log.range(job.channel_id, job.first_seq, job.last_seq)
		if not messages:
			await self._queue.complete(job.episode_key)
			return True
		episode = Episode(channel_id=job.channel_id, messages=tuple(messages))
		try:
			saved = await self._run_episode(episode)
		except Exception as exc:
			exhausted = await self._queue.fail(job.episode_key, str(exc), max_attempts=self._max_attempts)
			if exhausted:
				logger.error("aprendizado falhou em definitivo episodio=%s: %s", job.episode_key, exc)
			else:
				logger.warning("aprendizado falhou episodio=%s (volta a fila): %s", job.episode_key, exc)
			return True
		await self._queue.complete(job.episode_key)
		if saved:
			logger.info("aprendizado episodio=%s fatos=%d", job.episode_key, saved)
		return True
