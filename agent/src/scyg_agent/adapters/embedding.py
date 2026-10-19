"""Bounded LlamaIndex embeddings over an explicitly owned async HTTP client."""

from collections.abc import AsyncIterator, Sequence
from contextlib import asynccontextmanager
from dataclasses import dataclass, field
from enum import StrEnum
from typing import Final

import anyio
import httpx
from llama_index.embeddings.openai import OpenAIEmbedding
from openai import (
    APIConnectionError,
    APIResponseValidationError,
    APIStatusError,
    APITimeoutError,
)
from pydantic import FiniteFloat, TypeAdapter, ValidationError

from scyg_agent.config import EmbeddingSettings

_VECTOR_RESPONSE: Final = TypeAdapter(list[list[FiniteFloat]])


class EmbeddingFailureKind(StrEnum):
    """Stable failures without Provider bodies, credentials or input text."""

    INPUT = "invalid_input"
    TIMEOUT = "timeout"
    PROVIDER = "provider_error"
    RESPONSE = "invalid_response"


class EmbeddingError(Exception):
    """Carry only a safe failure category and optional HTTP status."""

    kind: EmbeddingFailureKind
    status_code: int | None

    def __init__(self, kind: EmbeddingFailureKind, status_code: int | None = None) -> None:
        """Discard raw SDK exceptions at the Provider boundary."""
        self.kind = kind
        self.status_code = status_code
        super().__init__(kind.value)


@dataclass(frozen=True, slots=True)
class EmbeddingClient:
    """Embed text with one total deadline and validate the Provider response."""

    settings: EmbeddingSettings = field(repr=False)
    model: OpenAIEmbedding = field(repr=False)

    async def embed(self, texts: Sequence[str]) -> tuple[tuple[float, ...], ...]:
        """Return finite vectors matching the configured dimensions and input count."""
        if not texts or any(not text.strip() for text in texts):
            raise EmbeddingError(EmbeddingFailureKind.INPUT)
        try:
            with anyio.fail_after(self.settings.timeout_seconds):
                vectors = await self.model.aget_text_embedding_batch(list(texts))
        except (TimeoutError, APITimeoutError):
            raise EmbeddingError(EmbeddingFailureKind.TIMEOUT) from None
        except (APIResponseValidationError, ValidationError, TypeError, AttributeError):
            raise EmbeddingError(EmbeddingFailureKind.RESPONSE) from None
        except APIConnectionError:
            raise EmbeddingError(EmbeddingFailureKind.PROVIDER) from None
        except APIStatusError as error:
            raise EmbeddingError(EmbeddingFailureKind.PROVIDER, error.status_code) from None
        try:
            parsed = _VECTOR_RESPONSE.validate_python(vectors, strict=True)
        except ValidationError:
            raise EmbeddingError(EmbeddingFailureKind.RESPONSE) from None
        if len(parsed) != len(texts) or any(
            len(vector) != self.settings.dimensions for vector in parsed
        ):
            raise EmbeddingError(EmbeddingFailureKind.RESPONSE)
        return tuple(tuple(vector) for vector in parsed)


@asynccontextmanager
async def open_embeddings(
    settings: EmbeddingSettings, *, transport: httpx.AsyncBaseTransport | None = None
) -> AsyncIterator[EmbeddingClient]:
    """Own the transport; never create a default Provider or a synchronous client."""
    async with httpx.AsyncClient(
        timeout=float(settings.timeout_seconds),
        limits=httpx.Limits(max_connections=2, max_keepalive_connections=2),
        transport=transport,
    ) as http_client:
        model = OpenAIEmbedding(
            model_name=settings.model,
            api_base=str(settings.base_url),
            api_key=settings.api_key.get_secret_value(),
            timeout=float(settings.timeout_seconds),
            max_retries=0,
            embed_batch_size=32,
            reuse_client=True,
            embeddings_cache=None,
            additional_kwargs={"encoding_format": "float"},
            async_http_client=http_client,
        )
        yield EmbeddingClient(settings, model)
