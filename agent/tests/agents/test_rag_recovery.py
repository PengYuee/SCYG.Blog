"""RAG evidence versions survive real SDK checkpoints and fail closed on recovery."""

from dataclasses import replace
from datetime import UTC, datetime, timedelta
from typing import TYPE_CHECKING, cast, override

import pytest
from langgraph.checkpoint.memory import InMemorySaver
from langgraph.graph import END, START, StateGraph
from langgraph.runtime import Runtime

from scyg_agent.adapters.blog_grpc.contracts import (
    ArticleSucceeded,
    BlogCommand,
    BlogFailure,
    BlogResult,
    GetArticle,
    RpcDispatch,
)
from scyg_agent.adapters.blog_grpc.contracts import FailureKind as BlogFailureKind
from scyg_agent.agents import FailureKind, SearchResponse
from scyg_agent.agents.context import AgentRequestContext
from scyg_agent.agents.contracts import ArticleEvidence
from scyg_agent.agents.graph_types import RecipeGraph, SDKAgentGraph
from scyg_agent.agents.model_policy import PublicAgentState, PublicModelPolicy
from scyg_agent.agents.production import AgentRunnerConfig, LangChainAgentRunner
from scyg_agent.agents.rag_sources import (
    MAX_RAG_SOURCES,
    RagSourceInvalidatedError,
    decode_rag_source_versions,
    merge_rag_source_versions,
)
from scyg_agent.agents.recipes import default_recipe_registry
from scyg_agent.agents.runner import AgentFailed, AgentSucceeded
from scyg_agent.agents.tool_gateway import BlogReadGateway
from scyg_agent.config import load_settings
from scyg_agent.domain.runs import ContentScope
from tests.adapters.database.scripted_session_support import FakeResult, ScriptedSession, session
from tests.worker.test_executor import RUN_ID, lease, running_run

from .test_production import Sessions, active_record
from .test_public_recovery import SearchInputs
from .test_tool_gateway import Guard, SeededBlog, article, context

if TYPE_CHECKING:
    from langchain_core.runnables import RunnableConfig


@pytest.fixture
def anyio_backend() -> str:
    return "asyncio"


class VersionBlog(SeededBlog):
    def __init__(self, current_version: int | None) -> None:
        super().__init__()
        self.current_version: int | None = current_version

    @override
    async def invoke(
        self, tool_name: str, version: str, command: BlogCommand, *, dispatch: RpcDispatch
    ) -> BlogResult:
        assert version == "v1"
        assert isinstance(command, GetArticle)

        async def result() -> BlogResult:
            self.calls.append((tool_name, command))
            if self.current_version is None:
                return BlogFailure(BlogFailureKind.NOT_FOUND, retryable=False)
            return ArticleSucceeded(
                replace(article(command.article_id), version=self.current_version, status=2)
            )

        return cast("BlogResult", await dispatch(result))


@pytest.mark.anyio
@pytest.mark.parametrize("scope", [ContentScope.PUBLIC, ContentScope.AUTHOR])
@pytest.mark.parametrize("case", ["current", "mixed", "stale", "missing", "forged", "inconsistent"])
async def test_reclaimed_rag_checkpoint_reauthorizes_before_sdk_resume(
    monkeypatch: pytest.MonkeyPatch, scope: ContentScope, case: str
) -> None:
    registry = default_recipe_registry()
    version = None if case == "missing" else 8 if case == "stale" else 7
    expected_reads = 2 if case == "mixed" and scope is ContentScope.PUBLIC else 1
    blog = VersionBlog(version)
    gateway = BlogReadGateway(blog, registry)
    completed: list[AgentRequestContext] = []

    async def seed(_state: PublicAgentState) -> dict[str, object]:
        return {}

    async def finish(
        state: PublicAgentState, runtime: Runtime[AgentRequestContext]
    ) -> dict[str, object]:
        assert state.get("rag_source_versions") == {"1": 7}
        assert runtime.context.rag_source_versions == {1: 7}
        assert runtime.context.authorized_article_ids == ({1, 2} if case == "mixed" else {1})
        assert runtime.context.search_max_results == 5
        assert len(blog.calls) == expected_reads
        completed.append(runtime.context)
        return {
            "structured_response": SearchResponse(
                query="Published only",
                conclusion="Versioned evidence",
                articles=(
                    ArticleEvidence(
                        article_id=2 if case in {"forged", "mixed"} else 1,
                        title="Source",
                        visibility="published",
                        evidence="Versioned evidence",
                    ),
                ),
            )
        }

    builder = StateGraph(PublicAgentState, context_schema=AgentRequestContext)
    _ = builder.add_node("seed", seed)
    _ = builder.add_node("finish", finish)
    _ = builder.add_edge(START, "seed")
    _ = builder.add_edge("seed", "finish")
    _ = builder.add_edge("finish", END)
    graph = builder.compile(checkpointer=InMemorySaver())
    _ = await graph.aupdate_state(
        {"configurable": {"thread_id": str(RUN_ID)}},
        {
            "authorized_article_ids": []
            if case == "inconsistent"
            else [1, 2]
            if case == "mixed"
            else [1],
            "rag_source_versions": {"1": 7},
            "messages": [],
        },
        as_node="seed",
    )
    script = ScriptedSession([FakeResult(active_record()) for _ in range(4)])
    runner = LangChainAgentRunner(
        AgentRunnerConfig(
            SearchInputs(),
            registry,
            tuple(RecipeGraph(recipe, SDKAgentGraph(graph)) for recipe in registry.recipes),
            Sessions(session(monkeypatch, script)).factory(),
            gateway=gateway,
        )
    )
    run = replace(
        running_run(),
        content_scope=scope,
        public_execution_deadline=datetime.now(UTC) + timedelta(seconds=180)
        if scope is ContentScope.PUBLIC
        else None,
    )
    outcome = await runner.execute(run, lease())
    if case in {"current", "mixed"}:
        assert isinstance(outcome, AgentSucceeded)
        assert len(completed) == 1
        if scope is ContentScope.PUBLIC:
            budget = completed[0].public_budget
            assert budget is not None
            assert budget.tool_calls == 0
            assert budget.read_chars == 0
    elif case == "forged":
        assert isinstance(outcome, AgentFailed)
        assert outcome.failure.kind is FailureKind.RESULT_VALIDATION
        assert len(completed) == 1
    else:
        assert isinstance(outcome, AgentFailed)
        assert outcome.failure.kind is FailureKind.FORBIDDEN
        assert not completed
    assert len(blog.calls) == (0 if case == "inconsistent" else expected_reads)


