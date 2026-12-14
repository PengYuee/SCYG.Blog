"""Authorize each read against the server recipe, never checkpoint permissions."""

from collections.abc import Awaitable, Callable, Mapping
from typing import Protocol, cast, override

from langchain.agents.middleware import AgentMiddleware
from langchain.agents.middleware.types import AgentState
from langchain_core.messages import ToolMessage
from langchain_core.tools import BaseTool
from langgraph.prebuilt import ToolRuntime
from langgraph.prebuilt.tool_node import ToolCallRequest
from langgraph.types import Command
from pydantic import ValidationError

from scyg_agent.adapters.blog_grpc.contracts import ArticleResult
from scyg_agent.domain.runs import RunId, UserId
from scyg_agent.domain.runs.errors import InvalidIdentifierError

from .context import AgentRequestContext, Quality
from .contracts import Capability
from .recipes import AgentRecipe, RecipeRegistry
from .tool_catalog import READ_TOOL_CATALOG, ReadToolName, ToolAccessDeniedError
from .tool_schemas import ReadTool

PUBLISHED_ARTICLE_STATUS = 2


class _RuntimeView(Protocol):
    """Project only the injected SDK fields needed for authorization."""

    @property
    def context(self) -> object:
        """Return the injected runtime context."""
        ...

    @property
    def config(self) -> Mapping[str, object]:
        """Return the SDK execution config."""
        ...

    @property
    def tool_call_id(self) -> object:
        """Return the injected call identity."""
        ...


class _ToolRequestView(Protocol):
    """Keep the SDK request's dynamic fields at the authorization boundary."""

    @property
    def tool_call(self) -> Mapping[str, object]:
        """Return the raw model call before SDK argument injection."""
        ...

    @property
    def runtime(self) -> object:
        """Return the SDK runtime."""
        ...

    @property
    def tool(self) -> BaseTool | None:
        """Return the actual registered tool instance."""
        ...


class ReadAuthorization(AgentMiddleware[AgentState[object], AgentRequestContext, object]):
    """Reject invalid calls before injection and checkpoint only authorized evidence."""

    _registry: RecipeRegistry
    _tools: Mapping[ReadToolName, BaseTool]

    def __init__(self, registry: RecipeRegistry, tools: Mapping[ReadToolName, BaseTool]) -> None:
        """Bind the server registry and the exact SDK tool instances."""
        self._registry = registry
        self._tools = tools

    def tools_for(self, recipe: AgentRecipe) -> tuple[BaseTool, ...]:
        """Return only the tools allowed by a registry-owned recipe."""
        if self._registry.resolve(recipe.recipe_id, recipe.version) is not recipe:
            raise ToolAccessDeniedError
        if any(
            type(name) is not ReadToolName or name not in READ_TOOL_CATALOG
            for name in recipe.tool_names
        ):
            raise ToolAccessDeniedError
        return tuple(self._tools[name] for name in recipe.tool_names)

    def validate_tool_call(self, request: object) -> AgentRequestContext:
        """Validate a raw SDK request, including a restored unregistered call."""
        if not isinstance(request, ToolCallRequest):
            raise ToolAccessDeniedError
        incoming = cast("_ToolRequestView", request)
        raw_name = incoming.tool_call.get("name")
        if not isinstance(raw_name, str):
            raise ToolAccessDeniedError
        try:
            name = ReadToolName(raw_name)
        except ValueError:
            raise ToolAccessDeniedError from None
        context = self.authorize_runtime(name, incoming.runtime)
        runtime = cast("_RuntimeView", incoming.runtime)
        if incoming.tool_call.get("id") != runtime.tool_call_id:
            raise ToolAccessDeniedError
        tool = self._tools.get(name)
        if not isinstance(tool, ReadTool) or incoming.tool is not tool:
            raise ToolAccessDeniedError
        try:
            _ = tool.tool_call_schema.model_validate(incoming.tool_call.get("args"))
        except ValidationError:
            raise ToolAccessDeniedError from None
        return context

    def authorize_runtime(self, name: ReadToolName, runtime_object: object) -> AgentRequestContext:
        """Check the injected runtime, not state or model arguments."""
        if not isinstance(runtime_object, ToolRuntime):
            raise ToolAccessDeniedError
        runtime = cast("_RuntimeView", runtime_object)
        context = runtime.context
        if not isinstance(context, AgentRequestContext) or type(context) is not AgentRequestContext:
            raise ToolAccessDeniedError
        try:
            run_id = RunId(context.run_id)
            owner = UserId(context.owner_user_id.value)
        except (InvalidIdentifierError, ValueError, TypeError, AttributeError):
            raise ToolAccessDeniedError from None
        recipe = self._registry.resolve(context.recipe_id, context.recipe_version)
        configurable = runtime.config.get("configurable")
        if not isinstance(configurable, Mapping):
            raise ToolAccessDeniedError
        thread_id = cast("Mapping[str, object]", configurable).get("thread_id")
        call_id = runtime.tool_call_id
        if (
            type(cast("object", context.owner_user_id)) is not UserId
            or owner != context.owner_user_id
            or type(cast("object", context.quality)) is not Quality
            or recipe is None
            or recipe.capability is not context.capability
            or recipe.model_tier != context.quality.value
            or name not in READ_TOOL_CATALOG
            or name not in recipe.tool_names
            or thread_id != str(run_id)
            or not isinstance(call_id, str)
            or not call_id.strip()
        ):
            raise ToolAccessDeniedError
        return context

    def authorize_fixed_context(self, context: AgentRequestContext, name: ReadToolName) -> None:
        """Authorize an application node without fabricating an SDK runtime."""
        recipe = self._registry.resolve(context.recipe_id, context.recipe_version)
        if (
            type(context) is not AgentRequestContext
            or recipe is None
            or recipe.capability is not context.capability
            or name not in recipe.tool_names
        ):
            raise ToolAccessDeniedError
        _ = RunId(context.run_id)
        _ = UserId(context.owner_user_id.value)

    @override
    async def awrap_tool_call(
        self,
        request: ToolCallRequest,
        handler: Callable[[ToolCallRequest], Awaitable[ToolMessage | Command[object]]],
    ) -> ToolMessage | Command[object]:
        """Validate before execution and preserve evidence added by the handler."""
        context = self.validate_tool_call(request)
        result = await handler(request)
        if (
            context.public_budget is not None or context.capability is Capability.SEARCH
        ) and isinstance(result, ToolMessage):
            return Command(
                update={
                    "messages": [result],
                    "authorized_article_ids": sorted(context.authorized_article_ids),
                    "rag_source_versions": {
                        str(key): value for key, value in context.rag_source_versions.items()
                    },
                }
            )
        return result


def authorize_result(
    context: AgentRequestContext, payload: object, articles: tuple[ArticleResult, ...]
) -> None:
    """Reject whole unauthorized or over-budget results before recording evidence."""
    if context.public_budget is not None:
        for article in articles:
            if article.status != PUBLISHED_ARTICLE_STATUS:
                raise ToolAccessDeniedError
        context.public_budget.authorize_result(payload)
    context.authorized_article_ids.update(int(article.article_id) for article in articles)
