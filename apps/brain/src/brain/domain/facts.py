"""Fatos duraveis sobre membros do canal: validacao pura e aplicacao de reconciliacao.

Problema: episodio de conversa e otimo para "lembra quando...", mas responder
"o que o Bruno acha de Elden Ring?" lendo transcricoes inteiras e caro e ruidoso.
Solucao: cada episodio fechado gera fatos curtos, tipados e com evidencia; fatos
novos sao reconciliados com os parecidos ja gravados sem apagar o historico.
"""

from collections.abc import Callable, Mapping, Sequence
from dataclasses import dataclass, replace
from datetime import datetime
from typing import Literal, TypeGuard

from brain.domain.episodes import Episode

PersonKind = Literal["gosto", "opiniao", "fato", "habito", "relacao", "bordao"]
GroupKind = Literal["piada_interna", "combinado", "evento"]
LessonKind = Literal["licao"]
FactKind = PersonKind | GroupKind | LessonKind
FactSource = Literal["self", "other", "legacy"]
FactStatus = Literal["active", "superseded"]
ReconcileAction = Literal["add", "update", "supersede", "noop"]

PERSON_KINDS: tuple[PersonKind, ...] = ("gosto", "opiniao", "fato", "habito", "relacao", "bordao")
GROUP_KINDS: tuple[GroupKind, ...] = ("piada_interna", "combinado", "evento")
LESSON_KIND: LessonKind = "licao"
FACT_KINDS: tuple[FactKind, ...] = (*PERSON_KINDS, *GROUP_KINDS, LESSON_KIND)
# O extrator so produz self/other; `legacy` entra so pela importacao dos blocos antigos do bot.
FACT_SOURCES: tuple[FactSource, ...] = ("self", "other", "legacy")
EXTRACTED_SOURCES: tuple[FactSource, ...] = ("self", "other")
MAX_STATEMENT_CHARS = 200

BOT_SUBJECT = "bot"
"""Dono das licoes: correcoes que o grupo fez ao bot."""
_GROUP_PREFIX = "group:"


def group_subject(channel_id: str) -> str:
	"""Dono dos fatos que sao do grupo (e nao de uma pessoa): `group:<channel_id>`."""
	return f"{_GROUP_PREFIX}{channel_id}"


def is_group_subject(subject_id: str) -> bool:
	return subject_id.startswith(_GROUP_PREFIX)


def profile_owner(channel_id: str, subject_id: str) -> str:
	"""Quem tem o cartao afetado por um fato: licoes do bot entram no cartao do grupo."""
	return group_subject(channel_id) if subject_id == BOT_SUBJECT else subject_id


def kind_fits_subject(kind: str, subject_id: str, channel_id: str) -> bool:
	"""Tipo de grupo so para o grupo deste canal, licao so para o bot, o resto so para pessoa."""
	if subject_id == BOT_SUBJECT:
		return kind == LESSON_KIND
	if is_group_subject(subject_id):
		return subject_id == group_subject(channel_id) and kind in GROUP_KINDS
	return kind in PERSON_KINDS


def is_kind(value: str) -> TypeGuard[FactKind]:
	return value in FACT_KINDS


def _is_source(value: str) -> TypeGuard[FactSource]:
	return value in FACT_SOURCES


def _is_extracted_source(value: str) -> TypeGuard[FactSource]:
	return value in EXTRACTED_SOURCES


@dataclass(frozen=True)
class Fact:
	id: str
	channel_id: str
	subject_id: str
	kind: FactKind
	statement: str
	source: FactSource
	evidence: tuple[str, ...]
	episode_key: str
	observed_at: datetime
	status: FactStatus = "active"


@dataclass(frozen=True)
class FactCandidate:
	"""Fato proposto pelo extrator antes de validar e reconciliar."""

	subject_id: str
	kind: str
	statement: str
	source: str
	evidence: tuple[str, ...]


@dataclass(frozen=True)
class ValidFactCandidate:
	"""Candidato ja validado pelas regras puras do dominio."""

	subject_id: str
	kind: FactKind
	statement: str
	source: FactSource
	evidence: tuple[str, ...]


@dataclass(frozen=True)
class ReconcileDecision:
	candidate_index: int
	action: ReconcileAction
	target_fact_id: str | None = None
	statement: str | None = None


@dataclass(frozen=True)
class FactPlan:
	"""Mudancas a gravar a partir de uma decisao de reconciliacao."""

	upsert: tuple[Fact, ...] = ()
	"""Fatos novos (add, supersede) ou atualizados no lugar (update)."""
	supersede: tuple[Fact, ...] = ()
	"""Fatos antigos preservados com status='superseded'."""


def _clean_statement(text: str) -> str:
	return " ".join(text.split())


def _known_names(
	episode: Episode,
	subject_id: str,
	known_members: Mapping[str, Sequence[str]] | None,
) -> tuple[str, ...]:
	names: list[str] = [m.author_name for m in episode.messages if not m.from_bot and m.author_id == subject_id]
	if known_members and subject_id in known_members:
		names.extend(known_members[subject_id])
	return tuple(dict.fromkeys(n.strip() for n in names if n.strip()))


