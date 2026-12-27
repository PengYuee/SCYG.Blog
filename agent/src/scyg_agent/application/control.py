"""Owner-authorized control operations sharing one successful-key transaction."""

import logging
from dataclasses import dataclass, field
from datetime import datetime, timedelta
from hashlib import sha256
from typing import TYPE_CHECKING, Final, Protocol, cast, final
from uuid import UUID, uuid4

import anyio
from pydantic import ValidationError
from sqlalchemy import delete, func, select
from sqlalchemy.exc import SQLAlchemyError
from sqlalchemy.ext.asyncio import AsyncSession, async_sessionmaker

from scyg_agent.adapters.database.run_records import (
    AgentRunResultRecord,
    InteractionRecord,
    RunRecord,
    SuccessfulOperationRecord,
)
from scyg_agent.adapters.database.run_repository import PostgreSQLRunRepository
from scyg_agent.adapters.redis.public_controls import (
    PublicControlsUnavailableError,
    PublicQuotaExceededError,
    PublicReservation,
)
from scyg_agent.agents.contracts import (
    INPUT_SCHEMA_VERSION,
    Capability,
    FailureKind,
    input_digest,
    input_payload,
)
from scyg_agent.agents.recipes import RecipeRegistry, default_recipe_registry
from scyg_agent.config import PublicSearchSettings
from scyg_agent.domain.runs import (
    ContentScope,
    OperationId,
    Run,
    RunId,
    RunStatus,
    RuntimeSelection,
    UserId,
)
from scyg_agent.domain.runs.input import RunInput
from scyg_agent.domain.runs.repository import CreateRunRequest
from scyg_agent.observability.events import Event, RunLog

from .control_transaction import RUN_NOT_FOUND, ControlError, database_now, validate_json_storage
from .event_subscription import EventSubscriptionService, OpenedEventStream
from .run_cancellation import cancel_in_session
from .run_resume import ResumeCommand, normalize_interaction_kind, resume_in_session

if TYPE_CHECKING:
    from sqlalchemy import Result

    from scyg_agent.agents.recipes import AgentRecipe

__all__ = [
    "KEY_LOCK_NAMESPACE",
    "ControlApplication",
    "ControlError",
    "ControlSnapshot",
    "PendingSnapshot",
    "PublicControlConfig",
    "PublicQuotaPort",
    "ResumeCommand",
]

KEY_LOCK_NAMESPACE = 0x53434147
_INVALID_INPUT: Final = ("INVALID_ARGUMENT", "请求参数无效")
_INVALID_PERSISTED_RUN: Final = ("INTERNAL", "Run 持久化状态异常")
_PUBLIC_UNAVAILABLE: Final = ("UNAVAILABLE", "公共搜索暂不可用")
_PUBLIC_CAPACITY: Final = ("RESOURCE_EXHAUSTED", "公共搜索任务容量已满")
_PUBLIC_QUOTA: Final = ("RESOURCE_EXHAUSTED", "公共搜索每日额度已用尽")
_PUBLIC_PENDING_LIMIT: Final = 10


@dataclass(frozen=True, slots=True)
class PendingSnapshot:
    """Capture the current interaction from the same Run statement snapshot."""

    interaction_id: str
    kind: str
    payload: object


@dataclass(frozen=True, slots=True)
class ControlSnapshot:
    """Capture all public Run fields from one owner-authorized SQL statement."""

    run_id: str
    status: str
    capability: str
    recipe_id: str
    recipe_version: str
    created_at: datetime
    updated_at: datetime
    failure_code: str | None
    failure_message: str | None
    result_present: bool
    result: object
    interaction: PendingSnapshot | None
    content_scope: ContentScope = field(kw_only=True)


def _log_control(event: Event, user_id: str, snapshot: ControlSnapshot) -> None:
    RunLog(snapshot.run_id, snapshot.content_scope, user_id, snapshot.capability).emit(event)


