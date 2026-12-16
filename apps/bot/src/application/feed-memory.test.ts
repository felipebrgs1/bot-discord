import { describe, expect, it } from "bun:test";
import { FakeLogger } from "@/test-support/fakes/logger.ts";
import { FakeMessageFeed } from "@/test-support/fakes/message-feed.ts";
import { FakeMessageStore } from "@/test-support/fakes/message-store.ts";
import { FeedMemory, type FeedOptions } from "./feed-memory.ts";

function setup(options: FeedOptions = {}, channels: string[] = ["c1", "c2"]) {
	const messages = new FakeMessageStore();
	const feed = new FakeMessageFeed();
	const logger = new FakeLogger();
	const say = (channelId: string, n: number) =>
		messages.append({ channelId, authorId: "u1", authorName: "Ana", messageId: `${channelId}-${n}`, body: `msg ${n}` });
	return { messages, feed, logger, say, job: new FeedMemory({ messages, feed, logger, channels: () => channels }, options) };
}

describe("FeedMemory.tick", () => {
	it("manda ao servico o que ele ainda nao tem de cada canal permitido", async () => {
		const { feed, say, job } = setup();
		say("c1", 1);
		say("c2", 1);
		say("c1", 2);
		say("fora-da-lista", 1);
		await job.tick();
		expect([...feed.received.keys()].sort()).toEqual(["c1-1", "c1-2", "c2-1"]);
	});

	it("continua de onde o servico parou: so o que e novo vai no tick seguinte", async () => {
		const { feed, say, job } = setup({}, ["c1"]);
		say("c1", 1);
		await job.tick();
		say("c1", 2);
		say("c1", 3);
		await job.tick();
		expect(feed.batches).toEqual([[1], [2, 3]]);
	});

	it("nada novo nao manda nada", async () => {
		const { feed, say, job } = setup({}, ["c1"]);
		say("c1", 1);
		await job.tick();
		await job.tick();
		expect(feed.batches).toEqual([[1]]);
	});

	it("historico antigo vai em lotes, com teto por tick, e termina nos ticks seguintes", async () => {
		const { feed, say, job } = setup({ batchSize: 2, maxBatches: 2 }, ["c1"]);
		for (let n = 1; n <= 7; n++) say("c1", n);
		await job.tick();
		expect(feed.batches).toEqual([
			[1, 2],
			[3, 4],
		]);
		await job.tick();
		expect(feed.batches.slice(2)).toEqual([[5, 6], [7]]);
	});

	it("servico fora do ar: um aviso no log, sem tentar os outros canais; volta sozinho depois", async () => {
		const { feed, logger, say, job } = setup();
		say("c1", 1);
		say("c2", 1);
		feed.down = true;
		await job.tick();
		expect(logger.lines).toEqual(["warn envio à memória falhou canal=c1: memória fora do ar"]);
		feed.down = false;
		await job.tick();
		expect(feed.received.size).toBe(2);
	});
});
