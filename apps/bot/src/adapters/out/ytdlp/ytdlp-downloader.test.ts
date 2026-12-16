import { afterAll, describe, expect, it } from "bun:test";
import { chmod, mkdtemp, readdir, readFile, rm, stat, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import type { MediaCompressor } from "@/application/ports/media-compressor.ts";
import type { Outbox } from "@/application/ports/outbox.ts";
import { YtDlpDownloader } from "./ytdlp-downloader.ts";

const MB = 1 << 20;
const dirs: string[] = [];
afterAll(async () => {
	for (const d of dirs) await rm(d, { recursive: true, force: true });
});

async function tempDir(): Promise<string> {
	const d = await mkdtemp(join(tmpdir(), "ytdlp-"));
	dirs.push(d);
	return d;
}

/** Outbox minimo em disco: pasta por canal dentro de `base`. */
const diskOutbox = (base: string): Outbox => ({
	dirFor: (channelId) => join(base, channelId),
	pending: async () => [],
	discard: async () => undefined,
	save: async () => "",
	adopt: async (channelId, name) => `${join(base, channelId)}/${name}`,
});

async function script(dir: string, name: string, body: string): Promise<string> {
	const bin = join(dir, name);
	await writeFile(bin, `#!/bin/sh\n${body}`);
	await chmod(bin, 0o755);
	return bin;
}

const probeJson = (formats: unknown[], duration = 60) => JSON.stringify({ duration, formats });

/** Compressor de mentira: nunca chamado nos testes sem recompressao. */
const neverCompress: MediaCompressor = {
	compressToFit: async () => {
		throw new Error("não deveria comprimir");
	},
};

/** Compressor que grava `bytes` no lugar e devolve o tamanho. */
const compressTo = (bytes: number): MediaCompressor => ({
	compressToFit: async (path) => {
		await writeFile(path, Buffer.alloc(bytes));
		return bytes;
	},
});

/**
 * yt-dlp falso: com -J imprime `probe`; senao grava v.mp4 (`bytes` bytes) na
 * pasta do template -o. Cada chamada vira uma linha em `args`.
 */
async function fakeYtDlp(dir: string, probe: string, bytes = 5): Promise<string> {
	await writeFile(join(dir, "probe.json"), probe);
	return script(
		dir,
		"yt-dlp",
		`echo "$*" >> "${dir}/args"
case " $* " in *" -J "*) echo "WARNING: aviso qualquer" >&2; cat "${dir}/probe.json"; exit 0;; esac
while [ "$1" != "-o" ]; do shift; done
head -c ${bytes} /dev/zero > "$(dirname "$2")/v.mp4"
`,
	);
}

const lines = async (path: string) => (await readFile(path, "utf8")).trim().split("\n");

const formats = [
	{ format_id: "1080", height: 1080, vcodec: "avc1", acodec: "none", filesize: 40 * MB },
	{ format_id: "720", height: 720, vcodec: "avc1", acodec: "none", filesize_approx: 15 * MB },
	{ format_id: "a", vcodec: "none", acodec: "mp4a", filesize: 2 * MB },
];

describe("YtDlpDownloader", () => {
	it("baixa para a pasta do canal no outbox", async () => {
		const dir = await tempDir();
		const outbox = diskOutbox(join(dir, "outbox"));
		const r = await new YtDlpDownloader(await fakeYtDlp(dir, probeJson(formats)), outbox, neverCompress).download(
			"https://x.com/a",
			"c1",
		);
		expect(r).toEqual({ kind: "done", files: ["v.mp4 (5 bytes)"], dropped: [] });
		expect(await readdir(outbox.dirFor("c1"))).toEqual(["v.mp4"]);
	});

	it("sonda os formatos e baixa a maior resolucao que cabe em 20 MB", async () => {
		const dir = await tempDir();
		await new YtDlpDownloader(await fakeYtDlp(dir, probeJson(formats)), diskOutbox(dir), neverCompress).download(
			"https://x.com/a",
			"c1",
		);
		const [probe, download] = await lines(join(dir, "args"));
		expect(probe).toContain("-J");
		expect(download).toContain("-f 720+a ");
	});

	it("codec desconhecido conta como presente, como no audio HLS do X", async () => {
		const dir = await tempDir();
		const probe = probeJson([
			{ format_id: "hls-audio-128000-Audio", vcodec: "none", tbr: 128 },
			{ format_id: "hls-2176", height: 720, vcodec: "avc1.640020", acodec: "none", tbr: 2176 },
		]);
		await new YtDlpDownloader(await fakeYtDlp(dir, probe), diskOutbox(dir), neverCompress).download("https://x.com/a", "c1");
		const [, download] = await lines(join(dir, "args"));
		expect(download).toContain("-f hls-2176+hls-audio-128000-Audio ");
	});

	it("sem formato de tamanho conhecido que caiba, baixa ate 720p para recomprimir", async () => {
		const dir = await tempDir();
		const probe = probeJson([{ format_id: "hls", height: 1080, vcodec: "avc1", acodec: "mp4a" }], 0);
		await new YtDlpDownloader(await fakeYtDlp(dir, probe), diskOutbox(dir), neverCompress).download("https://x.com/a", "c1");
		const [, download] = await lines(join(dir, "args"));
		expect(download).toContain("-f bv*[height<=720]+ba/b[height<=720]/bv*+ba/b ");
	});

	it("sonda ilegivel tambem cai no seletor de reserva", async () => {
		const dir = await tempDir();
		await new YtDlpDownloader(await fakeYtDlp(dir, "lixo"), diskOutbox(dir), neverCompress).download("https://x.com/a", "c1");
		const [, download] = await lines(join(dir, "args"));
		expect(download).toContain("-f bv*[height<=720]+ba/b[height<=720]/bv*+ba/b ");
	});

	it("arquivo acima do teto vai para o compressor e fica no outbox", async () => {
		const dir = await tempDir();
		const outbox = diskOutbox(join(dir, "outbox"));
		const r = await new YtDlpDownloader(await fakeYtDlp(dir, probeJson([]), 25 * MB), outbox, compressTo(1000)).download(
			"https://x.com/a",
			"c1",
		);
		expect(r).toEqual({ kind: "done", files: ["v.mp4 (comprimido de 25.0 MB p/ 0.0 MB)"], dropped: [] });
		expect((await stat(join(outbox.dirFor("c1"), "v.mp4"))).size).toBe(1000);
	});

	it("nao cabendo nem comprimido, descarta", async () => {
		const dir = await tempDir();
		const outbox = diskOutbox(join(dir, "outbox"));
		const r = await new YtDlpDownloader(await fakeYtDlp(dir, probeJson([]), 25 * MB), outbox, neverCompress).download(
			"https://x.com/a",
			"c1",
		);
		expect(r).toEqual({ kind: "done", files: [], dropped: ["v.mp4 (25.0 MB, não coube: não deveria comprimir)"] });
		expect(await readdir(outbox.dirFor("c1"))).toEqual([]);
	});

	it("sem juntar video e audio (yt-dlp sem ffmpeg), falha e nao deixa as partes no outbox", async () => {
		const dir = await tempDir();
		const outbox = diskOutbox(join(dir, "outbox"));
		const bin = await script(
			dir,
			"yt-dlp",
			`case " $* " in *" -J "*) echo '${probeJson(formats)}'; exit 0;; esac
while [ "$1" != "-o" ]; do shift; done
d="$(dirname "$2")"
echo video > "$d/123.f720.mp4"
echo audio > "$d/123.fhls-audio-128000-Audio.mp4"
`,
		);
		const r = await new YtDlpDownloader(bin, outbox, neverCompress).download("https://x.com/a", "c1");
		expect(r).toEqual({ kind: "failed", output: "vídeo e áudio vieram separados e não foram juntados (ffmpeg ausente?)" });
		expect(await readdir(outbox.dirFor("c1"))).toEqual([]);
	});

	it("yt-dlp que falha devolve a saida", async () => {
		const dir = await tempDir();
		const r = await new YtDlpDownloader("/bin/false", diskOutbox(dir), neverCompress).download("https://x.com/a", "c1");
		expect(r.kind).toBe("failed");
	});
});
