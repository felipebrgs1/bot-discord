/**
 * MediaDownloader via yt-dlp para o outbox do canal. Sonda os formatos e baixa
 * a maior resolucao que cabe no teto (minimo 240p). Arquivo acima do teto vai
 * para o MediaCompressor (ffmpeg); se nao couber, descartado.
 */

import { execFile } from "node:child_process";
import { mkdir, readdir, rm, stat } from "node:fs/promises";
import { join } from "node:path";
import type { MediaDownloader, MediaResult } from "@/application/ports/media-downloader.ts";
import type { MediaCompressor } from "@/application/ports/media-compressor.ts";
import type { Outbox } from "@/application/ports/outbox.ts";
import { MEDIA_MAX_BYTES, type MediaFormat, pickMediaFormat } from "@/domain/media-quality.ts";

/** Teto do download bruto no seletor de reserva (depois recomprime). */
const DOWNLOAD_CAP_BYTES = 200 << 20;
/** Tamanho desconhecido: ate 720p, que e onde a recompressao comeca. */
const FALLBACK_FORMAT = "bv*[height<=720]+ba/b[height<=720]/bv*+ba/b";
/** Parte que o yt-dlp grava antes de juntar: <id>.f<formato>.<ext>. */
const UNMERGED_PART = /\.f[^.]+\.[^.]+$/;
const mb = (bytes: number) => (bytes / 1048576).toFixed(1);

/** `out`: stdout + stderr (para erro); `stdout`: so a saida util. */
function run(cmd: string, args: string[], timeoutMs: number): Promise<{ ok: boolean; out: string; stdout: string }> {
	return new Promise((resolve) => {
		execFile(cmd, args, { timeout: timeoutMs, maxBuffer: 64 << 20 }, (err, stdout, stderr) => {
			const out = `${stdout}${stderr}`.trim();
			resolve(err ? { ok: false, out: out || err.message, stdout } : { ok: true, out, stdout });
		});
	});
}

const numberOr = (v: unknown): number | null => (typeof v === "number" && Number.isFinite(v) ? v : null);

/** JSON do `yt-dlp -J` -> formatos do dominio. */
function parseProbe(json: string): { durationSec: number; formats: MediaFormat[] } {
	const info = JSON.parse(json) as { duration?: unknown; formats?: unknown };
	const raw = Array.isArray(info.formats) ? (info.formats as Record<string, unknown>[]) : [];
	// Como no yt-dlp: so "none" e ausente; codec desconhecido conta como presente.
	const has = (codec: unknown) => codec !== "none";
	return {
		durationSec: numberOr(info.duration) ?? 0,
		formats: raw.map((f) => ({
			id: String(f["format_id"]),
			height: numberOr(f["height"]),
			hasVideo: has(f["vcodec"]),
			hasAudio: has(f["acodec"]),
			bytes: numberOr(f["filesize"]) ?? numberOr(f["filesize_approx"]),
			tbrKbps: numberOr(f["tbr"]),
		})),
	};
}

export class YtDlpDownloader implements MediaDownloader {
	private readonly bin: string;
	private readonly outbox: Outbox;
	private readonly compressor: MediaCompressor;

	constructor(bin: string, outbox: Outbox, compressor: MediaCompressor) {
		this.bin = bin;
		this.outbox = outbox;
		this.compressor = compressor;
	}

	/** Seletor -f: o melhor formato que cabe ou a reserva para recomprimir. */
	private async chooseFormat(url: string): Promise<{ ok: true; format: string } | { ok: false; out: string }> {
		const r = await run(this.bin, ["-J", "--no-playlist", "--", url], 60_000);
		if (!r.ok) return { ok: false, out: r.out };
		let probe: ReturnType<typeof parseProbe>;
		try {
			probe = parseProbe(r.stdout);
		} catch {
			return { ok: true, format: FALLBACK_FORMAT };
		}
		return { ok: true, format: pickMediaFormat(probe.formats, probe.durationSec, MEDIA_MAX_BYTES) ?? FALLBACK_FORMAT };
	}

	async download(url: string, channelId: string): Promise<MediaResult> {
		const dir = this.outbox.dirFor(channelId);
		await mkdir(dir, { recursive: true });
		const choice = await this.chooseFormat(url);
		if (!choice.ok) return { kind: "failed", output: choice.out };
		const started = Date.now();
		const r = await run(
			this.bin,
			[
				"--no-playlist", "-f", choice.format, "--merge-output-format", "mp4",
				"--max-filesize", String(DOWNLOAD_CAP_BYTES), "-o", join(dir, "%(id)s.%(ext)s"), "--", url,
			],
			5 * 60_000,
		);
		if (!r.ok) return { kind: "failed", output: r.out };
		const names = await readdir(dir);
		// Sem ffmpeg o yt-dlp sai com 0 e deixa <id>.f<formato>.<ext> soltos: nao sao o video.
		const parts = names.filter((n) => UNMERGED_PART.test(n));
		if (parts.length > 0) {
			for (const name of parts) await rm(join(dir, name), { force: true });
			return { kind: "failed", output: "vídeo e áudio vieram separados e não foram juntados (ffmpeg ausente?)" };
		}
		const files: string[] = [];
		const dropped: string[] = [];
		for (const name of names) {
			const path = join(dir, name);
			const st = await stat(path).catch(() => null);
			if (!st || st.isDirectory() || st.mtimeMs < started - 1000) continue;
			if (st.size <= MEDIA_MAX_BYTES) {
				files.push(`${name} (${st.size} bytes)`);
				continue;
			}
			try {
				const final = await this.compressor.compressToFit(path, MEDIA_MAX_BYTES);
				files.push(`${name} (comprimido de ${mb(st.size)} MB p/ ${mb(final)} MB)`);
			} catch (err) {
				await rm(path, { force: true });
				dropped.push(`${name} (${mb(st.size)} MB, não coube: ${err instanceof Error ? err.message : String(err)})`);
			}
		}
		return { kind: "done", files, dropped };
	}
}
