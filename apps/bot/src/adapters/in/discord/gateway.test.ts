import { describe, expect, it, vi } from "bun:test";
import { DownloadImages } from "@/application/download-images.ts";
import { DownloadMedia } from "@/application/download-media.ts";
import { FitAttachment } from "@/application/fit-attachment.ts";
import { ElectionControl } from "@/application/election-control.ts";
import { GenerateImage } from "@/application/generate-image.ts";
import { ImagePromptWriter } from "@/application/image-prompt.ts";
import { MessageLog } from "@/application/message-log.ts";
import { NudgeControl } from "@/application/nudge-control.ts";
import { OutboxDelivery } from "@/application/outbox-delivery.ts";
import type { Turn } from "@/application/persona.ts";
import type { ChatRequest } from "@/application/ports/chat-agent.ts";
import type { GameCatalog } from "@/application/ports/game-catalog.ts";
import type { MediaResult } from "@/application/ports/media-downloader.ts";
import { ReadTextFiles } from "@/application/read-text-files.ts";
import { RecommendGames } from "@/application/recommend-games.ts";
import { ReplyToMessage } from "@/application/reply-to-message.ts";
import { SearchGames } from "@/application/search-games.ts";
import { TextCommands } from "@/application/text-commands.ts";
import { defaultSettings } from "@/domain/settings.ts";
import { FakeClock } from "@/test-support/fakes/clock.ts";
import { FakeImageShrinker } from "@/test-support/fakes/image-shrinker.ts";
import { FakeConfigStore } from "@/test-support/fakes/config-store.ts";
import { FakeGameLibrary } from "@/test-support/fakes/game-library.ts";
import { FakeLogger } from "@/test-support/fakes/logger.ts";
import { FakeMessageStore } from "@/test-support/fakes/message-store.ts";
import { FakeOutbox } from "@/test-support/fakes/outbox.ts";
import { type FakeRoute, FakePageFetcher } from "@/test-support/fakes/page-fetcher.ts";
import { FakeSoulStore } from "@/test-support/fakes/soul-store.ts";
import { FakeSubAgents } from "@/test-support/fakes/sub-agents.ts";
import { DiscordGateway, isEligibleChannel, isTrigger } from "./gateway.ts";

const PNG: [RegExp, FakeRoute] = [/./, { contentType: "image/png", body: "IMG" }];

const catalog: GameCatalog = {
	search: async (name) => {
		if (name === "boom") throw new Error("rede caiu");
		return {
			hits: [
				{ title: "Forza Horizon 6-RUNE", url: "https://skidrow/fh6/", cover: "https://skidrow/fh6.jpg" },
				{ title: "Forza Horizon 5-P2P", url: "https://skidrow/fh5/" },
			],
			searchUrl: "https://skidrow/?s=x",
		};
	},
	correctName: async () => null,
	magnet: async () => "magnet:?xt=urn:btih:HASH123",
};