@pytest.mark.anyio
async def test_author_policy_persists_rag_versions_without_public_budget(
    configured_environment: None,
) -> None:
    assert configured_environment is None
    policy = PublicModelPolicy(load_settings())

    async def persist(
        state: PublicAgentState, runtime: Runtime[AgentRequestContext]
    ) -> dict[str, object] | None:
        runtime.context.authorized_article_ids.add(1)
        runtime.context.rag_source_versions[1] = 7
        return await policy.aafter_agent(state, runtime)

    builder = StateGraph(PublicAgentState, context_schema=AgentRequestContext)
    _ = builder.add_node("persist", persist)
    _ = builder.add_edge(START, "persist")
    _ = builder.add_edge("persist", END)
    graph = builder.compile(checkpointer=InMemorySaver())
    request = context(Guard())
    config: RunnableConfig = {"configurable": {"thread_id": "author-rag-persistence"}}
    _ = await graph.ainvoke({"messages": []}, config, context=request)
    restored = await graph.aget_state(config)
    values = cast("dict[str, object]", restored.values)
    assert values["rag_source_versions"] == {"1": 7}
    assert values["authorized_article_ids"] == [1]
    assert request.public_budget is None


@pytest.mark.parametrize(
    "value",
    [
        None,
        [],
        {"01": 1},
        {"0": 1},
        {"-1": 1},
        {"1" * 20: 7},
        {"\uff11": 7},
        {"1": True},
        {"1": 0},
        {"1": "7"},
        {"1": 2**63},
        {str(2**63): 1},
        {1: 7},
        {str(index): 1 for index in range(1, MAX_RAG_SOURCES + 2)},
    ],
)
def test_checkpoint_source_parser_rejects_malformed_or_unbounded_maps(value: object) -> None:
    with pytest.raises(RagSourceInvalidatedError):
        _ = decode_rag_source_versions(value)


def test_checkpoint_source_parser_requires_authorized_ids() -> None:
    with pytest.raises(RagSourceInvalidatedError):
        _ = decode_rag_source_versions({"1": 7}, authorized_article_ids={2})
    assert decode_rag_source_versions({"1": 7}, authorized_article_ids={1}) == {1: 7}


@pytest.mark.anyio
@pytest.mark.parametrize("update", [{"1": 8}, {"01": 7}, {"1": True}])
async def test_sdk_source_reducer_rejects_invalid_checkpoint_versions(
    update: dict[str, int],
) -> None:
    async def keep(_state: PublicAgentState) -> dict[str, object]:
        return {}

    builder = StateGraph(PublicAgentState)
    _ = builder.add_node("keep", keep)
    _ = builder.add_edge(START, "keep")
    _ = builder.add_edge("keep", END)
    graph = builder.compile(checkpointer=InMemorySaver())
    config: RunnableConfig = {"configurable": {"thread_id": "rag-conflict"}}
    _ = await graph.aupdate_state(config, {"rag_source_versions": {"1": 7}}, as_node="keep")
    with pytest.raises(RagSourceInvalidatedError):
        _ = await graph.aupdate_state(config, {"rag_source_versions": update}, as_node="keep")
    assert merge_rag_source_versions({"1": 7}, {"1": 7, "2": 1}) == {"1": 7, "2": 1}


def test_source_reducer_bounds_the_merged_map() -> None:
    prior = {str(index): 1 for index in range(1, MAX_RAG_SOURCES + 1)}
    with pytest.raises(RagSourceInvalidatedError):
        _ = merge_rag_source_versions(prior, {str(MAX_RAG_SOURCES + 1): 1})
