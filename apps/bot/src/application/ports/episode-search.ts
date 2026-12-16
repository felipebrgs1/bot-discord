export interface EpisodeQuery {
	channelId: string;
	/** A pergunta, em linguagem natural. */
	text: string;
	/** So dos ultimos N dias. */
	days?: number;
	/** So trechos em que esta pessoa falou (id do Discord). */
	authorId?: string;
	limit: number;
}

/** Um trecho continuo de conversa do canal. */
export interface EpisodeHit {
	/** ISO. */
	startedAt: string;
	endedAt: string;
	/** Uma linha por mensagem: "Autor: texto". */
	transcript: string;
}

/** "Lembra quando...": trechos de conversa proximos da pergunta por significado, mais relevantes primeiro. */
export interface EpisodeSearch {
	search(query: EpisodeQuery): Promise<EpisodeHit[]>;
}
