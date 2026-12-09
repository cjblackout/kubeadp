"""Core test framework: Case, Context, assertion recorder, JSON/JUnit reports.

Standard library only. Cases assert RESULTS against an independent source of
truth (cluster CRD state, worker pod filesystem via exec, or the scripted
content the mock engine was told to produce). Assertion helpers in here are
the only way a case can record a check; a case that records zero checks is a
failure (enforced by the runner, see rule R1-7).
"""

from __future__ import annotations

import json
import re
import sys
import time
import traceback
from dataclasses import dataclass, field
from typing import Any, Callable, Dict, List, Optional


class CaseError(Exception):
    """Raised by a case to abort with an explicit failure message."""


ENGINES = ("antigravity", "claude-code", "opencode")


@dataclass
class CaseSpec:
    case_id: str
    title: str
    journey: str
    description: str
    run: Callable[["Context", str], None]
    engines: List[str] = field(default_factory=lambda: list(ENGINES))
    capabilities: List[str] = field(default_factory=list)

    @property
    def id(self) -> str:
        return self.case_id


class AssertionRecorder:
    def __init__(self) -> None:
        self.checks: List[Dict[str, Any]] = []

    def record(self, label: str, ok: bool, detail: str = "") -> None:
        self.checks.append({"label": label, "ok": bool(ok), "detail": detail})

    @property
    def count(self) -> int:
        return len(self.checks)

    @property
    def failures(self) -> List[str]:
        out = []
        for c in self.checks:
            if not c["ok"]:
                out.append(c["label"] + (": " + c["detail"] if c["detail"] else ""))
        return out


class Context:
    """Per (case, engine) execution context handed to case.run()."""

    def __init__(self, case: CaseSpec, engine: str, env: Any) -> None:
        self.case = case
        self.engine = engine
        self.env = env
        self.recorder = AssertionRecorder()
        self._failed = False

    def assert_eq(self, label: str, actual: Any, expected: Any) -> None:
        ok = actual == expected
        if not ok:
            detail = "actual=%r expected=%r" % (actual, expected)
            self._fail(label, detail)
        self.recorder.record(label, ok, "" if ok else "actual=%r expected=%r" % (actual, expected))

    def assert_in(self, label: str, needle: Any, haystack: Any) -> None:
        ok = needle in haystack
        if not ok:
            self._fail(label, "%r not in %r" % (needle, _short(haystack)))
        self.recorder.record(label, ok, "" if ok else "%r not in %r" % (needle, _short(haystack)))

    def assert_not_in(self, label: str, needle: Any, haystack: Any) -> None:
        ok = needle not in haystack
        if not ok:
            self._fail(label, "%r unexpectedly in %r" % (needle, _short(haystack)))
        self.recorder.record(label, ok, "" if ok else "%r unexpectedly in %r" % (needle, _short(haystack)))

    def assert_true(self, label: str, cond: Any, detail: str = "") -> None:
        ok = bool(cond)
        if not ok:
            self._fail(label, detail or "condition is false")
        self.recorder.record(label, ok, detail if not ok else "")

    def assert_regex(self, label: str, pattern: str, actual: Any) -> None:
        ok = re.search(pattern, str(actual)) is not None
        if not ok:
            self._fail(label, "regex %r not found in %r" % (pattern, _short(actual)))
        self.recorder.record(label, ok, "" if ok else "regex %r not found in %r" % (pattern, _short(actual)))

    def fail(self, label: str, detail: str = "") -> None:
        self._fail(label, detail)

    def _fail(self, label: str, detail: str) -> None:
        self._failed = True
        self.recorder.record(label, False, detail)
        raise CaseError(label + (": " + detail if detail else ""))


def _short(v: Any, limit: int = 400) -> str:
    s = repr(v)
    return s if len(s) <= limit else s[:limit] + "...[truncated]"


@dataclass
class CaseResult:
    case_id: str
    title: str
    engine: str
    status: str  # pass | fail | error
    duration: float
    checks: int
    failures: List[str]
    error: str = ""

    def to_json(self) -> Dict[str, Any]:
        return {
            "case": self.case_id,
            "title": self.title,
            "engine": self.engine,
            "status": self.status,
            "duration": round(self.duration, 4),
            "checks": self.checks,
            "failures": self.failures,
            "error": self.error,
        }


