from collections.abc import AsyncIterator

import pytest
from httpx import ASGITransport, AsyncClient

from brain.adapters.api import create_app
from brain.application.about_member import AboutMember
from brain.application.group_profile import GroupProfileLookup
from brain.application.import_facts import ImportLegacyFacts
from brain.application.ingest import Ingest
from brain.application.search import Search
from brain.application.turn_context import TurnContext
from brain.domain.facts import Fact
from brain.domain.profiles import Profile

from .fakes import (
	FakeClock,
	FakeEpisodeIndex,
	FakeFactStore,
	FakeMemberDirectory,
	FakeMessageLog,
	FakeProfileStore,
)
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
async def stores() -> tuple[
	FakeMessageLog, FakeEpisodeIndex, FakeFactStore, FakeMemberDirectory, FakeProfileStore, FakeClock
]:
	return (
		FakeMessageLog(),
		FakeEpisodeIndex(),
		FakeFactStore(),
		FakeMemberDirectory(),
		FakeProfileStore(),
		FakeClock(later(600)),
	)


@pytest.fixture
async def client(
	stores: tuple[FakeMessageLog, FakeEpisodeIndex, FakeFactStore, FakeMemberDirectory, FakeProfileStore, FakeClock],
) -> AsyncIterator[AsyncClient]:
	log, index, facts, members, profiles, clock = stores
	app = create_app(
		ingest=Ingest(log, index, clock, members=members),
		search=Search(index, clock),
		about=AboutMember(facts=facts, members=members),
		turn_context=TurnContext(profiles=profiles, facts=facts, episodes=index, members=members),
		group_profile=GroupProfileLookup(profiles),
		import_facts=ImportLegacyFacts(facts=facts, profiles=profiles, clock=clock),
		api_key="segredo",
	)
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


async def test_lista_membros_do_canal_e_exige_chave(client: AsyncClient):
	assert (await client.get("/v1/channels/c1/members")).status_code == 401
	await client.post(
		"/v1/messages",
		headers=AUTH,
		json={"messages": [wire(1, 0, "oi", "bruno"), wire(2, 1, "olá", "ana")]},
	)
	response = await client.get("/v1/channels/c1/members", headers=AUTH)
	assert response.status_code == 200
	assert [m["author_id"] for m in response.json()["members"]] == ["id-ana", "id-bruno"]
	assert response.json()["members"][0]["display_name"] == "Ana"


async def test_busca_fatos_do_membro_por_nome_e_query(
	client: AsyncClient,
	stores: tuple[FakeMessageLog, FakeEpisodeIndex, FakeFactStore, FakeMemberDirectory, FakeProfileStore, FakeClock],
):
	_, _, facts, _, _, _ = stores
	await client.post("/v1/messages", headers=AUTH, json={"messages": [wire(1, 0, "oi", "bruno")]})
	await facts.save(
		[
			Fact(
				id="f1",
				channel_id="c1",
				subject_id="id-bruno",
				kind="opiniao",
				statement="Bruno acha Elden Ring difícil demais.",
				source="self",
				evidence=("m1",),
				episode_key="c1:1",
				observed_at=later(0),
			)
		]
	)
	assert (
		await client.post("/v1/members/facts/search", json={"channel_id": "c1", "member": "bruno"})
	).status_code == 401
	response = await client.post(
		"/v1/members/facts/search",
		headers=AUTH,
		json={"channel_id": "c1", "member": "Bruno", "query": "Elden Ring", "limit": 5},
	)
	assert response.status_code == 200
	assert response.json() == {
		"subject_id": "id-bruno",
		"display_name": "Bruno",
		"facts": [
			{
				"id": "f1",
				"kind": "opiniao",
				"statement": "Bruno acha Elden Ring difícil demais.",
				"source": "self",
				"evidence": ["m1"],
				"observed_at": "2026-12-01T20:00:00Z",
			}
		],
	}


async def test_contexto_do_turno_devolve_texto_e_secoes_com_autenticacao(
	client: AsyncClient,
	stores: tuple[FakeMessageLog, FakeEpisodeIndex, FakeFactStore, FakeMemberDirectory, FakeProfileStore, FakeClock],
):
	_, _, _, _, profiles, _ = stores
	await client.post(
		"/v1/messages",
		headers=AUTH,
		json={"messages": [wire(1, 0, "oi", "ana"), wire(2, 1, "oi", "bruno")]},
	)
	await profiles.save(Profile("c1", "id-ana", "Joga Terraria às sextas.", 1, later(0)))
	await profiles.save(Profile("c1", "id-bruno", "Largou Elden Ring no segundo chefe.", 1, later(0)))

	assert (
		await client.post("/v1/context", json={"channel_id": "c1", "author_id": "id-ana", "text": "oi"})
	).status_code == 401

	response = await client.post(
		"/v1/context",
		headers=AUTH,
		json={
			"channel_id": "c1",
			"author_id": "id-ana",
			"text": "o Bruno vai gostar?",
			"mentioned_ids": ["id-bruno"],
			"recent_message_ids": ["m1", "m2"],
		},
	)
	assert response.status_code == 200
	data = response.json()
	assert "[perfil de Ana]\nJoga Terraria às sextas." in data["context"]
	assert "[perfil de Bruno, citado na mensagem]\nLargou Elden Ring no segundo chefe." in data["context"]
	assert [s["kind"] for s in data["sections"]] == ["speaker_profile", "mentioned_profile"]


async def test_cartao_do_grupo_vem_da_rota_do_canal_e_exige_chave(
	client: AsyncClient,
	stores: tuple[FakeMessageLog, FakeEpisodeIndex, FakeFactStore, FakeMemberDirectory, FakeProfileStore, FakeClock],
):
	profiles = stores[4]
	assert (await client.get("/v1/channels/c1/profile")).status_code == 401
	assert (await client.get("/v1/channels/c1/profile", headers=AUTH)).json() == {"body": None}
	await profiles.save(Profile("c1", "group:c1", "Sextou é sagrado.", 1, later(0)))
	await profiles.save(Profile("c2", "group:c2", "Outro grupo.", 1, later(0)))
	assert (await client.get("/v1/channels/c1/profile", headers=AUTH)).json() == {"body": "Sextou é sagrado."}


async def test_importacao_de_fatos_legados_e_idempotente_pela_rota(
	client: AsyncClient,
	stores: tuple[FakeMessageLog, FakeEpisodeIndex, FakeFactStore, FakeMemberDirectory, FakeProfileStore, FakeClock],
):
	facts = stores[2]
	body = {
		"facts": [
			{"channel_id": "c1", "subject_id": "id-bruno", "kind": "fato", "statement": "Bruno joga LoL."},
			{"channel_id": "c1", "subject_id": "group:c1", "kind": "combinado", "statement": "Sexta é sagrada."},
		]
	}
	assert (await client.post("/v1/facts/import", json=body)).status_code == 401
	first = await client.post("/v1/facts/import", headers=AUTH, json=body)
	again = await client.post("/v1/facts/import", headers=AUTH, json=body)
	assert first.json() == {"imported": 2, "skipped": 0}
	assert again.json() == {"imported": 0, "skipped": 2}
	assert [f.source for f in await facts.list_by_member("c1", "id-bruno")] == ["legacy"]


async def test_importacao_com_tipo_desconhecido_e_422(client: AsyncClient):
	bad = {"facts": [{"channel_id": "c1", "subject_id": "id-bruno", "kind": "inventado", "statement": "x"}]}
	assert (await client.post("/v1/facts/import", headers=AUTH, json=bad)).status_code == 422
