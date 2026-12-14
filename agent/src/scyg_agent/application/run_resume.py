"""Resolve one pending interaction under the caller's control transaction."""

from __future__ import annotations

import json
from dataclasses import dataclass
from hashlib import sha256
from typing import TYPE_CHECKING, Final, cast
from uuid import uuid4

from pydantic import ValidationError
from sqlalchemy import select

from scyg_agent.adapters.database.run_records import InteractionRecord
from scyg_agent.agents.contracts import (
    INTERACTION_REQUEST_ADAPTER,
    validate_interaction_response,
)
from scyg_agent.domain.ports.event_store import AppendRequest
from scyg_agent.domain.runs import CommandId, ContentScope, EventId, InteractionId, RunId
from scyg_agent.domain.runs.events import InputResolved

from .control_transaction import (
    RUN_NOT_FOUND,
    ControlError,
    append_control_events,
    database_now,
    lock_owned_run,
    validate_json_storage,
)

if TYPE_CHECKING:
    from sqlalchemy.ext.asyncio import AsyncSession

_INVALID_RUN_STATE: Final = ("FAILED_PRECONDITION", "Run 当前状态不允许此操作")
_RESOLVED_INTERACTION: Final = ("FAILED_PRECONDITION", "交互已处理或不再等待响应")
_INVALID_DECISION: Final = ("INVALID_ARGUMENT", "交互决策无效")
_INVALID_PAYLOAD: Final = ("INVALID_ARGUMENT", "交互响应 payload 无效")
_MISSING_PAYLOAD: Final = ("INVALID_ARGUMENT", "交互响应缺少 payload")
_INVALID_PERSISTED_INTERACTION: Final = ("INTERNAL", "Run 交互状态异常")


@dataclass(frozen=True, slots=True)
class ResumeCommand:
    """Carry one validated response while preserving optional JSON presence."""

    run_id: str
    interaction_id: str
    decision: str
    payload: bytes | None


async def resume_in_session(
    session: AsyncSession,
    user_id: str,
    command: ResumeCommand,
    content_scope: ContentScope,
    channel: str,
) -> None:
    """Resolve the current interaction and requeue the Run without committing."""
    if content_scope is not ContentScope.AUTHOR:
        raise ControlError(*RUN_NOT_FOUND)

    run_id, interaction_id = command.run_id, command.interaction_id
    run = await lock_owned_run(session, user_id, run_id, content_scope)
    if run.status != "waiting_input" or run.pending_interaction_id != interaction_id:
        raise ControlError(*_INVALID_RUN_STATE)
    interaction = (
        await session.execute(
            select(InteractionRecord)
            .where(
                InteractionRecord.run_id == run_id,
                InteractionRecord.interaction_id == interaction_id,
            )
            .with_for_update()
        )
    ).scalar_one_or_none()
    if interaction is None or interaction.status != "pending":
        raise ControlError(*_RESOLVED_INTERACTION)

    parsed, digest = _response(interaction, command)
    now = await database_now(session)
    interaction.status = "resolved"
    interaction.resolved_at = now
    interaction.response_digest = digest
    interaction.resolution_semantic_digest = digest
    interaction.decision = command.decision
    interaction.response_payload = parsed
    interaction.payload_present = command.payload is not None
    interaction.result_reference = (
        "approval:rejected" if command.decision == "reject" else "approval:accepted"
    )
    run.status = "pending_resume"
    run.pending_interaction_id = None
    run.updated_at = now
    run.revision += 1
    run.next_attempt_at = now
    identity = RunId(run_id)
    command_id = CommandId(f"cmd_{uuid4().hex}")
    event = InputResolved(
        EventId(f"evt_{uuid4().hex}"),
        command_id,
        now,
        identity,
        run.revision,
        InteractionId(interaction_id),
    )
    await append_control_events(session, AppendRequest(identity, (event,)), channel)


def normalize_interaction_kind(kind: str) -> str:
    """Reject persisted interaction kinds outside the public contract."""
    if kind in {"confirmation", "selection", "text_input"}:
        return kind
    raise ControlError(*_INVALID_PERSISTED_INTERACTION)


def _response(interaction: InteractionRecord, command: ResumeCommand) -> tuple[object, str]:
    kind = normalize_interaction_kind(interaction.kind)
    allowed = {
        "confirmation": {"approve", "reject"},
        "selection": {"select"},
        "text_input": {"submit"},
    }[kind]
    decision, payload = command.decision, command.payload
    if decision not in allowed:
        raise ControlError(*_INVALID_DECISION)
    try:
        parsed = cast("object", json.loads(payload)) if payload is not None else None
        validate_json_storage(parsed)
    except (ValueError, UnicodeError, RecursionError):
        raise ControlError(*_INVALID_PAYLOAD) from None
    if kind in {"selection", "text_input"} and payload is None:
        raise ControlError(*_MISSING_PAYLOAD)
    parsed = _validated_interaction_reply(interaction, command, parsed)
    try:
        digest = sha256(
            json.dumps(
                {"decision": decision, "present": payload is not None, "payload": parsed},
                sort_keys=True,
                ensure_ascii=False,
                allow_nan=False,
            ).encode()
        ).hexdigest()
    except (ValueError, UnicodeError, RecursionError):
        raise ControlError(*_INVALID_PAYLOAD) from None
    return parsed, digest


def _validated_interaction_reply(
    interaction: InteractionRecord, command: ResumeCommand, parsed: object
) -> object:
    try:
        request = INTERACTION_REQUEST_ADAPTER.validate_python(interaction.request_payload)
    except (ValidationError, ValueError):
        raise ControlError(*_INVALID_PERSISTED_INTERACTION) from None
    if request.kind != interaction.kind or request.interaction_id != command.interaction_id:
        raise ControlError(*_INVALID_PERSISTED_INTERACTION)
    try:
        reply = validate_interaction_response(
            request, command.decision, payload_present=command.payload is not None, payload=parsed
        )
    except (ValidationError, ValueError):
        raise ControlError(*_INVALID_PAYLOAD) from None
    if reply is None:
        return parsed
    return {"article_ids": list(reply)} if isinstance(reply, tuple) else reply
