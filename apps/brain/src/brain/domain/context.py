"""Montagem do contexto do turno com orcamento fixo e corte em linha inteira.

Problema: o historico cresce sem fim, mas o contexto enviado ao agente precisa
caber num teto previsivel, sem repetir fato que ja esta no cartao nem episodio
que ja esta na conversa recente.
"""

import re
from collections.abc import Collection, Sequence
from dataclasses import dataclass
from typing import Literal

SectionKind = Literal["speaker_profile", "mentioned_profile", "facts", "episodes"]


@dataclass(frozen=True)
class SectionBudget:
	speaker_profile: int = 600
	mentioned_profile: int = 400
	facts: int = 600
	episodes: int = 800
	total: int = 2600

	def limit_for(self, kind: SectionKind) -> int:
		return getattr(self, kind)


DEFAULT_BUDGET = SectionBudget()


@dataclass(frozen=True)
class ContextSection:
	kind: SectionKind
	header: str
	lines: tuple[str, ...]


@dataclass(frozen=True)
class SectionStat:
	kind: SectionKind
	chars: int


@dataclass(frozen=True)
class AssembledContext:
	text: str
	sections: tuple[SectionStat, ...]


_SPACE_RE = re.compile(r"\s+")
_PUNCT_RE = re.compile(r"[^\w\s]", re.UNICODE)


def _normalize(text: str) -> str:
	cleaned = _PUNCT_RE.sub(" ", text.casefold())
	return _SPACE_RE.sub(" ", cleaned).strip()


def _strip_fact_prefix(line: str) -> str:
	text = line.strip()
	if text.startswith("- "):
		text = text[2:].strip()
	# Remove data/meta no final entre parenteses, ex.: "(2026-11-03)"
	text = re.sub(r"\s*\([^)]*\)\s*$", "", text)
	return _normalize(text)


def _is_covered_by_cards(line: str, normalized_cards: Sequence[str]) -> bool:
	core = _strip_fact_prefix(line)
	if not core:
		return True
	return any(core in card for card in normalized_cards)


def _episode_overlaps_recent(lines: Sequence[str], normalized_recent: Sequence[str]) -> bool:
	if not normalized_recent:
		return False
	for line in lines:
		norm = _normalize(line)
		if not norm:
			continue
		if any(norm in recent or recent in norm for recent in normalized_recent):
			return True
	return False


def _fit_section(header: str, lines: Sequence[str], max_chars: int) -> str:
	clean_header = header.strip()
	if not clean_header or len(clean_header) >= max_chars:
		return ""
	kept: list[str] = []
	used = len(clean_header)
	for raw in lines:
		line = raw.strip()
		if not line:
			continue
		needed = 1 + len(line)
		if used + needed > max_chars:
			break
		kept.append(line)
		used += needed
	if not kept:
		return ""
	return "\n".join([clean_header, *kept])


def assemble(
	sections: Sequence[ContextSection],
	*,
	budget: SectionBudget = DEFAULT_BUDGET,
	card_texts: Sequence[str] = (),
	recent_texts: Sequence[str] = (),
) -> AssembledContext:
	"""Monta as secoes na ordem recebida, respeitando o teto por secao e total."""
	collected_cards = [_normalize(t) for t in card_texts if t.strip()]
	for section in sections:
		if section.kind in ("speaker_profile", "mentioned_profile"):
			joined = _normalize(" ".join(section.lines))
			if joined:
				collected_cards.append(joined)
	normalized_recent = [_normalize(t) for t in recent_texts if _normalize(t)]

	blocks: list[str] = []
	stats: list[SectionStat] = []
	total_used = 0

	for section in sections:
		raw_lines = [line.strip() for line in section.lines if line.strip()]
		if not raw_lines:
			continue
		if section.kind == "facts":
			raw_lines = [line for line in raw_lines if not _is_covered_by_cards(line, collected_cards)]
			if not raw_lines:
				continue
		elif section.kind == "episodes" and _episode_overlaps_recent(raw_lines, normalized_recent):
			continue

		separator = 1 if blocks else 0
		remaining = budget.total - total_used - separator
		section_limit = min(budget.limit_for(section.kind), remaining)
		if section_limit <= 0:
			break
		rendered = _fit_section(section.header, raw_lines, section_limit)
		if not rendered:
			continue
		blocks.append(rendered)
		stats.append(SectionStat(kind=section.kind, chars=len(rendered)))
		total_used += separator + len(rendered)

	return AssembledContext(text="\n".join(blocks), sections=tuple(stats))


def extract_mentioned_ids(
	text: str,
	members: Sequence[tuple[str, Sequence[str]]],
	*,
	exclude_ids: Collection[str] = (),
	explicit_ids: Sequence[str] = (),
	max_mentioned: int = 2,
) -> list[str]:
	"""Resolve citados na mensagem: ids explicitos do Discord + nomes do diretorio (palavra inteira)."""
	if max_mentioned <= 0:
		return []
	excluded = set(exclude_ids)
	found: list[str] = []
	for uid in explicit_ids:
		clean = uid.strip()
		if clean and clean not in excluded and clean not in found:
			found.append(clean)
			if len(found) >= max_mentioned:
				return found

	if not text.strip():
		return found

	folded = text.casefold()
	for author_id, names in members:
		if author_id in excluded or author_id in found:
			continue
		for name in names:
			clean_name = name.strip().casefold()
			if len(clean_name) < 2:
				continue
			pattern = rf"(?<!\w){re.escape(clean_name)}(?!\w)"
			if re.search(pattern, folded):
				found.append(author_id)
				if len(found) >= max_mentioned:
					return found
				break
	return found
