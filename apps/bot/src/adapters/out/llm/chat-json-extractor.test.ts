import { describe, expect, it } from "bun:test";
import { FakeMetrics } from "@/test-support/fakes/metrics.ts";
import { ChatJsonExtractor } from "./chat-json-extractor.ts";

function recorder(status: number, content: string, usage?: unknown) {
	const calls: { url: string; init: RequestInit }[] = [];
	const http = (async (url: string | URL | Request, init?: RequestInit) => {
		calls.push({ url: String(url), init: init ?? {} });
		return new Response(JSON.stringify({ choices: [{ message: { content } }], usage }), { status });
	}) as typeof fetch;
	return { calls, http };
}

/** Relogio que anda 40ms a cada leitura. */
function ticking() {
	let now = 1000;
	return () => (now += 40);
}

describe("ChatJsonExtractor", () => {
	it("posta o prompt pedindo json e devolve o conteudo parseado", async () => {
		const { calls, http } = recorder(200, '{"summary":"s"}');
		const extractor = new ChatJsonExtractor({ baseUrl: "https://api.x/v1/", apiKey: "k", model: "m", http });
		expect(await extractor.complete("extraia")).toEqual({ summary: "s" });
		expect(calls[0]?.url).toBe("https://api.x/v1/chat/completions");
		const headers = calls[0]?.init.headers as Record<string, string>;
		expect(headers["Authorization"]).toBe("Bearer k");
		expect(headers["x-opencode-session"]).toMatch(/^[0-9a-f-]{36}$/);
		const body = JSON.parse(String(calls[0]?.init.body));
		expect(body).toEqual({
			model: "m",
			messages: [{ role: "user", content: "extraia" }],
			response_format: { type: "json_object" },
		});
	});

	it("HTTP de erro vira excecao com o status", async () => {
		const { http } = recorder(400, "{}");
		const extractor = new ChatJsonExtractor({ baseUrl: "https://api.x", apiKey: "k", model: "m", http });
		await expect(extractor.complete("p")).rejects.toThrow("extração HTTP 400");
	});

	it("registra a chamada com os tokens do provedor (entrada sem a parte em cache)", async () => {
		const metrics = new FakeMetrics();
		const { http } = recorder(200, "{}", {
			prompt_tokens: 120,
			completion_tokens: 30,
			prompt_tokens_details: { cached_tokens: 20 },
			cost: 0.002,
		});
		const extractor = new ChatJsonExtractor({ baseUrl: "https://api.x/v1", apiKey: "k", model: "m", http, metrics, now: ticking() });
		await extractor.complete("p");
		expect(metrics.turns).toEqual([
			{
				operation: "memory_review",
				model: "m",
				provider: "api.x",
				source: "scheduler",
				status: "success",
				latencyMs: 40,
				inputTokens: 100,
				outputTokens: 30,
				cachedTokens: 20,
				cacheWriteTokens: null,
				cost: 0.002,
			},
		]);
	});

	it("resposta sem usage registra a chamada sem tokens", async () => {
		const metrics = new FakeMetrics();
		const { http } = recorder(200, "{}");
		await new ChatJsonExtractor({ baseUrl: "https://api.x", apiKey: "k", model: "m", http, metrics, now: ticking() }).complete("p");
		expect(metrics.turns[0]).toMatchObject({ status: "success", inputTokens: null, outputTokens: null, cachedTokens: null, cost: null });
	});

	it("falha do provedor fica registrada como erro", async () => {
		const metrics = new FakeMetrics();
		const { http } = recorder(500, "{}");
		const extractor = new ChatJsonExtractor({ baseUrl: "https://api.x", apiKey: "k", model: "m", http, metrics, now: ticking() });
		await expect(extractor.complete("p")).rejects.toThrow("extração HTTP 500");
		expect(metrics.turns).toHaveLength(1);
		expect(metrics.turns[0]).toMatchObject({ operation: "memory_review", status: "error", latencyMs: 40, inputTokens: null });
	});
});
