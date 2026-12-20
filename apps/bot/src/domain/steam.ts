/** Perfil e biblioteca da Steam (/recomendar): link do perfil, jogos e o resumo que vai ao modelo. */

/** Perfil pelo nome personalizado (/id/<nome>) ou pelo SteamID64 (/profiles/<17 digitos>). */
export type SteamProfileRef = { kind: "vanity"; name: string } | { kind: "id"; steamId: string };

export interface OwnedGame {
	name: string;
	/** Tempo total jogado. */
	minutes: number;
	/** Tempo jogado nas ultimas 2 semanas. */
	recentMinutes: number;
}

const PROFILE = /^(?:https?:\/\/)?(?:www\.)?steamcommunity\.com\/(id|profiles)\/([^/?#\s]+)/i;

export function parseSteamProfile(text: string): SteamProfileRef | null {
	const match = PROFILE.exec(text.trim());
	const value = match?.[2];
	if (!match || !value) return null;
	if (match[1]?.toLowerCase() === "id") return /^[\w-]+$/.test(value) ? { kind: "vanity", name: value } : null;
	return /^\d{17}$/.test(value) ? { kind: "id", steamId: value } : null;
}

export interface BriefLimits {
	/** Quantos jogos entram com horas em "mais jogados". */
	top: number;
	/** Quantos nomes entram em cada lista sem horas. */
	rest: number;
}

const hours = (minutes: number) => `${String(Math.max(1, Math.round(minutes / 6)) / 10).replace(".", ",")} h`;

function names(games: readonly OwnedGame[], limit: number): string {
	const shown = games.slice(0, limit).map((g) => g.name).join("; ");
	return games.length > limit ? `${shown} (e mais ${games.length - limit})` : shown;
}

/** Resumo da biblioteca para o modelo: gosto (horas), momento (recentes) e o que a pessoa ja tem. */
export function libraryBrief(games: readonly OwnedGame[], limits: BriefLimits = { top: 30, rest: 150 }): string {
	const played = games.filter((g) => g.minutes > 0).sort((a, b) => b.minutes - a.minutes);
	const recent = games.filter((g) => g.recentMinutes > 0).sort((a, b) => b.recentMinutes - a.recentMinutes);
	const top = played.slice(0, limits.top);
	const barely = played.slice(limits.top);
	const untouched = games.filter((g) => g.minutes === 0);
	const sections: [string, string][] = [
		["Mais jogados:", top.map((g) => `- ${g.name}: ${hours(g.minutes)}`).join("\n")],
		["Jogados nas últimas 2 semanas:", recent.slice(0, limits.top).map((g) => `- ${g.name}: ${hours(g.recentMinutes)}`).join("\n")],
		["Também na biblioteca (pouco jogados):", names(barely, limits.rest)],
		["Na biblioteca e nunca jogados:", names(untouched, limits.rest)],
	];
	return [`Biblioteca da Steam: ${games.length} jogos.`, ...sections.filter(([, body]) => body).map(([title, body]) => `${title}\n${body}`)].join("\n\n");
}

/** Sub-agente do /recomendar: le a biblioteca e indica o que jogar. */
export const RECOMMEND_INSTRUCTIONS = `Tarefa: recomendar jogos para alguém do grupo a partir da biblioteca da Steam dela.

Regras:
- Deduza o gosto pelas horas: o que a pessoa mais jogou pesa mais que o que só comprou; o que jogou nas últimas 2 semanas mostra a fase atual.
- Recomende 5 jogos que NÃO estão na biblioteca. Confira nas listas antes de citar; continuação ou edição nova de jogo que ela já tem vale.
- Depois, até 2 jogos que ela já tem e nunca ou quase nunca jogou e que combinam com o gosto dela.
- Em cada um, uma linha dizendo por que combina, citando o jogo da biblioteca que justifica.
- Só jogos que existem e estão à venda para PC. Na dúvida se existe, não cite.
- Comece com uma frase sobre o perfil de jogador que a biblioteca mostra. Sem introdução além disso, sem pergunta no fim.
- Responda no seu tom de sempre, em português, em até 1500 caracteres.`;
