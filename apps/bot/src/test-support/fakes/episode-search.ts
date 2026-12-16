import type { EpisodeHit, EpisodeQuery, EpisodeSearch } from "@/application/ports/episode-search.ts";

/** Devolve `hits` e registra as consultas; `failure` simula o servico fora do ar. */
export class FakeEpisodeSearch implements EpisodeSearch {
	readonly queries: EpisodeQuery[] = [];
	hits: EpisodeHit[] = [];
	failure: Error | undefined;

	async search(query: EpisodeQuery): Promise<EpisodeHit[]> {
		this.queries.push(query);
		if (this.failure) throw this.failure;
		return this.hits.slice(0, query.limit);
	}
}
