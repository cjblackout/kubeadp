"""Core test framework: Case, Context, assertion recorder, JSON/JUnit reports.

Standard library only. Cases assert RESULTS against an independent source of
truth (cluster CRD state, worker pod filesystem via exec, or the scripted
content the mock engine was told to produce). Assertion helpers in here are
the only way a case can record a check; a case that records zero checks is a
failure (enforced by the runner, see rule R1-7).
"""

from __future__ import annotations

import contextlib
import json
import os
import pathlib
import subprocess
import re
import sys
import time
import traceback
from dataclasses import dataclass, field
from typing import Any, Callable, Dict, List, Optional

from record import SurfaceRecorder
from record import merge as merge_surfaces


def _is_status(v: Any) -> bool:
    """An HTTP status code, also when it is written as text."""
    return re.fullmatch(r"[1-5][0-9][0-9]", str(v)) is not None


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
    # Old cases this journey case replaces (bash/ui/e2e case ids); filled
    # by the moving portions, consumed by tests/stress/gen-moved.py to
    # keep tests/stress/MOVED.md honest. Never maintained by hand there.
    replaces: List[str] = field(default_factory=list)
    # True when the case changes the whole cluster (applies a KubeadpConfig,
    # a CRD, a cluster role, or restarts the controller). Such cases must
    # not run in parallel with the other lanes (the runner's --lanes mode
    # runs them alone); rule R3-1 checks that a case that does any of these
    # declares shared=True.
    shared: bool = False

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
        self.surfaces = SurfaceRecorder()
        self.plan = list(getattr(env, "plan", None) or [])
        self._failed = False
        # Points proven in the parts of a sweep that passed, per kind.
        self.parts: Dict[str, set] = {}
        # One sentence the case fills while it walks: what was set, what was
        # done, what was expected, what was seen. The report carries it for
        # every case, so a world case says in one line what its walk did.
        self.summary = ""
        # A failed wait stashes a snapshot of what it saw last (rows/support.py
        # _within/_stays); the next failing assertion names it, so a failure
        # says more than the sentence of the check.
        self.wait_diag = ""

    def _with_diag(self, detail: str) -> str:
        """Append the last wait snapshot to a failure detail, once."""
        diag = self.wait_diag
        self.wait_diag = ""
        if not diag:
            return detail
        return ("%s | last seen: %s" % (detail, diag)) if detail else ("last seen: %s" % diag)

    @contextlib.contextmanager
    def part(self, label: str):
        """One independent step of a sweep. A failure inside is recorded, the
        case fails, and the sweep goes on with its next step. What a passed
        part proved counts, also when another part of the case fails."""
        before = self.surfaces.covered_points()
        try:
            yield
        except CaseError:
            self.surfaces.restore_covered(before)
        except Exception as e:  # noqa: BLE001 - recorded as the failure of this part
            self.surfaces.restore_covered(before)
            self.recorder.record(label, False, "unexpected exception: %s: %s" % (type(e).__name__, e))
        else:
            for kind, points in self.surfaces.covered_points().items():
                new = points - before.get(kind, set())
                if new:
                    self.parts.setdefault(kind, set()).update(new)

    def prove(self, kind: str, surface: str, actual: Any, expected: Any,
              label: str = "") -> None:
        """Assert actual == expected AND record the surface, in one step.

        This is the only way a surface becomes covered: an assertion on the
        surface's result. A failed assert raises before anything is
        recorded.
        """
        self.assert_eq(label or "%s:%s" % (kind, surface), actual, expected)
        # A status code says that a route answered, not that it did its work:
        # the surface stays open until its content or its effect is proven.
        if kind in ("rest", "worker") and (type(expected) is int or _is_status(expected)):
            return
        self._not_by_other_means(kind)
        self.surfaces.prove(kind, surface)

    def _not_by_other_means(self, kind: str) -> None:
        if kind == "cli":
            self._fail("cli", "a command is proven by running it: ctx.prove_cli")
        if kind == "dashboard":
            self._fail("dashboard", "a page is proven in the browser (tests/system/ui), not by REST")

    def prove_cli(self, command: str, argv: List[str], expected: str,
                  code: int = 0, env: Optional[Dict[str, str]] = None,
                  refusal: Optional[str] = None) -> str:
        """Run kubeadp-cli, assert its exit code and a text of its output,
        and record the command. The binary is $KUBEADP_CLI or the one on
        PATH.

        A non-zero exit is a refusal (or a fault), not a run of the
        command's work. With `refusal` -- one of the refusal flavors the
        universe knows -- the assertion covers the 'command x refusal'
        point; without it the command is only recorded as refused. A
        zero-exit run covers the options it passed on the command line."""
        words = [a for a in argv if not a.startswith("-")]
        if words[:len(command.split())] != command.split():
            self._fail("cli", "%r does not run %r" % (argv, command))
        r = subprocess.run([os.environ.get("KUBEADP_CLI", "kubeadp-cli")] + argv,
                           capture_output=True, text=True, timeout=120,
                           env={**os.environ, **(env or {})})
        out = r.stdout + r.stderr
        self.assert_eq("cli.%s.code" % command, r.returncode, code)
        self.assert_in("cli.%s.output" % command, expected, out)
        # A non-zero exit is a refusal (or a fault), not a run of the
        # command's work: the command stays open until a case proves it
        # with a zero exit, so a refusal-only use never closes it.
        if code == 0:
            self.surfaces.success("cli", command)
            self.surfaces.prove("cli", command)
            for a in argv:
                if a.startswith("--"):
                    self.surfaces.option(a.split("=", 1)[0])
        else:
            if refusal is not None:
                if refusal not in _refusal_flavors():
                    self._fail("cli", "unknown refusal %r for %r"
                               % (refusal, command))
                self.surfaces.prove("cli_refusal", "%s: %s" % (command, refusal))
            self.surfaces.refuse("cli", command)
        return out

    def scenario(self, line: str, **dims) -> None:
        """The case walked a scenario of use and asserted its effect:
        cover the scenario point for the combination it ran under.

        `line` is the exact "<area>: <line>" of model/scenario_lines.py and
        the keyword arguments are ALL of the group's dimensions with the
        values the run carried -- the model repeats every line for the
        product of its group's dimensions, so the point the case proves
        is the line with exactly those values. An unknown line, a missing
        dimension or an extra one fails the case: the model is the one
        place of the scenarios."""
        by_line, valid = _scenario_info()
        area, _, text = line.partition(": ")
        group_dims = by_line.get((area, text))
        if group_dims is None:
            self._fail("scenario", "%r is not a scenario line of the model"
                       % line)
            return
        if sorted(dims) != sorted(d[0] for d in group_dims):
            self._fail("scenario", "the case carries dimensions %s for %r, "
                       "the model repeats it for %s"
                       % (sorted(dims), line, [d[0] for d in group_dims]))
            return
        tail = " ".join("%s=%s" % (d, dims[d]) for d, _v in group_dims)
        sid = "%s%s" % (line, " [%s]" % tail if tail else "")
        if sid not in valid:
            self._fail("scenario", "%r is not a scenario id of the model"
                       % sid)
            return
        self.surfaces.prove("scenario", sid)

    def prove_pattern(self, kind: str, surface: str, actual: Any,
                      pattern: str, label: str = "") -> None:
        """Assert actual matches pattern AND record the surface."""
        self.assert_regex(label or "%s:%s" % (kind, surface), pattern, actual)
        if re.search(pattern, "") or len(pattern) < 3:
            self._fail("pattern", "%r matches anything" % pattern)
        self._not_by_other_means(kind)
        self.surfaces.prove(kind, surface)

    def prove_in(self, kind: str, surface: str, needle: Any, haystack: Any,
                 label: str = "") -> None:
        """Assert needle in haystack AND record the surface."""
        self.assert_in(label or "%s:%s" % (kind, surface), needle, haystack)
        if isinstance(haystack, str) and (len(str(needle)) < 4 or _is_status(needle)):
            self._fail("needle", "%r is too short to prove anything in a text" % (needle,))
        if _is_status(needle):
            return
        self._not_by_other_means(kind)
        self.surfaces.prove(kind, surface)

    def observe(self, resource: str, action: str, from_state: str,
                to_state: str, key: str = "", observed: str = "") -> None:
        """Record a state transition the case WATCHED on a cluster object.

        Place this next to the assertion that checked the new state (the
        states come from the CRD, not from the case's intent). Records the
        transition and, on the same object key, the pair with the previous
        transition; unknown transitions land in 'unmatched'. It counts only
        with `observed`, the state read back from the product.
        """
        if observed:
            self.assert_eq("%s.%s.state" % (resource, action), observed, to_state)
        self.surfaces.observe(resource, action, from_state, to_state, key, observed)

    def prove_condition(self, kind: str, ctype: str, status: str,
                        reason: str, observed: Any, label: str = "") -> None:
        """Assert the observed condition (a dict with status/reason, e.g. a
        conditions[] entry from the CRD) matches the expected state and
        record '<Kind>:<Type>=<Status>/<Reason>'."""
        base = label or "%s.condition.%s" % (kind.lower(), ctype)
        obs = observed or {}
        self.assert_eq(base + ".status", obs.get("status"), status)
        self.assert_eq(base + ".reason", obs.get("reason"), reason)
        self.surfaces.prove_condition(kind, ctype, status, reason)

    def pin_runtime(self) -> None:
        """Declare that this case manages the pod runtime itself (it
        asserts the runtimeClassName an Agent gets from its template or
        from the KubeadpConfig agentDefaults). In the gvisor pass the
        runner then does not inject its runtimeClassName onto the agents
        the case creates, so the case under tests its own runtime value
        instead of the pass's."""
        self.surfaces.pin_runtime()

    def assert_eq(self, label: str, actual: Any, expected: Any,
                  detail: str = "") -> None:
        ok = actual == expected
        extra = " (%s)" % detail if detail else ""
        msg = "actual=%r expected=%r%s" % (actual, expected, extra)
        if not ok:
            self._fail(label, self._with_diag(msg))
        self.recorder.record(label, ok, "" if ok else msg)

    def assert_in(self, label: str, needle: Any, haystack: Any,
                  detail: str = "") -> None:
        ok = needle in haystack
        extra = " (%s)" % detail if detail else ""
        if not ok:
            self._fail(label, self._with_diag("%r not in %r%s" % (needle, _short(haystack), extra)))
        self.recorder.record(label, ok,
                             "" if ok else
                             "%r not in %r%s" % (needle, _short(haystack), extra))

    def assert_not_in(self, label: str, needle: Any, haystack: Any,
                      detail: str = "") -> None:
        ok = needle not in haystack
        extra = " (%s)" % detail if detail else ""
        if not ok:
            self._fail(label, self._with_diag("%r unexpectedly in %r%s"
                       % (needle, _short(haystack), extra)))
        self.recorder.record(label, ok,
                             "" if ok else
                             "%r unexpectedly in %r%s"
                             % (needle, _short(haystack), extra))

    def assert_true(self, label: str, cond: Any, detail: str = "") -> None:
        ok = bool(cond)
        if not ok:
            self._fail(label, self._with_diag(detail or "condition is false"))
        self.recorder.record(label, ok, detail if not ok else "")

    def assert_regex(self, label: str, pattern: str, actual: Any) -> None:
        ok = re.search(pattern, str(actual)) is not None
        if not ok:
            self._fail(label, self._with_diag("regex %r not found in %r" % (pattern, _short(actual))))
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
    surfaces: Dict[str, Any] = field(default_factory=dict)
    # The pod runtime the case ran on ("default" or "gvisor"). The runner
    # runs the real suite once per runtime; the reports name the case with
    # the runtime appended ("/gvisor") so both passes stay distinguishable.
    runtime: str = "default"
    # Whether the case accepted a manifest that runs pods (see
    # started_a_pod); a case that starts no pod is not re-run on the
    # second runtime, there is nothing to observe there.
    pods_started: bool = False
    # One sentence from the case: what was set, done, expected, seen.
    summary: str = ""
    # Points proven in the passed parts of a sweep (Context.part), per kind.
    parts: Dict[str, List[str]] = field(default_factory=dict)

    @property
    def case_name(self) -> str:
        """The name the reports use: the case id, with the runtime appended
        when it is not the cluster default."""
        if self.runtime and self.runtime != "default":
            return "%s/%s" % (self.case_id, self.runtime)
        return self.case_id

    def to_json(self) -> Dict[str, Any]:
        return {
            "case": self.case_name,
            "runtime": self.runtime or "default",
            "title": self.title,
            "engine": self.engine,
            "status": self.status,
            "duration": round(self.duration, 4),
            "checks": self.checks,
            "failures": self.failures,
            # The report names the FIRST failed comparison for every failed
            # case; the failures list carries the evidence (actual vs
            # expected) in the same order the case compared them.
            "first_failure": self.failures[0] if self.failures else "",
            "error": self.error,
            "summary": self.summary,
            # The surfaces this run recorded, pass or fail: the gate reads
            # the failing ones for the 'not passed' state and --by-case
            # reads the passing ones as the case's evidence.
            "surfaces": self.surfaces,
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


# Kinds of accepted manifests that lead to pods running in the cluster.
# The runner uses this (started_a_pod) to decide which cases to re-run on
# the second pod runtime: a case that accepted none of these starts no pod,
# so the runtime cannot change its result and it runs once.
POD_STARTING_KINDS = frozenset({
    "Pod", "Job", "Agent", "AgentSession", "CronJob",
    "Deployment", "StatefulSet", "DaemonSet",
})


def started_a_pod(surfaces: "SurfaceRecorder") -> bool:
    """True when the case accepted a manifest of a kind that runs pods.

    The accepted manifests are the ones the API server accepted (the
    recorder's manifest hook), so a refused apply does not count."""
    return bool(POD_STARTING_KINDS & frozenset(surfaces.accepted_kinds()))


def _refusal_flavors() -> tuple:
    """The cli refusal flavors the universe is built from (one place:
    tests/system/coverage.py)."""
    p = str(pathlib.Path(__file__).resolve().parents[1])
    if p not in sys.path:
        sys.path.insert(0, p)
    import coverage as _coverage

    return _coverage.REFUSAL_FLAVORS


_SCENARIO_INFO = None


def _scenario_info():
    """The model's scenarios of use as data (one place:
    model/scenario_lines.py): (area, line) -> the group's dimensions, and the
    set of the ids scenarios() yields.

    The runner has its own scenarios.py (the mock catalog) and it may
    already be imported, so the model's file is loaded by path under a
    private name: the two must never shadow each other."""
    global _SCENARIO_INFO
    if _SCENARIO_INFO is None:
        import importlib.util

        path = (pathlib.Path(__file__).resolve().parents[1]
                / "model" / "scenario_lines.py")
        spec = importlib.util.spec_from_file_location(
            "_model_scenarios", str(path))
        mod = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(mod)
        by_line = {(area, line): dims
                   for area, dims, lines in mod.GROUPS
                   for line in lines}
        _SCENARIO_INFO = (by_line, set(mod.scenarios()))
    return _SCENARIO_INFO


def _current_role(rest, env) -> str:
    """The role the case's REST calls run as right now (j10's _as() is
    the only place that switches it).

    Fake mode: the fake's authz gate reads rest._role. Real mode: the
    journey mints a ServiceAccount token for the role and stashes it in
    rest._role_token (env._role_tokens is the reverse lookup). No role
    token: the run's default token is admin. No token at all: nobody. A
    role token that is not in the cache: no role at all (the point stays
    open rather than wrong).
    """
    role = getattr(rest, "_role", "")
    if role:
        return role
    token = getattr(rest, "_role_token", "")
    if token:
        for name, t in (getattr(env, "_role_tokens", None) or {}).items():
            if t == token:
                return name
        return ""
    if getattr(rest, "token", ""):
        return "admin"
    return "nobody"


def _parts(ctx: "Context") -> Dict[str, List[str]]:
    return {kind: sorted(points) for kind, points in ctx.parts.items()}


def run_case(case: CaseSpec, engine: str, env: Any) -> CaseResult:
    ctx = Context(case, engine, env)
    # Recording hooks: the REST clients and the cluster helpers call back
    # into the recorder through the surface_recorder attribute when it is
    # present (fake, stub and real implementations all honor it). A parked
    ctx.surfaces.mode = getattr(env, "mode", "")
    ctx.surfaces.case = case.case_id
    ctx.surfaces.engine = engine
    for channel in ("rest", "cluster"):
        channel_obj = getattr(env, channel, None)
        if channel_obj is not None:
            channel_obj.surface_recorder = ctx.surfaces
    # The journeys drive the operator REST API; the caller-role is the
    # authority the REST client carries AT THE MOMENT an object is created
    # (j10, j41 and friends switch roles mid-case), so the role is read
    # when a manifest is recorded, not once at case start.
    if getattr(env, "rest", None) is not None:
        ctx.surfaces.set_context(caller="rest")
        ctx.surfaces.set_role_provider(
            lambda rest=env.rest, env=env: _current_role(rest, env))
    else:
        ctx.surfaces.set_context(caller="rest", caller_role="admin")
    # The pod runtime this case runs on: the runner sets it per pass on the
    # real cluster (default pass, then the gvisor pass); stub and fake
    # clusters keep the default.
    runtime = getattr(getattr(env, "cluster", None), "runtime", "default") or "default"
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
                surfaces=ctx.surfaces.dump(),
                runtime=runtime,
                pods_started=started_a_pod(ctx.surfaces),
            summary=ctx.summary,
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
            parts=_parts(ctx),
            surfaces=ctx.surfaces.dump(),
            runtime=runtime,
            pods_started=started_a_pod(ctx.surfaces),
            summary=ctx.summary,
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
            parts=_parts(ctx),
            surfaces=ctx.surfaces.dump(),
            runtime=runtime,
            pods_started=started_a_pod(ctx.surfaces),
            summary=ctx.summary,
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
            surfaces=ctx.surfaces.dump(),
            runtime=runtime,
            pods_started=started_a_pod(ctx.surfaces),
            summary=ctx.summary,
        )


def write_json_report(path: str, results: List[CaseResult], mode: str) -> None:
    payload = {
        "mode": mode,
        "timestamp": time.strftime("%Y-%m-%dT%H:%M:%S%z"),
        "results": [r.to_json() for r in results],
        "summary": summarize(results),
        "surfaces": merge_surfaces(r.surfaces for r in results
                                   if r.status == "pass"),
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
            % (sx.escape(r.case_name), sx.escape("%s [%s]" % (r.case_name, r.engine)), r.duration)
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


def _hook_prove_run() -> None:
    """ctx.prove_run asserts a run's settings against the values the
    case read back and marks the run's pairs covered (runner/
    prove_run.py; defined there so the model import stays with it)."""
    try:
        from prove_run import prove_run as _prove_run_method
    except ImportError:
        return
    Context.prove_run = _prove_run_method


_hook_prove_run()
