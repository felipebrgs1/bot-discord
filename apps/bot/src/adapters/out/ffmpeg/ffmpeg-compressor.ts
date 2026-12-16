/**
 * MediaCompressor via ffmpeg: recomprime o video no proprio caminho descendo
 * a resolucao (720p ate 240p) ate caber no teto; nao coube, lanca.
 */

import { execFile } from "node:child_process";
import { rename, rm, stat } from "node:fs/promises";
import type { MediaCompressor } from "@/application/ports/media-compressor.ts";
import { MEDIA_MIN_HEIGHT } from "@/domain/media-quality.ts";

export interface FfmpegTools {
	ffmpeg: string;
	ffprobe: string;
}

const COMPRESS_LADDER = [
	[720, 96, 150],
	[480, 64, 120],
	[360, 48, 80],
	[MEDIA_MIN_HEIGHT, 32, 50],
] as const;

/** `out`: stdout + stderr (para erro); `stdout`: so a saida util. */
function run(cmd: string, args: string[], timeoutMs: number): Promise<{ ok: boolean; out: string; stdout: string }> {
	return new Promise((resolve) => {
		execFile(cmd, args, { timeout: timeoutMs, maxBuffer: 64 << 20 }, (err, stdout, stderr) => {
			const out = `${stdout}${stderr}`.trim();
			resolve(err ? { ok: false, out: out || err.message, stdout } : { ok: true, out, stdout });
		});
	});
}

export class FfmpegCompressor implements MediaCompressor {
	private readonly tools: FfmpegTools;

	constructor(tools: FfmpegTools = { ffmpeg: "ffmpeg", ffprobe: "ffprobe" }) {
		this.tools = tools;
	}

	async compressToFit(path: string, maxBytes: number): Promise<number> {
		const probe = await run(this.tools.ffprobe, ["-v", "error", "-show_entries", "format=duration", "-of", "default=nw=1:nk=1", path], 30_000);
		const duration = Number.parseFloat(probe.stdout.trim());
		if (!probe.ok || !Number.isFinite(duration) || duration <= 0) throw new Error("duração ilegível");
		const target = maxBytes * 0.92;
		const out = `${path}.fit.mp4`;
		for (const [height, audio, minVideoK] of COMPRESS_LADDER) {
			const videoK = Math.max(minVideoK, Math.floor((target * 8) / duration / 1000 - audio));
			await rm(out, { force: true });
			const r = await run(
				this.tools.ffmpeg,
				[
					"-y", "-hide_banner", "-loglevel", "error", "-i", path,
					// A virgula dentro de min(h,ih) separa filtros: ffmpeg exige escapada.
					"-vf", `scale=-2:min(${height}\\,ih)`,
					"-c:v", "libx264", "-preset", "veryfast",
					"-b:v", `${videoK}k`, "-maxrate", `${videoK}k`, "-bufsize", `${videoK * 2}k`,
					"-c:a", "aac", "-b:a", `${audio}k`, "-movflags", "+faststart", out,
				],
				4 * 60_000,
			);
			if (!r.ok) continue;
			const st = await stat(out).catch(() => null);
			if (st && st.size <= maxBytes) {
				await rm(path, { force: true });
				await rename(out, path);
				return st.size;
			}
		}
		await rm(out, { force: true });
		throw new Error("não coube nem comprimido");
	}
}
