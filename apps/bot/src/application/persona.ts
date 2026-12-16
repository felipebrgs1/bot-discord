import { MEMORY_GUIDANCE, MEMORY_LIMITS, memoryBlockText, type RepliedLine, type TurnParts, turnParts, turnText } from "@/domain/memory.ts";
import { DECISION_GUIDANCE } from "@/domain/verdict.ts";
import type { MemoryStore } from "./ports/memory-store.ts";
import type { MessageStore } from "./ports/message-store.ts";
import type { SoulStore } from "./ports/soul-store.ts";

export interface Turn {
	channelId: string;
	authorId: string;
	authorName: string;
	/** A propria mensagem (ja gravada no historico) fica fora da conversa recente. */
	messageId: string;
	text: string;
	/** Mensagem a que esta responde (reply do Discord). */
	repliedTo?: RepliedLine;
	/** Conversa a dois (painel): a sessao ja tem tudo, sem conversa recente. */
	direct?: boolean;
}

const RECENT_LIMIT = 15;

/**
 * Prompt da sessao (soul + como usar a memoria + bloco do grupo: congelado na
 * criacao da sessao) e cada turno em duas partes: a mensagem (quem fala) e o
 * contexto que vale so nele (bloco de quem fala + conversa recente).
 */
export class Persona {
	private readonly souls: SoulStore;
	private readonly memories: MemoryStore;
	private readonly messages: MessageStore;

	constructor(souls: SoulStore, memories: MemoryStore, messages: MessageStore) {
		this.souls = souls;
		this.memories = memories;
		this.messages = messages;
	}

	systemPromptFor(channelId: string): string {
		const group = this.memories.read({ scope: "group", ownerId: channelId });
		return [this.souls.bodyFor(channelId), MEMORY_GUIDANCE, DECISION_GUIDANCE, memoryBlockText("memória do grupo", group, MEMORY_LIMITS.group)]
			.filter(Boolean)
			.join("\n\n");
	}

	turn(turn: Turn): TurnParts {
		const memory = this.memories.read({ scope: "user", ownerId: turn.authorId });
		const recent = turn.direct
			? []
			: this.messages
					.latest(turn.channelId, RECENT_LIMIT + 1)
					.filter((m) => m.messageId !== turn.messageId)
					.slice(-RECENT_LIMIT);
		return turnParts({ ...turn, memory, recent });
	}

	/** Turno inteiro num texto so, para sessao de uma pergunta (sem conversa onde guardar). */
	turnText(turn: Turn): string {
		return turnText(this.turn(turn));
	}
}
