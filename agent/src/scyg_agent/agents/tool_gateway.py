"""从可信运行上下文授权现有 Blog 只读 RPC, 不读取 checkpoint 权限."""

import hashlib
import json
from dataclasses import asdict
from datetime import UTC, datetime
from typing import Protocol, assert_never
from uuid import uuid4

import anyio
from langchain_core.tools import BaseTool
from langgraph.prebuilt import ToolRuntime

from scyg_agent.adapters.blog_grpc.contracts import (
    ArticleId,
    ArticleResult,
    ArticleSucceeded,
    BlogCommand,
    BlogFailure,
    BlogResult,
    BlogUserId,
    CorrelationId,
    GetArticle,
    RequestId,
    RequestIdentity,
    RpcDispatch,
    SearchArticles,
    SearchSucceeded,
)
from scyg_agent.adapters.blog_grpc.contracts import FailureKind as BlogFailureKind
from scyg_agent.adapters.embedding import EmbeddingError
from scyg_agent.adapters.vector_store import VectorStoreError
from scyg_agent.domain.runs import ContentScope, RunId, ToolCallId
from scyg_agent.observability.events import Event, current_attempt
from scyg_agent.rag_search_settings import RagSearchSettings

from .context import AgentRequestContext
from .execution import ExecutionLeaseLostError
from .public_policy import EXECUTION_TIME_LIMIT, READ_CHARACTER_LIMIT, PolicyLimitError
from .rag_search import RagSearch
from .rag_sources import RagSourceInvalidatedError
from .recipes import AgentRecipe, RecipeRegistry
from .tool_authorization import (
    PUBLISHED_ARTICLE_STATUS,
    ReadAuthorization,
    authorize_result,
)
from .tool_catalog import ReadToolName, ToolAccessDeniedError
from .tool_schemas import (
    ArticleArgs,
    ArticleRuntimeArgs,
    RagArgs,
    RagRuntimeArgs,
    ReadTool,
    SearchArgs,
    SearchRuntimeArgs,
)

__all__ = ["BlogReadClient", "BlogReadGateway", "BlogToolFailureError", "ToolAccessDeniedError"]


class BlogReadClient(Protocol):
    """复用应用拥有的 Blog 客户端和既有截止期."""

    async def invoke(
        self, tool_name: str, version: str, command: BlogCommand, *, dispatch: RpcDispatch
    ) -> BlogResult:
        """Start the final RPC inside the supplied cancellation fence."""
        ...


class BlogToolFailureError(Exception):
    """稳定、无底层服务详情的工具依赖失败."""

    retryable: bool

    def __init__(self, *, retryable: bool) -> None:
        """仅携带稳定的依赖重试策略."""
        self.retryable = retryable
        super().__init__("Agent Blog tool failed")


def _log_retrieval_failure(error: EmbeddingError | VectorStoreError | BlogToolFailureError) -> None:
    log = current_attempt()
    if log is None:
        return
    match error:
        case EmbeddingError():
            log.emit(
                Event.RAG_UNAVAILABLE,
                error_code=error.kind.value,
                provider_status=error.status_code,
            )
            return
        case VectorStoreError():
            log.emit(Event.RAG_UNAVAILABLE, error_code="vector_error")
            return
        case BlogToolFailureError():
            log.emit(Event.RAG_UNAVAILABLE, error_code="tool_error")
            return
    assert_never(error)


