import { describe, expect, it } from "bun:test";
import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { SqliteConfigStore } from "@/adapters/out/sqlite/config-store.ts";
import { openDatabase } from "@/adapters/out/sqlite/db.ts";
import { SqliteMemoryStore } from "@/adapters/out/sqlite/memory-store.ts";
import { exportBlocks } from "./export-blocks.ts";

/** Banco em arquivo temporario com um bloco de grupo, um de pessoa e dois canais configurados. */
function seededDb(): string {
	const dbPath = join(mkdtempSync(join(tmpdir(), "bot-export-")), "bot.db");
	const db = openDatabase(dbPath);
	const memories = new SqliteMemoryStore(db);
	memories.write({ scope: "group", ownerId: "c1" }, ["sextou é sagrado"], "seed");
	memories.write({ scope: "user", ownerId: "u1" }, ["ama Terraria"], "seed");
	const config = new SqliteConfigStore(db);
	config.set("discord", { guild_id: "", channel_ids: ["c1", "c2"], admin_ids: [] });
	config.dispose();
	db.close();
	return dbPath;
}

function fakeBrain() {
	const received: { auth: string | undefined; facts: unknown[] }[] = [];
	const http = (async (_url: string | URL | Request, init?: RequestInit) => {
		const body = JSON.parse(String(init?.body)) as { facts: unknown[] };
		received.push({ auth: (init?.headers as Record<string, string>)["Authorization"], facts: body.facts });
		return new Response(JSON.stringify({ imported: body.facts.length, skipped: 0 }));
	}) as unknown as typeof fetch;
	return { http, received };
}

describe("exportBlocks", () => {
	it("le os blocos do banco e manda ao servico como fatos legados, com a chave", async () => {
		const brain = fakeBrain();
		const report = await exportBlocks({ dbPath: seededDb(), env: { BRAIN_URL: "http://brain.test", BRAIN_API_KEY: "segredo" }, http: brain.http });
		expect(report).toEqual({ imported: 3, skipped: 0 });
		expect(brain.received).toEqual([
			{
				auth: "Bearer segredo",
				facts: [
					{ channel_id: "c1", subject_id: "group:c1", kind: "combinado", statement: "sextou é sagrado" },
					{ channel_id: "c1", subject_id: "u1", kind: "fato", statement: "ama Terraria" },
					{ channel_id: "c2", subject_id: "u1", kind: "fato", statement: "ama Terraria" },
				],
			},
		]);
	});

	it("sem BRAIN_URL ou BRAIN_API_KEY nao faz nada", async () => {
		const brain = fakeBrain();
		const dbPath = seededDb();
		await expect(exportBlocks({ dbPath, env: {}, http: brain.http })).rejects.toThrow("BRAIN_URL");
		await expect(exportBlocks({ dbPath, env: { BRAIN_URL: "http://brain.test" }, http: brain.http })).rejects.toThrow("BRAIN_API_KEY");
		expect(brain.received).toEqual([]);
	});
});
