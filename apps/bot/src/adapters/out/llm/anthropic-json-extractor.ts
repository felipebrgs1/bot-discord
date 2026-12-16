/** LearningExtractor via protocolo Anthropic (POST /messages). Para modelos que nao falam chat/completions, ex.: claude-haiku-5-5 no OpenCode Go. */

import { randomUUID } from "node:crypto";
import type { LearningExtractor } from "@/application/ports/learning-extractor.ts";
import { type CallTokens, count, type MeasureOptions, measured } from "./measured.ts";

export interface AnthropicJsonOptions extends MeasureOptions {
	apiKey: string;
	http?: typeof fetch;
	timeoutMs?: number;
}

interface MessageResponse {
	content?: { type: string; text?: string }[];
	/** input_tokens ja vem sem o cache (lido e escrito sao campos a parte). */
	usage?: { input_tokens?: unknown; output_tokens?: unknown; cache_read_input_tokens?: unknown; cache_creation_input_tokens?: unknown };
}

export class AnthropicJsonExtractor implements LearningExtractor {
	private readonly opts: AnthropicJsonOptions;

	constructor(opts: AnthropicJsonOptions) {
		this.opts = opts;
	}

	complete(prompt: string): Promise<unknown> {
		return measured(this.opts, () => this.request(prompt));
	}

	private async request(prompt: string): Promise<{ value: unknown; tokens: CallTokens }> {
		const http = this.opts.http ?? fetch;
		const res = await http(`${this.opts.baseUrl.replace(/\/$/, "")}/messages`, {
			method: "POST",
			headers: {
				"Content-Type": "application/json",
				"x-api-key": this.opts.apiKey,
				"anthropic-version": "2023-06-01",
				// O endpoint zen (opencode-go) exige sessao p/ rotear; sem ela da 400.
				"x-opencode-session": randomUUID(),
			},
			body: JSON.stringify({
				model: this.opts.model,
				max_tokens: 4096,
				messages: [{ role: "user", content: prompt }],
			}),
			signal: AbortSignal.timeout(this.opts.timeoutMs ?? 80_000),
		});
		if (!res.ok) throw new Error(`extração HTTP ${res.status}`);
		const data = (await res.json()) as MessageResponse;
		const text = (data.content ?? []).map((b) => (b.type === "text" ? (b.text ?? "") : "")).join("");
		return {
			value: JSON.parse(extractJson(text)) as unknown,
			tokens: {
				inputTokens: count(data.usage?.input_tokens),
				outputTokens: count(data.usage?.output_tokens),
				cachedTokens: count(data.usage?.cache_read_input_tokens),
				cacheWriteTokens: count(data.usage?.cache_creation_input_tokens),
				cost: null,
			},
		};
	}
}

/** Modelo nao usa response_format: pega o trecho entre a primeira { e a ultima }. */
function extractJson(text: string): string {
	const start = text.indexOf("{");
	const end = text.lastIndexOf("}");
	return start >= 0 && end > start ? text.slice(start, end + 1) : "{}";
}
