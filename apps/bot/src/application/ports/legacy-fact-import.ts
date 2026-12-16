export interface LegacyFact {
	channelId: string;
	/** Id da pessoa no Discord ou `group:<channelId>` para o grupo. */
	subjectId: string;
	kind: "fato" | "combinado";
	statement: string;
}

export interface LegacyImportReport {
	imported: number;
	skipped: number;
}

/** Entrada de fatos no servico de memoria como `source: legacy`; repetir o mesmo fato nao duplica. */
export interface LegacyFactImport {
	importLegacy(facts: readonly LegacyFact[]): Promise<LegacyImportReport>;
}
