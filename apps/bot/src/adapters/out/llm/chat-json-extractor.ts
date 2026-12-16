/** LearningExtractor via endpoint de chat OpenAI-compatible (response_format json_object). */

import { randomUUID } from "node:crypto";
import type { LearningExtractor } from "@/application/ports/learning-extractor.ts";
import { type CallTokens, count, type MeasureOptions, measured } from "./measured.ts";

export interface ChatJsonOptions extends MeasureOptions {
	apiKey: string;
	http?: typeof fetch;
	timeoutMs?: number;
}

interface ChatResponse {
	choices?: { message?: { content?: string } }[];
	/** `cost` e extensao do OpenRouter. */
	usage?: { prompt_tokens?: unknown; completion_tokens?: unknown; prompt_tokens_details?: { cached_tokens?: unknown }; cost?: unknown };
}

/** prompt_tokens ja inclui o que veio do cache: a entrada registrada e so a parte nova. */
function tokensOf(usage: ChatResponse["usage"]): CallTokens {
	const prompt = count(usage?.prompt_tokens);
	const cached = count(usage?.prompt_tokens_details?.cached_tokens);
	return {
		inputTokens: prompt === null ? null : prompt - (cached ?? 0),
		outputTokens: count(usage?.completion_tokens),
		cachedTokens: cached,
		cacheWriteTokens: null,
		cost: count(usage?.cost),
	};
}

export class ChatJsonExtractor implements LearningExtractor {
	private readonly opts: ChatJsonOptions;

	constructor(opts: ChatJsonOptions) {
		this.opts = opts;
	}

	complete(prompt: string): Promise<unknown> {
		return measured(this.opts, () => this.request(prompt));
	}

	private async request(prompt: string): Promise<{ value: unknown; tokens: CallTokens }> {
		const http = this.opts.http ?? fetch;
		const res = await http(`${this.opts.baseUrl.replace(/\/$/, "")}/chat/completions`, {
			method: "POST",
			headers: {
				"Content-Type": "application/json",
				Authorization: `Bearer ${this.opts.apiKey}`,
				// O endpoint zen (opencode-go) exige sessao p/ rotear; sem ela da 400.
				"x-opencode-session": randomUUID(),
			},
			body: JSON.stringify({
				model: this.opts.model,
				messages: [{ role: "user", content: prompt }],
				response_format: { type: "json_object" },
			}),
			signal: AbortSignal.timeout(this.opts.timeoutMs ?? 80_000),
		});
		if (!res.ok) throw new Error(`extração HTTP ${res.status}`);
		const data = (await res.json()) as ChatResponse;
		return { value: JSON.parse(data.choices?.[0]?.message?.content ?? "{}") as unknown, tokens: tokensOf(data.usage) };
	}
}