def _mentioned_in_text(text: str, subject_id: str, names: Sequence[str]) -> bool:
	folded = text.casefold()
	if subject_id and f"<@{subject_id}>".casefold() in folded:
		return True
	return any(name.casefold() in folded for name in names)


def validate_candidates(
	candidates: Sequence[FactCandidate],
	episode: Episode,
	*,
	known_members: Mapping[str, Sequence[str]] | None = None,
) -> list[ValidFactCandidate]:
	"""Descarta candidatos que violam regras objetivas (nao dependem de modelo)."""
	bot_ids = {m.author_id for m in episode.messages if m.from_bot}
	human_messages = [m for m in episode.messages if not m.from_bot]
	human_msg_ids = {m.message_id for m in human_messages}
	participants = set(episode.participants)
	human_corpus = "\n".join(m.body for m in human_messages)

	valid: list[ValidFactCandidate] = []
	seen: set[tuple[str, str, str]] = set()
	for candidate in candidates:
		subject_id = candidate.subject_id.strip()
		if not subject_id:
			continue
		shared = subject_id == BOT_SUBJECT or is_group_subject(subject_id)
		if not shared and subject_id in bot_ids:
			continue
		if not is_kind(candidate.kind) or not _is_extracted_source(candidate.source):
			continue
		if not kind_fits_subject(candidate.kind, subject_id, episode.channel_id):
			continue
		evidence = tuple(dict.fromkeys(mid for mid in candidate.evidence if mid))
		if not evidence or any(mid not in human_msg_ids for mid in evidence):
			continue
		names = _known_names(episode, subject_id, known_members)
		if not shared:
			if candidate.source == "self":
				if subject_id not in participants:
					continue
			elif subject_id not in participants and not _mentioned_in_text(human_corpus, subject_id, names):
				continue
		statement = _clean_statement(candidate.statement)
		if not statement or len(statement) > MAX_STATEMENT_CHARS:
			continue
		# Fato de pessoa cita o nome dela; fato do grupo e licao nao tem nome a citar.
		if not shared and (not names or not any(name.casefold() in statement.casefold() for name in names)):
			continue
		dedup_key = (subject_id, candidate.kind, statement.casefold())
		if dedup_key in seen:
			continue
		seen.add(dedup_key)
		valid.append(
			ValidFactCandidate(
				subject_id=subject_id,
				kind=candidate.kind,
				statement=statement,
				source=candidate.source,
				evidence=evidence,
			)
		)
	return valid


def _observed_at(episode: Episode, evidence: Sequence[str]) -> datetime:
	by_id = {m.message_id: m.created_at for m in episode.messages}
	times = [by_id[mid] for mid in evidence if mid in by_id]
	return max(times) if times else episode.ended_at


def _resolved_statement(decision: ReconcileDecision, fallback: str) -> str | None:
	if decision.statement is None:
		return fallback
	cleaned = _clean_statement(decision.statement)
	if not cleaned or len(cleaned) > MAX_STATEMENT_CHARS:
		return None
	return cleaned


def apply_decision(
	decision: ReconcileDecision,
	candidates: Sequence[FactCandidate | ValidFactCandidate],
	existing: Sequence[Fact],
	*,
	episode: Episode,
	new_id: Callable[[], str],
) -> FactPlan:
	"""Aplica uma decisao de reconciliacao; update/supersede so valem para id mostrado em `existing`."""
	if decision.action == "noop":
		return FactPlan()
	if decision.candidate_index < 0 or decision.candidate_index >= len(candidates):
		return FactPlan()
	candidate = candidates[decision.candidate_index]
	if not is_kind(candidate.kind) or not _is_source(candidate.source):
		return FactPlan()
	statement = _resolved_statement(decision, _clean_statement(candidate.statement))
	if statement is None:
		return FactPlan()
	observed_at = _observed_at(episode, candidate.evidence)

	if decision.action == "add":
		return FactPlan(
			upsert=(
				Fact(
					id=new_id(),
					channel_id=episode.channel_id,
					subject_id=candidate.subject_id,
					kind=candidate.kind,
					statement=statement,
					source=candidate.source,
					evidence=candidate.evidence,
					episode_key=episode.key,
					observed_at=observed_at,
					status="active",
				),
			)
		)

	shown = {f.id: f for f in existing if f.status == "active" and f.subject_id == candidate.subject_id}
	target = shown.get(decision.target_fact_id or "")
	if target is None:
		return FactPlan()

	if decision.action == "update":
		merged_evidence = tuple(dict.fromkeys((*target.evidence, *candidate.evidence)))
		return FactPlan(
			upsert=(
				replace(
					target,
					kind=candidate.kind,
					statement=statement,
					source=candidate.source,
					evidence=merged_evidence,
					episode_key=episode.key,
					observed_at=max(target.observed_at, observed_at),
				),
			)
		)

	# supersede: preserva o antigo com status trocado e cria o novo ativo.
	return FactPlan(
		upsert=(
			Fact(
				id=new_id(),
				channel_id=episode.channel_id,
				subject_id=candidate.subject_id,
				kind=candidate.kind,
				statement=statement,
				source=candidate.source,
				evidence=candidate.evidence,
				episode_key=episode.key,
				observed_at=observed_at,
				status="active",
			),
		),
		supersede=(replace(target, status="superseded"),),
	)
