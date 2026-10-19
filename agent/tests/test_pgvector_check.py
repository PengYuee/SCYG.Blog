"""The vector-check preview must never reach a database or Provider."""

import pytest

from scyg_agent import pgvector_check
from scyg_agent.config import EmbeddingSettings, load_settings


@pytest.mark.parametrize("arguments", [(), ("--preview",)])
def test_preview_uses_configuration_without_vector_io(
    configured_environment: None,
    monkeypatch: pytest.MonkeyPatch,
    capsys: pytest.CaptureFixture[str],
    arguments: tuple[str, ...],
) -> None:
    assert configured_environment is None
    configured = load_settings().model_copy(
        update={
            "embedding": EmbeddingSettings.model_validate(
                {
                    "model": "BAAI/bge-m3",
                    "base_url": "https://must-not-connect.invalid/v1",
                    "api_key": "preview-secret",
                    "dimensions": 1024,
                }
            )
        }
    )
    monkeypatch.setattr(pgvector_check, "load_settings", lambda: configured)
    code = pgvector_check.run(arguments)
    captured = capsys.readouterr()
    assert code == 0
    assert "articles=2 fragments=3" in captured.out
    assert "preview-secret" not in captured.out + captured.err


def test_vector_check_requires_embedding_configuration(configured_environment: None) -> None:
    assert configured_environment is None
    assert pgvector_check.run(["--execute"]) == 2


def test_vector_check_rejects_unknown_flags(configured_environment: None) -> None:
    assert configured_environment is None
    assert pgvector_check.run(["--unknown"]) == 2
