-- Tabelas derivadas do histórico (messages e members são do pacote store). O
-- esquema nasceu num serviço em Python com LangChain, daí os nomes langchain_*.
-- Roda a cada subida, então tudo é IF NOT EXISTS; coluna nova entra no fim, com
-- ADD COLUMN IF NOT EXISTS.
CREATE EXTENSION IF NOT EXISTS vector;

-- Até onde cada canal já virou episódio.
CREATE TABLE IF NOT EXISTS channel_progress (
	channel_id TEXT PRIMARY KEY,
	indexed_seq BIGINT NOT NULL DEFAULT 0
);

-- Fila de episódios a aprender: pending, done ou failed.
CREATE TABLE IF NOT EXISTS learning_jobs (
	episode_key TEXT PRIMARY KEY,
	channel_id TEXT NOT NULL,
	first_seq BIGINT NOT NULL,
	last_seq BIGINT NOT NULL,
	status TEXT NOT NULL DEFAULT 'pending',
	attempts INTEGER NOT NULL DEFAULT 0,
	last_error TEXT,
	created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
	updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS learning_jobs_pending ON learning_jobs (status, created_at, episode_key);

-- member_id é a pessoa ou `group:<canal>`. O cartão é refeito quando a versão dos fatos passa da dele.
CREATE TABLE IF NOT EXISTS member_fact_versions (
	channel_id TEXT NOT NULL,
	member_id TEXT NOT NULL,
	facts_version INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (channel_id, member_id)
);
CREATE TABLE IF NOT EXISTS member_profiles (
	channel_id TEXT NOT NULL,
	member_id TEXT NOT NULL,
	body TEXT NOT NULL,
	facts_version INTEGER NOT NULL,
	updated_at TIMESTAMPTZ NOT NULL,
	PRIMARY KEY (channel_id, member_id)
);

-- participants: ids com "|" dos dois lados de cada um.
CREATE TABLE IF NOT EXISTS episodes (
	langchain_id UUID PRIMARY KEY,
	content TEXT NOT NULL,
	embedding vector({dims}) NOT NULL,
	content_tsv TSVECTOR NOT NULL,
	channel_id TEXT NOT NULL,
	started_at BIGINT NOT NULL,
	ended_at BIGINT NOT NULL,
	first_seq BIGINT NOT NULL,
	last_seq BIGINT NOT NULL,
	participants TEXT NOT NULL,
	langchain_metadata JSON
);

-- subject_id: pessoa, `group:<canal>` ou `bot`. status: active ou superseded. evidence: JSON de message_ids.
CREATE TABLE IF NOT EXISTS facts (
	langchain_id TEXT PRIMARY KEY,
	content TEXT NOT NULL,
	embedding vector({dims}) NOT NULL,
	content_tsv TSVECTOR NOT NULL,
	channel_id TEXT NOT NULL,
	subject_id TEXT NOT NULL,
	kind TEXT NOT NULL,
	source TEXT NOT NULL,
	status TEXT NOT NULL,
	observed_at BIGINT NOT NULL,
	episode_key TEXT NOT NULL,
	evidence TEXT NOT NULL,
	langchain_metadata JSON
);
