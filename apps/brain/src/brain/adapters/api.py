"""Entrada HTTP: traduz JSON para os casos de uso. O bot e o unico cliente."""

import secrets
from datetime import datetime
from typing import Annotated

from fastapi import Depends, FastAPI, HTTPException, status
from fastapi.security import HTTPAuthorizationCredentials, HTTPBearer
from pydantic import AwareDatetime, BaseModel, Field

from brain.application.ingest import Ingest
from brain.application.search import DEFAULT_LIMIT, Search
from brain.domain.episodes import Message

MAX_BATCH = 500


class MessageIn(BaseModel):
	seq: int = Field(ge=1)
	channel_id: str = Field(min_length=1)
	author_id: str
	author_name: str
	message_id: str = Field(min_length=1)
	body: str
	# Com fuso obrigatorio: data sem fuso mudaria de hora conforme a maquina.
	created_at: AwareDatetime
	from_bot: bool = False


class MessagesIn(BaseModel):
	messages: list[MessageIn] = Field(max_length=MAX_BATCH)


class IngestOut(BaseModel):
	stored: int
	episodes: int


class CursorOut(BaseModel):
	seq: int


class SearchIn(BaseModel):
	channel_id: str = Field(min_length=1)
	query: str
	author_id: str | None = None
	days: int | None = None
	limit: int = DEFAULT_LIMIT


class HitOut(BaseModel):
	started_at: datetime
	ended_at: datetime
	transcript: str
	score: float


class SearchOut(BaseModel):
	hits: list[HitOut]


def create_app(*, ingest: Ingest, search: Search, api_key: str) -> FastAPI:
	app = FastAPI(title="elmatadore brain")
	bearer = HTTPBearer(auto_error=False)

	def authorized(credentials: Annotated[HTTPAuthorizationCredentials | None, Depends(bearer)]) -> None:
		if credentials is None or not secrets.compare_digest(credentials.credentials.encode(), api_key.encode()):
			raise HTTPException(status.HTTP_401_UNAUTHORIZED, "chave inválida")

	protected = [Depends(authorized)]

	@app.get("/healthz")
	async def healthz() -> dict[str, str]:  # pyright: ignore[reportUnusedFunction]
		return {"status": "ok"}

	@app.get("/v1/channels/{channel_id}/cursor", dependencies=protected)
	async def cursor(channel_id: str) -> CursorOut:  # pyright: ignore[reportUnusedFunction]
		return CursorOut(seq=await ingest.cursor(channel_id))

	@app.post("/v1/messages", dependencies=protected)
	async def messages(body: MessagesIn) -> IngestOut:  # pyright: ignore[reportUnusedFunction]
		report = await ingest.accept([Message(**m.model_dump()) for m in body.messages])
		return IngestOut(stored=report.stored, episodes=report.episodes)

	@app.post("/v1/search", dependencies=protected)
	async def search_episodes(body: SearchIn) -> SearchOut:  # pyright: ignore[reportUnusedFunction]
		hits = await search.run(body.channel_id, body.query, author_id=body.author_id, days=body.days, limit=body.limit)
		return SearchOut(
			hits=[
				HitOut(started_at=h.started_at, ended_at=h.ended_at, transcript=h.transcript, score=h.score)
				for h in hits
			]
		)

	return app
