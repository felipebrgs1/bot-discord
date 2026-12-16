import type { LegacyFact, LegacyFactImport, LegacyImportReport } from "./ports/legacy-fact-import.ts";
import type { MemoryAdmin } from "./ports/memory-admin.ts";

/** Teto de fatos por pedido ao servico e menor que o dele (500). */
const BATCH_SIZE = 200;

export interface ExportBlocksDeps {
	memories: MemoryAdmin;
	importer: LegacyFactImport;
	/** Canais onde o bot atua: o bloco de pessoa e global, o fato no servico e por canal. */
	channelIds: () => readonly string[];
}

/**
 * Migra os blocos de memoria para o servico como fatos `legacy`: entrada do bloco do
 * grupo vira fato do grupo (`group:<canal>`); entrada de pessoa vira fato dela em cada
 * canal configurado. Os blocos ficam como estao e repetir o comando nao duplica.
 */
export class ExportBlocks {
	private readonly deps: ExportBlocksDeps;

	constructor(deps: ExportBlocksDeps) {
		this.deps = deps;
	}

	async run(): Promise<LegacyImportReport> {
		const channels = this.deps.channelIds();
		const facts: LegacyFact[] = [];
		for (const block of this.deps.memories.blocks()) {
			if (block.scope === "group") {
				for (const statement of block.entries) {
					facts.push({ channelId: block.ownerId, subjectId: `group:${block.ownerId}`, kind: "combinado", statement });
				}
				continue;
			}
			for (const channelId of channels) {
				for (const statement of block.entries) facts.push({ channelId, subjectId: block.ownerId, kind: "fato", statement });
			}
		}
		const total: LegacyImportReport = { imported: 0, skipped: 0 };
		for (let i = 0; i < facts.length; i += BATCH_SIZE) {
			const report = await this.deps.importer.importLegacy(facts.slice(i, i + BATCH_SIZE));
			total.imported += report.imported;
			total.skipped += report.skipped;
		}
		return total;
	}
}
