"""Deterministic HTTP-boundary fixtures shared by real vector-store checks."""

import httpx
from pydantic import BaseModel, SecretStr

from scyg_agent.config import ApplicationSettings, EmbeddingSettings, load_settings


class EmbeddingInput(BaseModel):
    input: list[str]


def embedding_response(request: httpx.Request) -> httpx.Response:
    inputs = EmbeddingInput.model_validate_json(request.content).input
    if any("reject" in value for value in inputs):
        return httpx.Response(503, json={"error": {"message": "test-provider-failure"}})
    vectors: list[list[float]] = []
    for value in inputs:
        if "planning" in value:
            prefix = [0.8, 0.2]
        elif any(token in value for token in ("database", "数据库", "PostgreSQL", "EXPLAIN")):
            prefix = [1.0, 0.0]
        else:
            prefix = [0.0, 1.0]
        vectors.append(prefix + [0.0] * 1022)
    return httpx.Response(
        200,
        json={
            "model": "BAAI/bge-m3",
            "data": [
                {"object": "embedding", "index": index, "embedding": vector}
                for index, vector in enumerate(vectors)
            ],
            "usage": {"prompt_tokens": len(inputs), "total_tokens": len(inputs)},
        },
    )


def vector_test_settings(database_url: SecretStr) -> ApplicationSettings:
    return load_settings().model_copy(
        update={
            "database_url": database_url,
            "embedding": EmbeddingSettings.model_validate(
                {
                    "model": "BAAI/bge-m3",
                    "base_url": "https://embedding.example/v1",
                    "api_key": "vector-test-secret",
                    "dimensions": 1024,
                }
            ),
        }
    )