function setup(
	opts: {
		routes?: [RegExp, FakeRoute][];
		guild?: string;
		media?: MediaResult;
		drawFails?: string;
		advice?: string;
		anexo?: { bytes?: number; compressTo?: number; downloadFails?: string; compressFails?: string };
	} = {},
) {
	const clock = new FakeClock(0);
	const logger = new FakeLogger();
	const config = new FakeConfigStore({ discord: { guild_id: opts.guild ?? "g1", channel_ids: ["c1"], admin_ids: ["dono"] } });
	const asked: ChatRequest[] = [];
	const turns: Turn[] = [];
	const replies = new ReplyToMessage({
		agent: {
			ask: async (r) => {
				asked.push(r);
				return "vi";
			},
		},
		clock,
		logger,
		settings: () => ({ cooldownMs: 0, adminIds: [] }),
		systemPromptFor: async () => "",
		turn: (turn) => {
			turns.push(turn);
			return { context: "", message: turn.text };
		},
	});
	const messages = new FakeMessageStore();
	const outbox = new FakeOutbox();
	const games = new SearchGames(catalog);
	const downloads: [string, string][] = [];
	const media = new DownloadMedia(
		{
			download: async (url, channelId) => {
				downloads.push([url, channelId]);
				const result = opts.media ?? { kind: "done", files: ["v.mp4 (5 bytes)"], dropped: [] };
				if (result.kind === "done") for (const f of result.files) outbox.put(channelId, f.split(" ")[0] ?? f);
				return result;
			},
		},
		{ assertPublic: async () => undefined },
		logger,
	);
	const fitDownloads: [string, string][] = [];
	const fitCompress: [string, number][] = [];
	const fitting = new FitAttachment(
		{
			download: async (url, destPath) => {
				fitDownloads.push([url, destPath]);
				if (opts.anexo?.downloadFails) throw new Error(opts.anexo.downloadFails);
				return opts.anexo?.bytes ?? 10;
			},
		},
		{
			compressToFit: async (path, maxBytes) => {
				fitCompress.push([path, maxBytes]);
				if (opts.anexo?.compressFails) throw new Error(opts.anexo.compressFails);
				return opts.anexo?.compressTo ?? 500;
			},
		},
		outbox,
		logger,
	);
	const prompts: string[] = [];
	const drawing = new GenerateImage(
		{
			generate: async (prompt) => {
				prompts.push(prompt);
				if (opts.drawFails) throw new Error(opts.drawFails);
				return { data: "aW1n", mimeType: "image/png" };
			},
		},
		outbox,
		clock,
		logger,
	);
	const writers = new FakeSubAgents();
	writers.answer = async (task) => `prompt detalhado de: ${task.text}`;
	const prompting = new ImagePromptWriter({
		agents: writers,
		logger,
		systemPromptFor: async () => "",
		turnText: (turn) => `${turn.authorName} (${turn.messageId}): ${turn.text}`,
	});
	const library = new FakeGameLibrary();
	library.libraries.set("ana", [{ name: "Factorio", minutes: 6000, recentMinutes: 0 }]);
	const advisors = new FakeSubAgents();
	advisors.answer = async () => opts.advice ?? "joga Satisfactory";
	const recommending = new RecommendGames({ library, agents: advisors, logger, instructionsFor: async () => "voz" });
	const souls = new FakeSoulStore();
	souls.ensureSeed("padrão");
	const handlers: Record<string, (...args: unknown[]) => void> = {};
	const channelSends: [string, string][] = [];
	const nudged: string[] = [];
	const threads: [string, string][] = [];
	const threadSends: [string, string][] = [];
	const sendable = (id: string) => ({
		isSendable: () => id !== "voz",
		send: async (text: string) => {
			channelSends.push([id, text]);
			return {
				startThread: async ({ name }: { name: string }) => {
					threads.push([id, name]);
					return { send: async (t: string) => void threadSends.push([name, t]) };
				},
			};
		},
	});
	const client = {
		channels: { fetch: async (id: string) => (id === "sumiu" ? null : sendable(id)) },
		once: () => undefined,
		on: (e: string, h: (m: unknown) => void) => void (handlers[e] = h),
		login: async () => undefined,
		destroy: () => undefined,
	};
	const texts = new FakePageFetcher(opts.routes ?? [PNG]);
	const gw = new DiscordGateway({
		config,
		replies,
		commands: new TextCommands({
			games,
			souls,
			sessions: { conversations: () => [], forget: () => undefined },
			adminIds: () => ["dono"],
			nudge: async (channelId) => void nudged.push(channelId),
		}),
		nudgeControl: new NudgeControl({ config, adminIds: () => ["dono"] }),
		electionControl: new ElectionControl({ config, adminIds: () => ["dono"] }),
		games,
		images: new DownloadImages(new FakePageFetcher(opts.routes ?? [PNG]), new FakeImageShrinker()),
		texts: new ReadTextFiles(texts),
		media,
		fitting,
		drawing,
		prompting,
		recommending,
		outbox: new OutboxDelivery(outbox, logger),
		history: new MessageLog(messages, logger),
		logger,
		clock,
		client: client as never,
	});
	(gw as unknown as { botUserId: string }).botUserId = "bot";
	void gw.start("tok");
	/** Dispara messageCreate e espera o gateway e a fila de respostas terminarem. */
	const receive = async (m: Record<string, unknown>) => {
		handlers["messageCreate"]?.(m);
		await new Promise((r) => setTimeout(r, 10));
		await replies.idle();
	};
	return { gw, clock, config, asked, turns, texts, messages, outbox, downloads, fitDownloads, fitCompress, prompts, advisors, receive, logger, handlers, channelSends, nudged, threads, threadSends };
}

function message(over: Record<string, unknown> = {}) {
	const events: string[] = [];
	const m = {
		id: "m1",
		guildId: "g1",
		channelId: "c1",
		author: { id: "u1", username: "ana", bot: false, system: false },
		webhookId: null,
		content: "oi",
		mentions: { users: { size: 0 }, has: () => false },
		reference: undefined,
		attachments: new Map(),
		stickers: new Map(),
		reply: vi.fn(async (c: unknown) => void events.push(`reply ${String(c)}`)),
		react: vi.fn(async () => undefined),
		reactions: { cache: new Map() },
		channel: {
			messages: { cache: new Map() },
			send: vi.fn(async (c: { files?: { attachment: string }[] }) => void events.push(`send ${c.files?.[0]?.attachment ?? String(c)}`)),
			sendTyping: vi.fn(async () => undefined),
		},
		...over,
	};
	// discord.js: cleanContent troca <@id> por @nome; no teste, igual ao content se nao vier.
	const withClean = { cleanContent: m.content, ...m };
	return { m: withClean, events };
}

const mentioned = { mentions: { users: { size: 1 }, has: () => true } };
const textFile = (name: string, url: string) => ({
	attachments: new Map([["t1", { name, contentType: "text/plain; charset=utf-8", url }]]),
});
const photo = (url: string) => ({ attachments: new Map([["a1", { contentType: "image/png", url }]]) });

