"""Exercise the real Worker and model middleware under isolated, synthetic leases."""

from dataclasses import replace
from typing import final, override

import anyio
import httpx2
import pytest
from langchain.agents.middleware.types import ModelRequest, ModelResponse
from langchain_core.messages import AIMessage, HumanMessage
from langgraph.runtime import Runtime
from openai import APIStatusError
from pydantic import SecretStr, TypeAdapter

from scyg_agent.agents import AgentFailure, FailureKind
from scyg_agent.agents.context import AgentRequestContext, Quality
from scyg_agent.agents.model_log import ModelCall
from scyg_agent.agents.model_policy import PublicModelPolicy, close_models
from scyg_agent.agents.runner import AgentFailed, AgentRunOutcome
from scyg_agent.config import load_settings
from scyg_agent.domain.ports.terminal_commit import TerminalLeaseLost
from scyg_agent.domain.runs import Run, RunId, UserId
from scyg_agent.domain.runs.repository import Renewed, RenewRequest, RunLease
from scyg_agent.observability.events import observe_attempt
from scyg_agent.observability.logging import service_logging
from scyg_agent.worker import WorkerConfig, WorkerDependencies
from scyg_agent.worker.executor import execute_lease
from tests.agents.test_writing_preparation import PayloadChatOpenAI, context

from .test_executor import (
    NOW,
    LoadedRepository,
    RecordingCommitter,
    RecordingStreamStore,
    StructuredRunner,
    lease,
    running_run,
)

AUTHOR = UserId("a" * 32)
RECORD = TypeAdapter(dict[str, str | int | float])


class AttemptRepository(LoadedRepository):
    @override
    async def renew(self, request: RenewRequest) -> Renewed:
        return Renewed(
            replace(
                lease(),
                run_id=request.guard.run_id,
                attempt=self.run.attempt,
                expires_at=request.guard.now + request.lease_duration,
            )
        )


@pytest.mark.usefixtures("configured_environment")
@pytest.mark.parametrize(
    ("error", "code"),
    [(TimeoutError("private-timeout"), "timeout"), (ValueError("private-data"), "model_error")],
)
def test_model_failure_is_classified_without_swallowing_or_leaking_the_error(
    monkeypatch: pytest.MonkeyPatch,
    capsys: pytest.CaptureFixture[str],
    error: Exception,
    code: str,
) -> None:
    monkeypatch.setenv("SCYG_AGENT_LOG_FORMAT", "json")
    run = replace(running_run(), id=RunId("run_" + "1" * 32), owner_user_id=AUTHOR)
    with (
        service_logging(load_settings()),
        observe_attempt(run),
        pytest.raises(type(error)) as caught,
        ModelCall(Quality.STANDARD),
    ):
        raise error

    assert caught.value is error
    raw = capsys.readouterr().err
    assert "private-" not in raw
    record = RECORD.validate_json(raw)
    assert record["message"] == "model.failed"
    assert record["error_code"] == code
    assert record["run_id"] == str(run.id)
    assert "provider_status" not in record


@pytest.mark.anyio
@pytest.mark.usefixtures("configured_environment")
@pytest.mark.parametrize(
    ("lost", "redis_down", "expected"),
    [(True, False, "run.lease_lost"), (False, True, "run.failed"), (True, True, "run.lease_lost")],
)
async def test_only_committed_outcomes_are_logged(
    monkeypatch: pytest.MonkeyPatch,
    capsys: pytest.CaptureFixture[str],
    *,
    lost: bool,
    redis_down: bool,
    expected: str,
) -> None:
    monkeypatch.setenv("SCYG_AGENT_LOG_FORMAT", "json")
    run = replace(running_run(), id=RunId("run_" + "1" * 32), owner_user_id=AUTHOR)
    committer = RecordingCommitter(run, TerminalLeaseLost(run.id) if lost else None)
    streams = RecordingStreamStore(fail_activate=redis_down)
    deps = WorkerDependencies(
        AttemptRepository(run), committer, lambda: NOW, StructuredRunner(), streams.port()
    )

    with service_logging(load_settings()):
        await execute_lease(replace(lease(), run_id=run.id), deps, WorkerConfig())

    first, last = map(RECORD.validate_json, capsys.readouterr().err.splitlines())
    assert first["message"] == "run.started"
    assert last["message"] == expected
    assert last["run_id"] == str(run.id)
    assert last.get("error_code") == (None if lost else "redis_failure")
    assert last["level"] == ("WARN" if lost else "ERROR")


