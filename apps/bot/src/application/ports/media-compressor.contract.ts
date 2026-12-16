import { expect, it } from "bun:test";
import type { MediaCompressor } from "./media-compressor.ts";

/**
 * A fabrica fornece o compressor e o disco por fora (a suite nao toca em fs):
 * `video` grava um video de `bytes` bytes e devolve o caminho; `size` le o
 * tamanho do arquivo (0 quando nao existe). O video de entrada e maior que o
 * teto do teste, e a saida cabe nele.
 */
export interface MediaCompressorHarness {
	compressor: MediaCompressor;
	video(bytes: number): Promise<string>;
	size(path: string): Promise<number>;
}

export function mediaCompressorContract(make: () => Promise<MediaCompressorHarness>): void {
	it("recomprime no lugar e devolve o tamanho final dentro do teto", async () => {
		const h = await make();
		const path = await h.video(1 << 20);
		const final = await h.compressor.compressToFit(path, 1000);
		expect(final).toBeLessThanOrEqual(1000);
		expect(await h.size(path)).toBe(final);
	});

	it("não coube: lanca e mantem o original", async () => {
		const h = await make();
		const path = await h.video(1 << 20);
		await expect(h.compressor.compressToFit(path, 0)).rejects.toThrow();
		expect(await h.size(path)).toBe(1 << 20);
	});
}