describe("isEligibleChannel / isTrigger", () => {
	const settings = { ...defaultSettings(), discord: { guild_id: "g1", channel_ids: ["c1"], admin_ids: [] } };

	it("so canal da allowlist na guild", () => {
		expect(isEligibleChannel(message().m as never, settings)).toBe(true);
		expect(isEligibleChannel(message({ guildId: null }).m as never, settings)).toBe(false);
		expect(isEligibleChannel(message({ guildId: "outra" }).m as never, settings)).toBe(false);
		expect(isEligibleChannel(message({ channelId: "c9" }).m as never, settings)).toBe(false);
	});

	it("mencao ou reply ao bot disparam; bot, webhook e conversa nao", () => {
		expect(isTrigger(message(mentioned).m as never, "bot")).toBe(true);
		expect(isTrigger(message({ ...mentioned, author: { id: "b", bot: true } }).m as never, "bot")).toBe(false);
		expect(isTrigger(message({ ...mentioned, webhookId: "w" }).m as never, "bot")).toBe(false);
		expect(isTrigger(message().m as never, "bot")).toBe(false);
		const cache = new Map([["m0", { author: { id: "bot" } }]]);
		const reply = (id: string) => message({ reference: { messageId: id }, channel: { messages: { cache } } }).m;
		expect(isTrigger(reply("m0") as never, "bot")).toBe(true);
		expect(isTrigger(reply("zz") as never, "bot")).toBe(false);
	});
});

