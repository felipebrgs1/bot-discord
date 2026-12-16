import { describe, expect, it } from "bun:test";
import { FakeLogger } from "@/test-support/fakes/logger.ts";
import { FakeMemberKnowledge } from "@/test-support/fakes/member-knowledge.ts";
import { AboutMember } from "./about-member.ts";

describe("AboutMember", () => {
	it("devolve os fatos do membro agrupados por tipo, com data e origem", async () => {
		const knowledge = new FakeMemberKnowledge();
		knowledge.result = [
			{
				kind: "opiniao",
				statement: "Bruno acha Elden Ring difícil demais e largou no segundo chefe.",
				source: "self",
				observedAt: "2026-11-03T22:14:00Z",
			},
			{
				kind: "gosto",
				statement: "Bruno adora café sem açúcar.",
				source: "other",
				observedAt: "2026-10-12T15:00:00Z",
			},
			{
				kind: "opiniao",
				statement: "Bruno prefere jogos coop.",
				source: "self",
				observedAt: "2026-11-01T10:00:00Z",
			},
		];
		const useCase = new AboutMember(knowledge);
		const text = await useCase.lookup({ channelId: "c1", person: "Bruno", query: "Elden Ring" });
		expect(knowledge.queries).toEqual([{ channelId: "c1", member: "Bruno", query: "Elden Ring", limit: 8 }]);
		expect(text).toBe(
			[
				"opinião:",
				"- Bruno acha Elden Ring difícil demais e largou no segundo chefe. (2026-11-03)",
				"- Bruno prefere jogos coop. (2026-11-01)",
				"gosto:",
				"- Bruno adora café sem açúcar. (2026-10-12, segundo outro membro)",
			].join("\n"),
		);
	});

	it("avisa quando nao ha fatos sobre a pessoa", async () => {
		const useCase = new AboutMember(new FakeMemberKnowledge());
		expect(await useCase.lookup({ channelId: "c1", person: "Bruno" })).toBe("(nada registrado sobre Bruno)");
	});

	it("person vazio devolve erro sem consultar o servico", async () => {
		const knowledge = new FakeMemberKnowledge();
		const useCase = new AboutMember(knowledge);
		expect(await useCase.lookup({ channelId: "c1", person: "   " })).toBe("erro: informe o nome ou id da pessoa");
		expect(knowledge.queries).toEqual([]);
	});

	it("erro no servico vira texto para o modelo e entra no log", async () => {
		const knowledge = new FakeMemberKnowledge();
		knowledge.failure = new Error("memória HTTP 503");
		const logger = new FakeLogger();
		const useCase = new AboutMember(knowledge, logger);
		expect(await useCase.lookup({ channelId: "c1", person: "Bruno" })).toBe(
			"erro ao consultar fatos: memória HTTP 503",
		);
		expect(logger.lines.some((line) => line.startsWith("warn ") && line.includes("memória HTTP 503"))).toBe(true);
	});
});
