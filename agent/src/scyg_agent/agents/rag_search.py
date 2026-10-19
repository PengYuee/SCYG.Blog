"""Retrieve bounded fragments and reauthorize every candidate through BlogContent."""

import json
from collections.abc import Awaitable, Callable
from dataclasses import dataclass
from typing import Protocol

from scyg_agent.adapters.blog_grpc.contracts import ArticleResult
from scyg_agent.adapters.vector_models import VectorHit
from scyg_agent.adapters.vector_store import VectorDispatch
from scyg_agent.domain.runs import ContentScope
from scyg_agent.rag_search_settings import RagSearchSettings

from .context import AgentRequestContext
from .public_policy import READ_CHARACTER_LIMIT, PolicyLimitError
from .rag_sources import RagSourceInvalidatedError

_PUBLISHED = 2


class RagVectors(Protocol):
    """Read the existing index with trusted retrieval constraints."""

    async def search(
        self,
        query: str,
        limit: int = 5,
        *,
        published_only: bool = False,
        index_fingerprint: str | None = None,
        dispatch: VectorDispatch | None = None,
    ) -> tuple[VectorHit, ...]:
        """Retrieve fragments under the caller's lease."""
        ...


@dataclass(frozen=True, slots=True)
class RagSearch:
    """Borrow the application's vector resource; never invoke a chat model."""

    vectors: RagVectors
    settings: RagSearchSettings
    index_fingerprint: str

    async def search(
        self,
        query: str,
        max_results: int,
        context: AgentRequestContext,
        read: Callable[[int], Awaitable[ArticleResult | None]],
    ) -> dict[str, object]:
        """Expose only current authorized sources and charge their exact payload."""
        hits = await self.vectors.search(
            query,
            self.settings.recall_chunks,
            published_only=context.content_scope is ContentScope.PUBLIC,
            index_fingerprint=self.index_fingerprint,
            dispatch=context.execution_guard,
        )
        grouped = self._group_hits(hits)
        limit = min(max_results, context.search_max_results, self.settings.max_results)
        if context.public_budget is not None:
            limit = min(limit, context.public_budget.settings.max_results)
        articles: list[dict[str, object]] = []
        sources: dict[int, int] = {}
        for article_id, fragments in grouped.items():
            if len(articles) >= limit:
                break
            article = await read(article_id)
            if (
                article is None
                or article.article_id != article_id
                or article.status not in {1, 2, 3}
                or (context.content_scope is ContentScope.PUBLIC and article.status != _PUBLISHED)
            ):
                continue
            snippets = self._snippets(article, fragments)
            if not snippets:
                continue
            item: dict[str, object] = {
                "article_id": article_id,
                "title": article.title,
                "status": article.status,
                "source_version": article.version,
                "snippets": snippets,
            }
            candidate = {"query": query, "status": "ok", "articles": [*articles, item]}
            if len(json.dumps(candidate, ensure_ascii=False)) > self.settings.result_max_chars:
                continue
            articles.append(item)
            sources[article_id] = article.version
        payload: dict[str, object] = {
            "query": query,
            "status": "ok" if articles else "no_matches",
            "articles": articles,
        }
        if len(json.dumps(payload, ensure_ascii=False)) > self.settings.result_max_chars:
            raise PolicyLimitError(READ_CHARACTER_LIMIT)
        # Keep the final version check and registration free of awaits.
        if any(
            article_id in context.rag_source_versions
            and context.rag_source_versions[article_id] != version
            for article_id, version in sources.items()
        ):
            raise RagSourceInvalidatedError
        if context.public_budget is not None:
            context.public_budget.authorize_result(payload)
        context.authorized_article_ids.update(sources)
        context.rag_source_versions.update(sources)
        return payload

    def _group_hits(self, hits: tuple[VectorHit, ...]) -> dict[int, list[VectorHit]]:
        grouped: dict[int, list[VectorHit]] = {}
        for hit in hits:
            if hit.article_id not in grouped:
                if len(grouped) >= self.settings.max_candidates:
                    continue
                grouped[hit.article_id] = []
            grouped[hit.article_id].append(hit)
        return grouped

    def _snippets(
        self, article: ArticleResult, fragments: list[VectorHit]
    ) -> list[dict[str, object]]:
        return [
            dict[str, object](
                section=hit.section,
                text=hit.text[: self.settings.snippet_max_chars],
                score=hit.score,
            )
            for hit in fragments
            if hit.source_version == article.version
            and hit.status == article.status
            and hit.index_fingerprint == self.index_fingerprint
        ][: self.settings.snippets_per_article]
