import { describe, expect, it } from "bun:test";
import { BAIXAR_COMMAND_JSON } from "./baixar.ts";

describe("BAIXAR_COMMAND_JSON", () => {
	it("tem url e arquivo como opcoes opcionais (uma das duas e obrigatoria na logica)", () => {
		expect(BAIXAR_COMMAND_JSON.name).toBe("baixar");
		expect(BAIXAR_COMMAND_JSON.options).toMatchObject([
			{ name: "url", required: false, type: 3 },
			{ name: "arquivo", required: false, type: 11 },
		]);
	});
});
