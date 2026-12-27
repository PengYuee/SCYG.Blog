"""Offline checks of Agent log outputs, identity isolation and local retention."""

import logging
import os
import re
import sys
import time
from contextlib import closing
from datetime import UTC, datetime
from io import StringIO
from pathlib import Path

import pytest
from pydantic import TypeAdapter

from scyg_agent.config import load_settings
from scyg_agent.domain.runs import ContentScope
from scyg_agent.observability.events import Event, RunLog
from scyg_agent.observability.logging import service_logging
from scyg_agent.observability.rolling_file import RollingFile

RUN = "run_" + "a" * 32
AUTHOR = "b" * 32
RECORD = TypeAdapter(dict[str, str | int | float])


@pytest.mark.usefixtures("configured_environment")
def test_json_console_is_the_only_container_sink_and_omits_private_values(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path, capsys: pytest.CaptureFixture[str]
) -> None:
    monkeypatch.setenv("SCYG_AGENT_LOG_FORMAT", "json")
    monkeypatch.setenv("SCYG_LOG_ROOT", str(tmp_path))
    with service_logging(load_settings()):
        RunLog(RUN, ContentScope.PUBLIC, "anonymous:private-id", "search").emit(
            Event.CREATED, error_code="private-body", model_tier="private-key"
        )
        try:
            _ = (tmp_path / "private-credentials").read_bytes()
        except FileNotFoundError:
            logging.getLogger("provider").exception("private-response\n%s", "private-request")

    output = capsys.readouterr().err
    assert "private-" not in output
    event, diagnostic = map(RECORD.validate_json, output.splitlines())
    assert event["run_id"] == RUN
    assert event["content_scope"] == "public"
    assert {"user_id", "user_source", "error_code", "model_tier"}.isdisjoint(event)
    assert diagnostic["level"] == "ERROR"
    assert not (tmp_path / "blog-agent").exists()


@pytest.mark.usefixtures("configured_environment")
def test_local_file_recovers_after_io_failure_and_console_stays_readable(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path, capsys: pytest.CaptureFixture[str]
) -> None:
    monkeypatch.setenv("SCYG_AGENT_LOG_FORMAT", "text")
    monkeypatch.setenv("SCYG_LOG_ROOT", str(tmp_path))
    folder = tmp_path / "blog-agent"
    folder.touch()
    log = RunLog(RUN, ContentScope.AUTHOR, AUTHOR, "write", 2)
    with service_logging(load_settings()):
        log.emit(Event.STARTED)
        folder.unlink()
        log.emit(Event.FAILED, error_code="dependency_unavailable")

    text = capsys.readouterr().err
    assert "INFO run.started" in text
    assert "ERROR run.failed" in text
    (volume,) = folder.glob("*.log")
    raw = volume.read_bytes()
    assert raw.endswith(b"\n")
    assert len(raw.splitlines()) == 1
    record = RECORD.validate_json(raw)
    assert re.fullmatch(r"sha256:[0-9a-f]{64}", str(record.pop("service_version")))
    assert re.fullmatch(r"\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d\.\d{3}Z", str(record.pop("timestamp")))
    assert record == {
        "message": "run.failed",
        "level": "ERROR",
        "log_type": "application",
        "service_name": "blog-agent",
        "user_id": AUTHOR,
        "user_source": "blog",
        "content_scope": "author",
        "run_id": RUN,
        "capability": "write",
        "attempt": 2,
        "error_code": "dependency_unavailable",
    }


@pytest.mark.usefixtures("configured_environment")
def test_detached_console_does_not_interrupt_file_logging(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path
) -> None:
    monkeypatch.setenv("SCYG_AGENT_LOG_FORMAT", "text")
    monkeypatch.setenv("SCYG_LOG_ROOT", str(tmp_path))
    stream = StringIO()
    stream.close()
    with service_logging(load_settings()), monkeypatch.context() as local:
        local.setattr(sys, "stderr", stream)
        RunLog(RUN, ContentScope.AUTHOR, AUTHOR, "write", 1).emit(Event.STARTED)

    (volume,) = (tmp_path / "blog-agent").glob("*.log")
    record = RECORD.validate_json(volume.read_bytes())
    assert record["message"] == "run.started"
    assert record["run_id"] == RUN


@pytest.mark.usefixtures("configured_environment")
def test_relative_log_root_does_not_write_in_working_tree(
    monkeypatch: pytest.MonkeyPatch, tmp_path: Path, capsys: pytest.CaptureFixture[str]
) -> None:
    monkeypatch.chdir(tmp_path)
    monkeypatch.setenv("SCYG_AGENT_LOG_FORMAT", "text")
    monkeypatch.setenv("SCYG_LOG_ROOT", "logs")
    with service_logging(load_settings()):
        RunLog(RUN, ContentScope.AUTHOR, AUTHOR, "write", 1).emit(Event.STARTED)

    assert not (tmp_path / "logs").exists()
    assert "INFO run.started" in capsys.readouterr().err


def test_restart_appends_to_latest_part_and_next_hour_starts_fresh(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    instant = datetime(2026, 12, 17, 13, 30, tzinfo=UTC).timestamp()
    monkeypatch.setattr(time, "time_ns", lambda: int(instant * 1_000_000_000))
    hour = time.strftime("%Y-%m-%d-%H", time.localtime(instant))
    folder = tmp_path / "blog-agent"
    with closing(
        RollingFile(tmp_path, max_bytes=4, max_total_bytes=100, max_age_days=7, auto_clean=False)
    ) as output:
        output.write(b"abc\n")
        output.write(b"d\n")

    with closing(
        RollingFile(tmp_path, max_bytes=4, max_total_bytes=100, max_age_days=7, auto_clean=False)
    ) as output:
        output.write(b"\n")
        instant += 3600
        output.write(b"e\n")

    following = time.strftime("%Y-%m-%d-%H", time.localtime(instant))
    assert {p.name: p.read_bytes() for p in folder.iterdir()} == {
        f"{hour}.log": b"abc\n",
        f"{hour}.001.log": b"d\n\n",
        f"{following}.log": b"e\n",
    }


@pytest.mark.parametrize(("budget", "keep_recent"), [(100, True), (6, False)])
def test_cleanup_respects_age_and_budget_without_touching_unowned_files(
    tmp_path: Path, budget: int, *, keep_recent: bool
) -> None:
    folder = tmp_path / "blog-agent"
    folder.mkdir()
    expired = folder / "2020-01-01-00.log"
    recent = folder / "2020-01-02-00.001.log"
    unrelated = folder / "2020-01-01-00.backup.log"
    for path in (expired, recent, unrelated):
        _ = path.write_bytes(b"old\n")
    for path in (expired, unrelated):
        os.utime(path, (1_600_000_000, 1_600_000_000))

    with closing(
        RollingFile(tmp_path, max_bytes=5, max_total_bytes=budget, max_age_days=7, auto_clean=True)
    ) as output:
        output.write(b"new\n")

    assert not expired.exists()
    assert recent.exists() is keep_recent
    assert unrelated.read_bytes() == b"old\n"
    (active,) = (p for p in folder.iterdir() if p not in {recent, unrelated})
    assert active.read_bytes() == b"new\n"
