"""Orquestracao do aprendizado de episodio em LangGraph (StateGraph).

O grafo so encadeia os cinco metodos do `LearnFromEpisode`, com aresta condicional
(sem candidato valido termina sem reconciliar) e RetryPolicy nos dois nos de modelo.
"""

from collections.abc import Awaitable, Callable
from typing import Literal, NotRequired, Required, TypedDict

from langgraph.graph import END, START, StateGraph
from langgraph.types import RetryPolicy

from brain.application.learn import LearnFromEpisode
from brain.application.ports import MemberEntry
from brain.domain.episodes import Episode
from brain.domain.facts import Fact, FactCandidate, ReconcileDecision, ValidFactCandidate

DEFAULT_MODEL_RETRY = RetryPolicy(max_attempts=3, initial_interval=1.0, backoff_factor=2.0)


class LearnState(TypedDict):
	episode: Required[Episode]
	members: NotRequired[list[MemberEntry]]
	candidates: NotRequired[list[FactCandidate]]
	valid: NotRequired[list[ValidFactCandidate]]
	similar: NotRequired[dict[int, list[Fact]]]
	decisions: NotRequired[list[ReconcileDecision]]
	saved: NotRequired[int]


def build_learn_graph(
	learn: LearnFromEpisode,
	*,
	retry_policy: RetryPolicy = DEFAULT_MODEL_RETRY,
) -> Callable[[Episode], Awaitable[int]]:
	"""Compila o grafo e devolve uma funcao `Episode -> numero de fatos gravados`."""

	async def extract_node(state: LearnState) -> dict[str, object]:
		candidates, members = await learn.extract(state["episode"])
		return {"candidates": candidates, "members": members}

	def validate_node(state: LearnState) -> dict[str, object]:
		valid = learn.validate(state["episode"], state.get("candidates", []), state.get("members", []))
		return {"valid": valid}

	def has_valid(state: LearnState) -> Literal["recall_similar", "done"]:
		return "recall_similar" if state.get("valid") else "done"

	async def recall_node(state: LearnState) -> dict[str, object]:
		similar = await learn.recall_similar(state["episode"], state.get("valid", []))
		return {"similar": similar}

	async def reconcile_node(state: LearnState) -> dict[str, object]:
		decisions = await learn.reconcile(state["episode"], state.get("valid", []), state.get("similar", {}))
		return {"decisions": decisions}

	async def persist_node(state: LearnState) -> dict[str, object]:
		saved = await learn.persist(
			state["episode"],
			state.get("valid", []),
			state.get("similar", {}),
			state.get("decisions", []),
		)
		return {"saved": saved}

	graph = StateGraph(LearnState)
	# Tipagem: langgraph declara CachePolicy sem parametro nos overloads de add_node.
	graph.add_node("extract", extract_node, retry_policy=retry_policy)  # pyright: ignore[reportUnknownMemberType]
	graph.add_node("validate", validate_node)  # pyright: ignore[reportUnknownMemberType]
	graph.add_node("recall_similar", recall_node)  # pyright: ignore[reportUnknownMemberType]
	graph.add_node("reconcile", reconcile_node, retry_policy=retry_policy)  # pyright: ignore[reportUnknownMemberType]
	graph.add_node("persist", persist_node)  # pyright: ignore[reportUnknownMemberType]

	graph.add_edge(START, "extract")
	graph.add_edge("extract", "validate")
	graph.add_conditional_edges("validate", has_valid, {"recall_similar": "recall_similar", "done": END})
	graph.add_edge("recall_similar", "reconcile")
	graph.add_edge("reconcile", "persist")
	graph.add_edge("persist", END)

	compiled = graph.compile()  # pyright: ignore[reportUnknownMemberType]

	async def run(episode: Episode) -> int:
		result = await compiled.ainvoke({"episode": episode, "saved": 0})  # pyright: ignore[reportUnknownMemberType]
		return int(result.get("saved", 0))

	return run
