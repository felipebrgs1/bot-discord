import type { TurnContext, TurnContextRequest } from "@/application/ports/turn-context.ts";

/** Devolve `context` e registra as chamadas; `failure` simula servico lento ou fora do ar. */
export class FakeTurnContext implements TurnContext {
	readonly requests: TurnContextRequest[] = [];
	context = "";
	failure: Error | undefined;

	async build(request: TurnContextRequest): Promise<string> {
		this.requests.push(request);
		if (this.failure) throw this.failure;
		return this.context;
	}
}
