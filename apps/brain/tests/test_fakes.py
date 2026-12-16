from .contracts import (
	EpisodeIndexContract,
	FactStoreContract,
	LearningQueueContract,
	MemberDirectoryContract,
	MessageLogContract,
	ProfileStoreContract,
)
from .fakes import (
	FakeEpisodeIndex,
	FakeFactStore,
	FakeLearningQueue,
	FakeMemberDirectory,
	FakeMessageLog,
	FakeProfileStore,
)


class TestFakeMessageLog(MessageLogContract):
	async def make(self) -> FakeMessageLog:
		return FakeMessageLog()


class TestFakeEpisodeIndex(EpisodeIndexContract):
	async def make(self) -> FakeEpisodeIndex:
		return FakeEpisodeIndex()


class TestFakeFactStore(FactStoreContract):
	async def make(self) -> FakeFactStore:
		return FakeFactStore()


class TestFakeLearningQueue(LearningQueueContract):
	async def make(self) -> FakeLearningQueue:
		return FakeLearningQueue()


class TestFakeMemberDirectory(MemberDirectoryContract):
	async def make(self) -> FakeMemberDirectory:
		return FakeMemberDirectory()


class TestFakeProfileStore(ProfileStoreContract):
	async def make(self) -> FakeProfileStore:
		return FakeProfileStore()
