/**
 * Adapter de entrada do Discord: traduz eventos do discord.js em chamadas aos
 * casos de uso. Regras (gatilho, fila, cooldown, busca de jogo) ficam fora.
 */

import {
	Client,
	Events,
	GatewayIntentBits,
	type ChatInputCommandInteraction,
	type Interaction,
	type Message,
	type OmitPartialGroupDMChannel,
} from "discord.js";
import type { DownloadImages } from "@/application/download-images.ts";
import type { ReadTextFiles } from "@/application/read-text-files.ts";
import type { DownloadMedia } from "@/application/download-media.ts";
import type { FitAttachment } from "@/application/fit-attachment.ts";
import type { ElectionControl } from "@/application/election-control.ts";
import type { GenerateImage } from "@/application/generate-image.ts";
import type { ImagePromptWriter } from "@/application/image-prompt.ts";
import type { MessageLog } from "@/application/message-log.ts";
import type { NudgeControl } from "@/application/nudge-control.ts";
import type { OutboxDelivery } from "@/application/outbox-delivery.ts";
import type { Clock } from "@/application/ports/clock.ts";
import type { ConfigStore } from "@/application/ports/config-store.ts";
import type { Logger } from "@/application/ports/logger.ts";
import type { RecommendGames } from "@/application/recommend-games.ts";
import type { ReplyToMessage } from "@/application/reply-to-message.ts";
import type { SearchGames } from "@/application/search-games.ts";
import type { TextCommands } from "@/application/text-commands.ts";
import type { GameHit } from "@/domain/game.ts";
import type { ImageData } from "@/domain/image.ts";
import { splitMessage } from "@/domain/reply-split.ts";
import type { BotSettings } from "@/domain/settings.ts";
import { type ChannelAccess, isAllowedChannel, shouldReply } from "@/domain/trigger.ts";
import { APURACAO_COMMAND_JSON } from "./apuracao.ts";
import { BAIXAR_COMMAND_JSON } from "./baixar.ts";
import { CUTUCAR_COMMAND_JSON } from "./cutucar.ts";
import { GERAR_COMMAND_JSON } from "./gerar.ts";
import { collectImageUrls, type ImageCarrier, imagesOf, mergeUrls, textFilesOf, valuesOf } from "./attachments.ts";
import { LISTA_COMMAND_JSON, listaEmbed, MAGNET_BUTTON_PREFIX, magnetRow } from "./lista.ts";
import { RECOMENDAR_COMMAND_JSON } from "./recomendar.ts";
import { discordReplyTarget } from "./reply-target.ts";

type GuildMessage = OmitPartialGroupDMChannel<Message<boolean>>;

const LISTA_TTL_MS = 15 * 60 * 1000;

const errorText = (err: unknown) => (err instanceof Error ? err.message : String(err));

function channelAccess(settings: BotSettings): ChannelAccess {
	return { guildId: settings.discord.guild_id, channelIds: settings.discord.channel_ids };
}

export function isEligibleChannel(message: Message, settings: BotSettings): boolean {
	return isAllowedChannel({ guildId: message.guildId, channelId: message.channelId }, channelAccess(settings));
}

export function isTrigger(message: GuildMessage, botUserId: string): boolean {
	const refId = message.reference?.messageId;
	return shouldReply({
		fromBot: message.author.bot,
		fromSystem: message.author.system,
		viaWebhook: Boolean(message.webhookId),
		mentionsBot: message.mentions.has(botUserId),
		repliesToBot: refId ? message.channel.messages.cache.get(refId)?.author.id === botUserId : false,
	});
}

/** Mensagem respondida: texto, autor, fotos e arquivos. */
type ReferencedMessage = ImageCarrier & {
	cleanContent?: string;
	author?: { id: string; username: string; globalName?: string | null };
	member?: { displayName: string } | null;
};

/** Mensagem respondida (reply com foto ou arquivo): falha isolada = sem anexo extra. */
async function referencedMessage(m: GuildMessage): Promise<ReferencedMessage | null> {
	const refId = m.reference?.messageId;
	const fetch = (m.channel.messages as unknown as { fetch?: (id: string) => Promise<ReferencedMessage> }).fetch;
	if (!refId || typeof fetch !== "function") return null;
	try {
		return await fetch.call(m.channel.messages, refId);
	} catch {
		return null;
	}
}

