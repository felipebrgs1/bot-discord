from collections.abc import Sequence

from langgraph.types import RetryPolicy

from brain.adapters.pipeline.learn_graph import build_learn_graph
from brain.application.learn import LearnFromEpisode
from brain.application.ports import MemberEntry
from brain.domain.episodes import Episode, Message
from brain.domain.facts import FactCandidate, ReconcileDecision

from .fakes import FakeFactExtractor, FakeFactReconciler, FakeFactStore, FakeMemberDirectory
from .helpers import msg


def ep(*messages: Message) -> Episode:
	return Episode(channel_id="c1", messages=messages)


def make_learn(extractor: FakeFactExtractor | None = None, reconciler: FakeFactReconciler | None = None):
	facts = FakeFactStore()
	members = FakeMemberDirectory()
	ext = extractor or FakeFactExtractor()
	rec = reconciler or FakeFactReconciler()
	seq = iter(range(1, 100))
	learn = LearnFromEpisode(
		facts=facts,
		members=members,
		extractor=ext,
		reconciler=rec,
		new_id=lambda: f"f{next(seq)}",
	)
	return facts, ext, rec, learn


async def test_grafo_executa_todos_os_passos_e_persiste_fatos():
	facts, extractor, reconciler, learn = make_learn()
	episode = ep(msg(1, 0, "adoro Elden Ring", "bruno"))
	extractor.results[episode.key] = [FactCandidate("id-bruno", "gosto", "Bruno adora Elden Ring.", "self", ("c1-m1",))]
	reconciler.decisions = [[ReconcileDecision(candidate_index=0, action="add")]]

	run = build_learn_graph(learn, retry_policy=RetryPolicy(max_attempts=1))
	saved = await run(episode)
	assert saved == 1
	assert [f.statement for f in await facts.list_by_member("c1", "id-bruno")] == ["Bruno adora Elden Ring."]


async def test_grafo_pula_reconciliacao_quando_nao_ha_candidato_valido():
	_, extractor, reconciler, learn = make_learn()
	episode = ep(msg(1, 0, "kkkk", "bruno"))
	extractor.results[episode.key] = [FactCandidate("id-bruno", "invalido", "Bruno riu.", "self", ("c1-m1",))]

	run = build_learn_graph(learn, retry_policy=RetryPolicy(max_attempts=1))
	assert await run(episode) == 0
	assert reconciler.calls == 0


class FlakyExtractor(FakeFactExtractor):
	def __init__(self, fail_times: int) -> None:
		super().__init__()
		self._remaining = fail_times

	async def extract(self, episode: Episode, members: Sequence[MemberEntry]) -> list[FactCandidate]:
		self.calls += 1
		if self._remaining > 0:
			self._remaining -= 1
			raise ConnectionError("falha transitória")
		return list(self.results.get(episode.key, ()))


async def test_grafo_retenta_no_de_modelo_em_falha_transitoria():
	extractor = FlakyExtractor(fail_times=1)
	facts, _, reconciler, learn = make_learn(extractor=extractor)
	episode = ep(msg(1, 0, "adoro café", "bruno"))
	extractor.results[episode.key] = [FactCandidate("id-bruno", "gosto", "Bruno adora café.", "self", ("c1-m1",))]
	reconciler.decisions = [[ReconcileDecision(candidate_index=0, action="add")]]

	run = build_learn_graph(learn, retry_policy=RetryPolicy(max_attempts=2, initial_interval=0.0, jitter=False))
	saved = await run(episode)
	assert saved == 1
	assert extractor.calls == 2
	assert len(await facts.list_by_member("c1", "id-bruno")) == 1
