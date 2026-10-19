"""The vector schema is an explicit Alembic addition, not current truth metadata."""

import os
import subprocess
import sys
from pathlib import Path

from scyg_agent.adapters.database.records import Base

AGENT_ROOT = Path(__file__).parents[3]


def test_offline_migration_owns_vector_schema_without_extension_setup() -> None:
    environment = os.environ | {
        "SCYG_AGENT_DATABASE_URL": "postgresql+asyncpg://offline.invalid/offline"
    }
    result = subprocess.run(  # noqa: S603 - Only the current locked interpreter and project CLI.
        [sys.executable, "-m", "alembic", "upgrade", "head", "--sql"],
        cwd=AGENT_ROOT,
        env=environment,
        check=True,
        capture_output=True,
        text=True,
    )
    assert "CREATE TABLE public.data_article_rag" in result.stdout
    assert "embedding vector(1024)" in result.stdout
    assert "CREATE UNIQUE INDEX uq_article_rag_node_id" in result.stdout
    assert "CREATE EXTENSION" not in result.stdout
    assert all(table.name != "data_article_rag" for table in Base.metadata.sorted_tables)
