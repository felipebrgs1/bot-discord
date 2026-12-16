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
from brain.adapters.llm import OpenRouterFactExtractor, OpenRouterFactReconciler
from brain.adapters.pipeline.learn_graph import build_learn_graph
from brain.adapters.postgres import (
	PgEpisodeIndex,
	PgFactStore,
	PgLearningQueue,
	PgMemberDirectory,
	PgMessageLog,
	migrate,
)
from brain.application.about_member import AboutMember
from brain.application.ingest import Ingest
from brain.application.learn import LearnFromEpisode, LearnWorker
from brain.application.ports import FactExtractor, FactReconciler
from brain.application.search import Search
from brain.settings import Settings

logger = logging.getLogger("brain")


@dataclass(frozen=True)
class Composed:
	app: FastAPI
	ingest: Ingest
	worker: LearnWorker | None
	engine: AsyncEngine


async def compose(
	settings: Settings,
	*,
	embeddings: Embeddings | None = None,
	extractor: FactExtractor | None = None,
	reconciler: FactReconciler | None = None,
) -> Composed:
	"""`embeddings`, `extractor` e `reconciler` trocam as chamadas de rede (testes)."""
	engine = create_async_engine(settings.database_url)
	await migrate(engine)
	embedder = embeddings or OpenRouterEmbeddings(
		base_url=settings.embeddings_url, model=settings.embeddings_model, api_key=settings.embeddings_api_key
	)
	index = await PgEpisodeIndex.create(engine, embedder, vector_size=settings.embeddings_dimensions)
	facts = await PgFactStore.create(engine, embedder, vector_size=settings.embeddings_dimensions)
	log = PgMessageLog(engine)
	members = PgMemberDirectory(engine)
	queue = PgLearningQueue(engine)
	await queue.release_processing()

	def clock() -> datetime:
		return datetime.now(UTC)

	ingest = Ingest(log, index, clock, queue=queue, members=members)
	about = AboutMember(facts=facts, members=members)

	worker: LearnWorker | None = None
	chat_key = settings.chat_api_key or settings.embeddings_api_key
	if extractor is not None and reconciler is not None:
		fact_extractor: FactExtractor | None = extractor
		fact_reconciler: FactReconciler | None = reconciler
	elif settings.chat_model.strip():
		fact_extractor = extractor or OpenRouterFactExtractor(
			base_url=settings.chat_url, model=settings.chat_model, api_key=chat_key
		)
		fact_reconciler = reconciler or OpenRouterFactReconciler(
			base_url=settings.chat_url, model=settings.chat_model, api_key=chat_key
		)
	else:
		fact_extractor = None
		fact_reconciler = None

	if fact_extractor is not None and fact_reconciler is not None:
		learn = LearnFromEpisode(
			facts=facts,
			members=members,
			extractor=fact_extractor,
			reconciler=fact_reconciler,
		)
		worker = LearnWorker(
			queue=queue,
			log=log,
			run_episode=build_learn_graph(learn),
			max_attempts=settings.learn_max_attempts,
		)

	app = create_app(ingest=ingest, search=Search(index, clock), about=about, api_key=settings.api_key)
	return Composed(app=app, ingest=ingest, worker=worker, engine=engine)


async def sweep_forever(ingest: Ingest, interval_seconds: int) -> None:
	while True:
		await asyncio.sleep(interval_seconds)
		try:
			closed = await ingest.sweep()
			if closed:
				logger.info("sweep: %d episódios fechados", closed)
		except Exception:
			logger.exception("sweep falhou; tenta de novo no próximo intervalo")


async def learn_forever(worker: LearnWorker, interval_seconds: int) -> None:
	while True:
		try:
			worked = await worker.step()
		except Exception:
			logger.exception("worker de aprendizado falhou; tenta de novo")
			worked = False
		if not worked:
			await asyncio.sleep(interval_seconds)


async def serve() -> None:
	logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(name)s: %(message)s")
	settings = Settings()  # pyright: ignore[reportCallIssue]  (campos obrigatorios vem do ambiente)
	composed = await compose(settings)
	tasks = [asyncio.create_task(sweep_forever(composed.ingest, settings.sweep_interval_seconds))]
	if composed.worker is not None:
		tasks.append(asyncio.create_task(learn_forever(composed.worker, settings.learn_interval_seconds)))
	try:
		await uvicorn.Server(
			uvicorn.Config(composed.app, host=settings.host, port=settings.port, log_config=None)
		).serve()
	finally:
		for task in tasks:
			task.cancel()
		await composed.engine.dispose()


def main() -> None:
	asyncio.run(serve())


if __name__ == "__main__":
	main()
