import type { GroupProfile } from "@/application/ports/group-profile.ts";

/** Cartoes por canal; `failure` simula o servico fora do ar. */
export class FakeGroupProfile implements GroupProfile {
	readonly cards = new Map<string, string>();
	readonly requests: string[] = [];
	failure: Error | undefined;

	async profile(channelId: string): Promise<string | null> {
		this.requests.push(channelId);
		if (this.failure) throw this.failure;
		return this.cards.get(channelId) ?? null;
	}
}
