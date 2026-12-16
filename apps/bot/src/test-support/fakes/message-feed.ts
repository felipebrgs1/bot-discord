import type { MessageFeed } from "@/application/ports/message-feed.ts";
import type { StoredMessage } from "@/domain/message.ts";

/** Guarda o que recebeu; `down` simula o servico fora do ar. */
export class FakeMessageFeed implements MessageFeed {
	readonly received = new Map<string, StoredMessage>();
	/** Lotes como chegaram (seqs), na ordem. */
	readonly batches: number[][] = [];
	down = false;

	async cursor(channelId: string): Promise<number> {
		this.check();
		return Math.max(0, ...[...this.received.values()].filter((m) => m.channelId === channelId).map((m) => m.seq));
	}

	async send(messages: readonly StoredMessage[]): Promise<void> {
		this.check();
		if (messages.length === 0) return;
		this.batches.push(messages.map((m) => m.seq));
		for (const m of messages) if (!this.received.has(m.messageId)) this.received.set(m.messageId, m);
	}

	private check(): void {
		if (this.down) throw new Error("memória fora do ar");
	}
}
