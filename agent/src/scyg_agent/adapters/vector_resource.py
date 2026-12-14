"""Own PGVectorStore engines while Alembic alone owns the database schema."""

from collections.abc import AsyncIterator
from contextlib import asynccontextmanager
from typing import Final

import anyio
import httpx
from asyncpg import PostgresError
from llama_index.vector_stores.postgres import PGVectorStore
from pydantic import TypeAdapter, ValidationError
from sqlalchemy import create_engine, make_url, text
from sqlalchemy.exc import SQLAlchemyError
from sqlalchemy.ext.asyncio import create_async_engine

from scyg_agent.adapters.embedding import open_embeddings
from scyg_agent.adapters.vector_models import CollectionName
from scyg_agent.adapters.vector_store import (
    VECTOR_DIMENSIONS,
    ArticleVectorStore,
    VectorFailureKind,
    VectorStoreError,
)
from scyg_agent.config import ApplicationSettings

_COLLECTION: Final = TypeAdapter[str](CollectionName)


@asynccontextmanager
async def open_vector_store(
    settings: ApplicationSettings,
    collection: str = "articles",
    *,
    transport: httpx.AsyncBaseTransport | None = None,
) -> AsyncIterator[ArticleVectorStore]:
    """Borrow the existing DSN/account and own both injected SDK engines."""
    embedding = settings.embedding
    if embedding is None or embedding.dimensions != VECTOR_DIMENSIONS:
        raise VectorStoreError(VectorFailureKind.CONFIGURATION)
    try:
        scope = _COLLECTION.validate_python(collection, strict=True)
    except ValidationError:
        raise VectorStoreError(VectorFailureKind.CONFIGURATION) from None
    url = make_url(settings.database_url.get_secret_value())
    sync_engine = create_engine(
        url.set(drivername="postgresql+psycopg"),
        pool_size=1,
        max_overflow=0,
        pool_timeout=10,
        pool_pre_ping=True,
        hide_parameters=True,
    )
    async_engine = create_async_engine(
        url.set(drivername="postgresql+asyncpg"),
        # 仅为本池会话保活。避免索引和检索的闲置连接失效后拖慢逆序关闭。
        connect_args={"server_settings": {"tcp_keepalives_idle": "60"}},
        pool_size=2,
        max_overflow=0,
        pool_timeout=10,
        pool_pre_ping=True,
        hide_parameters=True,
    )
    try:
        try:
            with anyio.fail_after(embedding.timeout_seconds):
                async with async_engine.connect() as connection:
                    column_type = (
                        await connection.execute(
                            text(
                                """SELECT format_type(a.atttypid, a.atttypmod)
                                FROM pg_attribute a
                                JOIN pg_class c ON c.oid = a.attrelid
                                JOIN pg_namespace n ON n.oid = c.relnamespace
                                WHERE n.nspname = 'public' AND c.relname = 'data_article_rag'
                                    AND a.attname = 'embedding' AND NOT a.attisdropped"""
                            )
                        )
                    ).scalar_one_or_none()
            if column_type != f"vector({VECTOR_DIMENSIONS})":
                raise VectorStoreError(VectorFailureKind.SCHEMA)
        except TimeoutError:
            raise VectorStoreError(VectorFailureKind.TIMEOUT) from None
        except (SQLAlchemyError, OSError, PostgresError):
            raise VectorStoreError(VectorFailureKind.STORAGE) from None
        store = PGVectorStore(
            connection_string=sync_engine.url,
            async_connection_string=async_engine.url,
            engine=sync_engine,
            async_engine=async_engine,
            table_name="article_rag",
            schema_name="public",
            embed_dim=VECTOR_DIMENSIONS,
            use_jsonb=True,
            perform_setup=False,
            initialization_fail_on_error=True,
        )
        async with open_embeddings(embedding, transport=transport) as client:
            yield ArticleVectorStore(scope, client, store)
    finally:
        with anyio.CancelScope(shield=True):
            await async_engine.dispose()
            sync_engine.dispose()
