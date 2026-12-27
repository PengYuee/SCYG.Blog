"""单个围栏 Run 的执行、续租、流发布与原子终态提交。"""  # noqa: D415

from datetime import datetime
from hashlib import sha256
from typing import Final

import anyio
from sqlalchemy.exc import SQLAlchemyError

from scyg_agent.adapters.redis import (
    RedisStreamKind,
    RedisStreamStore,
    RedisUnavailableError,
    StaleAttemptError,
    StreamEnvelope,
)
from scyg_agent.agents import AgentFailure, FailureKind
from scyg_agent.agents.runner import (
    AgentFailed,
    AgentRunOutcome,
    AgentSucceeded,
    AgentWaitingForApproval,
)
from scyg_agent.domain.ports.audit_store import AuditFact
from scyg_agent.domain.ports.event_store import AppendRequest
from scyg_agent.domain.ports.idempotency import AuditMetadata
from scyg_agent.domain.ports.terminal_commit import (
    TerminalCommitRequest,
    TerminalCommitted,
    TerminalLeaseLost,
    TerminalReplay,
    TerminalResult,
)
from scyg_agent.domain.runs import (
    ApprovalRequiredEvent,
    ContentScope,
    DomainEvent,
    InteractionId,
    Run,
    RunFailed,
    RunStatus,
    RunSucceeded,
)
from scyg_agent.domain.runs.repository import (
    CancellationRequested,
    CompletionRequest,
    LeaseGuard,
    LeaseLost,
    Renewed,
    RenewRequest,
    RunLease,
)
from scyg_agent.observability.events import Event, current_attempt, observe_attempt

from .config import WorkerConfig
from .contracts import WorkerDependencies
from .identity import command_id as make_command_id
from .identity import event_id
from .persistence import finish_persistence

REDIS_FAILURE_CODE: Final = "redis_failure"
REDIS_FAILURE_MESSAGE: Final = "Redis 流存储不可用"


async def _publish_agent_outcome(
    store: RedisStreamStore,
    lease: RunLease,
    outcome: AgentRunOutcome,
    occurred_at: datetime,
) -> None:
    """Map the structured AgentRunner outcome to one safe transient frame."""
    kind = RedisStreamKind.TERMINAL
    match outcome:
        case AgentSucceeded(capability=capability) as succeeded:
            payload = {
                "status": "succeeded",
                "capability": capability.value,
                "result_digest": succeeded.terminal_result().digest,
            }
        case AgentWaitingForApproval(request=request):
            kind = RedisStreamKind.APPROVAL_REQUIRED
            payload = {
                "interaction_id": request.interaction_id,
                "title": request.title,
                "kind": request.kind,
            }
        case AgentFailed(failure=failure):
            payload = {"status": "failed", "error_code": failure.kind.value}
    _ = await store.append(
        StreamEnvelope(lease.run_id, lease.attempt, kind, 0, occurred_at, payload)
    )


async def execute_lease(
    lease: RunLease,
    dependencies: WorkerDependencies,
    config: WorkerConfig,
) -> None:
    """Execute only the frozen Recipe runner under an authoritative lease."""
    loaded = await finish_persistence(dependencies.repository.get(lease.run_id))
    now = dependencies.clock()
    if (
        not isinstance(loaded, Run)
        or loaded.status is not RunStatus.RUNNING
        or loaded.id != lease.run_id
        or loaded.execution_owner != lease.owner
        or loaded.revision != lease.revision
        or loaded.attempt != lease.attempt
        or lease.expires_at <= now
        or lease.cancellation_requested_at is not None
    ):
        return
    guard = LeaseGuard(lease.run_id, lease.owner, lease.token, lease.revision, now)
    with observe_attempt(loaded) as log:
        try:
            admitted = await finish_persistence(
                dependencies.repository.renew(RenewRequest(guard, config.lease_duration))
            )
            if isinstance(admitted, Renewed):
                log.emit(Event.STARTED)
                await _execute_attempt(loaded, admitted.lease, dependencies, config)
            elif isinstance(admitted, LeaseLost):
                _lease_lost()
        except SQLAlchemyError:
            log.emit(Event.PERSISTENCE_FAILED, started=log.started)
            raise


