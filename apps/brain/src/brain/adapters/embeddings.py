"""Embeddings pelo OpenRouter (POST /embeddings).

Classe propria em vez do OpenAIEmbeddings do LangChain: o modelo usado
(perplexity/pplx-embed-v2-context) codifica pergunta e documento de formas
diferentes, e o cliente da OpenAI manda os dois iguais. Aqui `embed_documents`
vai como search_document e `embed_query` como search_query.

Os vetores voltam sem normalizar (int8 por baixo): comparar por cosseno.
"""

from typing import Any

import httpx
from langchain_core.embeddings import Embeddings

DEFAULT_BATCH_SIZE = 32
TIMEOUT_SECONDS = 30.0


class OpenRouterEmbeddings(Embeddings):
	def __init__(
		self,
		*,
		base_url: str,
		model: str,
		api_key: str,
		batch_size: int = DEFAULT_BATCH_SIZE,
		async_client: httpx.AsyncClient | None = None,
		client: httpx.Client | None = None,
	) -> None:
		"""`async_client` e `client` trocam o transporte (teste, sem rede)."""
		self._url = f"{base_url.rstrip('/')}/embeddings"
		self._model = model
		self._headers = {"Authorization": f"Bearer {api_key}"}
		self._batch_size = batch_size
		self._async_client = async_client or httpx.AsyncClient(timeout=TIMEOUT_SECONDS)
		self._client = client or httpx.Client(timeout=TIMEOUT_SECONDS)

	async def aembed_documents(self, texts: list[str]) -> list[list[float]]:
		vectors: list[list[float]] = []
		for batch in self._batches(texts):
			response = await self._async_client.post(
				self._url, headers=self._headers, json=self._body(batch, "search_document")
			)
			vectors.extend(_vectors(response))
		return vectors

	async def aembed_query(self, text: str) -> list[float]:
		response = await self._async_client.post(
			self._url, headers=self._headers, json=self._body([text], "search_query")
		)
		return _vectors(response)[0]

	def embed_documents(self, texts: list[str]) -> list[list[float]]:
		vectors: list[list[float]] = []
		for batch in self._batches(texts):
			response = self._client.post(self._url, headers=self._headers, json=self._body(batch, "search_document"))
			vectors.extend(_vectors(response))
		return vectors

	def embed_query(self, text: str) -> list[float]:
		response = self._client.post(self._url, headers=self._headers, json=self._body([text], "search_query"))
		return _vectors(response)[0]

	def _batches(self, texts: list[str]) -> list[list[str]]:
		return [texts[i : i + self._batch_size] for i in range(0, len(texts), self._batch_size)]

	def _body(self, texts: list[str], input_type: str) -> dict[str, Any]:
		return {"model": self._model, "input": texts, "input_type": input_type, "encoding_format": "float"}


def _vectors(response: httpx.Response) -> list[list[float]]:
	"""Vetores na ordem das entradas (o provedor identifica cada um por `index`)."""
	if response.status_code != 200:
		raise RuntimeError(f"embeddings HTTP {response.status_code}: {response.text[:300]}")
	data: list[dict[str, Any]] = response.json()["data"]
	return [[float(x) for x in item["embedding"]] for item in sorted(data, key=lambda item: item["index"])]
