import { expect, it } from "bun:test";
import type { StoredMessage } from "@/domain/message.ts";
import type { MessageFeed } from "./message-feed.ts";

const stored = (seq: number, channelId = "c1"): StoredMessage => ({
	seq,
	channelId,
	authorId: "u1",
	authorName: "Ana",
	messageId: `m${seq}`,
	body: `mensagem ${seq}`,
	replyTo: null,
	createdAt: "2026-12-01T20:00:00.000Z",
	fromBot: false,
});

export function messageFeedContract(make: () => MessageFeed): void {
	it("canal que nunca recebeu nada tem cursor 0", async () => {
		expect(await make().cursor("c1")).toBe(0);
	});

	it("depois de mandar, o cursor e o maior seq de cada canal", async () => {
		const feed = make();
		await feed.send([stored(3), stored(7), stored(5, "c2")]);
		expect(await feed.cursor("c1")).toBe(7);
		expect(await feed.cursor("c2")).toBe(5);
	});

	it("mandar o mesmo lote de novo nao muda nada", async () => {
		const feed = make();
		await feed.send([stored(1), stored(2)]);
		await feed.send([stored(1), stored(2)]);
		expect(await feed.cursor("c1")).toBe(2);
	});

	it("lote vazio nao faz nada", async () => {
		const feed = make();
		await feed.send([]);
		expect(await feed.cursor("c1")).toBe(0);
	});
}
