/** Cartao do grupo gerado pelo servico de memoria: licoes do bot primeiro, depois o que e do grupo. */
export interface GroupProfile {
	/** Texto do cartao, ou null se o servico ainda nao gerou um para o canal. Falha de rede lanca. */
	profile(channelId: string): Promise<string | null>;
}
