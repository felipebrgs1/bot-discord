import { expect, it } from "bun:test";
import type { FileDownloader } from "./file-downloader.ts";

/**
 * A fabrica fornece o downloader e o disco por fora (a suite nao toca em fs):
 * `okUrl` responde 200 com 10 bytes; `notFoundUrl`, 404; `destFor` da um
 * caminho livre; `sizeAt` devolve o tamanho do arquivo (0 se nao existe).
 */
export interface FileDownloaderHarness {
	downloader: FileDownloader;
	okUrl: string;
	notFoundUrl: string;
	destFor(name: string): string;
	sizeAt(destPath: string): Promise<number>;
}

export function fileDownloaderContract(make: () => Promise<FileDownloaderHarness>): void {
	it("baixa o corpo para o caminho e devolve o tamanho", async () => {
		const h = await make();
		const dest = h.destFor("ok.bin");
		expect(await h.downloader.download(h.okUrl, dest, 100)).toBe(10);
		expect(await h.sizeAt(dest)).toBe(10);
	});

	it("fora de 2xx lanca sem arquivo", async () => {
		const h = await make();
		const dest = h.destFor("404.bin");
		await expect(h.downloader.download(h.notFoundUrl, dest, 100)).rejects.toThrow("HTTP 404");
		expect(await h.sizeAt(dest)).toBe(0);
	});

	it("acima do teto lanca e nao deixa arquivo parcial", async () => {
		const h = await make();
		const dest = h.destFor("grande.bin");
		await expect(h.downloader.download(h.okUrl, dest, 5)).rejects.toThrow("teto");
		expect(await h.sizeAt(dest)).toBe(0);
	});
}