class PublicQuotaPort(Protocol):
    """Reserve and settle public admission quota without execution-slot ownership."""

    async def reserve(self, owner: str, key: str) -> PublicReservation:
        """Reserve an operation or raise its quota or availability failure."""
        ...

    async def consume(self, reservation: PublicReservation) -> None:
        """Consume the reservation after its operation commits."""
        ...

    async def refund(self, reservation: PublicReservation) -> None:
        """Refund the reservation after a definite operation rollback."""
        ...


@dataclass(frozen=True, slots=True)
class PublicControlConfig:
    """Bind public admission limits to the quota boundary enforcing them."""

    settings: PublicSearchSettings
    controls: PublicQuotaPort


@final
class ControlApplication:
    """Apply public control commands atomically with successful-key records."""

    def __init__(
        self,
        sessions: async_sessionmaker[AsyncSession],
        notification_channel: str,
        events: EventSubscriptionService,
        recipes: RecipeRegistry | None = None,
        *,
        public: PublicControlConfig | None = None,
    ) -> None:
        """Bind the shared sessions, journal and immutable Recipe registry."""
        self._sessions = sessions
        self._channel = notification_channel
        self._events = events
        self._recipes = recipes or default_recipe_registry()
        self._runs = PostgreSQLRunRepository(sessions)
        self._public = public

    async def get(
        self, user_id: str, run_id: str, *, content_scope: ContentScope
    ) -> ControlSnapshot:
        """Read an owner-authorized consistent public snapshot."""
        async with self._sessions() as session:
            return await self._snapshot(session, user_id, run_id, content_scope)

    async def open_events(
        self, user_id: str, run_id: str, cursor: str | None, *, content_scope: ContentScope
    ) -> OpenedEventStream:
        """Authorize before opening and validating a durable subscription."""
        _ = await self.get(user_id, run_id, content_scope=content_scope)
        return await self._events.open_events(RunId(run_id), cursor)

    async def create(
        self,
        user_id: str,
        key: str,
        capability: Capability,
        raw_json: bytes,
        *,
        content_scope: ContentScope,
    ) -> ControlSnapshot:
        """Replay before input/admission checks; refund only proven precommit rollback."""
        reservation: PublicReservation | None = None
        commit_started = False
        async with self._sessions() as session:
            transaction = await session.begin()
            finished = False
            try:
                replay = await self._reserve(session, user_id, key, content_scope)
                if replay is not None:
                    await transaction.rollback()
                    finished = True
                    _log_control(Event.REPLAYED, user_id, replay)
                    return replay
                recipe, value_payload, digest = self._prepare_create(
                    capability, raw_json, content_scope
                )
                if content_scope is ContentScope.PUBLIC:
                    reservation = await self._admit_public(session, user_id, key, value_payload)
                now = await database_now(session)
                run_id = RunId(f"run_{uuid4().hex}")
                task, runtime, input_field = (
                    recipe.task_type,
                    recipe.runtime_kind,
                    recipe.input_field,
                )
                run = Run(
                    run_id,
                    UserId(user_id),
                    task,
                    RuntimeSelection(runtime, "v1"),
                    1,
                    RunStatus.PENDING,
                    now,
                    now,
                    0,
                    None,
                    None,
                    content_scope=content_scope,
                )
                _ = await self._runs.create_in_session(
                    session,
                    CreateRunRequest(
                        run,
                        OperationId(str(uuid4())),
                        now,
                        RunInput(
                            str(value_payload[input_field]),
                            "",
                            capability.value,
                            recipe.recipe_id.value,
                            recipe.version,
                            INPUT_SCHEMA_VERSION,
                            value_payload,
                            digest,
                            "und",
                            str(run_id),
                            recipe.model_tier,
                            "v1",
                        ),
                    ),
                )
                snapshot = await self._success(session, user_id, key, str(run_id), content_scope)
                commit_started = True
                await transaction.commit()
                finished = True
                _log_control(Event.CREATED, user_id, snapshot)
            finally:
                if not finished:
                    # Cancellation also needs cleanup. A lost commit acknowledgement
                    # is not proof that the run was never stored.
                    with anyio.CancelScope(shield=True):
                        try:
                            await session.rollback()
                        except (SQLAlchemyError, OSError, RuntimeError):
                            # A database traceback may include the Run input as SQL parameters.
                            logging.getLogger(__name__).log(
                                logging.ERROR, "Public create rollback failed", exc_info=False
                            )
                        else:
                            if not commit_started and reservation is not None:
                                await self._settle_reservation(reservation, refund=True)
        if reservation is not None:
            await self._settle_reservation(reservation, refund=False)
        return snapshot

    def _prepare_create(
        self, capability: Capability, raw_json: bytes, content_scope: ContentScope
    ) -> tuple["AgentRecipe", dict[str, object], str]:
        if type(content_scope) is not ContentScope:
            raise ControlError(*_INVALID_INPUT)
        if content_scope is ContentScope.PUBLIC and capability is not Capability.SEARCH:
            raise ControlError(*_INVALID_INPUT)
        recipe = self._recipes.for_capability(capability)
        try:
            value = recipe.input_schema.model_validate_json(raw_json)
            value_payload = input_payload(value)
            validate_json_storage(value_payload)
            digest = input_digest(value)
        except (ValidationError, ValueError, UnicodeError, RecursionError):
            raise ControlError(*_INVALID_INPUT) from None
        return recipe, value_payload, digest

    async def _admit_public(
        self, session: AsyncSession, user_id: str, key: str, payload: dict[str, object]
    ) -> PublicReservation:
        public = self._public
        if public is None:
            raise ControlError(*_PUBLIC_UNAVAILABLE)
        controls, settings = public.controls, public.settings
        if (
            len(str(payload["query"])) > settings.query_max_chars
            or int(cast("int", payload["max_results"])) > settings.max_results
        ):
            raise ControlError(*_INVALID_INPUT)
        _ = await session.execute(select(func.pg_advisory_xact_lock(KEY_LOCK_NAMESPACE, 0)))
        count = (
            await session.execute(
                select(func.count())
                .select_from(RunRecord)
                .where(
                    RunRecord.content_scope == ContentScope.PUBLIC.value,
                    RunRecord.status.not_in(("succeeded", "failed", "cancelled")),
                )
            )
        ).scalar_one()
        if count >= _PUBLIC_PENDING_LIMIT:
            raise ControlError(*_PUBLIC_CAPACITY)
        try:
            return await controls.reserve(user_id, str(UUID(key)))
        except PublicQuotaExceededError as error:
            raise ControlError(*_PUBLIC_QUOTA, error.retry_after_seconds) from None
        except PublicControlsUnavailableError:
            raise ControlError(*_PUBLIC_UNAVAILABLE) from None

    async def _settle_reservation(self, reservation: PublicReservation, *, refund: bool) -> None:
        public = self._public
        if public is None:
            raise ControlError(*_PUBLIC_UNAVAILABLE)
        controls = public.controls
        with anyio.CancelScope(shield=True):
            try:
                if refund:
                    await controls.refund(reservation)
                else:
                    await controls.consume(reservation)
            except PublicControlsUnavailableError:
                logging.getLogger(__name__).warning("Public quota settlement unavailable")

    async def resume(
        self, user_id: str, key: str, command: ResumeCommand, *, content_scope: ContentScope
    ) -> ControlSnapshot:
        """Resolve one pending interaction without overwriting its history."""
        async with self._sessions.begin() as session:
            snapshot = await self._reserve(session, user_id, key, content_scope)
            event = Event.REPLAYED
            if snapshot is None:
                await resume_in_session(session, user_id, command, content_scope, self._channel)
                snapshot = await self._success(session, user_id, key, command.run_id, content_scope)
                event = Event.RESUMED
        _log_control(event, user_id, snapshot)
        return snapshot

    async def cancel(
        self, user_id: str, key: str, run_id: str, *, content_scope: ContentScope
    ) -> ControlSnapshot:
        """Set cancellation and revoke worker admission under the Run lock."""
        async with self._sessions.begin() as session:
            snapshot = await self._reserve(session, user_id, key, content_scope)
            event = Event.REPLAYED
            if snapshot is None:
                changed = await cancel_in_session(
                    session, user_id, run_id, content_scope, self._channel
                )
                snapshot = await self._success(session, user_id, key, run_id, content_scope)
                if changed:
                    event = Event.CANCELLED
        _log_control(event, user_id, snapshot)
        return snapshot

    async def _reserve(
        self, session: AsyncSession, user_id: str, key: str, content_scope: ContentScope
    ) -> ControlSnapshot | None:
        identity = UUID(key)
        hash_value = int.from_bytes(
            sha256(f"{user_id}:{identity}".encode()).digest()[:4], "big", signed=True
        )
        _ = await session.execute(
            select(func.pg_advisory_xact_lock(KEY_LOCK_NAMESPACE, hash_value))
        )
        record = (
            await session.execute(
                select(SuccessfulOperationRecord).where(
                    SuccessfulOperationRecord.user_id == user_id,
                    SuccessfulOperationRecord.idempotency_key == identity,
                    SuccessfulOperationRecord.expires_at > func.clock_timestamp(),
                )
            )
        ).scalar_one_or_none()
        if record is not None:
            return await self._snapshot(session, user_id, record.run_id, content_scope)
        _ = await session.execute(
            delete(SuccessfulOperationRecord).where(
                SuccessfulOperationRecord.user_id == user_id,
                SuccessfulOperationRecord.idempotency_key == identity,
                SuccessfulOperationRecord.expires_at <= func.clock_timestamp(),
            )
        )
        return None

    async def _success(
        self,
        session: AsyncSession,
        user_id: str,
        key: str,
        run_id: str,
        content_scope: ContentScope,
    ) -> ControlSnapshot:
        await session.flush()
        now = await database_now(session)
        session.add(
            SuccessfulOperationRecord(
                user_id=user_id,
                idempotency_key=UUID(key),
                run_id=run_id,
                succeeded_at=now,
                expires_at=now + timedelta(hours=24),
            )
        )
        await session.flush()
        return await self._snapshot(session, user_id, run_id, content_scope)

    async def _snapshot(
        self, session: AsyncSession, user_id: str, run_id: str, content_scope: ContentScope
    ) -> ControlSnapshot:
        await session.flush()
        result_rows = cast(
            "Result[tuple[RunRecord, AgentRunResultRecord | None, InteractionRecord | None]]",
            (
                await session.execute(
                    select(RunRecord, AgentRunResultRecord, InteractionRecord)
                    .outerjoin(
                        AgentRunResultRecord,
                        AgentRunResultRecord.run_id == RunRecord.run_id,
                    )
                    .outerjoin(
                        InteractionRecord,
                        (InteractionRecord.interaction_id == RunRecord.pending_interaction_id)
                        & (InteractionRecord.run_id == RunRecord.run_id),
                    )
                    .where(
                        RunRecord.run_id == run_id,
                        RunRecord.owner_user_id == user_id,
                        RunRecord.content_scope == content_scope.value,
                    )
                    .execution_options(populate_existing=True)
                )
            ),
        )
        row = result_rows.tuples().one_or_none()
        if row is None:
            raise ControlError(*RUN_NOT_FOUND)
        run, result, interaction = row
        if not run.capability or not run.recipe_id or not run.recipe_version:
            raise ControlError(*_INVALID_PERSISTED_RUN)
        pending = (
            None
            if interaction is None
            else PendingSnapshot(
                interaction.interaction_id,
                normalize_interaction_kind(interaction.kind),
                interaction.request_payload,
            )
        )
        failure_code = None
        if run.error_code is not None:
            failure_code = (
                run.error_code
                if run.error_code in {kind.value for kind in FailureKind}
                else "internal_failure"
            )
        return ControlSnapshot(
            run.run_id,
            run.status,
            run.capability,
            run.recipe_id,
            run.recipe_version,
            run.created_at,
            run.updated_at,
            failure_code,
            "执行失败" if run.error_code is not None else None,
            result is not None,
            result.result_payload if result is not None else None,
            pending,
            content_scope=ContentScope(run.content_scope),
        )
