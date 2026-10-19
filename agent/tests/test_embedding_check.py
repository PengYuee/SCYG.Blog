"""Check CLI exit codes and redaction through the actual embedding adapter."""

from collections.abc import AsyncIterator
from contextlib import asynccontextmanager

import httpx
import pytest

from scyg_agent import embedding_check
from scyg_agent.adapters.embedding import EmbeddingClient, open_embeddings
from scyg_agent.config import EmbeddingSettings


def _configure_embedding(monkeypatch: pytest.MonkeyPatch) -> None:
    for name, value in {
        "MODEL": "BAAI/bge-m3",
        "BASE_URL": "https://embedding.example/v1",
        "API_KEY": "embedding-cli-secret",
        "DIMENSIONS": "2",
    }.items():
        monkeypatch.setenv(f"SCYG_AGENT_EMBEDDING__{name}", value)


def test_embedding_check_requires_explicit_configuration(
    configured_environment: None, capsys: pytest.CaptureFixture[str]
) -> None:
    assert configured_environment is None
    code = embedding_check.run()
    assert code == 2
    assert capsys.readouterr().out == ""


def test_embedding_check_rejects_invalid_configuration_without_values(
    configured_environment: None,
    monkeypatch: pytest.MonkeyPatch,
    capsys: pytest.CaptureFixture[str],
) -> None:
    assert configured_environment is None
    _configure_embedding(monkeypatch)
    monkeypatch.setenv("SCYG_AGENT_EMBEDDING__BASE_URL", "embedding-cli-secret")
    code = embedding_check.run()
    captured = capsys.readouterr()
    assert code == 2
    assert "embedding-cli-secret" not in captured.err
    assert captured.out == ""


def test_embedding_check_normalizes_malformed_environment(
    configured_environment: None,
    monkeypatch: pytest.MonkeyPatch,
    capsys: pytest.CaptureFixture[str],
) -> None:
    assert configured_environment is None
    _configure_embedding(monkeypatch)
    monkeypatch.setenv("SCYG_AGENT_MODELS", "{embedding-cli-secret")
    code = embedding_check.run(["--preview"])
    captured = capsys.readouterr()
    assert code == 2
    assert "embedding-cli-secret" not in captured.err
    assert "Traceback" not in captured.err


def test_embedding_check_normalizes_malformed_provider_response(
    configured_environment: None,
    monkeypatch: pytest.MonkeyPatch,
    capsys: pytest.CaptureFixture[str],
) -> None:
    assert configured_environment is None
    _configure_embedding(monkeypatch)

    @asynccontextmanager
    async def with_transport(settings: EmbeddingSettings) -> AsyncIterator[EmbeddingClient]:
        transport = httpx.MockTransport(
            lambda _: httpx.Response(200, json={"data": None, "debug": "embedding-cli-secret"})
        )
        async with open_embeddings(settings, transport=transport) as client:
            yield client

    monkeypatch.setattr(embedding_check, "open_embeddings", with_transport)
    code = embedding_check.run(["--execute"])
    captured = capsys.readouterr()
    assert code == 1
    assert "embedding-cli-secret" not in captured.err
    assert "Traceback" not in captured.err


@pytest.mark.parametrize(
    "case",
    [
        (("--execute",), 200, 0, 1),
        (("--execute",), 401, 1, 1),
        (("--preview",), 200, 0, 0),
        ((), 200, 0, 0),
        (("--unknown",), 200, 2, 0),
    ],
)
def test_embedding_check_reports_real_adapter_outcomes(
    configured_environment: None,
    monkeypatch: pytest.MonkeyPatch,
    capsys: pytest.CaptureFixture[str],
    case: tuple[tuple[str, ...], int, int, int],
) -> None:
    assert configured_environment is None
    arguments, status_code, expected_code, expected_requests = case
    _configure_embedding(monkeypatch)
    response = httpx.Response(
        status_code,
        json={
            "data": [
                {"object": "embedding", "index": 0, "embedding": [0.1, 0.2]},
                {"object": "embedding", "index": 1, "embedding": [0.3, 0.4]},
            ],
            "model": "BAAI/bge-m3",
            "usage": {"prompt_tokens": 2, "total_tokens": 2},
            "error": {"message": "embedding-cli-secret"},
        },
    )

    requests: list[httpx.Request] = []

    def handler(request: httpx.Request) -> httpx.Response:
        requests.append(request)
        return response

    @asynccontextmanager
    async def with_transport(settings: EmbeddingSettings) -> AsyncIterator[EmbeddingClient]:
        async with open_embeddings(settings, transport=httpx.MockTransport(handler)) as client:
            yield client

    monkeypatch.setattr(embedding_check, "open_embeddings", with_transport)
    code = embedding_check.run(arguments)
    captured = capsys.readouterr()
    assert code == expected_code
    assert len(requests) == expected_requests
    assert "embedding-cli-secret" not in captured.out + captured.err
    if expected_requests == 1 and status_code == 200:
        assert "vectors=2 dimensions=2" in captured.out
        assert captured.err == ""
    elif expected_requests == 1:
        assert "HTTP 401" in captured.err
        assert captured.out == ""
