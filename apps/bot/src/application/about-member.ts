/**
 * O que o agente sabe sobre um membro especifico do canal (texto para o modelo).
 * Agrupa os fatos por tipo, sempre com data de origem e marcando quando veio de
 * outra pessoa (`source: "other"`).
 */

import type { Logger } from "./ports/logger.ts";
import type { MemberFact, MemberFactKind, MemberKnowledge } from "./ports/member-knowledge.ts";

export interface AboutMemberRequest {
	channelId: string;
	person: string;
	query?: string;
	limit?: number;
}

const DEFAULT_LIMIT = 8;
const MAX_LIMIT = 20;

const KIND_LABELS: Record<MemberFactKind, string> = {
	gosto: "gosto",
	opiniao: "opinião",
	fato: "fato",
	habito: "hábito",
	relacao: "relação",
	bordao: "bordão",
};

const clamp = (value: number | undefined, fallback: number, max: number) => Math.min(Math.max(value ?? fallback, 1), max);

const errorText = (err: unknown) => (err instanceof Error ? err.message : String(err));

/** "2026-11-03" de um ISO. */
const day = (iso: string) => iso.slice(0, 10);

function formatFacts(facts: readonly MemberFact[]): string {
	const groups = new Map<MemberFactKind, MemberFact[]>();
	for (const fact of facts) {
		const list = groups.get(fact.kind) ?? [];
		list.push(fact);
		groups.set(fact.kind, list);
	}
	const lines: string[] = [];
	for (const [kind, items] of groups) {
		lines.push(`${KIND_LABELS[kind] ?? kind}:`);
		for (const item of items) {
			const meta = item.source === "other" ? `${day(item.observedAt)}, segundo outro membro` : day(item.observedAt);
			lines.push(`- ${item.statement} (${meta})`);
		}
	}
	return lines.join("\n");
}

export class AboutMember {
	private readonly knowledge: MemberKnowledge;
	private readonly logger: Logger | undefined;

	constructor(knowledge: MemberKnowledge, logger?: Logger) {
		this.knowledge = knowledge;
		this.logger = logger;
	}

	async lookup(request: AboutMemberRequest): Promise<string> {
		const person = request.person.trim();
		if (!person) return "erro: informe o nome ou id da pessoa";
		const query = request.query?.trim();
		const limit = clamp(request.limit, DEFAULT_LIMIT, MAX_LIMIT);
		let facts: MemberFact[];
		try {
			facts = await this.knowledge.facts({
				channelId: request.channelId,
				member: person,
				...(query ? { query } : {}),
				limit,
			});
		} catch (err) {
			const message = errorText(err);
			this.logger?.warn(`consulta de fatos falhou canal=${request.channelId} pessoa=${person}: ${message}`);
			return `erro ao consultar fatos: ${message}`;
		}
		if (facts.length === 0) return `(nada registrado sobre ${person})`;
		return formatFacts(facts);
	}
}
