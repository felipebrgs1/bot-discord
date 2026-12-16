/** Slash command /baixar: video de X/Twitter, TikTok, Instagram, Twitch ou Kick por URL, ou anexo do usuario comprimido. */

import { SlashCommandBuilder } from "discord.js";

export const BAIXAR_COMMAND_JSON = new SlashCommandBuilder()
	.setName("baixar")
	.setDescription("Baixa o vídeo na maior resolução que cabe em 20 MB (mínimo 240p)")
	.addStringOption((o) =>
		o.setName("url").setDescription("Link do vídeo (X/Twitter, TikTok, Instagram, Twitch ou Kick)").setRequired(false),
	)
	.addAttachmentOption((o) =>
		o.setName("arquivo").setDescription("Vídeo anexado: envio comprimido se passar de 20 MB").setRequired(false),
	)
	.toJSON();
