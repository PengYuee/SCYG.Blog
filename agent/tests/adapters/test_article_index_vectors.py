"""Embedding completion, metadata identities and exact filters without a database."""

from typing import TYPE_CHECKING, cast

import anyio
import httpx
import pytest
from llama_index.core.schema import BaseNode
from llama_index.core.vector_stores.types import FilterOperator, MetadataFilter, MetadataFilters

from scyg_agent.adapters.embedding import EmbeddingError, open_embeddings
from scyg_agent.adapters.vector_models import ArticleChunk, VectorArticle
from scyg_agent.adapters.vector_store import ArticleVectorStore
from scyg_agent.config import EmbeddingSettings
from tests.adapters.vector_support import EmbeddingInput

if TYPE_CHECKING:
    from llama_index.vector_stores.postgres import PGVectorStore


class Storage:
    def __init__(self, events: list[str]) -> None:
        self.events: list[str] = events
        self.nodes: list[BaseNode] = []
        self.filters: MetadataFilters | None = None

    async def adelete_nodes(self, *, filters: MetadataFilters) -> None:
        self.events.append("delete")
        self.filters = filters

    async def async_add(self, nodes: list[BaseNode]) -> list[str]:
        self.events.append("add")
        self.nodes = nodes
        return [node.node_id for node in nodes]


@pytest.mark.parametrize("fail_second_batch", [False, True])
def test_all_embeddings_precede_delete_and_nodes_have_full_source_metadata(
    *,
    fail_second_batch: bool,
) -> None:
    async def scenario() -> None:
        events: list[str] = []
        storage = Storage(events)

        def respond(request: httpx.Request) -> httpx.Response:
            texts = EmbeddingInput.model_validate_json(request.content).input
            events.append("embed")
            if fail_second_batch and len(events) == 2:
                return httpx.Response(503, json={"error": {"message": "unavailable"}})
            assert all("digest-context" in text for text in texts)
            return httpx.Response(
                200,
                json={
                    "model": "model",
                    "data": [
                        {"object": "embedding", "index": index, "embedding": [1.0, 0.0]}
                        for index in range(len(texts))
                    ],
                    "usage": {"prompt_tokens": 1, "total_tokens": 1},
                },
            )

        settings = EmbeddingSettings.model_validate(
            {
                "model": "model",
                "base_url": "https://provider.invalid/v1",
                "api_key": "secret",
                "dimensions": 2,
            }
        )
        async with open_embeddings(settings, transport=httpx.MockTransport(respond)) as embedding:
            vectors = ArticleVectorStore(
                "articles", embedding, cast("PGVectorStore", cast("object", storage))
            )
            article = VectorArticle(
                article_id=2**53 + 3,
                source_version=9,
                title="title",
                chunks=tuple(
                    ArticleChunk(ordinal=index, text=f"chunk {index}") for index in range(33)
                ),
                digest="digest-context",
                status=2,
                article_type_id=7,
                tag_ids=(8, 9),
                index_fingerprint="fp",
            )
            if fail_second_batch:
                with pytest.raises(EmbeddingError):
                    _ = await vectors.replace(article)
                assert "delete" not in events
                assert "add" not in events
            else:
                assert await vectors.replace(article) == 33
                assert events[-2:] == ["delete", "add"]
                assert events.count("embed") == 2
                node = storage.nodes[0]
                assert node.node_id == f"articles:{article.article_id}:9:fp:0"
                assert node.metadata["status"] == 2
                assert node.metadata["article_type_id"] == 7
                assert node.metadata["tag_ids"] == (8, 9)
                assert node.metadata["index_fingerprint"] == "fp"
                assert storage.filters is not None
                collection_filter, article_filter = storage.filters.filters
                assert isinstance(collection_filter, MetadataFilter)
                assert isinstance(article_filter, MetadataFilter)
                assert collection_filter.value == ["articles"]
                assert article_filter.value == [str(2**53 + 3)]
                assert collection_filter.operator == article_filter.operator == FilterOperator.IN

    anyio.run(scenario)
