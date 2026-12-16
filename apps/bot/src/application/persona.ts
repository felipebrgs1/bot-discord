import { MEMORY_GUIDANCE, MEMORY_LIMITS, memoryBlockText, type RepliedLine, type TurnParts, turnParts, turnText } from "@/domain/memory.ts";
import { DECISION_GUIDANCE } from "@/domain/verdict.ts";
import type { GroupProfile } from "./ports/group-profile.ts";
import type { Logger } from "./ports/logger.ts";
import type { MemoryStore } from "./ports/memory-store.ts";
import type { MessageStore } from "./ports/message-store.ts";
import type { SoulStore } from "./ports/soul-store.ts";
import type { TurnContext } from "./ports/turn-context.ts";

export interface Turn {
	channelId: string;
	authorId: string;
	authorName: string;
	/** A propria mensagem (ja gravada no historico) fica fora da conversa recente. */
	messageId: string;
	text: string;
	/** Mensagem a que esta responde (reply do Discord). */
	repliedTo?: RepliedLine;
	/** Ids de usuarios mencionados na mensagem do Discord. */
	mentionedIds?: readonly string[];
	/** Conversa a dois (painel): a sessao ja tem tudo, sem conversa recente. */
	direct?: boolean;
}

const RECENT_LIMIT = 15;
const QUERY_CONTEXT_LINES = 2;

const errorText = (err: unknown) => (err instanceof Error ? err.message : String(err));

/**
 * Prompt da sessao (soul + como usar a memoria + bloco do grupo + cartao do grupo
 * do servico: congelado na criacao da sessao) e cada turno em duas partes: a mensagem (quem fala) e o
 * contexto que vale so nele (bloco de quem fala + contexto recuperado + conversa recente).
 */
export class Persona {
	private readonly souls: SoulStore;
	private readonly memories: MemoryStore;
	private readonly messages: MessageStore;
	private readonly turnContext: TurnContext | undefined;
	private readonly groupProfile: GroupProfile | undefined;
	private readonly logger: Logger | undefined;
	/** Ultimo cartao bom de cada canal, para quando o servico estiver fora do ar. */
	private readonly lastGroupCard = new Map<string, string>();

	constructor(
		souls: SoulStore,
		memories: MemoryStore,
		messages: MessageStore,
		turnContext?: TurnContext,
		groupProfile?: GroupProfile,
		logger?: Logger,
	) {
		this.souls = souls;
		this.memories = memories;
		this.messages = messages;
		this.turnContext = turnContext;
		this.groupProfile = groupProfile;
		this.logger = logger;
	}

	async systemPromptFor(channelId: string): Promise<string> {
		const group = this.memories.read({ scope: "group", ownerId: channelId });
		const card = await this.groupCard(channelId);
		return [
			this.souls.bodyFor(channelId),
			MEMORY_GUIDANCE,
			DECISION_GUIDANCE,
			memoryBlockText("memória do grupo", group, MEMORY_LIMITS.group),
			card ? `[cartão do grupo, do serviço de memória]\n${card}` : "",
		]
			.filter(Boolean)
			.join("\n\n");
	}

	/** Cartao do servico; fora do ar usa o ultimo bom do canal, ou nenhum. */
	private async groupCard(channelId: string): Promise<string | undefined> {
		if (!this.groupProfile) return undefined;
		try {
			const card = (await this.groupProfile.profile(channelId))?.trim();
			if (card) this.lastGroupCard.set(channelId, card);
			else this.lastGroupCard.delete(channelId);
			return card || undefined;
		} catch (err) {
			this.logger?.warn(`cartão do grupo falhou canal=${channelId}: ${errorText(err)}`);
			return this.lastGroupCard.get(channelId);
		}
	}

	async turn(turn: Turn): Promise<TurnParts> {
		const memory = this.memories.read({ scope: "user", ownerId: turn.authorId });
		const recent = turn.direct
			? []
			: this.messages
					.latest(turn.channelId, RECENT_LIMIT + 1)
					.filter((m) => m.messageId !== turn.messageId)
					.slice(-RECENT_LIMIT);
		let retrievedContext: string | undefined;
		if (this.turnContext && !turn.direct) {
			try {
				retrievedContext = await this.turnContext.build({
					channelId: turn.channelId,
					authorId: turn.authorId,
					text: turn.text,
					...(turn.repliedTo?.body ? { repliedText: turn.repliedTo.body } : {}),
					...(turn.mentionedIds && turn.mentionedIds.length > 0 ? { mentionedIds: turn.mentionedIds } : {}),
					...(recent.length > 0
						? {
								recentMessageIds: recent.map((m) => m.messageId),
								recentTexts: recent.slice(-QUERY_CONTEXT_LINES).map((m) => `${m.fromBot ? "você" : m.authorName}: ${m.body}`),
							}
						: {}),
				});
			} catch (err) {
				this.logger?.warn(`contexto do turno falhou canal=${turn.channelId}: ${errorText(err)}`);
			}
		}
		return turnParts({ ...turn, memory, retrievedContext, recent });
	}

	/** Turno inteiro num texto so, para sessao de uma pergunta (sem conversa onde guardar). */
	async turnText(turn: Turn): Promise<string> {
		return turnText(await this.turn(turn));
	}
}
