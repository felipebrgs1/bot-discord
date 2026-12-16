import { mkdtemp, rm, stat } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import type { HostGuard } from "@/application/ports/host-guard.ts";
import { describe, expect, it } from "bun:test";
import { fileDownloaderContract } from "@/application/ports/file-downloader.contract.ts";
import { HttpFileDownloader } from "./file-downloader.ts";

const openGuard: HostGuard = { assertPublic: async () => undefined };

/** HTTP falso: /404 responde 404; qualquer outra URL responde 10 bytes. */
const fakeHttp = (async (url) =>
	String(url).endsWith("/404") ? new Response("nao", { status: 404 }) : new Response(new Uint8Array(10))) as typeof fetch;

fileDownloaderContract(async () => {
	const dir = await mkdtemp(join(tmpdir(), "httpfd-"));
	return {
		downloader: new HttpFileDownloader({ guard: openGuard, http: fakeHttp }),
		okUrl: "https://site.test/ok",
		notFoundUrl: "https://site.test/404",
		destFor: (name) => join(dir, name),
		sizeAt: async (destPath) => (await stat(destPath).catch(() => null))?.size ?? 0,
	};
});

describe("HttpFileDownloader", () => {
	it("consulta a guarda SSRF antes de baixar", async () => {
		const hosts: string[] = [];
		const guard: HostGuard = {
			assertPublic: async (host) => {
				hosts.push(host);
			},
		};
		const dir = await mkdtemp(join(tmpdir(), "httpfd2-"));
		try {
			const dl = new HttpFileDownloader({ guard, http: fakeHttp });
			const dest = join(dir, "a.bin");
			await dl.download("https://site.test/ok", dest, 100);
			expect(hosts).toEqual(["site.test"]);
			expect((await stat(dest)).size).toBe(10);
		} finally {
			await rm(dir, { recursive: true, force: true });
		}
	});

	it("guarda que bloqueia repassa o erro", async () => {
		const guard: HostGuard = {
			assertPublic: async () => {
				throw new Error("destino interno bloqueado");
			},
		};
		const dl = new HttpFileDownloader({ guard, http: fakeHttp });
		await expect(dl.download("https://site.test/ok", "/tmp/nunca", 100)).rejects.toThrow("destino interno bloqueado");
		await expect(stat("/tmp/nunca")).rejects.toThrow();
	});
});