class BlogReadGateway:
    """唯一只读工具适配器; 每次调用都重新检查服务器 Recipe 和上下文."""

    _client: BlogReadClient
    _rag: RagSearch | None
    _rag_settings: RagSearchSettings
    middleware: ReadAuthorization

    def __init__(
        self,
        client: BlogReadClient,
        registry: RecipeRegistry,
        rag: RagSearch | None = None,
        *,
        rag_settings: RagSearchSettings | None = None,
    ) -> None:
        """构造固定只读工具, 不接管 Blog 客户端生命周期."""
        self._client = client
        self._rag = rag
        self._rag_settings = (
            rag.settings if rag is not None else (rag_settings or RagSearchSettings())
        )

        tools = {
            ReadToolName.RAG_SEARCH_ARTICLES: ReadTool.from_function(
                coroutine=self._rag_search_articles,
                name=ReadToolName.RAG_SEARCH_ARTICLES.value,
                description=(
                    "Find authorized passages by semantic meaning. Use for natural-language "
                    "questions about article content; returns current versions, sections and "
                    "bounded excerpts, not full articles. unavailable is not a no-match result."
                ),
                args_schema=RagRuntimeArgs,
            ),
            ReadToolName.SEARCH_ARTICLES: ReadTool.from_function(
                coroutine=self._search_articles,
                name=ReadToolName.SEARCH_ARTICLES.value,
                description="Search authorized Blog management articles by filters and page.",
                args_schema=SearchRuntimeArgs,
            ),
            ReadToolName.GET_ARTICLE: ReadTool.from_function(
                coroutine=self._get_article,
                name=ReadToolName.GET_ARTICLE.value,
                description=(
                    "Read an authorized draft, published or archived article by numeric ID."
                ),
                args_schema=ArticleRuntimeArgs,
            ),
        }
        self.middleware = ReadAuthorization(registry, tools)

    def tools_for(self, recipe: AgentRecipe) -> tuple[BaseTool, ...]:
        """只接受注册表拥有的 Recipe 实例, 模型不能扩充目录."""
        return self.middleware.tools_for(recipe)

    async def _search_articles(
        self, runtime: ToolRuntime[AgentRequestContext, object], **arguments: object
    ) -> dict[str, object]:
        context = self.middleware.authorize_runtime(ReadToolName.SEARCH_ARTICLES, runtime)
        args = SearchArgs.model_validate(arguments)
        page_size = args.page_size
        if context.public_budget is not None:
            page_size = min(page_size, context.public_budget.settings.max_results)
        command = SearchArticles(
            self._identity(context, runtime),
            BlogUserId(context.owner_user_id.value),
            args.query,
            args.page,
            page_size,
            args.status,
            args.article_type_id,
            args.tag_id,
            args.sort,
            content_scope=context.content_scope,
        )
        result = await self._invoke(ReadToolName.SEARCH_ARTICLES, command, context)
        if not isinstance(result, SearchSucceeded):
            raise BlogToolFailureError(retryable=False)
        payload: dict[str, object] = {
            "articles": [asdict(article) for article in result.articles],
            "page": result.page,
            "page_size": result.page_size,
            "total_items": result.total_items,
            "total_pages": result.total_pages,
        }
        authorize_result(context, payload, result.articles)
        return payload

    async def _get_article(
        self, article_id: int, runtime: ToolRuntime[AgentRequestContext, object]
    ) -> dict[str, object]:
        context = self.middleware.authorize_runtime(ReadToolName.GET_ARTICLE, runtime)
        command = GetArticle(
            self._identity(context, runtime),
            BlogUserId(context.owner_user_id.value),
            ArticleId(article_id),
            content_scope=context.content_scope,
        )
        result = await self._invoke(ReadToolName.GET_ARTICLE, command, context)
        if not isinstance(result, ArticleSucceeded) or result.article.article_id != article_id:
            raise BlogToolFailureError(retryable=False)
        payload = asdict(result.article)
        authorize_result(context, payload, (result.article,))
        return payload

    async def _rag_search_articles(
        self, query: str, runtime: ToolRuntime[AgentRequestContext, object], max_results: int = 5
    ) -> dict[str, object]:
        context = self.middleware.authorize_runtime(ReadToolName.RAG_SEARCH_ARTICLES, runtime)
        args = RagArgs(query=query, max_results=max_results)
        budget = context.public_budget
        if budget is not None:
            budget.reserve_tool()
        timeout = float(self._rag_settings.timeout_seconds)
        if budget is not None:
            timeout = min(timeout, (budget.deadline - datetime.now(UTC)).total_seconds())
        try:
            with anyio.fail_after(max(0, timeout)):
                rag = self._rag
                if rag is not None:

                    async def read(article_id: int) -> ArticleResult | None:
                        return await self._rag_candidate(context, runtime, article_id)

                    try:
                        return await rag.search(args.query, args.max_results, context, read)
                    except (EmbeddingError, VectorStoreError, BlogToolFailureError) as error:
                        _log_retrieval_failure(error)
                        if budget is not None:
                            budget.check_deadline()
                return await self._rag_unavailable(context, args.query)
        except TimeoutError:
            raise PolicyLimitError(EXECUTION_TIME_LIMIT) from None

    async def _rag_unavailable(self, context: AgentRequestContext, query: str) -> dict[str, object]:
        payload: dict[str, object] = {
            "query": query,
            "status": "unavailable",
            "message": "Article semantic retrieval is unavailable; other read tools remain usable.",
            "articles": [],
        }
        if len(json.dumps(payload, ensure_ascii=False)) > self._rag_settings.result_max_chars:
            raise PolicyLimitError(READ_CHARACTER_LIMIT)

        async def unavailable_result() -> dict[str, object]:
            if context.public_budget is not None:
                context.public_budget.authorize_result(payload)
            return payload

        return await context.execution_guard.dispatch(unavailable_result)

    async def _rag_candidate(
        self,
        context: AgentRequestContext,
        runtime: ToolRuntime[AgentRequestContext, object],
        article_id: int,
    ) -> ArticleResult | None:
        command = GetArticle(
            self._identity(context, runtime),
            BlogUserId(context.owner_user_id.value),
            ArticleId(article_id),
            content_scope=context.content_scope,
        )
        result = await self._dispatch(
            ReadToolName.GET_ARTICLE, command, context, allow_unreadable=True
        )
        if isinstance(result, BlogFailure):
            return None
        if not isinstance(result, ArticleSucceeded):
            raise BlogToolFailureError(retryable=False)
        return result.article

    @staticmethod
    def _fixed_identity(context: AgentRequestContext, stage: str) -> RequestIdentity:
        digest = hashlib.sha256(f"{context.run_id}:{stage}".encode()).hexdigest()
        return RequestIdentity(
            RequestId(f"req_{uuid4().hex}"),
            CorrelationId(context.run_id),
            RunId(context.run_id),
            ToolCallId(f"tool_{digest}"),
        )

    async def search_references(
        self, context: AgentRequestContext, query: str
    ) -> list[dict[str, object]]:
        """Read only frozen candidate metadata into the writing checkpoint."""
        self.middleware.authorize_fixed_context(context, ReadToolName.SEARCH_ARTICLES)
        args = SearchArgs(query=query, page=1, page_size=5)
        command = SearchArticles(
            self._fixed_identity(context, "writing-candidates"),
            BlogUserId(context.owner_user_id.value),
            args.query,
            1,
            5,
            args.status,
            args.article_type_id,
            args.tag_id,
            args.sort,
            content_scope=context.content_scope,
        )
        result = await self._invoke(ReadToolName.SEARCH_ARTICLES, command, context)
        if not isinstance(result, SearchSucceeded):
            raise BlogToolFailureError(retryable=False)
        candidates: list[dict[str, object]] = [
            dict[str, object](
                article_id=int(article.article_id),
                title=article.title,
                digest=article.digest,
                status={1: "draft", 2: "published", 3: "archived"}[article.status],
            )
            for article in result.articles
            if int(article.article_id) <= 2**53 - 1
        ][:5]
        return candidates

    async def read_reference(
        self, context: AgentRequestContext, article_id: int
    ) -> dict[str, object]:
        """Reauthorize each selected source under the current database lease."""
        self.middleware.authorize_fixed_context(context, ReadToolName.GET_ARTICLE)
        _ = ArticleArgs(article_id=article_id)
        command = GetArticle(
            self._fixed_identity(context, f"writing-reference:{article_id}"),
            BlogUserId(context.owner_user_id.value),
            ArticleId(article_id),
            content_scope=context.content_scope,
        )
        result = await self._invoke(ReadToolName.GET_ARTICLE, command, context)
        if not isinstance(result, ArticleSucceeded) or int(result.article.article_id) != article_id:
            raise BlogToolFailureError(retryable=False)
        payload = asdict(result.article)
        authorize_result(context, payload, (result.article,))
        return payload

    async def reauthorize_sources(
        self, context: AgentRequestContext, article_ids: set[int]
    ) -> None:
        """Validate checkpoint visibility, never serialize fresh bodies into model input.

        One existing public GetArticle RPC per persisted identity, bounded by the
        checkpoint identity-size limit and the original execution deadline. These
        visibility checks do not spend the model's attempt-local tool/read budget.
        """
        self.middleware.authorize_fixed_context(context, ReadToolName.GET_ARTICLE)
        budget = context.public_budget
        if budget is None or context.content_scope is not ContentScope.PUBLIC:
            raise ToolAccessDeniedError
        budget.check_deadline()
        limit = budget.settings.max_read_chars_per_attempt
        if len(article_ids) > limit or len(json.dumps(sorted(article_ids))) > limit:
            raise PolicyLimitError(READ_CHARACTER_LIMIT)
        for article_id in article_ids:
            _ = ArticleArgs(article_id=article_id)
            command = GetArticle(
                self._fixed_identity(context, f"checkpoint-visibility:{article_id}"),
                BlogUserId(context.owner_user_id.value),
                ArticleId(article_id),
                content_scope=context.content_scope,
            )
            result = await self._dispatch(ReadToolName.GET_ARTICLE, command, context)
            if (
                not isinstance(result, ArticleSucceeded)
                or int(result.article.article_id) != article_id
            ):
                raise BlogToolFailureError(retryable=False)
            if result.article.status != PUBLISHED_ARTICLE_STATUS:
                raise ToolAccessDeniedError
        context.authorized_article_ids.update(article_ids)

    async def reauthorize_rag_sources(
        self, context: AgentRequestContext, versions: dict[int, int]
    ) -> None:
        """Reject restored semantic evidence whose current Blog source has changed."""
        self.middleware.authorize_fixed_context(context, ReadToolName.RAG_SEARCH_ARTICLES)
        for article_id, version in versions.items():
            command = GetArticle(
                self._fixed_identity(context, f"rag-checkpoint:{article_id}"),
                BlogUserId(context.owner_user_id.value),
                ArticleId(article_id),
                content_scope=context.content_scope,
            )
            result = await self._dispatch(
                ReadToolName.GET_ARTICLE, command, context, allow_unreadable=True
            )
            if (
                not isinstance(result, ArticleSucceeded)
                or result.article.article_id != article_id
                or result.article.version != version
                or result.article.status not in {1, 2, 3}
                or (
                    context.content_scope is ContentScope.PUBLIC
                    and result.article.status != PUBLISHED_ARTICLE_STATUS
                )
            ):
                raise RagSourceInvalidatedError
        context.authorized_article_ids.update(versions)
        context.rag_source_versions.update(versions)

    @staticmethod
    def _identity(
        context: AgentRequestContext, runtime: ToolRuntime[AgentRequestContext, object]
    ) -> RequestIdentity:
        """Run 与 SDK 调用 ID 决定逻辑身份, 每次 RPC 独立请求身份."""
        call_id = runtime.tool_call_id
        if call_id is None:
            raise ToolAccessDeniedError
        if ToolCallId.pattern.fullmatch(call_id):
            logical_id = ToolCallId(call_id)
        else:
            digest = hashlib.sha256(f"{context.run_id}\0{call_id}".encode()).hexdigest()
            logical_id = ToolCallId(f"tool_{digest}")
        return RequestIdentity(
            RequestId(f"req_{uuid4().hex}"),
            CorrelationId(context.run_id),
            RunId(context.run_id),
            logical_id,
        )

    async def _invoke(
        self, name: ReadToolName, command: BlogCommand, context: AgentRequestContext
    ) -> BlogResult:
        """Charge model-visible reads before entering the common RPC fence."""
        if context.public_budget is not None:
            context.public_budget.reserve_tool()
        return await self._dispatch(name, command, context)

    async def _dispatch(
        self,
        name: ReadToolName,
        command: BlogCommand,
        context: AgentRequestContext,
        *,
        allow_unreadable: bool = False,
    ) -> BlogResult:
        """Keep every read, including visibility checks, under deadline and lease."""
        if context.public_budget is not None:
            context.public_budget.check_deadline()
        try:
            result = await self._client.invoke(
                name.value, "v1", command, dispatch=context.execution_guard.dispatch
            )
        except (PolicyLimitError, ExecutionLeaseLostError):
            raise
        except (TimeoutError, OSError):
            raise BlogToolFailureError(retryable=True) from None
        except Exception:  # noqa: BLE001  # noqa: BROAD_EXCEPT_OK - 第三方端口边界禁止泄露原始异常。
            raise BlogToolFailureError(retryable=False) from None
        if context.public_budget is not None:
            context.public_budget.check_deadline()
        if isinstance(result, BlogFailure):
            if allow_unreadable and result.kind in {
                BlogFailureKind.NOT_FOUND,
                BlogFailureKind.AUTHORIZATION,
            }:
                return result
            raise BlogToolFailureError(retryable=result.retryable)
        return result
