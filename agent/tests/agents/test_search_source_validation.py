"""Empty semantic evidence cannot authorize invented author-search citations."""

from dataclasses import replace

import pytest
from langgraph.checkpoint.memory import InMemorySaver
from langgraph.graph import END, START, StateGraph
from langgraph.prebuilt import ToolNode

from scyg_agent.agents.context import AgentRequestContext
from scyg_agent.agents.contracts import ArticleEvidence, FailureKind, SearchResponse
from scyg_agent.agents.graph_types import RecipeGraph, SDKAgentGraph
from scyg_agent.agents.model_policy import PublicAgentState
from scyg_agent.agents.production import AgentRunnerConfig, LangChainAgentRunner
from scyg_agent.agents.rag_search import RagSearch
from scyg_agent.agents.recipes import default_recipe_registry
from scyg_agent.agents.runner import AgentFailed, AgentSucceeded
from scyg_agent.agents.tool_gateway import BlogReadGateway
from scyg_agent.domain.runs import ContentScope
from scyg_agent.rag_search_settings import RagSearchSettings
from tests.adapters.database.scripted_session_support import FakeResult, ScriptedSession, session
from tests.worker.test_executor import lease, running_run

from .test_production import Sessions, active_record
from .test_public_recovery import SearchInputs
from .test_rag_search import Blog, Vectors
from .test_tool_gateway import message


@pytest.fixture
def anyio_backend() -> str:
    return "asyncio"


@pytest.mark.anyio
@pytest.mark.parametrize("invented", [False, True])
async def test_author_search_validates_citations_after_an_empty_rag_result(
    monkeypatch: pytest.MonkeyPatch, *, invented: bool
) -> None:
    # Given an empty index response, with no authorized article or RAG version.
    registry = default_recipe_registry()
    gateway = BlogReadGateway(
        Blog(), registry, RagSearch(Vectors(()), RagSearchSettings(), "current")
    )

    async def prepare(_state: PublicAgentState) -> dict[str, object]:
        return {"messages": [message("rag_search_articles", {"query": "semantic"})]}

    async def finish(_state: PublicAgentState) -> dict[str, object]:
        return {
            "structured_response": SearchResponse(
                query="Published only",
                conclusion="No matching evidence",
                articles=(
                    ArticleEvidence(
                        article_id=9,
                        title="Invented",
                        visibility="published",
                        evidence="Not returned",
                    ),
                )
                if invented
                else (),
            )
        }

    builder = StateGraph(PublicAgentState, context_schema=AgentRequestContext)
    _ = builder.add_node("prepare", prepare)
    _ = builder.add_node(
        "tools",
        ToolNode(
            gateway.tools_for(registry.recipes[0]),
            handle_tool_errors=False,
            awrap_tool_call=gateway.middleware.awrap_tool_call,
        ),
    )
    _ = builder.add_node("finish", finish)
    _ = builder.add_edge(START, "prepare")
    _ = builder.add_edge("prepare", "tools")
    _ = builder.add_edge("tools", "finish")
    _ = builder.add_edge("finish", END)
    graph = builder.compile(checkpointer=InMemorySaver())
    script = ScriptedSession([FakeResult(active_record()) for _ in range(2)])
    runner = LangChainAgentRunner(
        AgentRunnerConfig(
            SearchInputs(),
            registry,
            tuple(RecipeGraph(item, SDKAgentGraph(graph)) for item in registry.recipes),
            Sessions(session(monkeypatch, script)).factory(),
            gateway=gateway,
        )
    )
    # When a graph returns either a genuine empty answer or an invented citation.
    result = await runner.execute(
        replace(running_run(), content_scope=ContentScope.AUTHOR), lease()
    )
    # Then empty success remains valid, but an unreturned ID cannot escape validation.
    if invented:
        assert isinstance(result, AgentFailed)
        assert result.failure.kind is FailureKind.RESULT_VALIDATION
    else:
        assert isinstance(result, AgentSucceeded)
