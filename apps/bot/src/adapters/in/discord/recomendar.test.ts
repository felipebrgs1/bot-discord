import { describe, expect, it } from "bun:test";
import { RECOMENDAR_COMMAND_JSON } from "./recomendar.ts";

describe("RECOMENDAR_COMMAND_JSON", () => {
	it("pede o link do perfil da Steam como opcao obrigatoria", () => {
		expect(RECOMENDAR_COMMAND_JSON.name).toBe("recomendar");
		expect(RECOMENDAR_COMMAND_JSON.options).toMatchObject([{ name: "perfil", required: true }]);
	});
});
