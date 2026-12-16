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
	"""Dimensao do vetor do modelo. Trocar por um modelo de outra dimensao exige recriar a tabela episodes."""
	embeddings_api_key: str = Field(min_length=1)
	"""Chave do OpenRouter (a mesma OPENROUTER_API_KEY do bot)."""

	host: str = "0.0.0.0"
	port: int = 8000
	sweep_interval_seconds: int = 300
	"""De quanto em quanto tempo fecha a conversa dos canais que pararam."""
