import pytest
from httpx import ASGITransport, AsyncClient
from langchain_core.embeddings import DeterministicFakeEmbedding
from sqlalchemy import text

from brain.main import compose
from brain.settings import Settings

from ..helpers import later

pytestmark = pytest.mark.integration

KEY = "chave-de-teste-0123456789"


async def test_montagem_recebe_mensagens_pelo_http_e_acha_o_episodio_no_postgres(database_url: str):
	settings = Settings(database_url=database_url, api_key=KEY, embeddings_api_key="sem-uso", embeddings_dimensions=32)
	composed = await compose(settings, embeddings=DeterministicFakeEmbedding(size=32))
	try:
		async with composed.engine.begin() as conn:
			await conn.execute(text("TRUNCATE messages, channel_progress, episodes"))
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


def test_chave_curta_impede_subir():
	with pytest.raises(ValueError):
		Settings(database_url="postgresql+asyncpg://x", api_key="curta", embeddings_api_key="k")
