"""Writing graph preparation, authorized references, and draft approval."""

from __future__ import annotations

import json
from collections.abc import Mapping
from dataclasses import dataclass
from hashlib import sha256
from typing import TYPE_CHECKING, Protocol, TypedDict, cast, override

from langchain.agents.middleware import AgentMiddleware
from langchain.agents.middleware.types import AgentState
from langgraph.graph import END, START, StateGraph
from langgraph.runtime import Runtime  # noqa: TC002 - LangGraph evaluates node runtime hints.
from langgraph.types import interrupt

from .context import AgentRequestContext
from .contracts import (
    ApprovalRequest,
    ArticleDraft,
    InvalidCapabilityOutputError,
    SelectionOption,
    SelectionRequest,
    TextInputRequest,
    WritingInput,
    validate_interaction_response,
)
from .graph_types import SDKAgentGraph
from .input import InvalidAgentInputError

if TYPE_CHECKING:
    from langgraph.checkpoint.base import BaseCheckpointSaver
    from langgraph.types import StateSnapshot

    from .contracts import InteractionRequest
    from .graph_types import AgentGraph


class GeneratorGraph(Protocol):
    """Describe the generation-only invocation needed by writing preparation."""

    async def ainvoke(
        self, payload: object, config: object, /, *, context: AgentRequestContext
    ) -> object:
        """Generate a structured draft from the prepared request."""
        ...


class WritingReferenceGateway(Protocol):
    """Expose the two authorized reference operations used by preparation."""

    async def search_references(
        self, context: AgentRequestContext, query: str, /
    ) -> list[dict[str, object]]:
        """Search frozen reference metadata."""
        ...

    async def read_reference(
        self, context: AgentRequestContext, article_id: int, /
    ) -> dict[str, object]:
        """Read one authorized article."""
        ...


class ApprovalRejectedError(ValueError):
    """A persisted confirmation rejected the generated draft."""


class WritingApproval(AgentMiddleware[AgentState[object], AgentRequestContext, object]):
    """Checkpoint the complete draft before exposing a one-time confirmation."""

    @override
    async def aafter_agent(
        self, state: AgentState[object], runtime: Runtime[AgentRequestContext]
    ) -> None:
        draft = state.get("structured_response")
        if not isinstance(draft, ArticleDraft):
            raise InvalidCapabilityOutputError
        identity = sha256(f"{runtime.context.run_id}:writing-confirmation".encode()).hexdigest()[
            :32
        ]
        request = ApprovalRequest(
            interaction_id=f"int_{identity}", title=draft.title, outline=draft.outline
        )
        response = cast("object", interrupt(request.model_dump(mode="json")))
        if not isinstance(response, Mapping):
            raise InvalidAgentInputError
        decision = cast("Mapping[str, object]", response).get("decision")
        if decision == "reject":
            raise ApprovalRejectedError
        if decision != "approve":
            raise InvalidAgentInputError


_MAX_CANDIDATES = 5
_MIN_SELECTION_CANDIDATES = 2


def _required[T](value: T | None) -> T:
    """Reject an absent checkpoint field before accessing its typed value."""
    if value is None:
        raise InvalidAgentInputError
    return value


class WritingState(TypedDict, total=False):
    """Describe optional channels populated one preparation stage at a time."""

    writing_input: dict[str, object]
    locale: str
    effective_requirements: str
    candidates: list[dict[str, object]]
    selected_ids: tuple[int, ...]
    references: list[dict[str, object]]
    structured_response: ArticleDraft


def _interaction_id(context: AgentRequestContext, stage: str) -> str:
    return "int_" + sha256(f"{context.run_id}:writing-{stage}".encode()).hexdigest()[:32]


def _consume(request: InteractionRequest) -> str | tuple[int, ...] | None:
    response = cast("object", interrupt(request.model_dump(mode="json")))
    if not isinstance(response, Mapping):
        raise InvalidAgentInputError
    values = cast("Mapping[str, object]", response)
    decision = values.get("decision")
    if not isinstance(decision, str):
        raise InvalidAgentInputError
    try:
        return validate_interaction_response(
            request, decision, payload_present="payload" in values, payload=values.get("payload")
        )
    except ValueError as error:
        raise InvalidAgentInputError from error


