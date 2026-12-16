"""Fakes das portas, escritos a mao. As suites de contrato garantem que nao mentem."""

import re
from collections.abc import Mapping, Sequence
from dataclasses import dataclass, replace
from datetime import datetime

from brain.application.ports import (
	EpisodeHit,
	EpisodeQuery,
	FactHit,
	FactQuery,
	LearningJob,
	MemberEntry,
	MemberFactsVersion,
)
from brain.domain.episodes import Episode, Message
from brain.domain.facts import Fact, FactCandidate, FactStatus, ReconcileDecision, ValidFactCandidate
from brain.domain.profiles import Profile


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

	async def range(self, channel_id: str, first_seq: int, last_seq: int) -> list[Message]:
		return [m for m in self._channel(channel_id) if first_seq <= m.seq <= last_seq]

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
		if self.failing:
			raise RuntimeError("busca de episodios fora do ar")
		words = re.findall(r"\w+", query.text.casefold())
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
						message_ids=tuple(m.message_id for m in episode.messages),
					)
				)
		return sorted(hits, key=lambda h: (-h.score, h.started_at))[: query.limit]


class FakeMemberDirectory:
	def __init__(self) -> None:
		self._entries: dict[tuple[str, str], MemberEntry] = {}

	async def record(self, messages: Sequence[Message]) -> None:
		for message in messages:
			if message.from_bot or not message.author_id.strip():
				continue
			name = message.author_name.strip()
			if not name:
				continue
			key = (message.channel_id, message.author_id)
			existing = self._entries.get(key)
			if existing is None:
				self._entries[key] = MemberEntry(
					channel_id=message.channel_id,
					author_id=message.author_id,
					display_name=name,
					names=(name,),
					last_seen=message.created_at,
				)
			else:
				names = tuple(dict.fromkeys((*existing.names, name)))
				newer = message.created_at >= existing.last_seen
				self._entries[key] = MemberEntry(
					channel_id=existing.channel_id,
					author_id=existing.author_id,
					display_name=name if newer else existing.display_name,
					names=names,
					last_seen=message.created_at if newer else existing.last_seen,
				)

	async def list_channel(self, channel_id: str) -> list[MemberEntry]:
		entries = [e for e in self._entries.values() if e.channel_id == channel_id]
		return sorted(entries, key=lambda e: (-e.last_seen.timestamp(), e.author_id))

	async def resolve(self, channel_id: str, member: str) -> MemberEntry | None:
		needle = member.strip()
		if not needle:
			return None
		by_id = self._entries.get((channel_id, needle))
		if by_id is not None:
			return by_id
		folded = needle.casefold()
		matches = [e for e in await self.list_channel(channel_id) if any(name.casefold() == folded for name in e.names)]
		return matches[0] if matches else None


class FakeFactStore:
	def __init__(self) -> None:
		self.facts: dict[str, Fact] = {}

	async def save(self, facts: Sequence[Fact]) -> None:
		for fact in facts:
			self.facts[fact.id] = fact

	async def set_status(self, fact_id: str, status: FactStatus) -> None:
		existing = self.facts.get(fact_id)
		if existing is not None:
			self.facts[fact_id] = replace(existing, status=status)

	async def list_by_member(
		self,
		channel_id: str,
		subject_id: str,
		*,
		limit: int = 8,
		include_superseded: bool = False,
	) -> list[Fact]:
		items = [
			f
			for f in self.facts.values()
			if f.channel_id == channel_id
			and f.subject_id == subject_id
			and (include_superseded or f.status == "active")
		]
		return sorted(items, key=lambda f: (-f.observed_at.timestamp(), f.id))[:limit]

	async def search(self, query: FactQuery) -> list[FactHit]:
		words = re.findall(r"\w+", query.text.casefold())
		hits: list[FactHit] = []
		for fact in self.facts.values():
			if fact.channel_id != query.channel_id or fact.subject_id != query.subject_id or fact.status != "active":
				continue
			text = fact.statement.casefold()
			score = sum(1 for w in words if w in text)
			if score > 0:
				hits.append(FactHit(fact=fact, score=float(score)))
		return sorted(hits, key=lambda h: (-h.score, -h.fact.observed_at.timestamp(), h.fact.id))[: query.limit]


@dataclass
class FakeJobRecord:
	job: LearningJob
	status: str = "pending"
	attempts: int = 0
	last_error: str | None = None
	order: int = 0