describe("mensagem", () => {
	it("mencao vira pergunta ao agente e a resposta volta como reply", async () => {
		const { asked, receive } = setup();
		const { m, events } = message({ ...mentioned, content: "tudo bem?" });
		await receive(m);
		expect(asked.map((r) => [r.channelId, r.authorId, r.text])).toEqual([["c1", "u1", "tudo bem?"]]);
		expect(events).toEqual(["reply vi"]);
	});

	it("mensagem de bot vai pro historico marcada como de bot", async () => {
		const { messages, receive } = setup();
		await receive(message({ id: "m8", author: { id: "b1", username: "outro", bot: true, system: false } }).m);
		await receive(message({ id: "m9" }).m);
		expect(messages.messages.map((x) => [x.messageId, x.fromBot])).toEqual([
			["m8", true],
			["m9", false],
		]);
	});

	it("turno leva nome de exibicao, id da mensagem e mencoes como @nome", async () => {
		const { turns, messages, receive } = setup();
		await receive(
			message({
				...mentioned,
				id: "m5",
				content: "<@bot> fala <@u2>",
				cleanContent: "@elmatadore fala @Bruno",
				member: { displayName: "Aninha" },
			}).m,
		);
		expect(turns.map((t) => [t.authorName, t.messageId, t.text])).toEqual([["Aninha", "m5", "@elmatadore fala @Bruno"]]);
		expect(messages.messages.map((x) => [x.authorName, x.body])).toEqual([["Aninha", "@elmatadore fala @Bruno"]]);
	});

	it("sem apelido no servidor usa o nome global e depois o username", async () => {
		const { turns, receive } = setup();
		await receive(message({ ...mentioned, id: "m6", author: { id: "u1", username: "ana", globalName: "Ana G", bot: false, system: false } }).m);
		await receive(message({ ...mentioned, id: "m7" }).m);
		expect(turns.map((t) => t.authorName)).toEqual(["Ana G", "ana"]);
	});

	it("mencoes do Discord chegam ao servico como ids (sem bots nem o proprio autor)", async () => {
		const { turns, receive } = setup();
		const users = new Map([
			["bot", { id: "bot", bot: true }],
			["u1", { id: "u1", bot: false }],
			["u2", { id: "u2", bot: false }],
			["u3", { id: "u3", bot: false }],
		]);
		await receive(
			message({
				id: "m10",
				content: "<@bot> o <@u2> e o <@u3> vão jogar?",
				cleanContent: "@bot o @Bruno e o @Caio vão jogar?",
				mentions: { users, has: (id: string) => users.has(id) },
			}).m,
		);
		expect(turns[0]?.mentionedIds).toEqual(["u2", "u3"]);
	});

	it("toda mensagem elegivel vai pro historico, com marca de imagem", async () => {
		const { messages, receive } = setup();
		await receive(message({ id: "m7", content: "olha", reference: { messageId: "m6" }, ...photo("https://cdn/a.png") }).m);
		expect(messages.messages.map((x) => [x.messageId, x.body, x.replyTo])).toEqual([["m7", "olha [imagem]", "m6"]]);
	});

	it("canal fora da allowlist e ignorado por inteiro", async () => {
		const { asked, messages, receive } = setup();
		await receive(message({ ...mentioned, channelId: "c9" }).m);
		expect(asked).toEqual([]);
		expect(messages.messages).toEqual([]);
	});

	it("anexo de texto (message.txt) chega ao agente junto da mensagem e marca o historico", async () => {
		const { asked, messages, receive } = setup({ routes: [[/message\.txt/, { body: "qual alternativa?\nA) x" }]] });
		await receive(message({ ...mentioned, content: "choice", ...textFile("message.txt", "https://cdn/message.txt") }).m);
		expect(asked[0]?.text).toBe("choice\n\n[arquivo message.txt]\nqual alternativa?\nA) x");
		expect(messages.messages[0]?.body).toBe("choice [arquivo message.txt]");
	});

	it("so o anexo de texto, sem mensagem: o arquivo vira o texto", async () => {
		const { asked, receive } = setup({ routes: [[/notas/, { body: "# notas" }]] });
		await receive(message({ ...mentioned, content: "", ...textFile("notas.md", "https://cdn/notas.md") }).m);
		expect(asked[0]?.text).toBe("[arquivo notas.md]\n# notas");
	});

	it("reply num arquivo de texto: o da mensagem respondida chega", async () => {
		const { asked, receive } = setup({ routes: [[/prova/, { body: "questao 1" }]] });
		const ref = { ...textFile("prova.txt", "https://cdn/prova.txt"), stickers: new Map(), embeds: [] };
		const { m } = message({ ...mentioned, content: "responde", reference: { messageId: "m0" } });
		// fetch(id) = a respondida; fetch({ limit }) = historico do canal (vazio).
		const fetch = async (arg: unknown) => (typeof arg === "string" ? ref : new Map());
		m.channel = { ...m.channel, messages: { cache: new Map(), fetch } } as never;
		await receive(m);
		expect(asked[0]?.text).toBe("responde\n\n[arquivo prova.txt]\nquestao 1");
	});

	it("reply: texto e autor da mensagem respondida chegam ao turno", async () => {
		const { turns, receive } = setup();
		const ref = {
			content: "olha esse clip <@u9>",
			cleanContent: "olha esse clip @Bia",
			author: { id: "u2", username: "bruno", globalName: "Bruno" },
			member: { displayName: "Brunão" },
			attachments: new Map(),
			stickers: new Map(),
			embeds: [],
		};
		const { m } = message({ ...mentioned, content: "acertou uata", reference: { messageId: "m0" } });
		const fetch = async (arg: unknown) => (typeof arg === "string" ? ref : new Map());
		m.channel = { ...m.channel, messages: { cache: new Map(), fetch } } as never;
		await receive(m);
		expect(turns[0]?.repliedTo).toEqual({ authorName: "Brunão", body: "olha esse clip @Bia", fromBot: false });
	});

	it("reply a fala do bot: a respondida aparece como sua", async () => {
		const { turns, receive } = setup();
		const ref = { content: "kkkk", cleanContent: "kkkk", author: { id: "bot", username: "elmatadore" }, attachments: new Map(), stickers: new Map(), embeds: [] };
		const { m } = message({ ...mentioned, content: "?", reference: { messageId: "m0" } });
		const fetch = async (arg: unknown) => (typeof arg === "string" ? ref : new Map());
		m.channel = { ...m.channel, messages: { cache: new Map(), fetch } } as never;
		await receive(m);
		expect(turns[0]?.repliedTo).toEqual({ authorName: "elmatadore", body: "kkkk", fromBot: true });
	});

	it("reply a mensagem so com imagem: avisa que era imagem", async () => {
		const { turns, receive } = setup();
		const ref = { content: "", cleanContent: "", author: { id: "u2", username: "bruno" }, ...photo("https://cdn/ref.jpg"), stickers: new Map(), embeds: [] };
		const { m } = message({ ...mentioned, content: "quem é?", reference: { messageId: "m0" } });
		m.channel = { ...m.channel, messages: { cache: new Map(), fetch: async () => ref } } as never;
		await receive(m);
		expect(turns[0]?.repliedTo).toEqual({ authorName: "bruno", body: "[imagem]", fromBot: false });
	});

	it("mensagem que nao dispara o bot nao baixa o arquivo", async () => {
		const { asked, texts, receive } = setup({ routes: [[/message/, { body: "x" }]] });
		await receive(message({ content: "olha", ...textFile("message.txt", "https://cdn/message.txt") }).m);
		expect(asked).toEqual([]);
		expect(texts.requested).toEqual([]);
	});

	it("anexo de imagem chega ao agente em base64", async () => {
		const { asked, receive } = setup();
		await receive(message({ ...mentioned, content: "", ...photo("https://cdn/foto.png") }).m);
		expect(asked[0]?.text).toBe("(imagem anexada)");
		expect(asked[0]?.images).toEqual([{ data: Buffer.from("IMG").toString("base64"), mimeType: "image/png" }]);
	});

	it("pergunta sem anexo nem reply nao leva a foto que alguem mandou antes no canal", async () => {
		const { asked, receive } = setup();
		await receive(message({ id: "m20", content: "", ...photo("https://cdn/foto.png") }).m);
		await receive(message({ id: "m21", ...mentioned, content: "comprei o g29" }).m);
		expect(asked[0]?.images).toEqual([]);
	});

	it("pergunta sem anexo nem reply nao busca foto no historico do canal", async () => {
		const { asked, receive } = setup();
		const history = new Map([["m30", { id: "m30", ...photo("https://cdn/antiga.png"), stickers: new Map(), embeds: [] }]]);
		const { m } = message({ id: "m31", ...mentioned, content: "comprei o g29" });
		m.channel = { ...m.channel, messages: { cache: new Map(), fetch: async () => history } } as never;
		await receive(m);
		expect(asked[0]?.images).toEqual([]);
	});

	it("reply numa foto: a propria e a respondida chegam", async () => {
		const { asked, receive } = setup();
		const ref = { ...photo("https://cdn/ref.jpg"), stickers: new Map(), embeds: [] };
		const { m } = message({ ...mentioned, reference: { messageId: "m0" }, ...photo("https://cdn/minha.png") });
		m.channel = { ...m.channel, messages: { cache: new Map(), fetch: async () => ref } } as never;
		await receive(m);
		expect(asked[0]?.images).toHaveLength(2);
	});

	it("arquivo que a tool largou no outbox vai depois da resposta e e descartado", async () => {
		const { outbox, receive } = setup();
		outbox.put("c1", "v.mp4");
		const { m, events } = message(mentioned);
		await receive(m);
		expect(events).toEqual(["reply vi", "send /outbox/c1/v.mp4"]);
		expect(outbox.discarded).toEqual(["/outbox/c1/v.mp4"]);
	});

	it("comando de texto responde direto, sem agente", async () => {
		const { asked, receive } = setup();
		const { m, events } = message({ ...mentioned, content: "!lista forza" });
		await receive(m);
		expect(events).toEqual(["reply 1. Forza Horizon 6-RUNE\nhttps://skidrow/fh6/\n2. Forza Horizon 5-P2P\nhttps://skidrow/fh5/"]);
		expect(asked).toEqual([]);
	});

	it("comando sem resposta (!cutucar) nao responde nem chama o agente", async () => {
		const { asked, nudged, receive } = setup();
		const { m, events } = message({ ...mentioned, content: "!cutucar", author: { id: "dono", username: "dono", bot: false, system: false } });
		await receive(m);
		expect(nudged).toEqual(["c1"]);
		expect(events).toEqual([]);
		expect(asked).toEqual([]);
	});

	it("!algo que nao e comando segue para o agente se mencionar", async () => {
		const { asked, receive } = setup();
		await receive(message({ ...mentioned, content: "!oi" }).m);
		expect(asked).toHaveLength(1);
	});
});

