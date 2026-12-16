import type { LegacyFact, LegacyFactImport, LegacyImportReport } from "@/application/ports/legacy-fact-import.ts";

/** Guarda os fatos como o servico: o mesmo fato (canal, dono, tipo, texto) nao entra duas vezes. */
export class FakeLegacyFactImport implements LegacyFactImport {
	readonly facts: LegacyFact[] = [];
	readonly batches: number[] = [];
	failure: Error | undefined;

	async importLegacy(facts: readonly LegacyFact[]): Promise<LegacyImportReport> {
		if (this.failure) throw this.failure;
		this.batches.push(facts.length);
		let imported = 0;
		for (const fact of facts) {
			const known = this.facts.some(
				(f) => f.channelId === fact.channelId && f.subjectId === fact.subjectId && f.kind === fact.kind && f.statement === fact.statement,
			);
			if (known) continue;
			this.facts.push(fact);
			imported += 1;
		}
		return { imported, skipped: facts.length - imported };
	}
}
