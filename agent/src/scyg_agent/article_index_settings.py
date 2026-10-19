"""Configuration for the single, independently enabled article index consumer."""

from typing import Annotated, ClassVar, Self

from pydantic import Field, model_validator
from pydantic_settings import BaseSettings, SettingsConfigDict

from scyg_agent.adapters.vector_models import CollectionName


class ArticleIndexSettings(BaseSettings):
    """Enable on exactly one Agent instance; ordinary Run concurrency is unrelated."""

    model_config: ClassVar[SettingsConfigDict] = SettingsConfigDict(frozen=True, extra="forbid")

    enabled: bool = False
    stream: Annotated[str, Field(min_length=1)] = "scyg:article-index"
    group: Annotated[str, Field(min_length=1)] = "article-index"
    consumer: Annotated[str, Field(min_length=1)] = "indexer-1"
    collection: CollectionName = "articles"
    chunk_size: Annotated[int, Field(ge=1)] = 512
    chunk_overlap: Annotated[int, Field(ge=0)] = 64
    process_timeout_seconds: Annotated[int, Field(ge=1)] = 180
    reclaim_idle_seconds: Annotated[int, Field(ge=1)] = 240
    read_block_ms: Annotated[int, Field(ge=1, le=60_000)] = 1000

    @model_validator(mode="after")
    def validate_bounds(self) -> Self:
        """Never reclaim work inside its controlled processing deadline."""
        if self.reclaim_idle_seconds <= self.process_timeout_seconds:
            message = "reclaim_idle_seconds must exceed process_timeout_seconds"
            raise ValueError(message)
        if self.chunk_overlap >= self.chunk_size:
            message = "chunk_overlap must be less than chunk_size"
            raise ValueError(message)
        return self
