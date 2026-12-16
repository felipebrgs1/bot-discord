import { describe, expect, it } from "bun:test";
import { MEMORY_GUIDANCE, MEMORY_LIMITS } from "@/domain/memory.ts";
import { DECISION_GUIDANCE } from "@/domain/verdict.ts";
import { FakeMemoryStore } from "@/test-support/fakes/memory-store.ts";
import { FakeMessageStore } from "@/test-support/fakes/message-store.ts";
import { FakeSoulStore } from "@/test-support/fakes/soul-store.ts";
import { Persona } from "./persona.ts";

function setup() {
	const souls = new FakeSoulStore();
	const store = new FakeMemoryStore();
	const messages = new FakeMessageStore();
	store.write({ scope: "user", ownerId: "u1" }, ["ama Terraria"], "seed");
	store.write({ scope: "group", ownerId: "c1" }, ["sextou é sagrado"], "seed");
	return { souls, messages, persona: new Persona(souls, store, messages) };
}

describe("Persona.systemPromptFor", () => {
	it("soul do canal, como usar a memoria, como decidir e o bloco do grupo inteiro, sem memoria de pessoa", () => {
		const { souls, persona } = setup();
		souls.ensureSeed("sou o elmatadore");
		expect(persona.systemPromptFor("c1")).toBe(
			["sou o elmatadore", MEMORY_GUIDANCE, DECISION_GUIDANCE, `[memória do grupo] (16/${MEMORY_LIMITS.group})\n- sextou é sagrado`].join("\n\n"),
		);
	});

	it("bloco vazio aparece vazio (o modelo ve o teto e sabe que pode escrever)", () => {
		const { persona } = setup();
		expect(persona.systemPromptFor("c9")).toBe(
			[MEMORY_GUIDANCE, DECISION_GUIDANCE, `[memória do grupo] (0/${MEMORY_LIMITS.group})\n(vazia)`].join("\n\n"),
		);
	});
});

describe("Persona.turn", () => {
	it("contexto: memoria de quem fala e as ultimas mensagens do canal (inclusive as do bot), sem a propria mensagem", () => {
		const { messages, persona } = setup();
		messages.append({ channelId: "c1", authorId: "u2", authorName: "Bruno", messageId: "m0", body: "vou viajar sexta" });
		messages.append({ channelId: "c1", authorId: "bot", authorName: "elmatadore", messageId: "m1", body: "boa viagem", fromBot: true });
		messages.append({ channelId: "c1", authorId: "u2", authorName: "Bruno", messageId: "m2", body: "viu o trailer?" });
		messages.append({ channelId: "c2", authorId: "u3", authorName: "Caio", messageId: "m3", body: "outro canal" });
		messages.append({ channelId: "c1", authorId: "u1", authorName: "Ana", messageId: "m4", body: "@bot e ai?" });
		const parts = persona.turn({ channelId: "c1", authorId: "u1", authorName: "Ana", messageId: "m4", text: "@bot e ai?" });
		expect(parts).toEqual({
			context: [
				`[memória de Ana] (12/${MEMORY_LIMITS.user})`,
				"- ama Terraria",
				"[conversa recente no canal: só contexto, não é pergunta para você]",
				"Bruno: vou viajar sexta",
				"você: boa viagem",
				"Bruno: viu o trailer?",
				"[responda só à mensagem de Ana abaixo]",
			].join("\n"),
			message: "[mensagem de Ana (id u1)]\n@bot e ai?",
		});
	});

	it("conversa recente tem teto de 15 mensagens", () => {
		const { messages, persona } = setup();
		for (let i = 1; i <= 20; i++) {
			messages.append({ channelId: "c1", authorId: "u2", authorName: "Bruno", messageId: `m${i}`, body: `linha ${i}.` });
		}
		const { context } = persona.turn({ channelId: "c1", authorId: "u2", authorName: "Bruno", messageId: "m20", text: "linha 20." });
		expect(context).toContain("Bruno: linha 5.");
		expect(context).toContain("Bruno: linha 19.");
		expect(context).not.toContain("linha 4.");
		expect(context).not.toContain("linha 20.");
	});

	it("memoria vai para quem fala, nao para outra pessoa do canal", () => {
		const { persona } = setup();
		const parts = persona.turn({ channelId: "c1", authorId: "u2", authorName: "Bruno", messageId: "m9", text: "e o meu?" });
		expect(parts).toEqual({ context: "", message: "[mensagem de Bruno (id u2)]\ne o meu?" });
	});

	it("conversa a dois (painel): sem conversa recente, a sessao ja tem tudo", () => {
		const { messages, persona } = setup();
		messages.append({ channelId: "web:s1", authorId: "web", authorName: "você", messageId: "w1", body: "oi" });
		messages.append({ channelId: "web:s1", authorId: "bot", authorName: "bot", messageId: "w2", body: "fala", fromBot: true });
		const parts = persona.turn({ channelId: "web:s1", authorId: "u9", authorName: "painel", messageId: "w3", text: "e ai?", direct: true });
		expect(parts).toEqual({ context: "", message: "[mensagem de painel (id u9)]\ne ai?" });
	});
});

describe("Persona.turnText", () => {
	it("turno num texto so, para sessao de uma pergunta", () => {
		const { persona } = setup();
		expect(persona.turnText({ channelId: "c1", authorId: "u1", authorName: "Ana", messageId: "m1", text: "desenha um gato" })).toBe(
			[`[memória de Ana] (12/${MEMORY_LIMITS.user})`, "- ama Terraria", "[responda só à mensagem de Ana abaixo]", "[mensagem de Ana (id u1)]", "desenha um gato"].join(
				"\n",
			),
		);
	});
});
