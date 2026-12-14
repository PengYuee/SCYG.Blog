"""Semantic reads share existing attempt limits and preserve explicit failures."""

from collections.abc import Awaitable, Callable
from dataclasses import replace
from typing import cast

import anyio
import pytest
from langgraph.graph import END, START, StateGraph
from langgraph.prebuilt import ToolNode

from scyg_agent.adapters.blog_grpc.contracts import ArticleResult, BlogFailure, FailureKind
from scyg_agent.agents.context import AgentRequestContext
from scyg_agent.agents.model_policy import PublicAgentState
from scyg_agent.agents.public_policy import PolicyLimitError
from scyg_agent.agents.rag_search import RagSearch
from scyg_agent.agents.rag_sources import RagSourceInvalidatedError
from scyg_agent.agents.recipes import default_recipe_registry
from scyg_agent.agents.tool_catalog import ReadToolName
from scyg_agent.agents.tool_gateway import BlogReadGateway
from scyg_agent.rag_search_settings import RagSearchSettings

from .test_rag_search import Blog, Vectors, hit, invoke, public_context
from .test_tool_gateway import CONFIG, article, message


@pytest.fixture
def anyio_backend() -> str:
    return "asyncio"


@pytest.mark.anyio
async def test_rag_character_limit_aborts_without_registering_sources() -> None:
    # Given a result larger than the existing cumulative read budget.
    blog, vectors, request = Blog(), Vectors((hit(),)), public_context(chars=1)
    # When the tool tries to expose it.
    with pytest.raises(PolicyLimitError):
        _ = await invoke(blog, vectors, request)
    # Then no ID/version can authorize a final citation.
    assert not request.authorized_article_ids
    assert not request.rag_source_versions
    assert len(blog.calls) == 1


@pytest.mark.anyio
async def test_exhausted_tool_budget_prevents_embedding_and_source_reads() -> None:
    blog, vectors, request = Blog(), Vectors((hit(),)), public_context(calls=1)
    assert request.public_budget is not None
    request.public_budget.reserve_tool()
    with pytest.raises(PolicyLimitError):
        _ = await invoke(blog, vectors, request)
    assert vectors.calls == 0
    assert not blog.calls


@pytest.mark.anyio
@pytest.mark.parametrize("failed", [False, True])
async def test_query_serialization_cannot_exceed_the_per_result_cap(*, failed: bool) -> None:
    blog, vectors, request = Blog(), Vectors(()), public_context()
    vectors.fail = failed
    with pytest.raises(PolicyLimitError):
        _ = await invoke(
            blog,
            vectors,
            request,
            args={"query": "x" * 500},
            settings=RagSearchSettings(result_max_chars=256),
        )
    assert not request.rag_source_versions
    assert not request.authorized_article_ids


@pytest.mark.anyio
@pytest.mark.parametrize("dependency", ["embedding", "blog"])
async def test_dependency_failure_is_unavailable_not_successful_empty(dependency: str) -> None:
    blog, vectors, request = Blog(), Vectors((hit(),)), public_context()
    if dependency == "embedding":
        vectors.fail = True
    else:
        blog.failure = BlogFailure(FailureKind.UNAVAILABLE, retryable=True)
    payload = await invoke(blog, vectors, request)
    assert payload["status"] == "unavailable"
    assert not request.authorized_article_ids
    assert not request.rag_source_versions
    assert request.public_budget is not None
    assert request.public_budget.tool_calls == 1
    assert request.public_budget.read_chars > 0


@pytest.mark.anyio
async def test_candidate_and_serialized_result_caps_apply_before_exposure() -> None:
    blog = Blog()
    vectors = Vectors(tuple(hit(key) for key in range(1, 10)))
    request = public_context()
    payload = await invoke(
        blog,
        vectors,
        request,
        settings=RagSearchSettings(max_candidates=2, snippet_max_chars=20, result_max_chars=256),
    )
    assert len(blog.calls) == 2
    assert len(cast("list[object]", payload["articles"])) <= 1
    assert request.public_budget is not None
    assert request.public_budget.read_chars <= 256


@pytest.mark.anyio
async def test_changed_version_within_attempt_rejects_old_model_evidence() -> None:
    blog, vectors, request = Blog(), Vectors((hit(version=2),)), public_context()
    blog.versions[1] = 2
    request.rag_source_versions[1] = 1
    request.authorized_article_ids.add(1)
    with pytest.raises(RagSourceInvalidatedError):
        _ = await invoke(blog, vectors, request)
    assert request.rag_source_versions == {1: 1}


@pytest.mark.anyio
async def test_source_registration_rechecks_versions_after_later_candidate_reads() -> None:
    # Given a second tool registering a newer source while this call reads another candidate.
    request = public_context()

    async def read(article_id: int) -> ArticleResult:
        if article_id == 2:
            request.rag_source_versions[1] = 2
            request.authorized_article_ids.add(1)
        return replace(article(article_id), status=2)

    rag = RagSearch(Vectors((hit(), hit(2))), RagSearchSettings(), "current")
    # When the older call attempts to register its complete result.
    with pytest.raises(RagSourceInvalidatedError):
        _ = await rag.search("semantic", 5, request, read)
    # Then it cannot overwrite the already exposed newer source version.
    assert request.rag_source_versions == {1: 2}
    assert request.authorized_article_ids == {1}
    assert request.public_budget is not None
    assert request.public_budget.read_chars == 0


class BlockingFallback:
    async def dispatch[T](self, start: Callable[[], Awaitable[T]]) -> T:
        _ = start
        await anyio.Event().wait()
        message = "unreachable"
        raise AssertionError(message)


@pytest.mark.anyio
async def test_failed_dependency_fallback_stays_inside_whole_tool_timeout() -> None:
    # Given an immediate dependency failure and a blocked fallback lease check.
    vectors = Vectors(())
    vectors.fail = True
    request = replace(public_context(), execution_guard=BlockingFallback())
    # When the configured tool time is exhausted, not merely the retrieval phase.
    with anyio.fail_after(5), pytest.raises(PolicyLimitError):
        _ = await invoke(Blog(), vectors, request, settings=RagSearchSettings(timeout_seconds=1))
    # Then the failure envelope has not spent an extra model-visible read.
    assert request.public_budget is not None
    assert request.public_budget.read_chars == 0


@pytest.mark.anyio
async def test_unconfigured_rag_still_enforces_its_configured_result_cap() -> None:
    registry = default_recipe_registry()
    gateway = BlogReadGateway(
        Blog(), registry, rag_settings=RagSearchSettings(result_max_chars=256)
    )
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
    request = public_context()
    with pytest.raises(PolicyLimitError):
        _ = await builder.compile().ainvoke(
            {"messages": [message("rag_search_articles", {"query": "x" * 500})]},
            CONFIG,
            context=request,
        )
    assert request.public_budget is not None
    assert request.public_budget.read_chars == 0


def test_writing_does_not_acquire_semantic_tool_by_enum_growth() -> None:
    recipes = default_recipe_registry().recipes
    search, writing = recipes[0], recipes[1]
    assert ReadToolName.RAG_SEARCH_ARTICLES in search.tool_names
    assert writing.tool_names == (ReadToolName.SEARCH_ARTICLES, ReadToolName.GET_ARTICLE)
