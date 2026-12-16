import { describe } from "bun:test";
import { messageFeedContract } from "@/application/ports/message-feed.contract.ts";
import { FakeMessageFeed } from "./message-feed.ts";

describe("FakeMessageFeed", () => {
	messageFeedContract(() => new FakeMessageFeed());
});
