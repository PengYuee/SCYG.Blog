# Used constructor and embedding surfaces from llama-index-embeddings-openai 0.7.0.
# The integration does not ship a py.typed marker; the core package does.

from typing import override

import httpx
from llama_index.core.base.embeddings.base import BaseEmbedding

class OpenAIEmbedding(BaseEmbedding):
    def __init__(
        self,
        *,
        model_name: str,
        api_base: str,
        api_key: str,
        timeout: float = ...,
        max_retries: int = ...,
        embed_batch_size: int = ...,
        reuse_client: bool = ...,
        embeddings_cache: None = ...,
        additional_kwargs: dict[str, str] | None = ...,
        async_http_client: httpx.AsyncClient | None = ...,
    ) -> None: ...
    @override
    def _get_query_embedding(self, query: str) -> list[float]: ...
    @override
    async def _aget_query_embedding(self, query: str) -> list[float]: ...
    @override
    def _get_text_embedding(self, text: str) -> list[float]: ...
