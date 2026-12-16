"""Suites de contrato das portas: a mesma suite roda contra o fake e contra o adapter real."""

from abc import ABC, abstractmethod
from dataclasses import replace
from datetime import timedelta

from brain.application.ports import (
	EpisodeIndex,
	EpisodeQuery,
	FactQuery,
	FactStore,
	LearningQueue,
	MemberDirectory,
	MessageLog,
	ProfileStore,
)
from brain.domain.episodes import Episode, segment
from brain.domain.facts import Fact
from brain.domain.profiles import Profile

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

	async def test_range_devolve_so_o_intervalo_do_canal_em_ordem(self):
		log = await self.make()
		await log.append([msg(1, 0), msg(3, 2), msg(2, 1), msg(4, 3), msg(2, 1, channel="c2")])
		got = await log.range("c1", 2, 3)
		assert [m.seq for m in got] == [2, 3]
		assert all(m.channel_id == "c1" for m in got)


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


def make_fact(
	fact_id: str,
	statement: str,
	*,
	channel_id: str = "c1",
	subject_id: str = "id-bruno",
	kind: str = "opiniao",
	source: str = "self",
	minute: float = 0,
	status: str = "active",
) -> Fact:
	return Fact(
		id=fact_id,
		channel_id=channel_id,
		subject_id=subject_id,
		kind=kind,  # type: ignore[arg-type]
		statement=statement,
		source=source,  # type: ignore[arg-type]
		evidence=("c1-m1",),
		episode_key=f"{channel_id}:1",
		observed_at=later(minute),
		status=status,  # type: ignore[arg-type]
	)


class FactStoreContract(ABC):
	@abstractmethod
	async def make(self) -> FactStore: ...

	async def test_salva_e_lista_ativos_do_membro_mais_recentes_primeiro(self):
		store = await self.make()
		await store.save(
			[
				make_fact("f1", "Bruno gosta de café.", minute=10),
				make_fact("f2", "Bruno acha Elden Ring difícil.", minute=30),
				make_fact("f3", "Ana gosta de chá.", subject_id="id-ana", minute=40),
				make_fact("f4", "Bruno em outro canal.", channel_id="c2", minute=50),
			]
		)
		found = await store.list_by_member("c1", "id-bruno")
		assert [f.id for f in found] == ["f2", "f1"]

	async def test_set_status_tira_das_consultas_ativas_mas_preserva_no_historico(self):
		store = await self.make()
		await store.save([make_fact("f1", "Bruno joga LoL todo dia.", minute=10)])
		await store.set_status("f1", "superseded")
		assert await store.list_by_member("c1", "id-bruno") == []
		all_facts = await store.list_by_member("c1", "id-bruno", include_superseded=True)
		assert [(f.id, f.status) for f in all_facts] == [("f1", "superseded")]
		assert await store.search(FactQuery(channel_id="c1", subject_id="id-bruno", text="LoL")) == []

	async def test_busca_hibrida_filtra_por_canal_membro_e_ativos(self):
		store = await self.make()
		await store.save(
			[
				make_fact("f1", "Bruno acha Elden Ring difícil demais.", minute=10),
				make_fact("f2", "Bruno gosta de churrasco no sábado.", minute=20),
				make_fact("f3", "Ana ama Elden Ring.", subject_id="id-ana", minute=30),
				make_fact("f4", "Bruno jogava Elden Ring antigo.", minute=5, status="superseded"),
			]
		)
		hits = await store.search(FactQuery(channel_id="c1", subject_id="id-bruno", text="Elden Ring", limit=2))
		assert hits
		assert hits[0].fact.id == "f1"
		assert all(h.fact.subject_id == "id-bruno" and h.fact.status == "active" for h in hits)

	async def test_salvar_com_mesmo_id_atualiza_sem_duplicar(self):
		store = await self.make()
		await store.save([make_fact("f1", "Bruno joga LoL.", minute=10)])
		await store.save([make_fact("f1", "Bruno joga LoL à noite.", minute=20)])
		found = await store.list_by_member("c1", "id-bruno", include_superseded=True)
		assert [(f.id, f.statement) for f in found] == [("f1", "Bruno joga LoL à noite.")]