async def _execute_attempt(
    loaded: Run, lease: RunLease, dependencies: WorkerDependencies, config: WorkerConfig
) -> None:
    try:
        if dependencies.stream_store is not None:
            await dependencies.stream_store.activate_attempt(loaded.id, lease.attempt)
    except StaleAttemptError:
        _lease_lost()
        return
    except RedisUnavailableError:
        await _commit_failure(
            loaded,
            lease,
            dependencies,
            error_code=REDIS_FAILURE_CODE,
            error_message=REDIS_FAILURE_MESSAGE,
        )
        return
    await _execute_agent(loaded, lease, dependencies, config)


async def _execute_agent(
    run: Run,
    lease: RunLease,
    dependencies: WorkerDependencies,
    config: WorkerConfig,
) -> None:
    """Run the structured AgentRunner while retaining the lease fence."""
    runner = dependencies.agent_runner
    ownership = {"active": True}
    outcome: AgentRunOutcome | None = None
    deadline = float("inf")
    if run.content_scope is ContentScope.PUBLIC:
        if run.public_execution_deadline is None:
            await _commit_failure(
                run,
                lease,
                dependencies,
                error_code=FailureKind.POLICY_LIMIT.value,
                error_message="公共搜索执行时限无效",
            )
            return
        remaining = (run.public_execution_deadline - dependencies.clock()).total_seconds()
        if remaining <= 0:
            await _commit_failure(
                run,
                lease,
                dependencies,
                error_code=FailureKind.POLICY_LIMIT.value,
                error_message="公共搜索执行时间已达上限",
            )
            return
        deadline = anyio.current_time() + remaining
    with anyio.CancelScope(deadline=deadline) as execution_scope:
        async with anyio.create_task_group() as tasks:
            _ = tasks.start_soon(_renew, lease, dependencies, config, ownership, execution_scope)
            try:
                outcome = await runner.execute(run, lease)
            except (RuntimeError, ValueError):
                outcome = AgentFailed(_internal_agent_failure())
            finally:
                tasks.cancel_scope.cancel()
    if not ownership["active"]:
        return
    if execution_scope.cancelled_caught and run.content_scope is ContentScope.PUBLIC:
        outcome = AgentFailed(
            AgentFailure(kind=FailureKind.POLICY_LIMIT, message="公共搜索执行时间已达上限")
        )
    if outcome is None:
        outcome = AgentFailed(_internal_agent_failure())
    accepted = await _commit_agent(run, lease, dependencies, outcome)
    if not accepted or dependencies.stream_store is None:
        return
    try:
        await _publish_agent_outcome(
            dependencies.stream_store, lease, outcome, dependencies.clock()
        )
    except (StaleAttemptError, RedisUnavailableError):
        # PostgreSQL already owns the accepted outcome; transient failure cannot rewrite it.
        return


def _internal_agent_failure() -> AgentFailure:
    """Return a stable failure without exposing runner exception details."""
    return AgentFailure(kind=FailureKind.INTERNAL, message="AgentRunner 执行失败")


async def _commit_agent(
    run: Run,
    lease: RunLease,
    dependencies: WorkerDependencies,
    outcome: AgentRunOutcome,
) -> bool:
    """Commit the fenced outcome before allowing any transient terminal publication."""
    now = dependencies.clock()
    command_id = make_command_id(run, lease.attempt)
    result: TerminalResult | None = None
    failure = outcome.failure if isinstance(outcome, AgentFailed) else None
    if isinstance(outcome, AgentSucceeded):
        status = RunStatus.SUCCEEDED
        events = (
            RunSucceeded(
                event_id(run, "agent_succeeded"), command_id, now, run.id, lease.revision + 1
            ),
        )
        result = outcome.terminal_result()
    elif isinstance(outcome, AgentWaitingForApproval):
        status = RunStatus.WAITING_INPUT
        interaction_id = InteractionId(outcome.request.interaction_id)
        events = (
            ApprovalRequiredEvent(
                event_id(run, "approval_required"),
                command_id,
                now,
                run.id,
                lease.revision + 1,
                interaction_id,
            ),
        )
    else:
        status = RunStatus.FAILED
        events = (
            RunFailed(event_id(run, "agent_failed"), command_id, now, run.id, lease.revision + 1),
        )
    guard = LeaseGuard(run.id, lease.owner, lease.token, lease.revision, now)
    request = _commit_request(
        run,
        guard,
        status,
        events,
        result=result,
        error_code=failure.kind.value if failure is not None else None,
        error_message=failure.message if failure is not None else None,
        interaction_payload=(
            outcome.request.model_dump(mode="json")
            if isinstance(outcome, AgentWaitingForApproval)
            else None
        ),
        interaction_kind=(
            outcome.request.kind if isinstance(outcome, AgentWaitingForApproval) else "confirmation"
        ),
    )
    return await _commit(dependencies, request)


