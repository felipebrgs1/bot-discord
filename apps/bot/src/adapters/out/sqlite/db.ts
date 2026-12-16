/**
 * Conexao SQLite + migrations (append-only, versionadas).
 *
 * Single file via node:sqlite (no driver dep, no Docker, no pgvector).
 *
 * Conventions (same as the Go bot):
 * - append-only migrations, tracked in `schema_migrations`
 * - WAL mode so background writers (tick loops) can write while the gateway reads
 * - FTS5 (unicode61, good for PT-BR) for history search
 */

import { DatabaseSync } from "node:sqlite";

export const CURRENT_SCHEMA_VERSION = 9;

interface Migration {
	version: number;
	name: string;
	sql: string;
}

const MIGRATIONS: Migration[] = [
	{
		version: 1,
		name: "init",
		sql: `
-- Key-value config (replaces config.yaml; secrets stay in env).
CREATE TABLE config (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL,
  updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now'))
);

-- Raw message history per channel/thread.
CREATE TABLE messages (
  rowid INTEGER PRIMARY KEY AUTOINCREMENT,
  channel_id TEXT NOT NULL,
  author_id TEXT NOT NULL,
  author_name TEXT NOT NULL DEFAULT '',
  message_id TEXT NOT NULL UNIQUE,
  body TEXT NOT NULL DEFAULT '',
  reply_to TEXT,
  created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now'))
);
CREATE INDEX messages_channel_rowid ON messages(channel_id, rowid);

-- Full-text search over message bodies ("lembra quando...").
CREATE VIRTUAL TABLE messages_fts USING fts5(
  body, author_name,
  content='messages', content_rowid='rowid',
  tokenize='unicode61'
);
CREATE TRIGGER messages_fts_insert AFTER INSERT ON messages BEGIN
  INSERT INTO messages_fts(rowid, body, author_name)
  VALUES (new.rowid, new.body, new.author_name);
END;
CREATE TRIGGER messages_fts_delete AFTER DELETE ON messages BEGIN
  INSERT INTO messages_fts(messages_fts, rowid, body, author_name)
  VALUES ('delete', old.rowid, old.body, old.author_name);
END;
CREATE TRIGGER messages_fts_update AFTER UPDATE ON messages BEGIN
  INSERT INTO messages_fts(messages_fts, rowid, body, author_name)
  VALUES ('delete', old.rowid, old.body, old.author_name);
  INSERT INTO messages_fts(rowid, body, author_name)
  VALUES (new.rowid, new.body, new.author_name);
END;

-- Durable memories: kind = fact|preference|lesson|culture|episode-ref,
-- scope = group|user, status = active|contested|suppressed.
CREATE TABLE memories (
  rowid INTEGER PRIMARY KEY AUTOINCREMENT,
  key TEXT NOT NULL,
  kind TEXT NOT NULL DEFAULT 'fact',
  scope TEXT NOT NULL DEFAULT 'group',
  person_id TEXT NOT NULL DEFAULT '',
  channel_id TEXT NOT NULL DEFAULT '',
  content TEXT NOT NULL,
  status TEXT NOT NULL DEFAULT 'active',
  embedding BLOB, -- reserved for future sqlite-vec; NULL until then
  created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
  updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
  UNIQUE (key, scope, person_id, channel_id)
);
CREATE INDEX memories_scope_status ON memories(scope, status);

-- FTS over memory contents (replaces embeddings + rerank for now).
CREATE VIRTUAL TABLE memories_fts USING fts5(
  content,
  content='memories', content_rowid='rowid',
  tokenize='unicode61'
);
CREATE TRIGGER memories_fts_insert AFTER INSERT ON memories BEGIN
  INSERT INTO memories_fts(rowid, content) VALUES (new.rowid, new.content);
END;
CREATE TRIGGER memories_fts_delete AFTER DELETE ON memories BEGIN
  INSERT INTO memories_fts(memories_fts, rowid, content)
  VALUES ('delete', old.rowid, old.content);
END;
CREATE TRIGGER memories_fts_update AFTER UPDATE ON memories BEGIN
  INSERT INTO memories_fts(memories_fts, rowid, content)
  VALUES ('delete', old.rowid, old.content);
  INSERT INTO memories_fts(rowid, content) VALUES (new.rowid, new.content);
END;

-- Changelog of memory edits (creation included).
CREATE TABLE memory_versions (
  rowid INTEGER PRIMARY KEY AUTOINCREMENT,
  memory_key TEXT NOT NULL,
  scope TEXT NOT NULL DEFAULT 'group',
  person_id TEXT NOT NULL DEFAULT '',
  channel_id TEXT NOT NULL DEFAULT '',
  content TEXT NOT NULL,
  reason TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now'))
);
CREATE INDEX memory_versions_key ON memory_versions(memory_key);

-- Group stories (episodes), sources computed from messages.
CREATE TABLE episodes (
  rowid INTEGER PRIMARY KEY AUTOINCREMENT,
  key TEXT NOT NULL UNIQUE,
  title TEXT NOT NULL,
  summary TEXT NOT NULL DEFAULT '',
  outcome_known INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
  updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now'))
);

-- Rolling 6h summaries of raw traffic (~72h retained).
CREATE TABLE rolling_summaries (
  rowid INTEGER PRIMARY KEY AUTOINCREMENT,
  channel_id TEXT NOT NULL,
  window_start TEXT NOT NULL,
  summary TEXT NOT NULL,
  last_seq INTEGER NOT NULL DEFAULT 0,
  UNIQUE (channel_id, window_start)
);

-- Social feedback evidence (corrections, praise, reactions, skill runs).
CREATE TABLE interaction_events (
  rowid INTEGER PRIMARY KEY AUTOINCREMENT,
  channel_id TEXT NOT NULL,
  kind TEXT NOT NULL,
  author_id TEXT NOT NULL DEFAULT '',
  target_id TEXT NOT NULL DEFAULT '',
  detail TEXT NOT NULL DEFAULT '',
  processed INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now'))
);
CREATE INDEX interaction_events_unprocessed
  ON interaction_events(channel_id, processed, rowid);

-- Skill usage tracking (loaded vs applied + judged result).
CREATE TABLE skill_runs (
  rowid INTEGER PRIMARY KEY AUTOINCREMENT,
  skill_name TEXT NOT NULL,
  channel_id TEXT NOT NULL DEFAULT '',
  usage TEXT NOT NULL DEFAULT 'loaded',
  result TEXT NOT NULL DEFAULT 'unknown',
  created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now'))
);

-- Participation decisions, quota and open loops (follow-ups).
CREATE TABLE participation_actions (
  rowid INTEGER PRIMARY KEY AUTOINCREMENT,
  channel_id TEXT NOT NULL,
  decision TEXT NOT NULL,
  reason TEXT NOT NULL DEFAULT '',
  sent INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now'))
);
CREATE TABLE open_loops (
  rowid INTEGER PRIMARY KEY AUTOINCREMENT,
  channel_id TEXT NOT NULL,
  description TEXT NOT NULL,
  source_id TEXT NOT NULL DEFAULT '',
  expires_at TEXT,
  done INTEGER NOT NULL DEFAULT 0
);

-- AI call telemetry (powers the future metrics view).
CREATE TABLE ai_requests (
  rowid INTEGER PRIMARY KEY AUTOINCREMENT,
  operation TEXT NOT NULL,
  model TEXT NOT NULL DEFAULT '',
  provider TEXT NOT NULL DEFAULT '',
  source TEXT NOT NULL DEFAULT 'discord',
  status TEXT NOT NULL DEFAULT 'success',
  latency_ms INTEGER NOT NULL DEFAULT 0,
  input_tokens INTEGER,
  output_tokens INTEGER,
  cost REAL,
  created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now'))
);
CREATE INDEX ai_requests_created ON ai_requests(created_at);
`,
	},
	{
		version: 2,
		name: "souls",
		sql: `
-- Souls: switchable personas. channel_soul picks one per channel;
-- channels without a row use the default soul (see souls.ts).
CREATE TABLE souls (
  name TEXT PRIMARY KEY,
  body TEXT NOT NULL,
  updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now'))
);
CREATE TABLE channel_soul (
  channel_id TEXT PRIMARY KEY,
  soul_name TEXT NOT NULL
);
`,
	},
	{
		version: 3,
		name: "metrics-cache",
		sql: `
ALTER TABLE ai_requests ADD COLUMN cached_tokens INTEGER;
ALTER TABLE ai_requests ADD COLUMN cache_write_tokens INTEGER;
`,
	},
	{
		version: 4,
		name: "memory-cursors",
		sql: `
CREATE TABLE memory_cursors (
  channel_id TEXT PRIMARY KEY,
  last_rowid INTEGER NOT NULL DEFAULT 0
);
`,
	},
	{
		version: 5,
		name: "memory-version-ids",
		sql: `
-- Versao aponta para a memoria (a chave sozinha mistura pessoas/canais).
ALTER TABLE memory_versions ADD COLUMN memory_id INTEGER;
UPDATE memory_versions SET memory_id = (
  SELECT m.rowid FROM memories m
  WHERE m.key = memory_versions.memory_key AND m.scope = memory_versions.scope
    AND m.person_id = memory_versions.person_id AND m.channel_id = memory_versions.channel_id
);
CREATE INDEX memory_versions_memory ON memory_versions(memory_id);

-- Fala de bot nao vira fato na consolidacao.
ALTER TABLE messages ADD COLUMN from_bot INTEGER NOT NULL DEFAULT 0;
`,
	},
	{
		version: 6,
		name: "messages-bot-index",
		sql: `
-- Conversa desde a ultima fala do bot (texto do turno).
CREATE INDEX messages_channel_bot ON messages(channel_id, from_bot, rowid);
`,
	},
	{
		version: 7,
		name: "memory-curation",
		sql: `
-- Reafirmacoes sobem a memoria no ranking.
ALTER TABLE memories ADD COLUMN seen_count INTEGER NOT NULL DEFAULT 1;

-- Memoria de pessoa vale em todos os canais: duplicatas por canal se juntam
-- na mais recente (as versoes vao junto) e o canal fica ''.
UPDATE memory_versions SET memory_id = (
  SELECT keep.rowid FROM memories cur JOIN memories keep
    ON keep.scope = 'user' AND keep.key = cur.key AND keep.person_id = cur.person_id
  WHERE cur.rowid = memory_versions.memory_id
  ORDER BY keep.updated_at DESC, keep.rowid DESC LIMIT 1
) WHERE memory_id IN (SELECT rowid FROM memories WHERE scope = 'user');
DELETE FROM memories WHERE scope = 'user' AND rowid <> (
  SELECT keep.rowid FROM memories keep
  WHERE keep.scope = 'user' AND keep.key = memories.key AND keep.person_id = memories.person_id
  ORDER BY keep.updated_at DESC, keep.rowid DESC LIMIT 1
);
UPDATE memories SET channel_id = '' WHERE scope = 'user';
UPDATE memory_versions SET channel_id = '' WHERE scope = 'user';
CREATE INDEX memories_person ON memories(scope, person_id, status);

-- Episodios por canal (os antigos ficam globais) e com busca.
CREATE TABLE episodes_new (
  rowid INTEGER PRIMARY KEY AUTOINCREMENT,
  channel_id TEXT NOT NULL DEFAULT '',
  key TEXT NOT NULL,
  title TEXT NOT NULL,
  summary TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
  updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
  UNIQUE (channel_id, key)
);
INSERT INTO episodes_new (key, title, summary, created_at, updated_at)
  SELECT key, title, summary, created_at, updated_at FROM episodes;
DROP TABLE episodes;
ALTER TABLE episodes_new RENAME TO episodes;
CREATE VIRTUAL TABLE episodes_fts USING fts5(
  title, summary,
  content='episodes', content_rowid='rowid',
  tokenize='unicode61'
);
CREATE TRIGGER episodes_fts_insert AFTER INSERT ON episodes BEGIN
  INSERT INTO episodes_fts(rowid, title, summary) VALUES (new.rowid, new.title, new.summary);
END;
CREATE TRIGGER episodes_fts_delete AFTER DELETE ON episodes BEGIN
  INSERT INTO episodes_fts(episodes_fts, rowid, title, summary) VALUES ('delete', old.rowid, old.title, old.summary);
END;
CREATE TRIGGER episodes_fts_update AFTER UPDATE ON episodes BEGIN
  INSERT INTO episodes_fts(episodes_fts, rowid, title, summary) VALUES ('delete', old.rowid, old.title, old.summary);
  INSERT INTO episodes_fts(rowid, title, summary) VALUES (new.rowid, new.title, new.summary);
END;
INSERT INTO episodes_fts(episodes_fts) VALUES ('rebuild');
`,
	},
	{
		version: 8,
		name: "memory-blocks",
		sql: `
-- Memoria em blocos com teto (modelo do Hermes). A memoria antiga e zerada,
-- e o cursor da revisao vai para o fim do historico: nada e reprocessado.
DROP TABLE memories_fts;
DROP TABLE memories;
DROP TABLE memory_versions;
DROP TABLE episodes_fts;
DROP TABLE episodes;
-- scope: group (owner_id = canal) | user (owner_id = pessoa). entries: JSON de strings.
CREATE TABLE memory_blocks (
  scope TEXT NOT NULL,
  owner_id TEXT NOT NULL,
  entries TEXT NOT NULL DEFAULT '[]',
  updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
  PRIMARY KEY (scope, owner_id)
);
CREATE TABLE memory_block_versions (
  rowid INTEGER PRIMARY KEY AUTOINCREMENT,
  scope TEXT NOT NULL,
  owner_id TEXT NOT NULL,
  entries TEXT NOT NULL,
  reason TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now'))
);
CREATE INDEX memory_block_versions_owner ON memory_block_versions(scope, owner_id);
DELETE FROM memory_cursors;
INSERT INTO memory_cursors (channel_id, last_rowid) SELECT channel_id, MAX(rowid) FROM messages GROUP BY channel_id;
`,
	},
	{
		version: 9,
		name: "drop-memory-cursors",
		sql: `
-- A revisao de memoria saiu do bot (agora e o servico de memoria): sem cursor.
DROP TABLE memory_cursors;
`,
	},
];

