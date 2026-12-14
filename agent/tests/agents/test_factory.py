"""Exercise the production factory's wiring without database or provider connections."""

from __future__ import annotations

import json
from dataclasses import replace
from datetime import UTC, datetime, timedelta
from typing import TYPE_CHECKING, cast, override

import httpx
import pytest

from scyg_agent.adapters.blog_grpc.contracts import GetArticle
from scyg_agent.agents import (
    ApprovalRequest,
    Capability,
    ChatInput,
    ChatResponse,
    FailureKind,
    PolishInput,
    PolishResponse,
    SearchInput,
    SearchResponse,
    TextInputRequest,
    WritingInput,
)
from scyg_agent.agents.contracts import ArticleEvidence
from scyg_agent.agents.runner import AgentFailed, AgentSucceeded, AgentWaitingForApproval
from scyg_agent.config import PublicSearchSettings
from scyg_agent.domain.runs import ContentScope, Run
from tests.adapters.database.scripted_session_support import FakeResult
from tests.worker.test_executor import RUN_ID, lease, running_run

from .factory_support import FactoryHarness, OfflineProvider, frozen_input, reply
from .test_production import DRAFT, active_record
from .test_public_recovery import RecoveryBlog
from .test_tool_gateway import SeededBlog

if TYPE_CHECKING:
    from scyg_agent.adapters.blog_grpc.contracts import BlogCommand, BlogResult, RpcDispatch
    from scyg_agent.agents.contracts import CapabilityInput, CapabilityOutput


@pytest.fixture
def anyio_backend() -> str:
    return "asyncio"


@pytest.fixture
def harness(monkeypatch: pytest.MonkeyPatch) -> FactoryHarness:
    return FactoryHarness(monkeypatch)


def messages(call: dict[str, object], role: str) -> list[object]:
    return [
        message["content"]
        for message in cast("list[dict[str, object]]", call["messages"])
        if message["role"] == role
    ]


@pytest.mark.anyio
@pytest.mark.parametrize("prepared", [False, True], ids=["default", "opt-in"])
async def test_factory_writing_confirms_without_regenerating_draft(
    harness: FactoryHarness, *, prepared: bool
) -> None:
    snapshot = frozen_input(
        Capability.WRITE,
        "writing-v1",
        WritingInput(topic="Factory draft topic", request_requirements=prepared),
        tier="standard",
    )
    provider = harness.provider
    blog = SeededBlog()
    requirements = "Write for a technical audience"
    async with harness.runner(blog) as runner:
        if prepared:
            harness.expect_attempt(snapshot, FakeResult(active_record()))
            waiting = await runner.execute(running_run(), lease())
            assert isinstance(waiting, AgentWaitingForApproval)
            assert isinstance(waiting.request, TextInputRequest)
            assert not provider.calls
            harness.expect_attempt(
                snapshot,
                reply(waiting.request, "submit", payload=requirements),
                FakeResult(active_record()),
            )
        else:
            harness.expect_attempt(snapshot, FakeResult(active_record()))

        provider.queue_tool_call("ArticleDraft", DRAFT.model_dump_json(), call_id="draft")
        waiting = await runner.execute(running_run(), lease())
        assert isinstance(waiting, AgentWaitingForApproval)
        assert isinstance(waiting.request, ApprovalRequest)
        assert (waiting.request.title, waiting.request.outline) == (DRAFT.title, DRAFT.outline)
        assert len(provider.calls) == 1
        assert provider.calls[0]["model"] == "offline-standard"
        (prompt,) = messages(provider.calls[0], "user")
        assert isinstance(prompt, str)
        delivered = cast("object", json.loads(prompt.split("\ninput=", 1)[1]))
        if prepared:
            assert delivered == {
                "topic": "Factory draft topic",
                "requirements": requirements,
                "reference_article_ids": [],
                "reference_fragments": [],
            }
        else:
            assert delivered == snapshot.row["input_payload"]
        harness.assert_consumed()

    async with harness.runner(blog) as runner:
        harness.expect_attempt(
            snapshot, reply(waiting.request, "approve"), FakeResult(active_record())
        )
        finished = await runner.execute(running_run(), lease())
        assert finished == AgentSucceeded(Capability.WRITE, DRAFT)
        assert len(provider.calls) == 1
        assert not blog.calls
        harness.assert_consumed()


@pytest.mark.anyio
@pytest.mark.parametrize(
    ("capability", "request_value", "response", "tier"),
    [
        pytest.param(
            Capability.POLISH,
            PolishInput(content="Improve this text"),
            PolishResponse(content="Improved text", change_summary="Clarity"),
            "fast",
            id="fast-polish",
        ),
        pytest.param(
            Capability.CHAT,
            ChatInput(message="Say hello"),
            ChatResponse(response="Hello"),
            "standard",
            id="standard-chat",
        ),
    ],
)
async def test_factory_routes_valid_frozen_tier_to_correct_model(
    harness: FactoryHarness,
    capability: Capability,
    request_value: CapabilityInput,
    response: CapabilityOutput,
    tier: str,
) -> None:
    snapshot = frozen_input(capability, f"{capability.value}-v1", request_value, tier=tier)
    harness.expect_attempt(snapshot, FakeResult(active_record()))
    harness.provider.queue_tool_call(
        type(response).__name__, response.model_dump_json(), call_id="result"
    )
    async with harness.runner(SeededBlog()) as runner:
        assert await runner.execute(running_run(), lease()) == AgentSucceeded(capability, response)
    assert [call["model"] for call in harness.provider.calls] == [f"offline-{tier}"]
    harness.assert_consumed()


