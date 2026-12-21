-- Esquema do bot.db na versão 9, a última do bot em TypeScript.
CREATE TABLE config (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL,
  updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now'))
);

CREATE TABLE messages (
  rowid INTEGER PRIMARY KEY AUTOINCREMENT,
  channel_id TEXT NOT NULL,
  author_id TEXT NOT NULL,
  author_name TEXT NOT NULL DEFAULT '',
  message_id TEXT NOT NULL UNIQUE,
  body TEXT NOT NULL DEFAULT '',
  reply_to TEXT,
  created_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now')),
  from_bot INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX messages_channel_rowid ON messages(channel_id, rowid);
CREATE INDEX messages_channel_bot ON messages(channel_id, from_bot, rowid);

CREATE VIRTUAL TABLE messages_fts USING fts5(
  body, author_name,
  content='messages', content_rowid='rowid',
  tokenize='unicode61'
);
CREATE TRIGGER messages_fts_insert AFTER INSERT ON messages BEGIN
  INSERT INTO messages_fts(rowid, body, author_name) VALUES (new.rowid, new.body, new.author_name);
END;
CREATE TRIGGER messages_fts_delete AFTER DELETE ON messages BEGIN
  INSERT INTO messages_fts(messages_fts, rowid, body, author_name) VALUES ('delete', old.rowid, old.body, old.author_name);
END;
CREATE TRIGGER messages_fts_update AFTER UPDATE ON messages BEGIN
  INSERT INTO messages_fts(messages_fts, rowid, body, author_name) VALUES ('delete', old.rowid, old.body, old.author_name);
  INSERT INTO messages_fts(rowid, body, author_name) VALUES (new.rowid, new.body, new.author_name);
END;

-- Souls: complemento da personalidade, trocável por canal.
CREATE TABLE souls (
  name TEXT PRIMARY KEY,
  body TEXT NOT NULL,
  updated_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ','now'))
);
CREATE TABLE channel_soul (
  channel_id TEXT PRIMARY KEY,
  soul_name TEXT NOT NULL
);

-- Memória explícita. scope: group (owner_id = canal) | user (owner_id = pessoa). entries: JSON de strings.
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
