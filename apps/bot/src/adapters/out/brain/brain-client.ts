/**
 * Cliente HTTP do servico de memoria (apps/brain): manda o historico dos canais
 * e busca trechos de conversa por significado. O contrato esta em
 * apps/brain/src/brain/adapters/api.py.
 */

import type { GroupProfile } from "@/application/ports/group-profile.ts";
import type { LegacyFact, LegacyFactImport, LegacyImportReport } from "@/application/ports/legacy-fact-import.ts";
import type { EpisodeHit, EpisodeQuery, EpisodeSearch } from "@/application/ports/episode-search.ts";
import type {
	MemberFact,
	MemberFactKind,
	MemberFactQuery,
	MemberFactSource,
	MemberKnowledge,
} from "@/application/ports/member-knowledge.ts";
import type { MessageFeed } from "@/application/ports/message-feed.ts";
import type { TurnContext, TurnContextRequest } from "@/application/ports/turn-context.ts";
import type { StoredMessage } from "@/domain/message.ts";

export interface BrainClientOptions {
	/** Ex.: http://127.0.0.1:8000 */
	baseUrl: string;
	apiKey: string;
	http?: typeof fetch;
	timeoutMs?: number;
	/** Tempo limite curto para montar contexto do turno (padrao 1500 ms). */
	contextTimeoutMs?: number;
}

interface SearchResponse {
	hits?: { started_at: string; ended_at: string; transcript: string }[];
}

interface FactsSearchResponse {
	facts?: { kind: MemberFactKind; statement: string; source: MemberFactSource; observed_at: string }[];
}

interface ContextResponse {
	context?: string;
}

const DEFAULT_CONTEXT_TIMEOUT_MS = 1_500;

export class BrainClient implements MessageFeed, EpisodeSearch, MemberKnowledge, TurnContext, GroupProfile, LegacyFactImport {
	private readonly opts: BrainClientOptions;

	constructor(opts: BrainClientOptions) {
		this.opts = opts;
	}

	async cursor(channelId: string): Promise<number> {
		const data = (await this.request("GET", `/v1/channels/${encodeURIComponent(channelId)}/cursor`)) as { seq?: number };
		return data.seq ?? 0;
	}

	async send(messages: readonly StoredMessage[]): Promise<void> {
		if (messages.length === 0) return;
		await this.request("POST", "/v1/messages", {
			messages: messages.map((m) => ({
				seq: m.seq,
				channel_id: m.channelId,
				author_id: m.authorId,
				author_name: m.authorName,
				message_id: m.messageId,
				body: m.body,
				created_at: m.createdAt,
				from_bot: m.fromBot,
			})),
		});
	}

	async search(query: EpisodeQuery): Promise<EpisodeHit[]> {
		const data = (await this.request("POST", "/v1/search", {
			channel_id: query.channelId,
			query: query.text,
			author_id: query.authorId,
			days: query.days,
			limit: query.limit,
		})) as SearchResponse;
		return (data.hits ?? []).map((h) => ({ startedAt: h.started_at, endedAt: h.ended_at, transcript: h.transcript }));
	}

	async facts(query: MemberFactQuery): Promise<MemberFact[]> {
		const data = (await this.request("POST", "/v1/members/facts/search", {
			channel_id: query.channelId,
			member: query.member,
			...(query.query ? { query: query.query } : {}),
			limit: query.limit,
		})) as FactsSearchResponse;
		return (data.facts ?? []).map((f) => ({
			kind: f.kind,
			statement: f.statement,
			source: f.source,
			observedAt: f.observed_at,
		}));
	}

	async build(request: TurnContextRequest): Promise<string> {
		const data = (await this.request(
			"POST",
			"/v1/context",
			{
				channel_id: request.channelId,
				author_id: request.authorId,
				text: request.text,
				...(request.repliedText ? { replied_text: request.repliedText } : {}),
				...(request.mentionedIds && request.mentionedIds.length > 0 ? { mentioned_ids: request.mentionedIds } : {}),
				...(request.recentMessageIds && request.recentMessageIds.length > 0
					? { recent_message_ids: request.recentMessageIds }
					: {}),
				...(request.recentTexts && request.recentTexts.length > 0 ? { recent_texts: request.recentTexts } : {}),
			},
			this.opts.contextTimeoutMs ?? DEFAULT_CONTEXT_TIMEOUT_MS,
		)) as ContextResponse;
		return data.context ?? "";
	}

	async profile(channelId: string): Promise<string | null> {
		const data = (await this.request(
			"GET",
			`/v1/channels/${encodeURIComponent(channelId)}/profile`,
			undefined,
			this.opts.contextTimeoutMs ?? DEFAULT_CONTEXT_TIMEOUT_MS,
		)) as { body?: string | null };
		return data.body ?? null;
	}

	async importLegacy(facts: readonly LegacyFact[]): Promise<LegacyImportReport> {
		if (facts.length === 0) return { imported: 0, skipped: 0 };
		const data = (await this.request("POST", "/v1/facts/import", {
			facts: facts.map((f) => ({ channel_id: f.channelId, subject_id: f.subjectId, kind: f.kind, statement: f.statement })),
		})) as Partial<LegacyImportReport>;
		return { imported: data.imported ?? 0, skipped: data.skipped ?? 0 };
	}

	private async request(method: "GET" | "POST", path: string, body?: unknown, timeoutMs?: number): Promise<unknown> {
		const http = this.opts.http ?? fetch;
		const res = await http(`${this.opts.baseUrl.replace(/\/$/, "")}${path}`, {
			method,
			headers: { "Content-Type": "application/json", Authorization: `Bearer ${this.opts.apiKey}` },
			...(body === undefined ? {} : { body: JSON.stringify(body) }),
			signal: AbortSignal.timeout(timeoutMs ?? this.opts.timeoutMs ?? 15_000),
		});
		if (!res.ok) throw new Error(`memória HTTP ${res.status}`);
		return (await res.json()) as unknown;
	}
}
