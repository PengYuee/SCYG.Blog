"""Closed server-owned Agent recipe catalog."""

from dataclasses import dataclass
from typing import Final, Literal

from scyg_agent.domain.runs import RuntimeKind, TaskType

from .contracts import (
    ArticleDraft,
    Capability,
    CapabilityInput,
    CapabilityOutput,
    ChatInput,
    ChatResponse,
    PolishInput,
    PolishResponse,
    RecipeId,
    SearchInput,
    SearchResponse,
    WritingInput,
)
from .tool_catalog import ReadToolName


@dataclass(frozen=True, slots=True)
class AgentRecipe:
    """Describe one executable capability contract without framework objects."""

    recipe_id: RecipeId
    version: str
    capability: Capability
    input_schema: type[CapabilityInput]
    output_schema: type[CapabilityOutput]
    task_type: TaskType
    runtime_kind: RuntimeKind
    input_field: str
    prompt: str
    model_tier: Literal["fast", "standard", "strong"]
    tool_names: tuple[ReadToolName, ...] = ()


class InvalidRecipeRegistryError(ValueError):
    """Reject a recipe catalog that is incomplete or ambiguous."""


@dataclass(frozen=True, slots=True)
class RecipeRegistry:
    """Hold the complete immutable recipe catalog."""

    recipes: tuple[AgentRecipe, ...]

    def __post_init__(self) -> None:
        """Reject duplicate or incomplete recipe keys."""
        keys = {(recipe.recipe_id, recipe.version) for recipe in self.recipes}
        capabilities = {recipe.capability for recipe in self.recipes}
        if (
            len(keys) != len(self.recipes)
            or len(self.recipes) != len(Capability)
            or capabilities != set(Capability)
            or any(
                recipe.version != "v1"
                or not recipe.prompt
                or recipe.input_field not in recipe.input_schema.model_fields
                for recipe in self.recipes
            )
            or any(
                len(set(recipe.tool_names)) != len(recipe.tool_names)
                or (
                    recipe.recipe_id not in {RecipeId.SEARCH_V1, RecipeId.WRITING_V1}
                    and bool(recipe.tool_names)
                )
                for recipe in self.recipes
            )
        ):
            raise InvalidRecipeRegistryError

    def for_capability(self, capability: Capability) -> AgentRecipe:
        """返回创建任务时该能力唯一对应的配方."""
        return next(recipe for recipe in self.recipes if recipe.capability is capability)

    def resolve(self, recipe_id: RecipeId, version: str) -> AgentRecipe | None:
        """Return the exact server-approved recipe or no match."""
        return next(
            (
                recipe
                for recipe in self.recipes
                if recipe.recipe_id is recipe_id and recipe.version == version
            ),
            None,
        )


SEARCH_PROMPT: Final = (
    "Search the site using registered Blog management read tools. Cite only articles "
    "returned for the current user, including authorized drafts and archived articles. "
    "Use search_articles for title/digest keywords and filters, rag_search_articles for "
    "natural-language questions about article content, and get_article when the full "
    "article is needed. Choose or combine these tools; RAG unavailable does not mean "
    "the site has no matches. Use numeric article IDs; never invent evidence. "
    "Return a concise structured result."
)
WRITING_PROMPT: Final = "Write a structured article draft from the supplied topic and requirements."
POLISH_PROMPT: Final = "Polish the supplied prose without inventing facts."
CHAT_PROMPT: Final = "Answer the user clearly and concisely."


_DEFAULT_REGISTRY: Final = RecipeRegistry(
    (
        AgentRecipe(
            RecipeId.SEARCH_V1,
            "v1",
            Capability.SEARCH,
            SearchInput,
            SearchResponse,
            TaskType.RESEARCH,
            RuntimeKind.DEEP,
            "query",
            SEARCH_PROMPT,
            "standard",
            (
                ReadToolName.SEARCH_ARTICLES,
                ReadToolName.GET_ARTICLE,
                ReadToolName.RAG_SEARCH_ARTICLES,
            ),
        ),
        AgentRecipe(
            RecipeId.WRITING_V1,
            "v1",
            Capability.WRITE,
            WritingInput,
            ArticleDraft,
            TaskType.COMPOSE,
            RuntimeKind.DEEP,
            "topic",
            WRITING_PROMPT,
            "standard",
            (ReadToolName.SEARCH_ARTICLES, ReadToolName.GET_ARTICLE),
        ),
        AgentRecipe(
            RecipeId.POLISH_V1,
            "v1",
            Capability.POLISH,
            PolishInput,
            PolishResponse,
            TaskType.POLISH,
            RuntimeKind.SIMPLE,
            "content",
            POLISH_PROMPT,
            "fast",
        ),
        AgentRecipe(
            RecipeId.CHAT_V1,
            "v1",
            Capability.CHAT,
            ChatInput,
            ChatResponse,
            TaskType.QUESTION,
            RuntimeKind.SIMPLE,
            "message",
            CHAT_PROMPT,
            "standard",
        ),
    )
)


def default_recipe_registry() -> RecipeRegistry:
    """创建、执行和校验共用同一份不可变目录."""
    return _DEFAULT_REGISTRY
