"""Compile production recipe graphs and assemble the LangChain runner."""

from __future__ import annotations

from typing import TYPE_CHECKING

from langchain.agents import (
    create_agent,  # pyright: ignore[reportUnknownVariableType]  # TYPE_IGNORE_OK - LangChain 动态工厂由本地 AgentGraph 协议收窄。
)

from scyg_agent.adapters.database.run_request_source import PostgreSQLRunInputSource

from .context import AgentRequestContext
from .contracts import Capability
from .graph_types import RecipeGraph, SDKAgentGraph
from .model_policy import PublicModelPolicy, close_models, create_models
from .production import AgentRunnerConfig, LangChainAgentRunner
from .recipes import default_recipe_registry
from .tool_gateway import BlogReadGateway
from .writing import WritingApproval, WritingGraph, prepared_writing_graph

if TYPE_CHECKING:
    from sqlalchemy.ext.asyncio import AsyncSession, async_sessionmaker

    from scyg_agent.adapters.langgraph.checkpointer import CheckpointStore
    from scyg_agent.config import ApplicationSettings

    from .graph_types import AgentGraph
    from .rag_search import RagSearch
    from .tool_gateway import BlogReadClient


async def create_langchain_agent_runner(
    settings: ApplicationSettings,
    sessions: async_sessionmaker[AsyncSession],
    checkpoints: CheckpointStore,
    blog: BlogReadClient,
    *,
    rag: RagSearch | None = None,
) -> LangChainAgentRunner:
    """Construct all four structured Agents against the shared checkpoint pool."""
    registry = default_recipe_registry()
    gateway = BlogReadGateway(blog, registry, rag, rag_settings=settings.rag_search)
    models = create_models(settings)
    try:
        async with checkpoints.saver() as saver:
            graphs_list: list[RecipeGraph] = []
            for recipe in registry.recipes:
                middleware = [gateway.middleware, PublicModelPolicy(settings)]
                graph: AgentGraph = SDKAgentGraph(
                    create_agent(
                        models[recipe.model_tier],
                        tools=[]
                        if recipe.capability is Capability.WRITE
                        else gateway.tools_for(recipe),
                        middleware=middleware
                        + ([WritingApproval()] if recipe.capability is Capability.WRITE else []),
                        context_schema=AgentRequestContext,
                        system_prompt=recipe.prompt,
                        response_format=recipe.output_schema,
                        checkpointer=saver,
                        name=f"scyg-{recipe.recipe_id.value}",
                    ),
                )
                if recipe.capability is Capability.WRITE:
                    generator = SDKAgentGraph(
                        create_agent(
                            models[recipe.model_tier],
                            tools=[],
                            middleware=middleware,
                            context_schema=AgentRequestContext,
                            system_prompt=recipe.prompt,
                            response_format=recipe.output_schema,
                        ),
                    )
                    graph = WritingGraph(graph, prepared_writing_graph(generator, gateway, saver))
                graphs_list.append(RecipeGraph(recipe, graph))
            graphs = tuple(graphs_list)
    except BaseException:  # noqa: RUF100  # noqa: BROAD_EXCEPT_OK - 构造失败时必须释放模型并原样传播取消。
        await close_models(tuple(models.values()))
        raise
    return LangChainAgentRunner(
        AgentRunnerConfig(
            PostgreSQLRunInputSource(sessions),
            registry,
            graphs,
            sessions,
            settings.public_search,
            gateway,
        ),
        tuple(models.values()),
    )
