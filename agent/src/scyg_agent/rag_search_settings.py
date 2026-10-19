"""Server-owned retrieval bounds; model arguments cannot override these limits."""

from typing import Annotated, ClassVar

from pydantic import BaseModel, ConfigDict, Field


class RagSearchSettings(BaseModel):
    """Bound one semantic search without creating another attempt budget."""

    model_config: ClassVar[ConfigDict] = ConfigDict(frozen=True, extra="forbid")

    recall_chunks: Annotated[int, Field(ge=1, le=20)] = 12
    max_candidates: Annotated[int, Field(ge=1, le=20)] = 12
    max_results: Annotated[int, Field(ge=1, le=20)] = 5
    snippets_per_article: Annotated[int, Field(ge=1, le=2)] = 2
    snippet_max_chars: Annotated[int, Field(ge=1, le=800)] = 800
    result_max_chars: Annotated[int, Field(ge=256, le=24_000)] = 12_000
    timeout_seconds: Annotated[int, Field(ge=1, le=180)] = 30
