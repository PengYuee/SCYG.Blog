"""Execute production LangChain recipe graphs under the Worker lease."""

from __future__ import annotations

import json
from collections.abc import Mapping
from dataclasses import dataclass, field
from datetime import UTC, datetime
from typing import TYPE_CHECKING, cast, final, override

from langgraph.errors import GraphRecursionError
from langgraph.types import Command, Interrupt
from sqlalchemy import select

from scyg_agent.adapters.database.run_records import InteractionRecord
from scyg_agent.config import PublicSearchSettings
from scyg_agent.domain.runs import ContentScope
from scyg_agent.domain.runs.input import MissingRunInput
from scyg_agent.domain.runs.repository import LeaseGuard

from .context import AgentRequestContext, Quality
from .contracts import (
    INTERACTION_REQUEST_ADAPTER,
    AgentFailure,
    Capability,
    FailureKind,
    InvalidCapabilityOutputError,
    SearchInput,
    SearchResponse,
    WritingInput,
    input_payload,
    validate_interaction_response,
)
from .execution import PostgreSQLExecutionDispatch
from .input import InvalidAgentInputError, decode_agent_input
from .model_policy import checkpoint_sources, close_models
from .public_policy import PolicyLimitError, PublicAttemptBudget
from .rag_sources import RagSourceInvalidatedError
from .runner import (
    AgentFailed,
    AgentRunner,
    AgentRunOutcome,
    AgentSucceeded,
    AgentWaitingForApproval,
)
from .tool_gateway import BlogToolFailureError, ToolAccessDeniedError
from .writing import ApprovalRejectedError

if TYPE_CHECKING:
    from langchain_openai import ChatOpenAI
    from langgraph.types import StateSnapshot
    from sqlalchemy.ext.asyncio import AsyncSession, async_sessionmaker

    from scyg_agent.domain.runs import Run
    from scyg_agent.domain.runs.input import RunInputSource
    from scyg_agent.domain.runs.repository_values import RunLease

    from .contracts import CapabilityOutput, InteractionRequest
    from .graph_types import AgentGraph, RecipeGraph
    from .input import AgentInputSnapshot
    from .recipes import AgentRecipe, RecipeRegistry
    from .tool_gateway import BlogReadGateway


def _decode_interaction(value: object) -> InteractionRequest:
    try:
        return INTERACTION_REQUEST_ADAPTER.validate_python(value)
    except ValueError as error:
        raise InvalidAgentInputError from error


class InvalidAgentGraphCatalogError(ValueError):
    """Reject a graph catalog that is incomplete or ambiguous."""


@dataclass(frozen=True, slots=True)
class AgentRunnerConfig:
    """Carry the immutable input and graph catalog used by a Runner."""

    inputs: RunInputSource
    registry: RecipeRegistry
    graphs: tuple[RecipeGraph, ...]
    sessions: async_sessionmaker[AsyncSession]
    public_search: PublicSearchSettings = field(default_factory=PublicSearchSettings)
    gateway: BlogReadGateway | None = None

    def __post_init__(self) -> None:
        """Reject graph bindings that do not exactly cover registry recipe objects."""
        expected = {(recipe.recipe_id, recipe.version): recipe for recipe in self.registry.recipes}
        actual = {
            (binding.recipe.recipe_id, binding.recipe.version): binding for binding in self.graphs
        }
        if set(actual) != set(expected) or len(actual) != len(self.graphs):
            raise InvalidAgentGraphCatalogError
        if any(actual[key].recipe is not expected[key] for key in expected):
            raise InvalidAgentGraphCatalogError