def _lease_lost() -> None:
    log = current_attempt()
    if log is not None:
        log.emit(Event.LEASE_LOST, started=log.started)


async def _commit(dependencies: WorkerDependencies, request: TerminalCommitRequest) -> bool:
    """Log only accepted state changes, before the best-effort Redis notification."""
    committed = await finish_persistence(dependencies.terminal_committer.commit(request))
    log = current_attempt()
    if log is not None:
        if isinstance(committed, TerminalCommitted):
            event = {
                RunStatus.SUCCEEDED: Event.SUCCEEDED,
                RunStatus.WAITING_INPUT: Event.WAITING,
                RunStatus.FAILED: Event.FAILED,
                RunStatus.CANCELLED: Event.CANCELLED,
            }[committed.run.status]
            log.emit(event, error_code=request.error_code, started=log.started)
        elif isinstance(committed, TerminalLeaseLost):
            _lease_lost()
        elif not isinstance(committed, TerminalReplay):
            log.emit(Event.REJECTED, started=log.started)
    return isinstance(committed, TerminalCommitted)


async def _renew(
    lease: RunLease,
    dependencies: WorkerDependencies,
    config: WorkerConfig,
    ownership: dict[str, bool],
    execution_scope: anyio.CancelScope,
) -> None:
    """按安全比例续租并区分取消与丢租."""
    interval = config.lease_duration.total_seconds() * config.renewal_fraction
    current = lease
    while True:
        await anyio.sleep(interval)
        now = dependencies.clock()
        guard = LeaseGuard(current.run_id, current.owner, current.token, current.revision, now)
        result = await finish_persistence(
            dependencies.repository.renew(RenewRequest(guard, config.lease_duration))
        )
        match result:  # noqa: RUF100  # noqa: MATCH_OK - RenewResult 静态闭集已完整处理。
            case Renewed(lease=renewed):
                current = renewed
            case CancellationRequested():
                ownership["active"] = False
                execution_scope.cancel()
                return
            case LeaseLost():
                ownership["active"] = False
                execution_scope.cancel()
                _lease_lost()
                return


def _commit_request(  # noqa: PLR0913 - terminal request fields mirror the atomic contract.
    run: Run,
    guard: LeaseGuard,
    status: RunStatus,
    events: tuple[DomainEvent, ...],
    *,
    result: TerminalResult | None = None,
    error_code: str | None = None,
    error_message: str | None = None,
    interaction_payload: dict[str, object] | None = None,
    interaction_kind: str = "confirmation",
) -> TerminalCommitRequest:
    """构造同 Run 的终态、事件与清洗审计事实."""
    material = f"{run.id}:{run.attempt}:{status.value}"
    audit = AuditFact(
        f"audit-worker-{sha256(material.encode()).hexdigest()[:20]}",
        run.id,
        run.owner_user_id,
        # Worker event correlation is synthetic, not a persisted user command FK.
        None,
        None,
        "worker_terminal",
        status.value,
        guard.now,
        AuditMetadata("source", "worker"),
    )
    terminal = events[-1]
    pending = terminal.interaction_id if isinstance(terminal, ApprovalRequiredEvent) else None
    return TerminalCommitRequest(
        CompletionRequest(guard, status, pending_interaction_id=pending),
        AppendRequest(run.id, events),
        audit,
        result,
        error_code,
        error_message,
        interaction_payload,
        interaction_kind,
    )


async def _commit_failure(
    run: Run,
    lease: RunLease,
    dependencies: WorkerDependencies,
    *,
    error_code: str | None = None,
    error_message: str | None = None,
) -> None:
    """把已清洗运行时失败收敛为唯一围栏终态."""
    now = dependencies.clock()
    command_id = make_command_id(run, lease.attempt)
    events: tuple[DomainEvent, ...] = (
        RunFailed(
            event_id(run, "runtime_failed"),
            command_id,
            now,
            run.id,
            lease.revision + 1,
        ),
    )
    guard = LeaseGuard(run.id, lease.owner, lease.token, lease.revision, now)
    request = _commit_request(
        run,
        guard,
        RunStatus.FAILED,
        events,
        error_code=error_code,
        error_message=error_message,
    )
    _ = await _commit(dependencies, request)
