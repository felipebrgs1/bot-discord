export interface TurnContextRequest {
	channelId: string;
	authorId: string;
	text: string;
	repliedText?: string;
	mentionedIds?: readonly string[];
	recentMessageIds?: readonly string[];
	recentTexts?: readonly string[];
}

/** Contexto recuperado do servico de memoria para um turno (perfis, fatos e episodio parecido). */
export interface TurnContext {
	build(request: TurnContextRequest): Promise<string>;
}
