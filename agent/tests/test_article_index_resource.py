"""Lifecycle ownership and observable worker failure without real endpoints."""

from collections.abc import AsyncIterator
from contextlib import asynccontextmanager
from typing import override

import anyio
import pytest
from redis.exceptions import ConnectionError as RedisConnectionError

from scyg_agent import article_index_resource as module
from scyg_agent.adapters.article_index_stream import ArticleIndexStream
from scyg_agent.article_index_resource import ArticleIndexResource
from scyg_agent.article_index_settings import ArticleIndexSettings
from scyg_agent.config import ApplicationSettings, EmbeddingSettings, load_settings
from tests.test_article_index_worker import Redis, Source, Vectors


def test_resource_shutdown_cancels_reader_and_closes_every_owned_resource(
    configured_environment: None,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    assert configured_environment is None

    async def scenario() -> None:
        events: list[str] = []
        reading = anyio.Event()

        class Client(Redis):
            @override
            async def execute_command(self, *args: str | int) -> object:
                if args[0] == "XGROUP":
                    return "OK"
                if args[0] == "XAUTOCLAIM":
                    response: list[object] = ["0-0", [], []]
                    return response
                reading.set()
                await anyio.Event().wait()
                return None

        class SourceClient(Source):
            async def close(self) -> None:
                events.append("source_close")

        @asynccontextmanager
        async def open_vectors(*_args: object) -> AsyncIterator[Vectors]:
            try:
                yield Vectors(events)
            finally:
                events.append("vectors_close")

        settings = load_settings().model_copy(
            update={
                "article_index": ArticleIndexSettings(enabled=True),
                "embedding": EmbeddingSettings.model_validate(
                    {
                        "model": "model",
                        "base_url": "https://provider.invalid/v1",
                        "api_key": "secret",
                        "dimensions": 1024,
                    }
                ),
            }
        )

        def make_source(*_args: object) -> SourceClient:
            return SourceClient(events)

        def make_stream(_settings: ApplicationSettings) -> ArticleIndexStream:
            return stream

        monkeypatch.setattr(module, "ArticleIndexGrpcClient", make_source)
        monkeypatch.setattr(module, "open_vector_store", open_vectors)
        stream = ArticleIndexStream(Client(events), settings.article_index)
        monkeypatch.setattr(ArticleIndexStream, "create", make_stream)
        resource = ArticleIndexResource(settings)
        await resource.start()
        with anyio.fail_after(5):
            await reading.wait()
        assert (await resource.probe()).ready
        await resource.stop()
        assert not (await resource.probe()).ready
        assert events == ["vectors_close", "close", "source_close"]

    anyio.run(scenario)


def test_resource_reports_terminal_worker_failure(
    configured_environment: None,
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    assert configured_environment is None

    async def scenario() -> None:
        events: list[str] = []
        failed = anyio.Event()

        class Client(Redis):
            @override
            async def execute_command(self, *args: str | int) -> object:
                if args[0] == "XGROUP":
                    return "OK"
                failed.set()
                message = "unavailable"
                raise RedisConnectionError(message)

        class SourceClient(Source):
            async def close(self) -> None:
                events.append("source_close")

        @asynccontextmanager
        async def open_vectors(*_args: object) -> AsyncIterator[Vectors]:
            yield Vectors(events)

        settings = load_settings().model_copy(
            update={
                "article_index": ArticleIndexSettings(enabled=True),
                "embedding": EmbeddingSettings.model_validate(
                    {
                        "model": "model",
                        "base_url": "https://provider.invalid/v1",
                        "api_key": "secret",
                        "dimensions": 1024,
                    }
                ),
            }
        )

        def make_source(*_args: object) -> SourceClient:
            return SourceClient(events)

        def make_stream(_settings: ApplicationSettings) -> ArticleIndexStream:
            return stream

        monkeypatch.setattr(module, "ArticleIndexGrpcClient", make_source)
        monkeypatch.setattr(module, "open_vector_store", open_vectors)
        stream = ArticleIndexStream(Client(events), settings.article_index)
        monkeypatch.setattr(ArticleIndexStream, "create", make_stream)
        resource = ArticleIndexResource(settings)
        await resource.start()
        with anyio.fail_after(5):
            await failed.wait()
        assert not (await resource.probe()).ready
        with pytest.raises(RuntimeError, match="Article indexing worker failed"):
            await resource.stop()
        assert events == ["close", "source_close"]

    anyio.run(scenario)
