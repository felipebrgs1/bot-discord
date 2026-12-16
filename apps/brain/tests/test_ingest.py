from functools import partial

from brain.application.ingest import Ingest, IngestReport
from brain.domain.episodes import segment

from .fakes import FakeClock, FakeEpisodeIndex, FakeLearningQueue, FakeMemberDirectory, FakeMessageLog
from .helpers import later, msg


def setup(minute: float = 0, **options: object):
	log, index, clock = FakeMessageLog(), FakeEpisodeIndex(), FakeClock(later(minute))
	return log, index, clock, Ingest(log, index, clock, **options)  # type: ignore[arg-type]


async def test_conversa_que_ja_parou_vira_episodio_no_indice():
	log, index, _, ingest = setup(minute=120)
	report = await ingest.accept([msg(1, 0, "bora valorant", "bruno"), msg(2, 1, "bora", "ana")])
	assert report == IngestReport(stored=2, episodes=1)
	assert [e.transcript for e in index.episodes.values()] == ["Bruno: bora valorant\nAna: bora"]
	assert await log.unindexed("c1", 10) == []


async def test_conversa_em_andamento_espera_e_o_sweep_fecha_quando_ela_para():
	_, index, clock, ingest = setup(minute=2)
	assert await ingest.accept([msg(1, 0), msg(2, 1)]) == IngestReport(stored=2, episodes=0)
	assert index.episodes == {}
	assert await ingest.sweep() == 0
	clock.now = later(60)
	assert await ingest.sweep() == 1
	assert [e.key for e in index.episodes.values()] == ["c1:1"]


async def test_mensagem_nova_junta_com_a_conversa_que_estava_aberta():
	_, index, clock, ingest = setup(minute=2)
	await ingest.accept([msg(1, 0, "bora valorant", "bruno")])
	clock.now = later(200)
	await ingest.accept([msg(2, 3, "bora", "ana")])
	assert [e.transcript for e in index.episodes.values()] == ["Bruno: bora valorant\nAna: bora"]


async def test_reenviar_as_mesmas_mensagens_nao_duplica_nem_reindexa():
	_, index, _, ingest = setup(minute=120)
	batch = [msg(1, 0), msg(2, 1)]
	await ingest.accept(batch)
	assert await ingest.accept(batch) == IngestReport(stored=0, episodes=0)
	assert len(index.episodes) == 1


async def test_trecho_so_de_bot_nao_entra_no_indice_mas_nao_trava_a_fila():
	log, index, _, ingest = setup(minute=600)
	report = await ingest.accept([msg(1, 0, "cadê vocês?", "elmatadore", from_bot=True), msg(2, 100, "to aqui", "ana")])
	assert report == IngestReport(stored=2, episodes=1)
	assert [e.key for e in index.episodes.values()] == ["c1:2"]
	assert await log.unindexed("c1", 10) == []


async def test_historico_grande_e_indexado_em_lotes():
	_, index, _, ingest = setup(minute=10_000, batch_size=4, segmenter=partial(segment, max_messages=2))
	report = await ingest.accept([msg(i, i) for i in range(1, 12)])
	assert report == IngestReport(stored=11, episodes=6)
	assert sorted(index.episodes) == ["c1:1", "c1:11", "c1:3", "c1:5", "c1:7", "c1:9"]


async def test_cada_canal_e_cortado_separado():
	_, index, _, ingest = setup(minute=600)
	await ingest.accept([msg(1, 0, channel="c1"), msg(2, 0, channel="c2"), msg(3, 1, channel="c1")])
	assert sorted(index.episodes) == ["c1:1", "c2:2"]


async def test_cursor_do_canal_e_o_maior_seq_recebido():
	_, _, _, ingest = setup()
	assert await ingest.cursor("c1") == 0
	await ingest.accept([msg(5, 0), msg(8, 1)])
	assert await ingest.cursor("c1") == 8


async def test_indice_fora_do_ar_nao_perde_mensagem_e_a_rodada_seguinte_indexa():
	log, index, _, ingest = setup(minute=120)
	index.failing = True
	assert await ingest.accept([msg(1, 0), msg(2, 1)]) == IngestReport(stored=2, episodes=0)
	assert await log.cursor("c1") == 2
	assert await ingest.sweep() == 0
	index.failing = False
	assert await ingest.sweep() == 1
	assert [e.key for e in index.episodes.values()] == ["c1:1"]


async def test_ingestao_registra_membros_e_enfileira_episodios_fechados():
	log, index, clock = FakeMessageLog(), FakeEpisodeIndex(), FakeClock(later(120))
	queue, members = FakeLearningQueue(), FakeMemberDirectory()
	ingest = Ingest(log, index, clock, queue=queue, members=members)
	report = await ingest.accept([msg(1, 0, "adoro café", "bruno"), msg(2, 1, "eu também", "ana")])
	assert report == IngestReport(stored=2, episodes=1)
	assert sorted(queue.jobs) == ["c1:1"]
	resolved = await members.resolve("c1", "bruno")
	assert resolved is not None and resolved.author_id == "id-bruno"
