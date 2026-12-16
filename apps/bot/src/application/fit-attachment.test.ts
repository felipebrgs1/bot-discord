import { describe, expect, it } from "bun:test";
import { FitAttachment, type AttachmentInput } from "./fit-attachment.ts";
import type { FileDownloader } from "./ports/file-downloader.ts";
import type { MediaCompressor } from "./ports/media-compressor.ts";
import { FakeLogger } from "@/test-support/fakes/logger.ts";
import { FakeOutbox } from "@/test-support/fakes/outbox.ts";

const MB = 1 << 20;
const URL = "https://cdn.discordapp.com/attachments/1/2/video.mp4";

const anexo = (over: Partial<AttachmentInput> = {}): AttachmentInput => ({
	url: URL,
	name: "video.mp4",
	contentType: "video/mp4",
	channelId: "c1",
	...over,
});

const build = (opts: { bytes?: number; downloadFails?: Error; compressTo?: number; compressFails?: Error } = {}) => {
	const requested: string[] = [];
	const destinations = new Map<string, string>();
	const downloader: FileDownloader = {
		download: async (url, destPath, maxBytes) => {
			requested.push(url);
			destinations.set(url, destPath);
			if (opts.downloadFails) throw opts.downloadFails;
			if ((opts.bytes ?? 10) > maxBytes) throw new Error("corpo passa do teto");
			return opts.bytes ?? 10;
		},
	};
	const calls: { path: string; maxBytes: number }[] = [];
	const compressor: MediaCompressor = {
		compressToFit: async (path, maxBytes) => {
			calls.push({ path, maxBytes });
			if (opts.compressFails) throw opts.compressFails;
			return opts.compressTo ?? 500;
		},
	};
	const outbox = new FakeOutbox();
	const fit = new FitAttachment(downloader, compressor, outbox, new FakeLogger());
	return { fit, requested, destinations, calls, compressor, outbox };
};

describe("FitAttachment", () => {
	it("anexo dentro do teto: baixa na pasta do canal e registra no outbox", async () => {
		const { fit, requested, destinations, outbox } = await build({ bytes: 3 * MB });
		const r = await fit.run(anexo());
		expect(r).toEqual({ ok: true, text: "ok: video.mp4 (3.0 MB) será enviado como anexo." });
		expect(requested).toEqual([URL]);
		expect(destinations.get(URL)).toBe("/outbox/c1/video.mp4");
		expect(await outbox.pending("c1")).toEqual(["/outbox/c1/video.mp4"]);
	});

	it("anexo acima do teto: comprime com o teto de anexo e avisa o antes e o depois", async () => {
		const { fit, calls, outbox } = await build({ bytes: 25 * MB, compressTo: 500 });
		const r = await fit.run(anexo());
		expect(r).toEqual({ ok: true, text: "ok: video.mp4 comprimido de 25.0 MB para 0.0 MB; será enviado como anexo." });
		expect(calls).toEqual([{ path: "/outbox/c1/video.mp4", maxBytes: 20 * MB }]);
		expect(await outbox.pending("c1")).toEqual(["/outbox/c1/video.mp4"]);
	});

	it("anexo anunciado acima do teto de fonte: recusa sem baixar", async () => {
		const { fit, requested } = await build();
		const r = await fit.run(anexo({ size: 300 * MB }));
		expect(r.ok).toBe(false);
		expect(r.text).toContain("teto de fonte é 200 MB");
		expect(requested).toEqual([]);
	});

	it("não é vídeo: recusa sem baixar", async () => {
		const { fit, requested } = await build();
		const r = await fit.run(anexo({ name: "notas.md", contentType: "text/markdown" }));
		expect(r).toEqual({ ok: false, text: "erro: só aceito arquivo de vídeo (mp4, mov, webm, mkv...)" });
		expect(requested).toEqual([]);
	});

	it("URL invalida: recusa sem baixar", async () => {
		const { fit, requested } = await build();
		const r = await fit.run(anexo({ url: "ftp://x" }));
		expect(r).toEqual({ ok: false, text: "erro: URL do anexo inválida" });
		expect(requested).toEqual([]);
	});

	it("download que falha vira erro em texto", async () => {
		const { fit } = await build({ downloadFails: new Error("HTTP 404") });
		const r = await fit.run(anexo());
		expect(r).toEqual({ ok: false, text: "erro no download: HTTP 404" });
	});

	it("compressão que falha descarta o arquivo do outbox", async () => {
		const { fit, outbox } = await build({ bytes: 25 * MB, compressFails: new Error("não coube nem comprimido") });
		const r = await fit.run(anexo());
		expect(r).toEqual({ ok: false, text: "erro: video.mp4 não coube no teto de anexo (não coube nem comprimido)" });
		expect(await outbox.pending("c1")).toEqual([]);
	});

	it("nome com caminho é saneado e colisão ganha sufixo", async () => {
		const { fit, destinations, outbox } = await build();
		outbox.put("c1", "video.mp4");
		const r = await fit.run(anexo({ name: "../outro/video.mp4" }));
		expect(r.ok).toBe(true);
		expect(destinations.get(URL)).toBe("/outbox/c1/video-2.mp4");
	});
});
