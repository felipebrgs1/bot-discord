import { describe, expect, it } from "bun:test";
import { messageFeedContract } from "@/application/ports/message-feed.contract.ts";
import type { StoredMessage } from "@/domain/message.ts";
import { BrainClient } from "./brain-client.ts";

interface Call {
	method: string;
	path: string;
	auth: string | undefined;
	body: unknown;
}

/** O servico de memoria em memoria, com o mesmo contrato HTTP de apps/brain (adapters/api.py). */
function fakeBrain(key = "segredo") {
	const stored = new Map<string, { channel_id: string; seq: number }>();
	const calls: Call[] = [];
	const state = { hits: [] as unknown[], facts: [] as unknown[], context: "", profile: null as string | null, imported: [] as unknown[] };
	const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status });
	const http = (async (url: string | URL | Request, init?: RequestInit) => {
		const path = new URL(String(url)).pathname;
		const method = init?.method ?? "GET";
		const auth = (init?.headers as Record<string, string> | undefined)?.["Authorization"];
		const body = init?.body ? (JSON.parse(String(init.body)) as unknown) : undefined;
		calls.push({ method, path, auth, body });
		if (auth !== `Bearer ${key}`) return json(401, { detail: "chave inválida" });
		const cursor = /^\/v1\/channels\/([^/]+)\/cursor$/.exec(path);
		if (cursor && method === "GET") {
			const channel = decodeURIComponent(cursor[1] ?? "");
			return json(200, { seq: Math.max(0, ...[...stored.values()].filter((m) => m.channel_id === channel).map((m) => m.seq)) });
		}
		if (path === "/v1/messages" && method === "POST") {
			const { messages } = body as { messages: { message_id: string; channel_id: string; seq: number }[] };
			const fresh = messages.filter((m) => !stored.has(m.message_id));
			for (const m of fresh) stored.set(m.message_id, m);
			return json(200, { stored: fresh.length, episodes: 0 });
		}
		if (path === "/v1/search" && method === "POST") return json(200, { hits: state.hits });
		if (path === "/v1/members/facts/search" && method === "POST") {
			return json(200, { subject_id: "id-bruno", display_name: "Bruno", facts: state.facts });
		}
		if (path === "/v1/context" && method === "POST") {
			return json(200, { context: state.context, sections: [] });
		}
		if (/^\/v1\/channels\/[^/]+\/profile$/.test(path) && method === "GET") return json(200, { body: state.profile });
		if (path === "/v1/facts/import" && method === "POST") {
			const { facts } = body as { facts: unknown[] };
			state.imported.push(...facts);
			return json(200, { imported: facts.length, skipped: 0 });
		}
		return json(404, { detail: "Not Found" });
	}) as typeof fetch;
	return { http, calls, state };
}

const client = (brain = fakeBrain(), apiKey = "segredo") => new BrainClient({ baseUrl: "http://brain.test:8000/", apiKey, http: brain.http });

const stored = (over: Partial<StoredMessage> = {}): StoredMessage => ({
	seq: 7,
	channelId: "c1",
	authorId: "u1",
	authorName: "Ana",
	messageId: "m7",
	body: "ficou puto no Valorant",
	replyTo: null,
	createdAt: "2026-12-01T20:00:00.000Z",
	fromBot: false,
	...over,
});

