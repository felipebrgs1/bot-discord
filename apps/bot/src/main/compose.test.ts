import { describe, expect, it } from "bun:test";
import { EventEmitter } from "node:events";
import { mkdtempSync, readdirSync, writeFileSync } from "node:fs";
import type { IncomingMessage, ServerResponse } from "node:http";
import { tmpdir } from "node:os";
import { join } from "node:path";
import type { AgentSession } from "@earendil-works/pi-coding-agent";
import type { WorkerFactory } from "@/adapters/out/pi-agent/pi-sub-agents.ts";
import type { SessionFactory } from "@/adapters/out/pi-agent/session-pool.ts";
import { compose } from "./compose.ts";

const fakeSessions: SessionFactory = {
	async create() {
		return {
			prompt: async () => undefined,
			waitForIdle: async () => undefined,
			getLastAssistantText: () => "resposta do agente",
			getSessionStats: () => ({ tokens: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0 }, cost: 0 }),
			dispose: () => undefined,
		} as unknown as AgentSession;
	},
	dispose: () => undefined,
};

/** Planejador (sem tools) devolve 2 tarefas; workers devolvem um relatorio. */
const workerCalls: [string, boolean][] = [];
const fakeWorkers: WorkerFactory = {
	async create(_conversationId, _instructions, tools) {
		let asked = "";
		return {
			prompt: async (text: string) => {
				asked = text;
				workerCalls.push([text, tools]);
			},
			waitForIdle: async () => undefined,
			getLastAssistantText: () => (tools ? `relatorio ${asked}` : '{"tasks": ["A", "B"]}'),
			getSessionStats: () => ({ tokens: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0 }, cost: 0 }),
			dispose: () => undefined,
		} as unknown as AgentSession;
	},
	dispose: () => undefined,
};

const noNetwork = (async () => {
	throw new Error("sem rede no teste");
}) as unknown as typeof fetch;

/** Raiz temporaria com personality.md (obrigatorio na montagem). */
function rootWith(personality: string | undefined): string {
	const root = mkdtempSync(join(tmpdir(), "bot-root-"));
	if (personality !== undefined) writeFileSync(join(root, "personality.md"), personality);
	return root;
}

function build(env: Record<string, string> = {}, root = rootWith("sou um bot")) {
	return compose({ dbPath: ":memory:", root, webDir: join(root, "dist"), cwd: "/tmp", env, sessionFactory: fakeSessions, workerFactory: fakeWorkers, http: noNetwork });
}

function call(handler: (req: IncomingMessage, res: ServerResponse) => void, method: string, url: string, body?: unknown): Promise<string> {
	return new Promise((resolve) => {
		const req = Object.assign(new EventEmitter(), { method, url, headers: {} }) as unknown as IncomingMessage;
		let raw = "";
		const res = {
			headersSent: false,
			writeHead: () => undefined,
			setHeader: () => undefined,
			write: (c: string) => void (raw += c),
			end: (d?: unknown) => resolve(raw + (typeof d === "string" ? d : "")),
		} as unknown as ServerResponse;
		handler(req, res);
		if (body !== undefined) req.emit("data", JSON.stringify(body));
		req.emit("end");
	});
}

describe("compose: AGENT_MODEL", () => {
	it("formato sem provider/ impede subir", () => {
		expect(() => build({ AGENT_MODEL: "gpt-6-luna" })).toThrow("AGENT_MODEL");
	});

	it("vira o modelo mostrado no painel", async () => {
		const app = build({ AGENT_MODEL: "openai-codex/gpt-6-luna" });
		const meta = JSON.parse(await call(app.panelHandler(), "GET", "/api/meta")) as { model: string };
		expect(meta.model).toBe("openai-codex/gpt-6-luna");
	});
});

