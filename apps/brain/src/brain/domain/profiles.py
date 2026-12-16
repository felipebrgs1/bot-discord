"""Cartao de perfil por membro: resumo curto gerado a partir dos fatos ativos.

Problema: injetar 30 fatos soltos por membro gasta tokens e piora a leitura.
Solucao: cada membro ganha um cartao curto (~600 chars) regenerado apenas quando
seus fatos mudam (`facts_version`) e passou o intervalo minimo desde a ultima versao.
"""

from collections.abc import Sequence
from dataclasses import dataclass
from datetime import datetime, timedelta

from brain.domain.facts import Fact

DEFAULT_PROFILE_MAX_CHARS = 600
DEFAULT_REFRESH_INTERVAL = timedelta(minutes=30)

# Bordoes e relacoes entram por ultimo se sobrar espaco.
_SECONDARY_KINDS = frozenset({"relacao", "bordao"})


@dataclass(frozen=True)
class Profile:
	channel_id: str
	member_id: str
	body: str
	facts_version: int
	updated_at: datetime


def should_refresh(
	profile: Profile | None,
	*,
	current_facts_version: int,
	now: datetime,
	min_interval: timedelta = DEFAULT_REFRESH_INTERVAL,
) -> bool:
	"""Regenera quando ha fato novo alem do que o cartao viu e passou o intervalo minimo."""
	if current_facts_version <= 0:
		return False
	if profile is None:
		return True
	if profile.facts_version >= current_facts_version:
		return False
	return now - profile.updated_at >= min_interval


def order_facts_for_profile(facts: Sequence[Fact]) -> list[Fact]:
	"""Fatos principais primeiro (mais recentes antes), relacoes e bordoes por ultimo."""
	return sorted(
		(f for f in facts if f.status == "active"),
		key=lambda f: (1 if f.kind in _SECONDARY_KINDS else 0, -f.observed_at.timestamp(), f.id),
	)


def fallback_profile_text(facts: Sequence[Fact], *, max_chars: int = DEFAULT_PROFILE_MAX_CHARS) -> str:
	"""Sem cartao pronto: lista os fatos mais recentes em linha inteira ate o teto."""
	ordered = order_facts_for_profile(facts)
	lines: list[str] = []
	used = 0
	for fact in ordered:
		suffix = " (segundo outro membro)" if fact.source == "other" else ""
		line = f"- {fact.statement}{suffix}"
		added = len(line) + (1 if lines else 0)
		if used + added > max_chars:
			break
		lines.append(line)
		used += added
	return "\n".join(lines)
