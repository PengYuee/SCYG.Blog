"""Sequential current-snapshot indexing, confirmation, then acknowledgement."""

import logging
import re
from collections.abc import Mapping
from dataclasses import dataclass
from typing import Final, Protocol

import anyio
from anyio.to_thread import run_sync

from scyg_agent.adapters.article_index_source import (
    ArticleIndexSourceClient,
    ArticleIndexSourceError,
)
from scyg_agent.adapters.article_index_stream import ArticleIndexStream
from scyg_agent.adapters.embedding import EmbeddingError
from scyg_agent.adapters.vector_models import VectorArticle
from scyg_agent.adapters.vector_store import VectorStoreError
from scyg_agent.article_index_markdown import prepare_article
from scyg_agent.article_index_settings import ArticleIndexSettings

_LOGGER = logging.getLogger(__name__)
_DECIMAL_MAX_LENGTH: Final = 20


class IndexVectors(Protocol):
    """The existing vector component's replacement and deletion operations."""

    async def replace(self, article: VectorArticle) -> int:
        """Embed everything before deleting old nodes."""
        ...

    async def delete(self, article_id: int) -> None:
        """Delete all article versions only for explicit source tombstones."""
        ...


@dataclass(frozen=True, slots=True)
class ArticleIndexWorker:
    """Exactly one instance executes one message at a time."""

    settings: ArticleIndexSettings
    source: ArticleIndexSourceClient
    vectors: IndexVectors
    stream: ArticleIndexStream
    fingerprint: str

    async def process(self, message_id: str, fields: Mapping[str, str]) -> None:
        """The timeout covers fetch, preprocessing, embeddings, storage, confirm and ack."""
        with anyio.fail_after(self.settings.process_timeout_seconds):
            article_id = _positive_decimal(fields.get("article_id", ""), 2**63 - 1)
            _ = _positive_decimal(fields.get("version", ""), 2**64 - 1)
            snapshot = await self.source.fetch(article_id)
            if snapshot.article_id != article_id:
                message = "source identity mismatch"
                raise ValueError(message)
            if snapshot.indexed_version != snapshot.version:
                if snapshot.is_deleted:
                    await self.vectors.delete(article_id)
                else:
                    article = await run_sync(
                        prepare_article,
                        snapshot,
                        self.settings,
                        self.fingerprint,
                        abandon_on_cancel=True,
                    )
                    _ = await self.vectors.replace(article)
            await self.source.confirm(article_id, snapshot.version)
            await self.stream.ack(message_id)

    async def attempt(self, message_id: str, fields: Mapping[str, str]) -> None:
        """Retain failed messages in PEL and proceed to other work without logging content."""
        try:
            await self.process(message_id, fields)
        except (
            ArticleIndexSourceError,
            EmbeddingError,
            VectorStoreError,
            ValueError,
            TimeoutError,
        ):
            _LOGGER.warning("Article indexing failed; message remains pending")

    async def run(self) -> None:
        """Bound recovery to one scan page before accepting fresh work."""
        while True:
            for message_id, fields in await self.stream.reclaim():
                await self.attempt(message_id, fields)
            for message_id, fields in await self.stream.read():
                await self.attempt(message_id, fields)


def _positive_decimal(value: str, maximum: int) -> int:
    if re.fullmatch(r"[1-9][0-9]*", value) is None or len(value) > _DECIMAL_MAX_LENGTH:
        message = "invalid index notification"
        raise ValueError(message)
    number = int(value)
    if number > maximum:
        message = "index notification out of range"
        raise ValueError(message)
    return number
