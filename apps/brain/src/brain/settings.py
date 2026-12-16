"""Configuracao: unico lugar que le o ambiente (variaveis BRAIN_*, injetadas pelo compose da raiz)."""

from pydantic import Field
from pydantic_settings import BaseSettings, SettingsConfigDict


class Settings(BaseSettings):
	model_config = SettingsConfigDict(env_prefix="BRAIN_", extra="ignore")

	database_url: str
	"""SQLAlchemy async, ex.: postgresql+asyncpg://brain:senha@db:5432/brain"""
	api_key: str = Field(min_length=16)
	"""Chave que o bot manda em Authorization: Bearer."""

	embeddings_url: str = "https://openrouter.ai/api/v1"
	embeddings_model: str = "perplexity/pplx-embed-v2-context-0.6b"
	embeddings_dimensions: int = 1024
	"""Dimensao do vetor do modelo. Trocar por um modelo de outra dimensao exige recriar as tabelas vetoriais."""
	embeddings_api_key: str = Field(min_length=1)
	"""Chave do OpenRouter (a mesma OPENROUTER_API_KEY do bot)."""

	chat_url: str = "https://openrouter.ai/api/v1"
	chat_model: str = "z-ai/glm-5.3-flash"
	"""Modelo barato no OpenRouter para extrair e reconciliar fatos; vazio desliga o worker."""
	chat_api_key: str = ""
	"""Opcional: se vazio, reutiliza `embeddings_api_key`."""

	host: str = "0.0.0.0"
	port: int = 8000
	sweep_interval_seconds: int = 300
	"""De quanto em quanto tempo fecha a conversa dos canais que pararam."""
	learn_interval_seconds: int = 5
	"""Pausa do worker quando a fila de aprendizado esta vazia."""
	learn_max_attempts: int = 3
	"""Tentativas na fila antes de marcar o episodio como falho."""
	profile_refresh_interval_minutes: int = 30
	"""Intervalo minimo entre regeneracoes do cartao de perfil de um mesmo membro."""
