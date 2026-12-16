import pytest
from langchain_core.embeddings import DeterministicFakeEmbedding
from sqlalchemy import text
from sqlalchemy.ext.asyncio import AsyncEngine

from brain.adapters.postgres import PgEpisodeIndex, PgMessageLog, migrate

from ..contracts import EpisodeIndexContract, MessageLogContract

pytestmark = pytest.mark.integration

VECTOR_SIZE = 32


class TestPgMessageLog(MessageLogContract):
	@pytest.fixture(autouse=True)
	def _engine(self, engine: AsyncEngine) -> None:
		self.engine = engine

	async def make(self) -> PgMessageLog:
		async with self.engine.begin() as conn:
			await conn.execute(text("TRUNCATE messages, channel_progress"))
		return PgMessageLog(self.engine)


class TestPgEpisodeIndex(EpisodeIndexContract):
	@pytest.fixture(autouse=True)
	def _engine(self, engine: AsyncEngine) -> None:
		self.engine = engine

	async def make(self) -> PgEpisodeIndex:
		index = await PgEpisodeIndex.create(
			self.engine, DeterministicFakeEmbedding(size=VECTOR_SIZE), vector_size=VECTOR_SIZE
		)
		async with self.engine.begin() as conn:
			await conn.execute(text("TRUNCATE episodes"))
		return index


async def test_migrar_de_novo_nao_quebra_nem_perde_dado(engine: AsyncEngine):
	async with engine.begin() as conn:
		await conn.execute(text("TRUNCATE messages, channel_progress"))
		await conn.execute(text("INSERT INTO channel_progress (channel_id, indexed_seq) VALUES ('c1', 7)"))
	await migrate(engine)
	async with engine.connect() as conn:
		assert (await conn.execute(text("SELECT indexed_seq FROM channel_progress"))).scalar_one() == 7


async def test_abrir_o_indice_duas_vezes_reaproveita_a_tabela(engine: AsyncEngine):
	embeddings = DeterministicFakeEmbedding(size=VECTOR_SIZE)
	await PgEpisodeIndex.create(engine, embeddings, vector_size=VECTOR_SIZE)
	await PgEpisodeIndex.create(engine, embeddings, vector_size=VECTOR_SIZE)
