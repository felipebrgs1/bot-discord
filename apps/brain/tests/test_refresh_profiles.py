from datetime import timedelta

from brain.application.learn import LearnFromEpisode
from brain.application.refresh_profiles import RefreshProfiles
from brain.domain.episodes import Episode
from brain.domain.facts import Fact, FactCandidate, ReconcileDecision

from .contracts import make_fact
from .fakes import (
	FakeClock,
	FakeFactExtractor,
	FakeFactReconciler,
	FakeFactStore,
	FakeMemberDirectory,
	FakeProfileStore,
	FakeProfileWriter,
)
from .helpers import later, msg


async def test_so_regenera_perfil_de_quem_teve_fato_alterado():
	profiles = FakeProfileStore()
	facts = FakeFactStore()
	members = FakeMemberDirectory()
	writer = FakeProfileWriter()
	clock = FakeClock(later(0))

	await members.record([msg(1, 0, "oi", "bruno"), msg(2, 1, "oi", "ana")])
	await facts.save(
		[
			Fact("f1", "c1", "id-bruno", "opiniao", "Bruno largou Elden Ring.", "self", ("c1-m1",), "c1:1", later(0)),
			Fact("f2", "c1", "id-ana", "gosto", "Ana joga Terraria às sextas.", "self", ("c1-m2",), "c1:1", later(1)),
		]
	)
	await profiles.bump_facts_version("c1", "id-bruno")
	await profiles.bump_facts_version("c1", "id-ana")

	refresher = RefreshProfiles(
		profiles=profiles,
		facts=facts,
		members=members,
		writer=writer,
		clock=clock,
		min_interval=timedelta(minutes=30),
	)

	# Primeira rodada gera os dois
	assert await refresher.run() == 2
	assert len(writer.calls) == 2

	# Sem mudanca de fato: nao regenera ninguem
	clock.now = later(60)
	assert await refresher.run() == 0
	assert len(writer.calls) == 2

	# Novo fato so para Bruno, dentro da janela de 30min: espera
	await profiles.bump_facts_version("c1", "id-bruno")
	clock.now = later(10)
	assert await refresher.run() == 0

	# Passou o intervalo: regenera so o Bruno
	clock.now = later(35)
	assert await refresher.run() == 1
	assert writer.calls[-1][0] == "Bruno"
	bruno_profile = await profiles.get("c1", "id-bruno")
	assert bruno_profile is not None and bruno_profile.facts_version == 2


async def test_learn_sobe_facts_version_do_membro_ao_gravar_fato():
	profiles = FakeProfileStore()
	facts = FakeFactStore()
	members = FakeMemberDirectory()
	extractor = FakeFactExtractor()
	reconciler = FakeFactReconciler()
	ep = Episode(channel_id="c1", messages=(msg(1, 0, "adoro café", "bruno"),))
	extractor.results[ep.key] = [FactCandidate("id-bruno", "gosto", "Bruno adora café.", "self", ("c1-m1",))]
	reconciler.decisions = [[ReconcileDecision(candidate_index=0, action="add")]]

	learn = LearnFromEpisode(
		facts=facts,
		members=members,
		extractor=extractor,
		reconciler=reconciler,
		profiles=profiles,
		new_id=lambda: "f1",
	)
	assert await learn.run(ep) == 1
	stale = await profiles.members_needing_refresh()
	assert [(s.channel_id, s.member_id, s.facts_version) for s in stale] == [("c1", "id-bruno", 1)]


async def test_cartao_do_grupo_junta_licoes_do_bot_primeiro_e_o_que_e_do_grupo():
	profiles = FakeProfileStore()
	facts = FakeFactStore()
	writer = FakeProfileWriter()
	await facts.save(
		[
			make_fact("g1", "Sextou é sagrado.", subject_id="group:c1", kind="piada_interna", minute=5),
			make_fact("l1", "Não chamar o Caio de Kaio.", subject_id="bot", kind="licao", minute=1),
		]
	)
	await profiles.bump_facts_version("c1", "group:c1")
	refresher = RefreshProfiles(
		profiles=profiles,
		facts=facts,
		members=FakeMemberDirectory(),
		writer=writer,
		clock=FakeClock(later(0)),
	)
	assert await refresher.run() == 1
	card = await profiles.get("c1", "group:c1")
	assert card is not None
	assert card.body.startswith("Correções feitas ao bot")
	assert card.body.index("Não chamar o Caio de Kaio.") < card.body.index("Sextou é sagrado.")
	# o escritor do grupo so ve o que e do grupo; a licao entra literal, nunca resumida
	assert [(c[0], [f.id for f in c[1]]) for c in writer.calls] == [("grupo", ["g1"])]
	assert len(card.body) <= 1500


async def test_cartao_do_grupo_so_com_licoes_nao_chama_o_escritor():
	profiles = FakeProfileStore()
	facts = FakeFactStore()
	writer = FakeProfileWriter()
	await facts.save([make_fact("l1", "Não chamar o Caio de Kaio.", subject_id="bot", kind="licao")])
	await profiles.bump_facts_version("c1", "group:c1")
	refresher = RefreshProfiles(
		profiles=profiles,
		facts=facts,
		members=FakeMemberDirectory(),
		writer=writer,
		clock=FakeClock(later(0)),
	)
	assert await refresher.run() == 1
	assert writer.calls == []
	card = await profiles.get("c1", "group:c1")
	assert card is not None and "Não chamar o Caio de Kaio." in card.body
