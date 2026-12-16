/**
 * Caso de uso: responder uma mensagem que disparou o bot.
 *
 * Fila FIFO por canal (1 em andamento + ate 8 esperando; o resto e
 * descartado, como no bot Go), cooldown por canal contado so de respostas
 * que deram certo, papel do autor, resposta quebrada em pedacos do Discord.
 */

import { cooldownRemaining } from "@/domain/cooldown.ts";
import type { ImageData } from "@/domain/image.ts";
import type { RepliedLine, TurnParts } from "@/domain/memory.ts";
import { splitMessage } from "@/domain/reply-split.ts";
import { roleOf } from "@/domain/roles.ts";
import type { ChatAgent } from "./ports/chat-agent.ts";
import type { Clock } from "./ports/clock.ts";
import type { Turn } from "./persona.ts";
import type { Logger } from "./ports/logger.ts";

export interface IncomingMessage {
	channelId: string;
	authorId: string;
	/** Nome de exibicao de quem fala. */
	authorName: string;
	messageId: string;
	text: string;
	images: readonly ImageData[];
	/** Mensagem a que esta responde (reply do Discord). */
	repliedTo?: RepliedLine;
	/** Ids de usuarios mencionados na mensagem (Discord). */
	mentionedIds?: readonly string[];
}

/** Onde a resposta vai parar; implementado pelo adapter de entrada. */
export interface ReplyTarget {
	whileWorking<T>(work: () => Promise<T>): Promise<T>;
	deliver(chunks: readonly string[]): Promise<void>;
	fail(message: string): Promise<void>;
}

export interface ReplySettings {
	cooldownMs: number;
	adminIds: readonly string[];
}

export interface ReplyDeps {
	agent: ChatAgent;
	clock: Clock;
	logger: Logger;
	settings: () => ReplySettings;
	/** Soul + memoria do grupo (Persona): vale na criacao da sessao do canal. */
	systemPromptFor: (channelId: string) => Promise<string>;
	/** Turno: a mensagem (quem fala) e o contexto que vale so nele: o que o bot sabe dela, conversa recente (Persona). */
	turn: (turn: Turn) => Promise<TurnParts> | TurnParts;
	/** Blocos que as tools guardaram para o canal durante o turno (vereditos); vao no fim da resposta. */
	appendix?: (channelId: string) => readonly string[];
	/** Decisao tomada antes do agente (questao de multipla escolha); nota que entra no turno. */
	prejudge?: (channelId: string, text: string) => Promise<string | null>;
}

const MAX_WAITING = 8;

interface Job {
	message: IncomingMessage;
	target: ReplyTarget;
}

const errorText = (err: unknown) => (err instanceof Error ? err.message : String(err));

export class ReplyToMessage {
	private readonly deps: ReplyDeps;
	private readonly waiting = new Map<string, Job[]>();
	private readonly running = new Map<string, Promise<void>>();
	private readonly lastReply = new Map<string, number>();

	constructor(deps: ReplyDeps) {
		this.deps = deps;
	}

	/** Enfileira; false quando a fila do canal esta cheia (mensagem descartada). */
	submit(message: IncomingMessage, target: ReplyTarget): boolean {
		const { channelId } = message;
		const queue = this.waiting.get(channelId) ?? [];
		if (this.running.has(channelId) && queue.length >= MAX_WAITING) return false;
		queue.push({ message, target });
		this.waiting.set(channelId, queue);
		if (!this.running.has(channelId)) {
			this.running.set(
				channelId,
				this.drain(channelId).finally(() => this.running.delete(channelId)),
			);
		}
		return true;
	}

	/** Resolve quando nenhum canal tem resposta em andamento. */
	async idle(): Promise<void> {
		while (this.running.size > 0) await Promise.all(this.running.values());
	}

	/** Descarta o que esta esperando; a resposta em andamento termina. */
	stop(): void {
		this.waiting.clear();
	}

	private async drain(channelId: string): Promise<void> {
		for (;;) {
			const job = this.waiting.get(channelId)?.shift();
			if (!job) return;
			await this.reply(job);
		}
	}

	private async reply({ message, target }: Job): Promise<void> {
		const { clock, logger, agent } = this.deps;
		const settings = this.deps.settings();
		const wait = cooldownRemaining(clock.now(), this.lastReply.get(message.channelId), settings.cooldownMs);
		if (wait > 0) await clock.sleep(wait);
		const role = roleOf(message.authorId, settings.adminIds);
		logger.info(`resposta canal=${message.channelId} role=${role} len=${message.text.length}`);
		try {
			// Sobra de turno que falhou nao pode colar nesta resposta.
			this.deps.appendix?.(message.channelId);
			const reply = await target.whileWorking(async () => {
				// Os dois podem consultar o servico de memoria: juntos e ja com o indicador de trabalho ligado.
				const [systemPrompt, turn] = await Promise.all([this.deps.systemPromptFor(message.channelId), this.deps.turn(message)]);
				const note = await this.deps.prejudge?.(message.channelId, message.text);
				return agent.ask({
					channelId: message.channelId,
					authorId: message.authorId,
					role,
					text: note ? `${turn.message}\n${note}` : turn.message,
					context: turn.context,
					images: message.images,
					source: "discord",
					systemPrompt,
				});
			});
			if (!reply.trim()) throw new Error("o modelo terminou sem texto de resposta");
			const answer = [reply, ...(this.deps.appendix?.(message.channelId) ?? [])].join("\n\n");
			logger.info(`resposta ok canal=${message.channelId} len=${answer.length}`);
			this.lastReply.set(message.channelId, clock.now());
			await target.deliver(splitMessage(answer));
		} catch (err) {
			logger.warn(`resposta ERRO canal=${message.channelId}: ${errorText(err)}`);
			await target.fail(`falhei aqui: ${errorText(err)}`);
		}
	}
}
