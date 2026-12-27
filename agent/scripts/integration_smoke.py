"""Exercise APISIX -> Blog IAM session -> Agent RPC -> provider -> durable result and SSE."""

from __future__ import annotations

import argparse
import os
from http import HTTPStatus
from typing import TYPE_CHECKING
from uuid import uuid4

import httpx
from pydantic import BaseModel, Field

from scripts.smoke_session import check_config, gateway, login
from scripts.smoke_stream import request_json, response_json, verify_chat, verify_frames

if TYPE_CHECKING:
    from collections.abc import Callable


class SmokeArguments(argparse.Namespace):
    compose_project: str = ""
    check_config: bool = False


class User(BaseModel):
    id: str


class Session(BaseModel):
    user: User
    all_permissions: bool = Field(alias="allPermissions")
    permissions: list[str]


def expect_error(status: int, operation: Callable[[], object]) -> None:
    try:
        _ = operation()
    except httpx.HTTPStatusError as error:
        if error.response.status_code != status:
            message = f"Expected HTTP {status}, received {error.response.status_code}"
            raise RuntimeError(message) from None
        request_id = error.response.headers["X-Request-ID"]
        if not request_id or response_json(error.response).get("requestId") != request_id:
            message = "The HTTP error and its response header must share one request ID"
            raise RuntimeError(message) from None
        return
    message = f"Expected HTTP {status}, but the request succeeded"
    raise RuntimeError(message)


def main() -> None:
    parser = argparse.ArgumentParser(description=__doc__)
    _ = parser.add_argument("--compose-project", required=True)
    _ = parser.add_argument("--check-config", action="store_true")
    arguments = parser.parse_args(namespace=SmokeArguments())
    certificate = check_config(arguments.compose_project)
    if arguments.check_config:
        return
    if os.environ.get("SCYG_QA_CONFIRM") != "isolated":
        message = "请先确认隔离验收及模型费用"
        raise SystemExit(message)
    with gateway(arguments.compose_project, certificate) as client:
        for path in ("/ready", "/internal/iam/permissions"):
            if client.get(path).status_code != HTTPStatus.NOT_FOUND:
                message = f"网关不应开放 {path}"
                raise RuntimeError(message)
        key = str(uuid4())
        expect_error(
            401,
            lambda: request_json(
                client,
                "/api/v1/ai/chat",
                body=b'{"message":"unauthenticated"}',
                key=key,
            ),
        )
        login(client)
        session = Session.model_validate(request_json(client, "/api/v1/auth/me"))
        if not session.all_permissions and not {"article.read", "ai.use"}.issubset(
            session.permissions
        ):
            message = "当前验收账号缺少作者 AI 双权限"
            raise RuntimeError(message)
        client.headers["X-Expected-User-Id"] = session.user.id
        # Business validation failure must not consume the UUID key.
        expect_error(
            400,
            lambda: request_json(
                client,
                "/api/v1/ai/chat",
                body=b"null",
                key=key,
            ),
        )
        created = request_json(
            client,
            "/api/v1/ai/chat",
            body=b'{"message":"Reply briefly with a greeting."}',
            key=key,
        )
        run_id = str(created["runId"])
        run_path = f"/api/v1/runs/{run_id}"
        # Replay precedes interpretation of business-invalid input.
        replay = request_json(client, "/api/v1/ai/chat", body=b"null", key=key)
        if replay["runId"] != run_id:
            message = "Idempotent create returned another resource"
            raise RuntimeError(message)
        verify_chat(client, run_path)
        replay = request_json(client, "/api/v1/ai/chat", body=b"null", key=key)
        if (
            replay["runId"] != run_id
            or replay["status"] != "succeeded"
            or replay.get("result") is None
        ):
            message = "Replay did not return the current durable resource"
            raise RuntimeError(message)
        # Successful keys are shared with bodyless cancellation and resume.
        cancelled_replay = request_json(client, run_path + "/cancel", key=key, method="POST")
        resumed_replay = request_json(
            client,
            run_path + "/resume",
            body=b'{"interactionId":"probe-interaction","decision":"approve","payload":null}',
            key=key,
        )
        if any(
            value["runId"] != run_id or value["status"] != "succeeded"
            for value in (cancelled_replay, resumed_replay)
        ):
            message = "Cross-RPC successful-key replay did not retain its current resource"
            raise RuntimeError(message)
        expect_error(
            409,
            lambda: request_json(
                client,
                run_path + "/cancel",
                key=str(uuid4()),
                method="POST",
            ),
        )
        writing = request_json(
            client,
            "/api/v1/ai/write",
            body=b'{"topic":"A fictional moon garden","request_requirements":true}',
            key=str(uuid4()),
        )
        verify_frames(client, f"/api/v1/runs/{writing['runId']}/events")
    print("Blog/Agent real business smoke passed: provider result, key replay and SSE")


if __name__ == "__main__":
    main()
