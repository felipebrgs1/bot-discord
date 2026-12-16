import type { MemberFact, MemberFactQuery, MemberKnowledge } from "@/application/ports/member-knowledge.ts";

/** Devolve `result` e registra as consultas; `failure` simula o servico fora do ar. */
export class FakeMemberKnowledge implements MemberKnowledge {
	readonly queries: MemberFactQuery[] = [];
	result: MemberFact[] = [];
	failure: Error | undefined;

	async facts(query: MemberFactQuery): Promise<MemberFact[]> {
		this.queries.push(query);
		if (this.failure) throw this.failure;
		return this.result.slice(0, query.limit);
	}
}