@final
class ConcurrentRunner(StructuredRunner):
    def __init__(self, policy: PublicModelPolicy, model: PayloadChatOpenAI) -> None:
        super().__init__()
        self.policy = policy
        self.model = model
        self.started = anyio.Event()
        self.overlap = anyio.Event()

    @override
    async def execute(self, run: Run, lease: RunLease) -> AgentRunOutcome:
        ctx = replace(context(), run_id=str(run.id), owner_user_id=run.owner_user_id)
        request = ModelRequest(
            model=self.model,
            messages=[HumanMessage(content="private-prompt")],
            runtime=Runtime(context=ctx),
        )

        async def respond(_request: ModelRequest[AgentRequestContext]) -> ModelResponse[object]:
            if lease.attempt == 1:
                self.started.set()
                await self.overlap.wait()
                response = httpx2.Response(
                    429, request=httpx2.Request("POST", "https://example.invalid/private-url")
                )
                message = "private-provider-detail"
                raise APIStatusError(message, response=response, body="private-body")
            await self.started.wait()
            self.overlap.set()
            return ModelResponse[object](result=[AIMessage(content="private-response")])

        try:
            _ = await self.policy.awrap_model_call(request, respond)
        except APIStatusError:
            return AgentFailed(AgentFailure(kind=FailureKind.DEPENDENCY, message="private-error"))
        return self.outcome


@pytest.mark.anyio
@pytest.mark.usefixtures("configured_environment")
async def test_concurrent_attempts_keep_model_and_terminal_events_separate(
    monkeypatch: pytest.MonkeyPatch, capsys: pytest.CaptureFixture[str]
) -> None:
    monkeypatch.setenv("SCYG_AGENT_LOG_FORMAT", "json")
    settings = load_settings()
    model = PayloadChatOpenAI(model="offline", api_key=SecretStr("private-key"))
    runner = ConcurrentRunner(PublicModelPolicy(settings), model)
    first = RunId("run_" + "1" * 32)
    second = RunId("run_" + "2" * 32)

    async def execute(run_id: RunId, attempt: int) -> None:
        run = replace(running_run(), id=run_id, owner_user_id=AUTHOR, attempt=attempt)
        deps = WorkerDependencies(
            AttemptRepository(run), RecordingCommitter(run), lambda: NOW, runner
        )
        await execute_lease(replace(lease(), run_id=run_id, attempt=attempt), deps, WorkerConfig())

    try:
        with service_logging(settings), anyio.fail_after(5):
            async with anyio.create_task_group() as group:
                _ = group.start_soon(execute, first, 1)
                _ = group.start_soon(execute, second, 2)
    finally:
        await close_models((model,))

    raw = capsys.readouterr().err
    assert "private-" not in raw
    events = [RECORD.validate_json(line) for line in raw.splitlines()]
    for number, run_id, expected in [
        (1, first, ["run.started", "model.failed", "run.failed"]),
        (2, second, ["run.started", "model.succeeded", "run.succeeded"]),
    ]:
        rows = [row for row in events if row.get("run_id") == str(run_id)]
        assert [row["message"] for row in rows] == expected
        assert {row["attempt"] for row in rows} == {number}
        assert {row["user_id"] for row in rows} == {str(AUTHOR)}
        assert rows[1]["model_tier"] == "standard"
        assert float(rows[1]["duration_ms"]) >= 0
        if number == 1:
            assert rows[1]["provider_status"] == 429
            assert rows[1]["error_code"] == "provider_error"
            assert rows[2]["error_code"] == "dependency_unavailable"
