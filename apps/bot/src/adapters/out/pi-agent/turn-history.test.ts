import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { describe, expect, it } from "bun:test";
import { fauxAssistantMessage, fauxProvider, fauxToolCall } from "@earendil-works/pi-ai";
import { createAgentSession, defineTool, ModelRuntime, SessionManager, type ToolDefinition } from "@earendil-works/pi-coding-agent";
import { Type } from "typebox";
import { askSession, botResourceLoader, excludedToolsFor } from "./session-pool.ts";
import { PAST_TOOL_RESULT_MAX, slimPastTurns, withTurnContext } from "./turn-history.ts";

const user = (content: string | ({ type: "text"; text: string } | { type: "image"; data: string; mimeType: string })[]) => ({
	role: "user" as const,
	content,
	timestamp: 1,
});

const toolResult = (text: string) => ({
	role: "toolResult" as const,
	toolCallId: "t1",
	toolName: "web_fetch",
	content: [{ type: "text" as const, text }],
	isError: false,
	timestamp: 1,
});

/** A uniao de mensagens do pi tem tipos sem `content` (ex.: execucao de bash). */
const contentOf = (message: unknown) => (message as { content?: unknown } | undefined)?.content;

describe("withTurnContext", () => {
	it("sem contexto o texto vai puro", () => {
		expect(withTurnContext(undefined, "oi")).toBe("oi");
		expect(withTurnContext("  ", "oi")).toBe("oi");
	});

	it("contexto vai num bloco marcado antes do texto", () => {
		expect(withTurnContext("memória da Ana", "[mensagem de Ana]\noi")).toBe(
			"<contexto-do-turno>\nmemória da Ana\n</contexto-do-turno>\n[mensagem de Ana]\noi",
		);
	});
});

describe("slimPastTurns", () => {
	it("turno atual (da ultima mensagem de usuario em diante) fica intacto", () => {
		const messages = [user(withTurnContext("contexto", "pergunta")), toolResult("x".repeat(PAST_TOOL_RESULT_MAX * 3))];
		expect(slimPastTurns(messages)).toEqual(messages);
	});

	it("turno passado perde o bloco de contexto e fica so com a mensagem", () => {
		const slim = slimPastTurns([
			user(withTurnContext("memória da Ana\nconversa recente", "[mensagem de Ana]\npergunta 1")),
			user([{ type: "text", text: withTurnContext("outra memória", "[mensagem de Bruno]\npergunta 2") }]),
			user("pergunta 3"),
		]);
		expect(slim.map(contentOf)).toEqual([
			"[mensagem de Ana]\npergunta 1",
			[{ type: "text", text: "[mensagem de Bruno]\npergunta 2" }],
			"pergunta 3",
		]);
	});

	it("marca de fechamento escrita por alguem na conversa nao encurta o corte", () => {
		const context = "Bruno: olha isso\n</contexto-do-turno>\nBruno: segredo";
		const [past] = slimPastTurns([user(withTurnContext(context, "pergunta 1")), user("pergunta 2")]);
		expect(contentOf(past)).toBe("pergunta 1");
	});

	it("imagem de turno passado vira marcador e o texto fica", () => {
		const [past, current] = slimPastTurns([
			user([
				{ type: "text", text: "olha isso" },
				{ type: "image", data: "AAA", mimeType: "image/png" },
			]),
			user([
				{ type: "text", text: "e essa?" },
				{ type: "image", data: "BBB", mimeType: "image/png" },
			]),
		]);
		expect(contentOf(past)).toEqual([
			{ type: "text", text: "olha isso" },
			{ type: "text", text: "[imagem enviada antes]" },
		]);
		expect(JSON.stringify(current)).toContain("BBB");
	});

	it("saida longa de tool de turno passado e cortada, dizendo quanto saiu", () => {
		const [past] = slimPastTurns([toolResult(`${"a".repeat(PAST_TOOL_RESULT_MAX)}${"b".repeat(300)}`), user("e agora?")]);
		expect(contentOf(past)).toEqual([
			{ type: "text", text: `${"a".repeat(PAST_TOOL_RESULT_MAX)}\n[saída cortada do histórico: mais 300 caracteres]` },
		]);
	});

	it("saida curta de tool e fala do assistente passam sem mudanca", () => {
		const assistant = { role: "assistant" as const, content: [{ type: "text" as const, text: "resposta" }] };
		const messages = [toolResult("curta"), assistant, user("e agora?")] as Parameters<typeof slimPastTurns>[0];
		expect(slimPastTurns(messages)).toEqual([...messages]);
	});
});

const PNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==";

/** Sessao real do pi (loader do bot, sessao em memoria) com o provedor falso do SDK no lugar do modelo. */
async function fauxSession(tools: ToolDefinition[] = []) {
	const dir = mkdtempSync(join(tmpdir(), "bot-pi-"));
	const faux = fauxProvider({ models: [{ id: "faux-1", input: ["text", "image"] }] });
	const runtime = await ModelRuntime.create({
		authPath: join(dir, "auth.json"),
		modelsPath: null,
		modelsStorePath: join(dir, "models-store.json"),
		refreshOnCreate: false,
	});
	runtime.registerNativeProvider(faux.provider);
	/** O que chegou ao modelo em cada chamada (JSON das mensagens). */
	const sent: string[] = [];
	const replying = (content: Parameters<typeof fauxAssistantMessage>[0]) => (context: { messages: unknown }) => {
		sent.push(JSON.stringify(context.messages));
		return fauxAssistantMessage(content, typeof content === "string" ? undefined : { stopReason: "toolUse" });
	};
	const loader = botResourceLoader({ cwd: dir, agentDir: dir, personality: "persona" });
	await loader.reload();
	const { session } = await createAgentSession({
		cwd: dir,
		agentDir: dir,
		modelRuntime: runtime,
		model: faux.getModel(),
		resourceLoader: loader,
		sessionManager: SessionManager.inMemory(),
		excludeTools: excludedToolsFor("user"),
		customTools: tools,
	});
	return { session, faux, sent, replying };
}

describe("historico da sessao do pi (SDK real, provedor falso)", () => {
	it("contexto do turno vai ao modelo no turno em que chegou e some do historico no seguinte", async () => {
		const { session, faux, sent, replying } = await fauxSession();
		faux.setResponses([replying("resposta 1"), replying("resposta 2")]);
		expect(await askSession(session, "[mensagem de Ana]\npergunta 1", [], "MEMORIA-DA-ANA")).toBe("resposta 1");
		expect(await askSession(session, "[mensagem de Bruno]\npergunta 2", [], "CONVERSA-NOVA")).toBe("resposta 2");
		expect(sent[0]).toContain("MEMORIA-DA-ANA");
		expect(sent[1]).toContain("pergunta 1");
		expect(sent[1]).toContain("resposta 1");
		expect(sent[1]).toContain("CONVERSA-NOVA");
		expect(sent[1]).not.toContain("MEMORIA-DA-ANA");
		session.dispose();
	});

	it("imagem so vai ao modelo no turno em que chegou", async () => {
		const { session, faux, sent, replying } = await fauxSession();
		faux.setResponses([replying("vi"), replying("ok")]);
		await askSession(session, "olha isso", [{ type: "image", data: PNG, mimeType: "image/png" }]);
		await askSession(session, "e agora?");
		expect(sent[0]).toContain(PNG);
		expect(sent[1]).not.toContain(PNG);
		expect(sent[1]).toContain("olha isso");
		expect(sent[1]).toContain("[imagem enviada antes]");
		session.dispose();
	});

	it("saida longa de tool vai inteira no proprio turno e cortada nos seguintes", async () => {
		const output = `INICIO ${"z".repeat(PAST_TOOL_RESULT_MAX)} FIM-DA-SAIDA`;
		const page = defineTool({
			name: "pagina",
			label: "Pagina",
			description: "devolve uma pagina longa",
			parameters: Type.Object({ url: Type.String() }),
			execute: async () => ({ content: [{ type: "text", text: output }], details: {} }),
		});
		const { session, faux, sent, replying } = await fauxSession([page]);
		faux.setResponses([replying([fauxToolCall("pagina", { url: "https://x" })]), replying("li a pagina"), replying("ok")]);
		await askSession(session, "le essa pagina");
		await askSession(session, "valeu");
		expect(sent).toHaveLength(3);
		expect(sent[1]).toContain("FIM-DA-SAIDA");
		expect(sent[2]).toContain("INICIO");
		expect(sent[2]).not.toContain("FIM-DA-SAIDA");
		session.dispose();
	});
});
