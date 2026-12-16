import { describe, expect, it } from "bun:test";
import { MEMORY_GUIDANCE, MEMORY_LIMITS } from "@/domain/memory.ts";
import { DECISION_GUIDANCE } from "@/domain/verdict.ts";
import { FakeGroupProfile } from "@/test-support/fakes/group-profile.ts";
import { FakeLogger } from "@/test-support/fakes/logger.ts";
import { FakeMemoryStore } from "@/test-support/fakes/memory-store.ts";
import { FakeMessageStore } from "@/test-support/fakes/message-store.ts";
import { FakeSoulStore } from "@/test-support/fakes/soul-store.ts";
import { FakeTurnContext } from "@/test-support/fakes/turn-context.ts";
import { Persona } from "./persona.ts";

function setup(opts: { withTurnContext?: boolean; withGroupProfile?: boolean } = {}) {
	const souls = new FakeSoulStore();
	const store = new FakeMemoryStore();
	const messages = new FakeMessageStore();
	const turnContext = opts.withTurnContext ? new FakeTurnContext() : undefined;
	const groupProfile = opts.withGroupProfile ? new FakeGroupProfile() : undefined;
	const logger = new FakeLogger();
	store.write({ scope: "user", ownerId: "u1" }, ["ama Terraria"], "seed");
	store.write({ scope: "group", ownerId: "c1" }, ["sextou é sagrado"], "seed");
	return { souls, messages, turnContext, groupProfile, logger, persona: new Persona(souls, store, messages, turnContext, groupProfile, logger) };
}

describe("Persona.systemPromptFor", () => {
	it("sem servico de memoria o prompt e o de hoje: soul, como usar a memoria, como decidir e o bloco do grupo", async () => {
		const { souls, persona } = setup();
		souls.ensureSeed("sou o elmatadore");
		expect(await persona.systemPromptFor("c1")).toBe(
			["sou o elmatadore", MEMORY_GUIDANCE, DECISION_GUIDANCE, `[memória do grupo] (16/${MEMORY_LIMITS.group})\n- sextou é sagrado`].join("\n\n"),
		);
	});

	it("bloco vazio aparece vazio (o modelo ve o teto e sabe que pode escrever)", async () => {
		const { persona } = setup();
		expect(await persona.systemPromptFor("c9")).toBe(
			[MEMORY_GUIDANCE, DECISION_GUIDANCE, `[memória do grupo] (0/${MEMORY_LIMITS.group})\n(vazia)`].join("\n\n"),
		);
	});

	it("prompt da sessao junta o bloco do grupo e o cartao do servico", async () => {
		const { souls, groupProfile, persona } = setup({ withGroupProfile: true });
		souls.ensureSeed("sou o elmatadore");
		groupProfile?.cards.set("c1", "Correções feitas ao bot (siga sempre):\n- Não chamar o Caio de Kaio.");
		expect(await persona.systemPromptFor("c1")).toBe(
			[
				"sou o elmatadore",
				MEMORY_GUIDANCE,
				DECISION_GUIDANCE,
				`[memória do grupo] (16/${MEMORY_LIMITS.group})\n- sextou é sagrado`,
				"[cartão do grupo, do serviço de memória]\nCorreções feitas ao bot (siga sempre):\n- Não chamar o Caio de Kaio.",
			].join("\n\n"),
		);
	});

	it("canal sem cartao no servico fica so com o bloco", async () => {
		const { groupProfile, persona } = setup({ withGroupProfile: true });
		expect(await persona.systemPromptFor("c9")).toBe(
			[MEMORY_GUIDANCE, DECISION_GUIDANCE, `[memória do grupo] (0/${MEMORY_LIMITS.group})\n(vazia)`].join("\n\n"),
		);
		expect(groupProfile?.requests).toEqual(["c9"]);
	});

	it("servico fora do ar na criacao da sessao usa o ultimo cartao bom", async () => {
		const { groupProfile, logger, persona } = setup({ withGroupProfile: true });
		groupProfile?.cards.set("c1", "O grupo sagra a sexta.");
		const good = await persona.systemPromptFor("c1");
		if (groupProfile) groupProfile.failure = new Error("memória HTTP 503");
		expect(await persona.systemPromptFor("c1")).toBe(good);
		expect(logger.lines.some((l) => l.includes("cartão do grupo") && l.includes("c1"))).toBe(true);
	});

	it("servico fora do ar sem cartao anterior usa so o bloco, e outro canal nao herda o cartao", async () => {
		const { groupProfile, persona } = setup({ withGroupProfile: true });
		groupProfile?.cards.set("c1", "O grupo sagra a sexta.");
		await persona.systemPromptFor("c1");
		if (groupProfile) groupProfile.failure = new Error("fora");
		expect(await persona.systemPromptFor("c2")).toBe(
			[MEMORY_GUIDANCE, DECISION_GUIDANCE, `[memória do grupo] (0/${MEMORY_LIMITS.group})\n(vazia)`].join("\n\n"),
		);
	});

	it("cartao novo substitui o guardado, e canal que perdeu o cartao no servico deixa de usa-lo", async () => {
		const { groupProfile, persona } = setup({ withGroupProfile: true });
		groupProfile?.cards.set("c1", "velho");
		await persona.systemPromptFor("c1");
		groupProfile?.cards.set("c1", "novo");
		expect(await persona.systemPromptFor("c1")).toContain("novo");
		groupProfile?.cards.delete("c1");
		expect(await persona.systemPromptFor("c1")).not.toContain("novo");
		if (groupProfile) groupProfile.failure = new Error("fora");
		const afterOutage = await persona.systemPromptFor("c1");
		expect(afterOutage).not.toContain("velho");
		expect(afterOutage).not.toContain("novo");
	});
});

