/** /recomendar: le a biblioteca da Steam do perfil e um sub-agente indica o que jogar; erro vira texto. */

import { libraryBrief, parseSteamProfile, RECOMMEND_INSTRUCTIONS } from "@/domain/steam.ts";
import type { GameLibrary } from "./ports/game-library.ts";
import type { Logger } from "./ports/logger.ts";
import type { SubAgents } from "./ports/sub-agents.ts";

export interface RecommendGamesDeps {
	/** undefined: sem STEAM_API_KEY. */
	library: GameLibrary | undefined;
	agents: SubAgents;
	logger: Logger;
	/** Voz do bot no canal: personalidade + soul + memoria do grupo. */
	instructionsFor: (channelId: string) => Promise<string>;
}

export interface RecommendRequest {
	channelId: string;
	authorName: string;
	profileUrl: string;
}

export class RecommendGames {
	private readonly deps: RecommendGamesDeps;

	constructor(deps: RecommendGamesDeps) {
		this.deps = deps;
	}

	async run(request: RecommendRequest): Promise<string> {
		const { library, agents, logger, instructionsFor } = this.deps;
		const profile = parseSteamProfile(request.profileUrl);
		if (!profile) return "erro: manda o link do perfil da Steam, ex.: https://steamcommunity.com/id/seunome";
		if (!library) return "erro: Steam não configurada (STEAM_API_KEY)";
		try {
			const found = await library.owned(profile);
			if (found.kind === "not_found") return "erro: não achei esse perfil na Steam";
			if (found.kind === "private") {
				return "erro: a biblioteca desse perfil está privada. Na Steam: Editar perfil > Privacidade > Detalhes dos jogos > Público.";
			}
			if (found.games.length === 0) return "erro: esse perfil não tem jogos na biblioteca";
			const who = profile.kind === "vanity" ? profile.name : profile.steamId;
			const answer = await agents.run({
				instructions: [await instructionsFor(request.channelId), RECOMMEND_INSTRUCTIONS].filter(Boolean).join("\n\n"),
				text: `${request.authorName} pediu recomendação de jogos para o perfil ${who}.\n\n${libraryBrief(found.games)}`,
				tools: false,
				conversationId: request.channelId,
			});
			if (!answer.trim()) throw new Error("o modelo não respondeu");
			return answer.trim();
		} catch (err) {
			const message = err instanceof Error ? err.message : String(err);
			logger.error(`recommend_failed canal=${request.channelId} erro=${message.slice(0, 500)}`);
			return `erro ao recomendar: ${message}`;
		}
	}
}
