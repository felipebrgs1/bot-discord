/**
 * Copia o historico dos canais para o servico de memoria, um pouco a cada tick.
 *
 * O servico diz ate onde ja recebeu (cursor por canal) e o bot manda o que veio
 * depois. Assim o historico antigo sobe sozinho na primeira vez, e servico
 * fora do ar so atrasa: o proximo tick continua de onde parou.
 */

import type { Logger } from "./ports/logger.ts";
import type { MessageFeed } from "./ports/message-feed.ts";
import type { MessageStore } from "./ports/message-store.ts";

export interface FeedDeps {
	messages: MessageStore;
	feed: MessageFeed;
	logger: Logger;
	channels: () => readonly string[];
}

export interface FeedOptions {
	/** Mensagens por envio. */
	batchSize?: number;
	/** Envios por canal em cada tick (limita a carga inicial do historico). */
	maxBatches?: number;
}

const errorText = (err: unknown) => (err instanceof Error ? err.message : String(err));

export class FeedMemory {
	private readonly deps: FeedDeps;
	private readonly batchSize: number;
	private readonly maxBatches: number;

	constructor(deps: FeedDeps, options: FeedOptions = {}) {
		this.deps = deps;
		this.batchSize = options.batchSize ?? 200;
		this.maxBatches = options.maxBatches ?? 5;
	}

	async tick(): Promise<void> {
		for (const channelId of this.deps.channels()) {
			try {
				await this.channel(channelId);
			} catch (err) {
				// Servico fora do ar falha igual para todos os canais: um aviso por tick basta.
				this.deps.logger.warn(`envio à memória falhou canal=${channelId}: ${errorText(err)}`);
				return;
			}
		}
	}

	private async channel(channelId: string): Promise<void> {
		const { messages, feed } = this.deps;
		let cursor = await feed.cursor(channelId);
		for (let sent = 0; sent < this.maxBatches; sent++) {
			const batch = messages.after(channelId, cursor, this.batchSize);
			const last = batch.at(-1);
			if (!last) return;
			await feed.send(batch);
			cursor = last.seq;
			if (batch.length < this.batchSize) return;
		}
	}
}
