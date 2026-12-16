"""Postgres: historico bruto (SQL direto) e indice de episodios (PGVectorStore do LangChain)."""

import uuid
from collections.abc import Sequence
from datetime import UTC, datetime
from typing import Self

from langchain_core.documents import Document
from langchain_core.embeddings import Embeddings
from langchain_postgres import Column, PGEngine, PGVectorStore
from langchain_postgres.v2.hybrid_search_config import HybridSearchConfig, reciprocal_rank_fusion
from sqlalchemy import text
from sqlalchemy.ext.asyncio import AsyncEngine

from brain.application.ports import EpisodeHit, EpisodeQuery
from brain.domain.episodes import Episode, Message

# Append-only: mudou o esquema, entra uma versao nova no fim.
MIGRATIONS: list[tuple[int, str, list[str]]] = [
	(
		1,
		"init",
		[
			"CREATE EXTENSION IF NOT EXISTS vector",
			"""
			CREATE TABLE messages (
				message_id TEXT PRIMARY KEY,
				channel_id TEXT NOT NULL,
				seq BIGINT NOT NULL,
				author_id TEXT NOT NULL,
				author_name TEXT NOT NULL,
				body TEXT NOT NULL,
				created_at TIMESTAMPTZ NOT NULL,
				from_bot BOOLEAN NOT NULL DEFAULT FALSE
			)
			""",
			"CREATE INDEX messages_channel_seq ON messages (channel_id, seq)",
			"""
			CREATE TABLE channel_progress (
				channel_id TEXT PRIMARY KEY,
				indexed_seq BIGINT NOT NULL DEFAULT 0
			)
			""",
		],
	),
]


async def migrate(engine: AsyncEngine) -> None:
	"""Aplica as migracoes pendentes, cada uma na sua transacao."""
	async with engine.begin() as conn:
		await conn.execute(
			text(
				"CREATE TABLE IF NOT EXISTS schema_migrations "
				"(version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at TIMESTAMPTZ NOT NULL DEFAULT now())"
			)
		)
		current = (await conn.execute(text("SELECT COALESCE(MAX(version), 0) FROM schema_migrations"))).scalar_one()
	for version, name, statements in MIGRATIONS:
		if version <= current:
			continue
		async with engine.begin() as conn:
			for statement in statements:
				await conn.execute(text(statement))
			await conn.execute(
				text("INSERT INTO schema_migrations (version, name) VALUES (:version, :name)"),
				{"version": version, "name": name},
			)


MESSAGE_COLUMNS = "seq, channel_id, author_id, author_name, message_id, body, created_at, from_bot"


class PgMessageLog:
	def __init__(self, engine: AsyncEngine) -> None:
		self._engine = engine

	async def append(self, messages: Sequence[Message]) -> list[Message]:
		if not messages:
			return []
		fresh: list[Message] = []
		insert = text(
			f"INSERT INTO messages ({MESSAGE_COLUMNS}) "
			"VALUES (:seq, :channel_id, :author_id, :author_name, :message_id, :body, :created_at, :from_bot) "
			"ON CONFLICT (message_id) DO NOTHING RETURNING message_id"
		)
		async with self._engine.begin() as conn:
			for message in messages:
				inserted = await conn.execute(
					insert,
					{
						"seq": message.seq,
						"channel_id": message.channel_id,
						"author_id": message.author_id,
						"author_name": message.author_name,
						"message_id": message.message_id,
						"body": message.body,
						"created_at": message.created_at,
						"from_bot": message.from_bot,
					},
				)
				if inserted.first() is not None:
					fresh.append(message)
		return fresh

	async def cursor(self, channel_id: str) -> int:
		async with self._engine.connect() as conn:
			result = await conn.execute(
				text("SELECT COALESCE(MAX(seq), 0) FROM messages WHERE channel_id = :channel_id"),
				{"channel_id": channel_id},
			)
			return int(result.scalar_one())

	async def unindexed(self, channel_id: str, limit: int) -> list[Message]:
		async with self._engine.connect() as conn:
			rows = await conn.execute(
				text(
					f"SELECT {MESSAGE_COLUMNS} FROM messages WHERE channel_id = :channel_id AND seq > COALESCE("
					"(SELECT indexed_seq FROM channel_progress WHERE channel_id = :channel_id), 0) "
					"ORDER BY seq LIMIT :limit"
				),
				{"channel_id": channel_id, "limit": limit},
			)
			return [
				Message(
					seq=row.seq,
					channel_id=row.channel_id,
					author_id=row.author_id,
					author_name=row.author_name,
					message_id=row.message_id,
					body=row.body,
					created_at=row.created_at.astimezone(UTC),
					from_bot=row.from_bot,
				)
				for row in rows
			]

	async def mark_indexed(self, channel_id: str, seq: int) -> None:
		async with self._engine.begin() as conn:
			await conn.execute(
				text(
					"INSERT INTO channel_progress (channel_id, indexed_seq) VALUES (:channel_id, :seq) "
					"ON CONFLICT (channel_id) DO UPDATE "
					"SET indexed_seq = GREATEST(channel_progress.indexed_seq, EXCLUDED.indexed_seq)"
				),
				{"channel_id": channel_id, "seq": seq},
			)

	async def channels_with_unindexed(self) -> list[str]:
		async with self._engine.connect() as conn:
			rows = await conn.execute(
				text(
					"SELECT m.channel_id FROM messages m LEFT JOIN channel_progress p ON p.channel_id = m.channel_id "
					"GROUP BY m.channel_id, p.indexed_seq HAVING MAX(m.seq) > COALESCE(p.indexed_seq, 0) "
					"ORDER BY m.channel_id"
				)
			)
			return [row.channel_id for row in rows]


