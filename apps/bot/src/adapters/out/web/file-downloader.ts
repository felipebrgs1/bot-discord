/** FileDownloader sobre fetch: guarda SSRF, UA de navegador e teto em streaming. */

import { open, rm } from "node:fs/promises";
import type { FileDownloader } from "@/application/ports/file-downloader.ts";
import type { HostGuard } from "@/application/ports/host-guard.ts";
import { BROWSER_UA } from "./http-fetcher.ts";

export interface HttpFileDownloaderOptions {
	guard: HostGuard;
	http?: typeof fetch;
	/** Anexo pode ser grande: timeout generoso por padrao. */
	timeoutMs?: number;
}

export class HttpFileDownloader implements FileDownloader {
	private readonly guard: HostGuard;
	private readonly http: typeof fetch;
	private readonly timeoutMs: number;

	constructor(opts: HttpFileDownloaderOptions) {
		this.guard = opts.guard;
		this.http = opts.http ?? fetch;
		this.timeoutMs = opts.timeoutMs ?? 120_000;
	}

	async download(url: string, destPath: string, maxBytes: number): Promise<number> {
		await this.guard.assertPublic(new URL(url).host);
		const res = await this.http(url, {
			headers: { "User-Agent": BROWSER_UA },
			signal: AbortSignal.timeout(this.timeoutMs),
		});
		if (!res.ok) throw new Error(`HTTP ${res.status}`);
		const body = res.body;
		if (!body) throw new Error("resposta sem corpo");
		const file = await open(destPath, "w");
		let total = 0;
		try {
			for await (const chunk of body as unknown as AsyncIterable<Uint8Array>) {
				total += chunk.byteLength;
				if (total > maxBytes) throw new Error(`corpo de ${total} bytes passa do teto (${maxBytes})`);
				await file.write(chunk);
			}
		} catch (err) {
			await file.close().catch(() => undefined);
			await rm(destPath, { force: true });
			throw err;
		}
		await file.close();
		return total;
	}
}
