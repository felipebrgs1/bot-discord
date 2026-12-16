import { describe, expect, it } from "bun:test";
import { FakeEpisodeSearch } from "@/test-support/fakes/episode-search.ts";
import { FakeLogger } from "@/test-support/fakes/logger.ts";
import { FakeMessageStore } from "@/test-support/fakes/message-store.ts";
import { Recall } from "./recall.ts";

function setup() {
	const messages = new FakeMessageStore();
	return { messages, recall: new Recall(messages) };
}

/** Com o servico de memoria ligado; o SQLite tem uma mensagem que casa por palavra. */
function setupWithMemory() {
	const messages = new FakeMessageStore();
	messages.append({ channelId: "c1", authorId: "u2", authorName: "bruno", messageId: "m1", body: "valorant hoje?", createdAt: "2026-09-20T10:00:00.000Z" });
	const episodes = new FakeEpisodeSearch();
	const logger = new FakeLogger();
	return { messages, episodes, logger, recall: new Recall(messages, episodes, logger) };
}

describe("Recall.searchHistory", () => {
	it("trecho com autor, data curta e contexto indentado", async () => {
		const { messages, recall } = setup();
		messages.append({ channelId: "c1", authorId: "u1", authorName: "ana", messageId: "m1", body: "Terraria hoje?", createdAt: "2026-09-20T10:00:00.000Z" });
		messages.append({ channelId: "c1", authorId: "u2", authorName: "bob", messageId: "m2", body: "bora", createdAt: "2026-09-20T10:01:00.000Z" });
		expect(await recall.searchHistory({ channelId: "c1", query: "Terraria" })).toBe(
			"• ana (2026-09-20 10:00): Terraria hoje?\n   │ bob: bora",
		);
	});

	it("limite fica entre 1 e 10 (padrao 5)", async () => {
		const { messages, recall } = setup();
		for (let i = 0; i < 12; i++) {
			messages.append({ channelId: "c1", authorId: "u1", authorName: "ana", messageId: `m${i}`, body: `msg ${i}` });
		}
		const count = async (limit?: number) => ((await recall.searchHistory({ channelId: "c1", limit })).match(/^• /gm) ?? []).length;
		expect(await count()).toBe(5);
		expect(await count(50)).toBe(10);
		expect(await count(0)).toBe(1);
	});

	it("nada encontrado avisa", async () => {
		expect(await setup().recall.searchHistory({ channelId: "c1", query: "zzz" })).toBe("(nada encontrado no histórico)");
	});
});

describe("Recall.searchHistory com o servico de memoria", () => {
	it("pergunta com texto traz os trechos de conversa achados por significado, com o periodo", async () => {
		const { episodes, recall } = setupWithMemory();
		episodes.hits = [
			{ startedAt: "2026-09-18T22:10:00Z", endedAt: "2026-09-18T22:31:00Z", transcript: "Bruno: ficou puto no Valorant\nAna: kkkk normal" },
			{ startedAt: "2026-08-02T01:00:00Z", endedAt: "2026-08-02T01:00:00Z", transcript: "Bruno: desinstalei" },
		];
		expect(await recall.searchHistory({ channelId: "c1", query: "raiva no jogo de tiro" })).toBe(
			[
				"• conversa de 2026-09-18 22:10 a 22:31:",
				"   │ Bruno: ficou puto no Valorant",
				"   │ Ana: kkkk normal",
				"",
				"• conversa de 2026-08-02 01:00:",
				"   │ Bruno: desinstalei",
			].join("\n"),
		);
	});

	it("canal, autor, periodo e limite chegam ao servico", async () => {
		const { episodes, recall } = setupWithMemory();
		await recall.searchHistory({ channelId: "c1", query: " valorant ", days: 30, authorId: "u2", limit: 50 });
		expect(episodes.queries).toEqual([{ channelId: "c1", text: "valorant", days: 30, authorId: "u2", limit: 10 }]);
	});

	it("trecho longo e cortado para nao estourar o resultado da tool", async () => {
		const { episodes, recall } = setupWithMemory();
		episodes.hits = [{ startedAt: "2026-09-18T22:10:00Z", endedAt: "2026-09-18T22:11:00Z", transcript: `Bruno: ${"a".repeat(3000)}` }];
		const text = await recall.searchHistory({ channelId: "c1", query: "x" });
		expect(text).toContain("a".repeat(1000));
		expect(text.length).toBeLessThan(1400);
		expect(text).toEndWith("…");
	});

	it("servico sem resultado cai na busca por palavra do historico", async () => {
		const { recall } = setupWithMemory();
		expect(await recall.searchHistory({ channelId: "c1", query: "valorant" })).toBe("• bruno (2026-09-20 10:00): valorant hoje?");
	});

	it("servico fora do ar cai na busca por palavra e avisa no log", async () => {
		const { episodes, logger, recall } = setupWithMemory();
		episodes.failure = new Error("memória HTTP 503");
		expect(await recall.searchHistory({ channelId: "c1", query: "valorant" })).toBe("• bruno (2026-09-20 10:00): valorant hoje?");
		expect(logger.lines).toEqual(["warn busca na memória falhou canal=c1: memória HTTP 503"]);
	});

	it("sem texto (so as mais recentes) nao consulta o servico", async () => {
		const { episodes, recall } = setupWithMemory();
		expect(await recall.searchHistory({ channelId: "c1", days: 7 })).toContain("valorant hoje?");
		expect(episodes.queries).toEqual([]);
	});
});
