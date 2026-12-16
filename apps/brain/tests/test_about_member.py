from brain.application.about_member import AboutMember
from brain.domain.facts import Fact

from .fakes import FakeFactStore, FakeMemberDirectory
from .helpers import later, msg


async def test_consulta_por_nome_resolve_o_id_pelo_diretorio_do_canal():
	facts = FakeFactStore()
	members = FakeMemberDirectory()
	await members.record([msg(1, 0, "oi", "bruno"), msg(2, 1, "oi", "ana")])
	await facts.save(
		[
			Fact(
				id="f1",
				channel_id="c1",
				subject_id="id-bruno",
				kind="opiniao",
				statement="Bruno acha Elden Ring difícil demais.",
				source="self",
				evidence=("c1-m1",),
				episode_key="c1:1",
				observed_at=later(0),
			),
			Fact(
				id="f2",
				channel_id="c1",
				subject_id="id-bruno",
				kind="gosto",
				statement="Bruno gosta de café sem açúcar.",
				source="self",
				evidence=("c1-m2",),
				episode_key="c1:2",
				observed_at=later(10),
			),
		]
	)

	about = AboutMember(facts=facts, members=members)

	by_name = await about.facts("c1", "bruno", query="Elden Ring")
	assert by_name.subject_id == "id-bruno"
	assert by_name.display_name == "Bruno"
	assert [f.statement for f in by_name.facts] == ["Bruno acha Elden Ring difícil demais."]

	without_query = await about.facts("c1", "id-bruno")
	assert [f.id for f in without_query.facts] == ["f2", "f1"]

	unknown = await about.facts("c1", "desconhecido")
	assert unknown.subject_id is None
	assert unknown.facts == ()
