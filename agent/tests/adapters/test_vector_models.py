"""Validate fragment identities before any vector side effect."""

import pytest
from pydantic import ValidationError

from scyg_agent.adapters.vector_models import ArticleChunk, VectorArticle


def test_article_rejects_duplicate_node_ordinals() -> None:
    with pytest.raises(ValidationError):
        _ = VectorArticle(
            article_id=1,
            source_version=1,
            title="database",
            chunks=(
                ArticleChunk(ordinal=0, text="first"),
                ArticleChunk(ordinal=0, text="second"),
            ),
        )


@pytest.mark.parametrize("article_id", [0, 2**63])
def test_article_rejects_ids_outside_blog_numeric_contract(article_id: int) -> None:
    with pytest.raises(ValidationError):
        _ = VectorArticle(
            article_id=article_id,
            source_version=1,
            title="database",
            chunks=(ArticleChunk(ordinal=0, text="first"),),
        )


def test_chunk_rejects_blank_embedding_input() -> None:
    with pytest.raises(ValidationError):
        _ = ArticleChunk(ordinal=0, text="   ")
