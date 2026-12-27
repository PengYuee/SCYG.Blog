"""Observe the model boundary without retaining request, response or exception bodies."""

from __future__ import annotations

from time import monotonic
from typing import TYPE_CHECKING, final

from openai import APIConnectionError, APIResponseValidationError, APIStatusError, APITimeoutError

from scyg_agent.observability.events import Event, current_attempt

if TYPE_CHECKING:
    from types import TracebackType

    from .context import Quality


@final
class ModelCall:
    """Measure just the handler call; policy rejection is not a provider failure."""

    def __init__(self, tier: Quality) -> None:
        """Keep the server-selected tier, not the model URL or credentials."""
        self._tier = tier
        self._started: float

    def __enter__(self) -> None:
        """Begin the call without replacing the handler or its request."""
        self._started = monotonic()

    def __exit__(
        self,
        _kind: type[BaseException] | None,
        error: BaseException | None,
        _traceback: TracebackType | None,
    ) -> None:
        """Observe errors without swallowing them or misclassifying task cancellation."""
        log = current_attempt()
        if log is None:
            return
        status = None
        match error:
            case None:
                log.emit(Event.MODEL_SUCCEEDED, model_tier=self._tier.value, started=self._started)
                return
            case TimeoutError() | APITimeoutError():
                code = "timeout"
            case APIConnectionError():
                code = "connection_error"
            case APIStatusError(status_code=status):
                code = "provider_error"
            case APIResponseValidationError(status_code=status):
                code = "invalid_response"
            case Exception():
                code = "model_error"
            case BaseException():
                return
        log.emit(
            Event.MODEL_FAILED,
            model_tier=self._tier.value,
            started=self._started,
            error_code=code,
            provider_status=status,
        )
