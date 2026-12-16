"""Episodios: a conversa do canal cortada em trechos que fazem sentido sozinhos.

Problema: mensagem de Discord e curta ("kkkk", "vdd"); buscar mensagem solta
devolve trecho sem assunto.
Exemplo: "ficou puto no Valorant" so faz sentido com as tres falas em volta.
Solucao: a unidade de busca e o episodio, um trecho continuo de conversa que
fecha no silencio (ou num teto de tamanho, para o embedding nao diluir).
"""

from collections.abc import Sequence
from dataclasses import dataclass
from datetime import datetime, timedelta

DEFAULT_GAP = timedelta(minutes=30)
DEFAULT_MAX_MESSAGES = 40
DEFAULT_MAX_CHARS = 3000


@dataclass(frozen=True)
class Message:
	"""Mensagem do historico de um canal, como o bot guardou."""

	seq: int
	"""Ordem de chegada no bot (crescente por canal)."""
	channel_id: str
	author_id: str
	author_name: str
	message_id: str
	body: str
	created_at: datetime
	from_bot: bool = False

	@property
	def line(self) -> str:
		"""Linha da transcricao; vazia quando a mensagem nao tem texto."""
		body = " ".join(self.body.split())
		return f"{self.author_name}: {body}" if body else ""


@dataclass(frozen=True)
class Episode:
	channel_id: str
	messages: tuple[Message, ...]

	@property
	def first_seq(self) -> int:
		return self.messages[0].seq

	@property
	def last_seq(self) -> int:
		return self.messages[-1].seq

	@property
	def started_at(self) -> datetime:
		return self.messages[0].created_at

	@property
	def ended_at(self) -> datetime:
		return self.messages[-1].created_at

	@property
	def key(self) -> str:
		"""Identidade estavel: reindexar o mesmo trecho troca o episodio, nao duplica."""
		return f"{self.channel_id}:{self.first_seq}"

	@property
	def participants(self) -> tuple[str, ...]:
		"""Ids de quem falou (sem bots), na ordem em que apareceram."""
		return tuple(dict.fromkeys(m.author_id for m in self.messages if not m.from_bot))

	@property
	def transcript(self) -> str:
		return "\n".join(line for m in self.messages if (line := m.line))

	@property
	def worth_indexing(self) -> bool:
		"""Trecho so de bot (cutucao sem resposta) ou sem texto nao vira memoria."""
		return any(m.line and not m.from_bot for m in self.messages)


def segment(
	messages: Sequence[Message],
	*,
	now: datetime,
	gap: timedelta = DEFAULT_GAP,
	max_messages: int = DEFAULT_MAX_MESSAGES,
	max_chars: int = DEFAULT_MAX_CHARS,
) -> tuple[list[Episode], list[Message]]:
	"""Corta mensagens de um canal (em ordem) em episodios fechados.

	Devolve os episodios e o que sobrou: a conversa ainda em andamento, que
	volta na proxima rodada junto das mensagens novas.
	"""
	episodes: list[Episode] = []
	current: list[Message] = []
	chars = 0

	def close() -> None:
		nonlocal current, chars
		episodes.append(Episode(channel_id=current[0].channel_id, messages=tuple(current)))
		current, chars = [], 0

	for message in messages:
		size = len(message.line)
		if current and (
			message.created_at - current[-1].created_at > gap
			or len(current) >= max_messages
			or chars + size > max_chars
		):
			close()
		current.append(message)
		chars += size
	if current and now - current[-1].created_at > gap:
		close()
	return episodes, current
