/**
 * GameLibrary pela Steam Web API (chave em https://steamcommunity.com/dev/apikey).
 * A pagina de jogos do perfil (e o ?xml=1 dela) redireciona para o login; a API e o caminho sem sessao.
 */

import type { GameLibrary, LibraryLookup } from "@/application/ports/game-library.ts";
import type { SteamProfileRef } from "@/domain/steam.ts";

export interface SteamGameLibraryOptions {
	apiKey: string;
	http?: typeof fetch;
	baseUrl?: string;
	timeoutMs?: number;
}

interface VanityResponse {
	response?: { success?: number; steamid?: string };
}

interface OwnedResponse {
	response?: { game_count?: number; games?: { name?: string; playtime_forever?: number; playtime_2weeks?: number }[] };
}

const DEFAULT_BASE = "https://api.steampowered.com";

export class SteamGameLibrary implements GameLibrary {
	private readonly opts: SteamGameLibraryOptions;

	constructor(opts: SteamGameLibraryOptions) {
		this.opts = opts;
	}

	async owned(profile: SteamProfileRef): Promise<LibraryLookup> {
		let steamId: string;
		if (profile.kind === "id") steamId = profile.steamId;
		else {
			const vanity = (await this.get("ISteamUser/ResolveVanityURL/v1", { vanityurl: profile.name })) as VanityResponse;
			if (vanity.response?.success !== 1 || !vanity.response.steamid) return { kind: "not_found" };
			steamId = vanity.response.steamid;
		}
		const owned = (await this.get("IPlayerService/GetOwnedGames/v1", {
			steamid: steamId,
			include_appinfo: "1",
			include_played_free_games: "1",
		})) as OwnedResponse;
		// Detalhes dos jogos privados: a API devolve "response" vazio, sem game_count.
		if (owned.response?.game_count === undefined) return { kind: "private" };
		return {
			kind: "ok",
			games: (owned.response.games ?? []).flatMap((g) =>
				g.name ? [{ name: g.name, minutes: g.playtime_forever ?? 0, recentMinutes: g.playtime_2weeks ?? 0 }] : [],
			),
		};
	}

	private async get(path: string, params: Record<string, string>): Promise<unknown> {
		const http = this.opts.http ?? fetch;
		const base = (this.opts.baseUrl ?? DEFAULT_BASE).replace(/\/+$/, "");
		const query = new URLSearchParams({ key: this.opts.apiKey, ...params });
		const res = await http(`${base}/${path}/?${query}`, { signal: AbortSignal.timeout(this.opts.timeoutMs ?? 15_000) });
		// So o status: a URL leva a chave.
		if (!res.ok) throw new Error(`Steam HTTP ${res.status}`);
		return res.json();
	}
}
