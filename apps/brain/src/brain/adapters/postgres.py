"""Postgres: historico bruto, membros, fila de aprendizado (SQL) e indices (PGVectorStore do LangChain)."""

import json
import uuid
from collections.abc import Sequence
from datetime import UTC, datetime
from typing import Literal, Self, cast

from langchain_core.documents import Document
from langchain_core.embeddings import Embeddings
from langchain_postgres import Column, PGEngine, PGVectorStore
from langchain_postgres.v2.hybrid_search_config import HybridSearchConfig, reciprocal_rank_fusion
from sqlalchemy import text
from sqlalchemy.ext.asyncio import AsyncEngine

from brain.application.ports import (
	EpisodeHit,
	EpisodeQuery,
	FactHit,
	FactQuery,
	LearningJob,
	MemberEntry,
	MemberFactsVersion,
)
from brain.domain.episodes import Episode, Message
from brain.domain.facts import Fact, FactKind, FactSource, FactStatus
from brain.domain.profiles import Profile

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
	(
		2,
		"facts_queue_members",
		[
			"""
			CREATE TABLE learning_jobs (
				episode_key TEXT PRIMARY KEY,
				channel_id TEXT NOT NULL,
				first_seq BIGINT NOT NULL,
				last_seq BIGINT NOT NULL,
				status TEXT NOT NULL DEFAULT 'pending',
				attempts INTEGER NOT NULL DEFAULT 0,
				last_error TEXT,
				created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
				updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
			)
			""",
			"CREATE INDEX learning_jobs_pending ON learning_jobs (status, created_at, episode_key)",
			"""
			CREATE TABLE members (
				channel_id TEXT NOT NULL,
				author_id TEXT NOT NULL,
				display_name TEXT NOT NULL,
				names TEXT[] NOT NULL,
				last_seen TIMESTAMPTZ NOT NULL,
				PRIMARY KEY (channel_id, author_id)
			)
			""",
		],
	),
	(
		3,
		"member_profiles",
		[
			"""
			CREATE TABLE member_fact_versions (
				channel_id TEXT NOT NULL,
				member_id TEXT NOT NULL,
				facts_version INTEGER NOT NULL DEFAULT 0,
				PRIMARY KEY (channel_id, member_id)
			)
			""",
			"""
			CREATE TABLE member_profiles (
				channel_id TEXT NOT NULL,
				member_id TEXT NOT NULL,
				body TEXT NOT NULL,
				facts_version INTEGER NOT NULL,
				updated_at TIMESTAMPTZ NOT NULL,
				PRIMARY KEY (channel_id, member_id)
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

	async def range(self, channel_id: str, first_seq: int, last_seq: int) -> list[Message]:
		async with self._engine.connect() as conn:
			rows = await conn.execute(
				text(
					f"SELECT {MESSAGE_COLUMNS} FROM messages "
					"WHERE channel_id = :channel_id AND seq BETWEEN :first_seq AND :last_seq "
					"ORDER BY seq"
				),
				{"channel_id": channel_id, "first_seq": first_seq, "last_seq": last_seq},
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


class PgMemberDirectory:
	def __init__(self, engine: AsyncEngine) -> None:
		self._engine = engine

	async def record(self, messages: Sequence[Message]) -> None:
		humans = [m for m in messages if not m.from_bot and m.author_id.strip() and m.author_name.strip()]
		if not humans:
			return
		upsert = text(
			"INSERT INTO members (channel_id, author_id, display_name, names, last_seen) "
			"VALUES (:channel_id, :author_id, :name, ARRAY[:name], :last_seen) "
			"ON CONFLICT (channel_id, author_id) DO UPDATE SET "
			"display_name = CASE WHEN EXCLUDED.last_seen >= members.last_seen "
			"THEN EXCLUDED.display_name ELSE members.display_name END, "
			"names = CASE WHEN :name = ANY(members.names) THEN members.names "
			"ELSE array_append(members.names, :name) END, "
			"last_seen = GREATEST(members.last_seen, EXCLUDED.last_seen)"
		)
		async with self._engine.begin() as conn:
			for message in humans:
				await conn.execute(
					upsert,
					{
						"channel_id": message.channel_id,
						"author_id": message.author_id,
						"name": message.author_name.strip(),
						"last_seen": message.created_at,
					},
				)

	async def list_channel(self, channel_id: str) -> list[MemberEntry]:
		async with self._engine.connect() as conn:
			rows = await conn.execute(
				text(
					"SELECT channel_id, author_id, display_name, names, last_seen "
					"FROM members WHERE channel_id = :channel_id "
					"ORDER BY last_seen DESC, author_id"
				),
				{"channel_id": channel_id},
			)
			return [
				MemberEntry(
					channel_id=row.channel_id,
					author_id=row.author_id,
					display_name=row.display_name,
					names=tuple(row.names),
					last_seen=row.last_seen.astimezone(UTC),
				)
				for row in rows
			]

	async def resolve(self, channel_id: str, member: str) -> MemberEntry | None:
		needle = member.strip()
		if not needle:
			return None
		async with self._engine.connect() as conn:
			row = (
				await conn.execute(
					text(
						"SELECT channel_id, author_id, display_name, names, last_seen "
						"FROM members WHERE channel_id = :channel_id AND author_id = :needle"
					),
					{"channel_id": channel_id, "needle": needle},
				)
			).first()
			if row is None:
				row = (
					await conn.execute(
						text(
							"SELECT channel_id, author_id, display_name, names, last_seen "
							"FROM members WHERE channel_id = :channel_id "
							"AND EXISTS (SELECT 1 FROM unnest(names) AS n WHERE lower(n) = lower(:needle)) "
							"ORDER BY last_seen DESC, author_id LIMIT 1"
						),
						{"channel_id": channel_id, "needle": needle},
					)
				).first()
		if row is None:
			return None
		return MemberEntry(
			channel_id=row.channel_id,
			author_id=row.author_id,
			display_name=row.display_name,
			names=tuple(row.names),
			last_seen=row.last_seen.astimezone(UTC),
		)


class PgLearningQueue:
	def __init__(self, engine: AsyncEngine) -> None:
		self._engine = engine

	async def enqueue(self, episodes: Sequence[Episode]) -> int:
		if not episodes:
			return 0
		insert = text(
			"INSERT INTO learning_jobs (episode_key, channel_id, first_seq, last_seq) "
			"VALUES (:episode_key, :channel_id, :first_seq, :last_seq) "
			"ON CONFLICT (episode_key) DO NOTHING RETURNING episode_key"
		)
		added = 0
		async with self._engine.begin() as conn:
			for episode in episodes:
				res = await conn.execute(
					insert,
					{
						"episode_key": episode.key,
						"channel_id": episode.channel_id,
						"first_seq": episode.first_seq,
						"last_seq": episode.last_seq,
					},
				)
				if res.first() is not None:
					added += 1
		return added

	async def claim_next(self, *, max_attempts: int = 3) -> LearningJob | None:
		async with self._engine.begin() as conn:
			row = (
				await conn.execute(
					text(
						"WITH next_job AS ("
						"  SELECT episode_key FROM learning_jobs "
						"  WHERE status = 'pending' AND attempts < :max_attempts "
						"  ORDER BY created_at, episode_key "
						"  FOR UPDATE SKIP LOCKED LIMIT 1"
						") "
						"UPDATE learning_jobs j "
						"SET status = 'processing', updated_at = now() "
						"FROM next_job "
						"WHERE j.episode_key = next_job.episode_key "
						"RETURNING j.episode_key, j.channel_id, j.first_seq, j.last_seq, j.attempts"
					),
					{"max_attempts": max_attempts},
				)
			).first()
		if row is None:
			return None
		return LearningJob(
			episode_key=row.episode_key,
			channel_id=row.channel_id,
			first_seq=row.first_seq,
			last_seq=row.last_seq,
			attempts=row.attempts,
		)

	async def complete(self, episode_key: str) -> None:
		async with self._engine.begin() as conn:
			await conn.execute(
				text(
					"UPDATE learning_jobs SET status = 'done', last_error = NULL, updated_at = now() "
					"WHERE episode_key = :episode_key"
				),
				{"episode_key": episode_key},
			)

	async def fail(self, episode_key: str, error: str, *, max_attempts: int = 3) -> bool:
		async with self._engine.begin() as conn:
			row = (
				await conn.execute(
					text(
						"UPDATE learning_jobs SET "
						"attempts = attempts + 1, "
						"last_error = :error, "
						"status = CASE WHEN attempts + 1 >= :max_attempts THEN 'failed' ELSE 'pending' END, "
						"updated_at = now() "
						"WHERE episode_key = :episode_key "
						"RETURNING status"
					),
					{"episode_key": episode_key, "error": error[:1000], "max_attempts": max_attempts},
				)
			).first()
		return bool(row is not None and row.status == "failed")

	async def release_processing(self) -> int:
		"""Devolve jobs que ficaram presos em processing apos reinicio abrupto."""
		async with self._engine.begin() as conn:
			result = await conn.execute(
				text(
					"UPDATE learning_jobs SET status = 'pending', updated_at = now() "
					"WHERE status = 'processing' RETURNING episode_key"
				)
			)
			return len(result.fetchall())


EPISODES_TABLE = "episodes"
METADATA_COLUMNS = ["channel_id", "started_at", "ended_at", "first_seq", "last_seq", "participants"]
# Quantos candidatos cada lado (vetor e texto) entrega para a fusao.
CANDIDATES = 20
EPISODE_NAMESPACE = uuid.UUID("6f0c6a54-52c1-4d6e-9d57-2b5d6f3d1c11")


def _hybrid_config(index_name: str = "episodes_content_tsv") -> HybridSearchConfig:
	"""Busca hibrida: vizinhos por embedding + texto em portugues, juntos por reciprocal rank fusion."""
	return HybridSearchConfig(
		tsv_column="content_tsv",
		tsv_lang="pg_catalog.portuguese",
		fusion_function=reciprocal_rank_fusion,
		fusion_function_parameters={"rrf_k": 60},
		primary_top_k=CANDIDATES,
		secondary_top_k=CANDIDATES,
		index_name=index_name,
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
			# Fica no langchain_metadata (JSONB): permite deduplicar episodios ja presentes na conversa recente.
			"message_ids": [m.message_id for m in episode.messages],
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
				hybrid_search_config=_hybrid_config("episodes_content_tsv"),
			)
		store = await PGVectorStore.create(
			pg_engine,
			embedding_service=embeddings,
			table_name=EPISODES_TABLE,
			metadata_columns=METADATA_COLUMNS,
			hybrid_search_config=_hybrid_config("episodes_content_tsv"),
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
				message_ids=tuple(document.metadata.get("message_ids") or ()),
			)
			for document, score in found
		]


FACTS_TABLE = "facts"
FACT_METADATA_COLUMNS = [
	"channel_id",
	"subject_id",
	"kind",
	"source",
	"status",
	"observed_at",
	"episode_key",
	"evidence",
]


def _fact_document(fact: Fact) -> Document:
	return Document(
		id=fact.id,
		page_content=fact.statement,
		metadata={
			"channel_id": fact.channel_id,
			"subject_id": fact.subject_id,
			"kind": fact.kind,
			"source": fact.source,
			"status": fact.status,
			"observed_at": int(fact.observed_at.timestamp()),
			"episode_key": fact.episode_key,
			"evidence": json.dumps(list(fact.evidence)),
		},
	)


def _fact_from_parts(
	*,
	fact_id: str,
	statement: str,
	channel_id: str,
	subject_id: str,
	kind: str,
	source: str,
	status: str,
	observed_at: int,
	episode_key: str,
	evidence_raw: str,
) -> Fact:
	evidence_list = cast(list[str], json.loads(evidence_raw))
	return Fact(
		id=fact_id,
		channel_id=channel_id,
		subject_id=subject_id,
		kind=cast(FactKind, kind),
		statement=statement,
		source=cast(FactSource, source),
		evidence=tuple(evidence_list),
		episode_key=episode_key,
		observed_at=datetime.fromtimestamp(observed_at, UTC),
		status=cast(Literal["active", "superseded"], status),
	)


class PgFactStore:
	def __init__(self, engine: AsyncEngine, store: PGVectorStore) -> None:
		self._engine = engine
		self._store = store

	@classmethod
	async def create(cls, engine: AsyncEngine, embeddings: Embeddings, *, vector_size: int) -> Self:
		"""Abre o indice de fatos, criando a tabela na primeira vez."""
		pg_engine = PGEngine.from_engine(engine)
		async with engine.connect() as conn:
			exists = (await conn.execute(text("SELECT to_regclass(:table)"), {"table": FACTS_TABLE})).scalar_one()
		if exists is None:
			await pg_engine.ainit_vectorstore_table(
				FACTS_TABLE,
				vector_size,
				id_column=Column("langchain_id", "TEXT", nullable=False),
				metadata_columns=[
					Column("channel_id", "TEXT", nullable=False),
					Column("subject_id", "TEXT", nullable=False),
					Column("kind", "TEXT", nullable=False),
					Column("source", "TEXT", nullable=False),
					Column("status", "TEXT", nullable=False),
					Column("observed_at", "BIGINT", nullable=False),
					Column("episode_key", "TEXT", nullable=False),
					Column("evidence", "TEXT", nullable=False),
				],
				hybrid_search_config=_hybrid_config("facts_content_tsv"),
			)
		store = await PGVectorStore.create(
			pg_engine,
			embedding_service=embeddings,
			table_name=FACTS_TABLE,
			metadata_columns=FACT_METADATA_COLUMNS,
			hybrid_search_config=_hybrid_config("facts_content_tsv"),
		)
		return cls(engine, store)

	async def save(self, facts: Sequence[Fact]) -> None:
		if facts:
			await self._store.aadd_documents([_fact_document(f) for f in facts])  # pyright: ignore[reportUnknownMemberType]

	async def set_status(self, fact_id: str, status: FactStatus) -> None:
		async with self._engine.begin() as conn:
			await conn.execute(
				text("UPDATE facts SET status = :status WHERE langchain_id = :fact_id"),
				{"fact_id": fact_id, "status": status},
			)

	async def list_by_member(
		self,
		channel_id: str,
		subject_id: str,
		*,
		limit: int = 8,
		include_superseded: bool = False,
	) -> list[Fact]:
		status_clause = "" if include_superseded else "AND status = 'active' "
		async with self._engine.connect() as conn:
			rows = await conn.execute(
				text(
					"SELECT langchain_id, content, channel_id, subject_id, kind, source, status, "
					"observed_at, episode_key, evidence "
					f"FROM facts WHERE channel_id = :channel_id AND subject_id = :subject_id {status_clause}"
					"ORDER BY observed_at DESC, langchain_id LIMIT :limit"
				),
				{"channel_id": channel_id, "subject_id": subject_id, "limit": limit},
			)
			return [
				_fact_from_parts(
					fact_id=row.langchain_id,
					statement=row.content,
					channel_id=row.channel_id,
					subject_id=row.subject_id,
					kind=row.kind,
					source=row.source,
					status=row.status,
					observed_at=row.observed_at,
					episode_key=row.episode_key,
					evidence_raw=row.evidence,
				)
				for row in rows
			]

	async def search(self, query: FactQuery) -> list[FactHit]:
		metadata_filter: dict[str, object] = {
			"$and": [
				{"channel_id": {"$eq": query.channel_id}},
				{"subject_id": {"$eq": query.subject_id}},
				{"status": {"$eq": "active"}},
			]
		}
		found = await self._store.asimilarity_search_with_score(  # pyright: ignore[reportUnknownMemberType]
			query.text, k=query.limit, filter=metadata_filter, fts_query=query.text
		)
		return [
			FactHit(
				fact=_fact_from_parts(
					fact_id=str(document.id or ""),
					statement=document.page_content,
					channel_id=document.metadata["channel_id"],
					subject_id=document.metadata["subject_id"],
					kind=document.metadata["kind"],
					source=document.metadata["source"],
					status=document.metadata["status"],
					observed_at=int(document.metadata["observed_at"]),
					episode_key=document.metadata["episode_key"],
					evidence_raw=document.metadata["evidence"],
				),
				score=float(score),
			)
			for document, score in found
		]


class PgProfileStore:
	def __init__(self, engine: AsyncEngine) -> None:
		self._engine = engine

	async def get(self, channel_id: str, member_id: str) -> Profile | None:
		async with self._engine.connect() as conn:
			row = (
				await conn.execute(
					text(
						"SELECT channel_id, member_id, body, facts_version, updated_at "
						"FROM member_profiles WHERE channel_id = :channel_id AND member_id = :member_id"
					),
					{"channel_id": channel_id, "member_id": member_id},
				)
			).first()
		if row is None:
			return None
		return Profile(
			channel_id=row.channel_id,
			member_id=row.member_id,
			body=row.body,
			facts_version=row.facts_version,
			updated_at=row.updated_at.astimezone(UTC),
		)

	async def save(self, profile: Profile) -> None:
		async with self._engine.begin() as conn:
			await conn.execute(
				text(
					"INSERT INTO member_profiles (channel_id, member_id, body, facts_version, updated_at) "
					"VALUES (:channel_id, :member_id, :body, :facts_version, :updated_at) "
					"ON CONFLICT (channel_id, member_id) DO UPDATE SET "
					"body = EXCLUDED.body, facts_version = EXCLUDED.facts_version, updated_at = EXCLUDED.updated_at"
				),
				{
					"channel_id": profile.channel_id,
					"member_id": profile.member_id,
					"body": profile.body,
					"facts_version": profile.facts_version,
					"updated_at": profile.updated_at,
				},
			)

	async def bump_facts_version(self, channel_id: str, member_id: str) -> int:
		async with self._engine.begin() as conn:
			result = await conn.execute(
				text(
					"INSERT INTO member_fact_versions (channel_id, member_id, facts_version) "
					"VALUES (:channel_id, :member_id, 1) "
					"ON CONFLICT (channel_id, member_id) DO UPDATE "
					"SET facts_version = member_fact_versions.facts_version + 1 "
					"RETURNING facts_version"
				),
				{"channel_id": channel_id, "member_id": member_id},
			)
			return int(result.scalar_one())

	async def members_needing_refresh(self) -> list[MemberFactsVersion]:
		async with self._engine.connect() as conn:
			rows = await conn.execute(
				text(
					"SELECT v.channel_id, v.member_id, v.facts_version "
					"FROM member_fact_versions v "
					"LEFT JOIN member_profiles p "
					"  ON p.channel_id = v.channel_id AND p.member_id = v.member_id "
					"WHERE v.facts_version > COALESCE(p.facts_version, 0) "
					"ORDER BY v.channel_id, v.member_id"
				)
			)
			return [
				MemberFactsVersion(
					channel_id=row.channel_id,
					member_id=row.member_id,
					facts_version=row.facts_version,
				)
				for row in rows
			]
