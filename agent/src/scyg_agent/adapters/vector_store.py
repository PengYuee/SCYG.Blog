"""Article-scoped LlamaIndex operations without runtime schema creation."""

import asyncio  # noqa: RUF100  # noqa: ANYIO_OK - 租约 starter 必须同步启动懒 SDK 协程。
from collections.abc import Awaitable, Callable, Coroutine
from dataclasses import dataclass, field
from enum import StrEnum
from typing import Final, Protocol

import anyio
from asyncpg import PostgresError
from llama_index.core.schema import BaseNode, MetadataMode, TextNode
from llama_index.core.vector_stores.types import (
    FilterOperator,
    MetadataFilter,
    MetadataFilters,
    VectorStoreQuery,
)
from llama_index.vector_stores.postgres import PGVectorStore
from pydantic import TypeAdapter, ValidationError
from sqlalchemy.exc import SQLAlchemyError

from scyg_agent.adapters.embedding import EmbeddingClient
from scyg_agent.adapters.vector_models import (
    ArticleIdentifier,
    VectorArticle,
    VectorHit,
    VectorMetadata,
)

VECTOR_DIMENSIONS: Final = 1024
_MAX_RESULTS: Final = 20
_ARTICLE_ID: Final = TypeAdapter[int](ArticleIdentifier)


class VectorDispatch(Protocol):
    """Fence each query dependency with the caller's existing execution lease."""

    async def dispatch[T](self, start: Callable[[], Awaitable[T]]) -> T:
        """Admit one asynchronous operation before starting it."""
        ...


def start_vector_operation[T](operation: Coroutine[object, object, T]) -> asyncio.Task[T]:
    """Start SDK work in the caller's synchronous lease-fenced factory."""
    return asyncio.Task(operation, loop=asyncio.get_running_loop(), eager_start=True)


class VectorFailureKind(StrEnum):
    """Stable errors that never contain connection URLs, SQL or source text."""

    CONFIGURATION = "invalid_configuration"
    INPUT = "invalid_input"
    SCHEMA = "schema_not_ready"
    STORAGE = "storage_error"
    TIMEOUT = "timeout"
    RESPONSE = "invalid_response"


class VectorStoreError(Exception):
    """Carry only the safe vector-operation failure category."""

    kind: VectorFailureKind

    def __init__(self, kind: VectorFailureKind) -> None:
        """Discard driver details at the adapter boundary."""
        self.kind = kind
        super().__init__(kind.value)


