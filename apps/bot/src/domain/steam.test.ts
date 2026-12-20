import { describe, expect, it } from "bun:test";
import { libraryBrief, parseSteamProfile } from "./steam.ts";

describe("parseSteamProfile", () => {
	it("le o nome personalizado do link /id/", () => {
		expect(parseSteamProfile("https://steamcommunity.com/id/felipebrgs1/")).toEqual({ kind: "vanity", name: "felipebrgs1" });
	});

	it("le o SteamID de 17 digitos do link /profiles/", () => {
		expect(parseSteamProfile(" https://steamcommunity.com/profiles/76561198086288456/games?tab=all ")).toEqual({
			kind: "id",
			steamId: "76561198086288456",
		});
	});

	it("aceita sem esquema, com www e com caminho depois do nome", () => {
		expect(parseSteamProfile("www.steamcommunity.com/id/Ana_1-x/games/?tab=all")).toEqual({ kind: "vanity", name: "Ana_1-x" });
	});

	it("recusa o que nao e perfil da Steam", () => {
		expect(parseSteamProfile("https://store.steampowered.com/app/730/")).toBeNull();
		expect(parseSteamProfile("https://steamcommunity.com.evil.test/id/ana")).toBeNull();
		expect(parseSteamProfile("https://steamcommunity.com/profiles/123")).toBeNull();
		expect(parseSteamProfile("felipebrgs1")).toBeNull();
		expect(parseSteamProfile("")).toBeNull();
	});
});

describe("libraryBrief", () => {
	const games = [
		{ name: "Hades", minutes: 90, recentMinutes: 0 },
		{ name: "Counter-Strike 2", minutes: 60_000, recentMinutes: 300 },
		{ name: "Celeste", minutes: 0, recentMinutes: 0 },
		{ name: "Factorio", minutes: 6030, recentMinutes: 45 },
	];

	it("lista os mais jogados por horas, os recentes e o resto da biblioteca", () => {
		expect(libraryBrief(games)).toBe(
			[
				"Biblioteca da Steam: 4 jogos.",
				"",
				"Mais jogados:",
				"- Counter-Strike 2: 1000 h",
				"- Factorio: 100,5 h",
				"- Hades: 1,5 h",
				"",
				"Jogados nas últimas 2 semanas:",
				"- Counter-Strike 2: 5 h",
				"- Factorio: 0,8 h",
				"",
				"Na biblioteca e nunca jogados:",
				"Celeste",
			].join("\n"),
		);
	});

	it("tempo jogado abaixo de 6 minutos aparece como 0,1 h, nunca 0 h", () => {
		expect(libraryBrief([{ name: "iRacing", minutes: 2, recentMinutes: 2 }])).toContain("- iRacing: 0,1 h");
	});

	it("corta os mais jogados no teto e manda o excedente, com os nunca jogados, so pelo nome", () => {
		const brief = libraryBrief(games, { top: 2, rest: 1 });
		expect(brief).toContain("Mais jogados:\n- Counter-Strike 2: 1000 h\n- Factorio: 100,5 h\n\n");
		expect(brief).toContain("Também na biblioteca (pouco jogados):\nHades");
		expect(brief).toContain("Na biblioteca e nunca jogados:\nCeleste");
	});

	it("limita os nomes soltos e diz quantos ficaram de fora", () => {
		const many = Array.from({ length: 5 }, (_, i) => ({ name: `Jogo ${i}`, minutes: 0, recentMinutes: 0 }));
		expect(libraryBrief(many, { top: 2, rest: 3 })).toBe(
			["Biblioteca da Steam: 5 jogos.", "", "Na biblioteca e nunca jogados:", "Jogo 0; Jogo 1; Jogo 2 (e mais 2)"].join("\n"),
		);
	});
});
