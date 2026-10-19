"""Real pgvector round trips with deterministic HTTP-boundary embeddings."""

from collections.abc import AsyncIterator, Awaitable, Callable
from math import isclose
from uuid import uuid4

import anyio
import httpx
import pytest

from scyg_agent.adapters.embedding import EmbeddingError
from scyg_agent.adapters.vector_models import ArticleChunk, VectorArticle
from scyg_agent.adapters.vector_resource import open_vector_store
from scyg_agent.adapters.vector_store import ArticleVectorStore
from scyg_agent.agents.execution import ExecutionLeaseLostError
from scyg_agent.config import ApplicationSettings
from tests.acceptance_settings import require_test_settings
from tests.adapters.vector_support import embedding_response, vector_test_settings

_DATABASE_ID = 2**53 + 3
_REDIS_ID = 2**53 + 4


@pytest.fixture
def anyio_backend() -> str:
    return "asyncio"


@pytest.fixture
def vector_settings(configured_environment: None) -> ApplicationSettings:
    assert configured_environment is None
    endpoint = require_test_settings()
    return vector_test_settings(endpoint.normal_database_url)


@pytest.fixture
def database_article() -> VectorArticle:
    return VectorArticle(
        article_id=_DATABASE_ID,
        source_version=7,
        title="database",
        chunks=(
            ArticleChunk(ordinal=0, section="indexes", text="database index"),
            ArticleChunk(ordinal=1, section="planning", text="query plan"),
        ),
    )


@pytest.fixture
async def vectors(
    vector_settings: ApplicationSettings, database_article: VectorArticle
) -> AsyncIterator[ArticleVectorStore]:
    collection = f"test:{uuid4().hex}"
    redis_article = VectorArticle(
        article_id=_REDIS_ID,
        source_version=2,
        title="redis",
        chunks=(ArticleChunk(ordinal=0, section="streams", text="redis queue"),),
    )
    async with open_vector_store(
        vector_settings, collection, transport=httpx.MockTransport(embedding_response)
    ) as store:
        try:
            _ = await store.replace(database_article)
            _ = await store.replace(redis_article)
            yield store
        finally:
            with anyio.CancelScope(shield=True):
                await store.delete(database_article.article_id)
                await store.delete(redis_article.article_id)


@pytest.mark.anyio
async def test_retrieval_preserves_source_metadata(
    vectors: ArticleVectorStore, database_article: VectorArticle
) -> None:
    hit = (await vectors.search("database", limit=1))[0]
    assert not vectors.store.perform_setup
    assert hit.article_id == database_article.article_id
    assert hit.source_version == database_article.source_version
    assert hit.ordinal == 0
    assert hit.section == database_article.chunks[0].section
    assert hit.text == database_article.chunks[0].text
    assert isclose(hit.score, 1.0)


@pytest.mark.anyio
async def test_repeated_replace_does_not_duplicate_fragments(
    vectors: ArticleVectorStore, database_article: VectorArticle
) -> None:
    _ = await vectors.replace(database_article)
    _ = await vectors.replace(database_article)
    hits = await vectors.search("database", limit=20)
    assert len(hits) == 3
    assert len({(hit.article_id, hit.ordinal) for hit in hits}) == 3


@pytest.mark.anyio
async def test_delete_is_idempotent_and_preserves_adjacent_large_id(
    vectors: ArticleVectorStore,
) -> None:
    await vectors.delete(_DATABASE_ID)
    await vectors.delete(_DATABASE_ID)
    hits = await vectors.search("database", limit=20)
    assert [hit.article_id for hit in hits] == [_REDIS_ID]


@pytest.mark.anyio
async def test_collection_filters_isolate_replacement_and_cleanup(
    vector_settings: ApplicationSettings,
    vectors: ArticleVectorStore,
    database_article: VectorArticle,
) -> None:
    async with open_vector_store(
        vector_settings,
        f"other:{uuid4().hex}",
        transport=httpx.MockTransport(embedding_response),
    ) as other:
        try:
            _ = await other.replace(database_article)
            await other.delete(database_article.article_id)
            assert len(await vectors.search("database", limit=20)) == 3
        finally:
            await other.delete(database_article.article_id)


@pytest.mark.anyio
async def test_provider_failure_keeps_the_previous_source_version(
    vectors: ArticleVectorStore, database_article: VectorArticle
) -> None:
    updated = database_article.model_copy(
        update={"source_version": 8, "chunks": (ArticleChunk(ordinal=0, text="reject"),)}
    )
    with pytest.raises(EmbeddingError):
        _ = await vectors.replace(updated)
    hits = await vectors.search("database", limit=20)
    assert [hit.source_version for hit in hits if hit.article_id == _DATABASE_ID] == [7, 7]


@pytest.mark.anyio
async def test_public_recall_filters_status_and_current_fingerprint_with_exact_large_id(
    vectors: ArticleVectorStore, database_article: VectorArticle
) -> None:
    # Given a current published source next to a nonpublished adjacent large ID.
    current = database_article.model_copy(update={"status": 2, "index_fingerprint": "current"})
    _ = await vectors.replace(current)
    # When recall applies trusted public and index constraints in PostgreSQL.
    hits = await vectors.search(
        "database", limit=20, published_only=True, index_fingerprint="current"
    )
    # Then the SDK's exact text IN predicates preserve source identity and scope.
    assert len(hits) == 2
    assert {hit.article_id for hit in hits} == {_DATABASE_ID}
    assert {hit.status for hit in hits} == {2}
    assert not await vectors.search(
        "database", limit=20, published_only=True, index_fingerprint="old"
    )


class CancelAfterEmbedding:
    """Reject the second dependency admission without starting its query."""

    def __init__(self) -> None:
        self.calls: int = 0

    async def dispatch[T](self, start: Callable[[], Awaitable[T]]) -> T:
        self.calls += 1
        if self.calls > 1:
            raise ExecutionLeaseLostError
        return await start()


@pytest.mark.anyio
async def test_lost_lease_between_embedding_and_vector_query_propagates(
    vectors: ArticleVectorStore,
) -> None:
    # Given successful embedding followed by a rejected query admission.
    guard = CancelAfterEmbedding()
    # When semantic retrieval reaches the second dependency.
    with pytest.raises(ExecutionLeaseLostError):
        _ = await vectors.search("database", dispatch=guard)
    # Then cancellation is not converted to no_matches or storage success.
    assert guard.calls == 2
