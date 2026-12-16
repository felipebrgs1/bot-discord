import pytest
from httpx import ASGITransport, AsyncClient
from langchain_core.embeddings import DeterministicFakeEmbedding
from sqlalchemy import text

from brain.backfill_facts import backfill_channel
from brain.domain.facts import FactCandidate, ReconcileDecision
from brain.main import compose
from brain.settings import Settings

from ..fakes import FakeFactExtractor, FakeFactReconciler, FakeProfileWriter
from ..helpers import later

pytestmark = pytest.mark.integration

KEY = "chave-de-teste-0123456789"


async def test_montagem_recebe_mensagens_pelo_http_e_acha_o_episodio_no_postgres(database_url: str):
	settings = Settings(
		database_url=database_url,
		api_key=KEY,
		embeddings_api_key="sem-uso",
		embeddings_dimensions=32,
		chat_model="",
	)
	composed = await compose(settings, embeddings=DeterministicFakeEmbedding(size=32))
	try:
		async with composed.engine.begin() as conn:
			await conn.execute(text("TRUNCATE messages, channel_progress, episodes, facts, learning_jobs, members"))
		auth = {"Authorization": f"Bearer {KEY}"}
		wire = [
			{
				"seq": n,
				"channel_id": "c1",
				"author_id": "id-bruno",
				"author_name": "Bruno",
				"message_id": f"m{n}",
				"body": body,
				"created_at": later(n).isoformat(),
			}
			for n, body in [(1, "ficou puto no Valorant"), (2, "desinstalei")]
		]
		async with AsyncClient(transport=ASGITransport(app=composed.app), base_url="http://brain") as http:
			stored = await http.post("/v1/messages", headers=auth, json={"messages": wire})
			assert stored.json() == {"stored": 2, "episodes": 1}
			found = await http.post("/v1/search", headers=auth, json={"channel_id": "c1", "query": "valorant"})
			assert [h["transcript"] for h in found.json()["hits"]] == [
				"Bruno: ficou puto no Valorant\nBruno: desinstalei"
			]
	finally:
		await composed.engine.dispose()


async def test_fluxo_completo_extrai_fatos_pela_fila_e_responde_por_nome_sem_duplicar(database_url: str):
	settings = Settings(database_url=database_url, api_key=KEY, embeddings_api_key="sem-uso", embeddings_dimensions=32)
	extractor = FakeFactExtractor()
	reconciler = FakeFactReconciler()
	extractor.results["c1:1"] = [
		FactCandidate(
			subject_id="id-bruno",
			kind="opiniao",
			statement="Bruno acha Elden Ring difícil demais e largou no segundo chefe.",
			source="self",
			evidence=("m1",),
		)
	]
	reconciler.decisions = [
		[ReconcileDecision(candidate_index=0, action="add")],
		[ReconcileDecision(candidate_index=0, action="noop")],
	]
	writer = FakeProfileWriter()
	composed = await compose(
		settings,
		embeddings=DeterministicFakeEmbedding(size=32),
		extractor=extractor,
		reconciler=reconciler,
		profile_writer=writer,
	)
	try:
		async with composed.engine.begin() as conn:
			await conn.execute(
				text(
					"TRUNCATE messages, channel_progress, episodes, facts, "
					"learning_jobs, members, member_profiles, member_fact_versions"
				)
			)
		auth = {"Authorization": f"Bearer {KEY}"}
		wire = [
			{
				"seq": 1,
				"channel_id": "c1",
				"author_id": "id-bruno",
				"author_name": "Bruno",
				"message_id": "m1",
				"body": "Elden Ring é difícil demais, larguei no segundo chefe",
				"created_at": later(0).isoformat(),
			}
		]
		async with AsyncClient(transport=ASGITransport(app=composed.app), base_url="http://brain") as http:
			assert (await http.post("/v1/messages", headers=auth, json={"messages": wire})).json() == {
				"stored": 1,
				"episodes": 1,
			}
			assert composed.worker is not None
			assert await composed.worker.step() is True
			assert await composed.worker.step() is False

			# Mesmo episodio reprocessado nao duplica
			async with composed.engine.begin() as conn:
				await conn.execute(text("UPDATE learning_jobs SET status = 'pending' WHERE episode_key = 'c1:1'"))
			assert await composed.worker.step() is True

			found = await http.post(
				"/v1/members/facts/search",
				headers=auth,
				json={"channel_id": "c1", "member": "Bruno", "query": "Elden Ring"},
			)
			data = found.json()
			assert data["subject_id"] == "id-bruno"
			assert [f["statement"] for f in data["facts"]] == [
				"Bruno acha Elden Ring difícil demais e largou no segundo chefe."
			]

			assert composed.refresh_profiles is not None
			assert await composed.refresh_profiles.run() == 1
			ctx_res = await http.post(
				"/v1/context",
				headers=auth,
				json={
					"channel_id": "c1",
					"author_id": "id-ana",
					"text": "o Bruno vai gostar desse soulslike?",
				},
			)
			assert ctx_res.status_code == 200
			ctx_data = ctx_res.json()
			assert "[perfil de Bruno, citado na mensagem]" in ctx_data["context"]
			assert "Elden Ring" in ctx_data["context"]
			assert any(s["kind"] == "mentioned_profile" for s in ctx_data["sections"])
	finally:
		await composed.engine.dispose()


