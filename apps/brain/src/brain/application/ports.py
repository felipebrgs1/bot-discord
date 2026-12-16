"""Portas de saida: o que os casos de uso precisam, sem dizer a tecnologia."""

from collections.abc import Mapping, Sequence
from dataclasses import dataclass
from datetime import datetime
from typing import Protocol

from brain.domain.episodes import Episode, Message
from brain.domain.facts import Fact, FactCandidate, FactStatus, ReconcileDecision, ValidFactCandidate
from brain.domain.profiles import Profile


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

	async def range(self, channel_id: str, first_seq: int, last_seq: int) -> list[Message]:
		"""Mensagens do canal no intervalo [first_seq, last_seq], mais antigas primeiro."""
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
	message_ids: tuple[str, ...] = ()
	"""Ids das mensagens do episodio (para nao repetir conversa recente)."""


class EpisodeIndex(Protocol):
	"""Episodios buscaveis por significado e por palavra."""

	async def add(self, episodes: Sequence[Episode]) -> None:
		"""Indexa; o mesmo episodio (mesma `key`) de novo substitui o anterior."""
		...

	async def search(self, query: EpisodeQuery) -> list[EpisodeHit]:
		"""Mais relevantes primeiro, no maximo `query.limit`."""
		...


@dataclass(frozen=True)
class MemberEntry:
	channel_id: str
	author_id: str
	display_name: str
	names: tuple[str, ...]
	last_seen: datetime


class MemberDirectory(Protocol):
	"""Nomes vistos de cada `author_id` por canal; resolve "Bruno" para o id."""

	async def record(self, messages: Sequence[Message]) -> None:
		"""Registra autores humanos e seus nomes (mensagens de bot sao ignoradas)."""
		...

	async def list_channel(self, channel_id: str) -> list[MemberEntry]:
		"""Membros conhecidos no canal, mais recentemente ativos primeiro."""
		...

	async def resolve(self, channel_id: str, member: str) -> MemberEntry | None:
		"""Resolve por id exato ou nome visto (sem diferenciar maiusculas)."""
		...


@dataclass(frozen=True)
class FactQuery:
	channel_id: str
	subject_id: str
	text: str
	limit: int = 8


@dataclass(frozen=True)
class FactHit:
	fact: Fact
	score: float


class FactStore(Protocol):
	"""Fatos por membro com busca hibrida e historico de substituicao."""

	async def save(self, facts: Sequence[Fact]) -> None:
		"""Grava ou substitui fatos pelo `id`."""
		...

	async def set_status(self, fact_id: str, status: FactStatus) -> None:
		"""Troca o status de um fato ja gravado (active/superseded)."""
		...

	async def list_by_member(
		self,
		channel_id: str,
		subject_id: str,
		*,
		limit: int = 8,
		include_superseded: bool = False,
	) -> list[Fact]:
		"""Fatos do membro, mais recentes primeiro."""
		...

	async def search(self, query: FactQuery) -> list[FactHit]:
		"""Busca hibrida de fatos ativos do membro, mais relevantes primeiro."""
		...


class FactExtractor(Protocol):
	"""Extrai fatos candidatos de um episodio fechado."""

	async def extract(self, episode: Episode, members: Sequence[MemberEntry]) -> list[FactCandidate]: ...


class FactReconciler(Protocol):
	"""Decide se cada candidato cria, atualiza, substitui ou ignora frente aos parecidos."""

	async def reconcile(
		self,
		episode: Episode,
		candidates: Sequence[ValidFactCandidate],
		similar: Mapping[int, Sequence[Fact]],
	) -> list[ReconcileDecision]: ...


@dataclass(frozen=True)
class LearningJob:
	episode_key: str
	channel_id: str
	first_seq: int
	last_seq: int
	attempts: int = 0


class LearningQueue(Protocol):
	"""Fila de episodios a aprender: enfileirar, pegar o proximo, concluir, falhar."""

	async def enqueue(self, episodes: Sequence[Episode]) -> int:
		"""Enfileira episodios ainda nao vistos (idempotente por episode_key); devolve quantos entraram."""
		...

	async def claim_next(self, *, max_attempts: int = 3) -> LearningJob | None:
		"""Pega o proximo job pendente (com tentativas abaixo do limite), ou None."""
		...

	async def complete(self, episode_key: str) -> None:
		"""Marca o job como concluido."""
		...

	async def fail(self, episode_key: str, error: str, *, max_attempts: int = 3) -> bool:
		"""Incrementa tentativas; marca failed se atingiu max_attempts (devolve True), senao volta para pending."""
		...


@dataclass(frozen=True)
class MemberFactsVersion:
	channel_id: str
	member_id: str
	facts_version: int


class ProfileStore(Protocol):
	"""Cartoes de perfil por membro e versao dos fatos para saber quando regenerar."""

	async def get(self, channel_id: str, member_id: str) -> Profile | None: ...

	async def save(self, profile: Profile) -> None: ...

	async def bump_facts_version(self, channel_id: str, member_id: str) -> int:
		"""Sobe a versao de fatos do membro (chamado quando fato e gravado ou trocado)."""
		...

	async def members_needing_refresh(self) -> list[MemberFactsVersion]:
		"""Membros cujo facts_version passou do que o cartao atual ja viu."""
		...


class ProfileWriter(Protocol):
	"""Resume os fatos ativos num cartao curto: de um membro ou do grupo."""

	async def write(self, *, member_name: str, facts: Sequence[Fact], max_chars: int = 600) -> str: ...

	async def write_group(self, *, facts: Sequence[Fact], max_chars: int = 1500) -> str:
		"""Cartao do grupo a partir dos fatos do grupo (as licoes do bot nao passam por aqui)."""
		...
