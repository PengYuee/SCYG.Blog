"""Own the independently enabled indexing task and all its downstream resources."""

import asyncio  # noqa: RUF100  # noqa: ANYIO_OK - Matches the existing asyncio lifecycle owner.
import logging
from contextlib import AsyncExitStack, suppress
from typing import final

import anyio
from redis.exceptions import RedisError

from scyg_agent.adapters.article_index_source import ArticleIndexGrpcClient
from scyg_agent.adapters.article_index_stream import ArticleIndexStream
from scyg_agent.adapters.vector_resource import open_vector_store
from scyg_agent.article_index_markdown import index_fingerprint
from scyg_agent.article_index_worker import ArticleIndexWorker
from scyg_agent.config import ApplicationSettings
from scyg_agent.lifecycle import ComponentDiagnostic

_LOGGER = logging.getLogger(__name__)


@final
class ArticleIndexResource:
    """A single sequential consumer; enable on exactly one deployment replica."""

    def __init__(self, settings: ApplicationSettings) -> None:
        """Store configuration without allocating network resources."""
        self._settings = settings
        self._stack = AsyncExitStack()
        self._task: asyncio.Task[None] | None = None

    @property
    def name(self) -> str:
        """Return the health component name."""
        return "article_index"

    async def start(self) -> None:
        """Prepare resources/group, and expose worker termination through readiness."""
        embedding = self._settings.embedding
        if embedding is None:
            message = "article indexing requires embedding"
            raise ValueError(message)
        started = False
        try:
            source = ArticleIndexGrpcClient(
                self._settings.blog_grpc_target.get_secret_value(),
                self._settings.blog_deadline_seconds,
            )
            _ = self._stack.push_async_callback(source.close)
            stream = ArticleIndexStream.create(self._settings)
            _ = self._stack.push_async_callback(stream.close)
            vectors = await self._stack.enter_async_context(
                open_vector_store(self._settings, self._settings.article_index.collection)
            )
            await stream.start()
            worker = ArticleIndexWorker(
                self._settings.article_index,
                source,
                vectors,
                stream,
                index_fingerprint(embedding, self._settings.article_index),
            )
            self._task = asyncio.create_task(self._run(worker), name="article-index")
            self._task.add_done_callback(self._observe)
            started = True
        finally:
            if not started:
                with anyio.CancelScope(shield=True):
                    await self._stack.aclose()

    @staticmethod
    async def _run(worker: ArticleIndexWorker) -> None:
        try:
            await worker.run()
        except RedisError:
            message = "Article indexing worker failed"
            raise RuntimeError(message) from None

    @staticmethod
    def _observe(task: asyncio.Task[None]) -> None:
        if not task.cancelled() and task.exception() is not None:
            _LOGGER.error("Article indexing worker terminated")

    async def stop(self) -> None:
        """Stop reads and cancel in-flight processing; unfinished messages remain pending."""
        try:
            if self._task is not None:
                _ = self._task.cancel()
                with suppress(asyncio.CancelledError):
                    await self._task
        finally:
            with anyio.CancelScope(shield=True):
                await self._stack.aclose()

    async def probe(self) -> ComponentDiagnostic:
        """A dead consumer cannot report healthy while ordinary Run work continues."""
        ready = self._task is not None and not self._task.done()
        return ComponentDiagnostic(self.name, ready, "running" if ready else "not_running")
