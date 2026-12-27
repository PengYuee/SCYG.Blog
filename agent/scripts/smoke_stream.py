"""Exercise authenticated Run HTTP and compare live SSE with durable replay."""

from __future__ import annotations

import json
import time
from typing import TYPE_CHECKING
from uuid import uuid4

from pydantic import BaseModel, Field, TypeAdapter

from scripts.smoke_session import ORIGIN

if TYPE_CHECKING:
    from collections.abc import Iterator

    import httpx

type Frame = tuple[str, bytes]


class Interaction(BaseModel):
    interaction_id: str = Field(alias="interactionId", min_length=1)
    type: str


def request_json(
    client: httpx.Client,
    path: str,
    *,
    body: bytes | None = None,
    key: str = "",
    method: str | None = None,
) -> dict[str, object]:
    headers = {"Content-Type": "application/json"}
    if body is not None or method == "POST":
        headers.update({"Origin": ORIGIN, "X-CSRF-Protection": "1"})
    if key:
        headers["Idempotency-Key"] = key
    response = client.request(
        method or ("GET" if body is None else "POST"),
        path,
        content=body,
        headers=headers,
        timeout=30,
    )
    _ = response.raise_for_status()
    return response_json(response)


def response_json(response: httpx.Response) -> dict[str, object]:
    return TypeAdapter(dict[str, object]).validate_json(response.content)


def durable_frames(response: httpx.Response) -> Iterator[Frame]:
    deadline = time.monotonic() + 180
    pending = bytearray()
    for chunk in response.iter_raw():
        if time.monotonic() >= deadline:
            message = "事件流未在限定时间内结束"
            raise RuntimeError(message)
        pending.extend(chunk)
        while b"\n\n" in pending:
            frame, _, pending = pending.partition(b"\n\n")
            for line in frame.splitlines():
                if line.startswith(b"id:"):
                    cursor = line[3:].strip().decode("ascii")
                    if not cursor:
                        message = "持久帧缺少游标"
                        raise RuntimeError(message)
                    yield cursor, bytes(frame)
                    break
    if pending:
        message = "事件流在帧结束前中断"
        raise RuntimeError(message)


def collect_frames(
    client: httpx.Client,
    path: str,
    cursor: str = "",
    *,
    until_interaction: bool = False,
    require_active: bool = False,
) -> list[Frame]:
    headers = {"Accept": "text/event-stream", "Accept-Encoding": "identity"}
    if cursor:
        headers["Last-Event-ID"] = cursor
    with client.stream("GET", path, headers=headers, timeout=95) as response:
        _ = response.raise_for_status()
        if require_active:
            run = request_json(client, path.removesuffix("/events"))
            if run["status"] not in {"queued", "running"}:
                message = "重订建立时任务已不在执行中。不能证明在途补发"
                raise RuntimeError(message)
        if response.headers["content-type"].split(";", 1)[0] != "text/event-stream":
            message = "Expected the real SSE response"
            raise RuntimeError(message)
        frames: list[Frame] = []
        for item in durable_frames(response):
            frames.append(item)
            if until_interaction and b"event: approval_required" in item[1].splitlines():
                return frames
        if until_interaction:
            message = "写作任务未进入预期交互"
            raise RuntimeError(message)
        return frames


def verify_result(client: httpx.Client, path: str, frames: list[Frame]) -> None:
    if not frames or b"event: run_succeeded" not in frames[-1][1].splitlines():
        message = "事件流缺少成功终态"
        raise RuntimeError(message)
    snapshot = request_json(client, path)
    if snapshot["status"] != "succeeded" or snapshot.get("result") is None:
        message = "模型结果未持久化"
        raise RuntimeError(message)
    if len(dict(frames)) != len(frames):
        message = "事件游标重复"
        raise RuntimeError(message)


def verify_chat(client: httpx.Client, path: str) -> None:
    # 普通对话可能只有成功终帧。以该游标重订时不能重复交付。
    events = path + "/events"
    frames = collect_frames(client, events)
    verify_result(client, path, frames)
    if collect_frames(client, events, frames[0][0]) != frames[1:]:
        message = "对话游标回放与持久帧不一致"
        raise RuntimeError(message)


def reply(client: httpx.Client, path: str, kind: str) -> None:
    snapshot = request_json(client, path)
    pending = Interaction.model_validate(snapshot["pendingInteraction"])
    if snapshot["status"] != "waitingForApproval" or pending.type != kind:
        message = "写作任务的交互阶段不符"
        raise RuntimeError(message)
    text = kind == "textInput"
    body = {
        "interactionId": pending.interaction_id,
        "decision": "submit" if text else "approve",
        "payload": "用中文写约一百字的虚构儿童故事。不要引用资料。" if text else None,
    }
    _ = request_json(client, path + "/resume", body=json.dumps(body).encode(), key=str(uuid4()))


def verify_frames(client: httpx.Client, events_path: str) -> None:
    """断开后提交要求。重订应先补发回应再实时收到确认请求。"""
    path = events_path.removesuffix("/events")
    first = collect_frames(client, events_path, until_interaction=True)
    cursor = first[-1][0]
    reply(client, path, "textInput")
    middle = collect_frames(
        client, events_path, cursor, require_active=True, until_interaction=True
    )
    reply(client, path, "confirmation")
    last = collect_frames(client, events_path, middle[-1][0])
    for batch in (middle, last):
        if not batch or b"event: input_resolved" not in batch[0][1].splitlines():
            message = "断开期间的交互回应未补发"
            raise RuntimeError(message)
    frames = collect_frames(client, events_path)
    verify_result(client, path, frames)
    replay = collect_frames(client, events_path, cursor)
    if first + middle + last != frames or replay != middle + last:
        message = "Last-Event-ID 回放丢失或重复交付持久帧"
        raise RuntimeError(message)