export interface GatewayDeps {
	config: ConfigStore;
	replies: ReplyToMessage;
	commands: TextCommands;
	/** Toggle e tempo do cutucao (/cutucar). */
	nudgeControl: NudgeControl;
	/** Toggle da apuracao de presidente (/apuracao). */
	electionControl: ElectionControl;
	games: SearchGames;
	images: DownloadImages;
	/** Anexos de texto (message.txt, .md) da mensagem e da respondida. */
	texts: ReadTextFiles;
	media: DownloadMedia;
	/** Anexo do /baixar: baixa para o outbox e comprime se passar do teto. */
	fitting: FitAttachment;
	/** Gerador do /gerar (OpenRouter). */
	drawing: GenerateImage;
	/** Reescreve o pedido do /gerar com o contexto do canal. */
	prompting: ImagePromptWriter;
	/** /recomendar: jogos a partir da biblioteca da Steam. */
	recommending: RecommendGames;
	outbox: OutboxDelivery;
	history: MessageLog;
	logger: Logger;
	clock: Clock;
	client?: Client;
}

export class DiscordGateway {
	private readonly deps: GatewayDeps;
	private readonly client: Client;
	private readonly listaTop = new Map<string, { hits: GameHit[]; at: number }>();
	private botUserId = "";

	constructor(deps: GatewayDeps) {
		this.deps = deps;
		this.client =
			deps.client ??
			new Client({
				intents: [
					GatewayIntentBits.Guilds,
					GatewayIntentBits.GuildMessages,
					// Privilegiado: ligar "Message Content Intent" no portal de dev.
					GatewayIntentBits.MessageContent,
				],
			});
	}

	async start(token: string): Promise<void> {
		this.client.once(Events.ClientReady, (c) => {
			this.botUserId = c.user.id;
			this.deps.logger.info(`logado no Discord como ${c.user.tag}`);
			void this.registerCommands();
		});
		// Erro de evento vira log: promise solta sem catch derrubaria o processo.
		this.client.on(Events.ShardError, (err) => this.deps.logger.error(`shard ERRO: ${errorText(err)}`));
		this.client.on(Events.MessageCreate, (m) => void this.onMessage(m as Message).catch((err) => this.deps.logger.error(`mensagem ERRO: ${errorText(err)}`)));
		this.client.on(Events.InteractionCreate, (i) => void this.onInteraction(i as Interaction).catch((err) => this.deps.logger.error(`interacao ERRO: ${errorText(err)}`)));
		await this.client.login(token);
	}

	async stop(): Promise<void> {
		this.client.destroy();
	}

	/** Slash commands na guild (instantaneo; global demoraria ate 1h). */
	private async registerCommands(): Promise<void> {
		const commands = [LISTA_COMMAND_JSON, BAIXAR_COMMAND_JSON, GERAR_COMMAND_JSON, RECOMENDAR_COMMAND_JSON, CUTUCAR_COMMAND_JSON, APURACAO_COMMAND_JSON];
		try {
			const guildId = this.deps.config.all().discord.guild_id;
			if (guildId) await (await this.client.guilds.fetch(guildId)).commands.set(commands);
			else await this.client.application?.commands.set(commands);
			this.deps.logger.info("slash commands registrados: /lista, /baixar, /gerar, /recomendar, /cutucar, /apuracao");
		} catch (err) {
			this.deps.logger.error(`slash commands ERRO: ${errorText(err)}`);
		}
	}

	/** Slash commands sem LLM (nunca caem em recusa do modelo) + botoes do /lista. */
	async onInteraction(interaction: Interaction): Promise<void> {
		if (interaction.isButton()) {
			await this.onMagnetButton(interaction);
			return;
		}
		if (!interaction.isChatInputCommand()) return;
		const handler = {
			lista: this.onLista,
			baixar: this.onBaixar,
			gerar: this.onGerar,
			recomendar: this.onRecomendar,
			cutucar: this.onCutucar,
			apuracao: this.onApuracao,
		}[interaction.commandName];
		if (!handler) return;
		const place = { guildId: interaction.guildId, channelId: interaction.channelId };
		if (!isAllowedChannel(place, channelAccess(this.deps.config.all()))) {
			await interaction.reply({ content: "comando indisponível neste canal.", ephemeral: true }).catch(() => undefined);
			return;
		}
		await handler.call(this, interaction);
	}

