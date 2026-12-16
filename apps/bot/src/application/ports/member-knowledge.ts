export type MemberFactKind = "gosto" | "opiniao" | "fato" | "habito" | "relacao" | "bordao";

/** `legacy`: entrada importada dos blocos de memoria antigos do bot. */
export type MemberFactSource = "self" | "other" | "legacy";

export interface MemberFactQuery {
	channelId: string;
	/** Nome ou id do Discord da pessoa. */
	member: string;
	/** Opcional: assunto para busca por significado. */
	query?: string;
	limit: number;
}

export interface MemberFact {
	kind: MemberFactKind;
	statement: string;
	source: MemberFactSource;
	/** ISO. */
	observedAt: string;
}

/** Fatos duraveis de um membro do canal, servidos pelo servico de memoria. */
export interface MemberKnowledge {
	facts(query: MemberFactQuery): Promise<MemberFact[]>;
}