class LearningQueueContract(ABC):
	@abstractmethod
	async def make(self) -> LearningQueue: ...

	async def test_enfileirar_e_idempotente_e_consome_em_ordem(self):
		queue = await self.make()
		ep1 = episode(1, 0, ("bruno", "oi"))
		ep2 = episode(10, 60, ("ana", "oi"))
		assert await queue.enqueue([ep1, ep2]) == 2
		assert await queue.enqueue([ep1]) == 0
		j1 = await queue.claim_next()
		assert j1 is not None and j1.episode_key == ep1.key and (j1.first_seq, j1.last_seq) == (1, 1)
		await queue.complete(j1.episode_key)
		j2 = await queue.claim_next()
		assert j2 is not None and j2.episode_key == ep2.key
		await queue.complete(j2.episode_key)
		assert await queue.claim_next() is None

	async def test_fail_devolve_para_a_fila_ate_esgotar_tentativas(self):
		queue = await self.make()
		ep1 = episode(1, 0, ("bruno", "oi"))
		ep2 = episode(10, 60, ("ana", "oi"))
		await queue.enqueue([ep1, ep2])

		j1 = await queue.claim_next(max_attempts=2)
		assert j1 is not None and j1.episode_key == ep1.key and j1.attempts == 0
		assert await queue.fail(ep1.key, "timeout", max_attempts=2) is False

		j1_again = await queue.claim_next(max_attempts=2)
		assert j1_again is not None and j1_again.episode_key == ep1.key and j1_again.attempts == 1
		assert await queue.fail(ep1.key, "timeout 2", max_attempts=2) is True

		j2 = await queue.claim_next(max_attempts=2)
		assert j2 is not None and j2.episode_key == ep2.key


class MemberDirectoryContract(ABC):
	@abstractmethod
	async def make(self) -> MemberDirectory: ...

	async def test_registra_nomes_humanos_ignora_bot_e_resolve_por_id_ou_nome(self):
		directory = await self.make()
		await directory.record(
			[
				msg(1, 0, "oi", "bruno"),
				msg(2, 5, "eu sou bot", "elmatadore", from_bot=True),
				msg(3, 10, "mudei de nick", "ana"),
			]
		)
		# Mesmo autor com apelido novo depois
		renamed = replace(msg(4, 20, "oi de novo", "bruno"), author_name="Brunão")
		await directory.record([renamed])

		members = await directory.list_channel("c1")
		assert [m.author_id for m in members] == ["id-bruno", "id-ana"]
		assert members[0].display_name == "Brunão"
		assert set(members[0].names) == {"Bruno", "Brunão"}

		by_old_name = await directory.resolve("c1", "bruno")
		by_new_name = await directory.resolve("c1", "BRUNÃO")
		by_id = await directory.resolve("c1", "id-bruno")
		assert by_old_name is not None and by_old_name.author_id == "id-bruno"
		assert by_new_name is not None and by_new_name.author_id == "id-bruno"
		assert by_id is not None and by_id.author_id == "id-bruno"
		assert await directory.resolve("c1", "elmatadore") is None
		assert await directory.resolve("c2", "bruno") is None


class ProfileStoreContract(ABC):
	@abstractmethod
	async def make(self) -> ProfileStore: ...

	async def test_sobe_versao_salva_cartao_e_lista_so_quem_precisa_regenerar(self):
		store = await self.make()
		assert await store.get("c1", "id-bruno") is None
		assert await store.members_needing_refresh() == []

		assert await store.bump_facts_version("c1", "id-bruno") == 1
		assert await store.bump_facts_version("c1", "id-ana") == 1
		stale = await store.members_needing_refresh()
		assert {(s.channel_id, s.member_id, s.facts_version) for s in stale} == {
			("c1", "id-bruno", 1),
			("c1", "id-ana", 1),
		}

		card = Profile("c1", "id-bruno", "Bruno largou Elden Ring.", 1, later(10))
		await store.save(card)
		assert await store.get("c1", "id-bruno") == card
		stale_after = await store.members_needing_refresh()
		assert [(s.channel_id, s.member_id, s.facts_version) for s in stale_after] == [("c1", "id-ana", 1)]

		assert await store.bump_facts_version("c1", "id-bruno") == 2
		stale_again = await store.members_needing_refresh()
		assert {(s.member_id, s.facts_version) for s in stale_again} == {("id-bruno", 2), ("id-ana", 1)}
