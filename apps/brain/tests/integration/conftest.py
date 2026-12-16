"""Postgres com pgvector de verdade, num container que dura a sessao de testes."""

from collections.abc import AsyncIterator, Iterator

import pytest
from sqlalchemy.ext.asyncio import AsyncEngine, create_async_engine
from testcontainers.community.postgres import PostgresContainer

from brain.adapters.postgres import migrate

PGVECTOR_IMAGE = "pgvector/pgvector:1.0.0-pg18"


@pytest.fixture(scope="session")
def database_url() -> Iterator[str]:
	with PostgresContainer(PGVECTOR_IMAGE, driver="asyncpg") as container:
		yield container.get_connection_url()


@pytest.fixture(scope="session")
async def engine(database_url: str) -> AsyncIterator[AsyncEngine]:
	engine = create_async_engine(database_url)
	await migrate(engine)
	yield engine
	await engine.dispose()
