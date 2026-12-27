"""Owner-authorized cancellation under the caller's control transaction."""

from __future__ import annotations

from typing import TYPE_CHECKING, Final
from uuid import uuid4

from scyg_agent.domain.ports.event_store import AppendRequest
from scyg_agent.domain.runs import CommandId, EventId, RunId, RunStatus
from scyg_agent.domain.runs.events import RunCancelled, StatusChanged

from .control_transaction import ControlError, append_control_events, database_now, lock_owned_run

if TYPE_CHECKING:
    from sqlalchemy.ext.asyncio import AsyncSession

    from scyg_agent.domain.runs import ContentScope

_TERMINAL_RUN: Final = ("FAILED_PRECONDITION", "Run 已结束,不能取消")


async def cancel_in_session(
    session: AsyncSession, user_id: str, run_id: str, content_scope: ContentScope, channel: str
) -> bool:
    """Report whether this transaction actually changed the Run to cancelled."""
    run = await lock_owned_run(session, user_id, run_id, content_scope)
    if run.status in {"succeeded", "failed"}:
        raise ControlError(*_TERMINAL_RUN)
    if run.status == "cancelled":
        return False

    now = await database_now(session)
    previous = RunStatus(run.status)
    run.status = "cancelled"
    run.revision += 1
    run.updated_at = now
    run.terminal_at = now
    run.cancellation_requested_at = now
    run.pending_interaction_id = None
    run.lease_owner = None
    run.lease_token = None
    run.lease_expires_at = None
    run.next_attempt_at = None
    command_id = CommandId(f"cmd_{uuid4().hex}")
    identity = RunId(run_id)
    await append_control_events(
        session,
        AppendRequest(
            identity,
            (
                StatusChanged(
                    EventId(f"evt_{uuid4().hex}"),
                    command_id,
                    now,
                    identity,
                    run.revision,
                    previous,
                    RunStatus.CANCELLED,
                ),
                RunCancelled(
                    EventId(f"evt_{uuid4().hex}"), command_id, now, identity, run.revision
                ),
            ),
        ),
        channel,
    )
    return True