@dataclass(frozen=True, slots=True)
class ArticleVectorStore:
    """Replace one article at a time; the caller serializes writes to the same ID."""

    collection: str
    embedding: EmbeddingClient = field(repr=False)
    store: PGVectorStore = field(repr=False)

    def _filters(self, article_id: int | None = None) -> MetadataFilters:
        filters: list[MetadataFilter | MetadataFilters] = [
            MetadataFilter(key="collection", value=[self.collection], operator=FilterOperator.IN)
        ]
        if article_id is not None:
            try:
                validated = _ARTICLE_ID.validate_python(article_id, strict=True)
            except ValidationError:
                raise VectorStoreError(VectorFailureKind.INPUT) from None
            # EQ parses even numeric strings as floats; IN preserves exact text.
            filters.append(
                MetadataFilter(key="article_id", value=[str(validated)], operator=FilterOperator.IN)
            )
        return MetadataFilters(filters=filters)

    async def replace(self, article: VectorArticle) -> int:
        """Embed first, then replace this collection's article without duplicate nodes."""
        try:
            with anyio.fail_after(self.embedding.settings.timeout_seconds):
                vectors = await self.embedding.embed(
                    [
                        f"{article.title}\n{article.digest}\n{chunk.section}\n{chunk.text}"
                        for chunk in article.chunks
                    ]
                )
                nodes: list[BaseNode] = []
                for chunk, vector in zip(article.chunks, vectors, strict=True):
                    metadata = VectorMetadata(
                        collection=self.collection,
                        article_id=article.article_id,
                        source_version=article.source_version,
                        title=article.title,
                        ordinal=chunk.ordinal,
                        section=chunk.section,
                        status=article.status,
                        article_type_id=article.article_type_id,
                        tag_ids=article.tag_ids,
                        index_fingerprint=article.index_fingerprint,
                    )
                    nodes.append(
                        TextNode(
                            id_=(
                                f"{self.collection}:{article.article_id}:"
                                f"{article.source_version}:{article.index_fingerprint}:{chunk.ordinal}"
                            ),
                            text=chunk.text,
                            embedding=list(vector),
                            metadata=metadata.model_dump(),
                        )
                    )
                await self.store.adelete_nodes(filters=self._filters(article.article_id))
                _ = await self.store.async_add(nodes)
        except TimeoutError:
            raise VectorStoreError(VectorFailureKind.TIMEOUT) from None
        except (SQLAlchemyError, OSError, PostgresError):
            raise VectorStoreError(VectorFailureKind.STORAGE) from None
        return len(nodes)

    async def search(
        self,
        query: str,
        limit: int = 5,
        *,
        published_only: bool = False,
        index_fingerprint: str | None = None,
        dispatch: VectorDispatch | None = None,
    ) -> tuple[VectorHit, ...]:
        """Use LlamaIndex's exact cosine query and return typed fragment evidence."""
        if not query.strip() or not 1 <= limit <= _MAX_RESULTS:
            raise VectorStoreError(VectorFailureKind.INPUT)
        filters = self._filters()
        if published_only:
            filters.filters.append(
                MetadataFilter(key="status", value=["2"], operator=FilterOperator.IN)
            )
        if index_fingerprint is not None:
            filters.filters.append(
                MetadataFilter(
                    key="index_fingerprint",
                    value=[index_fingerprint],
                    operator=FilterOperator.IN,
                )
            )
        try:
            with anyio.fail_after(self.embedding.settings.timeout_seconds):
                vectors = (
                    await self.embedding.embed([query])
                    if dispatch is None
                    else await dispatch.dispatch(
                        lambda: start_vector_operation(self.embedding.embed([query]))
                    )
                )
                request = VectorStoreQuery(
                    query_embedding=list(vectors[0]), similarity_top_k=limit, filters=filters
                )
                result = (
                    await self.store.aquery(request)
                    if dispatch is None
                    else await dispatch.dispatch(
                        lambda: start_vector_operation(self.store.aquery(request))
                    )
                )
        except TimeoutError:
            raise VectorStoreError(VectorFailureKind.TIMEOUT) from None
        except (SQLAlchemyError, OSError, PostgresError):
            raise VectorStoreError(VectorFailureKind.STORAGE) from None
        nodes, scores = result.nodes or [], result.similarities or []
        if len(nodes) != len(scores):
            raise VectorStoreError(VectorFailureKind.RESPONSE)
        try:
            return tuple(
                VectorHit.model_validate(
                    VectorMetadata.model_validate(node.metadata).model_dump()
                    | {"text": node.get_content(metadata_mode=MetadataMode.NONE), "score": score}
                )
                for node, score in zip(nodes, scores, strict=True)
            )
        except ValidationError:
            raise VectorStoreError(VectorFailureKind.RESPONSE) from None

    async def delete(self, article_id: int) -> None:
        """Delete every version of one article in this collection; absence is success."""
        filters = self._filters(article_id)
        try:
            with anyio.fail_after(self.embedding.settings.timeout_seconds):
                await self.store.adelete_nodes(filters=filters)
        except TimeoutError:
            raise VectorStoreError(VectorFailureKind.TIMEOUT) from None
        except (SQLAlchemyError, OSError, PostgresError):
            raise VectorStoreError(VectorFailureKind.STORAGE) from None
