import json

import httpx
import pytest

from brain.adapters.embeddings import OpenRouterEmbeddings


def server(requests: list[httpx.Request], status: int = 200):
	"""Servidor falso: devolve um vetor por entrada, fora de ordem, com o tamanho do texto na 1a posicao."""

	def handler(request: httpx.Request) -> httpx.Response:
		requests.append(request)
		if status != 200:
			return httpx.Response(status, json={"error": {"message": "sem crédito"}})
		inputs = json.loads(request.content)["input"]
		data = [{"index": i, "embedding": [float(len(text)), -128.0]} for i, text in enumerate(inputs)]
		return httpx.Response(200, json={"data": list(reversed(data))})

	return httpx.MockTransport(handler)


def embeddings(requests: list[httpx.Request], status: int = 200, batch_size: int = 32) -> OpenRouterEmbeddings:
	transport = server(requests, status)
	return OpenRouterEmbeddings(
		base_url="https://openrouter.test/api/v1/",
		model="perplexity/pplx-embed-v2-context-0.6b",
		api_key="sk-or-teste",
		batch_size=batch_size,
		async_client=httpx.AsyncClient(transport=transport),
		client=httpx.Client(transport=transport),
	)


async def test_documentos_vao_como_search_document_com_a_chave_e_voltam_na_ordem_de_entrada():
	requests: list[httpx.Request] = []
	vectors = await embeddings(requests).aembed_documents(["Bruno: ficou puto no Valorant", "Ana: kkkk"])
	assert vectors == [[29.0, -128.0], [9.0, -128.0]]
	(request,) = requests
	assert str(request.url) == "https://openrouter.test/api/v1/embeddings"
	assert request.headers["Authorization"] == "Bearer sk-or-teste"
	assert json.loads(request.content) == {
		"model": "perplexity/pplx-embed-v2-context-0.6b",
		"input": ["Bruno: ficou puto no Valorant", "Ana: kkkk"],
		"input_type": "search_document",
		"encoding_format": "float",
	}


async def test_consulta_vai_como_search_query():
	"""O modelo codifica pergunta e documento de formas diferentes: trocar degrada a busca sem avisar."""
	requests: list[httpx.Request] = []
	assert await embeddings(requests).aembed_query("raiva no jogo de tiro") == [21.0, -128.0]
	body = json.loads(requests[0].content)
	assert (body["input"], body["input_type"]) == (["raiva no jogo de tiro"], "search_query")


async def test_muitos_documentos_vao_em_lotes():
	requests: list[httpx.Request] = []
	vectors = await embeddings(requests, batch_size=2).aembed_documents(["a", "bb", "ccc", "dddd", "eeeee"])
	assert [v[0] for v in vectors] == [1.0, 2.0, 3.0, 4.0, 5.0]
	assert [len(json.loads(r.content)["input"]) for r in requests] == [2, 2, 1]


async def test_sem_documentos_nao_chama_o_provedor():
	requests: list[httpx.Request] = []
	assert await embeddings(requests).aembed_documents([]) == []
	assert requests == []


async def test_erro_do_provedor_vira_excecao_com_o_status_e_o_motivo():
	with pytest.raises(RuntimeError, match=r"embeddings HTTP 402.*sem crédito"):
		await embeddings([], status=402).aembed_query("x")


def test_versoes_sincronas_fazem_o_mesmo_pedido():
	requests: list[httpx.Request] = []
	client = embeddings(requests)
	assert client.embed_documents(["abc"]) == [[3.0, -128.0]]
	assert client.embed_query("abcd") == [4.0, -128.0]
	assert [json.loads(r.content)["input_type"] for r in requests] == ["search_document", "search_query"]