function interaction(over: Record<string, unknown> = {}) {
	const ix = {
		commandName: "lista",
		isChatInputCommand: () => true,
		isButton: () => false,
		customId: "",
		guildId: "g1",
		channelId: "c1",
		id: "i1",
		user: { id: "u1", username: "ana" },
		options: { getString: () => "forza horizon" },
		deferred: false,
		reply: vi.fn(async (_payload: unknown) => undefined),
		deferReply: vi.fn(async () => {
			ix.deferred = true;
		}),
		editReply: vi.fn(async (_payload: unknown) => undefined),
		followUp: vi.fn(async (_payload: unknown) => undefined),
		...over,
	};
	return ix;
}

const button = (idx: number) =>
	interaction({ commandName: undefined, isChatInputCommand: () => false, isButton: () => true, customId: `skr:${idx}`, id: "i2" });

describe("/lista", () => {
	it("responde embed com top e botoes, sem agente, e registra no historico", async () => {
		const { gw, asked, messages } = setup();
		const ix = interaction();
		await gw.onInteraction(ix as never);
		expect(ix.deferReply).toHaveBeenCalledTimes(1);
		const payload = ix.editReply.mock.calls[0]?.[0] as unknown as { embeds: { toJSON(): { title?: string; fields?: unknown[] } }[]; components: unknown[] };
		expect(payload.embeds[0]?.toJSON().title).toBe("🎮 forza horizon");
		expect(payload.embeds[0]?.toJSON().fields).toHaveLength(2);
		expect(payload.components).toHaveLength(1);
		expect(asked).toEqual([]);
		expect(messages.messages.map((m) => m.body)).toEqual(["/lista forza horizon"]);
	});

	it("falha na busca edita com erro", async () => {
		const { gw } = setup();
		const ix = interaction({ options: { getString: () => "boom" } });
		await gw.onInteraction(ix as never);
		expect(String(ix.editReply.mock.calls[0]?.[0])).toBe("não rolou: rede caiu");
	});

	it("botao traz o magnet da opcao da lista do canal", async () => {
		const { gw } = setup();
		await gw.onInteraction(interaction() as never);
		const btn = button(0);
		await gw.onInteraction(btn as never);
		expect(String(btn.editReply.mock.calls[0]?.[0])).toBe("1. Forza Horizon 6-RUNE\nmagnet:?xt=urn:btih:HASH123");
	});

	it("botao sem lista (ou lista vencida) recebe efemero", async () => {
		const { gw, clock } = setup();
		const early = button(1);
		await gw.onInteraction(early as never);
		expect(early.reply.mock.calls[0]?.[0]).toMatchObject({ ephemeral: true });
		await gw.onInteraction(interaction() as never);
		clock.advance(15 * 60 * 1000 + 1);
		const late = button(0);
		await gw.onInteraction(late as never);
		expect(late.reply.mock.calls[0]?.[0]).toMatchObject({ content: "lista expirou — rode /lista de novo." });
	});

	it("canal fora da allowlist e DM recebem efemero sem buscar", async () => {
		const { gw } = setup({ guild: "" });
		for (const over of [{ channelId: "c9" }, { guildId: null }]) {
			const ix = interaction(over);
			await gw.onInteraction(ix as never);
			expect(ix.deferReply).not.toHaveBeenCalled();
			expect(ix.reply.mock.calls[0]?.[0]).toMatchObject({ ephemeral: true });
		}
	});

	it("ignora outro comando", async () => {
		const { gw } = setup();
		const ix = interaction({ commandName: "outro" });
		await gw.onInteraction(ix as never);
		expect(ix.reply).not.toHaveBeenCalled();
		expect(ix.deferReply).not.toHaveBeenCalled();
	});
});

const baixar = (url: string | null, over: Record<string, unknown> = {}, file: Record<string, unknown> | null = null) =>
	interaction({ commandName: "baixar", options: { getString: () => url, getAttachment: () => file }, ...over });

