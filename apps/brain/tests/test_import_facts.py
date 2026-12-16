from brain.application.import_facts import ImportLegacyFacts, LegacyFact

from .fakes import FakeClock, FakeFactStore, FakeProfileStore
from .helpers import later


def wire(statement: str = "Bruno joga LoL.", subject_id: str = "id-bruno", kind: str = "fato") -> LegacyFact:
	return LegacyFact(channel_id="c1", subject_id=subject_id, kind=kind, statement=statement)


def make() -> tuple[FakeFactStore, FakeProfileStore, ImportLegacyFacts]:
	facts, profiles = FakeFactStore(), FakeProfileStore()
	return facts, profiles, ImportLegacyFacts(facts=facts, profiles=profiles, clock=FakeClock(later(0)))


async def test_fato_legado_importado_duas_vezes_nao_duplica():
	facts, _, importer = make()
	first = await importer.run([wire(), wire("A sexta é sagrada.", "group:c1", "combinado")])
	again = await importer.run([wire(), wire("A sexta é sagrada.", "group:c1", "combinado")])
	assert (first.imported, first.skipped) == (2, 0)
	assert (again.imported, again.skipped) == (0, 2)
	assert len(await facts.list_by_member("c1", "id-bruno")) == 1
	assert len(await facts.list_by_member("c1", "group:c1")) == 1


async def test_fato_legado_fica_marcado_como_legacy_e_marca_o_cartao_para_regenerar():
	facts, profiles, importer = make()
	await importer.run([wire()])
	(fact,) = await facts.list_by_member("c1", "id-bruno")
	assert fact.source == "legacy"
	assert [(s.member_id, s.facts_version) for s in await profiles.members_needing_refresh()] == [("id-bruno", 1)]


async def test_reimportar_nao_ressuscita_fato_que_ja_foi_substituido():
	facts, _, importer = make()
	await importer.run([wire()])
	(fact,) = await facts.list_by_member("c1", "id-bruno")
	await facts.set_status(fact.id, "superseded")
	again = await importer.run([wire()])
	assert again.imported == 0
	assert await facts.list_by_member("c1", "id-bruno") == []


async def test_importacao_descarta_tipo_que_nao_combina_com_o_dono():
	facts, _, importer = make()
	report = await importer.run([wire(kind="piada_interna"), wire("x", "group:c1", "gosto"), wire("   ")])
	assert (report.imported, report.skipped) == (0, 3)
	assert facts.facts == {}
