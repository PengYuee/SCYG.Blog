"""Asynchronous dependencies start before the authoritative lease fence opens."""

from collections.abc import AsyncIterator
from contextlib import asynccontextmanager
from datetime import UTC, datetime
from typing import override

import anyio
import pytest
from sqlalchemy.ext.asyncio import AsyncSession

from scyg_agent.adapters.vector_store import start_vector_operation
from scyg_agent.agents.execution import PostgreSQLExecutionDispatch
from scyg_agent.domain.runs.repository import LeaseGuard
from tests.adapters.database.scripted_session_support import FakeResult, ScriptedSession, session
from tests.worker.test_executor import OWNER, RUN_ID, lease

from .test_production import Sessions, active_record


@pytest.fixture
def anyio_backend() -> str:
    return "asyncio"


class CommitFailureError(RuntimeError):
    pass


@pytest.mark.anyio
async def test_coroutine_starts_before_cancellation_can_commit_after_unlock(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    # Given a cancellation that commits exactly when the admission transaction exits.
    record, finish = active_record(), anyio.Event()
    script = ScriptedSession([FakeResult(record)])

    class CancelOnExit(Sessions):
        @override
        @asynccontextmanager
        async def begin(self) -> AsyncIterator[AsyncSession]:
            yield self.value
            record.cancellation_requested_at = datetime.now(UTC)
            finish.set()

    guard = PostgreSQLExecutionDispatch(
        CancelOnExit(session(monkeypatch, script)).factory(),
        LeaseGuard(RUN_ID, OWNER, lease().token, 2, datetime.now(UTC)),
        lambda: datetime.now(UTC),
    )

    async def dependency() -> bool:
        admitted_before_cancellation = record.cancellation_requested_at is None
        await finish.wait()
        return admitted_before_cancellation

    # When a lazy asynchronous dependency is admitted.
    result = await guard.dispatch(lambda: start_vector_operation(dependency()))
    # Then it has begun under the lease, rather than starting after cancellation.
    assert result is True


@pytest.mark.anyio
async def test_failed_commit_cancels_and_drains_the_already_started_dependency(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    # Given an asynchronous dependency held at its first suspension.
    started, cleaned, blocked = anyio.Event(), anyio.Event(), anyio.Event()

    class FailedCommit(Sessions):
        @override
        @asynccontextmanager
        async def begin(self) -> AsyncIterator[AsyncSession]:
            yield self.value
            raise CommitFailureError

    guard = PostgreSQLExecutionDispatch(
        FailedCommit(
            session(monkeypatch, ScriptedSession([FakeResult(active_record())]))
        ).factory(),
        LeaseGuard(RUN_ID, OWNER, lease().token, 2, datetime.now(UTC)),
        lambda: datetime.now(UTC),
    )

    async def dependency() -> None:
        started.set()
        try:
            await blocked.wait()
        finally:
            cleaned.set()

    # When the admission transaction cannot commit.
    with pytest.raises(CommitFailureError):
        await guard.dispatch(lambda: start_vector_operation(dependency()))
    # Then no admitted coroutine is left running or unobserved.
    assert started.is_set()
    assert cleaned.is_set()