@dataclass(frozen=True, slots=True)
class _WritingPreparation:
    generator: GeneratorGraph
    gateway: WritingReferenceGateway

    async def requirements(
        self, state: WritingState, runtime: Runtime[AgentRequestContext]
    ) -> dict[str, object]:
        """Resolve required prose before any reference search or generation."""
        value = WritingInput.model_validate(_required(state.get("writing_input")))
        text = value.requirements
        if value.request_requirements:
            text = _consume(
                TextInputRequest(
                    interaction_id=_interaction_id(runtime.context, "requirements"),
                    title="补充写作要求",
                    prompt="请补充读者、重点、风格或篇幅;不必逐项填写。",
                )
            )
            if not isinstance(text, str):
                raise InvalidAgentInputError
        return {"effective_requirements": text}

    async def candidates(
        self, state: WritingState, runtime: Runtime[AgentRequestContext]
    ) -> dict[str, object]:
        """Freeze bounded candidate metadata before asking for a selection."""
        value = WritingInput.model_validate(_required(state.get("writing_input")))
        items = (
            await self.gateway.search_references(runtime.context, value.reference_query.strip())
            if value.reference_query.strip()
            else []
        )
        # Validation freezes metadata only, never any unselected body returned upstream.
        options = [
            SelectionOption.model_validate(
                {key: item[key] for key in ("article_id", "title", "digest", "status")}
            )
            for item in items
        ]
        if len(options) > _MAX_CANDIDATES or len({item.article_id for item in options}) != len(
            options
        ):
            raise InvalidAgentInputError
        return {"candidates": [item.model_dump(mode="json") for item in options]}

    async def selection(
        self, state: WritingState, runtime: Runtime[AgentRequestContext]
    ) -> dict[str, object]:
        """Consume only IDs from the frozen candidate set."""
        options = tuple(
            SelectionOption.model_validate(item) for item in _required(state.get("candidates"))
        )
        selected = tuple(item.article_id for item in options)
        if len(options) >= _MIN_SELECTION_CANDIDATES:
            response = _consume(
                SelectionRequest(
                    interaction_id=_interaction_id(runtime.context, "references"),
                    title="选择写作参考",
                    prompt="只读取所选文章的正文片段;也可不选任何文章继续。",
                    options=options,
                    max_selections=len(options),
                )
            )
            if not isinstance(response, tuple):
                raise InvalidAgentInputError
            selected = response
        return {"selected_ids": selected}

    async def read(
        self, state: WritingState, runtime: Runtime[AgentRequestContext]
    ) -> dict[str, object]:
        """Read only selected bodies and persist bounded fragments."""
        references: list[dict[str, object]] = []
        for article_id in _required(state.get("selected_ids")):
            article = await self.gateway.read_reference(runtime.context, article_id)
            content = article.get("content")
            if article.get("article_id") != article_id or not isinstance(content, str):
                raise InvalidCapabilityOutputError
            references.append(
                {
                    "article_id": article_id,
                    "title": article["title"],
                    "fragment": content[:4000],
                    "is_fragment": True,
                }
            )
        return {"references": references}

    async def generate(
        self, state: WritingState, runtime: Runtime[AgentRequestContext]
    ) -> dict[str, object]:
        """Generate once from persisted requirements and selected fragments."""
        value = WritingInput.model_validate(_required(state.get("writing_input")))
        data = {
            "topic": value.topic,
            "requirements": _required(state.get("effective_requirements")),
            "reference_article_ids": list(value.reference_article_ids),
            "reference_fragments": _required(state.get("references")),
        }
        raw = await self.generator.ainvoke(
            {
                "messages": [
                    {
                        "role": "user",
                        "content": f"locale={_required(state.get('locale'))}\ninput="
                        + json.dumps(data, ensure_ascii=False),
                    }
                ]
            },
            {},
            context=runtime.context,
        )
        if not isinstance(raw, Mapping):
            raise InvalidCapabilityOutputError
        draft = cast("Mapping[str, object]", raw).get("structured_response")
        if not isinstance(draft, ArticleDraft):
            raise InvalidCapabilityOutputError
        if value.reference_query.strip() and not set(draft.source_article_ids) <= {
            item["article_id"] for item in _required(state.get("references"))
        }:
            raise InvalidCapabilityOutputError
        return {"structured_response": draft}

    async def confirmation(
        self, state: WritingState, runtime: Runtime[AgentRequestContext]
    ) -> dict[str, object]:
        """Checkpoint the complete draft before consuming confirmation."""
        draft = _required(state.get("structured_response"))
        request = ApprovalRequest(
            interaction_id=_interaction_id(runtime.context, "confirmation"),
            title=draft.title,
            outline=draft.outline,
        )
        response = cast("object", interrupt(request.model_dump(mode="json")))
        if not isinstance(response, Mapping):
            raise InvalidAgentInputError
        decision = cast("Mapping[str, object]", response).get("decision")
        if decision not in {"approve", "reject"}:
            raise InvalidAgentInputError
        if decision == "reject":
            raise ApprovalRejectedError
        return {}


def prepared_writing_graph(
    generator: GeneratorGraph,
    gateway: WritingReferenceGateway,
    saver: BaseCheckpointSaver[int] | BaseCheckpointSaver[float] | BaseCheckpointSaver[str],
) -> AgentGraph:
    """Persist every external read before a separate replay-safe interrupt node."""
    preparation = _WritingPreparation(generator, gateway)
    builder = StateGraph(WritingState, context_schema=AgentRequestContext)
    nodes = [
        ("requirements", preparation.requirements),
        ("prepare_references", preparation.candidates),
        ("select_references", preparation.selection),
        ("read_references", preparation.read),
        ("generate", preparation.generate),
        ("confirmation", preparation.confirmation),
    ]
    previous = START
    for name, node in nodes:
        _ = builder.add_node(name, node)
        _ = builder.add_edge(previous, name)
        previous = name
    _ = builder.add_edge(previous, END)
    return SDKAgentGraph(builder.compile(checkpointer=saver))


@dataclass(frozen=True, slots=True)
class WritingGraph:
    """Keep original default-writing checkpoints while routing opted-in preparation."""

    legacy: AgentGraph
    prepared: AgentGraph

    def _select(self, config: object) -> AgentGraph:
        values = cast("dict[str, object]", config)
        configured = cast("dict[str, object]", values["configurable"])
        return self.prepared if configured.get("writing_preparation") else self.legacy

    async def ainvoke(
        self, payload: object, config: object, *, context: AgentRequestContext
    ) -> object:
        """Invoke the selected graph in its existing checkpoint namespace."""
        return await self._select(config).ainvoke(payload, config, context=context)

    async def aget_state(self, config: object) -> StateSnapshot:
        """Read interrupts from the selected persisted graph."""
        return await self._select(config).aget_state(config)
