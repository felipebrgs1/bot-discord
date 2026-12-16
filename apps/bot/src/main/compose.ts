/**
 * Composition root: instancia adapters, injeta nos casos de uso e liga as
 * entradas (Discord, consolidacao, painel). Unico lugar que le o ambiente.
 */

import { readFileSync } from "node:fs";
import type { Server } from "node:http";
import { join } from "node:path";
import type { Client } from "discord.js";
import { DiscordGateway } from "@/adapters/in/discord/gateway.ts";
import { createPanelHandler, startPanel } from "@/adapters/in/http-panel/server.ts";
import { botTools } from "@/adapters/in/pi-tools/bot-tools.ts";
import { startConsolidationLoop } from "@/adapters/in/scheduler/consolidation-loop.ts";
import { startTickLoop } from "@/adapters/in/scheduler/tick-loop.ts";
import { BrainClient } from "@/adapters/out/brain/brain-client.ts";
import { systemClock } from "@/adapters/out/clock/system-clock.ts";
import { FsOutbox } from "@/adapters/out/fs/outbox.ts";
import { AnthropicJsonExtractor } from "@/adapters/out/llm/anthropic-json-extractor.ts";
import { ChatJsonExtractor } from "@/adapters/out/llm/chat-json-extractor.ts";
import { LogBuffer } from "@/adapters/out/log/log-buffer.ts";
import { OpenRouterImageGenerator } from "@/adapters/out/openrouter/openrouter-image-generator.ts";
import { PiChatAgent } from "@/adapters/out/pi-agent/pi-chat-agent.ts";
import { PiSubAgents, type WorkerFactory } from "@/adapters/out/pi-agent/pi-sub-agents.ts";
import { piSessionFactories, type SessionFactory, SessionPool } from "@/adapters/out/pi-agent/session-pool.ts";
import { SqliteConfigStore } from "@/adapters/out/sqlite/config-store.ts";
import { openDatabase } from "@/adapters/out/sqlite/db.ts";
import { SqliteMemoryStore } from "@/adapters/out/sqlite/memory-store.ts";
import { SqliteMessageStore } from "@/adapters/out/sqlite/message-store.ts";
import { SqliteMetrics } from "@/adapters/out/sqlite/metrics.ts";
import { SqliteSoulStore } from "@/adapters/out/sqlite/soul-store.ts";
import { FfmpegCompressor } from "@/adapters/out/ffmpeg/ffmpeg-compressor.ts";
import { HttpFileDownloader } from "@/adapters/out/web/file-downloader.ts";
import { FirecrawlSearch } from "@/adapters/out/web/firecrawl-search.ts";
import { DnsHostGuard } from "@/adapters/out/web/host-guard.ts";
import { FfmpegImageShrinker } from "@/adapters/out/image/ffmpeg-image-shrinker.ts";
import { HttpPageFetcher } from "@/adapters/out/web/http-fetcher.ts";
import { SkidrowCatalog } from "@/adapters/out/web/skidrow-catalog.ts";
import { TavilySearch } from "@/adapters/out/web/tavily-search.ts";
import { TseElectionResults } from "@/adapters/out/tse/tse-election-results.ts";
import { TypeSafeJudge } from "@/adapters/out/typesafe/typesafe-judge.ts";
import { YtDlpDownloader } from "@/adapters/out/ytdlp/ytdlp-downloader.ts";
import { AboutMember } from "@/application/about-member.ts";
import { AgentMemory } from "@/application/agent-memory.ts";
import { Decide } from "@/application/decide.ts";
import { DownloadImages } from "@/application/download-images.ts";
import { DownloadMedia } from "@/application/download-media.ts";
import { FitAttachment } from "@/application/fit-attachment.ts";
import { ElectionControl } from "@/application/election-control.ts";
import { ElectionWatch } from "@/application/election-watch.ts";
import { FeedMemory } from "@/application/feed-memory.ts";
import { GenerateImage } from "@/application/generate-image.ts";
import { IdleNudge } from "@/application/idle-nudge.ts";
import { ImagePromptWriter } from "@/application/image-prompt.ts";
import { MessageLog } from "@/application/message-log.ts";
import { NudgeControl } from "@/application/nudge-control.ts";
import { OutboxDelivery } from "@/application/outbox-delivery.ts";
import { Panel } from "@/application/panel.ts";
import { Persona } from "@/application/persona.ts";
import type { WebSearch } from "@/application/ports/web-search.ts";
import { ReadTextFiles } from "@/application/read-text-files.ts";
import { Recall } from "@/application/recall.ts";
import { ReplyToMessage } from "@/application/reply-to-message.ts";
import { ReviewMemory } from "@/application/review-memory.ts";
import { SearchGames } from "@/application/search-games.ts";
import { Swarm } from "@/application/swarm.ts";
import { parseModelRef } from "@/domain/model-ref.ts";
import { TextCommands } from "@/application/text-commands.ts";
import { WebChat } from "@/application/web-chat.ts";
import { WebResearch } from "@/application/web-research.ts";
import { WebSearchChain } from "@/application/web-search-chain.ts";

