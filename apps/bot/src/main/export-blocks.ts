/**
 * Migracao unica dos blocos de memoria para o servico (`bun scripts/export-blocks.ts`).
 * Le BRAIN_URL e BRAIN_API_KEY do ambiente; o banco so e lido, os blocos ficam como estao.
 */

import { BrainClient } from "@/adapters/out/brain/brain-client.ts";
import { SqliteConfigStore } from "@/adapters/out/sqlite/config-store.ts";
import { openDatabase } from "@/adapters/out/sqlite/db.ts";
import { SqliteMemoryStore } from "@/adapters/out/sqlite/memory-store.ts";
import { ExportBlocks } from "@/application/export-blocks.ts";
import type { LegacyImportReport } from "@/application/ports/legacy-fact-import.ts";
import type { Env } from "./compose.ts";

export interface ExportBlocksOptions {
	dbPath: string;
	env: Env;
	/** Troca o fetch (teste, sem rede). */
	http?: typeof fetch;
}

export async function exportBlocks(opts: ExportBlocksOptions): Promise<LegacyImportReport> {
	const baseUrl = opts.env["BRAIN_URL"];
	const apiKey = opts.env["BRAIN_API_KEY"];
	if (!baseUrl) throw new Error("BRAIN_URL não definido: sem o serviço de memória não há para onde exportar");
	if (!apiKey) throw new Error("BRAIN_API_KEY não definido");
	const db = openDatabase(opts.dbPath);
	const config = new SqliteConfigStore(db);
	try {
		const importer = new BrainClient({ baseUrl, apiKey, ...(opts.http ? { http: opts.http } : {}) });
		const exporter = new ExportBlocks({
			memories: new SqliteMemoryStore(db),
			importer,
			channelIds: () => config.all().discord.channel_ids,
		});
		return await exporter.run();
	} finally {
		config.dispose();
		db.close();
	}
}