class FakeLearningQueue:
	def __init__(self) -> None:
		self.jobs: dict[str, FakeJobRecord] = {}
		self._seq = 0

	async def enqueue(self, episodes: Sequence[Episode]) -> int:
		added = 0
		for episode in episodes:
			if episode.key in self.jobs:
				continue
			self._seq += 1
			self.jobs[episode.key] = FakeJobRecord(
				job=LearningJob(
					episode_key=episode.key,
					channel_id=episode.channel_id,
					first_seq=episode.first_seq,
					last_seq=episode.last_seq,
					attempts=0,
				),
				order=self._seq,
			)
			added += 1
		return added

	async def claim_next(self, *, max_attempts: int = 3) -> LearningJob | None:
		pending = [r for r in self.jobs.values() if r.status == "pending" and r.attempts < max_attempts]
		if not pending:
			return None
		chosen = min(pending, key=lambda r: r.order)
		chosen.status = "processing"
		return replace(chosen.job, attempts=chosen.attempts)

	async def complete(self, episode_key: str) -> None:
		record = self.jobs.get(episode_key)
		if record is not None:
			record.status = "done"

	async def fail(self, episode_key: str, error: str, *, max_attempts: int = 3) -> bool:
		record = self.jobs.get(episode_key)
		if record is None:
			return False
		record.attempts += 1
		record.last_error = error
		if record.attempts >= max_attempts:
			record.status = "failed"
			return True
		record.status = "pending"
		return False


class FakeFactExtractor:
	def __init__(self) -> None:
		self.results: dict[str, list[FactCandidate]] = {}
		self.failing = False
		self.fail_keys: set[str] = set()
		self.calls = 0

	async def extract(self, episode: Episode, members: Sequence[MemberEntry]) -> list[FactCandidate]:
		self.calls += 1
		if self.failing or episode.key in self.fail_keys:
			raise RuntimeError("extrator fora do ar")
		return list(self.results.get(episode.key, ()))


class FakeFactReconciler:
	def __init__(self) -> None:
		self.decisions: list[list[ReconcileDecision]] = []
		self.calls = 0
		self.seen_similar: list[dict[int, list[Fact]]] = []

	async def reconcile(
		self,
		episode: Episode,
		candidates: Sequence[ValidFactCandidate],
		similar: Mapping[int, Sequence[Fact]],
	) -> list[ReconcileDecision]:
		self.calls += 1
		self.seen_similar.append({k: list(v) for k, v in similar.items()})
		if self.decisions:
			return self.decisions.pop(0)
		return [ReconcileDecision(candidate_index=i, action="add") for i in range(len(candidates))]


class FakeProfileStore:
	def __init__(self) -> None:
		self.profiles: dict[tuple[str, str], Profile] = {}
		self.versions: dict[tuple[str, str], int] = {}

	async def get(self, channel_id: str, member_id: str) -> Profile | None:
		return self.profiles.get((channel_id, member_id))

	async def save(self, profile: Profile) -> None:
		self.profiles[(profile.channel_id, profile.member_id)] = profile

	async def bump_facts_version(self, channel_id: str, member_id: str) -> int:
		key = (channel_id, member_id)
		self.versions[key] = self.versions.get(key, 0) + 1
		return self.versions[key]

	async def members_needing_refresh(self) -> list[MemberFactsVersion]:
		stale: list[MemberFactsVersion] = []
		for (channel_id, member_id), version in sorted(self.versions.items()):
			existing = self.profiles.get((channel_id, member_id))
			if existing is None or existing.facts_version < version:
				stale.append(MemberFactsVersion(channel_id=channel_id, member_id=member_id, facts_version=version))
		return stale


class FakeProfileWriter:
	def __init__(self) -> None:
		self.calls: list[tuple[str, list[Fact]]] = []
		self.failing = False

	async def write(self, *, member_name: str, facts: Sequence[Fact], max_chars: int = 600) -> str:
		self.calls.append((member_name, list(facts)))
		if self.failing:
			raise RuntimeError("escritor fora do ar")
		return " ".join(f.statement for f in facts)[:max_chars]

	async def write_group(self, *, facts: Sequence[Fact], max_chars: int = 1500) -> str:
		self.calls.append(("grupo", list(facts)))
		if self.failing:
			raise RuntimeError("escritor fora do ar")
		return " ".join(f.statement for f in facts)[:max_chars]


class FakeClock:
	def __init__(self, now: datetime) -> None:
		self.now = now

	def __call__(self) -> datetime:
		return self.now
