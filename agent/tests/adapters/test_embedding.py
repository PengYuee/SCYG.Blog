"""Exercise the real LlamaIndex and OpenAI clients at the HTTP boundary."""

import json
from collections.abc import Sequence
from typing import override

import anyio
import httpx
import pytest
from pydantic import JsonValue, TypeAdapter

from scyg_agent.adapters.embedding import (
    EmbeddingError,
    EmbeddingFailureKind,
    open_embeddings,
)
from scyg_agent.config import EmbeddingSettings


@pytest.fixture
def anyio_backend() -> str:
    return "asyncio"


@pytest.fixture
def settings() -> EmbeddingSettings:
    return EmbeddingSettings.model_validate(
        {
            "model": "BAAI/bge-m3",
            "base_url": "https://embedding.example/v1",
            "api_key": "embedding-test-secret",
            "dimensions": 2,
            "timeout_seconds": 1,
        }
    )


def _response(vectors: Sequence[Sequence[float | str]]) -> httpx.Response:
    return httpx.Response(
        200,
        content=json.dumps(
            {
                "object": "list",
                "model": "BAAI/bge-m3",
                "data": [
                    {"object": "embedding", "index": index, "embedding": list(vector)}
                    for index, vector in enumerate(vectors)
                ],
                "usage": {"prompt_tokens": 2, "total_tokens": 2},
            }
        ),
        headers={"Content-Type": "application/json"},
    )


class RecordingTransport(httpx.MockTransport):
    """Record closure without replacing SDK request or response processing."""

    closed: bool = False

    @override
    async def aclose(self) -> None:
        self.closed = True
        await super().aclose()


@pytest.mark.anyio
async def test_custom_model_uses_float_embeddings_without_dimensions(
    settings: EmbeddingSettings,
) -> None:
    requests: list[httpx.Request] = []

    def handler(request: httpx.Request) -> httpx.Response:
        requests.append(request)
        return _response([[0.1, 0.2], [0.3, 0.4]])

    transport = RecordingTransport(handler)
    async with open_embeddings(settings, transport=transport) as client:
        vectors = await client.embed(["first", "second"])
    assert vectors == ((0.1, 0.2), (0.3, 0.4))
    assert transport.closed
    assert len(requests) == 1
    request = requests[0]
    assert request.method == "POST"
    assert str(request.url) == "https://embedding.example/v1/embeddings"
    assert request.headers["Authorization"] == "Bearer embedding-test-secret"
    payload = TypeAdapter(dict[str, JsonValue]).validate_json(request.content)
    assert payload == {
        "model": "BAAI/bge-m3",
        "input": ["first", "second"],
        "encoding_format": "float",
    }


@pytest.mark.anyio
@pytest.mark.parametrize(
    "vectors",
    [
        [[0.1]],
        [[0.1, 0.2], [0.3, 0.4]],
        [[float("nan"), 0.2]],
        [["not-a-number", 0.2]],
    ],
)
async def test_invalid_vectors_are_rejected(
    settings: EmbeddingSettings, vectors: list[list[float | str]]
) -> None:
    transport = httpx.MockTransport(lambda _: _response(vectors))
    async with open_embeddings(settings, transport=transport) as client:
        with pytest.raises(EmbeddingError) as caught:
            _ = await client.embed(["first"])
    assert caught.value.kind is EmbeddingFailureKind.RESPONSE


@pytest.mark.anyio
@pytest.mark.parametrize("envelope", [{"data": None}, {"data": [{"index": 0}]}, {"data": [None]}])
async def test_invalid_envelopes_are_sanitized(
    settings: EmbeddingSettings, envelope: dict[str, JsonValue]
) -> None:
    transport = RecordingTransport(lambda _: httpx.Response(200, json=envelope))
    async with open_embeddings(settings, transport=transport) as client:
        with pytest.raises(EmbeddingError) as caught:
            _ = await client.embed(["first"])
    assert caught.value.kind is EmbeddingFailureKind.RESPONSE
    assert caught.value.__suppress_context__
    assert transport.closed


@pytest.mark.anyio
@pytest.mark.parametrize("status_code", [401, 429, 503])
async def test_provider_errors_are_sanitized_and_not_retried(
    settings: EmbeddingSettings, status_code: int
) -> None:
    requests: list[httpx.Request] = []
    sentinel = "embedding-test-secret echoed input"

    def handler(request: httpx.Request) -> httpx.Response:
        requests.append(request)
        return httpx.Response(
            status_code, json={"error": {"message": sentinel, "type": "provider_error"}}
        )

    transport = RecordingTransport(handler)
    async with open_embeddings(settings, transport=transport) as client:
        with pytest.raises(EmbeddingError) as caught:
            _ = await client.embed(["private-input"])
    assert caught.value.kind is EmbeddingFailureKind.PROVIDER
    assert caught.value.status_code == status_code
    assert sentinel not in str(caught.value)
    assert "private-input" not in str(caught.value)
    assert caught.value.__suppress_context__
    assert len(requests) == 1
    assert transport.closed


@pytest.mark.anyio
async def test_http_timeout_is_sanitized(settings: EmbeddingSettings) -> None:
    def handler(request: httpx.Request) -> httpx.Response:
        message = "embedding-test-secret"
        raise httpx.ReadTimeout(message, request=request)

    async with open_embeddings(settings, transport=RecordingTransport(handler)) as client:
        with pytest.raises(EmbeddingError) as caught:
            _ = await client.embed(["first"])
    assert caught.value.kind is EmbeddingFailureKind.TIMEOUT
    assert "embedding-test-secret" not in str(caught.value)


@pytest.mark.anyio
async def test_total_deadline_cancels_a_request(settings: EmbeddingSettings) -> None:
    finished = anyio.Event()

    async def handler(_: httpx.Request) -> httpx.Response:
        try:
            await anyio.Event().wait()
        finally:
            finished.set()
        return _response([[0.1, 0.2]])

    transport = RecordingTransport(handler)
    async with open_embeddings(settings, transport=transport) as client:
        with pytest.raises(EmbeddingError) as caught:
            _ = await client.embed(["first"])
    assert caught.value.kind is EmbeddingFailureKind.TIMEOUT
    assert finished.is_set()
    assert transport.closed


@pytest.mark.anyio
async def test_caller_cancellation_is_not_a_provider_failure(settings: EmbeddingSettings) -> None:
    started = anyio.Event()
    finished = anyio.Event()

    async def handler(_: httpx.Request) -> httpx.Response:
        started.set()
        try:
            await anyio.Event().wait()
        finally:
            finished.set()
        return _response([[0.1, 0.2]])

    transport = RecordingTransport(handler)
    async with (
        open_embeddings(settings, transport=transport) as client,
        anyio.create_task_group() as group,
    ):
        _ = group.start_soon(client.embed, ["first"])
        with anyio.fail_after(5):
            await started.wait()
        group.cancel_scope.cancel()
    assert finished.is_set()
    assert transport.closed


@pytest.mark.anyio
@pytest.mark.parametrize("texts", [[], ["   "]])
async def test_empty_input_does_not_dispatch(settings: EmbeddingSettings, texts: list[str]) -> None:
    requests: list[httpx.Request] = []

    def handler(request: httpx.Request) -> httpx.Response:
        requests.append(request)
        return _response([[0.1, 0.2]])

    async with open_embeddings(settings, transport=RecordingTransport(handler)) as client:
        with pytest.raises(EmbeddingError) as caught:
            _ = await client.embed(texts)
    assert caught.value.kind is EmbeddingFailureKind.INPUT
    assert requests == []
