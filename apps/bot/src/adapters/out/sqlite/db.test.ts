import { DatabaseSync } from "node:sqlite";
import { describe, expect, it } from "bun:test";
import { migrate, openDatabase, schemaVersion } from "./db.ts";

function memDb(): DatabaseSync {
	const db = new DatabaseSync(":memory:");
	migrate(db);
	return db;
}

describe("migrations", () => {
	it("applies all migrations and reports the version", () => {
		const db = memDb();
		expect(schemaVersion(db)).toBe(9);
		const tables = db
			.prepare("SELECT name FROM sqlite_master WHERE type IN ('table','trigger') ORDER BY name;")
			.all() as { name: string }[];
		const names = new Set(tables.map((t) => t.name));
		for (const t of [
			"config",
			"messages",
			"messages_fts",
			"memory_blocks",
			"memory_block_versions",
			"rolling_summaries",
			"interaction_events",
			"skill_runs",
			"participation_actions",
			"open_loops",
			"ai_requests",
			"souls",
			"channel_soul",
			"schema_migrations",
		]) {
			expect(names.has(t), `missing ${t}`).toBe(true);
		}
		const indexes = db.prepare("SELECT name FROM sqlite_master WHERE type = 'index';").all() as { name: string }[];
		expect(indexes.map((i) => i.name)).toContain("messages_channel_bot");
		const cacheCols = db.prepare("SELECT name FROM pragma_table_info('ai_requests');").all() as { name: string }[];
		const cacheNames = new Set(cacheCols.map((c) => c.name));
		expect(cacheNames.has("cached_tokens")).toBe(true);
		expect(cacheNames.has("cache_write_tokens")).toBe(true);
		db.close();
	});

	it("is idempotent", () => {
		const db = memDb();
		migrate(db);
		expect(schemaVersion(db)).toBe(9);
		db.close();
	});

	it("openDatabase enables WAL", () => {
		const db = openDatabase(":memory:");
		const row = db.prepare("PRAGMA journal_mode;").get() as { journal_mode: string };
		expect(row.journal_mode.toLowerCase()).toBe("memory");
		db.close();
	});
});

describe("v5 memory-version-ids", () => {
	it("liga versoes antigas a memoria certa por chave, escopo, pessoa e canal", () => {
		const db = new DatabaseSync(":memory:");
		migrate(db, 4);
		const insert = db.prepare(
			"INSERT INTO memories (key, kind, scope, person_id, channel_id, content) VALUES (?,?,?,?,?,?);",
		);
		const ana = Number(insert.run("jogo", "fact", "user", "ana", "c1", "Terraria").lastInsertRowid);
		const bruno = Number(insert.run("jogo", "fact", "user", "bruno", "c1", "LoL").lastInsertRowid);
		const version = db.prepare(
			"INSERT INTO memory_versions (memory_key, scope, person_id, channel_id, content) VALUES (?,?,?,?,?);",
		);
		version.run("jogo", "user", "ana", "c1", "Terraria");
		version.run("jogo", "user", "bruno", "c1", "LoL");
		migrate(db, 5);
		const rows = db.prepare("SELECT content, memory_id FROM memory_versions ORDER BY rowid;").all();
		expect(rows).toEqual([
			{ content: "Terraria", memory_id: ana },
			{ content: "LoL", memory_id: bruno },
		]);
		db.close();
	});
});

