"""Exercise vector upgrade/downgrade only on the dedicated migration database."""

import os
import subprocess
import sys
from pathlib import Path
from uuid import uuid4

import anyio
import pytest
from pydantic import TypeAdapter
from sqlalchemy import Column, Integer, MetaData, Table, create_engine, func, make_url, select, text
from sqlalchemy.pool import NullPool

from scyg_agent.adapters.vector_resource import open_vector_store
from scyg_agent.adapters.vector_store import VectorFailureKind, VectorStoreError
from scyg_agent.config import EmbeddingSettings, load_settings
from tests.acceptance_settings import require_test_settings

AGENT_ROOT = Path(__file__).parents[3]
PREVIOUS_REVISION = "20261010_10"


def _alembic(operation: str, revision: str, database_url: str) -> None:
    _ = subprocess.run(  # noqa: S603 - Dedicated endpoint and locked project CLI.
        [sys.executable, "-m", "alembic", operation, revision],
        cwd=AGENT_ROOT,
        env=os.environ | {"SCYG_AGENT_DATABASE_URL": database_url},
        capture_output=True,
        text=True,
        check=True,
    )


def test_vector_revision_is_repeatable_and_preserves_other_data() -> None:
    endpoint = require_test_settings()
    engine = create_engine(
        make_url(endpoint.migration_url).set(drivername="postgresql+psycopg"),
        poolclass=NullPool,
        hide_parameters=True,
    )
    guard = Table(
        f"vector_guard_{uuid4().hex}",
        MetaData(),
        Column("id", Integer, primary_key=True),
    )
    _alembic("upgrade", "head", endpoint.migration_url)
    guard.create(engine)
    try:
        with engine.begin() as connection:
            _ = connection.execute(guard.insert().values(id=1))
        _alembic("downgrade", PREVIOUS_REVISION, endpoint.migration_url)
        _alembic("upgrade", "head", endpoint.migration_url)
        _alembic("upgrade", "head", endpoint.migration_url)
        with engine.connect() as connection:
            vector_type = TypeAdapter(str).validate_python(
                connection.execute(
                    text(
                        """SELECT format_type(atttypid, atttypmod)
                        FROM pg_attribute WHERE attrelid = 'public.data_article_rag'::regclass
                            AND attname = 'embedding'"""
                    )
                ).scalar_one()
            )
            assert vector_type == "vector(1024)"
            assert (
                connection.execute(
                    text(
                        """SELECT data_type FROM information_schema.columns
                    WHERE table_schema = 'public' AND table_name = 'data_article_rag'
                        AND column_name = 'metadata_'"""
                    )
                ).scalar_one()
                == "jsonb"
            )
        _alembic("downgrade", PREVIOUS_REVISION, endpoint.migration_url)
        with engine.connect() as connection:
            assert connection.execute(select(func.count()).select_from(guard)).scalar_one() == 1
            assert connection.execute(
                text("SELECT extversion FROM pg_extension WHERE extname='vector'")
            ).scalar_one()
    finally:
        _alembic("upgrade", "head", endpoint.migration_url)
        guard.drop(engine)
        engine.dispose()


def test_runtime_rejects_missing_table_without_creating_it(configured_environment: None) -> None:
    assert configured_environment is None
    endpoint = require_test_settings()
    settings = load_settings().model_copy(
        update={
            "database_url": endpoint.migration_database_url,
            "embedding": EmbeddingSettings.model_validate(
                {
                    "model": "BAAI/bge-m3",
                    "base_url": "https://must-not-connect.invalid/v1",
                    "api_key": "schema-test-secret",
                    "dimensions": 1024,
                }
            ),
        }
    )
    _alembic("upgrade", "head", endpoint.migration_url)
    _alembic("downgrade", PREVIOUS_REVISION, endpoint.migration_url)

    async def attempt() -> None:
        async with open_vector_store(settings):
            pytest.fail("runtime accepted a missing migration")

    try:
        with pytest.raises(VectorStoreError) as caught:
            anyio.run(attempt)
        assert caught.value.kind is VectorFailureKind.SCHEMA
        engine = create_engine(
            make_url(endpoint.migration_url).set(drivername="postgresql+psycopg"),
            poolclass=NullPool,
        )
        try:
            with engine.connect() as connection:
                assert (
                    connection.execute(
                        text("SELECT to_regclass('public.data_article_rag')")
                    ).scalar_one()
                    is None
                )
        finally:
            engine.dispose()
    finally:
        _alembic("upgrade", "head", endpoint.migration_url)
