"""Only bounded operational facts may cross the logging boundary."""

from __future__ import annotations

import logging
import re
from contextlib import contextmanager
from contextvars import ContextVar
from dataclasses import dataclass, field
from enum import StrEnum
from time import monotonic
from typing import TYPE_CHECKING, Final

from scyg_agent.agents.contracts import Capability, FailureKind
from scyg_agent.agents.recipes import default_recipe_registry
from scyg_agent.domain.runs import ContentScope

if TYPE_CHECKING:
    from collections.abc import Iterator, Mapping

    from scyg_agent.domain.runs import Run


class Event(StrEnum):
    """Stable event names shared with the collector."""

    CREATED = "run.created"
    REPLAYED = "run.replayed"
    STARTED = "run.started"
    WAITING = "run.waiting_input"
    RESUMED = "run.resumed"
    SUCCEEDED = "run.succeeded"
    CANCELLED = "run.cancelled"
    FAILED = "run.failed"
    LEASE_LOST = "run.lease_lost"
    REJECTED = "run.commit_rejected"
    PERSISTENCE_FAILED = "run.persistence_failed"
    MODEL_SUCCEEDED = "model.succeeded"
    MODEL_FAILED = "model.failed"
    RAG_UNAVAILABLE = "rag.unavailable"


_LEVELS: Final = {
    Event.FAILED: logging.ERROR,
    Event.PERSISTENCE_FAILED: logging.ERROR,
    Event.MODEL_FAILED: logging.ERROR,
    Event.LEASE_LOST: logging.WARNING,
    Event.REJECTED: logging.WARNING,
    Event.RAG_UNAVAILABLE: logging.WARNING,
}
_ERRORS: Final = frozenset(item.value for item in FailureKind) | {
    "timeout",
    "provider_error",
    "connection_error",
    "invalid_response",
    "invalid_input",
    "model_error",
    "vector_error",
    "tool_error",
}
_CAPABILITIES: Final = frozenset(item.value for item in Capability)
_LOGGER: Final = logging.getLogger(__name__)


@dataclass(frozen=True, slots=True)
class RunMessage:
    """Pass validated values to the process handler without serializing arbitrary extras."""

    event: Event
    fields: Mapping[str, str | int | float]


@dataclass(frozen=True, slots=True)
class RunLog:
    """Identify a verified control snapshot or one specific worker attempt."""

    run_id: str
    scope: ContentScope
    owner: str | None = field(default=None, repr=False)
    capability: str | None = None
    attempt: int | None = None
    started: float = field(default_factory=monotonic)

    def emit(
        self,
        event: Event,
        *,
        error_code: str | None = None,
        provider_status: int | None = None,
        model_tier: str | None = None,
        started: float | None = None,
    ) -> None:
        """Never pass an unverified identity, payload, exception or arbitrary text to logging."""
        if not re.fullmatch(r"run_[0-9a-f]{32}", self.run_id):
            return
        fields: dict[str, str | int | float] = {
            "run_id": self.run_id,
            "content_scope": self.scope.value,
        }
        if self.scope is ContentScope.AUTHOR:
            if self.owner is None or not re.fullmatch(r"[0-9a-f]{32}", self.owner):
                return
            fields.update(user_source="blog", user_id=self.owner)
        if self.capability is not None and self.capability in _CAPABILITIES:
            fields["capability"] = self.capability
        if self.attempt is not None:
            fields["attempt"] = self.attempt
        if error_code is not None and error_code in _ERRORS:
            fields["error_code"] = error_code
        if provider_status is not None and provider_status in range(100, 600):
            fields["provider_status"] = provider_status
        if model_tier is not None and model_tier in {"fast", "standard", "strong"}:
            fields["model_tier"] = model_tier
        if started is not None:
            fields["duration_ms"] = round((monotonic() - started) * 1000, 3)
        _LOGGER.log(_LEVELS.get(event, logging.INFO), RunMessage(event, fields))


_ATTEMPT: Final = ContextVar[RunLog | None]("agent_attempt", default=None)


@contextmanager
def observe_attempt(run: Run) -> Iterator[RunLog]:
    """Bind only this attempt to nested model calls, including concurrent worker tasks."""
    capability = next(
        (
            recipe.capability.value
            for recipe in default_recipe_registry().recipes
            if recipe.task_type is run.task_type
        ),
        None,
    )
    log = RunLog(str(run.id), run.content_scope, str(run.owner_user_id), capability, run.attempt)
    token = _ATTEMPT.set(log)
    try:
        yield log
    finally:
        _ATTEMPT.reset(token)


def current_attempt() -> RunLog | None:
    """Return the active worker log without creating an identity for unrelated calls."""
    return _ATTEMPT.get()
