/** Mede uma chamada do extrator e registra o turno na telemetria. */

import type { MetricsSink } from "@/application/ports/metrics.ts";
import type { TurnReport } from "@/domain/turn.ts";

/** Tokens como o provedor reportou; null = nao veio. Entrada nao inclui o que veio do cache. */
export type CallTokens = Pick<TurnReport, "inputTokens" | "outputTokens" | "cachedTokens" | "cacheWriteTokens" | "cost">;

export const NO_TOKENS: CallTokens = { inputTokens: null, outputTokens: null, cachedTokens: null, cacheWriteTokens: null, cost: null };

export interface MeasureOptions {
	baseUrl: string;
	model: string;
	/** Sem sink a chamada nao e registrada. */
	metrics?: MetricsSink;
	now?: () => number;
}

/** Numero finito ou null (campo ausente ou lixo do provedor). */
export const count = (value: unknown): number | null => (typeof value === "number" && Number.isFinite(value) ? value : null);

function hostOf(baseUrl: string): string {
	try {
		return new URL(baseUrl).host;
	} catch {
		return baseUrl;
	}
}

export async function measured<T>(opts: MeasureOptions, call: () => Promise<{ value: T; tokens: CallTokens }>): Promise<T> {
	const now = opts.now ?? Date.now;
	const started = now();
	const record = (status: TurnReport["status"], tokens: CallTokens) =>
		opts.metrics?.record({
			operation: "memory_review",
			model: opts.model,
			provider: hostOf(opts.baseUrl),
			source: "scheduler",
			status,
			latencyMs: now() - started,
			...tokens,
		});
	try {
		const { value, tokens } = await call();
		record("success", tokens);
		return value;
	} catch (err) {
		record("error", NO_TOKENS);
		throw err;
	}
}
