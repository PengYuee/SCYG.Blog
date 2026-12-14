"""Real SDK tool calls exercise semantic authorization and bounded evidence."""

import json
from dataclasses import replace
from datetime import UTC, datetime, timedelta
from typing import cast, override

import pytest
from langchain_core.messages import ToolMessage
from langgraph.graph import END, START, StateGraph
from langgraph.prebuilt import ToolNode
from pydantic import TypeAdapter

from scyg_agent.adapters.blog_grpc.contracts import (
    ArticleSucceeded,
    BlogCommand,
    BlogFailure,
    BlogResult,
    FailureKind,
    GetArticle,
    RpcDispatch,
)
from scyg_agent.adapters.embedding import EmbeddingError, EmbeddingFailureKind
from scyg_agent.adapters.vector_models import VectorHit
from scyg_agent.adapters.vector_store import VectorDispatch
from scyg_agent.agents.context import AgentRequestContext
from scyg_agent.agents.model_policy import PublicAgentState
from scyg_agent.agents.public_policy import PublicAttemptBudget
from scyg_agent.agents.rag_search import RagSearch
from scyg_agent.agents.recipes import default_recipe_registry
from scyg_agent.agents.tool_gateway import BlogReadGateway, ToolAccessDeniedError
from scyg_agent.config import PublicSearchSettings
from scyg_agent.domain.runs import ContentScope
from scyg_agent.rag_search_settings import RagSearchSettings

from .test_tool_gateway import CONFIG, Guard, SeededBlog, article, context, message


@pytest.fixture
def anyio_backend() -> str:
    return "asyncio"


def hit(article_id: int = 1, *, version: int = 1, status: int = 2) -> VectorHit:
    return VectorHit(
        collection="isolated",
        article_id=article_id,
        source_version=version,
        title="obsolete title",
        ordinal=0,
        section="章节",
        text="正文证据" * 500,
        score=0.8,
        status=status,
        index_fingerprint="current",
    )


class Vectors:
    def __init__(self, hits: tuple[VectorHit, ...]) -> None:
        self.hits: tuple[VectorHit, ...] = hits
        self.published_only: bool = False
        self.fingerprint: str | None = None
        self.calls: int = 0
        self.fail: bool = False

    async def search(
        self,
        query: str,
        limit: int = 5,
        *,
        published_only: bool = False,
        index_fingerprint: str | None = None,
        dispatch: VectorDispatch | None = None,
    ) -> tuple[VectorHit, ...]:
        self.calls += 1
        assert query.strip()
        assert dispatch is not None
        self.published_only, self.fingerprint = published_only, index_fingerprint
        if self.fail:
            raise EmbeddingError(EmbeddingFailureKind.PROVIDER)
        return self.hits[:limit]


class Blog(SeededBlog):
    def __init__(self) -> None:
        super().__init__()
        self.statuses: dict[int, int] = {}
        self.versions: dict[int, int] = {}
        self.missing: set[int] = set()

    @override
    async def invoke(
        self, tool_name: str, version: str, command: BlogCommand, *, dispatch: RpcDispatch
    ) -> BlogResult:
        assert tool_name == "get_article"
        assert isinstance(command, GetArticle)

        async def response() -> BlogResult:
            self.calls.append((tool_name, command))
            if self.failure is not None:
                return self.failure
            key = int(command.article_id)
            if key in self.missing:
                return BlogFailure(FailureKind.NOT_FOUND, retryable=False)
            return ArticleSucceeded(
                replace(
                    article(key),
                    title=f"current {key}",
                    status=self.statuses.get(key, 2),
                    version=self.versions.get(key, 1),
                    content="internal full body" * 10_000,
                )
            )

        result = await dispatch(response)
        assert isinstance(result, (ArticleSucceeded, BlogFailure))
        return result