describe("/baixar", () => {
	it("baixa e responde com o video anexado, sem agente, e registra no historico", async () => {
		const { gw, asked, messages, outbox, downloads } = setup();
		const ix = baixar(" https://x.com/u/status/1 ");
		await gw.onInteraction(ix as never);
		expect(ix.deferReply).toHaveBeenCalledTimes(1);
		expect(downloads).toEqual([["https://x.com/u/status/1", "c1"]]);
		expect(ix.editReply.mock.calls[0]?.[0]).toEqual({ files: [{ attachment: "/outbox/c1/v.mp4" }] });
		expect(outbox.discarded).toEqual(["/outbox/c1/v.mp4"]);
		expect(asked).toEqual([]);
		expect(messages.messages.map((m) => m.body)).toEqual(["/baixar https://x.com/u/status/1"]);
	});

	it("mais de um arquivo: o primeiro na resposta, o resto em follow-up", async () => {
		const { gw } = setup({ media: { kind: "done", files: ["a.mp4 (1 bytes)", "b.mp4 (1 bytes)"], dropped: [] } });
		const ix = baixar("https://x.com/a");
		await gw.onInteraction(ix as never);
		expect(ix.editReply.mock.calls[0]?.[0]).toEqual({ files: [{ attachment: "/outbox/c1/a.mp4" }] });
		expect(ix.followUp.mock.calls[0]?.[0]).toEqual({ files: [{ attachment: "/outbox/c1/b.mp4" }] });
	});

	it("falha do download edita com o motivo", async () => {
		const { gw } = setup({ media: { kind: "done", files: [], dropped: ["v.mp4 (30.0 MB, não coube: x)"] } });
		const ix = baixar("https://x.com/a");
		await gw.onInteraction(ix as never);
		expect(String(ix.editReply.mock.calls[0]?.[0])).toBe(
			"erro: vídeo grande demais — v.mp4 (30.0 MB, não coube: x); o teto de anexo aqui é 20 MB",
		);
	});

	it("anexo recusado pelo Discord vira erro em vez de ficar pensando", async () => {
		const { gw, outbox } = setup();
		const ix = baixar("https://x.com/a", {
			editReply: vi.fn(async (payload: unknown) => {
				if (typeof payload === "object") throw new Error("Request entity too large");
			}),
		});
		await gw.onInteraction(ix as never);
		expect(ix.editReply.mock.calls[1]?.[0]).toBe("não rolou: o Discord recusou o anexo");
		expect(outbox.discarded).toEqual(["/outbox/c1/v.mp4"]);
	});

	it("canal fora da allowlist recebe efemero sem baixar", async () => {
		const { gw, downloads } = setup();
		const ix = baixar("https://x.com/a", { channelId: "c9" });
		await gw.onInteraction(ix as never);
		expect(ix.deferReply).not.toHaveBeenCalled();
		expect(ix.reply.mock.calls[0]?.[0]).toMatchObject({ ephemeral: true });
		expect(downloads).toEqual([]);
	});

	it("anexo dentro do teto: envia o arquivo e registra no historico", async () => {
		const { gw, messages, outbox, fitDownloads, fitCompress } = setup({ anexo: { bytes: 3 << 20 } });
		const ix = baixar(null, {}, { name: "clip.mp4", contentType: "video/mp4", url: "https://cdn.test/v", size: 3 << 20 });
		await gw.onInteraction(ix as never);
		expect(ix.deferReply).toHaveBeenCalledTimes(1);
		expect(ix.editReply.mock.calls[0]?.[0]).toEqual({ files: [{ attachment: "/outbox/c1/clip.mp4" }] });
		expect(outbox.discarded).toEqual(["/outbox/c1/clip.mp4"]);
		expect(fitDownloads).toEqual([["https://cdn.test/v", "/outbox/c1/clip.mp4"]]);
		expect(fitCompress).toEqual([]);
		expect(messages.messages.map((m) => m.body)).toEqual(["/baixar [arquivo clip.mp4]"]);
	});

	it("anexo acima do teto: comprime antes de enviar", async () => {
		const { gw, fitCompress } = setup({ anexo: { bytes: 25 << 20, compressTo: 500 } });
		const ix = baixar(null, {}, { name: "clip.mp4", contentType: "video/mp4", url: "https://cdn.test/v", size: 25 << 20 });
		await gw.onInteraction(ix as never);
		expect(fitCompress).toEqual([["/outbox/c1/clip.mp4", 20 << 20]]);
		expect(ix.editReply.mock.calls[0]?.[0]).toEqual({ files: [{ attachment: "/outbox/c1/clip.mp4" }] });
	});

	it("anexo que falha no download edita com o motivo", async () => {
		const { gw } = setup({ anexo: { downloadFails: "HTTP 404" } });
		const ix = baixar(null, {}, { name: "clip.mp4", contentType: "video/mp4", url: "https://cdn.test/v" });
		await gw.onInteraction(ix as never);
		expect(String(ix.editReply.mock.calls[0]?.[0])).toBe("erro no download: HTTP 404");
	});

	it("anexo que nao e video edita com o motivo", async () => {
		const { gw, fitDownloads } = setup();
		const ix = baixar(null, {}, { name: "foto.png", contentType: "image/png", url: "https://cdn.test/f" });
		await gw.onInteraction(ix as never);
		expect(String(ix.editReply.mock.calls[0]?.[0])).toContain("só aceito arquivo de vídeo");
		expect(fitDownloads).toEqual([]);
	});

	it("sem url e sem arquivo recebe efemero sem baixar", async () => {
		const { gw, fitDownloads } = setup();
		const ix = baixar(null);
		await gw.onInteraction(ix as never);
		expect(ix.deferReply).not.toHaveBeenCalled();
		expect(ix.reply.mock.calls[0]?.[0]).toMatchObject({ ephemeral: true });
		expect(fitDownloads).toEqual([]);
	});

	it("url e arquivo juntos recebe efemero", async () => {
		const { gw } = setup();
		const ix = baixar("https://x.com/a", {}, { name: "clip.mp4", contentType: "video/mp4", url: "https://cdn.test/v" });
		await gw.onInteraction(ix as never);
		expect(ix.deferReply).not.toHaveBeenCalled();
		expect(ix.reply.mock.calls[0]?.[0]).toMatchObject({ content: "manda só um: link ou arquivo.", ephemeral: true });
	});

});
const gerar = (prompt: string, over: Record<string, unknown> = {}) =>
	interaction({ commandName: "gerar", options: { getString: () => prompt }, ...over });

