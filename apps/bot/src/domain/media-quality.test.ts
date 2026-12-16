import { describe, expect, it } from "bun:test";
import { MEDIA_MAX_BYTES, MEDIA_MIN_HEIGHT, MEDIA_SOURCE_CAP_BYTES, type MediaFormat, isMediaFile, pickMediaFormat, safeMediaName } from "./media-quality.ts";

const MB = 1 << 20;
const video = (id: string, height: number, bytes: number | null, tbrKbps: number | null = null): MediaFormat => ({
	id,
	height,
	hasVideo: true,
	hasAudio: false,
	bytes,
	tbrKbps,
});
const audio = (id: string, bytes: number): MediaFormat => ({ id, height: null, hasVideo: false, hasAudio: true, bytes, tbrKbps: null });
const muxed = (id: string, height: number, bytes: number | null): MediaFormat => ({ ...video(id, height, bytes), hasAudio: true });

describe("pickMediaFormat", () => {
	it("escolhe a maior resolucao que cabe no teto, com audio", () => {
		const formats = [video("1080", 1080, 40 * MB), video("720", 720, 15 * MB), video("480", 480, 8 * MB), audio("a", 2 * MB)];
		expect(pickMediaFormat(formats, 60, 20 * MB)).toBe("720+a");
	});

	it("conta o audio no total", () => {
		const formats = [video("720", 720, 19 * MB), video("480", 480, 9 * MB), audio("a", 2 * MB)];
		expect(pickMediaFormat(formats, 60, 20 * MB)).toBe("480+a");
	});

	it("aceita formato ja com audio sem somar outro", () => {
		expect(pickMediaFormat([muxed("m720", 720, 19 * MB), audio("a", 2 * MB)], 60, 20 * MB)).toBe("m720");
	});

	it("na mesma resolucao prefere o maior arquivo que cabe", () => {
		const formats = [video("h264", 720, 10 * MB), video("vp9", 720, 14 * MB), video("av1", 720, 25 * MB), audio("a", 1 * MB)];
		expect(pickMediaFormat(formats, 60, 20 * MB)).toBe("vp9+a");
	});

	it("estima o tamanho pelo bitrate quando falta o tamanho", () => {
		// 2000 kbps * 60 s = 15 MB; 4000 kbps * 60 s = 30 MB.
		const formats = [video("hi", 1080, null, 4000), video("lo", 720, null, 2000), audio("a", 1 * MB)];
		expect(pickMediaFormat(formats, 60, 20 * MB)).toBe("lo+a");
	});

	it(`nunca escolhe abaixo de ${MEDIA_MIN_HEIGHT}p`, () => {
		const formats = [video("360", 360, 30 * MB), video("144", 144, 1 * MB), audio("a", 1 * MB)];
		expect(pickMediaFormat(formats, 60, 20 * MB)).toBeNull();
	});

	it("sem tamanho nem bitrate nao arrisca", () => {
		expect(pickMediaFormat([muxed("m", 720, null), video("v", 480, null)], 0, 20 * MB)).toBeNull();
	});
});

describe("isMediaFile", () => {
	it("aceita por content-type de video", () => {
		expect(isMediaFile("clip.bin", "video/mp4")).toBe(true);
	});

	it("aceita por extensao de video", () => {
		expect(isMediaFile("clip.mov", null)).toBe(true);
		expect(isMediaFile("clip.MP4", "application/octet-stream")).toBe(true);
	});

	it("recusa imagem, texto e arquivo sem extensao", () => {
		expect(isMediaFile("foto.png", "image/png")).toBe(false);
		expect(isMediaFile("notas.md", "text/markdown")).toBe(false);
		expect(isMediaFile("semext", null)).toBe(false);
	});
});

describe("safeMediaName", () => {
	it("descarta caminho e fica so com o nome final", () => {
		expect(safeMediaName("../../etc/passwd.mp4")).toBe("passwd.mp4");
		expect(safeMediaName("C:\\Users\\eu\\video.mov")).toBe("video.mov");
	});

	it("descarta nome escondido e vazio cai no padrao", () => {
		expect(safeMediaName("..hidden.mp4")).toBe("hidden.mp4");
		expect(safeMediaName("")).toBe("video.mp4");
		expect(safeMediaName("..")).toBe("video.mp4");
	});
});

describe("MEDIA_MAX_BYTES", () => {
	it("e o teto de anexo de 20 MB", () => {
		expect(MEDIA_MAX_BYTES).toBe(20 * MB);
	});

	it("e o teto de fonte aceita e 200 MB", () => {
		expect(MEDIA_SOURCE_CAP_BYTES).toBe(200 * MB);
	});
});