/** Frequencia com que o cutucao verifica os canais parados. */
const NUDGE_CHECK_MS = 60_000;

/** Frequencia com que a apuracao olha o total no TSE (os intervalos de post ficam no dominio). */
const ELECTION_CHECK_MS = 60_000;

/** Frequencia com que o historico novo dos canais vai para o servico de memoria. */
const MEMORY_FEED_MS = 30_000;

/** Modelo do /gerar no OpenRouter; OPENROUTER_IMAGE_MODEL tem precedencia. */
const DEFAULT_OPENROUTER_IMAGE_MODEL = "inclusionai/ming-image-0.1-design";

/** Instalado pelo setup do bot Go; YTDLP_BIN tem precedencia. */
const DEFAULT_YTDLP = "/home/ubuntu/bot/botdiscord/bin/yt-dlp";

export type Env = Record<string, string | undefined>;

export interface ComposeOptions {
	dbPath: string;
	/** Raiz do app do bot: personality.md e outbox/ ficam aqui. */
	root: string;
	/** Build do painel (apps/web/dist). */
	webDir: string;
	/** cwd das sessoes do pi. */
	cwd: string;
	env: Env;
	/** Troca a fabrica de sessoes do pi (teste de montagem, sem modelo real). */
	sessionFactory?: SessionFactory;
	/** Troca a fabrica de workers do /swarm (teste de montagem). */
	workerFactory?: WorkerFactory;
	/** Troca o fetch de saida (teste de montagem, sem rede). */
	http?: typeof fetch;
	/** Troca o cliente do Discord (teste de montagem, sem login real). */
	discordClient?: Client;
	/** Troca o servidor do painel (teste de montagem: porta ocupada). */
	startPanel?: typeof startPanel;
}

