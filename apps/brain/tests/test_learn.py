from brain.application.learn import LearnFromEpisode, LearnWorker
from brain.domain.episodes import Episode, Message
from brain.domain.facts import FactCandidate, ReconcileDecision

from .fakes import (
	FakeFactExtractor,
	FakeFactReconciler,
	FakeFactStore,
	FakeLearningQueue,
	FakeMemberDirectory,
	FakeMessageLog,
	FakeProfileStore,
)
from .helpers import msg


def ep(*messages: Message) -> Episode:
	return Episode(channel_id="c1", messages=messages)


def setup():
	facts = FakeFactStore()
	members = FakeMemberDirectory()
	extractor = FakeFactExtractor()
	reconciler = FakeFactReconciler()
	seq = iter(range(1, 100))
	learn = LearnFromEpisode(
		facts=facts,
		members=members,
		extractor=extractor,
		reconciler=reconciler,
		new_id=lambda: f"f{next(seq)}",
	)
	return facts, members, extractor, reconciler, learn


async def test_episodio_sem_candidato_valido_nao_chama_a_reconciliacao():
	_, _, extractor, reconciler, learn = setup()
	episode = ep(msg(1, 0, "kkkk", "bruno"))
	# Extrator devolve candidato invalido (tipo desconhecido)
	extractor.results[episode.key] = [FactCandidate("id-bruno", "invalido", "Bruno riu.", "self", ("c1-m1",))]
	saved = await learn.run(episode)
	assert saved == 0
	assert reconciler.calls == 0


async def test_fato_repetido_vira_noop_e_nao_duplica():
	facts, _, extractor, reconciler, learn = setup()
	ep1 = ep(msg(1, 0, "adoro Elden Ring", "bruno"))
	ep2 = ep(msg(2, 60, "Elden Ring é bom demais", "bruno"))
	cand1 = FactCandidate("id-bruno", "gosto", "Bruno adora Elden Ring.", "self", ("c1-m1",))
	cand2 = FactCandidate("id-bruno", "gosto", "Bruno gosta muito de Elden Ring.", "self", ("c1-m2",))
	extractor.results[ep1.key] = [cand1]
	extractor.results[ep2.key] = [cand2]
	reconciler.decisions = [
		[ReconcileDecision(candidate_index=0, action="add")],
		[ReconcileDecision(candidate_index=0, action="noop")],
	]
	assert await learn.run(ep1) == 1
	assert await learn.run(ep2) == 0
	stored = await facts.list_by_member("c1", "id-bruno", include_superseded=True)
	assert [f.statement for f in stored] == ["Bruno adora Elden Ring."]


async def test_fato_que_mudou_troca_o_antigo():
	facts, _, extractor, reconciler, learn = setup()
	ep1 = ep(msg(1, 0, "jogo LoL todo dia", "bruno"))
	ep2 = ep(msg(2, 60, "larguei o LoL de vez", "bruno"))
	extractor.results[ep1.key] = [FactCandidate("id-bruno", "habito", "Bruno joga LoL todo dia.", "self", ("c1-m1",))]
	extractor.results[ep2.key] = [FactCandidate("id-bruno", "habito", "Bruno largou o LoL de vez.", "self", ("c1-m2",))]
	reconciler.decisions = [
		[ReconcileDecision(candidate_index=0, action="add")],
		[ReconcileDecision(candidate_index=0, action="supersede", target_fact_id="f1")],
	]
	assert await learn.run(ep1) == 1
	assert await learn.run(ep2) == 1
	active = await facts.list_by_member("c1", "id-bruno")
	all_facts = await facts.list_by_member("c1", "id-bruno", include_superseded=True)
	assert [f.statement for f in active] == ["Bruno largou o LoL de vez."]
	assert {(f.statement, f.status) for f in all_facts} == {
		("Bruno joga LoL todo dia.", "superseded"),
		("Bruno largou o LoL de vez.", "active"),
	}


