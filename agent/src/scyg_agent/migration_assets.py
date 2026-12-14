"""迁移资源在源码树和安装包中的位置."""

from pathlib import Path


def migration_config(module_file: str) -> Path:
    """开发时使用项目根目录的配置, 安装后只使用包内配置."""
    package = Path(module_file).parent
    if package.parent.name == "src" and (package.parent.parent / "pyproject.toml").is_file():
        return package.parent.parent / "alembic.ini"
    return package / "alembic.ini"
