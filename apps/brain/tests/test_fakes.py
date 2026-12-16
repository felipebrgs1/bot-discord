from .contracts import EpisodeIndexContract, MessageLogContract
from .fakes import FakeEpisodeIndex, FakeMessageLog


class TestFakeMessageLog(MessageLogContract):
	async def make(self) -> FakeMessageLog:
		return FakeMessageLog()


class TestFakeEpisodeIndex(EpisodeIndexContract):
	async def make(self) -> FakeEpisodeIndex:
		return FakeEpisodeIndex()
