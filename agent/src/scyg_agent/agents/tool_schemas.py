"""Strict model arguments and the SDK schemas that add the injected runtime."""

from typing import Annotated, ClassVar, override

from langchain_core.tools import InjectedToolArg, StructuredTool
from pydantic import BaseModel, ConfigDict, Field

from .tool_catalog import ReadToolName, ToolAccessDeniedError

_MAX_RESOURCE_ID = 2**63 - 1


class _PageArgs(BaseModel):
    """Strict management pagination for article queries."""

    model_config: ClassVar[ConfigDict] = ConfigDict(extra="forbid", strict=True, frozen=True)
    query: Annotated[str, Field(max_length=500)] = ""
    page: Annotated[int, Field(ge=1, le=2**32 - 1)] = 1
    page_size: Annotated[int, Field(ge=1, le=100)] = 20
    sort: Annotated[str, Field(max_length=100)] = ""


class SearchArgs(_PageArgs):
    """关键词和文章筛选条件."""

    status: Annotated[
        int,
        Field(
            ge=0,
            le=3,
            description=(
                "Article status: 0=no filter, 1=draft, 2=published, 3=archived. "
                "Public search accepts only 0 or 2."
            ),
        ),
    ] = 0
    article_type_id: Annotated[int, Field(ge=0, le=_MAX_RESOURCE_ID)] = 0
    tag_id: Annotated[int, Field(ge=0, le=_MAX_RESOURCE_ID)] = 0


class ArticleArgs(BaseModel):
    """读取一篇文章所需的编号."""

    model_config: ClassVar[ConfigDict] = ConfigDict(extra="forbid", strict=True, frozen=True)
    article_id: Annotated[int, Field(ge=1, le=_MAX_RESOURCE_ID)]


class RagArgs(BaseModel):
    """语义检索的问题与返回上限."""

    model_config: ClassVar[ConfigDict] = ConfigDict(extra="forbid", strict=True, frozen=True)
    query: Annotated[str, Field(min_length=1, max_length=500, pattern=r"\S")]
    max_results: Annotated[int, Field(ge=1, le=20)] = 5


class RagRuntimeArgs(RagArgs):
    """包含框架注入上下文的语义检索参数."""

    runtime: Annotated[object, InjectedToolArg]


class SearchRuntimeArgs(SearchArgs):
    """包含框架注入上下文的关键词检索参数."""

    runtime: Annotated[object, InjectedToolArg]


class ArticleRuntimeArgs(ArticleArgs):
    """包含框架注入上下文的文章读取参数."""

    runtime: Annotated[object, InjectedToolArg]


class ReadTool(StructuredTool):
    """Supply the strict public schema instead of the SDK's subset schema."""

    @property
    @override
    def tool_call_schema(self) -> type[BaseModel]:
        """Return model arguments only, without the injected runtime field."""
        if self.name == ReadToolName.SEARCH_ARTICLES:
            return SearchArgs
        if self.name == ReadToolName.GET_ARTICLE:
            return ArticleArgs
        if self.name == ReadToolName.RAG_SEARCH_ARTICLES:
            return RagArgs
        raise ToolAccessDeniedError
