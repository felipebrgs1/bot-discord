from brain.application.search import Search

from .contracts import episode
from .fakes import FakeClock, FakeEpisodeIndex
from .helpers import later


async def setup(minute: float = 10_000):
	index = FakeEpisodeIndex()
	await index.add(
		[
			episode(1, 0, ("bruno", "valorant antigo")),
			episode(10, 9000, ("bruno", "valorant recente"), ("ana", "bora valorant")),
			*[episode(100 + i * 10, 9100 + i * 10, ("caio", f"valorant partida {i}")) for i in range(15)],
		]
	)
	return Search(index, FakeClock(later(minute)))


async def test_devolve_os_episodios_mais_relevantes_do_canal():
	search = await setup()
	hits = await search.run("c1", "bora valorant")
	assert hits[0].transcript == "Bruno: valorant recente\nAna: bora valorant"
	assert len(hits) == 5


async def test_pergunta_vazia_nao_busca():
	search = await setup()
	assert await search.run("c1", "   ") == []


async def test_dias_vira_o_periodo_contado_de_agora():
	search = await setup(minute=9000 + 60)
	hits = await search.run("c1", "valorant", days=1, author_id="id-bruno")
	assert [h.transcript for h in hits] == ["Bruno: valorant recente\nAna: bora valorant"]


async def test_limite_fica_entre_1_e_10():
	search = await setup()
	assert len(await search.run("c1", "valorant", limit=50)) == 10
	assert len(await search.run("c1", "valorant", limit=0)) == 1
