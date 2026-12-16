from brain.application.turn_context import TurnContext, TurnContextRequest
from brain.domain.episodes import Episode
from brain.domain.facts import Fact
from brain.domain.profiles import Profile

from .fakes import FakeEpisodeIndex, FakeFactStore, FakeMemberDirectory, FakeProfileStore
from .helpers import later, msg


def setup():
	profiles = FakeProfileStore()
	facts = FakeFactStore()
	episodes = FakeEpisodeIndex()
	members = FakeMemberDirectory()
	ctx = TurnContext(profiles=profiles, facts=facts, episodes=episodes, members=members)
	return profiles, facts, episodes, members, ctx


async def test_contexto_traz_o_cartao_de_quem_fala_e_de_quem_foi_citado_por_id():
	profiles, facts, episodes, members, ctx = setup()
	await members.record([msg(1, 0, "oi", "ana"), msg(2, 1, "oi", "bruno")])
	await profiles.save(Profile("c1", "id-ana", "Joga Terraria às sextas. Odeia spoiler.", 1, later(0)))
	await profiles.save(Profile("c1", "id-bruno", "Largou Elden Ring no segundo chefe.", 1, later(0)))
	await facts.save(
		[
			Fact(
				"f1",
				"c1",
				"id-bruno",
				"opiniao",
				"Bruno só joga soulslike se for coop.",
				"self",
				("c1-m1",),
				"c1:1",
				later(10),
			)
		]
	)
	await episodes.add([Episode(channel_id="c1", messages=(msg(10, 100, "tentei soulslike e desisti", "bruno"),))])

	res = await ctx.build(
		TurnContextRequest(
			channel_id="c1",
			author_id="id-ana",
			text="ele vai gostar desse soulslike?",
			mentioned_ids=("id-bruno",),
		)
	)
	assert "[perfil de Ana]\nJoga Terraria às sextas. Odeia spoiler." in res.context
	assert "[perfil de Bruno, citado na mensagem]\nLargou Elden Ring no segundo chefe." in res.context
	assert "[o que você sabe sobre o assunto]" in res.context
	assert "Bruno só joga soulslike se for coop." in res.context
	assert "[conversa antiga parecida" in res.context
	assert "tentei soulslike e desisti" in res.context
	assert [s.kind for s in res.sections] == ["speaker_profile", "mentioned_profile", "facts", "episodes"]


async def test_nome_no_texto_resolve_o_citado_pelo_diretorio_do_canal():
	profiles, _, _, members, ctx = setup()
	await members.record([msg(1, 0, "oi", "ana"), msg(2, 1, "oi", "bruno")])
	await profiles.save(Profile("c1", "id-bruno", "Largou Elden Ring no segundo chefe.", 1, later(0)))

	res = await ctx.build(
		TurnContextRequest(
			channel_id="c1",
			author_id="id-ana",
			text="o Bruno vai gostar desse jogo?",
		)
	)
	assert "[perfil de Bruno, citado na mensagem]" in res.context
	assert "Largou Elden Ring no segundo chefe." in res.context


async def test_sem_cartao_usa_os_fatos_mais_recentes():
	_, facts, _, members, ctx = setup()
	await members.record([msg(1, 0, "oi", "ana"), msg(2, 1, "oi", "bruno")])
	await facts.save(
		[
			Fact(
				"f1", "c1", "id-bruno", "opiniao", "Bruno acha soulslike difícil.", "self", ("c1-m2",), "c1:1", later(5)
			),
		]
	)

	res = await ctx.build(
		TurnContextRequest(
			channel_id="c1",
			author_id="id-ana",
			text="e o Bruno?",
		)
	)
	assert "[perfil de Bruno, citado na mensagem]" in res.context
	assert "- Bruno acha soulslike difícil." in res.context


async def test_falha_numa_das_buscas_nao_derruba_as_outras_secoes():
	profiles, _, episodes, members, ctx = setup()
	await members.record([msg(1, 0, "oi", "ana")])
	await profiles.save(Profile("c1", "id-ana", "Joga Terraria às sextas.", 1, later(0)))
	episodes.failing = True

	res = await ctx.build(TurnContextRequest(channel_id="c1", author_id="id-ana", text="oi"))
	assert "[perfil de Ana]\nJoga Terraria às sextas." in res.context
	assert [s.kind for s in res.sections] == ["speaker_profile"]


async def test_episodio_ja_presente_em_recent_message_ids_nao_entra():
	_, _, episodes, members, ctx = setup()
	await members.record([msg(1, 0, "oi", "ana")])
	await episodes.add([Episode(channel_id="c1", messages=(msg(10, 100, "tentei Hollow Knight e desisti", "bruno"),))])

	res = await ctx.build(
		TurnContextRequest(
			channel_id="c1",
			author_id="id-ana",
			text="Hollow Knight",
			recent_message_ids=("c1-m10",),
		)
	)
	assert "Hollow Knight" not in res.context
	assert res.sections == ()
