import pytest
from langchain_core.embeddings import DeterministicFakeEmbedding
from sqlalchemy import text
from sqlalchemy.ext.asyncio import AsyncEngine

from brain.adapters.postgres import (
	PgEpisodeIndex,
	PgFactStore,
	PgLearningQueue,
	PgMemberDirectory,
	PgMessageLog,
	PgProfileStore,
	migrate,
)

from ..contracts import (
	EpisodeIndexContract,
	FactStoreContract,
	LearningQueueContract,
	MemberDirectoryContract,
	MessageLogContract,
	ProfileStoreContract,
)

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


class TestPgFactStore(FactStoreContract):
	@pytest.fixture(autouse=True)
	def _engine(self, engine: AsyncEngine) -> None:
		self.engine = engine

	async def make(self) -> PgFactStore:
		store = await PgFactStore.create(
			self.engine, DeterministicFakeEmbedding(size=VECTOR_SIZE), vector_size=VECTOR_SIZE
		)
		async with self.engine.begin() as conn:
			await conn.execute(text("TRUNCATE facts"))
		return store


class TestPgLearningQueue(LearningQueueContract):
	@pytest.fixture(autouse=True)
	def _engine(self, engine: AsyncEngine) -> None:
		self.engine = engine

	async def make(self) -> PgLearningQueue:
		async with self.engine.begin() as conn:
			await conn.execute(text("TRUNCATE learning_jobs"))
		return PgLearningQueue(self.engine)


class TestPgMemberDirectory(MemberDirectoryContract):
	@pytest.fixture(autouse=True)
	def _engine(self, engine: AsyncEngine) -> None:
		self.engine = engine

	async def make(self) -> PgMemberDirectory:
		async with self.engine.begin() as conn:
			await conn.execute(text("TRUNCATE members"))
		return PgMemberDirectory(self.engine)


class TestPgProfileStore(ProfileStoreContract):
	@pytest.fixture(autouse=True)
	def _engine(self, engine: AsyncEngine) -> None:
		self.engine = engine

	async def make(self) -> PgProfileStore:
		async with self.engine.begin() as conn:
			await conn.execute(text("TRUNCATE member_profiles, member_fact_versions"))
		return PgProfileStore(self.engine)


async def test_migrar_de_novo_nao_quebra_nem_perde_dado(engine: AsyncEngine):
	async with engine.begin() as conn:
		await conn.execute(text("TRUNCATE messages, channel_progress"))
		await conn.execute(text("INSERT INTO channel_progress (channel_id, indexed_seq) VALUES ('c1', 7)"))
	await migrate(engine)
	async with engine.connect() as conn:
		assert (await conn.execute(text("SELECT indexed_seq FROM channel_progress"))).scalar_one() == 7


async def test_abrir_os_indices_duas_vezes_reaproveita_as_tabelas(engine: AsyncEngine):
	embeddings = DeterministicFakeEmbedding(size=VECTOR_SIZE)
	await PgEpisodeIndex.create(engine, embeddings, vector_size=VECTOR_SIZE)
	await PgEpisodeIndex.create(engine, embeddings, vector_size=VECTOR_SIZE)
	await PgFactStore.create(engine, embeddings, vector_size=VECTOR_SIZE)
	await PgFactStore.create(engine, embeddings, vector_size=VECTOR_SIZE)
