"""Entrada HTTP: traduz JSON para os casos de uso. O bot e o unico cliente."""

import secrets
from datetime import datetime
from typing import Annotated, Literal

from fastapi import Depends, FastAPI, HTTPException, status
from fastapi.security import HTTPAuthorizationCredentials, HTTPBearer
from pydantic import AwareDatetime, BaseModel, Field

from brain.application.about_member import DEFAULT_FACT_LIMIT, AboutMember
from brain.application.group_profile import GroupProfileLookup
from brain.application.import_facts import MAX_LEGACY_CHARS, ImportLegacyFacts, LegacyFact
from brain.application.ingest import Ingest
from brain.application.search import DEFAULT_LIMIT, Search
from brain.application.turn_context import TurnContext, TurnContextRequest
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


class MemberOut(BaseModel):
	author_id: str
	display_name: str
	names: list[str]
	last_seen: datetime


class MembersOut(BaseModel):
	members: list[MemberOut]


class MemberFactsSearchIn(BaseModel):
	channel_id: str = Field(min_length=1)
	member: str = Field(min_length=1)
	query: str | None = None
	limit: int = DEFAULT_FACT_LIMIT


class FactOut(BaseModel):
	id: str
	kind: str
	statement: str
	source: str
	evidence: list[str]
	observed_at: datetime


class MemberFactsSearchOut(BaseModel):
	subject_id: str | None
	display_name: str | None
	facts: list[FactOut]


class ContextIn(BaseModel):
	channel_id: str = Field(min_length=1)
	author_id: str = Field(min_length=1)
	text: str
	replied_text: str | None = None
	mentioned_ids: list[str] = Field(default_factory=list)
	recent_message_ids: list[str] = Field(default_factory=list)
	recent_texts: list[str] = Field(default_factory=list)


class SectionOut(BaseModel):
	kind: str
	chars: int


class ContextOut(BaseModel):
	context: str
	sections: list[SectionOut]


class GroupProfileOut(BaseModel):
	body: str | None


class LegacyFactIn(BaseModel):
	channel_id: str = Field(min_length=1)
	subject_id: str = Field(min_length=1)
	kind: Literal[
		"gosto", "opiniao", "fato", "habito", "relacao", "bordao", "piada_interna", "combinado", "evento", "licao"
	]
	statement: str = Field(min_length=1, max_length=MAX_LEGACY_CHARS)


class ImportFactsIn(BaseModel):
	facts: list[LegacyFactIn] = Field(max_length=MAX_BATCH)


class ImportFactsOut(BaseModel):
	imported: int
	skipped: int


def create_app(
	*,
	ingest: Ingest,
	search: Search,
	about: AboutMember,
	turn_context: TurnContext,
	group_profile: GroupProfileLookup,
	import_facts: ImportLegacyFacts,
	api_key: str,
) -> FastAPI:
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

	@app.get("/v1/channels/{channel_id}/members", dependencies=protected)
	async def channel_members(channel_id: str) -> MembersOut:  # pyright: ignore[reportUnusedFunction]
		entries = await about.members_in_channel(channel_id)
		return MembersOut(
			members=[
				MemberOut(
					author_id=m.author_id,
					display_name=m.display_name,
					names=list(m.names),
					last_seen=m.last_seen,
				)
				for m in entries
			]
		)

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

	@app.post("/v1/members/facts/search", dependencies=protected)
	async def search_member_facts(body: MemberFactsSearchIn) -> MemberFactsSearchOut:  # pyright: ignore[reportUnusedFunction]
		result = await about.facts(body.channel_id, body.member, query=body.query, limit=body.limit)
		return MemberFactsSearchOut(
			subject_id=result.subject_id,
			display_name=result.display_name,
			facts=[
				FactOut(
					id=f.id,
					kind=f.kind,
					statement=f.statement,
					source=f.source,
					evidence=list(f.evidence),
					observed_at=f.observed_at,
				)
				for f in result.facts
			],
		)

	@app.post("/v1/context", dependencies=protected)
	async def build_context(body: ContextIn) -> ContextOut:  # pyright: ignore[reportUnusedFunction]
		result = await turn_context.build(
			TurnContextRequest(
				channel_id=body.channel_id,
				author_id=body.author_id,
				text=body.text,
				replied_text=body.replied_text,
				mentioned_ids=tuple(body.mentioned_ids),
				recent_message_ids=tuple(body.recent_message_ids),
				recent_texts=tuple(body.recent_texts),
			)
		)
		return ContextOut(
			context=result.context,
			sections=[SectionOut(kind=s.kind, chars=s.chars) for s in result.sections],
		)

	@app.get("/v1/channels/{channel_id}/profile", dependencies=protected)
	async def channel_profile(channel_id: str) -> GroupProfileOut:  # pyright: ignore[reportUnusedFunction]
		return GroupProfileOut(body=await group_profile.get(channel_id))

	@app.post("/v1/facts/import", dependencies=protected)
	async def import_legacy_facts(body: ImportFactsIn) -> ImportFactsOut:  # pyright: ignore[reportUnusedFunction]
		report = await import_facts.run([LegacyFact(**f.model_dump()) for f in body.facts])
		return ImportFactsOut(imported=report.imported, skipped=report.skipped)

	return app
