"""Bind the manual Edge login and HTTP client to the same isolated gateway."""

from __future__ import annotations

import os
import re
import shutil
import ssl
import subprocess
from pathlib import Path
from typing import Final

import httpx
from pydantic import BaseModel, Field, TypeAdapter, ValidationError

from scripts.qa_agent import compose_command
from scyg_agent.deployment_contracts import DeploymentSettings

ROOT: Final = Path(__file__).resolve().parents[2]
ORIGIN: Final = "https://blog.localhost:8443"
ENCODED_COMPONENT_PATTERN: Final = r"(?:[A-Za-z0-9._~-]|%[0-9A-Fa-f]{2})+"


class Mount(BaseModel):
    source: Path
    target: str


class Setup(BaseModel):
    environment: dict[str, str]


class Service(Setup):
    volumes: list[Mount]

    def directory(self, target: str) -> Path:
        return next(volume.source for volume in self.volumes if volume.target == target)


class BuildSecret(BaseModel):
    file: Path


class Services(BaseModel):
    blog: Service
    apisix: Service
    blog_setup: Setup = Field(alias="blog-setup")
    agent_setup: Setup = Field(alias="agent-setup")

    def check_databases(self) -> None:
        # 限定为根模板的单主机形式。额外 host 参数也能改写连接目标。
        dsn = self.blog_setup.environment.get("SCYG_DATABASE_DSN", "")
        if dsn != self.blog.environment.get("SCYG_DATABASE_DSN") or not re.fullmatch(
            rf"postgres(?:ql)?://scyg_blog:{ENCODED_COMPONENT_PATTERN}@blog-db:5432/scyg_blog\?sslmode=disable",
            dsn,
        ):
            message = "Blog 数据库必须使用本次项目的 blog-db 和根模板连接格式"
            raise SystemExit(message)
        try:
            _ = DeploymentSettings.model_validate(
                {
                    key.removeprefix("SCYG_DEPLOY_").lower(): value
                    for key, value in self.agent_setup.environment.items()
                }
            )
        except ValidationError:
            message = "Agent 数据库必须使用本次项目的 postgres 和匹配的账号配置"
            raise SystemExit(message) from None


class Topology(BaseModel):
    services: Services
    secrets: dict[str, BuildSecret]


def compose_output(project: str, *args: str) -> bytes:
    result = subprocess.run(
        (*compose_command(project), *args),
        cwd=ROOT,
        capture_output=True,
        timeout=30,
        check=False,
    )
    if result.returncode:
        message = "联合配置或端口查询失败。请检查根 .env 和 Compose 项目"
        raise SystemExit(message)
    return result.stdout.strip()


def check_config(project: str) -> Path:
    if not re.fullmatch(r"scyg-agent-qa-[0-9a-f]{12}", project):
        message = "仅允许使用本次 QA 创建的项目"
        raise SystemExit(message)
    try:
        config = Topology.model_validate_json(compose_output(project, "config", "--format", "json"))
        blog = config.services.blog
        keys = blog.directory("/run/blog-iam")
        tls = config.services.apisix.directory("/run/blog-tls")
        netrc = config.secrets["go_netrc"].file
    except (ValidationError, KeyError, StopIteration):
        message = "无法解析联合验收所需的 Compose 配置"
        raise SystemExit(message) from None
    config.services.check_databases()
    if blog.environment.get("SCYG_IAM_ORIGIN") != ORIGIN:
        message = f"联合验收要求 SCYG_IAM_ORIGIN={ORIGIN}"
        raise SystemExit(message)
    if any(path.resolve().is_relative_to(ROOT) for path in (keys, tls, netrc)):
        message = "请将构建凭据、IAM 密钥及 TLS 目录放在仓库外"
        raise SystemExit(message)
    certificate = tls / "blog.localhost.pem"
    files = (
        netrc,
        keys / "blog.session",
        keys / "blog-web.key",
        keys / "blog-api.key",
        keys / "blog-service.key",
        certificate,
        tls / "blog.localhost-key.pem",
        ROOT / "frontend/node_modules/@playwright/test/package.json",
    )
    for path in files:
        if not path.is_file():
            message = f"联合验收缺少文件: {path.name}"
            raise SystemExit(message)
    return certificate


def gateway(project: str, certificate: Path) -> httpx.Client:
    if compose_output(project, "port", "apisix", "8443") != b"127.0.0.1:8443":
        message = "当前项目未独占本机 HTTPS 验收入口"
        raise SystemExit(message)
    trust = ssl.create_default_context(cafile=str(certificate))
    trust.verify_flags |= ssl.VERIFY_X509_PARTIAL_CHAIN
    return httpx.Client(base_url=ORIGIN, timeout=30, verify=trust, trust_env=False)


def login(client: httpx.Client) -> None:
    node = shutil.which("node")
    if not node:
        message = "需要 Node.js 运行 Edge 登录"
        raise SystemExit(message)
    env = {
        key: value
        for key, value in os.environ.items()
        if not key.startswith(("SCYG_", "BLOG_")) and key not in {"CI", "DEBUG", "NODE_OPTIONS"}
    }
    result = subprocess.run(
        (node, "-", ORIGIN),
        input=Path(__file__).with_name("smoke_login.cjs").read_bytes(),
        cwd=ROOT / "frontend",
        env=env,
        capture_output=True,
        timeout=240,
        check=False,
    )
    try:
        cookies = TypeAdapter(dict[str, str]).validate_json(result.stdout)
    except ValidationError:
        message = "Edge 未完成登录。请核对证书、IAM 准入及回调"
        raise SystemExit(message) from None
    if result.returncode or not cookies:
        message = "Edge 未取得 Blog 会话"
        raise SystemExit(message)
    client.cookies.update(cookies)