describe("v7 memory-curation", () => {
	it("memoria de pessoa vira global: duplicatas por canal se juntam na mais recente, com as versoes", () => {
		const db = new DatabaseSync(":memory:");
		migrate(db, 6);
		const insert = db.prepare(
			"INSERT INTO memories (key, kind, scope, person_id, channel_id, content, updated_at) VALUES (?,?,?,?,?,?,?);",
		);
		const old = Number(insert.run("jogo", "fact", "user", "ana", "c1", "Terraria", "2026-01-01").lastInsertRowid);
		const recent = Number(insert.run("jogo", "fact", "user", "ana", "c2", "Stardew", "2026-02-01").lastInsertRowid);
		insert.run("regra", "culture", "group", "", "c1", "sextou", "2026-01-01");
		const version = db.prepare("INSERT INTO memory_versions (memory_id, memory_key, scope, person_id, channel_id, content) VALUES (?,?,?,?,?,?);");
		version.run(old, "jogo", "user", "ana", "c1", "Terraria");
		version.run(recent, "jogo", "user", "ana", "c2", "Stardew");
		db.prepare("INSERT INTO episodes (key, title, summary) VALUES ('saga', 'A saga', 'resumo');").run();
		migrate(db, 7);
		expect(db.prepare("SELECT rowid, channel_id, content, seen_count FROM memories WHERE scope = 'user';").all()).toEqual([
			{ rowid: recent, channel_id: "", content: "Stardew", seen_count: 1 },
		]);
		expect(db.prepare("SELECT channel_id FROM memories WHERE scope = 'group';").all()).toEqual([{ channel_id: "c1" }]);
		expect(db.prepare("SELECT memory_id FROM memory_versions ORDER BY rowid;").all()).toEqual([
			{ memory_id: recent },
			{ memory_id: recent },
		]);
		expect(db.prepare("SELECT channel_id, key, title FROM episodes;").all()).toEqual([
			{ channel_id: "", key: "saga", title: "A saga" },
		]);
		db.close();
	});
});

describe("v8 memory-blocks", () => {
	it("zera a memoria antiga e poe o cursor no fim do historico de cada canal", () => {
		const db = new DatabaseSync(":memory:");
		migrate(db, 7);
		db.prepare("INSERT INTO memories (key, kind, scope, person_id, channel_id, content) VALUES ('a','fact','group','','c1','x');").run();
		db.prepare("INSERT INTO episodes (channel_id, key, title, summary) VALUES ('c1','e','t','s');").run();
		const msg = db.prepare("INSERT INTO messages (channel_id, author_id, message_id, body) VALUES (?,?,?,?);");
		msg.run("c1", "u1", "m1", "oi");
		msg.run("c2", "u1", "m2", "oi");
		msg.run("c1", "u1", "m3", "oi");
		db.prepare("INSERT INTO memory_cursors (channel_id, last_rowid) VALUES ('c1', 1);").run();
		migrate(db, 8);
		const names = (db.prepare("SELECT name FROM sqlite_master;").all() as { name: string }[]).map((r) => r.name);
		for (const gone of ["memories", "memories_fts", "memory_versions", "episodes", "episodes_fts"]) {
			expect(names, gone).not.toContain(gone);
		}
		expect(db.prepare("SELECT channel_id, last_rowid FROM memory_cursors ORDER BY channel_id;").all()).toEqual([
			{ channel_id: "c1", last_rowid: 3 },
			{ channel_id: "c2", last_rowid: 2 },
		]);
		expect(db.prepare("SELECT COUNT(*) AS n FROM memory_blocks;").get()).toEqual({ n: 0 });
		db.close();
	});
});

describe("v9 drop-memory-cursors", () => {
	it("apaga a tabela do cursor da revisao, que saiu do bot, sem mexer nos blocos", () => {
		const db = new DatabaseSync(":memory:");
		migrate(db, 8);
		db.prepare("INSERT INTO memory_blocks (scope, owner_id, entries) VALUES ('group', 'c1', '[\"sextou\"]');").run();
		db.prepare("INSERT INTO memory_cursors (channel_id, last_rowid) VALUES ('c1', 5);").run();
		migrate(db);
		const names = (db.prepare("SELECT name FROM sqlite_master;").all() as { name: string }[]).map((r) => r.name);
		expect(names).not.toContain("memory_cursors");
		expect(db.prepare("SELECT entries FROM memory_blocks WHERE owner_id = 'c1';").get()).toEqual({ entries: '["sextou"]' });
		db.close();
	});
});
