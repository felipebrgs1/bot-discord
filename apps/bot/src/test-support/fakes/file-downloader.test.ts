import { mkdtemp, stat } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { fileDownloaderContract } from "@/application/ports/file-downloader.contract.ts";
import { FakeFileDownloader } from "./file-downloader.ts";

fileDownloaderContract(async () => {
	const dir = await mkdtemp(join(tmpdir(), "fakefd-"));
	return {
		downloader: new FakeFileDownloader(
			new Map([
				["https://site.test/ok", { bytes: 10 }],
				["https://site.test/404", { status: 404 }],
			]),
		),
		okUrl: "https://site.test/ok",
		notFoundUrl: "https://site.test/404",
		destFor: (name) => join(dir, name),
		sizeAt: async (destPath) => (await stat(destPath).catch(() => null))?.size ?? 0,
	};
});
