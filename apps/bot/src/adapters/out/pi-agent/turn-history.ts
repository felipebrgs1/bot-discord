/**
 * O que a sessao reenvia ao modelo dos turnos que ja passaram.
 *
 * Problema: o pi reenvia a conversa inteira a cada chamada. O contexto de cada
 * turno (memoria de quem fala, conversa recente), as imagens e as saidas de
 * tool ficavam para sempre, e o custo de cada turno crescia com a idade da sessao.
 * Exemplo: a memoria da Ana (ate 1375 caracteres) ia de novo em todo turno
 * depois de cada fala dela; uma pagina lida pelo web_fetch, em todos os seguintes.
 * Solucao: so o turno atual vai inteiro. Dos passados fica a mensagem, a resposta
 * e o comeco de cada saida de tool.
 *
 * Roda no evento `context` do pi (antes de cada chamada ao modelo): a sessao
 * monta o contexto a partir do SessionManager, entao reescrever
 * `agent.state.messages` nao tem efeito.
 */

import type { ContextEvent, ExtensionFactory } from "@earendil-works/pi-coding-agent";

type AgentMessage = ContextEvent["messages"][number];

const CONTEXT_OPEN = "<contexto-do-turno>";
const CONTEXT_CLOSE = "</contexto-do-turno>";

/** Marca no lugar da imagem que ja foi respondida; o texto da mensagem fica. */
const IMAGE_PLACEHOLDER = "[imagem enviada antes]";

/** Quanto de cada saida de tool continua no historico depois do turno dela. */
export const PAST_TOOL_RESULT_MAX = 1200;

/** Texto do turno: o contexto, que so vale agora, num bloco marcado antes da mensagem. */
export function withTurnContext(context: string | undefined, text: string): string {
	const body = context?.trim();
	if (!body) return text;
	// A marca de fechamento so pode aparecer uma vez: e ela que delimita o corte.
	return `${CONTEXT_OPEN}\n${body.replaceAll(CONTEXT_CLOSE, "")}\n${CONTEXT_CLOSE}\n${text}`;
}

function withoutTurnContext(text: string): string {
	if (!text.startsWith(`${CONTEXT_OPEN}\n`)) return text;
	const close = `\n${CONTEXT_CLOSE}\n`;
	const end = text.indexOf(close);
	return end < 0 ? text : text.slice(end + close.length);
}

function cutToolOutput(text: string): string {
	if (text.length <= PAST_TOOL_RESULT_MAX) return text;
	return `${text.slice(0, PAST_TOOL_RESULT_MAX)}\n[saída cortada do histórico: mais ${text.length - PAST_TOOL_RESULT_MAX} caracteres]`;
}

function slim(message: AgentMessage): AgentMessage {
	if (message.role === "user") {
		if (typeof message.content === "string") return { ...message, content: withoutTurnContext(message.content) };
		return {
			...message,
			content: message.content.map((part) =>
				part.type === "image" ? { type: "text", text: IMAGE_PLACEHOLDER } : { ...part, text: withoutTurnContext(part.text) },
			),
		};
	}
	if (message.role === "toolResult") {
		return {
			...message,
			content: message.content.map((part) =>
				part.type === "image" ? { type: "text", text: IMAGE_PLACEHOLDER } : { ...part, text: cutToolOutput(part.text) },
			),
		};
	}
	return message;
}

/** Mensagens como vao ao modelo: o turno atual comeca na ultima mensagem de usuario. */
export function slimPastTurns(messages: readonly AgentMessage[]): AgentMessage[] {
	const current = messages.findLastIndex((m) => m.role === "user");
	return messages.map((m, i) => (i < current ? slim(m) : m));
}

/** Extensao do pi que aplica o corte antes de cada chamada ao modelo. */
export const turnHistoryExtension: ExtensionFactory = (pi) => {
	pi.on("context", (event) => ({ messages: slimPastTurns(event.messages) }));
};
