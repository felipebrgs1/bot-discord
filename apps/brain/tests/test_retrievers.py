from brain.adapters.retrievers import EpisodeRetriever, FactRetriever
from brain.domain.episodes import Episode
from brain.domain.facts import Fact

from .fakes import FakeEpisodeIndex, FakeFactStore
from .helpers import later, msg


async def test_fact_retriever_devolve_documents_com_metadados_do_fato():
	store = FakeFactStore()
	await store.save(
		[
			Fact(
				"f1",
				"c1",
				"id-bruno",
				"opiniao",
				"Bruno acha Elden Ring difícil.",
				"self",
				("c1-m1",),
				"c1:1",
				later(0),
			)
		]
	)
	retriever = FactRetriever(store=store, channel_id="c1", subject_id="id-bruno", limit=4)
	docs = await retriever.ainvoke("Elden Ring")
	assert len(docs) == 1
	assert docs[0].page_content == "Bruno acha Elden Ring difícil."
	assert docs[0].metadata["fact_id"] == "f1"
	assert docs[0].metadata["subject_id"] == "id-bruno"
	assert docs[0].metadata["kind"] == "opiniao"
	assert docs[0].metadata["source"] == "self"


async def test_episode_retriever_devolve_documents_com_periodo_e_message_ids():
	index = FakeEpisodeIndex()
	await index.add([Episode(channel_id="c1", messages=(msg(1, 0, "tentei Hollow Knight", "bruno"),))])
	retriever = EpisodeRetriever(index=index, channel_id="c1", limit=2)
	docs = await retriever.ainvoke("Hollow Knight")
	assert len(docs) == 1
	assert docs[0].page_content == "Bruno: tentei Hollow Knight"
	assert docs[0].metadata["channel_id"] == "c1"
	assert docs[0].metadata["message_ids"] == ["c1-m1"]
