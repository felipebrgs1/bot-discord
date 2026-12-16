#!/usr/bin/env bun
/**
 * Manda cada entrada de memory_blocks ao servico de memoria como fato `source: legacy`
 * (idempotente: rodar de novo nao duplica). Os blocos ficam como estao.
 *
 *   bun scripts/export-blocks.ts
 *
 * Segredos no .env da raiz do repositorio (BRAIN_URL, BRAIN_API_KEY). Banco: BOT_DB ou apps/bot/data/bot.db.
 */

import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { config as loadEnv } from "dotenv";
import { exportBlocks } from "@/main/export-blocks.ts";

const root = join(dirname(fileURLToPath(import.meta.url)), "..");
loadEnv({ path: join(root, "..", "..", ".env") });
const dbPath = process.env["BOT_DB"] ?? join(root, "data", "bot.db");

const report = await exportBlocks({ dbPath, env: process.env });
console.log(`blocos exportados (db=${dbPath}): ${report.imported} novos, ${report.skipped} já existiam`);