describe("/gerar", () => {
	it("prepara o prompt com o sub-agente, gera e responde com a imagem anexada, e registra no historico", async () => {
		const { gw, asked, messages, outbox, prompts } = setup();
		const ix = gerar(" um gato de oculos ");
		await gw.onInteraction(ix as never);
		expect(ix.deferReply).toHaveBeenCalledTimes(1);
		expect(prompts).toEqual(["prompt detalhado de: ana (i1): um gato de oculos"]);
		expect(ix.editReply.mock.calls[0]?.[0]).toEqual({ content: "um gato de oculos", files: [{ attachment: "/outbox/c1/imagem-0.png" }] });
		expect(outbox.discarded).toEqual(["/outbox/c1/imagem-0.png"]);
		expect(asked).toEqual([]);
		expect(messages.messages.map((m) => m.body)).toEqual(["/gerar um gato de oculos"]);
	});

	it("falha do gerador edita com o motivo", async () => {
		const { gw } = setup({ drawFails: "openrouter 402: sem credito" });
		const ix = gerar("gato");
		await gw.onInteraction(ix as never);
		expect(ix.editReply.mock.calls[0]?.[0]).toBe("erro ao gerar imagem: openrouter 402: sem credito");
	});

	it("canal fora da allowlist recebe efemero sem gerar", async () => {
		const { gw, prompts } = setup();
		const ix = gerar("gato", { channelId: "c9" });
		await gw.onInteraction(ix as never);
		expect(ix.deferReply).not.toHaveBeenCalled();
		expect(ix.reply.mock.calls[0]?.[0]).toMatchObject({ ephemeral: true });
		expect(prompts).toEqual([]);
	});
});

const recomendar = (perfil: string, over: Record<string, unknown> = {}) =>
	interaction({ commandName: "recomendar", options: { getString: () => perfil }, ...over });

describe("/recomendar", () => {
	it("responde com a recomendacao feita a partir da biblioteca do perfil e registra o pedido no historico", async () => {
		const { gw, advisors, asked, messages } = setup();
		const ix = recomendar(" https://steamcommunity.com/id/ana/ ");
		await gw.onInteraction(ix as never);
		expect(ix.deferReply).toHaveBeenCalledTimes(1);
		expect(advisors.tasks[0]?.text).toContain("ana pediu recomendação de jogos para o perfil ana.");
		expect(advisors.tasks[0]?.text).toContain("- Factorio: 100 h");
		expect(ix.editReply.mock.calls.map((c) => c[0])).toEqual(["joga Satisfactory"]);
		expect(ix.followUp).not.toHaveBeenCalled();
		expect(asked).toEqual([]);
		expect(messages.messages.map((m) => m.body)).toEqual(["/recomendar https://steamcommunity.com/id/ana/"]);
	});

	it("recomendacao maior que uma mensagem do Discord segue em follow-ups", async () => {
		const { gw } = setup({ advice: `${"a".repeat(1990)}\n${"b".repeat(50)}` });
		const ix = recomendar("https://steamcommunity.com/id/ana/");
		await gw.onInteraction(ix as never);
		expect(ix.editReply.mock.calls.map((c) => c[0])).toEqual(["a".repeat(1990)]);
		expect(ix.followUp.mock.calls.map((c) => c[0])).toEqual(["b".repeat(50)]);
	});

	it("perfil que nao existe edita com o motivo", async () => {
		const { gw } = setup();
		const ix = recomendar("https://steamcommunity.com/id/ninguem/");
		await gw.onInteraction(ix as never);
		expect(ix.editReply.mock.calls[0]?.[0]).toBe("erro: não achei esse perfil na Steam");
	});

	it("canal fora da allowlist recebe efemero sem consultar a Steam", async () => {
		const { gw, advisors } = setup();
		const ix = recomendar("https://steamcommunity.com/id/ana/", { channelId: "c9" });
		await gw.onInteraction(ix as never);
		expect(ix.deferReply).not.toHaveBeenCalled();
		expect(ix.reply.mock.calls[0]?.[0]).toMatchObject({ ephemeral: true });
		expect(advisors.tasks).toEqual([]);
	});
});

