"""AgentRunner boundary between recipes and the lease Worker."""

from dataclasses import dataclass
from typing import Protocol

from scyg_agent.agents.contracts import (
    OUTPUT_SCHEMA_VERSION,
    AgentFailure,
    Capability,
    CapabilityOutput,
    InteractionRequest,
    InvalidCapabilityOutputError,
    output_digest,
    output_payload,
)
from scyg_agent.agents.recipes import default_recipe_registry
from scyg_agent.domain.ports.terminal_commit import TerminalResult
from scyg_agent.domain.runs import Run
from scyg_agent.domain.runs.repository_values import RunLease


@dataclass(frozen=True, slots=True)
class AgentSucceeded:
    """Carry one capability-checked terminal result to the Worker."""

    capability: Capability
    output: CapabilityOutput

    def __post_init__(self) -> None:
        """Reject a result whose concrete schema does not match the capability."""
        recipe = default_recipe_registry().for_capability(self.capability)
        if type(self.output) is not recipe.output_schema:
            reason = f"{self.capability.value} requires {recipe.output_schema.__name__}"
            raise InvalidCapabilityOutputError(reason)

    def terminal_result(self) -> TerminalResult:
        """Return the canonical result payload for atomic persistence."""
        return TerminalResult(
            OUTPUT_SCHEMA_VERSION,
            self.capability.value,
            output_payload(self.output),
            output_digest(self.output),
        )


@dataclass(frozen=True, slots=True)
class AgentWaitingForApproval:
    """Carry one sanitized approval request without a terminal result."""

    request: InteractionRequest


@dataclass(frozen=True, slots=True)
class AgentFailed:
    """Carry one stable, secret-free failure to the Worker."""

    failure: AgentFailure


type AgentRunOutcome = AgentSucceeded | AgentWaitingForApproval | AgentFailed


class AgentRunner(Protocol):
    """Execute or resume a recipe under the Worker lease boundary."""

    async def execute(self, run: Run, lease: RunLease) -> AgentRunOutcome:
        """执行已认领的任务, 由执行器根据持久化交互和检查点恢复进度."""
        ...
