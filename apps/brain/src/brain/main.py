"""Composition root: instancia os adapters, injeta nos casos de uso e sobe o servidor."""

import asyncio
import logging
from dataclasses import dataclass
from datetime import UTC, datetime, timedelta

import uvicorn
from fastapi import FastAPI
from langchain_core.embeddings import Embeddings
from sqlalchemy.ext.asyncio import AsyncEngine, create_async_engine

from brain.adapters.api import create_app
from brain.adapters.embeddings import OpenRouterEmbeddings
from brain.adapters.llm import OpenRouterFactExtractor, OpenRouterFactReconciler, OpenRouterProfileWriter
from brain.adapters.pipeline.learn_graph import build_learn_graph
from brain.adapters.postgres import (
	PgEpisodeIndex,
	PgFactStore,
	PgLearningQueue,
	PgMemberDirectory,
	PgMessageLog,
	PgProfileStore,
	migrate,
)
from brain.application.about_member import AboutMember
from brain.application.group_profile import GroupProfileLookup
from brain.application.import_facts import ImportLegacyFacts
from brain.application.ingest import Ingest
from brain.application.learn import LearnFromEpisode, LearnWorker
from brain.application.ports import FactExtractor, FactReconciler, ProfileWriter
from brain.application.refresh_profiles import RefreshProfiles
from brain.application.search import Search
from brain.application.turn_context import TurnContext
from brain.settings import Settings

logger = logging.getLogger("brain")


@dataclass(frozen=True)
class Composed:
	app: FastAPI
	ingest: Ingest
	worker: LearnWorker | None
	refresh_profiles: RefreshProfiles | None
	engine: AsyncEngine


async def compose(
	settings: Settings,
	*,
	embeddings: Embeddings | None = None,
	extractor: FactExtractor | None = None,
	reconciler: FactReconciler | None = None,
	profile_writer: ProfileWriter | None = None,
) -> Composed:
	"""`embeddings`, `extractor`, `reconciler` e `profile_writer` trocam as chamadas de rede (testes)."""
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
	profiles = PgProfileStore(engine)
	await queue.release_processing()

	def clock() -> datetime:
		return datetime.now(UTC)

	ingest = Ingest(log, index, clock, queue=queue, members=members)
	about = AboutMember(facts=facts, members=members)
	turn_context = TurnContext(profiles=profiles, facts=facts, episodes=index, members=members)

	worker: LearnWorker | None = None
	refresher: RefreshProfiles | None = None
	chat_key = settings.chat_api_key or settings.embeddings_api_key
	has_chat_model = bool(settings.chat_model.strip())

	fact_extractor = extractor or (
		OpenRouterFactExtractor(base_url=settings.chat_url, model=settings.chat_model, api_key=chat_key)
		if has_chat_model
		else None
	)
	fact_reconciler = reconciler or (
		OpenRouterFactReconciler(base_url=settings.chat_url, model=settings.chat_model, api_key=chat_key)
		if has_chat_model
		else None
	)
	writer = profile_writer or (
		OpenRouterProfileWriter(base_url=settings.chat_url, model=settings.chat_model, api_key=chat_key)
		if has_chat_model
		else None
	)

	if fact_extractor is not None and fact_reconciler is not None:
		learn = LearnFromEpisode(
			facts=facts,
			members=members,
			extractor=fact_extractor,
			reconciler=fact_reconciler,
			profiles=profiles,
		)
		worker = LearnWorker(
			queue=queue,
			log=log,
			run_episode=build_learn_graph(learn),
			max_attempts=settings.learn_max_attempts,
		)

	if writer is not None:
		refresher = RefreshProfiles(
			profiles=profiles,
			facts=facts,
			members=members,
			writer=writer,
			clock=clock,
			min_interval=timedelta(minutes=settings.profile_refresh_interval_minutes),
		)

	app = create_app(
		ingest=ingest,
		search=Search(index, clock),
		about=about,
		turn_context=turn_context,
		group_profile=GroupProfileLookup(profiles),
		import_facts=ImportLegacyFacts(facts=facts, profiles=profiles, clock=clock),
		api_key=settings.api_key,
	)
	return Composed(app=app, ingest=ingest, worker=worker, refresh_profiles=refresher, engine=engine)


async def sweep_forever(ingest: Ingest, interval_seconds: int) -> None:
	while True:
		await asyncio.sleep(interval_seconds)
		try:
			closed = await ingest.sweep()
			if closed:
				logger.info("sweep: %d episódios fechados", closed)
		except Exception:
			logger.exception("sweep falhou; tenta de novo no próximo intervalo")


async def learn_forever(
	worker: LearnWorker | None,
	refresh_profiles: RefreshProfiles | None,
	interval_seconds: int,
) -> None:
	while True:
		worked = False
		if worker is not None:
			try:
				worked = await worker.step()
			except Exception:
				logger.exception("worker de aprendizado falhou; tenta de novo")
		if not worked:
			if refresh_profiles is not None:
				try:
					updated = await refresh_profiles.run()
					if updated:
						logger.info("perfis atualizados: %d", updated)
				except Exception:
					logger.exception("atualização de perfis falhou; tenta de novo no próximo ciclo")
			await asyncio.sleep(interval_seconds)


async def serve() -> None:
	logging.basicConfig(level=logging.INFO, format="%(asctime)s %(levelname)s %(name)s: %(message)s")
	settings = Settings()  # pyright: ignore[reportCallIssue]  (campos obrigatorios vem do ambiente)
	composed = await compose(settings)
	tasks = [asyncio.create_task(sweep_forever(composed.ingest, settings.sweep_interval_seconds))]
	if composed.worker is not None or composed.refresh_profiles is not None:
		tasks.append(
			asyncio.create_task(
				learn_forever(composed.worker, composed.refresh_profiles, settings.learn_interval_seconds)
			)
		)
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
