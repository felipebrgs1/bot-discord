"""Caso de uso: importar fatos legados (blocos de memoria antigos do bot) como fatos `source: legacy`.

Problema: a revisao do bot sai; o que ela escreveu nos blocos precisa existir no servico.
Solucao: cada entrada vira um fato com id derivado do conteudo, entao importar de novo
nao duplica nem ressuscita o que ja foi substituido.
"""

import uuid
from collections.abc import Callable, Sequence
from dataclasses import dataclass
from datetime import datetime

from brain.application.ports import FactStore, ProfileStore
from brain.domain.facts import Fact, is_kind, kind_fits_subject, profile_owner

MAX_LEGACY_CHARS = 2200
"""Teto do bloco do grupo no bot: uma entrada nunca passa disso."""
LEGACY_EPISODE_KEY = "legacy"
_NAMESPACE = uuid.UUID("5d0f3a54-3c1f-4b7e-9a57-0e5b6c1d8a11")
_KNOWN_LIMIT = 100_000


@dataclass(frozen=True)
class LegacyFact:
	channel_id: str
	subject_id: str
	kind: str
	statement: str


@dataclass(frozen=True)
class ImportReport:
	imported: int
	skipped: int


def legacy_fact_id(item: LegacyFact, statement: str) -> str:
	return str(uuid.uuid5(_NAMESPACE, f"{item.channel_id}\n{item.subject_id}\n{item.kind}\n{statement}"))


class ImportLegacyFacts:
	def __init__(self, *, facts: FactStore, profiles: ProfileStore, clock: Callable[[], datetime]) -> None:
		self._facts = facts
		self._profiles = profiles
		self._clock = clock

	async def run(self, items: Sequence[LegacyFact]) -> ImportReport:
		now = self._clock()
		known: dict[tuple[str, str], set[str]] = {}
		fresh: list[Fact] = []
		skipped = 0
		for item in items:
			statement = " ".join(item.statement.split())
			subject = item.subject_id.strip()
			if (
				not statement
				or len(statement) > MAX_LEGACY_CHARS
				or not subject
				or not is_kind(item.kind)
				or not kind_fits_subject(item.kind, subject, item.channel_id)
			):
				skipped += 1
				continue
			key = (item.channel_id, subject)
			if key not in known:
				stored = await self._facts.list_by_member(
					item.channel_id, subject, limit=_KNOWN_LIMIT, include_superseded=True
				)
				known[key] = {f.id for f in stored}
			fact_id = legacy_fact_id(item, statement)
			if fact_id in known[key]:
				skipped += 1
				continue
			known[key].add(fact_id)
			fresh.append(
				Fact(
					id=fact_id,
					channel_id=item.channel_id,
					subject_id=subject,
					kind=item.kind,
					statement=statement,
					source="legacy",
					evidence=(),
					episode_key=LEGACY_EPISODE_KEY,
					observed_at=now,
				)
			)
		if fresh:
			await self._facts.save(fresh)
			owners = dict.fromkeys((f.channel_id, profile_owner(f.channel_id, f.subject_id)) for f in fresh)
			for channel_id, owner in owners:
				await self._profiles.bump_facts_version(channel_id, owner)
		return ImportReport(imported=len(fresh), skipped=skipped)
