"""Author keyword evidence persists before the first semantic call on resume."""

from dataclasses import replace
from typing import cast

import pytest
from langchain_core.messages import AIMessage, ToolMessage
from langgraph.checkpoint.memory import InMemorySaver
from langgraph.graph import END, START, StateGraph
from langgraph.prebuilt import ToolNode
from langgraph.runtime import Runtime

from scyg_agent.agents.context import AgentRequestContext
from scyg_agent.agents.contracts import ArticleEvidence, SearchResponse
from scyg_agent.agents.graph_types import RecipeGraph, SDKAgentGraph
from scyg_agent.agents.model_policy import PublicAgentState
from scyg_agent.agents.production import AgentRunnerConfig, LangChainAgentRunner
from scyg_agent.agents.rag_search import RagSearch
from scyg_agent.agents.recipes import default_recipe_registry
from scyg_agent.agents.runner import AgentSucceeded
from scyg_agent.agents.tool_gateway import BlogReadGateway
from scyg_agent.domain.runs import ContentScope
from scyg_agent.rag_search_settings import RagSearchSettings
from tests.adapters.database.scripted_session_support import FakeResult, ScriptedSession, session
from tests.worker.test_executor import RUN_ID, lease, running_run

from .test_production import Sessions, active_record
from .test_public_recovery import SearchInputs
from .test_rag_search import Blog, Vectors, hit
from .test_tool_gateway import CONFIG, Guard, SeededBlog, context, message


@pytest.fixture
def anyio_backend() -> str:
    return "asyncio"


@pytest.mark.anyio
async def test_author_keyword_tool_checkpoints_ids_before_any_rag_source() -> None:
    registry = default_recipe_registry()
    gateway = BlogReadGateway(SeededBlog(), registry)
    builder = StateGraph(PublicAgentState, context_schema=AgentRequestContext)
    _ = builder.add_node(
        "tools",
        ToolNode(
            gateway.tools_for(registry.recipes[0]),
            handle_tool_errors=False,
            awrap_tool_call=gateway.middleware.awrap_tool_call,
        ),
    )
    _ = builder.add_edge(START, "tools")
    _ = builder.add_edge("tools", END)
    graph = builder.compile(checkpointer=InMemorySaver())
    _ = await graph.ainvoke(
        {"messages": [message("search_articles", {"query": "keyword"})]},
        CONFIG,
        context=context(Guard()),
    )
    saved = await graph.aget_state(CONFIG)
    values = cast("dict[str, object]", saved.values)
    assert values["authorized_article_ids"] == [1]
    assert values.get("rag_source_versions", {}) == {}


@pytest.mark.anyio
async def test_author_resume_can_cite_keyword_evidence_before_the_first_rag_result(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    # Given a checkpoint after keyword evidence but before any successful RAG tool.
    registry = default_recipe_registry()
    recipe = registry.recipes[0]
    gateway = BlogReadGateway(
        Blog(), registry, RagSearch(Vectors((hit(),)), RagSearchSettings(), "current")
    )

    async def seed(_state: PublicAgentState) -> dict[str, object]:
        return {}

    async def finish(
        _state: PublicAgentState, runtime: Runtime[AgentRequestContext]
    ) -> dict[str, object]:
        assert runtime.context.rag_source_versions == {1: 1}
        return {
            "structured_response": SearchResponse(
                query="Published only",
                conclusion="Both authorized sources",
                articles=tuple(
                    ArticleEvidence(
                        article_id=key,
                        title="Source",
                        visibility="published",
                        evidence="Authorized source",
                    )
                    for key in (1, 2)
                ),
            )
        }

    builder = StateGraph(PublicAgentState, context_schema=AgentRequestContext)
    _ = builder.add_node("seed", seed)
    _ = builder.add_node(
        "tools",
        ToolNode(
            gateway.tools_for(recipe),
            handle_tool_errors=False,
            awrap_tool_call=gateway.middleware.awrap_tool_call,
        ),
    )
    _ = builder.add_node("finish", finish)
    _ = builder.add_edge(START, "seed")
    _ = builder.add_edge("seed", "tools")
    _ = builder.add_edge("tools", "finish")
    _ = builder.add_edge("finish", END)
    graph = builder.compile(checkpointer=InMemorySaver())
    _ = await graph.aupdate_state(
        {"configurable": {"thread_id": str(RUN_ID)}},
        {
            "authorized_article_ids": [2],
            "rag_source_versions": {},
            "messages": [
                ToolMessage(content="prior authorized keyword article 2", tool_call_id="keyword"),
                AIMessage(
                    content="",
                    tool_calls=[
                        {
                            "name": "rag_search_articles",
                            "args": {"query": "semantic"},
                            "id": "rag_new",
                        }
                    ],
                ),
            ],
        },
        as_node="seed",
    )
    script = ScriptedSession([FakeResult(active_record()) for _ in range(4)])
    runner = LangChainAgentRunner(
        AgentRunnerConfig(
            SearchInputs(),
            registry,
            tuple(RecipeGraph(item, SDKAgentGraph(graph)) for item in registry.recipes),
            Sessions(session(monkeypatch, script)).factory(),
            gateway=gateway,
        )
    )
    # When the resumed graph obtains its first semantic source and cites both.
    outcome = await runner.execute(
        replace(running_run(), content_scope=ContentScope.AUTHOR), lease()
    )
    # Then pre-checkpoint keyword IDs remain authorized.
    assert isinstance(outcome, AgentSucceeded)