	/** /cutucar: config do dono, resposta so para ele e fora do historico (nao conta como fala no canal). */
	private async onCutucar(interaction: ChatInputCommandInteraction): Promise<void> {
		const content = this.deps.nudgeControl.apply({
			authorId: interaction.user.id,
			enabled: interaction.options.getBoolean("ligado") ?? undefined,
			idleMin: interaction.options.getInteger("minutos") ?? undefined,
		});
		await interaction.reply({ content, ephemeral: true });
	}

	/** /apuracao: como o /cutucar, efemero e fora do historico; ligar fixa este canal. */
	private async onApuracao(interaction: ChatInputCommandInteraction): Promise<void> {
		const content = this.deps.electionControl.apply({
			authorId: interaction.user.id,
			channelId: interaction.channelId,
			enabled: interaction.options.getBoolean("ligado") ?? undefined,
		});
		await interaction.reply({ content, ephemeral: true });
	}

	/** /baixar: por URL (plataformas) ou por anexo (comprime se passar do teto); anexo na resposta e follow-ups. */
	private async onBaixar(interaction: ChatInputCommandInteraction): Promise<void> {
		const file = interaction.options.getAttachment("arquivo");
		const url = interaction.options.getString("url")?.trim() || "";
		if (!file && !url) {
			await interaction.reply({ content: "manda um link ou anexa um vídeo no /baixar.", ephemeral: true }).catch(() => undefined);
			return;
		}
		if (file && url) {
			await interaction.reply({ content: "manda só um: link ou arquivo.", ephemeral: true }).catch(() => undefined);
			return;
		}
		try {
			// yt-dlp + recompressao levam bem mais que 3s.
			await interaction.deferReply();
			this.deps.history.record({
				channelId: interaction.channelId,
				authorId: interaction.user.id,
				authorName: interaction.user.username,
				messageId: interaction.id,
				body: file ? `/baixar [arquivo ${file.name}]` : `/baixar ${url}`,
			});
			const outcome = file
				? await this.deps.fitting.run({
						url: file.url,
						name: file.name ?? "video.mp4",
						contentType: file.contentType,
						size: file.size,
						channelId: interaction.channelId,
					})
				: await this.deps.media.fetch(url, interaction.channelId);
			if (!outcome.ok) {
				await interaction.editReply(outcome.text);
				return;
			}
			let sent = 0;
			await this.deps.outbox.deliver(interaction.channelId, async (path) => {
				const payload = { files: [{ attachment: path }] };
				if (sent === 0) await interaction.editReply(payload);
				else await interaction.followUp(payload);
				sent++;
			});
			if (sent === 0) await interaction.editReply("não rolou: o Discord recusou o anexo");
		} catch (err) {
			const msg = `não rolou: ${errorText(err)}`;
			if (interaction.deferred) await interaction.editReply(msg).catch(() => undefined);
			else await interaction.reply({ content: msg, ephemeral: true }).catch(() => undefined);
		}
	}

	/** /gerar: o sub-agente prepara o prompt; imagem como anexo da resposta, com o pedido como texto. */
	private async onGerar(interaction: ChatInputCommandInteraction): Promise<void> {
		const request = interaction.options.getString("prompt", true).trim();
		try {
			// Prompt + geracao levam de segundos a minutos.
			await interaction.deferReply();
			const author = {
				channelId: interaction.channelId,
				authorId: interaction.user.id,
				authorName: interaction.user.username,
				messageId: interaction.id,
			};
			this.deps.history.record({ ...author, body: `/gerar ${request}` });
			const prompt = await this.deps.prompting.write({ ...author, text: request });
			this.deps.logger.info(`gerar canal=${interaction.channelId} prompt=${prompt.slice(0, 500)}`);
			const outcome = await this.deps.drawing.create(prompt, interaction.channelId);
			if (!outcome.ok) {
				await interaction.editReply(outcome.text);
				return;
			}
			let sent = false;
			await this.deps.outbox.deliver(interaction.channelId, async (path) => {
				await interaction.editReply({ content: request, files: [{ attachment: path }] });
				sent = true;
			});
			if (!sent) await interaction.editReply("não rolou: o Discord recusou o anexo");
		} catch (err) {
			const msg = `não rolou: ${errorText(err)}`;
			if (interaction.deferred) await interaction.editReply(msg).catch(() => undefined);
			else await interaction.reply({ content: msg, ephemeral: true }).catch(() => undefined);
		}
	}

