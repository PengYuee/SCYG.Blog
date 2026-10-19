"""Deterministic processing order, recovery and cancellation checks."""

from collections.abc import Mapping
from contextlib import AbstractContextManager
from dataclasses import dataclass, field

import anyio
import pytest
from pydantic import ValidationError

from scyg_agent.adapters.article_index_source import ArticleIndexSource, ArticleIndexSourceError
from scyg_agent.adapters.article_index_stream import ArticleIndexStream
from scyg_agent.adapters.embedding import EmbeddingError, EmbeddingFailureKind
from scyg_agent.adapters.vector_models import VectorArticle
from scyg_agent.article_index_settings import ArticleIndexSettings
from scyg_agent.article_index_worker import ArticleIndexWorker


@dataclass
class Source:
    events: list[str]
    snapshot: ArticleIndexSource = field(
        default_factory=lambda: ArticleIndexSource(
            article_id=1,
            version=9,
            indexed_version=0,
            is_deleted=False,
            title="current",
        )
    )
    failure: str = ""

    async def fetch(self, article_id: int) -> ArticleIndexSource:
        self.events.append(f"fetch:{article_id}")
        if self.failure == "missing":
            message = "not_found"
            raise ArticleIndexSourceError(message)
        return self.snapshot

    async def confirm(self, article_id: int, version: int) -> None:
        self.events.append(f"confirm:{article_id}:{version}")
        if self.failure == "confirm":
            message = "confirm_failed"
            raise ArticleIndexSourceError(message)


@dataclass
class Vectors:
    events: list[str]
    fail: bool = False
    entered: anyio.Event | None = None
    release: anyio.Event | None = None

    async def replace(self, article: VectorArticle) -> int:
        self.events.append(f"replace:{article.source_version}")
        if self.entered is not None and self.release is not None:
            self.entered.set()
            await self.release.wait()
        if self.fail:
            raise EmbeddingError(EmbeddingFailureKind.PROVIDER)
        return len(article.chunks)

    async def delete(self, article_id: int) -> None:
        self.events.append(f"delete:{article_id}")


@dataclass
class Redis:
    events: list[str]
    responses: list[object] = field(default_factory=list)
    commands: list[tuple[str | int, ...]] = field(default_factory=list)

    async def execute_command(self, *args: str | int) -> object:
        self.commands.append(args)
        if args[0] == "EVAL":
            self.events.append(f"ack:{args[-1]}")
            return 1
        return self.responses.pop(0)

    async def aclose(self) -> None:
        self.events.append("close")


def make_worker(
    source: Source,
    vectors: Vectors,
    redis: Redis,
    settings: ArticleIndexSettings | None = None,
) -> ArticleIndexWorker:
    config = settings or ArticleIndexSettings()
    return ArticleIndexWorker(config, source, vectors, ArticleIndexStream(redis, config), "fp")


def test_current_version_replaces_before_confirm_and_ack() -> None:
    events: list[str] = []
    worker = make_worker(Source(events), Vectors(events), Redis(events))
    anyio.run(worker.process, "1-0", {"article_id": "1", "version": "2"})
    assert events == ["fetch:1", "replace:9", "confirm:1:9", "ack:1-0"]


def test_success_atomically_releases_only_the_confirmed_entry() -> None:
    events: list[str] = []
    redis = Redis(events)
    worker = make_worker(Source(events), Vectors(events), redis)
    anyio.run(worker.process, "1-0", {"article_id": "1", "version": "2"})
    assert len(redis.commands) == 1
    assert redis.commands[0][0] == "EVAL"
    assert redis.commands[0][2:] == (1, worker.settings.stream, worker.settings.group, "1-0")


@pytest.mark.parametrize("deleted", [False, True])
def test_duplicate_skips_vectors_but_confirms_actual_version(*, deleted: bool) -> None:
    events: list[str] = []
    source = Source(events)
    source.snapshot = source.snapshot.model_copy(
        update={"indexed_version": 9, "is_deleted": deleted}
    )
    anyio.run(
        make_worker(source, Vectors(events), Redis(events)).process,
        "1-0",
        {"article_id": "1", "version": "1"},
    )
    assert events == ["fetch:1", "confirm:1:9", "ack:1-0"]


def test_explicit_deleted_snapshot_cleans_all_article_versions() -> None:
    events: list[str] = []
    source = Source(events)
    source.snapshot = source.snapshot.model_copy(update={"is_deleted": True})
    anyio.run(
        make_worker(source, Vectors(events), Redis(events)).process,
        "1-0",
        {"article_id": "1", "version": "1"},
    )
    assert events == ["fetch:1", "delete:1", "confirm:1:9", "ack:1-0"]


