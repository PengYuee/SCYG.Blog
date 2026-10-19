"""A dedicated Redis consumer group with bounded, cursor-based pending recovery."""

from collections.abc import Mapping
from dataclasses import dataclass
from typing import Final, Protocol, Self, cast

from pydantic import TypeAdapter
from redis.exceptions import ResponseError

from scyg_agent.adapters.redis import RedisSettings, RedisStreamClient
from scyg_agent.article_index_settings import ArticleIndexSettings
from scyg_agent.config import ApplicationSettings

type StreamEntry = tuple[str, Mapping[str, str]]
_ENTRIES = TypeAdapter(list[tuple[str, dict[str, str]]])
_READ = TypeAdapter(list[tuple[str, list[tuple[str, dict[str, str]]]]])
_RECLAIM_RESPONSE_MIN: Final = 2
_ACK_AND_DELETE: Final = """
redis.call('XACK', KEYS[1], ARGV[1], ARGV[2])
return redis.call('XDEL', KEYS[1], ARGV[2])
"""


class IndexRedisClient(Protocol):
    """Decoded Redis command surface, narrowed at the dynamic redis-py factory."""

    async def execute_command(self, *args: str | int) -> object:
        """Execute one Redis command."""
        ...

    async def aclose(self) -> None:
        """Release the owned pool."""
        ...


@dataclass(slots=True)
class ArticleIndexStream:
    """Alternate at most one reclaimed message and one new message per cycle."""

    client: IndexRedisClient
    settings: ArticleIndexSettings
    reclaim_cursor: str = "0-0"

    @classmethod
    def create(cls, settings: ApplicationSettings) -> Self:
        """Reuse the endpoint but own a connection with a suitable blocking timeout."""
        connection = RedisStreamClient.create(
            RedisSettings(
                settings.redis_url,
                connect_timeout_seconds=settings.redis_connect_timeout_seconds,
                read_timeout_seconds=max(
                    settings.redis_read_timeout_seconds,
                    settings.article_index.read_block_ms / 1000 + 1,
                ),
            )
        )
        client = cast("IndexRedisClient", cast("object", connection.client))
        return cls(client, settings.article_index)

    async def start(self) -> None:
        """Create the group from the beginning without discarding preexisting messages."""
        try:
            _ = await self.client.execute_command(
                "XGROUP", "CREATE", self.settings.stream, self.settings.group, "0", "MKSTREAM"
            )
        except ResponseError as error:
            if not str(error).startswith("BUSYGROUP"):
                raise

    async def reclaim(self) -> list[StreamEntry]:
        """Carry the scan cursor so a failed oldest item cannot monopolize recovery."""
        result = await self.client.execute_command(
            "XAUTOCLAIM",
            self.settings.stream,
            self.settings.group,
            self.settings.consumer,
            self.settings.reclaim_idle_seconds * 1000,
            self.reclaim_cursor,
            "COUNT",
            1,
        )
        parts = TypeAdapter(list[object]).validate_python(result, strict=True)
        if len(parts) < _RECLAIM_RESPONSE_MIN:
            message = "invalid reclaim response"
            raise ValueError(message)
        self.reclaim_cursor = TypeAdapter(str).validate_python(parts[0], strict=True)
        return list(_ENTRIES.validate_python(parts[1]))

    async def read(self) -> list[StreamEntry]:
        """Read only one new message, leaving pending recovery to XAUTOCLAIM."""
        result = await self.client.execute_command(
            "XREADGROUP",
            "GROUP",
            self.settings.group,
            self.settings.consumer,
            "COUNT",
            1,
            "BLOCK",
            self.settings.read_block_ms,
            "STREAMS",
            self.settings.stream,
            ">",
        )
        if result is None:
            return []
        return [entry for _, entries in _READ.validate_python(result) for entry in entries]

    async def ack(self, message_id: str) -> None:
        """Atomically XACK then delete the confirmed entry in this one-group stream."""
        _ = await self.client.execute_command(
            "EVAL", _ACK_AND_DELETE, 1, self.settings.stream, self.settings.group, message_id
        )

    async def close(self) -> None:
        """Release the dedicated Redis connection."""
        await self.client.aclose()
