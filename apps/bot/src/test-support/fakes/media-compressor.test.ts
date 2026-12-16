import { mkdtemp, stat, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { mediaCompressorContract } from "@/application/ports/media-compressor.contract.ts";
import { FakeMediaCompressor } from "./media-compressor.ts";

mediaCompressorContract(async () => {
	const dir = await mkdtemp(join(tmpdir(), "fakemc-"));
	return {
		compressor: new FakeMediaCompressor(500),
		video: async (bytes) => {
			const path = join(dir, `v-${bytes}.mp4`);
			await writeFile(path, Buffer.alloc(bytes));
			return path;
		},
		size: async (path) => (await stat(path).catch(() => null))?.size ?? 0,
	};
});
