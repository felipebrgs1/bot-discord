/** Slash command /recomendar: jogos que combinam com a biblioteca de um perfil da Steam. */

import { SlashCommandBuilder } from "discord.js";

export const RECOMENDAR_COMMAND_JSON = new SlashCommandBuilder()
	.setName("recomendar")
	.setDescription("Recomenda jogos a partir da biblioteca de um perfil da Steam")
	.addStringOption((o) =>
		o.setName("perfil").setDescription("Link do perfil, ex.: https://steamcommunity.com/id/seunome").setRequired(true).setMaxLength(200),
	)
	.toJSON();
