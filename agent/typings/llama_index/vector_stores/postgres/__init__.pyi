# Used public surfaces from llama-index-vector-stores-postgres 0.9.0.

from llama_index.core.schema import BaseNode
from llama_index.core.vector_stores.types import (
    MetadataFilters,
    VectorStoreQuery,
    VectorStoreQueryResult,
)
from sqlalchemy import URL, Engine
from sqlalchemy.ext.asyncio import AsyncEngine

class PGVectorStore:
    perform_setup: bool
    def __init__(
        self,
        *,
        connection_string: str | URL,
        async_connection_string: str | URL,
        engine: Engine,
        async_engine: AsyncEngine,
        table_name: str,
        schema_name: str,
        embed_dim: int,
        use_jsonb: bool = ...,
        perform_setup: bool = ...,
        initialization_fail_on_error: bool = ...,
    ) -> None: ...
    async def async_add(self, nodes: list[BaseNode]) -> list[str]: ...
    async def aquery(self, query: VectorStoreQuery) -> VectorStoreQueryResult: ...
    async def adelete_nodes(self, *, filters: MetadataFilters) -> None: ...