EPISODES_TABLE = "episodes"
METADATA_COLUMNS = ["channel_id", "started_at", "ended_at", "first_seq", "last_seq", "participants"]
# Quantos candidatos cada lado (vetor e texto) entrega para a fusao.
CANDIDATES = 20
EPISODE_NAMESPACE = uuid.UUID("6f0c6a54-52c1-4d6e-9d57-2b5d6f3d1c11")


def _hybrid_config() -> HybridSearchConfig:
	"""Busca hibrida: vizinhos por embedding + texto em portugues, juntos por reciprocal rank fusion."""
	return HybridSearchConfig(
		tsv_column="content_tsv",
		tsv_lang="pg_catalog.portuguese",
		fusion_function=reciprocal_rank_fusion,
		fusion_function_parameters={"rrf_k": 60},
		primary_top_k=CANDIDATES,
		secondary_top_k=CANDIDATES,
		index_name="episodes_content_tsv",
	)


def _document(episode: Episode) -> Document:
	return Document(
		id=str(uuid.uuid5(EPISODE_NAMESPACE, episode.key)),
		page_content=episode.transcript,
		metadata={
			"channel_id": episode.channel_id,
			"started_at": int(episode.started_at.timestamp()),
			"ended_at": int(episode.ended_at.timestamp()),
			"first_seq": episode.first_seq,
			"last_seq": episode.last_seq,
			# Texto com delimitador dos dois lados: "quem falou" vira um LIKE sem falso positivo de prefixo.
			"participants": "|" + "|".join(episode.participants) + "|",
		},
	)


def _filter(query: EpisodeQuery) -> dict[str, object]:
	clauses: list[dict[str, object]] = [{"channel_id": {"$eq": query.channel_id}}]
	if query.since:
		clauses.append({"ended_at": {"$gte": int(query.since.timestamp())}})
	if query.author_id:
		clauses.append({"participants": {"$like": f"%|{query.author_id}|%"}})
	return clauses[0] if len(clauses) == 1 else {"$and": clauses}


class PgEpisodeIndex:
	def __init__(self, store: PGVectorStore) -> None:
		self._store = store

	@classmethod
	async def create(cls, engine: AsyncEngine, embeddings: Embeddings, *, vector_size: int) -> Self:
		"""Abre o indice, criando a tabela na primeira vez. `vector_size` e a dimensao do modelo de embedding."""
		pg_engine = PGEngine.from_engine(engine)
		async with engine.connect() as conn:
			exists = (await conn.execute(text("SELECT to_regclass(:table)"), {"table": EPISODES_TABLE})).scalar_one()
		if exists is None:
			await pg_engine.ainit_vectorstore_table(
				EPISODES_TABLE,
				vector_size,
				metadata_columns=[
					Column("channel_id", "TEXT", nullable=False),
					Column("started_at", "BIGINT", nullable=False),
					Column("ended_at", "BIGINT", nullable=False),
					Column("first_seq", "BIGINT", nullable=False),
					Column("last_seq", "BIGINT", nullable=False),
					Column("participants", "TEXT", nullable=False),
				],
				hybrid_search_config=_hybrid_config(),
			)
		store = await PGVectorStore.create(
			pg_engine,
			embedding_service=embeddings,
			table_name=EPISODES_TABLE,
			metadata_columns=METADATA_COLUMNS,
			hybrid_search_config=_hybrid_config(),
		)
		return cls(store)

	async def add(self, episodes: Sequence[Episode]) -> None:
		if episodes:
			# Mesmo id = mesmo episodio: o upsert troca conteudo, embedding e metadados.
			# Tipagem: o langchain-postgres declara `ids: list` sem parametro.
			await self._store.aadd_documents([_document(e) for e in episodes])  # pyright: ignore[reportUnknownMemberType]

	async def search(self, query: EpisodeQuery) -> list[EpisodeHit]:
		# Tipagem: o langchain-postgres declara `filter: dict` sem parametro.
		found = await self._store.asimilarity_search_with_score(  # pyright: ignore[reportUnknownMemberType]
			query.text, k=query.limit, filter=_filter(query), fts_query=query.text
		)
		return [
			EpisodeHit(
				channel_id=document.metadata["channel_id"],
				started_at=datetime.fromtimestamp(document.metadata["started_at"], UTC),
				ended_at=datetime.fromtimestamp(document.metadata["ended_at"], UTC),
				transcript=document.page_content,
				score=float(score),
			)
			for document, score in found
		]