	/** /recomendar: o texto do sub-agente como resposta; o que passar de uma mensagem vai em follow-ups. */
	private async onRecomendar(interaction: ChatInputCommandInteraction): Promise<void> {
		const profileUrl = interaction.options.getString("perfil", true).trim();
		try {
			// Steam + modelo levam bem mais que 3s.
			await interaction.deferReply();
			this.deps.history.record({
				channelId: interaction.channelId,
				authorId: interaction.user.id,
				authorName: interaction.user.username,
				messageId: interaction.id,
				body: `/recomendar ${profileUrl}`,
			});
			const text = await this.deps.recommending.run({ channelId: interaction.channelId, authorName: interaction.user.username, profileUrl });
			const [first, ...rest] = splitMessage(text);
			await interaction.editReply(first ?? "");
			for (const chunk of rest) await interaction.followUp(chunk);
		} catch (err) {
			const msg = `não rolou: ${errorText(err)}`;
			if (interaction.deferred) await interaction.editReply(msg).catch(() => undefined);
			else await interaction.reply({ content: msg, ephemeral: true }).catch(() => undefined);
		}
	}

	/** /lista: embed com o top 3 e botoes 1/2/3 com o magnet. */
	private async onLista(interaction: ChatInputCommandInteraction): Promise<void> {
		const jogo = interaction.options.getString("jogo", true).trim();
		try {
			// A busca leva segundos: defer primeiro (limite de 3s do Discord).
			await interaction.deferReply();
			const found = await this.deps.games.search(jogo);
			this.deps.history.record({
				channelId: interaction.channelId,
				authorId: interaction.user.id,
				authorName: interaction.user.username,
				messageId: interaction.id,
				body: `/lista ${jogo}`,
			});
			if (found.hits.length === 0) {
				await interaction.editReply(found.text);
				return;
			}
			this.remember(this.listaTop, interaction.channelId, { hits: found.hits }, LISTA_TTL_MS);
			await interaction.editReply({
				embeds: [listaEmbed(found.displayName, found.hits, found.correctedFrom)],
				components: magnetRow(found.hits.length),
			});
		} catch (err) {
			const msg = `não rolou: ${errorText(err)}`;
			if (interaction.deferred) await interaction.editReply(msg).catch(() => undefined);
			else await interaction.reply({ content: msg, ephemeral: true }).catch(() => undefined);
		}
	}

	private async onMagnetButton(interaction: Interaction): Promise<void> {
		if (!interaction.isButton() || !interaction.customId.startsWith(MAGNET_BUTTON_PREFIX)) return;
		const idx = Number(interaction.customId.slice(MAGNET_BUTTON_PREFIX.length));
		const hit = this.fresh(this.listaTop, interaction.channelId, LISTA_TTL_MS)?.hits[idx];
		if (!hit) {
			await interaction.reply({ content: "lista expirou — rode /lista de novo.", ephemeral: true }).catch(() => undefined);
			return;
		}
		try {
			await interaction.deferReply();
			const magnet = await this.deps.games.magnet(hit.url);
			this.deps.history.record({
				channelId: interaction.channelId,
				authorId: interaction.user.id,
				authorName: interaction.user.username,
				messageId: interaction.id,
				body: `magnet ${idx + 1}. ${hit.title}`,
			});
			await interaction.editReply(`${idx + 1}. ${hit.title}\n${magnet}`);
		} catch (err) {
			const msg = `não rolou: ${errorText(err)}`;
			if (interaction.deferred) await interaction.editReply(msg).catch(() => undefined);
			else await interaction.reply({ content: msg, ephemeral: true }).catch(() => undefined);
		}
	}

	/** Manda texto num canal sem mensagem de origem (cutucao). */
	async say(channelId: string, chunks: readonly string[]): Promise<void> {
		const channel = await this.client.channels.fetch(channelId);
		if (!channel?.isSendable()) throw new Error(`canal ${channelId} não aceita mensagem`);
		for (const chunk of chunks) await channel.send(chunk);
	}

	/** Posta o titulo no canal, abre uma thread nessa mensagem e manda o texto dentro (apuracao por estado). */
	async openThread(channelId: string, name: string, chunks: readonly string[]): Promise<void> {
		const channel = await this.client.channels.fetch(channelId);
		if (!channel?.isSendable()) throw new Error(`canal ${channelId} não aceita mensagem`);
		const starter = await channel.send(`**${name}**`);
		// Limite do Discord para nome de thread.
		const thread = await starter.startThread({ name: name.slice(0, 100) });
		for (const chunk of chunks) await thread.send(chunk);
	}

