import { writeFile } from "node:fs/promises";
import type { MediaCompressor } from "@/application/ports/media-compressor.ts";

/** Compressao falsa: grava `resultBytes` de zeros no lugar e devolve o tamanho. */
export class FakeMediaCompressor implements MediaCompressor {
	readonly calls: { path: string; maxBytes: number }[] = [];
	/** Quando definido, compressToFit lanca esse erro. */
	failWith: Error | null = null;
	private readonly resultBytes: number;

	constructor(resultBytes = 500) {
		this.resultBytes = resultBytes;
	}

	async compressToFit(path: string, maxBytes: number): Promise<number> {
		this.calls.push({ path, maxBytes });
		if (this.failWith) throw this.failWith;
		if (maxBytes <= 0) throw new Error("não coube nem comprimido");
		const bytes = Math.min(this.resultBytes, maxBytes);
		await writeFile(path, Buffer.alloc(bytes));
		return bytes;
	}
}