describe("BrainClient como MessageFeed", () => {
	messageFeedContract(() => client());

	it("manda as mensagens no formato do servico, com a chave", async () => {
		const brain = fakeBrain();
		await client(brain).send([stored(), stored({ seq: 8, messageId: "m8", authorId: "bot", authorName: "elmatadore", body: "kkkk", fromBot: true })]);
		expect(brain.calls).toEqual([
			{
				method: "POST",
				path: "/v1/messages",
				auth: "Bearer segredo",
				body: {
					messages: [
						{
							seq: 7,
							channel_id: "c1",
							author_id: "u1",
							author_name: "Ana",
							message_id: "m7",
							body: "ficou puto no Valorant",
							created_at: "2026-12-01T20:00:00.000Z",
							from_bot: false,
						},
						{
							seq: 8,
							channel_id: "c1",
							author_id: "bot",
							author_name: "elmatadore",
							message_id: "m8",
							body: "kkkk",
							created_at: "2026-12-01T20:00:00.000Z",
							from_bot: true,
						},
					],
				},
			},
		]);
	});

	it("id de canal vai codificado no caminho do cursor", async () => {
		const brain = fakeBrain();
		await client(brain).cursor("web:s1/x");
		expect(brain.calls[0]?.path).toBe("/v1/channels/web%3As1%2Fx/cursor");
	});

	it("chave recusada vira excecao com o status", async () => {
		await expect(client(fakeBrain(), "errada").cursor("c1")).rejects.toThrow("memória HTTP 401");
		await expect(client(fakeBrain(), "errada").send([stored()])).rejects.toThrow("memória HTTP 401");
	});
});

describe("BrainClient como EpisodeSearch", () => {
	it("traduz a consulta e devolve os trechos com o periodo", async () => {
		const brain = fakeBrain();
		brain.state.hits = [
			{ started_at: "2026-09-18T22:10:00Z", ended_at: "2026-09-18T22:31:00Z", transcript: "Bruno: ficou puto no Valorant", score: 0.03 },
		];
		const hits = await client(brain).search({ channelId: "c1", text: "raiva no jogo", days: 30, authorId: "u2", limit: 3 });
		expect(hits).toEqual([{ startedAt: "2026-09-18T22:10:00Z", endedAt: "2026-09-18T22:31:00Z", transcript: "Bruno: ficou puto no Valorant" }]);
		expect(brain.calls).toEqual([
			{
				method: "POST",
				path: "/v1/search",
				auth: "Bearer segredo",
				body: { channel_id: "c1", query: "raiva no jogo", author_id: "u2", days: 30, limit: 3 },
			},
		]);
	});

	it("filtros ausentes nao vao no pedido", async () => {
		const brain = fakeBrain();
		await client(brain).search({ channelId: "c1", text: "x", limit: 5 });
		expect(brain.calls[0]?.body).toEqual({ channel_id: "c1", query: "x", limit: 5 });
	});

	it("erro do servico vira excecao com o status", async () => {
		const http = (async () => new Response("{}", { status: 503 })) as unknown as typeof fetch;
		const down = new BrainClient({ baseUrl: "http://brain.test", apiKey: "k", http });
		await expect(down.search({ channelId: "c1", text: "x", limit: 5 })).rejects.toThrow("memória HTTP 503");
	});
});

describe("BrainClient como MemberKnowledge", () => {
	it("traduz a consulta de fatos e devolve os fatos no formato da porta", async () => {
		const brain = fakeBrain();
		brain.state.facts = [
			{
				id: "f1",
				kind: "opiniao",
				statement: "Bruno acha Elden Ring difícil demais.",
				source: "self",
				evidence: ["m1"],
				observed_at: "2026-11-03T22:14:00Z",
			},
		];
		const facts = await client(brain).facts({ channelId: "c1", member: "Bruno", query: "Elden Ring", limit: 5 });
		expect(facts).toEqual([
			{
				kind: "opiniao",
				statement: "Bruno acha Elden Ring difícil demais.",
				source: "self",
				observedAt: "2026-11-03T22:14:00Z",
			},
		]);
		expect(brain.calls).toEqual([
			{
				method: "POST",
				path: "/v1/members/facts/search",
				auth: "Bearer segredo",
				body: { channel_id: "c1", member: "Bruno", query: "Elden Ring", limit: 5 },
			},
		]);
	});

	it("query ausente nao vai no pedido", async () => {
		const brain = fakeBrain();
		await client(brain).facts({ channelId: "c1", member: "Bruno", limit: 8 });
		expect(brain.calls[0]?.body).toEqual({ channel_id: "c1", member: "Bruno", limit: 8 });
	});
});

