import { describe, expect, it } from "bun:test";
import { RECOMMEND_INSTRUCTIONS } from "@/domain/steam.ts";
import { FakeGameLibrary } from "@/test-support/fakes/game-library.ts";
import { FakeLogger } from "@/test-support/fakes/logger.ts";
import { FakeSubAgents } from "@/test-support/fakes/sub-agents.ts";
import { RecommendGames } from "./recommend-games.ts";

const URL = "https://steamcommunity.com/id/felipebrgs1/";
const request = { channelId: "c1", authorName: "ana", profileUrl: URL };

function setup(opts: { withoutLibrary?: boolean } = {}) {
	const library = new FakeGameLibrary();
	library.libraries.set("felipebrgs1", [
		{ name: "Factorio", minutes: 6000, recentMinutes: 120 },
		{ name: "Celeste", minutes: 0, recentMinutes: 0 },
	]);
	const agents = new FakeSubAgents();
	agents.answer = async () => "  joga Satisfactory  ";
	const logger = new FakeLogger();
	const recommend = new RecommendGames({
		library: opts.withoutLibrary ? undefined : library,
		agents,
		logger,
		instructionsFor: async (channelId) => `voz do bot no ${channelId}`,
	});
	return { library, agents, logger, recommend };
}

describe("RecommendGames", () => {
	it("le a biblioteca do perfil e pede a recomendacao ao sub-agente, sem tools, na voz do bot", async () => {
		const { library, agents, recommend } = setup();
		expect(await recommend.run(request)).toBe("joga Satisfactory");
		expect(library.requested).toEqual([{ kind: "vanity", name: "felipebrgs1" }]);
		expect(agents.tasks).toHaveLength(1);
		const task = agents.tasks[0];
		expect(task).toMatchObject({ instructions: `voz do bot no c1\n\n${RECOMMEND_INSTRUCTIONS}`, tools: false, conversationId: "c1" });
		expect(task?.text).toStartWith("ana pediu recomendação de jogos para o perfil felipebrgs1.\n\nBiblioteca da Steam: 2 jogos.");
		expect(task?.text).toContain("- Factorio: 100 h");
	});

	it("link que nao e perfil da Steam responde como usar, sem consultar nada", async () => {
		const { library, agents, recommend } = setup();
		expect(await recommend.run({ ...request, profileUrl: "https://store.steampowered.com/app/730/" })).toBe(
			"erro: manda o link do perfil da Steam, ex.: https://steamcommunity.com/id/seunome",
		);
		expect(library.requested).toEqual([]);
		expect(agents.tasks).toEqual([]);
	});

	it("sem a Steam configurada avisa qual variavel falta", async () => {
		const { recommend } = setup({ withoutLibrary: true });
		expect(await recommend.run(request)).toBe("erro: Steam não configurada (STEAM_API_KEY)");
	});

	it("perfil que nao existe", async () => {
		const { agents, recommend } = setup();
		expect(await recommend.run({ ...request, profileUrl: "https://steamcommunity.com/id/ninguem" })).toBe("erro: não achei esse perfil na Steam");
		expect(agents.tasks).toEqual([]);
	});

	it("biblioteca privada explica o que liberar", async () => {
		const { library, agents, recommend } = setup();
		library.hidden.add("felipebrgs1");
		expect(await recommend.run(request)).toBe(
			"erro: a biblioteca desse perfil está privada. Na Steam: Editar perfil > Privacidade > Detalhes dos jogos > Público.",
		);
		expect(agents.tasks).toEqual([]);
	});

	it("biblioteca vazia nao vai ao modelo", async () => {
		const { library, agents, recommend } = setup();
		library.libraries.set("felipebrgs1", []);
		expect(await recommend.run(request)).toBe("erro: esse perfil não tem jogos na biblioteca");
		expect(agents.tasks).toEqual([]);
	});

	it("falha da Steam ou do sub-agente vira texto e log", async () => {
		const { library, agents, logger, recommend } = setup();
		agents.answer = async () => {
			throw new Error("rate limit");
		};
		expect(await recommend.run(request)).toBe("erro ao recomendar: rate limit");
		library.failing = "Steam HTTP 500";
		expect(await recommend.run(request)).toBe("erro ao recomendar: Steam HTTP 500");
		expect(logger.lines.filter((l) => l.startsWith("error recommend_failed"))).toHaveLength(2);
	});

	it("resposta vazia do sub-agente vira erro", async () => {
		const { agents, recommend } = setup();
		agents.answer = async () => "  ";
		expect(await recommend.run(request)).toBe("erro ao recomendar: o modelo não respondeu");
	});
});
