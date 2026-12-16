/** Recompressao de video que nao coube no teto de anexo (ffmpeg na borda). */
export interface MediaCompressor {
	/**
	 * Recomprime o video no proprio `path` ate caber em `maxBytes` e devolve o
	 * tamanho final. Nao coube nem na menor resolucao: lanca, sem alterar o original.
	 */
	compressToFit(path: string, maxBytes: number): Promise<number>;
}
