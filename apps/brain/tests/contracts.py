"""Suites de contrato das portas: a mesma suite roda contra o fake e contra o adapter real."""

from abc import ABC, abstractmethod
from datetime import timedelta

from brain.application.ports import EpisodeIndex, EpisodeQuery, MessageLog
from brain.domain.episodes import Episode, segment

from .helpers import later, msg


class MessageLogContract(ABC):
	@abstractmethod
	async def make(self) -> MessageLog: ...

	async def test_guarda_so_as_novas_e_devolve_quais_eram(self):
		log = await self.make()
		assert [m.seq for m in await log.append([msg(1, 0), msg(2, 1)])] == [1, 2]
		assert [m.seq for m in await log.append([msg(2, 1), msg(3, 2)])] == [3]

	async def test_cursor_e_o_maior_seq_do_canal(self):
		log = await self.make()
		assert await log.cursor("c1") == 0
		await log.append([msg(4, 0), msg(9, 1), msg(30, 2, channel="c2")])
		assert await log.cursor("c1") == 9
		assert await log.cursor("c2") == 30

	async def test_sem_indexar_traz_o_que_veio_depois_da_marca_em_ordem_ate_o_limite(self):
		log = await self.make()
		await log.append([msg(3, 2), msg(1, 0), msg(2, 1), msg(4, 3, channel="c2")])
		assert [m.seq for m in await log.unindexed("c1", 10)] == [1, 2, 3]
		assert [m.seq for m in await log.unindexed("c1", 2)] == [1, 2]
		await log.mark_indexed("c1", 2)
		assert [m.seq for m in await log.unindexed("c1", 10)] == [3]

	async def test_mensagem_volta_como_foi_gravada(self):
		log = await self.make()
		sent = msg(1, 0, "ficou puto no Valorant", "bruno", from_bot=True)
		await log.append([sent])
		assert await log.unindexed("c1", 10) == [sent]

	async def test_marca_de_indexado_nunca_anda_para_tras(self):
		log = await self.make()
		await log.append([msg(1, 0), msg(2, 1), msg(3, 2)])
		await log.mark_indexed("c1", 3)
		await log.mark_indexed("c1", 1)
		assert await log.unindexed("c1", 10) == []

	async def test_lista_so_os_canais_com_mensagem_por_indexar(self):
		log = await self.make()
		await log.append([msg(1, 0), msg(2, 0, channel="c2")])
		await log.mark_indexed("c1", 1)
		assert await log.channels_with_unindexed() == ["c2"]


def episode(first_seq: int, minute: float, *lines: tuple[str, str], channel: str = "c1") -> Episode:
	"""Episodio fechado com uma mensagem por (autor, texto), um minuto entre elas."""
	messages = [msg(first_seq + i, minute + i, body, author, channel=channel) for i, (author, body) in enumerate(lines)]
	(closed,), _ = segment(messages, now=later(minute + 10_000))
	return closed


class EpisodeIndexContract(ABC):
	@abstractmethod
	async def make(self) -> EpisodeIndex: ...

	async def test_acha_o_episodio_pela_palavra_e_devolve_a_transcricao(self):
		index = await self.make()
		await index.add(
			[
				episode(1, 0, ("bruno", "ficou puto no Valorant de novo"), ("ana", "kkkk normal")),
				episode(10, 100, ("ana", "alguém viu o trailer do filme?")),
				episode(20, 200, ("caio", "que horas é o churrasco sábado?")),
				episode(30, 300, ("ana", "passei na prova de cálculo")),
				episode(40, 400, ("caio", "meu pc pifou de novo")),
				episode(50, 500, ("ana", "bom dia grupo")),
			]
		)
		hits = await index.search(EpisodeQuery(channel_id="c1", text="valorant"))
		assert hits[0].transcript == "Bruno: ficou puto no Valorant de novo\nAna: kkkk normal"
		assert hits[0].started_at == later(0)
		assert hits[0].ended_at == later(1)
		assert hits[0].channel_id == "c1"

	async def test_busca_so_no_canal_pedido(self):
		index = await self.make()
		await index.add([episode(1, 0, ("bruno", "bora jogar valorant"), channel="c2")])
		assert await index.search(EpisodeQuery(channel_id="c1", text="valorant")) == []

	async def test_filtra_por_quem_falou(self):
		index = await self.make()
		await index.add(
			[
				episode(1, 0, ("bruno", "valorant hoje?")),
				episode(10, 100, ("ana", "valorant amanhã"), ("caio", "bora")),
			]
		)
		hits = await index.search(EpisodeQuery(channel_id="c1", text="valorant", author_id="id-caio"))
		assert [h.transcript for h in hits] == ["Ana: valorant amanhã\nCaio: bora"]

	async def test_filtra_por_periodo(self):
		index = await self.make()
		await index.add([episode(1, 0, ("bruno", "valorant antigo")), episode(10, 5000, ("bruno", "valorant recente"))])
		hits = await index.search(
			EpisodeQuery(channel_id="c1", text="valorant", since=later(5000) - timedelta(minutes=1))
		)
		assert [h.transcript for h in hits] == ["Bruno: valorant recente"]

	async def test_respeita_o_limite(self):
		index = await self.make()
		await index.add([episode(i * 10, i * 100, ("bruno", f"valorant partida {i}")) for i in range(1, 6)])
		assert len(await index.search(EpisodeQuery(channel_id="c1", text="valorant", limit=2))) == 2

	async def test_indexar_o_mesmo_episodio_de_novo_substitui(self):
		index = await self.make()
		await index.add([episode(1, 0, ("bruno", "valorant hoje"))])
		await index.add([episode(1, 0, ("bruno", "valorant hoje"), ("ana", "bora"))])
		hits = await index.search(EpisodeQuery(channel_id="c1", text="valorant"))
		assert [h.transcript for h in hits] == ["Bruno: valorant hoje\nAna: bora"]