@pytest.mark.parametrize("failure", ["missing", "confirm", "embedding"])
def test_failure_retains_pending_without_premature_progress(failure: str) -> None:
    events: list[str] = []
    worker = make_worker(
        Source(events, failure=failure), Vectors(events, fail=failure == "embedding"), Redis(events)
    )
    anyio.run(worker.attempt, "1-0", {"article_id": "1", "version": "2"})
    assert not any(event.startswith("ack") for event in events)
    if failure in {"missing", "embedding"}:
        assert not any(event.startswith("confirm") for event in events)
    if failure == "missing":
        assert events == ["fetch:1"]


@pytest.mark.parametrize("value", ["0", "-1", "1.0", "1e3", "", " 1", "\uff11"])
def test_notification_requires_positive_ascii_decimal(value: str) -> None:
    events: list[str] = []
    worker = make_worker(Source(events), Vectors(events), Redis(events))
    anyio.run(worker.attempt, "1-0", {"article_id": value, "version": "1"})
    assert events == []


def test_reclaim_carries_cursor_and_uses_idle_threshold_with_count_one() -> None:
    events: list[str] = []
    redis = Redis(
        events,
        [
            ["8-0", [("1-0", {"article_id": "1", "version": "1"})], []],
            [["stream", [("2-0", {"article_id": "2", "version": "1"})]]],
            ["0-0", [], []],
        ],
    )
    stream = ArticleIndexStream(redis, ArticleIndexSettings())

    async def scenario() -> None:
        assert (await stream.reclaim())[0][0] == "1-0"
        assert (await stream.read())[0][0] == "2-0"
        assert await stream.reclaim() == []

    anyio.run(scenario)
    assert redis.commands[0][-4:] == (240_000, "0-0", "COUNT", 1)
    assert redis.commands[2][-4:] == (240_000, "8-0", "COUNT", 1)


def test_shutdown_cancels_inflight_work_without_confirm_or_ack() -> None:
    async def scenario() -> None:
        events: list[str] = []
        entered, release = anyio.Event(), anyio.Event()
        worker = make_worker(
            Source(events), Vectors(events, entered=entered, release=release), Redis(events)
        )
        with anyio.fail_after(5):
            async with anyio.create_task_group() as tasks:
                _ = tasks.start_soon(worker.process, "1-0", {"article_id": "1", "version": "1"})
                await entered.wait()
                tasks.cancel_scope.cancel()
        assert events == ["fetch:1", "replace:9"]

    anyio.run(scenario)


def test_full_processing_timeout_leaves_message_pending(monkeypatch: pytest.MonkeyPatch) -> None:
    events: list[str] = []
    fail_after = anyio.fail_after

    def expire_immediately(_delay: float | None) -> AbstractContextManager[anyio.CancelScope]:
        return fail_after(0)

    monkeypatch.setattr("scyg_agent.article_index_worker.anyio.fail_after", expire_immediately)
    worker = make_worker(Source(events), Vectors(events), Redis(events))

    async def scenario() -> None:
        with pytest.raises(TimeoutError):
            await worker.process("1-0", {"article_id": "1", "version": "1"})

    anyio.run(scenario)
    assert not any(event.startswith(("confirm", "ack")) for event in events)


def test_poison_pending_item_does_not_starve_new_messages() -> None:
    events: list[str] = []
    redis = Redis(
        events,
        [
            ["8-0", [("1-0", {"article_id": "invalid", "version": "1"})], []],
            [["stream", [("2-0", {"article_id": "1", "version": "1"})]]],
        ],
    )
    worker = make_worker(Source(events), Vectors(events), redis)

    async def scenario() -> None:
        with pytest.raises(IndexError):
            await worker.run()

    anyio.run(scenario)
    assert events == ["fetch:1", "replace:9", "confirm:1:9", "ack:2-0"]
    assert redis.commands[-1][-3:] == ("8-0", "COUNT", 1)


@pytest.mark.parametrize(
    "changes",
    [
        {"reclaim_idle_seconds": 180},
        {"chunk_size": 64},
        {"chunk_overlap": -1},
    ],
)
def test_settings_reject_unsafe_processing_and_chunk_bounds(changes: Mapping[str, int]) -> None:
    with pytest.raises(ValidationError):
        _ = ArticleIndexSettings.model_validate(dict(changes))
