/**
 * O que o agente consulta sozinho: historico do canal (texto p/ o modelo).
 *
 * Com o servico de memoria ligado, pergunta com texto busca trechos de conversa
 * por significado ("raiva no jogo de tiro" acha "ficou puto no Valorant"). Sem
 * o servico, sem resultado ou com ele fora do ar, vale a busca por palavra.
 */

import type { EpisodeHit, EpisodeSearch } from "./ports/episode-search.ts";
import type { HistorySearch } from "./ports/history-search.ts";
import type { Logger } from "./ports/logger.ts";

export interface HistoryRequest {
	channelId: string;
	query?: string;
	days?: number;
	authorId?: string;
	limit?: number;
}

/** Teto de cada trecho de conversa no resultado da tool. */
const EPISODE_MAX_CHARS = 1200;

const clamp = (value: number | undefined, fallback: number, max: number) => Math.min(Math.max(value ?? fallback, 1), max);

const errorText = (err: unknown) => (err instanceof Error ? err.message : String(err));

/** "2026-09-18 22:10" de um ISO. */
const minute = (iso: string) => iso.slice(0, 16).replace("T", " ");

function episodeText(hit: EpisodeHit): string {
	const start = minute(hit.startedAt);
	const end = minute(hit.endedAt);
	const period = start === end ? start : `${start} a ${end.slice(0, 10) === start.slice(0, 10) ? end.slice(11) : end}`;
	const transcript = hit.transcript.length > EPISODE_MAX_CHARS ? `${hit.transcript.slice(0, EPISODE_MAX_CHARS)}…` : hit.transcript;
	const lines = transcript.split("\n").map((line) => `   │ ${line}`);
	return [`• conversa de ${period}:`, ...lines].join("\n");
}

export class Recall {
	private readonly history: HistorySearch;
	private readonly episodes: EpisodeSearch | undefined;
	private readonly logger: Logger | undefined;

	constructor(history: HistorySearch, episodes?: EpisodeSearch, logger?: Logger) {
		this.history = history;
		this.episodes = episodes;
		this.logger = logger;
	}

	async searchHistory(request: HistoryRequest): Promise<string> {
		const text = request.query?.trim();
		const limit = clamp(request.limit, 5, 10);
		const episodes = text ? await this.searchEpisodes({ ...request, text, limit }) : [];
		if (episodes.length > 0) return episodes.map(episodeText).join("\n\n");
		const hits = this.history.search({ channelId: request.channelId, text, days: request.days, authorId: request.authorId, limit });
		if (hits.length === 0) return "(nada encontrado no histórico)";
		return hits
			.map((h) => {
				const context = h.context.map((c) => `   │ ${c.authorName}: ${c.body.slice(0, 200)}`).join("\n");
				return `• ${h.authorName} (${minute(h.createdAt)}): ${h.body.slice(0, 500)}${context ? `\n${context}` : ""}`;
			})
			.join("\n\n");
	}

	/** Trechos do servico de memoria; vazio se ele nao esta ligado ou falhou. */
	private async searchEpisodes(request: HistoryRequest & { text: string; limit: number }): Promise<EpisodeHit[]> {
		if (!this.episodes) return [];
		try {
			return await this.episodes.search({
				channelId: request.channelId,
				text: request.text,
				days: request.days,
				authorId: request.authorId,
				limit: request.limit,
			});
		} catch (err) {
			this.logger?.warn(`busca na memória falhou canal=${request.channelId}: ${errorText(err)}`);
			return [];
		}
	}
}