@final
class LangChainAgentRunner(AgentRunner):
    """Execute precompiled structured-output Agents under a Worker lease."""

    def __init__(self, config: AgentRunnerConfig, models: tuple[ChatOpenAI, ...] = ()) -> None:
        """Bind already-constructed graphs without request-path framework construction."""
        self._inputs: RunInputSource = config.inputs
        self._registry: RecipeRegistry = config.registry
        self._graphs: tuple[RecipeGraph, ...] = config.graphs
        self._models: tuple[ChatOpenAI, ...] = models
        self._closed: bool = False
        self._sessions = config.sessions
        self._public_search = config.public_search
        self._gateway = config.gateway

    @override
    async def execute(  # noqa: PLR0911 - closed input, output, and failure branches are explicit.
        self, run: Run, lease: RunLease
    ) -> AgentRunOutcome:
        """Load, validate, invoke, and strictly validate one capability Run."""
        if lease.run_id != run.id:
            return _failure(FailureKind.VALIDATION, "Agent Run 身份无效")
        try:
            return await self._execute_run(run, lease)
        except (PolicyLimitError, GraphRecursionError):
            return _failure(FailureKind.POLICY_LIMIT, "公共搜索执行超出策略限制")
        except ApprovalRejectedError:
            return _failure(FailureKind.APPROVAL_REJECTED, "文章草稿审批被拒绝")
        except InvalidAgentInputError:
            return _failure(FailureKind.VALIDATION, "Agent Run 输入无效")
        except ToolAccessDeniedError:
            return _failure(FailureKind.FORBIDDEN, "Agent 工具访问被拒绝")
        except BlogToolFailureError as error:
            return _failure(
                FailureKind.DEPENDENCY, "Agent Blog 工具调用失败", retryable=error.retryable
            )
        except (InvalidCapabilityOutputError, TypeError):
            return _failure(FailureKind.RESULT_VALIDATION, "Agent 结果无效")
        except (TimeoutError, OSError):
            return _failure(FailureKind.DEPENDENCY, "Agent 模型调用失败", retryable=True)
        except Exception:  # noqa: BLE001, RUF100  # noqa: BROAD_EXCEPT_OK - 框架边界必须把未知第三方异常映射为稳定失败。
            return _failure(FailureKind.INTERNAL, "Agent 执行失败")

    async def _execute_run(self, run: Run, lease: RunLease) -> AgentRunOutcome:
        """Admit the live lease and process the persisted input and graph outcome."""
        execution_guard = PostgreSQLExecutionDispatch(
            self._sessions,
            LeaseGuard(run.id, lease.owner, lease.token, lease.revision, datetime.now(UTC)),
            lambda: datetime.now(UTC),
        )
        await execution_guard.check()
        persisted = await self._inputs.get_input(run.id)
        if isinstance(persisted, MissingRunInput):
            return _failure(FailureKind.VALIDATION, "Agent Run 输入无效")
        snapshot = decode_agent_input(persisted, self._registry)
        try:
            raw = await self._invoke(self._graph_for(snapshot), snapshot, run, execution_guard)
        except RagSourceInvalidatedError:
            return _failure(FailureKind.FORBIDDEN, "Agent RAG 来源已失效")
        waiting = _approval_interrupt(raw)
        if waiting is not None:
            return AgentWaitingForApproval(waiting)
        output = _structured_output(raw, snapshot.recipe)
        return AgentSucceeded(snapshot.capability, output)

    async def close(self) -> None:
        """Close model HTTP clients exactly once after Worker drain."""
        if self._closed:
            return
        self._closed = True
        await close_models(self._models)

    def _graph_for(self, snapshot: AgentInputSnapshot) -> AgentGraph:
        """Resolve the graph by the frozen Recipe identity, never by client input."""
        for binding in self._graphs:
            if binding.recipe is snapshot.recipe:
                return binding.graph
        raise InvalidAgentInputError

    def _public_budget(self, snapshot: AgentInputSnapshot, run: Run) -> PublicAttemptBudget | None:
        """Validate frozen public input before constructing the attempt budget."""
        if run.content_scope is not ContentScope.PUBLIC:
            return None
        deadline = run.public_execution_deadline
        if snapshot.capability is not Capability.SEARCH or deadline is None:
            reason = "public execution context"
            raise PolicyLimitError(reason)
        value = snapshot.value
        if not isinstance(value, SearchInput) or (
            len(value.query) > self._public_search.query_max_chars
            or value.max_results > self._public_search.max_results
        ):
            reason = "public input"
            raise PolicyLimitError(reason)
        return PublicAttemptBudget(self._public_search, deadline)

    async def _invoke(
        self,
        graph: AgentGraph,
        snapshot: AgentInputSnapshot,
        run: Run,
        execution_guard: PostgreSQLExecutionDispatch,
    ) -> object:
        """Invoke one graph with a stable thread and a bounded serialized input."""
        budget = self._public_budget(snapshot, run)
        payload = json.dumps(input_payload(snapshot.value), ensure_ascii=False, sort_keys=True)
        message = f"locale={snapshot.locale}\ninput={payload}"
        context = AgentRequestContext(
            owner_user_id=run.owner_user_id,
            run_id=str(run.id),
            capability=snapshot.recipe.capability,
            recipe_id=snapshot.recipe.recipe_id,
            recipe_version=snapshot.recipe.version,
            locale=snapshot.locale,
            quality=Quality(snapshot.recipe.model_tier),
            execution_guard=execution_guard,
            content_scope=run.content_scope,
            public_budget=budget,
            search_max_results=snapshot.value.max_results
            if isinstance(snapshot.value, SearchInput)
            else 5,
        )
        graph_input: object = {"messages": [{"role": "user", "content": message}]}
        preparation = isinstance(snapshot.value, WritingInput) and (
            snapshot.value.request_requirements or bool(snapshot.value.reference_query.strip())
        )
        if preparation:
            graph_input = {
                "writing_input": input_payload(snapshot.value),
                "locale": snapshot.locale,
            }
        configured: dict[str, object] = {"thread_id": str(run.id)}
        if preparation:
            configured["writing_preparation"] = True
        config: dict[str, object] = {"configurable": configured}
        if context.public_budget is not None:
            context.public_budget.check_deadline()
            config["recursion_limit"] = self._public_search.graph_recursion_limit
        state = await graph.aget_state(config)
        prior_sources, prior_rag_versions = checkpoint_sources(
            cast("object", state.values), context
        )
        graph_input, waiting = await self._checkpoint_input(graph_input, state, run)
        if waiting is not None:
            return waiting
        await execution_guard.check()
        await self._reauthorize_checkpoint_sources(context, prior_sources, prior_rag_versions)
        raw = await graph.ainvoke(graph_input, config, context=context)
        if context.public_budget is not None:
            context.public_budget.check_deadline()
            _validate_public_output(raw, snapshot.recipe, context, self._public_search)
        elif snapshot.capability is Capability.SEARCH:
            output = _structured_output(raw, snapshot.recipe)
            if not isinstance(output, SearchResponse) or any(
                article.article_id not in context.authorized_article_ids
                for article in output.articles
            ):
                raise InvalidCapabilityOutputError
        return raw

    async def _reauthorize_checkpoint_sources(
        self, context: AgentRequestContext, sources: set[int], versions: dict[int, int]
    ) -> None:
        """Recheck historical evidence without charging a new model-visible read."""
        public_sources = sources - versions.keys()
        if public_sources and context.public_budget is not None:
            if self._gateway is None:
                raise InvalidCapabilityOutputError
            await self._gateway.reauthorize_sources(context, public_sources)
        if versions:
            if self._gateway is None:
                raise RagSourceInvalidatedError
            await self._gateway.reauthorize_rag_sources(context, versions)
            context.rag_source_versions.update(versions)
        context.authorized_article_ids.update(sources)

    async def _checkpoint_input(
        self, graph_input: object, state: StateSnapshot, run: Run
    ) -> tuple[object, dict[str, object] | None]:
        """Resume only the persisted reply, or continue a reclaimed checkpoint."""
        interrupts = tuple(item for task in state.tasks for item in task.interrupts)
        if interrupts:
            if len(interrupts) != 1:
                raise InvalidAgentInputError
            request = _decode_interaction(cast("object", interrupts[0].value))
            response = await self._resolved_reply(run, request)
            if response is None:
                return graph_input, {"__interrupt__": interrupts}
            return Command(resume={interrupts[0].id: response}), None
        if cast("object", state.values):
            # A reclaimed lease continues its checkpoint without duplicating input.
            return None, None
        return graph_input, None

    async def _resolved_reply(
        self, run: Run, request: InteractionRequest
    ) -> dict[str, object] | None:
        """Read only the matching interaction, preserving absent versus JSON null."""
        async with self._sessions() as session:
            reply = (
                await session.execute(
                    select(InteractionRecord).where(
                        InteractionRecord.run_id == str(run.id),
                        InteractionRecord.interaction_id == request.interaction_id,
                    )
                )
            ).scalar_one_or_none()
            if reply is None or reply.status == "pending":
                return None
            allowed = {
                "confirmation": {"approve", "reject"},
                "selection": {"select"},
                "text_input": {"submit"},
            }
            if (
                reply.status != "resolved"
                or reply.kind != request.kind
                or reply.decision not in allowed[request.kind]
                or reply.request_payload != request.model_dump(mode="json")
            ):
                raise InvalidAgentInputError
            try:
                _ = validate_interaction_response(
                    request,
                    reply.decision,
                    payload_present=reply.payload_present,
                    payload=reply.response_payload,
                )
            except ValueError as error:
                raise InvalidAgentInputError from error
            response: dict[str, object] = {"decision": reply.decision}
            if reply.payload_present:
                response["payload"] = reply.response_payload
            return response


