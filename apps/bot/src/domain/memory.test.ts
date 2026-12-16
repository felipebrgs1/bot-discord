import { describe, expect, it } from "bun:test";
import {
	applyMemoryEdit,
	blockSize,
	MEMORY_LIMITS,
	memoryBlockText,
	parseReviewEdits,
	reviewPrompt,
	replaceBlock,
	turnParts,
	turnText,
} from "./memory.ts";
import type { StoredMessage } from "./message.ts";

const line = (seq: number, authorId: string, authorName: string, body: string, fromBot = false): StoredMessage => ({
	seq,
	channelId: "c1",
	authorId,
	authorName,
	messageId: `m${seq}`,
	body,
	replyTo: null,
	createdAt: `2026-09-20T10:0${seq}:00Z`,
	fromBot,
});

describe("applyMemoryEdit", () => {
	it("add acrescenta a entrada no fim, numa linha so", () => {
		const r = applyMemoryEdit(["odeia spoiler"], { action: "add", content: "  joga\n  Valorant  " }, 100);
		expect(r).toEqual({ ok: true, entries: ["odeia spoiler", "joga Valorant"] });
	});

	it("add vazio ou repetido e erro", () => {
		expect(applyMemoryEdit([], { action: "add", content: "  " }, 100).ok).toBe(false);
		const dup = applyMemoryEdit(["joga Valorant"], { action: "add", content: "Joga valorant" }, 100);
		expect(dup.ok).toBe(false);
		if (!dup.ok) expect(dup.error).toContain("já existe");
	});

	it("estourar o teto e erro que manda consolidar, sem mudar nada", () => {
		const r = applyMemoryEdit(["a".repeat(8)], { action: "add", content: "b".repeat(5) }, 12);
		expect(r.ok).toBe(false);
		if (!r.ok) {
			expect(r.error).toContain("14/12");
			expect(r.error).toMatch(/replace|remove/);
		}
	});

	it("replace troca a entrada inteira achada por trecho, sem diferenciar maiuscula", () => {
		const r = applyMemoryEdit(["joga LoL", "odeia spoiler"], { action: "replace", oldText: "lol", content: "largou o LoL" }, 100);
		expect(r).toEqual({ ok: true, entries: ["largou o LoL", "odeia spoiler"] });
	});

	it("replace e remove pedem trecho que ache exatamente uma entrada", () => {
		const entries = ["joga LoL", "joga Valorant"];
		const none = applyMemoryEdit(entries, { action: "remove", oldText: "minecraft" }, 100);
		const many = applyMemoryEdit(entries, { action: "replace", oldText: "joga", content: "x" }, 100);
		expect(none.ok).toBe(false);
		expect(many.ok).toBe(false);
		if (!many.ok) expect(many.error).toContain("2 entradas");
	});

	it("remove tira a entrada", () => {
		expect(applyMemoryEdit(["joga LoL", "odeia spoiler"], { action: "remove", oldText: "spoiler" }, 100)).toEqual({
			ok: true,
			entries: ["joga LoL"],
		});
	});

	it("replace que reduz o tamanho passa mesmo com o bloco acima do teto", () => {
		const r = applyMemoryEdit(["a".repeat(20)], { action: "replace", oldText: "aaa", content: "curta" }, 10);
		expect(r).toEqual({ ok: true, entries: ["curta"] });
	});
});

describe("replaceBlock", () => {
	it("normaliza as entradas e descarta as vazias", () => {
		expect(replaceBlock(["x"], [" joga\nLoL ", "", "  "], 100)).toEqual({ ok: true, entries: ["joga LoL"] });
	});

	it("passar do teto e erro, a menos que encolha", () => {
		expect(replaceBlock([], ["a".repeat(11)], 10).ok).toBe(false);
		expect(replaceBlock(["a".repeat(20)], ["a".repeat(15)], 10).ok).toBe(true);
	});
});

describe("blockSize e limites", () => {
	it("conta as entradas e uma quebra entre elas", () => {
		expect(blockSize([])).toBe(0);
		expect(blockSize(["abc", "de"])).toBe(6);
	});

	it("grupo tem mais espaco que pessoa", () => {
		expect(MEMORY_LIMITS.group).toBe(2200);
		expect(MEMORY_LIMITS.user).toBe(1375);
	});
});

describe("memoryBlockText", () => {
	it("mostra titulo, uso do teto e uma entrada por linha", () => {
		expect(memoryBlockText("memória do grupo", ["abc", "de"], 100)).toBe("[memória do grupo] (6/100)\n- abc\n- de");
	});

	it("bloco vazio fica explicito", () => {
		expect(memoryBlockText("memória de Ana", [], 100)).toBe("[memória de Ana] (0/100)\n(vazia)");
	});
});

