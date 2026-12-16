import type { MemoryBlockRef } from "@/domain/memory.ts";

/** Blocos de memoria (grupo por canal, pessoa global): so memoria explicita, escrita pela tool e pelo painel. */
export interface MemoryStore {
	/** Entradas do bloco, na ordem; vazio se nunca foi escrito. */
	read(ref: MemoryBlockRef): string[];
	/** Troca o bloco inteiro e registra a versao com o motivo. */
	write(ref: MemoryBlockRef, entries: readonly string[], reason: string): void;
}
