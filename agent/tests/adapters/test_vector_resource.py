"""Connection refusals must remain safe failures without a running database."""

import socket

import pytest
from pydantic import SecretStr, TypeAdapter

from scyg_agent import pgvector_check
from scyg_agent.adapters.vector_resource import open_vector_store
from scyg_agent.adapters.vector_store import VectorFailureKind, VectorStoreError
from tests.adapters.vector_support import vector_test_settings


@pytest.fixture
def anyio_backend() -> str:
    return "asyncio"


@pytest.mark.anyio
async def test_refused_connection_is_a_sanitized_storage_error(
    configured_environment: None,
) -> None:
    assert configured_environment is None
    with socket.socket() as reserved:
        reserved.bind(("127.0.0.1", 0))
        port = TypeAdapter(int).validate_python(reserved.getsockname()[1])
        settings = vector_test_settings(
            SecretStr(f"postgresql+asyncpg://scyg_agent:refusal-test@127.0.0.1:{port}/scyg_agent")
        )
        with pytest.raises(VectorStoreError) as caught:
            async with open_vector_store(settings):
                pytest.fail("a non-listening port accepted a database connection")
    assert caught.value.kind is VectorFailureKind.STORAGE
    assert "refusal-test" not in str(caught.value)


def test_cli_refused_connection_returns_one_without_traceback(
    configured_environment: None,
    monkeypatch: pytest.MonkeyPatch,
    capsys: pytest.CaptureFixture[str],
) -> None:
    assert configured_environment is None
    with socket.socket() as reserved:
        reserved.bind(("127.0.0.1", 0))
        port = TypeAdapter(int).validate_python(reserved.getsockname()[1])
        settings = vector_test_settings(
            SecretStr(f"postgresql+asyncpg://scyg_agent:refusal-test@127.0.0.1:{port}/scyg_agent")
        )
        monkeypatch.setattr(pgvector_check, "load_settings", lambda: settings)
        code = pgvector_check.run(["--execute"])
    captured = capsys.readouterr()
    assert code == 1
    assert VectorFailureKind.STORAGE.value in captured.err
    assert "Traceback" not in captured.err
    assert "refusal-test" not in captured.err
