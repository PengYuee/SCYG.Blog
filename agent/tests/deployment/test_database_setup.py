"""Administrator preparation installs vector before application migrations."""

from __future__ import annotations

import os
from typing import TYPE_CHECKING, Self
from urllib.parse import urlsplit

import pytest
from psycopg import AsyncConnection, sql

from scyg_agent import deployment, local_setup
from tests.test_local_setup import settings as local_settings

if TYPE_CHECKING:
    from scyg_agent.config import ApplicationSettings
    from scyg_agent.deployment_contracts import DeploymentSettings


@pytest.fixture
def database_spy(
    monkeypatch: pytest.MonkeyPatch, *, extension_fails: bool
) -> tuple[list[str], list[tuple[str, str]]]:
    """Keep connection observation separate from setup invocation and assertions."""
    events: list[str] = []
    connections: list[tuple[str, str]] = []
    extension_query = "CREATE EXTENSION IF NOT EXISTS vector"

    class RecordingConnection:
        def __init__(self, database: str) -> None:
            self.database: str = database

        async def execute(self, query: str | sql.Composable, _params: object = None) -> Self:
            statement = query if isinstance(query, str) else query.as_string()
            if statement == extension_query:
                assert self.database == "scyg_agent"
                events.append("vector")
                if extension_fails:
                    raise RuntimeError
            return self

        async def fetchone(self) -> tuple[int]:
            return (1,)

        async def close(self) -> None:
            events.append(f"close:{self.database}")

    async def connect(url: str, *, password: str | None, autocommit: bool) -> RecordingConnection:
        identity = urlsplit(url)
        assert identity.username == "postgres"
        assert password == os.environ["SCYG_DEPLOY_ADMIN_DATABASE_PASSWORD"]
        assert autocommit
        database = identity.path.removeprefix("/")
        connections.append((identity.username, database))
        return RecordingConnection(database)

    monkeypatch.setattr(AsyncConnection, "connect", connect)
    return events, connections


@pytest.mark.parametrize("entrypoint", ["local", "deployment"])
@pytest.mark.parametrize("extension_fails", [False, True])
def test_setup_prepares_vector_as_administrator_before_migrations(
    monkeypatch: pytest.MonkeyPatch,
    entrypoint: str,
    database_spy: tuple[list[str], list[tuple[str, str]]],
    *,
    extension_fails: bool,
) -> None:
    events, connections = database_spy

    def migrate(_settings: ApplicationSettings | DeploymentSettings) -> None:
        events.append("migrate")

    async def checkpoint(_settings: ApplicationSettings | DeploymentSettings) -> None:
        events.append("checkpoint")

    module = local_setup if entrypoint == "local" else deployment
    migration_name = "_run_migrations" if entrypoint == "local" else "_run_agent_migrations"
    monkeypatch.setattr(module, migration_name, migrate)
    monkeypatch.setattr(module, "_setup_checkpoint", checkpoint)
    monkeypatch.setenv(
        "SCYG_DEPLOY_ADMIN_DATABASE_URL",
        "postgresql://postgres:sentinel@postgres:5432/scyg_agent",
    )
    monkeypatch.setenv("SCYG_DEPLOY_ADMIN_DATABASE_PASSWORD", "sentinel")
    monkeypatch.setenv(
        "SCYG_DEPLOY_AGENT_DATABASE_URL",
        "postgresql+asyncpg://scyg_agent:sentinel@postgres:5432/scyg_agent",
    )
    monkeypatch.setenv("SCYG_DEPLOY_AGENT_DATABASE_PASSWORD", "sentinel")
    configured = local_settings(
        "postgresql+asyncpg://scyg_agent:sentinel@localhost:5432/scyg_agent"
    )

    for _ in range(2):
        events.clear()
        connections.clear()
        if entrypoint == "local":
            if extension_fails:
                with pytest.raises(local_setup.LocalSetupStageError) as caught:
                    local_setup.setup_local_database(configured, "sentinel")
                assert caught.value.stage == "database"
            else:
                local_setup.setup_local_database(configured, "sentinel")
        else:
            assert deployment.run() == (1 if extension_fails else 0)

        expected = ["vector", "close:scyg_agent"]
        if entrypoint == "local":
            expected.insert(0, "close:postgres")
            assert connections == [("postgres", "postgres"), ("postgres", "scyg_agent")]
        else:
            assert connections == [("postgres", "scyg_agent")]
        if not extension_fails:
            expected.extend(["migrate", "checkpoint"])
        assert events == expected
