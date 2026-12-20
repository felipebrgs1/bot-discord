import type { OwnedGame, SteamProfileRef } from "@/domain/steam.ts";

export type LibraryLookup =
	| { kind: "ok"; games: OwnedGame[] }
	/** Perfil nao existe. */
	| { kind: "not_found" }
	/** Perfil existe, mas os detalhes dos jogos nao sao publicos. */
	| { kind: "private" };

/** Biblioteca de jogos de um perfil (hoje Steam). Lanca em falha de rede ou do servico. */
export interface GameLibrary {
	owned(profile: SteamProfileRef): Promise<LibraryLookup>;
}
