"""No-endpoint tests for immediate control cancellation and lease renewal."""

from datetime import UTC, datetime, timedelta
from uuid import UUID

import pytest
from sqlalchemy.ext.asyncio import AsyncSession, async_sessionmaker

from scyg_agent.adapters.database.journal_records import EventRecord
from scyg_agent.adapters.database.run_records import RunRecord
from scyg_agent.adapters.database.run_repository import PostgreSQLRunRepository
from scyg_agent.application import run_cancellation
from scyg_agent.application.control import ControlError
from scyg_agent.domain.runs import ContentScope, ExecutionOwnerId, RunId, RunStatus
from scyg_agent.domain.runs.cancellation import CancellationRequested
from scyg_agent.domain.runs.repository import (
    LeaseGuard,
    LeaseLost,
    LeaseToken,
    RenewRequest,
)
from tests.adapters.database.scripted_session_support import FakeResult, ScriptedSession, session

NOW = datetime(2026, 7, 12, 16, tzinfo=UTC)
RUN_ID = RunId("run_cancelhelp1")
OWNER = ExecutionOwnerId("worker_cancelhelp1")
TOKEN = LeaseToken(UUID("12345678-1234-5678-9234-567812345678"))


def _row(status: RunStatus) -> RunRecord:
    running = status is RunStatus.RUNNING
    return RunRecord(
        run_id=str(RUN_ID),
        owner_user_id="user-cancel",
        operation_id="op:cancel",
        task_type="summary",
        runtime_kind="simple",
        runtime_version="v1",
        revision=2 if running else 1,
        status=status.value,
        created_at=NOW - timedelta(minutes=1),
        updated_at=NOW - timedelta(minutes=1),
        attempt=1 if running else 0,
        next_attempt_at=NOW if status is RunStatus.PENDING else None,
        lease_owner=str(OWNER) if running else None,
        lease_token=TOKEN.value if running else None,
        lease_expires_at=NOW + timedelta(minutes=5) if running else None,
        cancellation_requested_at=None,
        pending_interaction_id=None,
        terminal_at=NOW if status is RunStatus.SUCCEEDED else None,
        terminal_metadata=None,
        error_code=None,
        error_message=None,
        error_metadata=None,
        content_scope=ContentScope.AUTHOR.value,
    )


def _repository() -> PostgreSQLRunRepository:
    return PostgreSQLRunRepository(async_sessionmaker())


@pytest.mark.anyio
@pytest.mark.parametrize(
    ("status", "code"),
    [
        (None, "NOT_FOUND"),
        (RunStatus.SUCCEEDED, "FAILED_PRECONDITION"),
        (RunStatus.FAILED, "FAILED_PRECONDITION"),
    ],
)
async def test_cancellation_rejects_missing_or_completed_run(
    monkeypatch: pytest.MonkeyPatch, status: RunStatus | None, code: str
) -> None:
    script = ScriptedSession([FakeResult(_row(status) if status is not None else None)])
    with pytest.raises(ControlError) as failure:
        _ = await run_cancellation.cancel_in_session(
            session(monkeypatch, script),
            "user-cancel",
            str(RUN_ID),
            ContentScope.AUTHOR,
            "agent_events",
        )
    assert failure.value.code == code
    assert not script.added


@pytest.mark.anyio
@pytest.mark.parametrize("status", [RunStatus.PENDING, RunStatus.RUNNING])
async def test_cancellation_revokes_admission_and_journals_once(
    monkeypatch: pytest.MonkeyPatch, status: RunStatus
) -> None:
    row = _row(status)
    expected_revision = row.revision + 1
    script = ScriptedSession(
        [FakeResult(row), FakeResult(), FakeResult(3), FakeResult(), FakeResult(row)]
    )
    value = session(monkeypatch, script)

    async def fixed_clock(_session: AsyncSession) -> datetime:
        return NOW

    monkeypatch.setattr(run_cancellation, "database_now", fixed_clock)
    for expected_change in (True, False):
        changed = await run_cancellation.cancel_in_session(
            value, "user-cancel", str(RUN_ID), ContentScope.AUTHOR, "agent_events"
        )
        assert changed is expected_change

    assert row.status == RunStatus.CANCELLED.value
    assert row.revision == expected_revision
    assert row.lease_owner is row.lease_token is row.lease_expires_at is row.next_attempt_at is None
    assert row.updated_at == row.terminal_at == row.cancellation_requested_at == NOW
    events = [record for record in script.added if isinstance(record, EventRecord)]
    assert [(event.seq, event.kind, event.revision) for event in events] == [
        (4, "status_changed", expected_revision),
        (5, "run_cancelled", expected_revision),
    ]
    assert not script.results


@pytest.mark.anyio
async def test_renew_observes_cancellation_before_extending(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    repository = _repository()
    row = _row(RunStatus.RUNNING)
    row.cancellation_requested_at = NOW
    guard = LeaseGuard(RUN_ID, OWNER, TOKEN, 2, NOW)
    result = await repository.renew_in_session(
        session(monkeypatch, ScriptedSession([FakeResult(row)])),
        RenewRequest(guard, timedelta(minutes=1)),
    )

    assert isinstance(result, CancellationRequested)
    assert result.lease is not None
    assert result.lease.expires_at == row.lease_expires_at


@pytest.mark.anyio
async def test_renew_missing_fence_is_lease_loss(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    repository = _repository()
    guard = LeaseGuard(RUN_ID, OWNER, TOKEN, 2, NOW)
    result = await repository.renew_in_session(
        session(monkeypatch, ScriptedSession([FakeResult(None)])),
        RenewRequest(guard, timedelta(minutes=1)),
    )

    assert isinstance(result, LeaseLost)
