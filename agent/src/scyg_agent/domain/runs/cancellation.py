"""Typed cancellation observation for fenced lease renewal."""

from dataclasses import dataclass
from datetime import datetime

from .models import RunId
from .repository_values import RunLease


@dataclass(frozen=True, slots=True)
class CancellationRequested:
    """Report a user cancellation visible to the current fence owner."""

    run_id: RunId
    requested_at: datetime
    lease: RunLease | None
    replayed: bool