@pytest.mark.anyio
@pytest.mark.parametrize("tier", [None, "fast"], ids=["missing", "conflicting"])
async def test_factory_rejects_invalid_frozen_tier_before_model_call(
    harness: FactoryHarness, tier: str | None
) -> None:
    snapshot = frozen_input(Capability.CHAT, "chat-v1", ChatInput(message="Say hello"), tier=tier)
    harness.expect_attempt(snapshot)
    async with harness.runner(SeededBlog()) as runner:
        outcome = await runner.execute(running_run(), lease())
    assert isinstance(outcome, AgentFailed)
    assert outcome.failure.kind is FailureKind.VALIDATION
    assert not outcome.failure.retryable
    assert not harness.provider.calls
    harness.assert_consumed()


class ObservedPublicBlog(RecoveryBlog):
    def __init__(self, provider: OfflineProvider) -> None:
        super().__init__(private=False, large_reads=False)
        self.provider: OfflineProvider = provider
        self.model_calls_at_read: list[int] = []

    @override
    async def invoke(
        self, tool_name: str, version: str, command: BlogCommand, *, dispatch: RpcDispatch
    ) -> BlogResult:
        self.model_calls_at_read.append(len(self.provider.calls))
        return await super().invoke(tool_name, version, command, dispatch=dispatch)


@pytest.fixture
def public_run() -> Run:
    return replace(
        running_run(),
        content_scope=ContentScope.PUBLIC,
        public_execution_deadline=datetime.now(UTC) + timedelta(minutes=3),
    )


@pytest.mark.anyio
async def test_factory_enforces_configured_query_limit_before_dispatch(
    harness: FactoryHarness, public_run: Run
) -> None:
    settings = harness.settings.model_copy(
        update={"public_search": PublicSearchSettings(query_max_chars=5)}
    )
    snapshot = frozen_input(
        Capability.SEARCH, "search-v1", SearchInput(query="abcdef"), tier="standard"
    )
    harness.expect_attempt(snapshot)
    blog = SeededBlog()
    async with harness.runner(blog, settings=settings) as runner:
        rejected = await runner.execute(public_run, lease())

    assert isinstance(rejected, AgentFailed)
    assert rejected.failure.kind is FailureKind.POLICY_LIMIT
    assert not harness.provider.calls
    assert not blog.calls
    harness.assert_consumed()


@pytest.mark.anyio
@pytest.mark.parametrize("still_public", [True, False], ids=["published", "no-longer-public"])
async def test_factory_public_search_limits_requests_and_reauthorizes_checkpoint(
    harness: FactoryHarness, public_run: Run, *, still_public: bool
) -> None:
    cap = 321
    settings = harness.settings.model_copy(
        update={"public_search": PublicSearchSettings(model_max_output_tokens=cap)}
    )
    value = SearchInput(query="Published only")
    snapshot = frozen_input(Capability.SEARCH, "search-v1", value, tier="standard")
    source_id = 42
    provider = harness.provider
    blog = ObservedPublicBlog(provider)
    provider.queue_tool_call("get_article", '{"article_id":42}', call_id="read")
    # Stop after a real tool call and the following before-model checkpoint.
    provider.responses.append(
        httpx.Response(500, json={"error": {"message": "offline interruption"}})
    )
    harness.expect_attempt(snapshot, FakeResult(active_record()), dispatches=1)
    async with harness.runner(blog, settings=settings) as runner:
        first = await runner.execute(public_run, lease())
    assert isinstance(first, AgentFailed)
    assert len(provider.calls) == 2
    assert messages(provider.calls[1], "tool")
    assert blog.model_calls_at_read == [1]
    harness.assert_consumed()

    checkpoint = await harness.checkpoints.memory.aget_tuple(
        {"configurable": {"thread_id": str(RUN_ID)}}
    )
    assert checkpoint is not None
    assert checkpoint.checkpoint["channel_values"]["authorized_article_ids"] == [source_id]

    blog.private = not still_public
    expected = SearchResponse(
        query=value.query,
        conclusion="Found public evidence",
        articles=(
            ArticleEvidence(
                article_id=source_id,
                title="Title",
                visibility="published",
                evidence="public",
            ),
        ),
    )
    if still_public:
        provider.queue_tool_call("SearchResponse", expected.model_dump_json(), call_id="search")
    harness.expect_attempt(snapshot, FakeResult(active_record()), dispatches=1)
    async with harness.runner(blog, settings=settings) as runner:
        recovered = await runner.execute(public_run, lease())
    if still_public:
        assert recovered == AgentSucceeded(Capability.SEARCH, expected)
        assert len(provider.calls) == 3
        assert messages(provider.calls[2], "user") == messages(provider.calls[0], "user")
        assert messages(provider.calls[2], "tool") == messages(provider.calls[1], "tool")
    else:
        assert isinstance(recovered, AgentFailed)
        assert recovered.failure.kind is FailureKind.FORBIDDEN
        assert len(provider.calls) == 2
    assert blog.model_calls_at_read == [1, 2]
    assert len(blog.calls) == 2
    for tool_name, command in blog.calls:
        assert tool_name == "get_article"
        assert isinstance(command, GetArticle)
        assert command.article_id == source_id
        assert command.content_scope is ContentScope.PUBLIC
    for call in provider.calls:
        assert call["model"] == "offline-standard"
        (system,) = messages(call, "system")
        assert isinstance(system, str)
        assert "Search only published public Blog articles" in system
        assert "including authorized drafts" not in system
        assert call["max_completion_tokens"] == cap
    harness.assert_consumed()
