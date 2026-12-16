import { describe, expect, it } from "bun:test";
import { FakeMetrics } from "@/test-support/fakes/metrics.ts";
import { AnthropicJsonExtractor } from "./anthropic-json-extractor.ts";

function recorder(status: number, body: unknown) {
	const calls: { url: string; init: RequestInit }[] = [];
	const http = (async (url: string | URL | Request, init?: RequestInit) => {
		calls.push({ url: String(url), init: init ?? {} });
		return new Response(JSON.stringify(body), { status });
	}) as typeof fetch;
	return { calls, http };
}

const ok = (text: string) => ({ content: [{ type: "text", text }] });

describe("AnthropicJsonExtractor", () => {
	it("posta em /messages com x-api-key e devolve o JSON do texto da resposta", async () => {
		const { calls, http } = recorder(200, ok('{"summary":"s"}'));
		const extractor = new AnthropicJsonExtractor({ baseUrl: "https://api.x/v1/", apiKey: "k", model: "m", http });
		expect(await extractor.complete("extraia")).toEqual({ summary: "s" });
		expect(calls[0]?.url).toBe("https://api.x/v1/messages");
		const headers = calls[0]?.init.headers as Record<string, string>;
		expect(headers["x-api-key"]).toBe("k");
		expect(headers["anthropic-version"]).toBe("2023-06-01");
		expect(headers["x-opencode-session"]).toMatch(/^[0-9a-f-]{36}$/);
		const body = JSON.parse(String(calls[0]?.init.body));
		expect(body.model).toBe("m");
		expect(body.messages).toEqual([{ role: "user", content: "extraia" }]);
		expect(body.max_tokens).toBeGreaterThan(0);
	});

	it("tolera JSON cercado por bloco de codigo", async () => {
		const { http } = recorder(200, ok('Aqui:\n```json\n{"a":1}\n```'));
		const extractor = new AnthropicJsonExtractor({ baseUrl: "https://api.x", apiKey: "k", model: "m", http });
		expect(await extractor.complete("p")).toEqual({ a: 1 });
	});

	it("HTTP de erro vira excecao com o status", async () => {
		const { http } = recorder(400, {});
		const extractor = new AnthropicJsonExtractor({ baseUrl: "https://api.x", apiKey: "k", model: "m", http });
		await expect(extractor.complete("p")).rejects.toThrow("extração HTTP 400");
	});

	it("registra a chamada com os tokens do provedor, cache separado", async () => {
		const metrics = new FakeMetrics();
		let now = 1000;
		const { http } = recorder(200, {
			...ok("{}"),
			usage: { input_tokens: 90, output_tokens: 12, cache_read_input_tokens: 300, cache_creation_input_tokens: 40 },
		});
		const extractor = new AnthropicJsonExtractor({
			baseUrl: "https://api.x/v1",
			apiKey: "k",
			model: "m",
			http,
			metrics,
			now: () => (now += 40),
		});
		await extractor.complete("p");
		expect(metrics.turns).toEqual([
			{
				operation: "memory_review",
				model: "m",
				provider: "api.x",
				source: "scheduler",
				status: "success",
				latencyMs: 40,
				inputTokens: 90,
				outputTokens: 12,
				cachedTokens: 300,
				cacheWriteTokens: 40,
				cost: null,
			},
		]);
	});

	it("falha do provedor fica registrada como erro", async () => {
		const metrics = new FakeMetrics();
		const { http } = recorder(529, {});
		const extractor = new AnthropicJsonExtractor({ baseUrl: "https://api.x", apiKey: "k", model: "m", http, metrics });
		await expect(extractor.complete("p")).rejects.toThrow("extração HTTP 529");
		expect(metrics.turns[0]).toMatchObject({ operation: "memory_review", status: "error", inputTokens: null });
	});
});
