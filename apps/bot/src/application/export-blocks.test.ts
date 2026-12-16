import { describe, expect, it } from "bun:test";
import { FakeLegacyFactImport } from "@/test-support/fakes/legacy-fact-import.ts";
import { FakeMemoryStore } from "@/test-support/fakes/memory-store.ts";
import { ExportBlocks } from "./export-blocks.ts";

function setup(channelIds: string[] = ["c1", "c2"]) {
	const memories = new FakeMemoryStore();
	const importer = new FakeLegacyFactImport();
	return { memories, importer, exporter: new ExportBlocks({ memories, importer, channelIds: () => channelIds }) };
}

describe("ExportBlocks", () => {
	it("cada entrada do bloco do grupo vira fato do grupo daquele canal", async () => {
		const { memories, importer, exporter } = setup();
		memories.write({ scope: "group", ownerId: "c1" }, ["sextou é sagrado", "ninguém chama o Caio de Kaio"], "seed");
		const report = await exporter.run();
		expect(report).toEqual({ imported: 2, skipped: 0 });
		expect(importer.facts).toEqual([
			{ channelId: "c1", subjectId: "group:c1", kind: "combinado", statement: "sextou é sagrado" },
			{ channelId: "c1", subjectId: "group:c1", kind: "combinado", statement: "ninguém chama o Caio de Kaio" },
		]);
	});

	it("entrada de pessoa vira fato da pessoa em cada canal configurado", async () => {
		const { memories, importer, exporter } = setup();
		memories.write({ scope: "user", ownerId: "u1" }, ["ama Terraria"], "seed");
		await exporter.run();
		expect(importer.facts).toEqual([
			{ channelId: "c1", subjectId: "u1", kind: "fato", statement: "ama Terraria" },
			{ channelId: "c2", subjectId: "u1", kind: "fato", statement: "ama Terraria" },
		]);
	});

	it("rodar de novo nao duplica", async () => {
		const { memories, importer, exporter } = setup();
		memories.write({ scope: "group", ownerId: "c1" }, ["sextou é sagrado"], "seed");
		memories.write({ scope: "user", ownerId: "u1" }, ["ama Terraria"], "seed");
		await exporter.run();
		const again = await exporter.run();
		expect(again.imported).toBe(0);
		expect(importer.facts).toHaveLength(3);
	});

	it("manda em lotes para respeitar o teto do servico", async () => {
		const { memories, importer, exporter } = setup([]);
		memories.write({ scope: "group", ownerId: "c1" }, Array.from({ length: 450 }, (_, i) => `entrada ${i}`), "seed");
		await exporter.run();
		expect(importer.batches).toEqual([200, 200, 50]);
	});

	it("sem blocos nao chama o servico", async () => {
		const { importer, exporter } = setup();
		expect(await exporter.run()).toEqual({ imported: 0, skipped: 0 });
		expect(importer.batches).toEqual([]);
	});
});
