"""Unit tests for the rule "a surface proven only by refusal stays open".

Recorder level: the SurfaceRecorder records refused answers (a 4xx/5xx
answer to a known route, a non-zero cli exit), and dump() keeps such a
surface out of `covered` unless the same surface was also answered
successfully in the same case.

Gate level: on a small made-up record tree, coverage.load_records +
covered_of counts a refused-only route as open, and the same route is
covered once another record proves it with a successful call.

Only the Python standard library. check.sh runs this via unittest
discovery (the "rules" step).
"""

from __future__ import annotations

import importlib.util
import json
import os
import pathlib
import re
import subprocess
import sys
import tempfile
import types
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))  # tests/system/runner
ROOT = os.path.dirname(os.path.dirname(os.path.dirname(HERE)))
if HERE not in sys.path:
    sys.path.insert(0, HERE)

import framework  # noqa: E402
import record  # noqa: E402


def _first_rest_route():
    """One real operator route ("METHOD", "/pattern") from the product."""
    cov = os.path.join(ROOT, "tests", "coverage")
    if cov not in sys.path:
        sys.path.insert(0, cov)
    import surfaces

    r = surfaces.load_rest_routes()[0]
    return r["method"], r["pattern"]


def _concrete(pattern: str) -> str:
    """A concrete path that matches the pattern (params replaced by 'x')."""
    return re.sub(r"\{[^}]+\}", "x", pattern)


class RecorderRefusalTest(unittest.TestCase):
    def _recorder(self):
        return record.SurfaceRecorder(mode="real", case="T-1", engine="opencode")

    def _resolved(self, method, pattern):
        return record._match_route(method, _concrete(pattern),
                                   record._route_tables_cached()[0])

    def test_refused_route_is_not_covered(self):
        method, pattern = _first_rest_route()
        resolved = self._resolved(method, pattern)
        rec = self._recorder()
        rec.rest(method, _concrete(pattern), 403)
        rec.prove("rest", resolved)
        dump = rec.dump()
        self.assertIn(resolved, dump.get("refused", {}).get("rest", set()))
        self.assertNotIn(resolved, dump["covered"].get("rest", set()))

    def test_successful_route_is_covered(self):
        method, pattern = _first_rest_route()
        resolved = self._resolved(method, pattern)
        rec = self._recorder()
        rec.rest(method, _concrete(pattern), 200)
        rec.prove("rest", resolved)
        dump = rec.dump()
        self.assertIn(resolved, dump["covered"].get("rest", set()))
        self.assertNotIn(resolved, dump.get("refused", {}).get("rest", set()))

    def test_success_after_refusal_covers(self):
        method, pattern = _first_rest_route()
        resolved = self._resolved(method, pattern)
        rec = self._recorder()
        rec.rest(method, _concrete(pattern), 403)
        rec.rest(method, _concrete(pattern), 200)
        rec.prove("rest", resolved)
        dump = rec.dump()
        self.assertIn(resolved, dump["covered"].get("rest", set()))
        self.assertNotIn(resolved, dump.get("refused", {}).get("rest", set()))

    def _ctx(self):
        case = framework.CaseSpec(case_id="T-1", title="t", journey="T",
                                  description="d", run=lambda c, e: None)
        return framework.Context(case, "opencode", types.SimpleNamespace())

    def test_cli_refusal_is_not_covered(self):
        ctx = self._ctx()
        fake = types.SimpleNamespace(returncode=2, stdout="denied", stderr="")
        real_run = subprocess.run
        subprocess.run = lambda *a, **k: fake
        try:
            ctx.prove_cli("team", ["team"], "denied", code=2)
        finally:
            subprocess.run = real_run
        dump = ctx.surfaces.dump()
        self.assertIn("team", dump.get("refused", {}).get("cli", set()))
        self.assertNotIn("team", dump["covered"].get("cli", set()))

    def test_cli_success_covers(self):
        ctx = self._ctx()
        fake = types.SimpleNamespace(returncode=0,
                                     stdout="Team inspection operations",
                                     stderr="")
        real_run = subprocess.run
        subprocess.run = lambda *a, **k: fake
        try:
            ctx.prove_cli("team", ["team"], "Team inspection operations")
        finally:
            subprocess.run = real_run
        dump = ctx.surfaces.dump()
        self.assertIn("team", dump["covered"].get("cli", set()))
        self.assertNotIn("team", dump.get("refused", {}).get("cli", set()))


def _load_coverage():
    path = os.path.join(ROOT, "tests", "system", "coverage.py")
    spec = importlib.util.spec_from_file_location("syscoverage", path)
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


class GateRefusalTest(unittest.TestCase):
    def test_refused_only_route_stays_open_until_success(self):
        cov = _load_coverage()
        method, pattern = _first_rest_route()
        route = "%s %s" % (method, pattern)
        with tempfile.TemporaryDirectory() as d:
            surf = os.path.join(d, "surfaces")
            os.makedirs(surf)
            with open(os.path.join(surf, "t.opencode.json"), "w") as f:
                json.dump({"mode": "real", "case": "T", "engine": "opencode",
                           "refused": {"rest": [route]}}, f)
            covered, _applied, _used, usage, counted, _sk = cov.load_records([pathlib.Path(d)], "real")
            self.assertEqual(counted, 1)
            # The refused route is not covered and is not even "used": a
            # refusal is not a call the route answered for the caller.
            self.assertFalse(cov.covered_of("rest", route, covered.get("rest", set())))
            self.assertNotIn(route, usage.get("rest", {}))
            # A second record that proves the route with a successful call
            # closes it.
            with open(os.path.join(surf, "u.opencode.json"), "w") as f:
                json.dump({"mode": "real", "case": "U", "engine": "opencode",
                           "covered": {"rest": [route]}}, f)
            covered2, _a2, _u2, usage2, counted2, _sk2 = cov.load_records([pathlib.Path(d)], "real")
            self.assertEqual(counted2, 2)
            self.assertTrue(cov.covered_of("rest", route, covered2.get("rest", set())))
            self.assertEqual(usage2.get("rest", {}).get(route), 1)


if __name__ == "__main__":
    unittest.main()
