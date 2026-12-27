"""开发审计例外不得扩大到其他依赖、版本或可修复公告。"""

import json
from datetime import date

import pytest
from scripts.development_audit import evaluate

TODAY = date(2026, 12, 14)


def report(
    *ids: str, version: str = "3.11.9", fixed: bool = False, aliases: tuple[str, ...] = ()
) -> str:
    return json.dumps(
        {
            "schema": {"version": "preview"},
            "summary": {
                "audited_packages": 138,
                "vulnerabilities": len(ids),
                "adverse_statuses": 0,
            },
            "vulnerabilities": [
                {
                    "dependency": {"name": "orjson", "version": version},
                    "id": advisory,
                    "aliases": aliases,
                    "fix_versions": ["3.14.0"] if fixed else [],
                }
                for advisory in ids
            ],
            "adverse_statuses": [],
        }
    )


def test_unfixed_findings_remain_visible(capsys: pytest.CaptureFixture[str]) -> None:
    ids = ("PYSEC-2026-4403", "PYSEC-2026-4405", "PYSEC-2026-4406")
    assert evaluate(report(*ids), 1, TODAY) == 0
    warnings = capsys.readouterr().out
    assert warnings.count("::warning") == 3
    assert all(advisory in warnings for advisory in ids)
    assert "2027-01-13" in warnings


@pytest.mark.parametrize(
    ("ghsa", "pysec"),
    [
        ("GHSA-8w9h-qcf8-jg86", "PYSEC-2026-4403"),
        ("GHSA-xx49-6mph-j9xm", "PYSEC-2026-4405"),
        ("GHSA-x24x-6cph-g679", "PYSEC-2026-4406"),
    ],
)
def test_only_confirmed_aliases_share_the_original_exception(
    ghsa: str, pysec: str, capsys: pytest.CaptureFixture[str]
) -> None:
    finding = report(ghsa, aliases=(pysec,))
    assert evaluate(finding, 1, TODAY) == 0
    assert ghsa in capsys.readouterr().out
    assert evaluate(finding, 1, date(2027, 1, 13)) == 1
    assert evaluate(report(ghsa, fixed=True, aliases=(pysec,)), 1, TODAY) == 1


@pytest.mark.parametrize(
    "payload",
    [
        report("PYSEC-2026-4403", "PYSEC-2026-9999"),
        report("PYSEC-2026-4405", fixed=True),
        report("PYSEC-2026-4406", version="3.13.0"),
        report("GHSA-8w9h-qcf8-jg86"),
        report("GHSA-8w9h-qcf8-jg86", aliases=("PYSEC-2026-4406",)),
        report("GHSA-unknown", aliases=("PYSEC-2026-4403",)),
        report("PYSEC-2026-4403").replace("orjson", "other-package"),
        report("PYSEC-2026-4403").replace("fix_versions", "unknown_field"),
        report("PYSEC-2026-4403").replace('"adverse_statuses": []', '"adverse_statuses": [{}]'),
        "",
    ],
)
def test_unapproved_or_incomplete_report_is_blocking(payload: str) -> None:
    assert evaluate(payload, 1, TODAY) != 0


def test_expiry_restores_strict_audit_without_blocking_clean_reports() -> None:
    expiry = date(2027, 1, 13)
    assert evaluate(report("PYSEC-2026-4403"), 1, expiry) != 0
    assert evaluate(report(), 0, expiry) == 0
    assert evaluate(report(), 2, TODAY) != 0
