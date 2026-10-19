"""Typed article fragments and source metadata at the vector-store boundary."""

from typing import Annotated, ClassVar, Self

from pydantic import BaseModel, ConfigDict, Field, FiniteFloat, model_validator

type ArticleIdentifier = Annotated[int, Field(ge=1, le=2**63 - 1)]
type CollectionName = Annotated[str, Field(min_length=1, max_length=100, pattern=r"^[\w:-]+$")]


class ArticleChunk(BaseModel):
    """One Markdown section fragment with its stable ordinal."""

    model_config: ClassVar[ConfigDict] = ConfigDict(frozen=True, extra="forbid")

    ordinal: Annotated[int, Field(ge=0)]
    text: Annotated[str, Field(min_length=1, pattern=r"\S")]
    section: str = ""


class VectorArticle(BaseModel):
    """Group a single source version before replacing its derived fragments."""

    model_config: ClassVar[ConfigDict] = ConfigDict(frozen=True, extra="forbid")

    article_id: ArticleIdentifier
    source_version: Annotated[int, Field(ge=1)]
    title: Annotated[str, Field(min_length=1)]
    chunks: Annotated[tuple[ArticleChunk, ...], Field(min_length=1)]
    digest: str = ""
    status: int = 0
    article_type_id: int = 0
    tag_ids: tuple[int, ...] = ()
    index_fingerprint: str = ""

    @model_validator(mode="after")
    def unique_ordinals(self) -> Self:
        """Reject conflicting node identities before any Provider or database write."""
        if len({chunk.ordinal for chunk in self.chunks}) != len(self.chunks):
            message = "chunk ordinals must be unique within an article"
            raise ValueError(message)
        return self


class VectorMetadata(BaseModel):
    """Decode only the source fields owned by this adapter."""

    model_config: ClassVar[ConfigDict] = ConfigDict(frozen=True, extra="ignore")

    collection: CollectionName
    article_id: ArticleIdentifier
    source_version: Annotated[int, Field(ge=1)]
    title: str
    ordinal: Annotated[int, Field(ge=0)]
    section: str
    status: int = 0
    article_type_id: int = 0
    tag_ids: tuple[int, ...] = ()
    index_fingerprint: str = ""


class VectorHit(VectorMetadata):
    """A retrieved fragment with a validated source identity and finite score."""

    text: str
    score: FiniteFloat