async def test_extrator_fora_do_ar_devolve_o_episodio_para_a_fila():
	_, _, extractor, _, learn = setup()
	log = FakeMessageLog()
	queue = FakeLearningQueue()
	m1 = msg(1, 0, "adoro café", "bruno")
	await log.append([m1])
	episode = ep(m1)
	await queue.enqueue([episode])

	extractor.failing = True
	worker = LearnWorker(queue=queue, log=log, run_episode=learn.run, max_attempts=3)
	assert await worker.step() is True
	assert queue.jobs[episode.key].status == "pending"
	assert queue.jobs[episode.key].attempts == 1

	extractor.failing = False
	extractor.results[episode.key] = [FactCandidate("id-bruno", "gosto", "Bruno adora café.", "self", ("c1-m1",))]
	assert await worker.step() is True
	assert queue.jobs[episode.key].status == "done"


async def test_depois_de_n_tentativas_o_episodio_e_marcado_como_falho_e_a_fila_anda():
	facts, _, extractor, reconciler, learn = setup()
	log = FakeMessageLog()
	queue = FakeLearningQueue()
	m1 = msg(1, 0, "primeira conversa", "bruno")
	m2 = msg(2, 60, "adoro Hollow Knight", "ana")
	await log.append([m1, m2])
	ep1, ep2 = ep(m1), ep(m2)
	await queue.enqueue([ep1, ep2])

	extractor.fail_keys.add(ep1.key)
	extractor.results[ep2.key] = [FactCandidate("id-ana", "gosto", "Ana adora Hollow Knight.", "self", ("c1-m2",))]
	reconciler.decisions = [[ReconcileDecision(candidate_index=0, action="add")]]

	worker = LearnWorker(queue=queue, log=log, run_episode=learn.run, max_attempts=2)
	assert await worker.step() is True  # ep1 tentativa 1 -> pending
	assert queue.jobs[ep1.key].status == "pending"
	assert await worker.step() is True  # ep1 tentativa 2 -> failed
	assert queue.jobs[ep1.key].status == "failed"
	assert queue.jobs[ep1.key].attempts == 2
	assert await worker.step() is True  # agora ep2 roda
	assert queue.jobs[ep2.key].status == "done"
	assert [f.statement for f in await facts.list_by_member("c1", "id-ana")] == ["Ana adora Hollow Knight."]
	assert await worker.step() is False  # fila vazia


async def test_o_que_e_do_grupo_vira_fato_do_grupo_e_nao_de_quem_falou():
	facts, _, extractor, _, learn = setup()
	episode = ep(msg(1, 0, "sextou é sagrado, ninguém marca nada na sexta", "bruno"))
	extractor.results[episode.key] = [
		FactCandidate("group:c1", "combinado", "Sextou é sagrado: ninguém marca nada na sexta.", "other", ("c1-m1",))
	]
	assert await learn.run(episode) == 1
	assert [f.kind for f in await facts.list_by_member("c1", "group:c1")] == ["combinado"]
	assert await facts.list_by_member("c1", "id-bruno") == []


async def test_correcao_feita_ao_bot_vira_licao_do_bot():
	facts, _, extractor, _, learn = setup()
	episode = ep(msg(1, 0, "não é Kaio, é Caio, para de errar", "bruno"))
	extractor.results[episode.key] = [FactCandidate("bot", "licao", "Não chamar o Caio de Kaio.", "other", ("c1-m1",))]
	assert await learn.run(episode) == 1
	assert [(f.kind, f.statement) for f in await facts.list_by_member("c1", "bot")] == [
		("licao", "Não chamar o Caio de Kaio.")
	]


async def test_licao_e_fato_do_grupo_marcam_o_cartao_do_grupo_para_regenerar():
	facts, members, extractor, reconciler, _ = setup()
	profiles = FakeProfileStore()
	learn = LearnFromEpisode(
		facts=facts,
		members=members,
		extractor=extractor,
		reconciler=reconciler,
		profiles=profiles,
	)
	episode = ep(msg(1, 0, "não é Kaio, é Caio", "bruno"), msg(2, 1, "sextou é sagrado", "bruno"))
	extractor.results[episode.key] = [
		FactCandidate("bot", "licao", "Não chamar o Caio de Kaio.", "other", ("c1-m1",)),
		FactCandidate("group:c1", "piada_interna", "Sextou é sagrado.", "other", ("c1-m2",)),
	]
	assert await learn.run(episode) == 2
	stale = await profiles.members_needing_refresh()
	assert [(s.member_id, s.facts_version) for s in stale] == [("group:c1", 1)]
