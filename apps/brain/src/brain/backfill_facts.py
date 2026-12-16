"""Carga inicial de fatos: enfileira episodios ja indexados na fase 1 para o worker aprender.

Uso: `uv run python -m brain.backfill_facts --channel <id> --limit 50`
"""

import argparse
import asyncio

from sqlalchemy import text
from sqlalchemy.ext.asyncio import AsyncEngine, create_async_engine

from brain.adapters.postgres import PgLearningQueue, PgMemberDirectory, PgMessageLog, migrate
from brain.domain.episodes import Episode
from brain.settings import Settings


async def backfill_channel(engine: AsyncEngine, channel_id: str, *, limit: int = 50) -> int:
	"""Enfileira ate `limit` episodios do canal que ainda nao entraram em `learning_jobs`."""
	if limit <= 0:
		return 0
	log = PgMessageLog(engine)
	members = PgMemberDirectory(engine)
	queue = PgLearningQueue(engine)
	async with engine.connect() as conn:
		rows = (
			await conn.execute(
				text(
					"SELECT e.channel_id, e.first_seq, e.last_seq "
					"FROM episodes e "
					"WHERE e.channel_id = :channel_id "
					"AND NOT EXISTS ("
					"  SELECT 1 FROM learning_jobs j "
					"  WHERE j.episode_key = e.channel_id || ':' || e.first_seq::text"
					") "
					"ORDER BY e.first_seq LIMIT :limit"
				),
				{"channel_id": channel_id, "limit": limit},
			)
		).fetchall()
	episodes: list[Episode] = []
	for row in rows:
		messages = await log.range(row.channel_id, row.first_seq, row.last_seq)
		if not messages:
			continue
		await members.record(messages)
		episode = Episode(channel_id=row.channel_id, messages=tuple(messages))
		if episode.worth_indexing:
			episodes.append(episode)
	return await queue.enqueue(episodes)


async def _run(channel_id: str, limit: int) -> None:
	settings = Settings()  # pyright: ignore[reportCallIssue]
	engine = create_async_engine(settings.database_url)
	try:
		await migrate(engine)
		enqueued = await backfill_channel(engine, channel_id, limit=limit)
		print(f"enfileirados {enqueued} episódios do canal {channel_id}")
	finally:
		await engine.dispose()


def main() -> None:
	parser = argparse.ArgumentParser(description="Enfileira episódios antigos de um canal para extração de fatos.")
	parser.add_argument("--channel", required=True, help="Id do canal no Discord")
	parser.add_argument("--limit", type=int, default=50, help="Máximo de episódios enfileirados nesta execução")
	args = parser.parse_args()
	asyncio.run(_run(args.channel, args.limit))


if __name__ == "__main__":
	main()
