"""Process-owned console output and optional local JSON files."""

from __future__ import annotations

import json
import logging
import os
import sys
from contextlib import contextmanager
from datetime import UTC, datetime
from hashlib import sha256
from pathlib import Path
from time import monotonic
from typing import TYPE_CHECKING, Final, final, override

from .events import RunMessage
from .rolling_file import RollingFile

if TYPE_CHECKING:
    from collections.abc import Iterator

    from scyg_agent.config import ApplicationSettings

_DIAGNOSTICS: Final = {
    "Public create rollback failed": "public.rollback_failed",
    "Public quota settlement unavailable": "public.quota_unavailable",
    "Article indexing worker terminated": "index.terminated",
    "Article indexing failed; message remains pending": "index.pending",
}
_LEVELS: Final = {
    logging.DEBUG: "DEBUG",
    logging.INFO: "INFO",
    logging.WARNING: "WARN",
    logging.ERROR: "ERROR",
    logging.CRITICAL: "FATAL",
}


def _console(line: str) -> None:
    try:
        _ = sys.stderr.write(line + "\n")
    except (OSError, ValueError):
        # A detached console cannot report its own failure. Keep writing the file.
        return


def _version() -> str | None:
    """Identify the actual installed Python sources, not the interpreter or a mutable tag."""
    root = Path(__file__).parent.parent
    digest = sha256()
    try:
        for path in sorted(root.rglob("*.py"), key=lambda p: p.relative_to(root).as_posix()):
            digest.update(path.relative_to(root).as_posix().encode())
            digest.update(b"\0")
            digest.update(sha256(path.read_bytes()).digest())
    except OSError:
        _console("Agent source digest unavailable; log collection disabled")
        return None
    return "sha256:" + digest.hexdigest()


def _local_file(settings: ApplicationSettings) -> RollingFile | None:
    root = os.environ.get("SCYG_LOG_ROOT")
    if settings.log_format == "json" or not root:
        return None
    if not Path(root).is_absolute() or settings.log_max_total_bytes < settings.log_max_bytes:
        _console("Invalid Agent log directory or capacity; console only")
        return None
    return RollingFile(
        Path(root),
        max_bytes=settings.log_max_bytes,
        max_total_bytes=settings.log_max_total_bytes,
        max_age_days=settings.log_max_age_days,
        auto_clean=settings.log_auto_clean,
    )


@final
class _Output(logging.Handler):
    """Serialize only known events, never raw third-party arguments or traceback text."""

    def __init__(self, settings: ApplicationSettings) -> None:
        super().__init__()
        self._json = settings.log_format == "json"
        self._version = _version()
        self._file = _local_file(settings)
        self._next_warning = 0.0

    @override
    def emit(self, record: logging.LogRecord) -> None:
        instant = datetime.fromtimestamp(record.created, UTC)
        level = _LEVELS.get(record.levelno, "WARN")
        fields: dict[str, str | int | float] = {}
        if isinstance(record.msg, RunMessage):
            name = record.msg.event.value
            fields.update(record.msg.fields)
        else:
            # Framework diagnostics can contain SQL bindings, URLs or model responses.
            name = "dependency.diagnostic"
            if isinstance(record.msg, str) and record.name.startswith("scyg_agent."):
                name = _DIAGNOSTICS.get(record.msg, "agent.diagnostic")
        data = {
            "timestamp": instant.isoformat(timespec="milliseconds").replace("+00:00", "Z"),
            "level": level,
            "message": name,
            "service_name": "blog-agent",
            "log_type": "application",
            **fields,
        }
        if self._version is not None:
            data["service_version"] = self._version
        line = json.dumps(data, separators=(",", ":"))
        if self._json:
            _console(line)
        else:
            local = instant.astimezone().isoformat(timespec="milliseconds")
            details = " ".join(f"{key}={value}" for key, value in fields.items())
            _console(f"{local} {level} {name} {details}".rstrip())
        if self._file is not None and isinstance(record.msg, RunMessage):
            try:
                self._file.write((line + "\n").encode())
            except (OSError, ValueError, OverflowError):
                now = monotonic()
                if now >= self._next_warning:
                    _console("WARN Agent log file unavailable; console output unaffected")
                    self._next_warning = now + 60

    @override
    def close(self) -> None:
        self.acquire()
        try:
            if self._file is not None:
                self._file.close()
        except OSError:
            _console("WARN Agent log file close failed")
        finally:
            self._file = None
            self.release()
        super().close()


@contextmanager
def service_logging(settings: ApplicationSettings) -> Iterator[None]:
    """Install the service handler only for the production run command."""
    root = logging.getLogger()
    agent = logging.getLogger("scyg_agent")
    previous = root.handlers.copy()
    levels = root.level, agent.level
    output = _Output(settings)
    for handler in previous:
        root.removeHandler(handler)
    root.addHandler(output)
    root.setLevel(logging.WARNING)
    agent.setLevel(logging.INFO)
    try:
        yield
    finally:
        root.removeHandler(output)
        root.setLevel(levels[0])
        agent.setLevel(levels[1])
        for handler in previous:
            root.addHandler(handler)
        output.close()
