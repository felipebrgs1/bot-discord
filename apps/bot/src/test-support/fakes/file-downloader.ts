import { mkdir, writeFile } from "node:fs/promises";
import { dirname } from "node:path";
import type { FileDownloader } from "@/application/ports/file-downloader.ts";

export interface FakeFileRoute {
	status?: number;
	/** Tamanho do corpo gravado no destino (zeros). */
	bytes?: number;
}

/** Download falso: rota por URL exata; grava `bytes` zeros no destino. */
export class FakeFileDownloader implements FileDownloader {
	readonly requested: string[] = [];
	readonly destinations = new Map<string, string>();
	/** Quando definido, todo download falha com esse erro. */
	failWith: Error | null = null;
	private readonly routes: Map<string, FakeFileRoute>;

	constructor(routes: Map<string, FakeFileRoute>) {
		this.routes = routes;
	}

	async download(url: string, destPath: string, maxBytes: number): Promise<number> {
		this.requested.push(url);
		this.destinations.set(url, destPath);
		if (this.failWith) throw this.failWith;
		const r = this.routes.get(url);
		if (!r) throw new Error(`rota não mockada: ${url}`);
		const status = r.status ?? 200;
		if (status < 200 || status >= 300) throw new Error(`HTTP ${status}`);
		const bytes = r.bytes ?? 0;
		if (bytes > maxBytes) throw new Error(`corpo de ${bytes} bytes passa do teto (${maxBytes})`);
		if (bytes > 0) {
			await mkdir(dirname(destPath), { recursive: true });
			await writeFile(destPath, Buffer.alloc(bytes));
		}
		return bytes;
	}
}