def _approval_interrupt(raw: object) -> InteractionRequest | None:
    """Expose only the declared, bounded approval payload from a graph interrupt."""
    if not isinstance(raw, Mapping):
        return None
    state = cast("Mapping[str, object]", raw)
    interrupts = state.get("__interrupt__")
    if not interrupts:
        return None
    if not isinstance(interrupts, (tuple, list)):
        raise InvalidAgentInputError
    pending = cast("tuple[object, ...] | list[object]", interrupts)
    if len(pending) != 1 or not isinstance(pending[0], Interrupt):
        raise InvalidAgentInputError
    return _decode_interaction(cast("object", pending[0].value))


def _structured_output(raw: object, recipe: AgentRecipe) -> CapabilityOutput:
    """Extract one exact structured response from LangChain graph state."""
    if not isinstance(raw, Mapping):
        raise TypeError
    state = cast("Mapping[str, object]", raw)
    value = state.get("structured_response")
    if type(value) is not recipe.output_schema:
        raise TypeError
    return cast("CapabilityOutput", value)


def _failure(kind: FailureKind, message: str, *, retryable: bool = False) -> AgentFailed:
    """Construct a secret-free stable failure outcome."""
    return AgentFailed(AgentFailure(kind=kind, message=message, retryable=retryable))


def _validate_public_output(
    raw: object, recipe: AgentRecipe, context: AgentRequestContext, settings: PublicSearchSettings
) -> None:
    """Enforce result bounds and successfully authorized public sources."""
    output = _structured_output(raw, recipe)
    if not isinstance(output, SearchResponse) or (
        len(output.articles) > settings.max_results
        or any(
            article.visibility != "published"
            or article.article_id not in context.authorized_article_ids
            for article in output.articles
        )
    ):
        raise InvalidCapabilityOutputError
