"""Bounded, JSON-safe source versions carried across RAG checkpoints."""

from collections.abc import Mapping
from typing import cast

MAX_RAG_SOURCES = 1024
_MAX_ID = 2**63 - 1
_MAX_ID_DIGITS = len(str(_MAX_ID))


class RagSourceInvalidatedError(ValueError):
    """Reject evidence whose source identity or version is no longer valid."""


def decode_rag_source_versions(
    value: object, *, authorized_article_ids: set[int] | None = None
) -> dict[int, int]:
    """Decode a bounded canonical source map without coercing checkpoint values."""
    if not isinstance(value, Mapping):
        raise RagSourceInvalidatedError
    source_map = cast("Mapping[object, object]", value)
    if len(source_map) > MAX_RAG_SOURCES:
        raise RagSourceInvalidatedError
    versions: dict[int, int] = {}
    for key, version in source_map.items():
        if (
            not isinstance(key, str)
            or len(key) > _MAX_ID_DIGITS
            or not key.isascii()
            or not key.isdecimal()
            or key.startswith("0")
            or type(version) is not int
            or not 1 <= version <= _MAX_ID
        ):
            raise RagSourceInvalidatedError
        article_id = int(key)
        if article_id > _MAX_ID or (
            authorized_article_ids is not None and article_id not in authorized_article_ids
        ):
            raise RagSourceInvalidatedError
        versions[article_id] = version
    return versions


def merge_rag_source_versions(previous: dict[str, int], current: dict[str, int]) -> dict[str, int]:
    """Union checkpoint evidence only when repeated sources keep the same version."""
    merged = decode_rag_source_versions(previous)
    for article_id, version in decode_rag_source_versions(current).items():
        if article_id in merged and merged[article_id] != version:
            raise RagSourceInvalidatedError
        merged[article_id] = version
    if len(merged) > MAX_RAG_SOURCES:
        raise RagSourceInvalidatedError
    return {str(article_id): version for article_id, version in merged.items()}