export function compose(opts: ComposeOptions) {
	const env = (name: string) => opts.env[name] ?? "";

	// Personalidade base (obrigatoria): relida a cada sessao nova, editar vale sem restart.
	const personalityPath = join(opts.root, "personality.md");
	const personality = (): string => {
		let text = "";
		try {
			text = readFileSync(personalityPath, "utf8").trim();
		} catch {
			/* tratado abaixo */
		}
		if (!text) throw new Error(`personality.md ausente ou vazio em ${personalityPath}`);
		return text;
	};
	personality();

	// Adapters de saida
	const log = new LogBuffer();
	const db = openDatabase(opts.dbPath);
	const config = new SqliteConfigStore(db);
	const souls = new SqliteSoulStore(db);
	// Soul e complemento por canal; a base vem do personality.md.
	souls.ensureSeed("");
	const messages = new SqliteMessageStore(db);
	const memories = new SqliteMemoryStore(db);
	const metrics = new SqliteMetrics(db);
	const guard = new DnsHostGuard({ allowPrivate: env("AGENT_ALLOW_PRIVATE") === "1" });
	const fetcher = new HttpPageFetcher(opts.http ? { guard, http: opts.http } : { guard });
	const outbox = new FsOutbox(join(opts.root, "outbox"));
	// Pesquisa: Tavily primeiro, Firecrawl de reserva; so entra quem tem chave no .env.
	const http = opts.http ?? fetch;
	const compressor = new FfmpegCompressor();
	const searchers: WebSearch[] = [];
	if (env("TAVILY_API_KEY")) searchers.push(new TavilySearch({ apiKey: env("TAVILY_API_KEY"), http }));
	if (env("FIRECRAWL_API_KEY")) searchers.push(new FirecrawlSearch({ apiKey: env("FIRECRAWL_API_KEY"), http }));

	// Servico de memoria (apps/brain): opcional; sem BRAIN_URL o bot busca so no SQLite.
	if (env("BRAIN_URL") && !env("BRAIN_API_KEY")) throw new Error("BRAIN_URL definido sem BRAIN_API_KEY");
	const brain = env("BRAIN_URL") ? new BrainClient({ baseUrl: env("BRAIN_URL"), apiKey: env("BRAIN_API_KEY"), http }) : undefined;

	// Casos de uso
	const persona = new Persona(souls, memories, messages, brain, log);
	const memory = new AgentMemory(memories);
	const games = new SearchGames(new SkidrowCatalog(fetcher));
	// Imagem (conversa e /gerar): OpenRouter.
	const imageGenerator = new OpenRouterImageGenerator({
		http,
		apiKey: env("OPENROUTER_API_KEY"),
		model: env("OPENROUTER_IMAGE_MODEL") || DEFAULT_OPENROUTER_IMAGE_MODEL,
	});
	const tools = {
		research: new WebResearch(new WebSearchChain(searchers), fetcher),
		media: new DownloadMedia(new YtDlpDownloader(env("YTDLP_BIN") || DEFAULT_YTDLP, outbox, compressor), guard, log),
		recall: new Recall(messages, brain, log),
		memory,
		images: new GenerateImage(imageGenerator, outbox, systemClock, log),
		games,
		// Decisao (choose, yes_or_no): TypeSafe; sem chave a tool avisa o que falta.
		decide: new Decide(env("TYPESAFE_API_KEY") ? new TypeSafeJudge({ apiKey: env("TYPESAFE_API_KEY"), http }) : undefined),
		...(brain ? { aboutMember: new AboutMember(brain, log) } : {}),
	};
	const fitting = new FitAttachment(new HttpFileDownloader({ guard, http }), compressor, outbox, log);
	const drawing = new GenerateImage(imageGenerator, outbox, systemClock, log);
	// Modelo da conversa: AGENT_MODEL=provider/id no .env; vazio = padrao do pi.
	const agentModelText = env("AGENT_MODEL").trim();
	const agentModel = agentModelText ? parseModelRef(agentModelText) : undefined;
	if (agentModelText && !agentModel) throw new Error(`AGENT_MODEL inválido: "${agentModelText}" (use provider/id)`);
	const factories = piSessionFactories(opts.cwd, (conversationId) => botTools(tools, conversationId), personality, agentModel);
	const pool = new SessionPool(opts.sessionFactory ?? factories.conversations);
	const agent = new PiChatAgent({ pool, metrics, model: () => agentModelText });
	const subAgents = new PiSubAgents({ factory: opts.workerFactory ?? factories.workers, metrics, model: () => agentModelText });
	const swarm = new Swarm(subAgents);
	// /gerar: worker sem tools (nada de chamar o generate_image) com o contexto da Persona.
	const prompting = new ImagePromptWriter({
		agents: subAgents,
		logger: log,
		systemPromptFor: (channelId) => persona.systemPromptFor(channelId),
		turnText: (turn) => persona.turnText(turn),
	});
	const replies = new ReplyToMessage({
		agent,
		clock: systemClock,
		logger: log,
		settings: () => {
			const s = config.all();
			return { cooldownMs: s.bot.reply_cooldown_ms, adminIds: s.discord.admin_ids };
		},
		systemPromptFor: (channelId) => persona.systemPromptFor(channelId),
		turn: (turn) => persona.turn(turn),
		appendix: (channelId) => tools.decide.take(channelId),
		prejudge: (channelId, text) => tools.decide.prejudge(channelId, text),
	});
	const panel = new Panel({ config, souls, sessions: agent, memories, memory, metrics, logs: log, agentModel: agentModelText });
	const webChat = new WebChat({
		messages,
		agent,
		swarm,
		config,
		persona,
		clock: systemClock,
		newId: () => `web-${crypto.randomUUID()}`,
	});

	// Adapters de entrada
	const gateway = new DiscordGateway({
		client: opts.discordClient,
		config,
		replies,
		commands: new TextCommands({
			games,
			souls,
			sessions: agent,
			adminIds: () => config.all().discord.admin_ids,
			// nudge e criado logo abaixo (depende do gateway); so roda depois da montagem.
			nudge: (channelId) => nudge.force(channelId),
		}),
		nudgeControl: new NudgeControl({ config, adminIds: () => config.all().discord.admin_ids }),
		electionControl: new ElectionControl({ config, adminIds: () => config.all().discord.admin_ids }),
		games,
		images: new DownloadImages(fetcher, new FfmpegImageShrinker()),
		texts: new ReadTextFiles(fetcher),
		media: tools.media,
		fitting,
		drawing,
		prompting,
		outbox: new OutboxDelivery(outbox, log),
		history: new MessageLog(messages, log),
		logger: log,
		clock: systemClock,
	});
	// Cutucao de canal parado: fala pelo gateway, que grava no historico e marca o cutucao.
	const nudge = new IdleNudge({
		messages,
		agents: subAgents,
		clock: systemClock,
		logger: log,
		settings: () => {
			const s = config.all();
			return { channelIds: s.discord.channel_ids, nudge: s.nudge };
		},
		instructionsFor: (channelId) => [personality(), persona.systemPromptFor(channelId)].filter(Boolean).join("\n\n"),
		send: (channelId, chunks) => gateway.say(channelId, chunks),
	});
	// Apuracao de presidente (/apuracao): TSE publico, sem chave.
	const election = new ElectionWatch({
		results: new TseElectionResults({ http }),
		config,
		clock: systemClock,
		logger: log,
		post: (channelId, chunks) => gateway.say(channelId, chunks),
		openThread: (channelId, name, chunks) => gateway.openThread(channelId, name, chunks),
	});
	const panelDeps = {
		panel,
		chat: webChat,
		logger: log,
		webDir: opts.webDir,
		password: env("DASHBOARD_PASSWORD"),
	};

	const memoryFeed = brain
		? new FeedMemory({ messages, feed: brain, logger: log, channels: () => config.all().discord.channel_ids })
		: undefined;

	const chatKey = env("CHAT_API_KEY") || env("OPENCODE_API_KEY");
	/** Revisao de memoria com o modelo do config de agora; undefined sem chave ou sem chat.model. */
	const review = (): ReviewMemory | undefined => {
		const { chat } = config.all();
		if (!chatKey || !chat.model) return undefined;
		const opts = { baseUrl: chat.base_url, apiKey: chatKey, model: chat.model, http, metrics };
		const extractor = chat.protocol === "anthropic" ? new AnthropicJsonExtractor(opts) : new ChatJsonExtractor(opts);
		return new ReviewMemory({ messages, store: memories, memory, logger: log, extractor });
	};
	const startConsolidation = (): (() => void) | undefined => {
		const reviewer = review();
		if (!reviewer) {
			log.warn("sem CHAT_API_KEY/OPENCODE_API_KEY ou chat.model: consolidação desligada");
			return undefined;
		}
		const boot = config.all();
		return startConsolidationLoop(reviewer, {
			channels: () => config.all().discord.channel_ids,
			batchSize: boot.memory.batch_size,
			intervalMs: boot.memory.interval_ms,
		});
	};

	return {
		log,
		db,
		config,
		agent,
		tools: (conversationId: string) => botTools(tools, conversationId),
		drawing,
		prompting,
		nudge,
		election,
		review,
		memoryFeed,
		personality,
		panelHandler: () => createPanelHandler(panelDeps),

		/** Liga Discord, consolidacao, cutucao, apuracao e painel; devolve o desligamento. */
		async start(): Promise<() => Promise<void>> {
			const token = env("DISCORD_TOKEN");
			if (!token) throw new Error("DISCORD_TOKEN não definido no ambiente");
			const stopConsolidation = startConsolidation();
			// Painel antes do login: porta ocupada falha sem gastar identify da cota do Discord.
			const port = env("DASHBOARD_PORT") ? Number(env("DASHBOARD_PORT")) : 8080;
			let server: Server | undefined;
			if (port > 0) {
				server = await (opts.startPanel ?? startPanel)(panelDeps, port, env("DASHBOARD_HOST") || "127.0.0.1");
				log.info(`painel em http://127.0.0.1:${port}`);
			}
			await gateway.start(token);
			const stopNudge = startTickLoop(nudge, NUDGE_CHECK_MS);
			const stopElection = startTickLoop(election, ELECTION_CHECK_MS);
			const stopMemoryFeed = memoryFeed ? startTickLoop(memoryFeed, MEMORY_FEED_MS) : undefined;
			let stopping = false;
			return async () => {
				if (stopping) return;
				stopping = true;
				stopConsolidation?.();
				stopNudge();
				stopElection();
				stopMemoryFeed?.();
				config.dispose();
				replies.stop();
				await gateway.stop();
				pool.dispose();
				if (server) await new Promise<void>((r) => server?.close(() => r()));
				db.close();
			};
		},
	};
}
