"""Offline I/O boundaries for the real factory and runner."""

from __future__ import annotations

import json
from contextlib import asynccontextmanager
from dataclasses import dataclass, field
from typing import TYPE_CHECKING, cast

import httpx
from langchain_openai import ChatOpenAI
from langgraph.checkpoint.memory import InMemorySaver
from pydantic import Field

from scyg_agent.adapters.database.run_records import InteractionRecord
from scyg_agent.agents import input_digest, input_payload, model_policy
from scyg_agent.agents.factory import create_langchain_agent_runner
from scyg_agent.config import ModelProtocol
from tests.adapters.database.scripted_session_support import FakeResult, ScriptedSession, session
from tests.worker.test_executor import RUN_ID

from .test_production import Sessions, active_record
from .test_writing_preparation import policy_settings

if TYPE_CHECKING:
    from collections.abc import AsyncIterator

    import pytest

    from scyg_agent.adapters.langgraph.checkpointer import CheckpointStore
    from scyg_agent.agents.contracts import Capability, CapabilityInput, InteractionRequest
    from scyg_agent.agents.production import LangChainAgentRunner
    from scyg_agent.agents.tool_gateway import BlogReadClient
    from scyg_agent.config import ApplicationSettings


@dataclass(frozen=True, slots=True)
class InputResult(FakeResult):
    """Implement the mapping result consumed by PostgreSQLRunInputSource."""

    row: dict[str, object] = field(default_factory=dict)

    def mappings(self) -> InputResult:
        return self

    def one_or_none(self) -> dict[str, object]:
        return self.row


def frozen_input(
    capability: Capability, recipe_id: str, value: CapabilityInput, *, tier: str | None
) -> InputResult:
    return InputResult(
        row={
            "initial_message": "frozen fixture input",
            "article_id": "",
            "capability": capability.value,
            "recipe_id": recipe_id,
            "recipe_version": "v1",
            "input_schema_version": "v1",
            "input_payload": input_payload(value),
            "input_digest": input_digest(value),
            "locale": "und",
            "thread_id": str(RUN_ID),
            "quality": tier,
            "state_schema_version": "v1",
        }
    )


def reply(request: InteractionRequest, decision: str, *, payload: str | None = None) -> FakeResult:
    return FakeResult(
        InteractionRecord(
            interaction_id=request.interaction_id,
            run_id=str(RUN_ID),
            status="resolved",
            kind=request.kind,
            decision=decision,
            request_payload=request.model_dump(mode="json"),
            payload_present=payload is not None,
            response_payload=payload,
        )
    )


class MemoryCheckpoints:
    def __init__(self) -> None:
        self.memory: InMemorySaver = InMemorySaver()

    @asynccontextmanager
    async def saver(self) -> AsyncIterator[InMemorySaver]:
        yield self.memory


class OfflineProvider:
    def __init__(self) -> None:
        self.calls: list[dict[str, object]] = []
        self.responses: list[httpx.Response] = []

    def respond(self, request: httpx.Request) -> httpx.Response:
        assert request.url.path == "/v1/chat/completions"
        self.calls.append(cast("dict[str, object]", json.loads(request.content)))
        assert self.responses, "Unexpected offline model call"
        return self.responses.pop(0)

    def queue_tool_call(self, name: str, arguments: str, *, call_id: str) -> None:
        self.responses.append(
            httpx.Response(
                200,
                json={
                    "id": f"completion-{call_id}",
                    "object": "chat.completion",
                    "choices": [
                        {
                            "index": 0,
                            "finish_reason": "tool_calls",
                            "message": {
                                "role": "assistant",
                                "tool_calls": [
                                    {
                                        "id": call_id,
                                        "type": "function",
                                        "function": {"name": name, "arguments": arguments},
                                    }
                                ],
                            },
                        }
                    ],
                },
            )
        )


class FactoryHarness:
    def __init__(self, monkeypatch: pytest.MonkeyPatch) -> None:
        self.provider: OfflineProvider = OfflineProvider()
        self.checkpoints: MemoryCheckpoints = MemoryCheckpoints()
        self.script: ScriptedSession = ScriptedSession([])
        self.sessions: Sessions = Sessions(session(monkeypatch, self.script))

        def offline_client() -> httpx.AsyncClient:
            return httpx.AsyncClient(transport=httpx.MockTransport(self.provider.respond))

        class OfflineChatOpenAI(ChatOpenAI):
            http_async_client: httpx.AsyncClient = Field(
                default_factory=offline_client, exclude=True
            )

        monkeypatch.setattr(model_policy, "ChatOpenAI", OfflineChatOpenAI)
        base = policy_settings(ModelProtocol.CHAT_COMPLETIONS)
        models = base.models.model_copy(
            update={
                "fast": base.models.fast.model_copy(update={"model": "offline-fast"}),
                "standard": base.models.standard.model_copy(update={"model": "offline-standard"}),
                "strong": base.models.strong.model_copy(update={"model": "offline-strong"}),
            }
        )
        self.settings: ApplicationSettings = base.model_copy(update={"models": models})

    def expect_attempt(
        self, snapshot: InputResult, *steps: FakeResult, dispatches: int = 0
    ) -> None:
        assert not self.script.results
        self.script.results.extend(
            [FakeResult(active_record()), snapshot, *steps]
            + [FakeResult(active_record()) for _ in range(dispatches)]
        )

    @asynccontextmanager
    async def runner(
        self, blog: BlogReadClient, *, settings: ApplicationSettings | None = None
    ) -> AsyncIterator[LangChainAgentRunner]:
        runner = await create_langchain_agent_runner(
            settings or self.settings,
            self.sessions.factory(),
            cast("CheckpointStore", cast("object", self.checkpoints)),
            blog,
        )
        try:
            yield runner
        finally:
            await runner.close()

    def assert_consumed(self) -> None:
        assert not self.script.results
        assert not self.provider.responses