describe("BrainClient como TurnContext", () => {
	it("traduz o turno para /v1/context e devolve o contexto montado", async () => {
		const brain = fakeBrain();
		brain.state.context = "[perfil de Bruno, citado na mensagem]\nLargou Elden Ring.";
		const text = await client(brain).build({
			channelId: "c1",
			authorId: "u1",
			text: "o Bruno vai gostar?",
			repliedText: "olha esse soulslike",
			mentionedIds: ["u2"],
			recentMessageIds: ["m1", "m2"],
			recentTexts: ["Bruno: oi"],
		});
		expect(text).toBe("[perfil de Bruno, citado na mensagem]\nLargou Elden Ring.");
		expect(brain.calls).toEqual([
			{
				method: "POST",
				path: "/v1/context",
				auth: "Bearer segredo",
				body: {
					channel_id: "c1",
					author_id: "u1",
					text: "o Bruno vai gostar?",
					replied_text: "olha esse soulslike",
					mentioned_ids: ["u2"],
					recent_message_ids: ["m1", "m2"],
					recent_texts: ["Bruno: oi"],
				},
			},
		]);
	});

	it("estouro do tempo limite curto vira erro", async () => {
		const http = (async (_url: string | URL | Request, init?: RequestInit) =>
			await new Promise<Response>((_resolve, reject) => {
				init?.signal?.addEventListener("abort", () => reject(init.signal?.reason ?? new Error("aborted")));
			})) as unknown as typeof fetch;
		const slow = new BrainClient({ baseUrl: "http://brain.test", apiKey: "k", http, contextTimeoutMs: 20 });
		await expect(slow.build({ channelId: "c1", authorId: "u1", text: "oi" })).rejects.toThrow();
	});
});

describe("BrainClient como GroupProfile", () => {
	it("busca o cartao do canal e devolve o texto", async () => {
		const brain = fakeBrain();
		brain.state.profile = "Correções feitas ao bot (siga sempre):\n- Não chamar o Caio de Kaio.";
		expect(await client(brain).profile("web:s1/x")).toBe("Correções feitas ao bot (siga sempre):\n- Não chamar o Caio de Kaio.");
		expect(brain.calls).toEqual([{ method: "GET", path: "/v1/channels/web%3As1%2Fx/profile", auth: "Bearer segredo", body: undefined }]);
	});

	it("canal sem cartao devolve null", async () => {
		expect(await client(fakeBrain()).profile("c1")).toBeNull();
	});

	it("servico fora do ar lanca, para a Persona cair no ultimo cartao bom", async () => {
		await expect(client(fakeBrain(), "errada").profile("c1")).rejects.toThrow("memória HTTP 401");
	});
});

describe("BrainClient como LegacyFactImport", () => {
	it("manda os fatos legados no formato do servico e devolve a contagem", async () => {
		const brain = fakeBrain();
		const report = await client(brain).importLegacy([
			{ channelId: "c1", subjectId: "u1", kind: "fato", statement: "Ana joga Terraria." },
			{ channelId: "c1", subjectId: "group:c1", kind: "combinado", statement: "Sextou é sagrado." },
		]);
		expect(report).toEqual({ imported: 2, skipped: 0 });
		expect(brain.state.imported).toEqual([
			{ channel_id: "c1", subject_id: "u1", kind: "fato", statement: "Ana joga Terraria." },
			{ channel_id: "c1", subject_id: "group:c1", kind: "combinado", statement: "Sextou é sagrado." },
		]);
	});

	it("lista vazia nao chama o servico", async () => {
		const brain = fakeBrain();
		expect(await client(brain).importLegacy([])).toEqual({ imported: 0, skipped: 0 });
		expect(brain.calls).toEqual([]);
	});
});
