"""Verify a real vector round trip using an isolated, automatically cleaned collection."""

import sys
from collections.abc import Sequence
from dataclasses import dataclass
from uuid import uuid4

import anyio
import httpx
from pydantic import ValidationError

from scyg_agent.adapters.embedding import EmbeddingError
from scyg_agent.adapters.vector_models import ArticleChunk, VectorArticle, VectorHit
from scyg_agent.adapters.vector_resource import open_vector_store
from scyg_agent.adapters.vector_store import (
    VECTOR_DIMENSIONS,
    VectorFailureKind,
    VectorStoreError,
)
from scyg_agent.config import ApplicationSettings, ConfigurationFileError, load_settings


@dataclass(frozen=True, slots=True)
class VectorCheckResult:
    """Safe verification receipt without credentials, source text or vector values."""

    fragments: int
    dimensions: int


def _require_source(hits: Sequence[VectorHit], article: VectorArticle, count: int) -> None:
    """Check cardinality and the highest-ranked source without hiding failed evidence."""
    if (
        len(hits) != count
        or hits[0].article_id != article.article_id
        or hits[0].source_version != article.source_version
        or hits[0].title != article.title
    ):
        raise VectorStoreError(VectorFailureKind.RESPONSE)


async def verify_vector_store(
    settings: ApplicationSettings, *, transport: httpx.AsyncBaseTransport | None = None
) -> VectorCheckResult:
    """Write, repeat, retrieve and delete only this invocation's collection."""
    database_article = VectorArticle(
        article_id=1,
        source_version=7,
        title="PostgreSQL 数据库查询优化",
        chunks=(
            ArticleChunk(
                ordinal=0,
                section="索引",
                text="查询变慢时可结合过滤条件建立合适的数据库索引。这样能够减少全表扫描。",
            ),
            ArticleChunk(
                ordinal=1,
                section="执行计划",
                text="使用 EXPLAIN ANALYZE 检查执行计划和实际耗时。根据读取行数定位慢查询。",
            ),
        ),
    )
    cooking_article = VectorArticle(
        article_id=2,
        source_version=3,
        title="家庭烘焙",
        chunks=(ArticleChunk(ordinal=0, section="蛋糕", text="制作蛋糕需要面粉、鸡蛋和烤箱。"),),
    )
    expected_fragments = len(database_article.chunks) + len(cooking_article.chunks)
    query = "PostgreSQL 查询很慢。怎样利用数据库索引和执行计划排查?"
    collection = f"check:{uuid4().hex}"
    async with open_vector_store(settings, collection, transport=transport) as store:
        primary: BaseException | None = None
        try:
            _ = await store.replace(database_article)
            _ = await store.replace(cooking_article)
            _ = await store.replace(database_article)
            hits = await store.search(query, limit=20)
            _require_source(hits, database_article, expected_fragments)
            await store.delete(database_article.article_id)
            await store.delete(database_article.article_id)
            remaining = await store.search(query, limit=20)
            _require_source(remaining, cooking_article, 1)
        except (EmbeddingError, VectorStoreError, anyio.get_cancelled_exc_class()) as error:
            primary = error
            raise
        finally:
            cleanup_errors: list[tuple[int, VectorStoreError]] = []
            with anyio.CancelScope(shield=True):
                for article_id in (database_article.article_id, cooking_article.article_id):
                    try:
                        await store.delete(article_id)
                    except VectorStoreError as error:
                        cleanup_errors.append((article_id, error))
            if cleanup_errors:
                failure = primary if primary is not None else cleanup_errors[0][1]
                failed_ids = ",".join(str(article_id) for article_id, _ in cleanup_errors)
                failure.add_note(
                    f"Vector cleanup incomplete: collection={collection} article_ids={failed_ids}"
                )
                if primary is None:
                    raise failure
    return VectorCheckResult(fragments=expected_fragments, dimensions=VECTOR_DIMENSIONS)


def run(arguments: Sequence[str] = ()) -> int:
    """Preview without I/O; execute only with an explicit side-effect flag."""
    command = tuple(arguments)
    if command not in {(), ("--preview",), ("--execute",)}:
        _ = sys.stderr.write("Usage: python -m scyg_agent.pgvector_check [--preview|--execute]\n")
        return 2
    try:
        settings = load_settings()
    except (ConfigurationFileError, ValidationError):
        _ = sys.stderr.write("Vector configuration invalid\n")
        return 2
    if settings.embedding is None or settings.embedding.dimensions != VECTOR_DIMENSIONS:
        _ = sys.stderr.write("Vector check requires configured 1024-dimensional embeddings\n")
        return 2
    if command != ("--execute",):
        preview = "Vector preview: articles=2 fragments=3 embedding_requests<=5"
        _ = sys.stdout.write(f"{preview}; isolated collection, cleanup on exit\n")
        return 0
    try:
        result = anyio.run(verify_vector_store, settings)
    except (EmbeddingError, VectorStoreError) as error:
        _ = sys.stderr.write(f"Vector check failed: {error.kind.value}\n")
        if hasattr(error, "__notes__"):
            for note in error.__notes__:
                _ = sys.stderr.write(f"{note}\n")
        return 1
    ready = f"Vector ready: fragments={result.fragments} dimensions={result.dimensions}"
    _ = sys.stdout.write(f"{ready} replace=ok retrieve=ok delete=ok\n")
    return 0


def main() -> None:
    """Exit with the actual configuration or round-trip result."""
    raise SystemExit(run(sys.argv[1:]))


if __name__ == "__main__":
    main()
