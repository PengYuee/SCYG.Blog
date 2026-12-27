"""Verify interaction and event boundaries without a PostgreSQL endpoint."""

from uuid import UUID

import pytest

from scyg_agent.adapters.database.journal_records import EventRecord
from scyg_agent.agents.contracts import ApprovalRequest
from scyg_agent.application import run_resume
from scyg_agent.application.control import ControlError, ResumeCommand
from scyg_agent.application.run_cancellation import cancel_in_session
from scyg_agent.application.run_resume import resume_in_session
from scyg_agent.domain.runs import ContentScope
from tests.adapters.database.scripted_session_support import (
    INTERACTION_ID,
    NOW,
    RUN_ID,
    FakeResult,
    ScriptedSession,
    interaction,
    run,
    session,
)

APPROVAL = ApprovalRequest(interaction_id=str(INTERACTION_ID), title="Draft", outline="Outline")
COMMAND = ResumeCommand(str(RUN_ID), str(INTERACTION_ID), "approve", None)


@pytest.mark.anyio
@pytest.mark.parametrize(
    "stored",
    [
        None,
        {"prompt": "Continue?"},
        {**APPROVAL.model_dump(mode="json"), "interaction_id": "int_wrong"},
        {
            "kind": "text_input",
            "interaction_id": str(INTERACTION_ID),
            "title": "Requirements",
            "prompt": "Describe",
        },
    ],
)
async def test_invalid_approval_stays_pending(
    monkeypatch: pytest.MonkeyPatch, stored: dict[str, object] | None
) -> None:
    row = run("waiting_input", INTERACTION_ID)
    pending = interaction("pending", None)
    pending.kind = "confirmation"
    pending.request_payload = stored
    script = ScriptedSession(
        [
            FakeResult(row),
            FakeResult(pending),
            FakeResult(NOW),
            FakeResult(),
            FakeResult(0),
            FakeResult(),
        ]
    )

    with pytest.raises(ControlError) as error:
        await resume_in_session(
            session(monkeypatch, script), "user-t12", COMMAND, ContentScope.AUTHOR, "agent_events"
        )

    assert error.value.code == "INTERNAL"
    assert row.status == "waiting_input"
    assert pending.status == "pending"
    assert pending.decision is None
    assert not script.added


@pytest.mark.anyio
@pytest.mark.parametrize("payload", [None, b"null", b'{"note":"keep"}'])
async def test_confirmation_preserves_optional_response(
    monkeypatch: pytest.MonkeyPatch, payload: bytes | None
) -> None:
    row = run("waiting_input", INTERACTION_ID)
    pending = interaction("pending", None)
    pending.kind = "confirmation"
    pending.request_payload = APPROVAL.model_dump(mode="json")
    script = ScriptedSession(
        [
            FakeResult(row),
            FakeResult(pending),
            FakeResult(NOW),
            FakeResult(),
            FakeResult(0),
            FakeResult(),
        ]
    )
    command = ResumeCommand(str(RUN_ID), str(INTERACTION_ID), "reject", payload)

    await resume_in_session(
        session(monkeypatch, script), "user-t12", command, ContentScope.AUTHOR, "agent_events"
    )

    assert pending.payload_present is (payload is not None)
    assert pending.response_payload == (
        {"note": "keep"} if payload not in (None, b"null") else None
    )
    assert pending.decision == "reject"
    assert row.status == "pending_resume"
    assert row.pending_interaction_id is None
    assert [item.kind for item in script.added if isinstance(item, EventRecord)] == [
        "input_resolved"
    ]


@pytest.mark.anyio
async def test_partial_cancel_batch_aborts_control_transaction(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    conflict = FakeResult(rows=(EventRecord(event_id="evt_existing"),))
    script = ScriptedSession([FakeResult(run()), FakeResult(NOW), conflict])

    with pytest.raises(ControlError) as error:
        _ = await cancel_in_session(
            session(monkeypatch, script),
            "user-t12",
            str(RUN_ID),
            ContentScope.AUTHOR,
            "agent_events",
        )
    assert error.value.code == "INTERNAL"


@pytest.mark.anyio
async def test_conflicting_resume_event_aborts_control_transaction(
    monkeypatch: pytest.MonkeyPatch,
) -> None:
    identity = UUID("cf5c1b73-5325-4731-afcd-d933c687a673")
    monkeypatch.setattr(run_resume, "uuid4", lambda: identity)
    existing = EventRecord(event_id=f"evt_{identity.hex}", run_id="run_other", payload={})
    pending = interaction("pending", None)
    pending.kind = "confirmation"
    pending.request_payload = APPROVAL.model_dump(mode="json")
    script = ScriptedSession(
        [
            FakeResult(run("waiting_input", INTERACTION_ID)),
            FakeResult(pending),
            FakeResult(NOW),
            FakeResult(rows=(existing,)),
        ]
    )
    with pytest.raises(ControlError) as error:
        await resume_in_session(
            session(monkeypatch, script), "user-t12", COMMAND, ContentScope.AUTHOR, "agent_events"
        )
    assert error.value.code == "INTERNAL"
