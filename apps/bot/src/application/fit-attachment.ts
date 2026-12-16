/** Anexo do /baixar: baixa o video do usuario para o outbox e comprime se passar do teto. */

import { parseHttpUrl } from "@/domain/http-url.ts";
import { MEDIA_MAX_BYTES, MEDIA_SOURCE_CAP_BYTES, isMediaFile, safeMediaName } from "@/domain/media-quality.ts";
import type { FileDownloader } from "./ports/file-downloader.ts";
import type { Logger } from "./ports/logger.ts";
import type { MediaCompressor } from "./ports/media-compressor.ts";
import type { Outbox } from "./ports/outbox.ts";

export interface AttachmentInput {
	/** URL do anexo (CDN do Discord). */
	url: string;
	name: string;
	contentType?: string | null;
	/** Tamanho anunciado pelo Discord (quando conhecido). */
	size?: number | null;
	channelId: string;
}

/** ok: ha arquivo novo no outbox do canal. */
export interface AttachmentOutcome {
	ok: boolean;
	text: string;
}

const fail = (text: string): AttachmentOutcome => ({ ok: false, text });
const mb = (bytes: number) => (bytes / 1048576).toFixed(1);
const errorText = (err: unknown) => (err instanceof Error ? err.message : String(err));

export class FitAttachment {
	private readonly downloader: FileDownloader;
	private readonly compressor: MediaCompressor;
	private readonly outbox: Outbox;
	private readonly logger: Logger;

	constructor(downloader: FileDownloader, compressor: MediaCompressor, outbox: Outbox, logger: Logger) {
		this.downloader = downloader;
		this.compressor = compressor;
		this.outbox = outbox;
		this.logger = logger;
	}

	async run(input: AttachmentInput): Promise<AttachmentOutcome> {
		const url = parseHttpUrl(input.url);
		if (!url) return fail("erro: URL do anexo inválida");
		if (!isMediaFile(input.name, input.contentType)) return fail("erro: só aceito arquivo de vídeo (mp4, mov, webm, mkv...)");
		if (input.size !== null && input.size !== undefined && input.size > MEDIA_SOURCE_CAP_BYTES) {
			return fail(`erro: arquivo de ${(input.size / 1048576).toFixed(0)} MB — o teto de fonte é 200 MB`);
		}
		const name = await this.freeName(input.channelId, safeMediaName(input.name));
		const path = `${this.outbox.dirFor(input.channelId)}/${name}`;
		let bytes: number;
		try {
			bytes = await this.downloader.download(url.toString(), path, MEDIA_SOURCE_CAP_BYTES);
		} catch (err) {
			this.logger.error(`attachment_download_failed canal=${input.channelId}: ${errorText(err)}`);
			return fail(`erro no download: ${errorText(err)}`);
		}
		if (bytes <= MEDIA_MAX_BYTES) {
			await this.outbox.adopt(input.channelId, name);
			return { ok: true, text: `ok: ${name} (${mb(bytes)} MB) será enviado como anexo.` };
		}
		try {
			const final = await this.compressor.compressToFit(path, MEDIA_MAX_BYTES);
			await this.outbox.adopt(input.channelId, name);
			return { ok: true, text: `ok: ${name} comprimido de ${mb(bytes)} MB para ${mb(final)} MB; será enviado como anexo.` };
		} catch (err) {
			await this.outbox.discard(path);
			this.logger.error(`attachment_compress_failed canal=${input.channelId}: ${errorText(err)}`);
			return fail(`erro: ${name} não coube no teto de anexo (${errorText(err)})`);
		}
	}

	/** Se o nome ja esta pendente no canal, soma sufixo -2, -3... */
	private async freeName(channelId: string, name: string): Promise<string> {
		const taken = new Set(await this.outbox.pending(channelId));
		if (!taken.has(`${this.outbox.dirFor(channelId)}/${name}`)) return name;
		const dot = name.lastIndexOf(".");
		const stem = dot > 0 ? name.slice(0, dot) : name;
		const ext = dot > 0 ? name.slice(dot) : "";
		for (let i = 2; ; i++) {
			const candidate = `${stem}-${i}${ext}`;
			if (!taken.has(`${this.outbox.dirFor(channelId)}/${candidate}`)) return candidate;
		}
	}
}