	private async onMessage(message: Message): Promise<void> {
		const { config, logger, history, commands, replies, images, texts } = this.deps;
		const eligible = isEligibleChannel(message, config.all());
		logger.info(`msg canal=${message.channelId} autor=${message.author?.id} guild=${message.guildId} eligible=${eligible}`);
		if (!eligible) return;
		const m = message as GuildMessage;
		// URLs primeiro (barato): propria + respondida; download so se disparar.
		const ref = await referencedMessage(m);
		const direct = mergeUrls(collectImageUrls(valuesOf(m.attachments), valuesOf(m.stickers)), ref ? imagesOf(ref) : []);
		const ownFiles = textFilesOf(m);
		// Apelido no servidor > nome global > username; mencoes como @nome (nao <@id>).
		const authorName = m.member?.displayName ?? m.author.globalName ?? m.author.username;
		const content = m.cleanContent;
		history.record({
			channelId: m.channelId,
			authorId: m.author.id,
			authorName,
			messageId: m.id,
			body: `${content}${direct.length > 0 ? " [imagem]" : ""}${ownFiles.map((f) => ` [arquivo ${f.name}]`).join("")}`,
			replyTo: m.reference?.messageId,
			fromBot: m.author.bot,
		});
		if (!m.author.bot && (m.content.startsWith("!") || m.content.startsWith("/"))) {
			try {
				const answer = await commands.handle({ channelId: m.channelId, authorId: m.author.id, text: m.content });
				if (answer !== null) {
					if (answer) await m.reply(answer);
					return;
				}
			} catch (err) {
				logger.error(`comando ERRO: ${errorText(err)}`);
				return;
			}
		}
		const trigger = this.botUserId !== "" && isTrigger(m, this.botUserId);
		logger.info(`msg trigger=${trigger} mencoes=${m.mentions.users.size}`);
		if (!trigger) return;
		// So a imagem da propria mensagem e da respondida: foto antiga do canal nao vira assunto.
		const downloaded: ImageData[] = await images.run(direct).catch(() => []);
		const files = await texts.run([...ownFiles, ...(ref ? textFilesOf(ref) : [])]).catch(() => "");
		const said = content || (downloaded.length > 0 && !files ? "(imagem anexada)" : "");
		const text = [said, files].filter(Boolean).join("\n\n");
		const target = discordReplyTarget(m, this.botUserId, () =>
			this.deps.outbox.deliver(m.channelId, async (path) => {
				await m.channel.send({ files: [{ attachment: path }] });
			}),
		);
		const repliedTo = ref?.author
			? {
					authorName: ref.member?.displayName ?? ref.author.globalName ?? ref.author.username,
					body: ref.cleanContent || (imagesOf(ref).length > 0 ? "[imagem]" : ""),
					fromBot: ref.author.id === this.botUserId,
				}
			: undefined;
		const mentionedIds =
			typeof (m.mentions.users as { values?: () => Iterable<{ id: string; bot?: boolean }> }).values === "function"
				? [...m.mentions.users.values()]
						.filter((u) => !u.bot && u.id !== this.botUserId && u.id !== m.author.id)
						.map((u) => u.id)
				: [];
		const incoming = {
			channelId: m.channelId,
			authorId: m.author.id,
			authorName,
			messageId: m.id,
			text,
			images: downloaded,
			repliedTo: repliedTo?.body ? repliedTo : undefined,
			...(mentionedIds.length > 0 ? { mentionedIds } : {}),
		};
		if (!replies.submit(incoming, target)) {
			logger.warn(`fila cheia canal=${m.channelId}: mensagem descartada`);
		}
	}

	private remember<T extends object>(cache: Map<string, T & { at: number }>, key: string, value: T, ttlMs: number): void {
		const now = this.deps.clock.now();
		for (const [k, e] of cache) if (now - e.at > ttlMs) cache.delete(k);
		cache.set(key, { ...value, at: now });
	}

	private fresh<T extends { at: number }>(cache: Map<string, T>, key: string, ttlMs: number): T | undefined {
		const e = cache.get(key);
		if (e && this.deps.clock.now() - e.at <= ttlMs) return e;
		cache.delete(key);
		return undefined;
	}
}
