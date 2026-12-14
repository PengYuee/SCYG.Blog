"""Shared asynchronous graph contract and LangGraph adapter."""

from __future__ import annotations

from dataclasses import dataclass
from typing import TYPE_CHECKING, Generic, Protocol, cast

from langgraph.types import Command
from langgraph.typing import InputT, OutputT, StateT

from .input import InvalidAgentInputError

if TYPE_CHECKING:
    from langchain_core.runnables import RunnableConfig
    from langgraph.graph.state import CompiledStateGraph
    from langgraph.types import StateSnapshot

    from .context import AgentRequestContext
    from .recipes import AgentRecipe


class AgentGraph(Protocol):
    """Expose only the asynchronous invocation surface used by the Runner."""

    async def ainvoke(
        self, payload: object, config: object, *, context: AgentRequestContext
    ) -> object:
        """Execute one graph invocation and return its raw state."""
        ...

    async def aget_state(self, config: object) -> StateSnapshot:
        """Read pending interrupts from the same persisted thread."""
        ...


@dataclass(frozen=True, slots=True)
class SDKAgentGraph(Generic[StateT, InputT, OutputT]):  # noqa: UP046 - 复用 SDK 公开 TypeVar 和默认值以免复制私有状态边界
    """Adapt runner objects to the SDK's actual mapping and command inputs."""

    graph: CompiledStateGraph[StateT, AgentRequestContext, InputT, OutputT]

    async def ainvoke(
        self, payload: object, config: object, *, context: AgentRequestContext
    ) -> object:
        """Validate the runner input shape and invoke the compiled graph."""
        if payload is not None and not isinstance(payload, (dict, Command)):
            raise InvalidAgentInputError
        # SDK v1 output is dynamic; the runner validates its concrete output schema.
        return await self.graph.ainvoke(
            cast("InputT | Command[object] | None", payload),
            cast("RunnableConfig", config),
            context=context,
        )

    async def aget_state(self, config: object) -> StateSnapshot:
        """Read a checkpoint using the runner's generated configuration."""
        return await self.graph.aget_state(cast("RunnableConfig", config))


@dataclass(frozen=True, slots=True)
class RecipeGraph:
    """Bind one server-owned Recipe to one precompiled graph."""

    recipe: AgentRecipe
    graph: AgentGraph
