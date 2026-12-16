"""Retrievers LangChain proprios: envolvem FactStore e EpisodeIndex devolvendo Document.

Separados como BaseRetriever para o roadmap 4 poder avaliar e trocar cada um isolado.
"""

from typing import Any

from langchain_core.callbacks import AsyncCallbackManagerForRetrieverRun, CallbackManagerForRetrieverRun
from langchain_core.documents import Document
from langchain_core.retrievers import BaseRetriever
from pydantic import ConfigDict

from brain.application.ports import EpisodeIndex, EpisodeQuery, FactQuery, FactStore


class FactRetriever(BaseRetriever):
	"""Busca hibrida de fatos ativos de um membro, devolvendo Documents do LangChain."""

	model_config = ConfigDict(arbitrary_types_allowed=True)

	store: Any
	channel_id: str
	subject_id: str
	limit: int = 4

	def _get_relevant_documents(self, query: str, *, run_manager: CallbackManagerForRetrieverRun) -> list[Document]:
		del query, run_manager
		raise NotImplementedError("use ainvoke (async)")

	async def _aget_relevant_documents(
		self, query: str, *, run_manager: AsyncCallbackManagerForRetrieverRun
	) -> list[Document]:
		del run_manager
		store: FactStore = self.store
		hits = await store.search(
			FactQuery(channel_id=self.channel_id, subject_id=self.subject_id, text=query, limit=self.limit)
		)
		return [
			Document(
				id=hit.fact.id,
				page_content=hit.fact.statement,
				metadata={
					"fact_id": hit.fact.id,
					"channel_id": hit.fact.channel_id,
					"subject_id": hit.fact.subject_id,
					"kind": hit.fact.kind,
					"source": hit.fact.source,
					"observed_at": hit.fact.observed_at.isoformat(),
					"score": hit.score,
				},
			)
			for hit in hits
		]


class EpisodeRetriever(BaseRetriever):
	"""Busca hibrida de episodios do canal, devolvendo Documents do LangChain."""

	model_config = ConfigDict(arbitrary_types_allowed=True)

	index: Any
	channel_id: str
	limit: int = 2
	author_id: str | None = None

	def _get_relevant_documents(self, query: str, *, run_manager: CallbackManagerForRetrieverRun) -> list[Document]:
		del query, run_manager
		raise NotImplementedError("use ainvoke (async)")

	async def _aget_relevant_documents(
		self, query: str, *, run_manager: AsyncCallbackManagerForRetrieverRun
	) -> list[Document]:
		del run_manager
		index: EpisodeIndex = self.index
		hits = await index.search(
			EpisodeQuery(channel_id=self.channel_id, text=query, author_id=self.author_id, limit=self.limit)
		)
		return [
			Document(
				page_content=hit.transcript,
				metadata={
					"channel_id": hit.channel_id,
					"started_at": hit.started_at.isoformat(),
					"ended_at": hit.ended_at.isoformat(),
					"message_ids": list(hit.message_ids),
					"score": hit.score,
				},
			)
			for hit in hits
		]
