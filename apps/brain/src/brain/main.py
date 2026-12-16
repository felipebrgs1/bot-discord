"""Composition root: instancia os adapters, injeta nos casos de uso e sobe o servidor."""

import asyncio
import logging
from dataclasses import dataclass
from datetime import UTC, datetime

import uvicorn
from fastapi import FastAPI
from langchain_core.embeddings import Embeddings
from sqlalchemy.ext.asyncio import AsyncEngine, create_async_engine

from brain.adapters.api import create_app
from brain.adapters.embeddings import OpenRouterEmbeddings
from brain.adapters.postgres import PgEpisodeIndex, PgMessageLog, migrate
from brain.application.ingest import Ingest
from brain.application.search import Search
from brain.settings import Settings

logger = logging.getLogger("brain")


@dataclass(frozen=True)
class Composed:
	app: FastAPI
	ingest: Ingest
	engine: AsyncEngine


async def compose(settings: Settings, *, embeddings: Embeddings | None = None) -> Composed:
	"""`embeddings` troca o provedor de embeddings (teste de montagem, sem rede)."""
	engine = create_async_engine(settings.database_url)
	await migrate(engine)
	index = await PgEpisodeIndex.create(
		engine,
		embeddings
		or OpenRouterEmbeddings(
			base_url=settings.embeddings_url, model=settings.embeddings_model, api_key=settings.embeddings_api_key
		),
		vector_size=settings.embeddings_dimensions,
	)

	def clock() -> datetime:
		return datetime.now(UTC)

	ingest = Ingest(PgMessageLog(engine), index, clock)
	app = create_app(ingest=ingest, search=Search(index, clock), api_key=settings.api_key)
	return Composed(app=app, ingest=ingest, engine=engine)


async def sweep_forever(ingest: Ingest, interval_seconds: int) -> None:
	while True:
		await asyncio.sleep(interval_seconds)
		try:
			closed = await ingest.sweep()
			if closed:
				logger.info("sweep: %d episódios fechados", closed)
		except Exception:
			logger.exception("sweep falhou; tenta de novo no próximo intervalo")


async def serve() -> None:
	logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(name)s: %(message)s")
	settings = Settings()  # pyright: ignore[reportCallIssue]  (campos obrigatorios vem do ambiente)
	composed = await compose(settings)
	sweeper = asyncio.create_task(sweep_forever(composed.ingest, settings.sweep_interval_seconds))
	try:
		await uvicorn.Server(
			uvicorn.Config(composed.app, host=settings.host, port=settings.port, log_config=None)
		).serve()
	finally:
		sweeper.cancel()
		await composed.engine.dispose()


def main() -> None:
	asyncio.run(serve())


if __name__ == "__main__":
	main()
