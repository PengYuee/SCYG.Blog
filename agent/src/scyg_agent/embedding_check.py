"""Check configured embeddings without starting Agent services or databases."""

import sys
from collections.abc import Sequence
from typing import Final

import anyio
from pydantic import ValidationError

from scyg_agent.adapters.embedding import EmbeddingError, open_embeddings
from scyg_agent.config import ConfigurationFileError, EmbeddingSettings, load_settings

_PROBE_TEXTS: Final = (
    "通过索引和执行计划优化 PostgreSQL 数据库慢查询。",
    "文章搜索可以根据正文内容查找相关的技术知识。",
)


async def _probe(settings: EmbeddingSettings) -> int:
    async with open_embeddings(settings) as client:
        vectors = await client.embed(_PROBE_TEXTS)
    return len(vectors)


def run(arguments: Sequence[str] = ()) -> int:
    """Preview by default; require an explicit flag before a real Provider request."""
    command = tuple(arguments)
    if command not in {(), ("--preview",), ("--execute",)}:
        _ = sys.stderr.write("Usage: python -m scyg_agent.embedding_check [--preview|--execute]\n")
        return 2
    try:
        settings = load_settings()
    except (ConfigurationFileError, ValidationError):
        _ = sys.stderr.write("Embedding configuration invalid\n")
        return 2
    embedding = settings.embedding
    if embedding is None:
        _ = sys.stderr.write("Embedding configuration missing\n")
        return 2
    if command != ("--execute",):
        preview = f"Embedding preview: requests=1 texts={len(_PROBE_TEXTS)}"
        _ = sys.stdout.write(
            f"{preview} dimensions={embedding.dimensions}; use --execute to send\n"
        )
        return 0
    try:
        count = anyio.run(_probe, embedding)
    except EmbeddingError as error:
        status = f" (HTTP {error.status_code})" if error.status_code is not None else ""
        _ = sys.stderr.write(f"Embedding check failed: {error.kind.value}{status}\n")
        return 1
    _ = sys.stdout.write(f"Embedding ready: vectors={count} dimensions={embedding.dimensions}\n")
    return 0


def main() -> None:
    """Exit with the actual configuration or Provider check result."""
    raise SystemExit(run(sys.argv[1:]))


if __name__ == "__main__":
    main()