describe("compose", () => {
	it("chat do painel passa pelo agente, grava historico e metrica no SQLite", async () => {
		const app = build();
		const handler = app.panelHandler();
		const sse = await call(handler, "POST", "/api/chat/sessions/s1/messages", { content: "oi" });
		expect(sse).toContain("event: done");
		expect(sse).toContain("resposta do agente");
		const history = JSON.parse(await call(handler, "GET", "/api/chat/sessions/s1/messages")) as { messages: { content: string }[] };
		expect(history.messages.map((m) => m.content)).toEqual(["oi", "resposta do agente"]);
		const metrics = JSON.parse(await call(handler, "GET", "/api/metrics")) as { summary: { requests: number } };
		expect(metrics.summary.requests).toBe(1);
		app.db.close();
	});

	it("sem CHAT_API_KEY nem OPENCODE_API_KEY o bot sobe normalmente e nao ha laco de revisao de memoria", async () => {
		const discord = fakeDiscord([]);
		const root = rootWith("sou um bot");
		const urls: string[] = [];
		const http = (async (url: string | URL | Request) => {
			urls.push(String(url));
			throw new Error("sem rede no teste");
		}) as unknown as typeof fetch;
		const app = compose({
			dbPath: ":memory:",
			root,
			webDir: join(root, "dist"),
			cwd: "/tmp",
			env: { DISCORD_TOKEN: "tok", DASHBOARD_PORT: "0" },
			sessionFactory: fakeSessions,
			workerFactory: fakeWorkers,
			http,
			discordClient: discord.client as never,
		});
		const stop = await app.start();
		await stop();
		expect(discord.logins()).toBe(1);
		expect(urls).toEqual([]);
		expect(app.log.after(0, 1000).entries.some((l) => l.msg.includes("consolidação"))).toBe(false);
	});

	it("com BRAIN_URL: o tick manda o historico dos canais ao servico de memoria e search_history busca nele", async () => {
		const root = rootWith("sou um bot");
		const calls: { path: string; auth: string | undefined; body: unknown }[] = [];
		const http = (async (url: string | URL | Request, init?: RequestInit) => {
			const path = new URL(String(url)).pathname;
			const auth = (init?.headers as Record<string, string> | undefined)?.["Authorization"];
			calls.push({ path, auth, body: init?.body ? JSON.parse(String(init.body)) : undefined });
			if (path.endsWith("/cursor")) return new Response(JSON.stringify({ seq: 0 }));
			if (path === "/v1/messages") return new Response(JSON.stringify({ stored: 1, episodes: 0 }));
			if (path === "/v1/members/facts/search") {
				return new Response(
					JSON.stringify({
						subject_id: "u2",
						display_name: "Bruno",
						facts: [
							{
								id: "f1",
								kind: "opiniao",
								statement: "Bruno acha Elden Ring difícil demais.",
								source: "self",
								evidence: ["m1"],
								observed_at: "2026-11-03T22:14:00Z",
							},
						],
					}),
				);
			}
			return new Response(
				JSON.stringify({
					hits: [{ started_at: "2026-09-18T22:10:00Z", ended_at: "2026-09-18T22:11:00Z", transcript: "Bruno: ficou puto no Valorant", score: 1 }],
				}),
			);
		}) as typeof fetch;
		const app = compose({
			dbPath: ":memory:",
			root,
			webDir: join(root, "dist"),
			cwd: "/tmp",
			env: { BRAIN_URL: "http://brain.test:8000", BRAIN_API_KEY: "chave-do-servico" },
			sessionFactory: fakeSessions,
			workerFactory: fakeWorkers,
			http,
		});
		app.config.set("discord", { guild_id: "g1", channel_ids: ["c1"], admin_ids: [] });
		app.db
			.prepare("INSERT INTO messages (channel_id, author_id, author_name, message_id, body) VALUES ('c1', 'u2', 'Bruno', 'm1', 'ficou puto no Valorant');")
			.run();
		await app.memoryFeed?.tick();
		const sent = calls.find((c) => c.path === "/v1/messages");
		expect(sent?.auth).toBe("Bearer chave-do-servico");
		expect((sent?.body as { messages: { message_id: string }[] }).messages.map((m) => m.message_id)).toEqual(["m1"]);
		const tool = app.tools("c1").find((t) => t.name === "search_history");
		const result = await tool?.execute("t", { query: "raiva no jogo de tiro" } as never, undefined as never, undefined as never, {} as never);
		const first = result?.content[0];
		expect(first?.type === "text" ? first.text : "").toBe("• conversa de 2026-09-18 22:10 a 22:11:\n   │ Bruno: ficou puto no Valorant");
		const aboutTool = app.tools("c1").find((t) => t.name === "about_member");
		expect(aboutTool).toBeDefined();
		const aboutRes = await aboutTool?.execute("t", { person: "Bruno", query: "Elden Ring" } as never, undefined as never, undefined as never, {} as never);
		const aboutFirst = aboutRes?.content[0];
		expect(aboutFirst?.type === "text" ? aboutFirst.text : "").toBe("opinião:\n- Bruno acha Elden Ring difícil demais. (2026-11-03)");
		app.db.close();
	});

	it("com BRAIN_URL: contexto do turno no Discord chega do /v1/context com mencoes e cai para o bloco se o servico falhar", async () => {
		const handlers: Record<string, (m: unknown) => void> = {};
		const client = {
			...fakeDiscord([]).client,
			once: (e: string, h: (m: unknown) => void) => void (handlers[e] = h),
			on: (e: string, h: (m: unknown) => void) => void (handlers[e] = h),
			guilds: { fetch: async () => ({ commands: { set: async () => undefined } }) },
		};
		const contextCalls: unknown[] = [];
		const http = (async (url: string | URL | Request, init?: RequestInit) => {
			const path = new URL(String(url)).pathname;
			if (path === "/v1/context") {
				contextCalls.push(JSON.parse(String(init?.body)));
				return new Response(
					JSON.stringify({
						context: "[perfil de Bruno, citado na mensagem]\nLargou Elden Ring no segundo chefe.",
						sections: [{ kind: "mentioned_profile", chars: 73 }],
					}),
				);
			}
			return new Response("{}", { status: 404 });
		}) as typeof fetch;
		const seenPrompts: string[] = [];
		const recording: SessionFactory = {
			async create() {
				return {
					prompt: async (text: string) => void seenPrompts.push(text),
					waitForIdle: async () => undefined,
					getLastAssistantText: () => "não vai gostar não",
					getSessionStats: () => ({ tokens: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0 }, cost: 0 }),
					dispose: () => undefined,
				} as unknown as AgentSession;
			},
			dispose: () => undefined,
		};
		const root = rootWith("sou um bot");
		const app = compose({
			dbPath: ":memory:",
			root,
			webDir: join(root, "dist"),
			cwd: "/tmp",
			env: { DISCORD_TOKEN: "tok", DASHBOARD_PORT: "0", BRAIN_URL: "http://brain.test:8000", BRAIN_API_KEY: "chave-do-servico" },
			sessionFactory: recording,
			workerFactory: fakeWorkers,
			http,
			discordClient: client as never,
		});
		app.config.set("discord", { guild_id: "g1", channel_ids: ["c1"], admin_ids: [] });
		const stop = await app.start();
		handlers["clientReady"]?.({ user: { id: "bot", tag: "bot#1" } });
		const users = new Map([
			["bot", { id: "bot", bot: true }],
			["u2", { id: "u2", bot: false }],
		]);
		const replies: string[] = [];
		handlers["messageCreate"]?.({
			id: "m1",
			guildId: "g1",
			channelId: "c1",
			author: { id: "u1", username: "ana", bot: false, system: false },
			webhookId: null,
			content: "<@bot> o <@u2> vai gostar desse soulslike?",
			cleanContent: "@bot o @Bruno vai gostar desse soulslike?",
			mentions: { users, has: (id: string) => users.has(id) },
			attachments: new Map(),
			stickers: new Map(),
			reply: async (text: string) => void replies.push(text),
			channel: { messages: { cache: new Map() }, sendTyping: async () => undefined, send: async () => undefined },
		});
		await new Promise((r) => setTimeout(r, 50));
		await stop();
		expect(contextCalls).toEqual([
			{
				channel_id: "c1",
				author_id: "u1",
				text: "@bot o @Bruno vai gostar desse soulslike?",
				mentioned_ids: ["u2"],
			},
		]);
		expect(seenPrompts[0]).toContain("[perfil de Bruno, citado na mensagem]\nLargou Elden Ring no segundo chefe.");
		expect(replies).toEqual(["não vai gostar não"]);
	});

	it("sem BRAIN_URL nao ha envio a memoria e search_history busca so no SQLite", async () => {
		const app = build();
		expect(app.memoryFeed).toBeUndefined();
		const tool = app.tools("c1").find((t) => t.name === "search_history");
		const result = await tool?.execute("t", { query: "valorant" } as never, undefined as never, undefined as never, {} as never);
		const first = result?.content[0];
		expect(first?.type === "text" ? first.text : "").toBe("(nada encontrado no histórico)");
		app.db.close();
	});

	it("BRAIN_URL sem BRAIN_API_KEY impede subir", () => {
		expect(() => build({ BRAIN_URL: "http://brain.test:8000" })).toThrow("BRAIN_URL definido sem BRAIN_API_KEY");
	});

	it("/swarm do admin no painel roda planejador e workers e registra metrica swarm", async () => {
		const app = build();
		app.config.set("discord.admin_ids", ["dono"]);
		app.config.set("dashboard.web_user_id", "dono");
		workerCalls.length = 0;
		const handler = app.panelHandler();
		const sse = await call(handler, "POST", "/api/chat/sessions/s1/messages", { content: "/swarm compara A e B" });
		expect(sse).toContain("event: done");
		expect(workerCalls).toEqual([
			["compara A e B", false],
			["A", true],
			["B", true],
		]);
		const metrics = JSON.parse(await call(handler, "GET", "/api/metrics")) as { models: { operation: string; requests: number }[] };
		expect(metrics.models.find((m) => m.operation === "swarm")?.requests).toBe(3);
		app.db.close();
	});

	it("config do painel persiste no SQLite", async () => {
		const app = build();
		await call(app.panelHandler(), "PUT", "/api/config/discord", { guild_id: "g-x" });
		expect(app.config.all().discord.guild_id).toBe("g-x");
		app.db.close();
	});

	it("conversa recebe as 10 tools do bot", () => {
		const app = build();
		expect(app.tools("c1").map((t) => t.name)).toEqual([
			"web_search",
			"web_fetch",
			"download_media",
			"generate_image",
			"search_history",
			"memory",
			"lista",
			"magnet",
			"choose",
			"yes_or_no",
		]);
		app.db.close();
	});

	it("generate_image (conversa) usa so o OpenRouter, com a chave e o modelo do /gerar, e larga a imagem no outbox da raiz", async () => {
		const root = rootWith("sou um bot");
		const calls: string[] = [];
		const http = (async (url: string | URL | Request, init?: RequestInit) => {
			const model = String((JSON.parse(String(init?.body)) as { model: unknown }).model);
			calls.push(`${String(url)} ${(init?.headers as Record<string, string>)["Authorization"]} ${model}`);
			return new Response(JSON.stringify({ data: [{ b64_json: "aW1n", media_type: "image/png" }] }));
		}) as typeof fetch;
		const app = compose({
			dbPath: ":memory:",
			root,
			webDir: join(root, "dist"),
			cwd: "/tmp",
			env: { OPENROUTER_API_KEY: "or-k" },
			sessionFactory: fakeSessions,
			workerFactory: fakeWorkers,
			http,
		});
		const tool = app.tools("c1").find((t) => t.name === "generate_image");
		const result = await tool?.execute("t", { prompt: "gato" } as never, undefined as never, undefined as never, {} as never);
		const first = result?.content[0];
		expect(first?.type === "text" ? first.text : "").toStartWith("ok:");
		expect(calls).toEqual(["https://openrouter.ai/api/v1/images Bearer or-k inclusionai/ming-image-0.1-design"]);
		expect(readdirSync(join(root, "outbox", "c1"))).toHaveLength(1);
		app.db.close();
	});

	it("/gerar usa o OpenRouter com a chave e o ming-image por padrao e larga a imagem no outbox da raiz", async () => {
		const root = rootWith("sou um bot");
		const calls: string[] = [];
		const http = (async (url: string | URL | Request, init?: RequestInit) => {
			const model = String((JSON.parse(String(init?.body)) as { model: unknown }).model);
			calls.push(`${String(url)} ${(init?.headers as Record<string, string>)["Authorization"]} ${model}`);
			return new Response(JSON.stringify({ data: [{ b64_json: "aW1n", media_type: "image/png" }] }));
		}) as typeof fetch;
		const app = compose({
			dbPath: ":memory:",
			root,
			webDir: join(root, "dist"),
			cwd: "/tmp",
			env: { OPENROUTER_API_KEY: "or-k" },
			sessionFactory: fakeSessions,
			workerFactory: fakeWorkers,
			http,
		});
		expect((await app.drawing.create("gato", "c1")).ok).toBe(true);
		expect(calls).toEqual(["https://openrouter.ai/api/v1/images Bearer or-k inclusionai/ming-image-0.1-design"]);
		expect(readdirSync(join(root, "outbox", "c1"))).toHaveLength(1);
		app.db.close();
	});

	it("/gerar prepara o prompt num worker sem tools, com o contexto do canal", async () => {
		const app = build();
		workerCalls.length = 0;
		const prompt = await app.prompting.write({ channelId: "c1", authorId: "u1", authorName: "ana", messageId: "m1", text: "imagem do grupo" });
		expect(prompt).toBe('{"tasks": ["A", "B"]}');
		expect(workerCalls).toEqual([[expect.stringContaining("imagem do grupo"), false]]);
		app.db.close();
	});

	it("OPENROUTER_IMAGE_MODEL troca o modelo do /gerar", async () => {
		const models: string[] = [];
		const http = (async (_url: string | URL | Request, init?: RequestInit) => {
			models.push(String((JSON.parse(String(init?.body)) as { model: unknown }).model));
			return new Response("{}");
		}) as typeof fetch;
		const root = rootWith("sou um bot");
		const app = compose({
			dbPath: ":memory:",
			root,
			webDir: join(root, "dist"),
			cwd: "/tmp",
			env: { OPENROUTER_API_KEY: "or-k", OPENROUTER_IMAGE_MODEL: "black-forest-labs/flux.2-pro" },
			sessionFactory: fakeSessions,
			workerFactory: fakeWorkers,
			http,
		});
		await app.drawing.create("gato", "c1");
		expect(models).toEqual(["black-forest-labs/flux.2-pro"]);
		app.db.close();
	});

	it("web_search usa o Tavily e cai para o Firecrawl quando o Tavily falha", async () => {
		const root = rootWith("sou um bot");
		const auth: string[] = [];
		const http = (async (url: string | URL | Request, init?: RequestInit) => {
			auth.push(`${String(url)} ${(init?.headers as Record<string, string>)["Authorization"]}`);
			if (String(url).includes("tavily")) return new Response("{}", { status: 432 });
			return new Response(JSON.stringify({ success: true, data: { web: [{ title: "Vasco", url: "https://v" }] } }));
		}) as typeof fetch;
		const app = compose({
			dbPath: ":memory:",
			root,
			webDir: join(root, "dist"),
			cwd: "/tmp",
			env: { TAVILY_API_KEY: "tvly-k", FIRECRAWL_API_KEY: "fc-k" },
			sessionFactory: fakeSessions,
			workerFactory: fakeWorkers,
			http,
		});
		const tool = app.tools("c1").find((t) => t.name === "web_search");
		const result = await tool?.execute("t", { query: "vasco" } as never, undefined as never, undefined as never, {} as never);
		const first = result?.content[0];
		expect(first?.type === "text" ? first.text : "").toContain("1. Vasco");
		expect(auth).toEqual(["https://api.tavily.com/search Bearer tvly-k", "https://api.firecrawl.dev/v2/search Bearer fc-k"]);
		app.db.close();
	});

	it("web_search sem chave configurada avisa qual variavel falta", async () => {
		const app = build();
		const tool = app.tools("c1").find((t) => t.name === "web_search");
		const result = await tool?.execute("t", { query: "vasco" } as never, undefined as never, undefined as never, {} as never);
		const first = result?.content[0];
		expect(first?.type === "text" ? first.text : "").toBe(
			"erro na pesquisa: nenhum buscador configurado (TAVILY_API_KEY ou FIRECRAWL_API_KEY)",
		);
		app.db.close();
	});

	it("yes_or_no consulta o TypeSafe com a TYPESAFE_API_KEY", async () => {
		const root = rootWith("sou um bot");
		const auth: string[] = [];
		const http = (async (url: string | URL | Request, init?: RequestInit) => {
			auth.push(`${String(url)} ${(init?.headers as Record<string, string>)["Authorization"]}`);
			return new Response(JSON.stringify({ answers: { verdict: { type: "noul", noul: 0.82 } } }));
		}) as typeof fetch;
		const app = compose({
			dbPath: ":memory:",
			root,
			webDir: join(root, "dist"),
			cwd: "/tmp",
			env: { TYPESAFE_API_KEY: "ts-k" },
			sessionFactory: fakeSessions,
			workerFactory: fakeWorkers,
			http,
		});
		const tool = app.tools("c1").find((t) => t.name === "yes_or_no");
		const result = await tool?.execute("t", { question: "Gym today?" } as never, undefined as never, undefined as never, {} as never);
		const first = result?.content[0];
		expect(first?.type === "text" ? first.text : "").toContain("veredito: sim (82%)");
		expect(auth).toEqual(["https://api.typesafe.ai/v1/systemone Bearer ts-k"]);
		app.db.close();
	});

	it("/recomendar le a biblioteca na Steam com a STEAM_API_KEY e pede a recomendacao a um worker sem tools", async () => {
		const root = rootWith("sou um bot");
		const urls: string[] = [];
		const http = (async (url: string | URL | Request) => {
			urls.push(String(url));
			return new Response(JSON.stringify({ response: { game_count: 1, games: [{ name: "Factorio", playtime_forever: 6000 }] } }));
		}) as typeof fetch;
		const app = compose({
			dbPath: ":memory:",
			root,
			webDir: join(root, "dist"),
			cwd: "/tmp",
			env: { STEAM_API_KEY: "st-k" },
			sessionFactory: fakeSessions,
			workerFactory: fakeWorkers,
			http,
		});
		workerCalls.length = 0;
		const text = await app.recommending.run({ channelId: "c1", authorName: "ana", profileUrl: "https://steamcommunity.com/profiles/76561198086288456" });
		expect(text).toBe('{"tasks": ["A", "B"]}');
		expect(urls).toEqual([expect.stringContaining("api.steampowered.com/IPlayerService/GetOwnedGames/v1/?key=st-k&steamid=76561198086288456")]);
		expect(workerCalls).toEqual([[expect.stringContaining("- Factorio: 100 h"), false]]);
		app.db.close();
	});

	it("/recomendar sem STEAM_API_KEY avisa qual variavel falta", async () => {
		const app = build();
		expect(await app.recommending.run({ channelId: "c1", authorName: "ana", profileUrl: "https://steamcommunity.com/id/ana" })).toBe(
			"erro: Steam não configurada (STEAM_API_KEY)",
		);
		app.db.close();
	});

	it("choose sem TYPESAFE_API_KEY avisa qual variavel falta", async () => {
		const app = build();
		const tool = app.tools("c1").find((t) => t.name === "choose");
		const result = await tool?.execute("t", { question: "q", options: ["a", "b"] } as never, undefined as never, undefined as never, {} as never);
		const first = result?.content[0];
		expect(first?.type === "text" ? first.text : "").toBe("erro: decisão não configurada (TYPESAFE_API_KEY)");
		app.db.close();
	});

	it("personalidade vem do personality.md da raiz e e relida a cada chamada", () => {
		const root = rootWith("sou o elmatadore\n");
		const app = build({}, root);
		expect(app.personality()).toBe("sou o elmatadore");
		writeFileSync(join(root, "personality.md"), "mudei");
		expect(app.personality()).toBe("mudei");
		app.db.close();
	});

	it("banco novo: soul padrao comeca vazia, a base e o personality.md", async () => {
		const app = build();
		const form = JSON.parse(await call(app.panelHandler(), "GET", "/api/config/discord")) as { personality: string };
		expect(form.personality).toBe("");
		app.db.close();
	});

	it("sem personality.md ou com ele vazio a montagem falha", () => {
		expect(() => build({}, rootWith(undefined))).toThrow("personality.md");
		expect(() => build({}, rootWith("  \n"))).toThrow("personality.md");
	});

	it("sem DISCORD_TOKEN nao sobe", async () => {
		const app = build();
		await expect(app.start()).rejects.toThrow("DISCORD_TOKEN não definido");
		app.db.close();
	});

	/** Cliente Discord falso: conta logins e registra a ordem com o painel. */
	function fakeDiscord(ordem: string[]) {
		let logins = 0;
		const client = {
			once: () => undefined,
			on: () => undefined,
			login: async () => {
				logins++;
				ordem.push("login");
			},
			destroy: () => undefined,
		};
		return { client, logins: () => logins };
	}

	it("sobe o painel antes de logar no Discord", async () => {
		const ordem: string[] = [];
		const discord = fakeDiscord(ordem);
		const root = rootWith("sou um bot");
		const app = compose({
			dbPath: ":memory:",
			root,
			webDir: join(root, "dist"),
			cwd: "/tmp",
			env: { DISCORD_TOKEN: "tok", DASHBOARD_PORT: "8080" },
			sessionFactory: fakeSessions,
			workerFactory: fakeWorkers,
			http: noNetwork,
			discordClient: discord.client as never,
			startPanel: async () => {
				ordem.push("painel");
				return { close: (cb?: () => void) => cb?.() } as never;
			},
		});
		const stop = await app.start();
		await stop();
		expect(ordem).toEqual(["painel", "login"]);
	});

	it("cutucao: canal da allowlist parado ha 30 min recebe pelo Discord a fala de um worker sem tools", async () => {
		const sent: [string, string][] = [];
		const client = {
			...fakeDiscord([]).client,
			channels: {
				fetch: async (id: string) => ({ isSendable: () => true, send: async (text: string) => void sent.push([id, text]) }),
			},
		};
		const root = rootWith("sou um bot");
		const app = compose({
			dbPath: ":memory:",
			root,
			webDir: join(root, "dist"),
			cwd: "/tmp",
			env: {},
			sessionFactory: fakeSessions,
			workerFactory: fakeWorkers,
			http: noNetwork,
			discordClient: client as never,
		});
		app.config.set("discord", { channel_ids: ["c1"] });
		// Sem horario de silencio: o teste nao depende da hora em que roda.
		app.config.set("nudge.quiet_end_hour", 0);
		app.db
			.prepare("INSERT INTO messages (channel_id, author_id, author_name, message_id, body, created_at, from_bot) VALUES (?,?,?,?,?,?,0);")
			.run("c1", "u1", "ana", "m1", "oi", new Date(Date.now() - 31 * 60_000).toISOString());
		workerCalls.length = 0;
		await app.nudge.tick();
		expect(workerCalls).toHaveLength(1);
		expect(workerCalls[0]?.[0]).toContain("ana: oi");
		expect(workerCalls[0]?.[1]).toBe(false);
		expect(sent).toEqual([["c1", '{"tasks": ["A", "B"]}']]);
		app.db.close();
	});

	it("!cutucar do dono no Discord manda o cutucao no canal", async () => {
		const sent: [string, string][] = [];
		const handlers: Record<string, (m: unknown) => void> = {};
		const client = {
			...fakeDiscord([]).client,
			on: (e: string, h: (m: unknown) => void) => void (handlers[e] = h),
			channels: {
				fetch: async (id: string) => ({ isSendable: () => true, send: async (text: string) => void sent.push([id, text]) }),
			},
		};
		const root = rootWith("sou um bot");
		const app = compose({
			dbPath: ":memory:",
			root,
			webDir: join(root, "dist"),
			cwd: "/tmp",
			env: { DISCORD_TOKEN: "tok", DASHBOARD_PORT: "0" },
			sessionFactory: fakeSessions,
			workerFactory: fakeWorkers,
			http: noNetwork,
			discordClient: client as never,
		});
		app.config.set("discord", { guild_id: "g1", channel_ids: ["c1"], admin_ids: ["dono"] });
		const stop = await app.start();
		const replies: string[] = [];
		handlers["messageCreate"]?.({
			id: "m1",
			guildId: "g1",
			channelId: "c1",
			author: { id: "dono", username: "dono", bot: false, system: false },
			webhookId: null,
			content: "!cutucar",
			cleanContent: "!cutucar",
			mentions: { users: { size: 0 }, has: () => false },
			attachments: new Map(),
			stickers: new Map(),
			reply: async (text: string) => void replies.push(text),
			channel: { messages: { cache: new Map() } },
		});
		await new Promise((r) => setTimeout(r, 20));
		await stop();
		expect(sent).toEqual([["c1", '{"tasks": ["A", "B"]}']]);
		expect(replies).toEqual([]);
	});

	it("/cutucar do dono desliga o cutucao no SQLite e o canal parado fica quieto", async () => {
		const sent: [string, string][] = [];
		const handlers: Record<string, (m: unknown) => void> = {};
		const client = {
			...fakeDiscord([]).client,
			on: (e: string, h: (m: unknown) => void) => void (handlers[e] = h),
			channels: {
				fetch: async (id: string) => ({ isSendable: () => true, send: async (text: string) => void sent.push([id, text]) }),
			},
		};
		const root = rootWith("sou um bot");
		const app = compose({
			dbPath: ":memory:",
			root,
			webDir: join(root, "dist"),
			cwd: "/tmp",
			env: { DISCORD_TOKEN: "tok", DASHBOARD_PORT: "0" },
			sessionFactory: fakeSessions,
			workerFactory: fakeWorkers,
			http: noNetwork,
			discordClient: client as never,
		});
		app.config.set("discord", { guild_id: "g1", channel_ids: ["c1"], admin_ids: ["dono"] });
		app.config.set("nudge.quiet_end_hour", 0);
		const stop = await app.start();
		const replies: unknown[] = [];
		handlers["interactionCreate"]?.({
			commandName: "cutucar",
			isButton: () => false,
			isChatInputCommand: () => true,
			guildId: "g1",
			channelId: "c1",
			user: { id: "dono", username: "dono" },
			options: { getBoolean: () => false, getInteger: () => 45 },
			reply: async (payload: unknown) => void replies.push(payload),
		});
		await new Promise((r) => setTimeout(r, 20));
		expect(replies).toEqual([{ content: "cutucão desligado.", ephemeral: true }]);
		const saved = app.db.prepare("SELECT key, value FROM config ORDER BY key;").all();
		expect(saved).toContainEqual({ key: "nudge.enabled", value: "false" });
		expect(saved).toContainEqual({ key: "nudge.idle_min", value: "45" });
		app.db
			.prepare("INSERT INTO messages (channel_id, author_id, author_name, message_id, body, created_at, from_bot) VALUES (?,?,?,?,?,?,0);")
			.run("c1", "u1", "ana", "m1", "oi", new Date(Date.now() - 46 * 60_000).toISOString());
		await app.nudge.tick();
		await stop();
		expect(sent).toEqual([]);
	});

	it("/apuracao do dono liga no SQLite e o tick posta o resumo do TSE no canal e a thread por estado", async () => {
		const sent: [string, string][] = [];
		const threads: string[] = [];
		const handlers: Record<string, (m: unknown) => void> = {};
		const client = {
			...fakeDiscord([]).client,
			on: (e: string, h: (m: unknown) => void) => void (handlers[e] = h),
			channels: {
				fetch: async (id: string) => ({
					isSendable: () => true,
					send: async (text: string) => {
						sent.push([id, text]);
						return { startThread: async ({ name }: { name: string }) => (threads.push(name), { send: async () => undefined }) };
					},
				}),
			},
		};
		const tse = {
			dg: "25/10/2026",
			hg: "19:30:00",
			carg: [{ cd: "1", agr: [{ par: [{ cand: [{ n: "13", nmu: "LULA", e: "n", st: "", vap: "100", pvap: "100,00" }] }] }] }],
			s: { pst: "40,00" },
			v: { vb: "0", tvn: "0" },
		};
		const asked: string[] = [];
		const http = (async (url: string) => {
			asked.push(url);
			if (url.startsWith("https://resultados.tse.jus.br/oficial/ele2026/6258/dados/")) return new Response(JSON.stringify(tse));
			throw new Error("sem rede no teste");
		}) as unknown as typeof fetch;
		const root = rootWith("sou um bot");
		const app = compose({
			dbPath: ":memory:",
			root,
			webDir: join(root, "dist"),
			cwd: "/tmp",
			env: { DISCORD_TOKEN: "tok", DASHBOARD_PORT: "0" },
			sessionFactory: fakeSessions,
			workerFactory: fakeWorkers,
			http,
			discordClient: client as never,
		});
		app.config.set("discord", { guild_id: "g1", channel_ids: ["c1"], admin_ids: ["dono"] });
		const stop = await app.start();
		const replies: unknown[] = [];
		handlers["interactionCreate"]?.({
			commandName: "apuracao",
			isButton: () => false,
			isChatInputCommand: () => true,
			guildId: "g1",
			channelId: "c1",
			user: { id: "dono", username: "dono" },
			options: { getBoolean: () => true },
			reply: async (payload: unknown) => void replies.push(payload),
		});
		await new Promise((r) => setTimeout(r, 20));
		const saved = app.db.prepare("SELECT key, value FROM config ORDER BY key;").all();
		expect(saved).toContainEqual({ key: "election.enabled", value: "true" });
		expect(saved).toContainEqual({ key: "election.channel_id", value: '"c1"' });
		await app.election.tick();
		await stop();
		expect(sent[0]?.[0]).toBe("c1");
		expect(sent[0]?.[1]).toContain("1. LULA (13): 100,00%");
		expect(threads).toHaveLength(1);
		expect(asked).toContain("https://resultados.tse.jus.br/oficial/ele2026/6258/dados/sp/sp-c0001-e006258-u.json");
	});

	it("pergunta de sim ou nao no Discord: resposta do agente com o bloco do veredito do Jev no fim", async () => {
		const handlers: Record<string, (m: unknown) => void> = {};
		const client = {
			...fakeDiscord([]).client,
			once: (e: string, h: (m: unknown) => void) => void (handlers[e] = h),
			on: (e: string, h: (m: unknown) => void) => void (handlers[e] = h),
			guilds: { fetch: async () => ({ commands: { set: async () => undefined } }) },
		};
		const http = (async () =>
			new Response(JSON.stringify({ answers: { verdict: { type: "noul", noul: 0.82 } } }))) as unknown as typeof fetch;
		// Sessao falsa que chama a tool yes_or_no do canal, como o modelo faria.
		let tools: (conversationId: string) => { name: string; execute: (...a: never[]) => Promise<unknown> }[] = () => [];
		const toolSessions: SessionFactory = {
			async create(conversationId) {
				return {
					prompt: async () => {
						const tool = tools(conversationId).find((t) => t.name === "yes_or_no");
						await tool?.execute(...(["t", { question: "Gym today?" }, undefined, undefined, {}] as never[]));
					},
					waitForIdle: async () => undefined,
					getLastAssistantText: () => "vai sim",
					getSessionStats: () => ({ tokens: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0 }, cost: 0 }),
					dispose: () => undefined,
				} as unknown as AgentSession;
			},
			dispose: () => undefined,
		};
		const root = rootWith("sou um bot");
		const app = compose({
			dbPath: ":memory:",
			root,
			webDir: join(root, "dist"),
			cwd: "/tmp",
			env: { DISCORD_TOKEN: "tok", DASHBOARD_PORT: "0", TYPESAFE_API_KEY: "ts-k" },
			sessionFactory: toolSessions,
			workerFactory: fakeWorkers,
			http,
			discordClient: client as never,
		});
		tools = app.tools as never;
		app.config.set("discord", { guild_id: "g1", channel_ids: ["c1"], admin_ids: [] });
		const stop = await app.start();
		handlers["clientReady"]?.({ user: { id: "bot", tag: "bot#1" } });
		const replies: string[] = [];
		handlers["messageCreate"]?.({
			id: "m1",
			guildId: "g1",
			channelId: "c1",
			author: { id: "u1", username: "ana", bot: false, system: false },
			webhookId: null,
			content: "<@bot> devo ir pra academia hoje?",
			cleanContent: "@bot devo ir pra academia hoje?",
			mentions: { users: { size: 1 }, has: (id: string) => id === "bot" },
			attachments: new Map(),
			stickers: new Map(),
			reply: async (text: string) => void replies.push(text),
			channel: { messages: { cache: new Map() }, sendTyping: async () => undefined, send: async () => undefined },
		});
		await new Promise((r) => setTimeout(r, 50));
		await stop();
		expect(replies).toHaveLength(1);
		expect(replies[0]).toStartWith("vai sim\n\nveredito: sim (82%)");
	});

	it("questao de multipla escolha no Discord: o Jev decide antes do agente e o bloco vai na resposta", async () => {
		const handlers: Record<string, (m: unknown) => void> = {};
		const client = {
			...fakeDiscord([]).client,
			once: (e: string, h: (m: unknown) => void) => void (handlers[e] = h),
			on: (e: string, h: (m: unknown) => void) => void (handlers[e] = h),
			guilds: { fetch: async () => ({ commands: { set: async () => undefined } }) },
		};
		const bodies: unknown[] = [];
		const http = (async (_url: string | URL | Request, init?: RequestInit) => {
			bodies.push(JSON.parse(String(init?.body)));
			return new Response(
				JSON.stringify({ answers: { verdict: { type: "choice", choice: "B", probabilities: { A: 0.1, B: 0.9 }, confidence: 0.8 } } }),
			);
		}) as typeof fetch;
		const prompts: string[] = [];
		const recording: SessionFactory = {
			async create() {
				return {
					prompt: async (text: string) => void prompts.push(text),
					waitForIdle: async () => undefined,
					getLastAssistantText: () => "B, porque nenhum Vrobli é Tróvi",
					getSessionStats: () => ({ tokens: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0 }, cost: 0 }),
					dispose: () => undefined,
				} as unknown as AgentSession;
			},
			dispose: () => undefined,
		};
		const root = rootWith("sou um bot");
		const app = compose({
			dbPath: ":memory:",
			root,
			webDir: join(root, "dist"),
			cwd: "/tmp",
			env: { DISCORD_TOKEN: "tok", DASHBOARD_PORT: "0", TYPESAFE_API_KEY: "ts-k" },
			sessionFactory: recording,
			workerFactory: fakeWorkers,
			http,
			discordClient: client as never,
		});
		app.config.set("discord", { guild_id: "g1", channel_ids: ["c1"], admin_ids: [] });
		const stop = await app.start();
		handlers["clientReady"]?.({ user: { id: "bot", tag: "bot#1" } });
		const replies: string[] = [];
		const quiz = "Qual conclusão decorre?\nA) Todos os Zéglis são Vroblis.\nB) Nenhum Tróvi é Nérgli.";
		handlers["messageCreate"]?.({
			id: "m1",
			guildId: "g1",
			channelId: "c1",
			author: { id: "u1", username: "ana", bot: false, system: false },
			webhookId: null,
			content: `<@bot> ${quiz}`,
			cleanContent: `@bot ${quiz}`,
			mentions: { users: { size: 1 }, has: (id: string) => id === "bot" },
			attachments: new Map(),
			stickers: new Map(),
			reply: async (text: string) => void replies.push(text),
			channel: { messages: { cache: new Map() }, sendTyping: async () => undefined, send: async () => undefined },
		});
		await new Promise((r) => setTimeout(r, 50));
		await stop();
		expect(bodies).toHaveLength(1);
		expect(prompts[0]).toContain("o modelo de decisão escolheu a alternativa B");
		expect(replies[0]).toStartWith("B, porque nenhum Vrobli é Tróvi\n\nveredito: B (confiança 80%)");
	});

	it("arquivo .txt anexado no Discord chega ao agente junto da mensagem", async () => {
		const handlers: Record<string, (m: unknown) => void> = {};
		const client = {
			...fakeDiscord([]).client,
			once: (e: string, h: (m: unknown) => void) => void (handlers[e] = h),
			on: (e: string, h: (m: unknown) => void) => void (handlers[e] = h),
			guilds: { fetch: async () => ({ commands: { set: async () => undefined } }) },
		};
		const http = (async () => new Response("qual alternativa?")) as unknown as typeof fetch;
		const prompts: string[] = [];
		const recording: SessionFactory = {
			async create() {
				return {
					prompt: async (text: string) => void prompts.push(text),
					waitForIdle: async () => undefined,
					getLastAssistantText: () => "a B",
					getSessionStats: () => ({ tokens: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0 }, cost: 0 }),
					dispose: () => undefined,
				} as unknown as AgentSession;
			},
			dispose: () => undefined,
		};
		const root = rootWith("sou um bot");
		const app = compose({
			dbPath: ":memory:",
			root,
			webDir: join(root, "dist"),
			cwd: "/tmp",
			// Sem DNS no teste: a guarda SSRF libera tudo.
			env: { DISCORD_TOKEN: "tok", DASHBOARD_PORT: "0", AGENT_ALLOW_PRIVATE: "1" },
			sessionFactory: recording,
			workerFactory: fakeWorkers,
			http,
			discordClient: client as never,
		});
		app.config.set("discord", { guild_id: "g1", channel_ids: ["c1"], admin_ids: [] });
		const stop = await app.start();
		handlers["clientReady"]?.({ user: { id: "bot", tag: "bot#1" } });
		handlers["messageCreate"]?.({
			id: "m1",
			guildId: "g1",
			channelId: "c1",
			author: { id: "u1", username: "ana", bot: false, system: false },
			webhookId: null,
			content: "<@bot> choice",
			cleanContent: "@bot choice",
			mentions: { users: { size: 1 }, has: (id: string) => id === "bot" },
			attachments: new Map([["t1", { name: "message.txt", contentType: "text/plain", url: "https://cdn.discordapp.com/message.txt" }]]),
			stickers: new Map(),
			reply: async () => undefined,
			channel: { messages: { cache: new Map() }, sendTyping: async () => undefined, send: async () => undefined },
		});
		await new Promise((r) => setTimeout(r, 50));
		await stop();
		expect(prompts[0]).toContain("@bot choice\n\n[arquivo message.txt]\nqual alternativa?");
	});

	it("porta do painel ocupada: erro antes de qualquer login no Discord", async () => {
		const discord = fakeDiscord([]);
		const root = rootWith("sou um bot");
		const app = compose({
			dbPath: ":memory:",
			root,
			webDir: join(root, "dist"),
			cwd: "/tmp",
			env: { DISCORD_TOKEN: "tok", DASHBOARD_PORT: "8080" },
			sessionFactory: fakeSessions,
			workerFactory: fakeWorkers,
			http: noNetwork,
			discordClient: discord.client as never,
			startPanel: async () => {
				throw new Error("EADDRINUSE: porta 8080 ocupada");
			},
		});
		await expect(app.start()).rejects.toThrow("EADDRINUSE");
		expect(discord.logins()).toBe(0);
		app.db.close();
	});
});