/** Open (or create) the bot database and run pending migrations. */
export function openDatabase(path: string): DatabaseSync {
	const db = new DatabaseSync(path);
	db.exec("PRAGMA journal_mode = WAL;");
	db.exec("PRAGMA foreign_keys = ON;");
	migrate(db);
	return db;
}

/** Current schema version applied to an open database. */
export function schemaVersion(db: DatabaseSync): number {
	db.exec(`
    CREATE TABLE IF NOT EXISTS schema_migrations (
      version INTEGER PRIMARY KEY,
      name TEXT NOT NULL DEFAULT '',
      applied_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now'))
    );
  `);
	const row = db.prepare("SELECT COALESCE(MAX(version), 0) AS v FROM schema_migrations;").get() as { v: number };
	return row.v;
}

/** Apply pending migrations in order (up to `target`), each in its own transaction. */
export function migrate(db: DatabaseSync, target = CURRENT_SCHEMA_VERSION): void {
	const current = schemaVersion(db);
	for (const m of MIGRATIONS) {
		if (m.version <= current || m.version > target) continue;
		db.exec("BEGIN;");
		try {
			db.exec(m.sql);
			db.prepare("INSERT INTO schema_migrations (version, name) VALUES (?, ?);").run(m.version, m.name);
			db.exec("COMMIT;");
		} catch (err) {
			try {
				db.exec("ROLLBACK;");
			} catch {
				/* already rolled back */
			}
			throw err;
		}
	}
}
