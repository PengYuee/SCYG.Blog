"""Application-owned request context for Agent execution."""

from dataclasses import dataclass, field
from enum import StrEnum

from scyg_agent.domain.runs import ContentScope, UserId

from .contracts import Capability, RecipeId
from .execution import ExecutionDispatch
from .public_policy import PublicAttemptBudget
from .recipes import default_recipe_registry

MAX_LOCALE_LENGTH = 32


class InvalidAgentContextError(ValueError):
    """Reject an invalid application-owned Agent request context."""


class Quality(StrEnum):
    """Closed model quality policy selected by Blog-facing application code."""

    FAST = "fast"
    STANDARD = "standard"
    STRONG = "strong"


@dataclass(frozen=True, slots=True)
class AgentRequestContext:
    """Carry authenticated ownership and bounded request metadata."""

    owner_user_id: UserId
    run_id: str
    capability: Capability
    recipe_id: RecipeId
    recipe_version: str
    locale: str
    quality: Quality
    execution_guard: ExecutionDispatch
    content_scope: ContentScope = field(kw_only=True)
    public_budget: PublicAttemptBudget | None = None
    authorized_article_ids: set[int] = field(default_factory=set)
    rag_source_versions: dict[int, int] = field(default_factory=dict)
    search_max_results: int = 5
    scopes: tuple[str, ...] = ()

    def __post_init__(self) -> None:
        """Reject a context whose recipe identity disagrees with capability."""
        if type(self.content_scope) is not ContentScope:
            raise InvalidAgentContextError
        if self.content_scope is ContentScope.PUBLIC and (
            self.capability is not Capability.SEARCH or self.public_budget is None
        ):
            raise InvalidAgentContextError
        recipe = default_recipe_registry().for_capability(self.capability)
        if self.recipe_id is not recipe.recipe_id or self.recipe_version != recipe.version:
            raise InvalidAgentContextError
        if not self.locale or len(self.locale) > MAX_LOCALE_LENGTH:
            raise InvalidAgentContextError


__all__ = ["AgentRequestContext", "Quality"]
