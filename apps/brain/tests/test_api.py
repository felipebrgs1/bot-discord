from collections.abc import AsyncIterator

import pytest
from httpx import ASGITransport, AsyncClient

from brain.adapters.api import create_app
from brain.application.ingest import Ingest
from brain.application.search import Search

from .fakes import FakeClock, FakeEpisodeIndex, FakeMessageLog
from .helpers import later

AUTH = {"Authorization": "Bearer segredo"}


def wire(n: int, minute: float, body: str, author: str = "bruno") -> dict[str, object]:
	return {
		"seq": n,
		"channel_id": "c1",
		"author_id": f"id-{author}",
		"author_name": author.capitalize(),
		"message_id": f"m{n}",
		"body": body,
		"created_at": later(minute).isoformat(),
		"from_bot": False,
	}


@pytest.fixture
async def client() -> AsyncIterator[AsyncClient]:
	log, index, clock = FakeMessageLog(), FakeEpisodeIndex(), FakeClock(later(600))
	app = create_app(ingest=Ingest(log, index, clock), search=Search(index, clock), api_key="segredo")
	async with AsyncClient(transport=ASGITransport(app=app), base_url="http://brain") as http:
		yield http


async def test_healthz_responde_sem_chave(client: AsyncClient):
	response = await client.get("/healthz")
	assert (response.status_code, response.json()) == (200, {"status": "ok"})


async def test_sem_chave_ou_com_chave_errada_e_401(client: AsyncClient):
	assert (await client.get("/v1/channels/c1/cursor")).status_code == 401
	assert (await client.get("/v1/channels/c1/cursor", headers={"Authorization": "Bearer outra"})).status_code == 401
	assert (await client.post("/v1/search", json={"channel_id": "c1", "query": "x"})).status_code == 401


async def test_recebe_mensagens_e_o_cursor_anda(client: AsyncClient):
	assert (await client.get("/v1/channels/c1/cursor", headers=AUTH)).json() == {"seq": 0}
	response = await client.post(
		"/v1/messages",
		headers=AUTH,
		json={"messages": [wire(1, 0, "ficou puto no Valorant"), wire(2, 1, "kkkk normal", "ana")]},
	)
	assert (response.status_code, response.json()) == (200, {"stored": 2, "episodes": 1})
	assert (await client.get("/v1/channels/c1/cursor", headers=AUTH)).json() == {"seq": 2}


async def test_busca_devolve_os_episodios_com_periodo_e_transcricao(client: AsyncClient):
	await client.post(
		"/v1/messages",
		headers=AUTH,
		json={"messages": [wire(1, 0, "ficou puto no Valorant"), wire(2, 1, "kkkk", "ana")]},
	)
	response = await client.post("/v1/search", headers=AUTH, json={"channel_id": "c1", "query": "valorant", "limit": 3})
	assert response.status_code == 200
	assert response.json() == {
		"hits": [
			{
				"started_at": "2026-12-01T20:00:00Z",
				"ended_at": "2026-12-01T20:01:00Z",
				"transcript": "Bruno: ficou puto no Valorant\nAna: kkkk",
				"score": 1.0,
			}
		]
	}


async def test_filtros_da_busca_chegam_ao_caso_de_uso(client: AsyncClient):
	await client.post("/v1/messages", headers=AUTH, json={"messages": [wire(1, 0, "valorant hoje")]})
	body = {"channel_id": "c1", "query": "valorant", "author_id": "id-ana", "days": 7}
	assert (await client.post("/v1/search", headers=AUTH, json=body)).json() == {"hits": []}


async def test_lote_grande_demais_ou_mensagem_malformada_e_422(client: AsyncClient):
	too_many = {"messages": [wire(i, i, "x") for i in range(501)]}
	assert (await client.post("/v1/messages", headers=AUTH, json=too_many)).status_code == 422
	assert (await client.post("/v1/messages", headers=AUTH, json={"messages": [{"seq": 1}]})).status_code == 422


async def test_data_sem_fuso_e_recusada(client: AsyncClient):
	naive = wire(1, 0, "x") | {"created_at": "2026-12-01T20:00:00"}
	assert (await client.post("/v1/messages", headers=AUTH, json={"messages": [naive]})).status_code == 422
