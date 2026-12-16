import { chmod, mkdtemp, readdir, readFile, rm, stat, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterAll, describe, expect, it } from "bun:test";
import { mediaCompressorContract } from "@/application/ports/media-compressor.contract.ts";
import { FfmpegCompressor } from "./ffmpeg-compressor.ts";

const MB = 1 << 20;
const dirs: string[] = [];
afterAll(async () => {
	for (const d of dirs) await rm(d, { recursive: true, force: true });
});

async function tempDir(): Promise<string> {
	const d = await mkdtemp(join(tmpdir(), "ffmpegc-"));
	dirs.push(d);
	return d;
}

async function script(dir: string, name: string, body: string): Promise<string> {
	const bin = join(dir, name);
	await writeFile(bin, `#!/bin/sh\n${body}`);
	await chmod(bin, 0o755);
	return bin;
}

/** ffprobe/ffmpeg falsos: ffmpeg so gera arquivo pequeno na altura `fitsAt`. */
async function fakeFfmpeg(dir: string, fitsAt: number) {
	const ffprobe = await script(dir, "ffprobe", "echo 60\n");
	const ffmpeg = await script(
		dir,
		"ffmpeg",
		`for a; do out="$a"; case "$a" in scale=*) echo "$a" >> "${dir}/scales"
echo "$a" | grep -qE 'min\([0-9]+,ih\)' && exit 9;; esac; done
case " $* " in *"min(${fitsAt}\\,ih)"*) head -c 1000 /dev/zero > "$out";; *) head -c ${30 * MB} /dev/zero > "$out";; esac
`,
	);
	return { ffprobe, ffmpeg };
}

const lines = async (path: string) => (await readFile(path, "utf8")).trim().split("\n");

// Contrato da porta com binarios falsos: comprime na primeira altura e, com
// teto 0, nao coube em nenhuma.
mediaCompressorContract(async () => {
	const dir = await tempDir();
	const { ffprobe, ffmpeg } = await fakeFfmpeg(dir, 720);
	return {
		compressor: new FfmpegCompressor({ ffprobe, ffmpeg }),
		video: async (bytes) => {
			const path = join(dir, `v-${bytes}.mp4`);
			await writeFile(path, Buffer.alloc(bytes));
			return path;
		},
		size: async (path) => (await stat(path).catch(() => null))?.size ?? 0,
	};
});

describe("FfmpegCompressor", () => {
	it("desce a escada de resolucao ate caber", async () => {
		const dir = await tempDir();
		const path = join(dir, "v.mp4");
		await writeFile(path, Buffer.alloc(1 << 20));
		const final = await new FfmpegCompressor(await fakeFfmpeg(dir, 240)).compressToFit(path, 1000);
		expect(await lines(join(dir, "scales"))).toEqual([
			"scale=-2:min(720\\,ih)",
			"scale=-2:min(480\\,ih)",
			"scale=-2:min(360\\,ih)",
			"scale=-2:min(240\\,ih)",
		]);
		expect(final).toBe(1000);
		expect((await stat(path)).size).toBe(1000);
	});

	it("ffprobe que falha (ou duracao ilegivel) lanca duração ilegível", async () => {
		const dir = await tempDir();
		const ffprobe = await script(dir, "ffprobe", "exit 3\n");
		const compressor = new FfmpegCompressor({ ffmpeg: "ffmpeg", ffprobe });
		await expect(compressor.compressToFit(join(dir, "v.mp4"), 1000)).rejects.toThrow("duração ilegível");
	});

	it("ffmpeg que falha em todas as alturas lanca e nao deixa .fit.mp4", async () => {
		const dir = await tempDir();
		const path = join(dir, "v.mp4");
		await writeFile(path, Buffer.alloc(10));
		const ffprobe = await script(dir, "ffprobe", "echo 60\n");
		const ffmpeg = await script(dir, "ffmpeg", "exit 1\n");
		const compressor = new FfmpegCompressor({ ffmpeg, ffprobe });
		await expect(compressor.compressToFit(path, 1000)).rejects.toThrow("não coube nem comprimido");
		expect((await readdir(join(dir))).sort()).toEqual(["ffmpeg", "ffprobe", "v.mp4"]);
	});
});
