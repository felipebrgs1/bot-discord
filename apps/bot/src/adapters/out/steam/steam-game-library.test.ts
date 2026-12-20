import { describe, expect, it } from "bun:test";
import { SteamGameLibrary } from "./steam-game-library.ts";

/** Respostas da Steam Web API por trecho de URL; URL sem rota responde 404. */
function fakeHttp(routes: [string, { status?: number; body: unknown }][]) {
	const urls: string[] = [];
	const http = (async (url: string) => {
		urls.push(url);
		const route = routes.find(([part]) => url.includes(part))?.[1];
		return new Response(JSON.stringify(route?.body ?? {}), { status: route ? (route.status ?? 200) : 404 });
	}) as unknown as typeof fetch;
	return { http, urls };
}

const OWNED = {
	response: {
		game_count: 2,
		games: [
			{ appid: 427520, name: "Factorio", playtime_forever: 6000, playtime_2weeks: 120, img_icon_url: "x" },
			{ appid: 504230, name: "Celeste", playtime_forever: 0 },
		],
	},
};

const ID = "76561198086288456";

describe("SteamGameLibrary", () => {
	it("perfil por SteamID: pede os jogos com nome e tempo e traduz", async () => {
		const { http, urls } = fakeHttp([["GetOwnedGames", { body: OWNED }]]);
		const found = await new SteamGameLibrary({ apiKey: "k1", http }).owned({ kind: "id", steamId: ID });
		expect(urls).toEqual([
			`https://api.steampowered.com/IPlayerService/GetOwnedGames/v1/?key=k1&steamid=${ID}&include_appinfo=1&include_played_free_games=1`,
		]);
		expect(found).toEqual({
			kind: "ok",
			games: [
				{ name: "Factorio", minutes: 6000, recentMinutes: 120 },
				{ name: "Celeste", minutes: 0, recentMinutes: 0 },
			],
		});
	});

	it("perfil por nome personalizado: resolve o SteamID antes", async () => {
		const { http, urls } = fakeHttp([
			["ResolveVanityURL", { body: { response: { steamid: ID, success: 1 } } }],
			["GetOwnedGames", { body: OWNED }],
		]);
		const found = await new SteamGameLibrary({ apiKey: "k1", http }).owned({ kind: "vanity", name: "felipebrgs1" });
		expect(urls[0]).toBe("https://api.steampowered.com/ISteamUser/ResolveVanityURL/v1/?key=k1&vanityurl=felipebrgs1");
		expect(urls[1]).toContain(`steamid=${ID}`);
		expect(found.kind).toBe("ok");
	});

	it("nome que a Steam nao conhece: perfil nao encontrado, sem pedir os jogos", async () => {
		const { http, urls } = fakeHttp([["ResolveVanityURL", { body: { response: { success: 42, message: "No match" } } }]]);
		expect(await new SteamGameLibrary({ apiKey: "k1", http }).owned({ kind: "vanity", name: "ninguem" })).toEqual({ kind: "not_found" });
		expect(urls).toHaveLength(1);
	});

	it("resposta sem lista de jogos: biblioteca privada", async () => {
		const { http } = fakeHttp([["GetOwnedGames", { body: { response: {} } }]]);
		expect(await new SteamGameLibrary({ apiKey: "k1", http }).owned({ kind: "id", steamId: ID })).toEqual({ kind: "private" });
	});

	it("conta publica sem jogos: lista vazia", async () => {
		const { http } = fakeHttp([["GetOwnedGames", { body: { response: { game_count: 0 } } }]]);
		expect(await new SteamGameLibrary({ apiKey: "k1", http }).owned({ kind: "id", steamId: ID })).toEqual({ kind: "ok", games: [] });
	});

	it("HTTP fora de 2xx lanca so com o status, sem vazar a chave", async () => {
		const { http } = fakeHttp([["GetOwnedGames", { status: 403, body: {} }]]);
		await expect(new SteamGameLibrary({ apiKey: "segredo", http }).owned({ kind: "id", steamId: ID })).rejects.toThrow(/^Steam HTTP 403$/);
	});
});
