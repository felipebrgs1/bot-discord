/**
 * Qualidade do video baixado: a maior resolucao cujo tamanho estimado cabe no
 * teto de anexo, nunca abaixo de 240p.
 */

export const MEDIA_MIN_HEIGHT = 240;

/** Teto de anexo do Discord: vale para download, compressao e anexo do usuario. */
export const MEDIA_MAX_BYTES = 20 << 20;

/** Teto do arquivo-fonte aceito para recompressao (o anexo do usuario). */
export const MEDIA_SOURCE_CAP_BYTES = 200 << 20;

const VIDEO_EXTENSIONS = new Set(["mp4", "mov", "mkv", "webm", "m4v", "avi", "mpg", "mpeg", "wmv", "flv", "ts", "3gp"]);

/** Anexo do /baixar: video por content-type ou extensao. */
export function isMediaFile(name: string, contentType: string | null | undefined): boolean {
	if (contentType?.startsWith("video/")) return true;
	const dot = name.lastIndexOf(".");
	return dot > 0 && VIDEO_EXTENSIONS.has(name.slice(dot + 1).toLowerCase());
}

/** Nome do anexo sem caminho (nem Windows), sem pontos iniciais e sem vazio. */
export function safeMediaName(name: string): string {
	const base = (name.split(/[\\/]/).pop() ?? "").replace(/^\.+/, "").trim();
	return base || "video.mp4";
}

/** Formato oferecido pela plataforma (traduzido pelo adapter). */
export interface MediaFormat {
	id: string;
	height: number | null;
	hasVideo: boolean;
	hasAudio: boolean;
	bytes: number | null;
	tbrKbps: number | null;
}

function sizeOf(f: MediaFormat, durationSec: number): number | null {
	if (f.bytes !== null && f.bytes > 0) return f.bytes;
	if (f.tbrKbps !== null && f.tbrKbps > 0 && durationSec > 0) return (f.tbrKbps * 1000 * durationSec) / 8;
	return null;
}

/**
 * Seletor de formato (`video+audio` ou formato unico) ou null se nada de
 * tamanho conhecido cabe em `maxBytes` a partir de 240p.
 */
export function pickMediaFormat(formats: readonly MediaFormat[], durationSec: number, maxBytes: number): string | null {
	const sized = formats.flatMap((f) => {
		const bytes = sizeOf(f, durationSec);
		return bytes === null ? [] : [{ f, bytes }];
	});
	const audios = sized.filter(({ f }) => f.hasAudio && !f.hasVideo);
	const candidates: { id: string; height: number; bytes: number }[] = [];
	for (const { f, bytes } of sized) {
		if (!f.hasVideo || f.height === null || f.height < MEDIA_MIN_HEIGHT) continue;
		if (f.hasAudio || audios.length === 0) candidates.push({ id: f.id, height: f.height, bytes });
		else for (const a of audios) candidates.push({ id: `${f.id}+${a.f.id}`, height: f.height, bytes: bytes + a.bytes });
	}
	const best = candidates
		.filter((c) => c.bytes <= maxBytes)
		.sort((a, b) => b.height - a.height || b.bytes - a.bytes)[0];
	return best?.id ?? null;
}