async def test_backfill_enfileira_episodios_antigos_da_fase_1_com_limite(database_url: str):
	settings = Settings(
		database_url=database_url,
		api_key=KEY,
		embeddings_api_key="sem-uso",
		embeddings_dimensions=32,
		chat_model="",
	)
	composed = await compose(settings, embeddings=DeterministicFakeEmbedding(size=32))
	try:
		async with composed.engine.begin() as conn:
			await conn.execute(text("TRUNCATE messages, channel_progress, episodes, facts, learning_jobs, members"))
		auth = {"Authorization": f"Bearer {KEY}"}
		wire = [
			{
				"seq": 1,
				"channel_id": "c1",
				"author_id": "id-bruno",
				"author_name": "Bruno",
				"message_id": "m1",
				"body": "episodio 1",
				"created_at": later(0).isoformat(),
			},
			{
				"seq": 2,
				"channel_id": "c1",
				"author_id": "id-ana",
				"author_name": "Ana",
				"message_id": "m2",
				"body": "episodio 2",
				"created_at": later(120).isoformat(),
			},
		]
		async with AsyncClient(transport=ASGITransport(app=composed.app), base_url="http://brain") as http:
			assert (await http.post("/v1/messages", headers=auth, json={"messages": wire})).json() == {
				"stored": 2,
				"episodes": 2,
			}
		# Simula estado legado da fase 1: episodios existiam, fila e membros estavam vazios.
		async with composed.engine.begin() as conn:
			await conn.execute(text("TRUNCATE learning_jobs, members"))

		assert await backfill_channel(composed.engine, "c1", limit=1) == 1
		assert await backfill_channel(composed.engine, "c1", limit=10) == 1
		assert await backfill_channel(composed.engine, "c1", limit=10) == 0
	finally:
		await composed.engine.dispose()


def test_chave_curta_impede_subir():
	with pytest.raises(ValueError):
		Settings(database_url="postgresql+asyncpg://x", api_key="curta", embeddings_api_key="k")


async def test_fatos_legados_viram_cartao_do_grupo_com_licao_no_postgres(database_url: str):
	settings = Settings(database_url=database_url, api_key=KEY, embeddings_api_key="sem-uso", embeddings_dimensions=32)
	composed = await compose(
		settings,
		embeddings=DeterministicFakeEmbedding(size=32),
		extractor=FakeFactExtractor(),
		reconciler=FakeFactReconciler(),
		profile_writer=FakeProfileWriter(),
	)
	try:
		async with composed.engine.begin() as conn:
			await conn.execute(text("TRUNCATE facts, member_profiles, member_fact_versions"))
		auth = {"Authorization": f"Bearer {KEY}"}
		body = {
			"facts": [
				{"channel_id": "c1", "subject_id": "group:c1", "kind": "combinado", "statement": "Sexta é sagrada."},
				{"channel_id": "c1", "subject_id": "bot", "kind": "licao", "statement": "Não chamar o Caio de Kaio."},
			]
		}
		async with AsyncClient(transport=ASGITransport(app=composed.app), base_url="http://brain") as http:
			assert (await http.get("/v1/channels/c1/profile", headers=auth)).json() == {"body": None}
			first = await http.post("/v1/facts/import", headers=auth, json=body)
			again = await http.post("/v1/facts/import", headers=auth, json=body)
			assert first.json() == {"imported": 2, "skipped": 0}
			assert again.json() == {"imported": 0, "skipped": 2}
			assert composed.refresh_profiles is not None
			assert await composed.refresh_profiles.run() == 1
			card = (await http.get("/v1/channels/c1/profile", headers=auth)).json()["body"]
			assert card.startswith("Correções feitas ao bot")
			assert card.index("Não chamar o Caio de Kaio.") < card.index("Sexta é sagrada.")
	finally:
		await composed.engine.dispose()
