"""Shared persistence boundaries for owner-authorized Run control."""

from __future__ import annotations

from dataclasses import dataclass
from math import isfinite
from typing import TYPE_CHECKING, Final, cast

from sqlalchemy import DateTime, func, select

from scyg_agent.adapters.database.event_append import append_events_locked
from scyg_agent.adapters.database.run_records import RunRecord
from scyg_agent.domain.ports.event_store import Appended

if TYPE_CHECKING:
    from datetime import datetime

    from sqlalchemy.ext.asyncio import AsyncSession

    from scyg_agent.domain.ports.event_store import AppendRequest
    from scyg_agent.domain.runs import ContentScope

RUN_NOT_FOUND: Final = ("NOT_FOUND", "未找到 Run")
_EVENT_CONFLICT: Final = ("INTERNAL", "任务事件写入冲突")
_SURROGATE_MIN: Final = 0xD800
_SURROGATE_MAX: Final = 0xDFFF


@dataclass(slots=True)
class ControlError(Exception):
    """Expose a sanitized application failure to the transport boundary."""

    code: str
    message: str
    retry_after_seconds: int | None = None


async def lock_owned_run(
    session: AsyncSession, user_id: str, run_id: str, content_scope: ContentScope
) -> RunRecord:
    """Lock the Run only if both owner and content scope match."""
    run = (
        await session.execute(
            select(RunRecord)
            .where(
                RunRecord.run_id == run_id,
                RunRecord.owner_user_id == user_id,
                RunRecord.content_scope == content_scope.value,
            )
            .with_for_update()
        )
    ).scalar_one_or_none()
    if run is None:
        raise ControlError(*RUN_NOT_FOUND)
    return run


async def database_now(session: AsyncSession) -> datetime:
    """Read the database wall clock in the current transaction."""
    return (
        await session.execute(select(func.clock_timestamp(type_=DateTime(timezone=True))))
    ).scalar_one()


async def append_control_events(
    session: AsyncSession, request: AppendRequest, channel: str
) -> None:
    """事件未写入时中止当前事务, 避免提交状态和成功键."""
    result = await append_events_locked(session, request, channel)
    if not isinstance(result, Appended):
        raise ControlError(*_EVENT_CONFLICT)


def validate_json_storage(value: object) -> None:
    """Reject only JSON values PostgreSQL JSONB/UTF-8 cannot represent."""
    if isinstance(value, str):
        if "\x00" in value or any(
            _SURROGATE_MIN <= ord(character) <= _SURROGATE_MAX for character in value
        ):
            raise ValueError
    elif isinstance(value, float):
        if not isfinite(value):
            raise ValueError
    elif isinstance(value, dict):
        for key, item in cast("dict[str, object]", value).items():
            validate_json_storage(key)
            validate_json_storage(item)
    elif isinstance(value, list):
        for item in cast("list[object]", value):
            validate_json_storage(item)
