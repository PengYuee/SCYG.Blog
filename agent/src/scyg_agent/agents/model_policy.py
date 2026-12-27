"""Model client lifecycle, public request limits, and persisted search evidence."""

from __future__ import annotations

from collections.abc import Mapping
from typing import TYPE_CHECKING, Annotated, Protocol, cast, override

from langchain.agents.middleware import AgentMiddleware
from langchain.agents.middleware.types import AgentState, ModelRequest, ModelResponse
from langchain_core.messages import SystemMessage
from langchain_openai import ChatOpenAI
from langgraph.runtime import Runtime  # noqa: TC002 - LangGraph evaluates node runtime hints.

from scyg_agent.config import ModelProtocol
from scyg_agent.domain.runs import ContentScope

from .context import AgentRequestContext
from .contracts import Capability, InvalidCapabilityOutputError
from .model_log import ModelCall
from .public_policy import PolicyLimitError
from .rag_sources import (
    MAX_RAG_SOURCES,
    RagSourceInvalidatedError,
    decode_rag_source_versions,
    merge_rag_source_versions,
)

if TYPE_CHECKING:
    from collections.abc import Awaitable, Callable

    from scyg_agent.config import ApplicationSettings


class AsyncClose(Protocol):
    """Describe the async close operation exposed by model clients."""

    async def close(self) -> None:
        """Close the underlying HTTP client."""
        ...


def create_models(settings: ApplicationSettings) -> dict[str, ChatOpenAI]:
    """Create server-owned model tiers with an explicit API protocol."""
    use_responses = settings.models.protocol is ModelProtocol.RESPONSES
    return {
        name: ChatOpenAI(
            model=tier.model,
            base_url=str(tier.base_url),
            api_key=tier.api_key,
            timeout=tier.timeout_seconds,
            max_retries=0,
            use_responses_api=use_responses,
        )
        for name, tier in (
            ("fast", settings.models.fast),
            ("standard", settings.models.standard),
            ("strong", settings.models.strong),
        )
    }


async def close_models(models: tuple[ChatOpenAI, ...]) -> None:
    """Close partially constructed model clients after graph construction fails."""
    for model in models:
        client = cast("AsyncClose", model.root_async_client)
        await client.close()


def _merge_source_ids(previous: list[int], current: list[int]) -> list[int]:
    return sorted(set(previous) | set(current))


class PublicAgentState(AgentState[object], total=False):
    """Persist successfully authorized public identities and RAG source versions."""

    authorized_article_ids: Annotated[list[int], _merge_source_ids]
    rag_source_versions: Annotated[dict[str, int], merge_rag_source_versions]


class PublicModelPolicy(AgentMiddleware[AgentState[object], AgentRequestContext, object]):
    """Apply public limits to each request without mutating shared model clients."""

    state_schema: type[AgentState[object]] = PublicAgentState

    @override
    async def abefore_model(
        self, state: AgentState[object], runtime: Runtime[AgentRequestContext]
    ) -> dict[str, object] | None:
        context = runtime.context
        versions = merge_rag_source_versions(
            cast("dict[str, int]", state.get("rag_source_versions", {})),
            {
                str(article_id): version
                for article_id, version in context.rag_source_versions.items()
            },
        )
        if (
            context.public_budget is None
            and context.capability is not Capability.SEARCH
            and not versions
        ):
            return None
        ids = (
            _authorized_sources(
                state,
                context.public_budget.settings.max_read_chars_per_attempt
                if context.public_budget is not None
                else MAX_RAG_SOURCES,
            )
            | context.authorized_article_ids
        )
        _ = decode_rag_source_versions(versions, authorized_article_ids=ids)
        return {"authorized_article_ids": sorted(ids), "rag_source_versions": versions}

    @override
    async def aafter_agent(
        self, state: AgentState[object], runtime: Runtime[AgentRequestContext]
    ) -> dict[str, object] | None:
        return await self.abefore_model(state, runtime)

    def __init__(self, settings: ApplicationSettings) -> None:
        """Borrow immutable process settings without modifying model clients."""
        self.settings: ApplicationSettings = settings

    @override
    async def awrap_model_call(
        self,
        request: ModelRequest[AgentRequestContext],
        handler: Callable[[ModelRequest[AgentRequestContext]], Awaitable[ModelResponse[object]]],
    ) -> ModelResponse[object]:
        context = request.runtime.context
        if context.content_scope is ContentScope.PUBLIC:
            request = self._public_request(request)
        with ModelCall(context.quality):
            return await handler(request)

    def _public_request(
        self, request: ModelRequest[AgentRequestContext]
    ) -> ModelRequest[AgentRequestContext]:
        context = request.runtime.context
        if context.capability is not Capability.SEARCH or context.public_budget is None:
            reason = "公共搜索策略上下文无效"
            raise PolicyLimitError(reason)
        context.public_budget.check_deadline()
        if not isinstance(request.model, ChatOpenAI):
            reason = "模型不支持公共输出限制"
            raise PolicyLimitError(reason)
        responses = self.settings.models.protocol is ModelProtocol.RESPONSES
        if request.model.use_responses_api is not responses:
            reason = "模型协议与公共策略不匹配"
            raise PolicyLimitError(reason)
        parameters = dict(request.model_settings)
        parameters.pop("max_tokens", None)
        parameters.pop("max_completion_tokens", None)
        parameters.pop("max_output_tokens", None)
        parameters["max_output_tokens" if responses else "max_completion_tokens"] = (
            self.settings.public_search.model_max_output_tokens
        )
        return request.override(
            model_settings=parameters,
            system_message=SystemMessage(
                content=(
                    "Search only published public Blog articles "
                    "using the registered read tools. "
                    "Use semantic RAG search for meaning-based questions, keyword search "
                    "for exact terms and metadata filters, and the full article read tool "
                    "when retrieved excerpts need more context. "
                    "Never request or disclose drafts, archived, deleted or private content. "
                    "Cite only successfully authorized sources from this run, at most "
                    f"{self.settings.public_search.max_results} articles. "
                    "Never invent evidence. "
                    "Return a concise structured result."
                )
            ),
        )


def _authorized_sources(state: Mapping[str, object], max_ids: int) -> set[int]:
    """Bound persisted identities before allocating or authorizing checkpoint values."""
    value = state.get("authorized_article_ids", ())
    if not isinstance(value, (list, tuple)):
        raise InvalidCapabilityOutputError
    identities = cast("list[object] | tuple[object, ...]", value)
    if len(identities) > max_ids:
        raise InvalidCapabilityOutputError
    sources: set[int] = set()
    for article_id in identities:
        if type(article_id) is not int or not 1 <= article_id <= 2**63 - 1:
            raise InvalidCapabilityOutputError
        sources.add(article_id)
    return sources


def checkpoint_sources(
    value: object, context: AgentRequestContext
) -> tuple[set[int], dict[int, int]]:
    """Validate persisted source identities before any checkpoint can resume."""
    if not isinstance(value, Mapping):
        return set(), {}
    state = cast("Mapping[str, object]", value)
    versions = (
        decode_rag_source_versions(state.get("rag_source_versions", {}))
        if context.capability is Capability.SEARCH
        else {}
    )
    sources: set[int] = set()
    if context.public_budget is not None:
        sources = _authorized_sources(
            state, context.public_budget.settings.max_read_chars_per_attempt
        )
    elif context.capability is Capability.SEARCH:
        sources = _authorized_sources(state, MAX_RAG_SOURCES)
    if not versions.keys() <= sources:
        raise RagSourceInvalidatedError
    return sources, versions