def discover_cases(journey_modules: List[Any]) -> List[CaseSpec]:
    cases: List[CaseSpec] = []
    for mod in journey_modules:
        for c in getattr(mod, "CASES", []):
            if not isinstance(c, CaseSpec):
                raise CaseError("journey %s: CASES entries must be CaseSpec" % mod.__name__)
            cases.append(c)
    seen = {}
    for c in cases:
        if c.case_id in seen:
            raise CaseError("duplicate case id %s (%s and %s)" % (c.case_id, seen[c.case_id], c.journey))
        seen[c.case_id] = c.journey
    return cases


def run_case(case: CaseSpec, engine: str, env: Any) -> CaseResult:
    ctx = Context(case, engine, env)
    t0 = time.time()
    try:
        case.run(ctx, engine)
        if ctx.recorder.count == 0:
            return CaseResult(
                case_id=case.case_id,
                title=case.title,
                engine=engine,
                status="fail",
                duration=time.time() - t0,
                checks=0,
                failures=["case performed zero assertions (rule R1-7)"],
            )
        failures = ctx.recorder.failures
        return CaseResult(
            case_id=case.case_id,
            title=case.title,
            engine=engine,
            status="fail" if failures else "pass",
            duration=time.time() - t0,
            checks=ctx.recorder.count,
            failures=failures,
        )
    except CaseError as e:
        return CaseResult(
            case_id=case.case_id,
            title=case.title,
            engine=engine,
            status="fail",
            duration=time.time() - t0,
            checks=ctx.recorder.count,
            failures=ctx.recorder.failures or [str(e)],
        )
    except Exception as e:  # noqa: BLE001 - a crash is a failed case, not a skip
        return CaseResult(
            case_id=case.case_id,
            title=case.title,
            engine=engine,
            status="error",
            duration=time.time() - t0,
            checks=ctx.recorder.count,
            failures=["unexpected exception: %s: %s" % (type(e).__name__, e)],
            error=traceback.format_exc(limit=8),
        )


def write_json_report(path: str, results: List[CaseResult], mode: str, matrix_holes: List[str]) -> None:
    payload = {
        "mode": mode,
        "timestamp": time.strftime("%Y-%m-%dT%H:%M:%S%z"),
        "results": [r.to_json() for r in results],
        "summary": summarize(results),
        "matrix_holes": matrix_holes,
    }
    with open(path, "w", encoding="utf-8") as f:
        json.dump(payload, f, indent=2)
        f.write("\n")


def summarize(results: List[CaseResult]) -> Dict[str, Any]:
    by_status: Dict[str, int] = {}
    for r in results:
        by_status[r.status] = by_status.get(r.status, 0) + 1
    return {
        "total": len(results),
        "pass": by_status.get("pass", 0),
        "fail": by_status.get("fail", 0),
        "error": by_status.get("error", 0),
    }


def write_junit_report(path: str, results: List[CaseResult], mode: str) -> None:
    import xml.sax.saxutils as sx

    total = len(results)
    failures = sum(1 for r in results if r.status in ("fail", "error"))
    lines: List[str] = []
    lines.append('<?xml version="1.0" encoding="UTF-8"?>')
    lines.append(
        '<testsuites name="kubeadp-system-%s" tests="%d" failures="%d" time="%.3f">'
        % (sx.escape(mode), total, failures, sum(r.duration for r in results))
    )
    lines.append(
        '  <testsuite name="kubeadp-system-%s" tests="%d" failures="%d" time="%.3f">'
        % (sx.escape(mode), total, failures, sum(r.duration for r in results))
    )
    for r in results:
        lines.append(
            '    <testcase classname="kubeadp.system.%s" name="%s" time="%.3f">'
            % (sx.escape(r.case_id), sx.escape("%s [%s]" % (r.case_id, r.engine)), r.duration)
        )
        if r.status != "pass":
            detail = "\n".join(r.failures)
            if r.error:
                detail += "\n" + r.error
            kind = "error" if r.status == "error" else "failure"
            lines.append(
                "      <%s message=\"%s\">%s</%s>"
                % (kind, sx.escape("; ".join(r.failures) or r.status), sx.escape(detail), kind)
            )
        lines.append("    </testcase>")
    lines.append("  </testsuite>")
    lines.append("</testsuites>")
    with open(path, "w", encoding="utf-8") as f:
        f.write("\n".join(lines) + "\n")


def ensure_dir(path: str) -> None:
    import os

    d = os.path.dirname(path)
    if d and not os.path.isdir(d):
        os.makedirs(d, exist_ok=True)
