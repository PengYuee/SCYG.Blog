"""Separate trusted-internal indexing RPC client, never a model tool."""

from typing import Annotated, ClassVar, Protocol, Self, final

from grpc import aio
from pydantic import BaseModel, ConfigDict, Field, model_validator

from scyg_agent.adapters.vector_models import ArticleIdentifier
from scyg_agent.generated.proto.scyg.blog.v1 import article_index_source_service_pb2 as pb
from scyg_agent.generated.proto.scyg.blog.v1 import article_index_source_service_pb2_grpc as rpc


class ArticleIndexSource(BaseModel):
    """Validated current snapshot; absence is an error, not a tombstone."""

    model_config: ClassVar[ConfigDict] = ConfigDict(frozen=True, extra="forbid")

    article_id: ArticleIdentifier
    version: Annotated[int, Field(ge=1, le=2**64 - 1)]
    indexed_version: Annotated[int, Field(ge=0)]
    is_deleted: bool
    title: str = ""
    digest: str = ""
    content: str = ""
    status: int = 0
    article_type_id: int = 0
    tag_ids: tuple[int, ...] = ()

    @model_validator(mode="after")
    def validate_snapshot(self) -> Self:
        """Reject malformed progress and content before touching vectors."""
        if self.indexed_version > self.version or (not self.is_deleted and not self.title.strip()):
            message = "invalid article index snapshot"
            raise ValueError(message)
        return self


class ArticleIndexSourceClient(Protocol):
    """Only the two indexing operations are available to the consumer."""

    async def fetch(self, article_id: int) -> ArticleIndexSource:
        """Read the current version, including explicit deletion."""
        ...

    async def confirm(self, article_id: int, version: int) -> None:
        """Confirm the actual successfully processed snapshot version."""
        ...


class ArticleIndexSourceError(Exception):
    """Safe internal RPC failure without raw transport details."""


@final
class ArticleIndexGrpcClient:
    """Own a separate channel and generated ArticleIndexSourceService stub."""

    def __init__(self, target: str, deadline_seconds: int) -> None:
        """Create the channel without sending a request."""
        self._channel = aio.insecure_channel(
            target, options=(("grpc.max_receive_message_length", -1),)
        )
        self._stub = rpc.ArticleIndexSourceServiceStub(self._channel)
        self._deadline = deadline_seconds

    async def close(self) -> None:
        """Release the owned channel."""
        await self._channel.close()

    async def fetch(self, article_id: int) -> ArticleIndexSource:
        """NOT_FOUND propagates as failure and never requests vector deletion."""
        try:
            response = await self._stub.GetArticleIndexSource(
                pb.GetArticleIndexSourceRequest(article_id=article_id), timeout=self._deadline
            )
        except aio.AioRpcError:
            message = "source_unavailable"
            raise ArticleIndexSourceError(message) from None
        if not response.HasField("source") or response.source.article_id != article_id:
            message = "invalid_source"
            raise ArticleIndexSourceError(message)
        source = response.source
        return ArticleIndexSource(
            article_id=source.article_id,
            version=source.version,
            indexed_version=source.indexed_version,
            is_deleted=source.is_deleted,
            title=source.title,
            digest=source.digest,
            content=source.content,
            status=source.status,
            article_type_id=source.article_type_id,
            tag_ids=tuple(source.tag_ids),
        )

    async def confirm(self, article_id: int, version: int) -> None:
        """Require a successful response whose progress covers our actual version."""
        try:
            response = await self._stub.ConfirmArticleIndexed(
                pb.ConfirmArticleIndexedRequest(article_id=article_id, version=version),
                timeout=self._deadline,
            )
        except aio.AioRpcError:
            message = "confirm_unavailable"
            raise ArticleIndexSourceError(message) from None
        if (
            response.article_id != article_id
            or not version <= response.indexed_version <= response.version
        ):
            message = "invalid_confirmation"
            raise ArticleIndexSourceError(message)
