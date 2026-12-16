import type { StoredMessage } from "@/domain/message.ts";

/** Para onde o historico dos canais e copiado (servico de memoria). */
export interface MessageFeed {
	/** Maior seq que o destino ja tem do canal; 0 se nada chegou. */
	cursor(channelId: string): Promise<number>;
	/** Idempotente: mensagem que ja chegou (mesmo messageId) e ignorada. */
	send(messages: readonly StoredMessage[]): Promise<void>;
}