const cutucar = (opts: { ligado?: boolean; minutos?: number }, over: Record<string, unknown> = {}) =>
	interaction({
		commandName: "cutucar",
		user: { id: "dono", username: "dono" },
		options: { getBoolean: () => opts.ligado ?? null, getInteger: () => opts.minutos ?? null },
		...over,
	});

describe("/cutucar", () => {
	it("dono desliga e troca o tempo; resposta efemera, fora do historico", async () => {
		const { gw, config, messages } = setup();
		const ix = cutucar({ ligado: false, minutos: 45 });
		await gw.onInteraction(ix as never);
		expect(ix.reply.mock.calls[0]?.[0]).toEqual({ content: "cutucão desligado.", ephemeral: true });
		expect(config.all().nudge).toMatchObject({ enabled: false, idle_min: 45 });
		expect(messages.messages).toEqual([]);
	});

	it("sem opcoes mostra o estado", async () => {
		const { gw } = setup();
		const ix = cutucar({});
		await gw.onInteraction(ix as never);
		expect(ix.reply.mock.calls[0]?.[0]).toEqual({ content: "cutucão ligado: puxo assunto depois de 30 min de canal parado.", ephemeral: true });
	});

	it("quem nao e dono nao muda nada", async () => {
		const { gw, config } = setup();
		const ix = cutucar({ ligado: false }, { user: { id: "u1", username: "ana" } });
		await gw.onInteraction(ix as never);
		expect(ix.reply.mock.calls[0]?.[0]).toEqual({ content: "só o dono mexe no cutucão.", ephemeral: true });
		expect(config.all().nudge.enabled).toBe(true);
	});
});

const apuracao = (ligado: boolean | null, over: Record<string, unknown> = {}) =>
	interaction({
		commandName: "apuracao",
		user: { id: "dono", username: "dono" },
		options: { getBoolean: () => ligado },
		...over,
	});

describe("/apuracao", () => {
	it("dono liga no canal do comando; resposta efemera, fora do historico", async () => {
		const { gw, config, messages } = setup();
		const ix = apuracao(true);
		await gw.onInteraction(ix as never);
		expect(ix.reply.mock.calls[0]?.[0]).toEqual({
			content: "apuração ligada em <#c1>: resumo a cada 30 min e thread por estado a cada 1h.",
			ephemeral: true,
		});
		expect(config.all().election).toMatchObject({ enabled: true, channel_id: "c1" });
		expect(messages.messages).toEqual([]);
	});

	it("quem nao e dono nao liga", async () => {
		const { gw, config } = setup();
		const ix = apuracao(true, { user: { id: "u1", username: "ana" } });
		await gw.onInteraction(ix as never);
		expect(ix.reply.mock.calls[0]?.[0]).toEqual({ content: "só o dono mexe na apuração.", ephemeral: true });
		expect(config.all().election.enabled).toBe(false);
	});
});

describe("openThread", () => {
	it("posta o titulo no canal, abre a thread nele e manda os pedacos dentro, em ordem", async () => {
		const { gw, channelSends, threads, threadSends } = setup();
		await gw.openThread("c1", "Apuração por estado: 25/10 19:00", ["um", "dois"]);
		expect(channelSends).toEqual([["c1", "**Apuração por estado: 25/10 19:00**"]]);
		expect(threads).toEqual([["c1", "Apuração por estado: 25/10 19:00"]]);
		expect(threadSends).toEqual([
			["Apuração por estado: 25/10 19:00", "um"],
			["Apuração por estado: 25/10 19:00", "dois"],
		]);
	});

	it("canal inexistente ou sem texto e erro", async () => {
		const { gw, channelSends } = setup();
		await expect(gw.openThread("sumiu", "x", ["oi"])).rejects.toThrow("canal sumiu");
		await expect(gw.openThread("voz", "x", ["oi"])).rejects.toThrow("canal voz");
		expect(channelSends).toEqual([]);
	});
});

describe("erros do cliente Discord", () => {
	it("registra erro de shard no log", () => {
		const { logger, handlers } = setup();
		handlers["shardError"]?.(new Error("conexao caiu"), 0);
		expect(logger.lines).toContain("error shard ERRO: conexao caiu");
	});

	it("exceção numa interação vira log e não escapa do listener", async () => {
		const { logger, handlers } = setup();
		const quebrada = {
			isButton: () => {
				throw new Error("quebrou");
			},
		};
		handlers["interactionCreate"]?.(quebrada);
		await new Promise((r) => setTimeout(r, 10));
		expect(logger.lines).toContain("error interacao ERRO: quebrou");
	});
});

describe("say", () => {
	it("manda os pedacos no canal, em ordem", async () => {
		const { gw, channelSends } = setup();
		await gw.say("c1", ["um", "dois"]);
		expect(channelSends).toEqual([
			["c1", "um"],
			["c1", "dois"],
		]);
	});

	it("canal inexistente ou sem texto e erro", async () => {
		const { gw, channelSends } = setup();
		await expect(gw.say("sumiu", ["oi"])).rejects.toThrow("canal sumiu");
		await expect(gw.say("voz", ["oi"])).rejects.toThrow("canal voz");
		expect(channelSends).toEqual([]);
	});
});
