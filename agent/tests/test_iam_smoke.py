"""Offline checks for the real QA boundary, never the live IAM or provider."""

import json
from pathlib import Path

import httpx
import pytest
from pydantic import TypeAdapter
from scripts import smoke_session
from scripts.smoke_stream import request_json, verify_chat, verify_frames


@pytest.mark.parametrize(
    "target",
    [
        "postgres://scyg_blog:probe@legacy:5432/scyg_blog?sslmode=disable",
        "postgres://scyg_blog:probe@blog-db:5432/scyg_blog?host=legacy",
    ],
)
def test_preflight_rejects_external_blog_migration_before_start(
    target: str, tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    env = {"SCYG_DATABASE_DSN": target, "SCYG_IAM_ORIGIN": smoke_session.ORIGIN}
    settings = {
        "SCYG_DEPLOY_ADMIN_DATABASE_URL": "postgresql://postgres:p@postgres:5432/scyg_agent",
        "SCYG_DEPLOY_ADMIN_DATABASE_PASSWORD": "p",
        "SCYG_DEPLOY_AGENT_DATABASE_URL": "postgresql+asyncpg://scyg_agent:q@postgres:5432/scyg_agent",
        "SCYG_DEPLOY_AGENT_DATABASE_PASSWORD": "q",
    }
    config = {
        "services": {
            "blog": {
                "environment": env,
                "volumes": [{"source": str(tmp_path), "target": "/run/blog-iam"}],
            },
            "blog-setup": {"environment": env},
            "agent-setup": {"environment": settings},
            "apisix": {
                "environment": {"BLOG_UPSTREAM": "blog:8080"},
                "volumes": [{"source": str(tmp_path), "target": "/run/blog-tls"}],
            },
        },
        "secrets": {"go_netrc": {"file": str(tmp_path / "netrc")}},
    }

    def resolved_config(*_: str) -> bytes:
        return json.dumps(config).encode()

    monkeypatch.setattr(smoke_session, "compose_output", resolved_config)

    with pytest.raises(SystemExit, match="数据库") as error:
        _ = smoke_session.check_config("scyg-agent-qa-012345abcdef")
    assert "probe" not in str(error.value)


def test_bodyless_cancel_sends_same_origin_protection() -> None:
    def receive(request: httpx.Request) -> httpx.Response:
        assert request.headers["Origin"] == "https://blog.localhost:8443"
        assert request.headers["X-CSRF-Protection"] == "1"
        assert request.content == b""
        return httpx.Response(200, json={})

    with httpx.Client(base_url=smoke_session.ORIGIN, transport=httpx.MockTransport(receive)) as api:
        _ = request_json(api, "/api/v1/runs/one/cancel", method="POST")


def test_chat_with_only_a_terminal_event_reconnects_without_duplicate() -> None:
    last = b"id: last\nevent: run_succeeded\ndata: {}\n\n"
    subscriptions: list[str | None] = []

    def receive(request: httpx.Request) -> httpx.Response:
        if request.url.path == "/api/v1/runs/one":
            return httpx.Response(200, json={"status": "succeeded", "result": {}})
        cursor = next(iter(request.headers.get_list("Last-Event-ID")), None)
        subscriptions.append(cursor)
        return httpx.Response(
            200,
            headers={"Content-Type": "text/event-stream"},
            stream=httpx.ByteStream(b"" if cursor else last),
        )

    with httpx.Client(base_url=smoke_session.ORIGIN, transport=httpx.MockTransport(receive)) as api:
        verify_chat(api, "/api/v1/runs/one")
    assert subscriptions == [None, "last"]


@pytest.mark.parametrize("status", ["running", "succeeded"])
def test_reconnect_requires_a_live_snapshot_after_subscription(status: str) -> None:
    first = b"id: first\nevent: approval_required\ndata: {}\n\n"
    middle = (
        b"id: second\nevent: input_resolved\ndata: {}\n\n"
        b"id: third\nevent: approval_required\ndata: {}\n\n"
    )
    last = (
        b"id: fourth\nevent: input_resolved\ndata: {}\n\n"
        b"id: last\nevent: run_succeeded\ndata: {}\n\n"
    )
    subscriptions: list[str | None] = []
    decisions: list[str] = []
    checked = False

    def receive(request: httpx.Request) -> httpx.Response:
        nonlocal checked
        if request.method == "POST":
            assert request.url.path == "/api/v1/runs/one/resume"
            data = TypeAdapter(dict[str, str | None]).validate_json(request.content)
            assert data["interactionId"] == ("confirmation" if decisions else "textInput")
            decisions.append(data["decision"] or "")
            return httpx.Response(200, json={"status": "queued"})
        if request.url.path == "/api/v1/runs/one":
            if len(subscriptions) == 2 and len(decisions) == 1 and not checked:
                assert subscriptions == [None, "first"]
                checked = True
                return httpx.Response(200, json={"status": status})
            if len(decisions) == 2:
                return httpx.Response(200, json={"status": "succeeded", "result": {}})
            kind = "textInput" if not decisions else "confirmation"
            return httpx.Response(
                200,
                json={
                    "status": "waitingForApproval",
                    "pendingInteraction": {"interactionId": kind, "type": kind},
                },
            )
        cursor = next(iter(request.headers.get_list("Last-Event-ID")), None)
        subscriptions.append(cursor)
        frames = first if not decisions else first + middle
        if len(decisions) == 2:
            frames += last
        data = {None: frames, "first": frames[len(first) :], "third": last}[cursor]
        return httpx.Response(
            200,
            headers={"Content-Type": "text/event-stream"},
            stream=httpx.ByteStream(b": heartbeat\n\n" + data),
        )

    path = "/api/v1/runs/one/events"
    with httpx.Client(base_url=smoke_session.ORIGIN, transport=httpx.MockTransport(receive)) as api:
        if status == "succeeded":
            with pytest.raises(RuntimeError, match="在途"):
                verify_frames(api, path)
        else:
            verify_frames(api, path)
            assert checked
            assert decisions == ["submit", "approve"]
            assert subscriptions == [None, "first", "third", None, "first"]
