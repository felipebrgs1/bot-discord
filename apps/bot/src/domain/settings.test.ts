import { describe, expect, it } from "bun:test";
import { defaultSettings, getSetting, settingsFrom } from "./settings.ts";

describe("defaultSettings", () => {
	it("tem valor para toda chave: banco vazio funciona", () => {
		const s = defaultSettings();
		expect(s.discord).toEqual({ guild_id: "", channel_ids: [], admin_ids: [] });
		expect(s.bot.reply_cooldown_ms).toBe(4000);
		expect(s.memory.context_max_tokens).toBe(3000);
		expect(s.judge.enabled).toBe(false);
		expect(s.dashboard.web_user_id).toBe("");
	});

	it("cutucao de canal parado vem ligado: 30 min, silencio 00h-09h em Sao Paulo", () => {
		expect(defaultSettings().nudge).toEqual({
			enabled: true,
			idle_min: 30,
			quiet_start_hour: 0,
			quiet_end_hour: 9,
			time_zone: "America/Sao_Paulo",
		});
	});

	it("apuracao vem desligada, sem canal, no 2º turno de 2026 para presidente (TSE 6258)", () => {
		expect(defaultSettings().election).toEqual({
			enabled: false,
			channel_id: "",
			cycle: "ele2026",
			code: "6258",
			time_zone: "America/Sao_Paulo",
		});
	});

	it("devolve copia nova: mexer numa nao afeta a proxima", () => {
		defaultSettings().discord.channel_ids.push("x");
		expect(defaultSettings().discord.channel_ids).toEqual([]);
	});
});

describe("settingsFrom", () => {
	it("sem entradas sao os padroes", () => {
		expect(settingsFrom([])).toEqual(defaultSettings());
	});

	it("chave de secao sobrepoe so os campos dados", () => {
		const s = settingsFrom([{ key: "discord", value: { channel_ids: ["c1"] } }]);
		expect(s.discord.channel_ids).toEqual(["c1"]);
		expect(s.discord.guild_id).toBe("");
	});

	it("chave pontuada troca um campo", () => {
		expect(settingsFrom([{ key: "judge.threshold", value: 0.9 }]).judge.threshold).toBe(0.9);
	});

	it("pontuada vence secao, em qualquer ordem", () => {
		const s = settingsFrom([
			{ key: "discord.channel_ids", value: ["c2"] },
			{ key: "discord", value: { channel_ids: ["c1", "c2"] } },
		]);
		expect(s.discord.channel_ids).toEqual(["c2"]);
	});

	it("ignora secao desconhecida e valor de secao que nao e objeto", () => {
		const s = settingsFrom([
			{ key: "inventada", value: { a: 1 } },
			{ key: "bot", value: "texto" },
		]);
		expect(s).toEqual(defaultSettings());
	});
});

describe("getSetting", () => {
	it("le chave pontuada; caminho inexistente e undefined", () => {
		const s = defaultSettings();
		expect(getSetting(s, "bot.reply_cooldown_ms")).toBe(4000);
		expect(getSetting(s, "bot.nada.aqui")).toBeUndefined();
	});
});