describe("Persona.turn", () => {
	it("contexto: memoria de quem fala e as ultimas mensagens do canal (inclusive as do bot), sem a propria mensagem", async () => {
		const { messages, persona } = setup();
		messages.append({ channelId: "c1", authorId: "u2", authorName: "Bruno", messageId: "m0", body: "vou viajar sexta" });
		messages.append({ channelId: "c1", authorId: "bot", authorName: "elmatadore", messageId: "m1", body: "boa viagem", fromBot: true });
		messages.append({ channelId: "c1", authorId: "u2", authorName: "Bruno", messageId: "m2", body: "viu o trailer?" });
		messages.append({ channelId: "c2", authorId: "u3", authorName: "Caio", messageId: "m3", body: "outro canal" });
		messages.append({ channelId: "c1", authorId: "u1", authorName: "Ana", messageId: "m4", body: "@bot e ai?" });
		const parts = await persona.turn({ channelId: "c1", authorId: "u1", authorName: "Ana", messageId: "m4", text: "@bot e ai?" });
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

	it("contexto do turno vem do servico de memoria, mais a conversa recente", async () => {
		const { messages, turnContext, persona } = setup({ withTurnContext: true });
		messages.append({ channelId: "c1", authorId: "u2", authorName: "Bruno", messageId: "m1", body: "olha esse soulslike" });
		if (turnContext) turnContext.context = "[perfil de Bruno, citado na mensagem]\nLargou Elden Ring no segundo chefe.";
		const parts = await persona.turn({
			channelId: "c1",
			authorId: "u1",
			authorName: "Ana",
			messageId: "m2",
			text: "o Bruno vai gostar?",
			mentionedIds: ["u2"],
			repliedTo: { authorName: "Bruno", body: "olha esse soulslike" },
		});
		expect(turnContext?.requests).toEqual([
			{
				channelId: "c1",
				authorId: "u1",
				text: "o Bruno vai gostar?",
				repliedText: "olha esse soulslike",
				mentionedIds: ["u2"],
				recentMessageIds: ["m1"],
				recentTexts: ["Bruno: olha esse soulslike"],
			},
		]);
		expect(parts.context).toBe(
			[
				`[memória de Ana] (12/${MEMORY_LIMITS.user})`,
				"- ama Terraria",
				"[perfil de Bruno, citado na mensagem]",
				"Largou Elden Ring no segundo chefe.",
				"[conversa recente no canal: só contexto, não é pergunta para você]",
				"Bruno: olha esse soulslike",
				"[Ana está respondendo a esta mensagem de Bruno]",
				"Bruno: olha esse soulslike",
				"[responda só à mensagem de Ana abaixo]",
			].join("\n"),
		);
	});

	it("servico lento ou fora do ar: turno sai com o bloco de memoria, como antes", async () => {
		const { messages, turnContext, logger, persona } = setup({ withTurnContext: true });
		messages.append({ channelId: "c1", authorId: "u2", authorName: "Bruno", messageId: "m1", body: "oi" });
		if (turnContext) turnContext.failure = new Error("timeout");
		const parts = await persona.turn({ channelId: "c1", authorId: "u1", authorName: "Ana", messageId: "m2", text: "e aí?" });
		expect(parts.context).toBe(
			[
				`[memória de Ana] (12/${MEMORY_LIMITS.user})`,
				"- ama Terraria",
				"[conversa recente no canal: só contexto, não é pergunta para você]",
				"Bruno: oi",
				"[responda só à mensagem de Ana abaixo]",
			].join("\n"),
		);
		expect(logger.lines.some((line) => line.startsWith("warn ") && line.includes("timeout"))).toBe(true);
	});

	it("conversa recente tem teto de 15 mensagens", async () => {
		const { messages, persona } = setup();
		for (let i = 1; i <= 20; i++) {
			messages.append({ channelId: "c1", authorId: "u2", authorName: "Bruno", messageId: `m${i}`, body: `linha ${i}.` });
		}
		const { context } = await persona.turn({ channelId: "c1", authorId: "u2", authorName: "Bruno", messageId: "m20", text: "linha 20." });
		expect(context).toContain("Bruno: linha 5.");
		expect(context).toContain("Bruno: linha 19.");
		expect(context).not.toContain("linha 4.");
		expect(context).not.toContain("linha 20.");
	});

	it("memoria vai para quem fala, nao para outra pessoa do canal", async () => {
		const { persona } = setup();
		const parts = await persona.turn({ channelId: "c1", authorId: "u2", authorName: "Bruno", messageId: "m9", text: "e o meu?" });
		expect(parts).toEqual({ context: "", message: "[mensagem de Bruno (id u2)]\ne o meu?" });
	});

	it("conversa a dois (painel): sem conversa recente e sem chamada ao servico de memoria", async () => {
		const { messages, turnContext, persona } = setup({ withTurnContext: true });
		messages.append({ channelId: "web:s1", authorId: "web", authorName: "você", messageId: "w1", body: "oi" });
		messages.append({ channelId: "web:s1", authorId: "bot", authorName: "bot", messageId: "w2", body: "fala", fromBot: true });
		const parts = await persona.turn({ channelId: "web:s1", authorId: "u9", authorName: "painel", messageId: "w3", text: "e ai?", direct: true });
		expect(parts).toEqual({ context: "", message: "[mensagem de painel (id u9)]\ne ai?" });
		expect(turnContext?.requests).toEqual([]);
	});
});

describe("Persona.turnText", () => {
	it("turno num texto so, para sessao de uma pergunta", async () => {
		const { persona } = setup();
		expect(await persona.turnText({ channelId: "c1", authorId: "u1", authorName: "Ana", messageId: "m1", text: "desenha um gato" })).toBe(
			[`[memória de Ana] (12/${MEMORY_LIMITS.user})`, "- ama Terraria", "[responda só à mensagem de Ana abaixo]", "[mensagem de Ana (id u1)]", "desenha um gato"].join(
				"\n",
			),
		);
	});
});
