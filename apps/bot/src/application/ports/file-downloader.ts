/** Baixa binario grande (anexo do usuario) direto para o disco, com teto. */
export interface FileDownloader {
	/**
	 * Baixa o corpo da URL para `destPath` (cria/trunca) e devolve o tamanho.
	 * Fora de 2xx, acima de `maxBytes` ou sem corpo: lanca e nao deixa arquivo parcial.
	 */
	download(url: string, destPath: string, maxBytes: number): Promise<number>;
}
