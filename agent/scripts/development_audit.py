"""只为开发 CI 判定短期例外。保留 uv 的完整原始审计报告。"""

import os
import shutil
import subprocess
from datetime import UTC, date, datetime
from pathlib import Path
from typing import Final

from pydantic import JsonValue, TypeAdapter, ValidationError

REPORT: Final = TypeAdapter[JsonValue](JsonValue)
EXPIRES: Final = date(2027, 1, 13)
# 只接受原三项公告。以 GHSA 编号上报时还必须由报告确认其对应的 PYSEC 编号。
ADVISORIES: Final = {
    "GHSA-8w9h-qcf8-jg86": "PYSEC-2026-4403",
    "GHSA-xx49-6mph-j9xm": "PYSEC-2026-4405",
    "GHSA-x24x-6cph-g679": "PYSEC-2026-4406",
}


def _approved(advisory: str, aliases: JsonValue) -> bool:
    if advisory in ADVISORIES.values():
        return True
    expected = ADVISORIES.get(advisory)
    return expected is not None and isinstance(aliases, list) and expected in aliases


def evaluate(raw: str, exit_code: int, today: date) -> int:
    """仅接受完整且与进程退出码一致的审计结果。"""
    if exit_code not in (0, 1):
        print(f"uv audit 执行失败: {exit_code}")
        return 1
    try:
        report = REPORT.validate_json(raw, strict=True)
    except ValidationError:
        print("未收到有效的 uv 审计报告")
        return 1

    match report:
        case {
            "schema": {"version": "preview"},
            "summary": {
                "audited_packages": int(packages),
                "vulnerabilities": int(count),
                "adverse_statuses": 0,
            },
            "vulnerabilities": [*findings],
            "adverse_statuses": [],
        } if packages > 0 and count == len(findings) and exit_code == int(bool(count)):
            print(f"已审计 {packages} 个生产依赖: {count} 条公告")
        case _:
            print("审计报告不完整、退出码不一致或存在异常项目状态")
            return 1

    blocked = 0
    for finding in findings:
        match finding:
            case {
                "dependency": {"name": "orjson", "version": "3.11.9"},
                "id": str(advisory),
                "fix_versions": [],
            } if today < EXPIRES and _approved(advisory, finding.get("aliases")):
                print(
                    f"::warning::orjson 3.11.9 {advisory} 无修复版。开发例外至 {EXPIRES} 00:00 UTC"
                )
            case _:
                blocked += 1
    if blocked:
        print(f"::error::{blocked} 条公告不符合开发例外条件。请查看原始审计报告。")
        return 1
    return 0


def main() -> int:
    """扫描生产依赖。不得向 uv 传递忽略参数。"""
    uv = shutil.which("uv")
    if uv is None:
        print("未找到 uv")
        return 1
    result = subprocess.run(
        [
            uv,
            "audit",
            "--preview-features",
            "audit-command,json-output",
            "--locked",
            "--no-dev",
            "--output-format",
            "json",
        ],
        cwd=Path(__file__).resolve().parents[1],
        stdout=subprocess.PIPE,
        check=False,
        timeout=300,
    )
    if directory := os.environ.get("RUNNER_TEMP"):
        _ = (Path(directory) / "agent-audit.json").write_bytes(result.stdout)
    return evaluate(result.stdout.decode("utf-8"), result.returncode, datetime.now(UTC).date())


if __name__ == "__main__":
    raise SystemExit(main())