async def invoke(
    blog: Blog,
    vectors: Vectors,
    request_context: AgentRequestContext,
    *,
    args: dict[str, object] | None = None,
    settings: RagSearchSettings | None = None,
) -> dict[str, object]:
    registry = default_recipe_registry()
    recipe = registry.resolve(request_context.recipe_id, "v1")
    assert recipe is not None
    gateway = BlogReadGateway(
        blog, registry, RagSearch(vectors, settings or RagSearchSettings(), "current")
    )
    builder = StateGraph(PublicAgentState, context_schema=AgentRequestContext)
    _ = builder.add_node(
        "tools",
        ToolNode(
            gateway.tools_for(recipe),
            handle_tool_errors=False,
            awrap_tool_call=gateway.middleware.awrap_tool_call,
        ),
    )
    _ = builder.add_edge(START, "tools")
    _ = builder.add_edge("tools", END)
    raw = await builder.compile().ainvoke(
        {"messages": [message("rag_search_articles", args or {"query": "口语问题"})]},
        CONFIG,
        context=request_context,
    )
    result = cast("PublicAgentState", raw)
    tool = result["messages"][-1]
    assert isinstance(tool, ToolMessage)
    assert isinstance(tool.content, str)
    payload = TypeAdapter(dict[str, object]).validate_json(tool.content)
    assert result.get("rag_source_versions", {}) == {
        str(key): value for key, value in request_context.rag_source_versions.items()
    }
    return payload


def public_context(*, chars: int = 24_000, calls: int = 6) -> AgentRequestContext:
    return replace(
        context(Guard()),
        content_scope=ContentScope.PUBLIC,
        public_budget=PublicAttemptBudget(
            PublicSearchSettings(
                max_read_chars_per_attempt=chars, max_tool_calls_per_attempt=calls
            ),
            datetime.now(UTC) + timedelta(minutes=1),
        ),
    )


@pytest.mark.anyio
async def test_rag_groups_current_fragments_and_charges_only_exposed_result() -> None:
    # Given several hits for one article and a source body too large for the public budget.
    blog = Blog()
    vectors = Vectors((hit(), hit().model_copy(update={"ordinal": 1}), hit()))
    request = public_context()
    # When the real SDK dispatches the tool.
    payload = await invoke(blog, vectors, request)
    # Then only two bounded fragments, current metadata and their provenance are exposed.
    assert payload["status"] == "ok"
    items = cast("list[dict[str, object]]", payload["articles"])
    assert len(items) == 1
    assert items[0]["title"] == "current 1"
    snippets = cast("list[dict[str, object]]", items[0]["snippets"])
    assert len(snippets) == 2
    assert len(str(snippets[0]["text"])) == 800
    assert request.authorized_article_ids == {1}
    assert request.rag_source_versions == {1: 1}
    assert vectors.published_only
    assert vectors.fingerprint == "current"
    assert request.public_budget is not None
    assert request.public_budget.tool_calls == 1
    assert request.public_budget.read_chars == len(json.dumps(payload, ensure_ascii=False))
    assert len(blog.calls) == 1
    command = blog.calls[0][1]
    assert isinstance(command, GetArticle)
    assert command.content_scope is ContentScope.PUBLIC


@pytest.mark.anyio
@pytest.mark.parametrize("case", ["deleted", "private", "stale", "wrong_index"])
async def test_ineligible_fragments_never_register_as_evidence(case: str) -> None:
    blog = Blog()
    vectors = Vectors((hit(),))
    request = public_context()
    if case == "deleted":
        blog.missing.add(1)
    elif case == "private":
        blog.statuses[1] = 1
    elif case == "stale":
        blog.versions[1] = 2
    else:
        vectors.hits = (hit().model_copy(update={"index_fingerprint": "old"}),)
    payload = await invoke(blog, vectors, request)
    assert payload["status"] == "no_matches"
    assert payload["articles"] == []
    assert not request.authorized_article_ids
    assert not request.rag_source_versions


@pytest.mark.anyio
async def test_author_scope_reads_current_drafts_with_frozen_result_bound() -> None:
    blog = Blog()
    blog.statuses = {1: 1, 2: 1}
    vectors = Vectors((hit(status=1), hit(2, status=1)))
    request = replace(context(Guard()), search_max_results=1)
    payload = await invoke(blog, vectors, request, args={"query": "正文", "max_results": 5})
    assert len(cast("list[object]", payload["articles"])) == 1
    assert request.rag_source_versions == {1: 1}
    assert not vectors.published_only
    command = blog.calls[0][1]
    assert isinstance(command, GetArticle)
    assert command.content_scope is ContentScope.AUTHOR


@pytest.mark.anyio
@pytest.mark.parametrize("args", [{"query": " "}, {"query": "x", "content_scope": "author"}])
async def test_model_cannot_supply_scope_or_empty_queries(args: dict[str, object]) -> None:
    blog, vectors = Blog(), Vectors((hit(),))
    with pytest.raises(ToolAccessDeniedError):
        _ = await invoke(blog, vectors, public_context(), args=args)
    assert not blog.calls
    assert vectors.calls == 0
