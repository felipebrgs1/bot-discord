from datetime import UTC, datetime, timedelta

from brain.domain.episodes import Message

T0 = datetime(2026, 12, 1, 20, 0, tzinfo=UTC)


def later(minutes: float) -> datetime:
	return T0 + timedelta(minutes=minutes)


def msg(
	seq: int,
	minute: float,
	body: str = "oi",
	author: str = "ana",
	from_bot: bool = False,
	channel: str = "c1",
) -> Message:
	return Message(
		seq=seq,
		channel_id=channel,
		author_id=f"id-{author}",
		author_name=author.capitalize(),
		message_id=f"{channel}-m{seq}",
		body=body,
		created_at=later(minute),
		from_bot=from_bot,
	)
