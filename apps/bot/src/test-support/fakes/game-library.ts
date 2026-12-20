import type { GameLibrary, LibraryLookup } from "@/application/ports/game-library.ts";
import type { OwnedGame, SteamProfileRef } from "@/domain/steam.ts";

/** Steam do teste: perfil (nome ou SteamID) sem entrada nao existe; em `hidden` e privado; `failing` lanca. */
export class FakeGameLibrary implements GameLibrary {
	readonly libraries = new Map<string, OwnedGame[]>();
	readonly hidden = new Set<string>();
	readonly requested: SteamProfileRef[] = [];
	failing = "";

	async owned(profile: SteamProfileRef): Promise<LibraryLookup> {
		this.requested.push(profile);
		if (this.failing) throw new Error(this.failing);
		const key = profile.kind === "vanity" ? profile.name : profile.steamId;
		const games = this.libraries.get(key);
		if (!games) return { kind: "not_found" };
		return this.hidden.has(key) ? { kind: "private" } : { kind: "ok", games };
	}
}