describe("turnParts", () => {
	const base = { authorId: "u1", authorName: "Ana", text: "o que vc achou?", memory: [], recent: [] };

	it("sem contexto: so a mensagem, dizendo quem fala", () => {
		expect(turnParts(base)).toEqual({ context: "", message: "[mensagem de Ana (id u1)]\no que vc achou?" });
	});

	it("memoria e conversa recente ficam no contexto, fora da mensagem", () => {
		const parts = turnParts({
			...base,
			memory: ["odeia spoiler"],
			recent: [
				{ authorName: "Bruno", body: "alguém viu o trailer?" },
				{ authorName: "Ana", body: "vi, ficou bom" },
			],
		});
		expect(parts.message).toBe("[mensagem de Ana (id u1)]\no que vc achou?");
		expect(parts.context).toBe(
			[
				`[memória de Ana] (13/${MEMORY_LIMITS.user})`,
				"- odeia spoiler",
				"[conversa recente no canal: só contexto, não é pergunta para você]",
				"Bruno: alguém viu o trailer?",
				"Ana: vi, ficou bom",
				"[responda só à mensagem de Ana abaixo]",
			].join("\n"),
		);
	});

	it("fala do bot na conversa recente aparece como sua", () => {
		const { context } = turnParts({ ...base, recent: [{ authorName: "elmatadore", body: "achei fraco", fromBot: true }] });
		expect(context).toContain("você: achei fraco");
		expect(context).not.toContain("elmatadore");
	});

	it("linha longa da conversa recente e cortada, sem derrubar as outras", () => {
		const { context } = turnParts({
			...base,
			recent: [
				{ authorName: "Bruno", body: "curta" },
				{ authorName: "elmatadore", body: "b".repeat(5000), fromBot: true },
			],
		});
		expect(context).toContain("Bruno: curta");
		expect(context).toContain(`você: ${"b".repeat(300)}…`);
		expect(context).not.toContain("b".repeat(301));
	});

	it("reply: mostra a mensagem respondida e quem escreveu", () => {
		expect(turnParts({ ...base, text: "acertou uata", repliedTo: { authorName: "Bruno", body: "tirei 9 na prova" } })).toEqual({
			context: ["[Ana está respondendo a esta mensagem de Bruno]", "Bruno: tirei 9 na prova", "[responda só à mensagem de Ana abaixo]"].join(
				"\n",
			),
			message: "[mensagem de Ana (id u1)]\nacertou uata",
		});
	});

	it("reply a fala do proprio bot: diz que a mensagem e sua", () => {
		const { context } = turnParts({ ...base, repliedTo: { authorName: "elmatadore", body: "kkkk", fromBot: true } });
		expect(context).toContain("[Ana está respondendo a uma mensagem sua]\nvocê: kkkk");
	});

	it("reply a mensagem longa: corta a respondida", () => {
		const { context } = turnParts({ ...base, repliedTo: { authorName: "Bruno", body: "a".repeat(2000) } });
		expect(context).toContain(`Bruno: ${"a".repeat(500)}…`);
		expect(context).not.toContain("a".repeat(501));
	});

	it("conversa longa fica com as mensagens mais novas que cabem", () => {
		const { context } = turnParts(
			{
				...base,
				recent: [
					{ authorName: "Bruno", body: "velha ".repeat(10) },
					{ authorName: "Bruno", body: "nova" },
				],
			},
			30,
		);
		expect(context).toContain("Bruno: nova");
		expect(context).not.toContain("velha");
	});
});

describe("turnText", () => {
	const base = { authorId: "u1", authorName: "Ana", text: "o que vc achou?", memory: [], recent: [] };

	it("turno inteiro num texto so: contexto e depois a mensagem", () => {
		expect(turnText(turnParts({ ...base, memory: ["odeia spoiler"] }))).toBe(
			[
				`[memória de Ana] (13/${MEMORY_LIMITS.user})`,
				"- odeia spoiler",
				"[responda só à mensagem de Ana abaixo]",
				"[mensagem de Ana (id u1)]",
				"o que vc achou?",
			].join("\n"),
		);
	});

	it("sem contexto e so a mensagem", () => {
		expect(turnText(turnParts(base))).toBe("[mensagem de Ana (id u1)]\no que vc achou?");
	});
});

describe("reviewPrompt", () => {
	it("mostra os blocos atuais com o uso e marca fala de bot", () => {
		const prompt = reviewPrompt(
			[line(1, "u1", "ana", "larguei o LoL"), line(2, "b1", "elmatadore", "o Bruno e corintiano", true)],
			{ group: ["sextou é sagrado"], people: [{ personId: "u1", name: "ana", entries: ["joga LoL"] }] },
		);
		expect(prompt).toContain(`[memória do grupo] (16/${MEMORY_LIMITS.group})`);
		expect(prompt).toContain(`[memória de ana (person_id u1)] (8/${MEMORY_LIMITS.user})`);
		expect(prompt).toContain("ana (u1): larguei o LoL");
		expect(prompt).toContain("[bot] elmatadore (b1): o Bruno e corintiano");
		expect(prompt).toMatch(/\[bot\].*nunca/i);
	});
});

describe("parseReviewEdits", () => {
	it("traduz as edicoes validas para cada bloco", () => {
		const edits = parseReviewEdits(
			{
				edits: [
					{ target: "group", action: "add", content: "sextou é sagrado" },
					{ target: "user", person_id: "u1", action: "replace", old_text: "LoL", content: "largou o LoL" },
					{ target: "user", person_id: "u1", action: "remove", old_text: "spoiler" },
				],
			},
			"c1",
			["u1"],
		);
		expect(edits).toEqual([
			{ ref: { scope: "group", ownerId: "c1" }, edit: { action: "add", content: "sextou é sagrado" } },
			{ ref: { scope: "user", ownerId: "u1" }, edit: { action: "replace", oldText: "LoL", content: "largou o LoL" } },
			{ ref: { scope: "user", ownerId: "u1" }, edit: { action: "remove", oldText: "spoiler" } },
		]);
	});

	it("descarta pessoa que nao falou no lote, acao desconhecida e campos faltando", () => {
		const edits = parseReviewEdits(
			{
				edits: [
					{ target: "user", person_id: "u9", action: "add", content: "x" },
					{ target: "group", action: "apagar_tudo" },
					{ target: "group", action: "replace", content: "sem old_text" },
					{ target: "nada", action: "add", content: "x" },
				],
			},
			"c1",
			["u1"],
		);
		expect(edits).toEqual([]);
	});

	it("resposta fora do formato vira lista vazia", () => {
		expect(parseReviewEdits(null, "c1", [])).toEqual([]);
		expect(parseReviewEdits({ edits: "x" }, "c1", [])).toEqual([]);
	});
});
