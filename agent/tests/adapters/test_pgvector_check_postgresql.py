"""A cleanup error must not skip the other sample or replace the primary error."""

import httpx
import pytest

from scyg_agent.adapters.vector_models import VectorHit
from scyg_agent.adapters.vector_resource import open_vector_store
from scyg_agent.adapters.vector_store import (
    ArticleVectorStore,
    VectorFailureKind,
    VectorStoreError,
)
from scyg_agent.pgvector_check import verify_vector_store
from tests.acceptance_settings import require_test_settings
from tests.adapters.vector_support import embedding_response, vector_test_settings


@pytest.fixture
def anyio_backend() -> str:
    return "asyncio"


@pytest.mark.anyio
@pytest.mark.parametrize("primary_fails", [False, True])
async def test_cleanup_attempts_both_articles_and_preserves_primary_failure(
    configured_environment: None, monkeypatch: pytest.MonkeyPatch, *, primary_fails: bool
) -> None:
    assert configured_environment is None
    settings = vector_test_settings(require_test_settings().normal_database_url)
    calls: list[tuple[str, int]] = []
    original_delete = ArticleVectorStore.delete
    original_search = ArticleVectorStore.search
    first_cleanup = 1 if primary_fails else 3

    async def flaky_delete(store: ArticleVectorStore, article_id: int) -> None:
        calls.append((store.collection, article_id))
        if len(calls) == first_cleanup:
            raise VectorStoreError(VectorFailureKind.STORAGE)
        await original_delete(store, article_id)

    async def failing_search(
        store: ArticleVectorStore, query: str, limit: int = 5
    ) -> tuple[VectorHit, ...]:
        if primary_fails:
            raise VectorStoreError(VectorFailureKind.RESPONSE)
        return await original_search(store, query, limit)

    try:
        with monkeypatch.context() as fault:
            fault.setattr(ArticleVectorStore, "delete", flaky_delete)
            fault.setattr(ArticleVectorStore, "search", failing_search)
            with pytest.raises(VectorStoreError) as caught:
                _ = await verify_vector_store(
                    settings, transport=httpx.MockTransport(embedding_response)
                )
        expected = [1, 2] if primary_fails else [1, 1, 1, 2]
        assert [article_id for _, article_id in calls] == expected
        expected_kind = VectorFailureKind.RESPONSE if primary_fails else VectorFailureKind.STORAGE
        assert caught.value.kind is expected_kind
        assert caught.value.__notes__
    finally:
        if calls:
            async with open_vector_store(
                settings, calls[0][0], transport=httpx.MockTransport(embedding_response)
            ) as store:
                await store.delete(1)
                await store.delete(2)
