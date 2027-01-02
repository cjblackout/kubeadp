# Copyright Contributors to the kubeadp project
"""The tables of model/rows/ fit the catalogue, and their probes can fail."""
import itertools
import sys
import time
import unittest
from pathlib import Path
from types import SimpleNamespace as NS
from unittest import mock

ROOT = Path(__file__).resolve().parents[3]
sys.path[:0] = [str(ROOT / p) for p in ("tests/system/model", "tests/system", "tests/coverage", "tests/system/runner")]

import contract as c  # noqa: E402
import coverage  # noqa: E402
import idle_product as idle  # noqa: E402
import scenario_lines  # noqa: E402

c.load()


unittest.TestCase.maxDiff = None


class Tables(unittest.TestCase):
    def test_tables_are_complete(self):
        points = set(coverage.universe()["crd_field"])
        lines = {"%s: %s" % (a, x) for a, _d, ls in scenario_lines.GROUPS for x in ls}
        self.assertEqual(c.problems(points, lines), [])

    def test_a_wrong_product_is_seen(self):
        rest = NS(token="tok-secret", get_json=lambda path: (200, {"displayName": "other", "phase": "Running"}))
        cluster = NS(get=lambda kind, name, ns: {"status": {"phase": "Running"}, "spec": {"env": "tok-secret"}})
        w = c.World(NS(env=NS(rest=rest, cluster=cluster, namespace="ns")), {}, {"Job": "j"})
        seen, wanted = c.PROBES["same_in_rest"](w, c.ROWS["Job.spec.displayName"], "first name")
        self.assertNotEqual(seen, wanted)
        self.assertEqual(c.broken(w), ["no_token_in_the_objects: Job"])

    def test_the_ways_take_turns(self):
        w = c.World(NS(), {}, {"Job": "j"})
        done, saved = [], dict(c.DRIVERS["stop job"])
        c.DRIVERS["stop job"].update({k: (lambda world, k=k: done.append(k)) for k in saved})
        try:
            for _ in range(4):
                w.act("stop job")
        finally:
            c.DRIVERS["stop job"].update(saved)
        self.assertEqual(done, ["rest", "cli", "kubectl", "rest"])

    def test_the_patch_of_a_row(self):
        self.assertEqual(c.ROWS["Agent.spec.suspend"].patch(True), {"spec": {"suspend": True}})


class Fixtures(unittest.TestCase):
    """Every fixture runs offline, returns the values of its world and never
    writes a row (Row is frozen and every world shares it)."""

    def test_every_fixture_runs(self):
        env = NS(mode="fake", cluster=NS(apply=lambda *a, **k: {}), rest=NS(), namespace="ns")
        world = c.World(NS(env=env), {}, {"Agent": "cov-a", "AgentSession": "cov-s"})
        for point, row in sorted(c.ROWS.items()):
            before = row.good
            fn = c.fixture_for(row)
            if fn is None:
                self.assertEqual(c.values_of(world, row), before, point)
                continue
            got = fn(world, row)
            self.assertEqual(row.good, before, "%s: a fixture must not write the row" % point)
            want = got if got is not None else before
            if got is not None:
                world.notes.setdefault("fixture_values", {})[point] = got
            values = c.values_of(world, row)
            self.assertEqual(values, want, point)
            self.assertGreaterEqual(len({repr(v) for v in values}), 2,
                                    "%s: the values of the world need two different entries" % point)
            self.assertEqual(fn(world, row), got, "%s: the fixture is not idempotent" % point)

    def test_every_fixture_covers_a_row(self):
        for prefix in c.FIXTURES:
            self.assertTrue(any(p.startswith(prefix) for p in c.ROWS),
                            "fixture %r covers no row" % prefix)


# Errors of the code of a case, never an answer of the product.
BROKEN = (TypeError, AttributeError, NameError, ImportError, UnboundLocalError)


class NothingPassesOnAnIdleProduct(unittest.TestCase):
    """A product that stores and shows every value but does nothing with it:
    whatever passes there proves nothing (runner/idle_product.py)."""

    def setUp(self):
        clock = idle.Clock()
        for name, fake in (("monotonic", clock.read), ("time", clock.read), ("sleep", clock.sleep)):
            patcher = mock.patch.object(time, name, fake)
            patcher.start()
            self.addCleanup(patcher.stop)

    def world(self, settings):
        ctx = idle.IdleContext(settings.get("engine", "opencode"))
        kinds = {r.kind for r in c.ROWS.values()} | {"Agent", "Project", "Job", "AgentSession"}
        w = c.World(ctx, dict(settings), {k: "idle-" + k.lower() for k in kinds})
        w.notes.update(probe_timeout=5.0, invariant_timeout=5.0)
        for kind, name in w.names.items():
            ctx.env.store(kind, name, {"status": {"phase": "Running"}})
        return w

    def test_every_probe_fails(self):
        passed = []
        for point, row in sorted(c.ROWS.items()):
            if point in c.SHOWN_ONLY:
                continue
            w = self.world(row.needs)
            try:
                for value in row.good[:2]:
                    w.ctx.env.store(row.kind, w.names[row.kind], idle.nested(row.path, value))
                    seen, wanted = c.PROBES[row.probe](w, row, value)
                if seen == wanted:
                    passed.append("%s (%s)" % (point, row.probe))
            except BROKEN as e:
                passed.append("%s (%s) is broken: %s: %s" % (point, row.probe, type(e).__name__, e))
            except Exception:  # a probe that gives up has not passed
                continue
        self.assertEqual(passed, [], "%d rows are broken or pass on a product that does nothing" % len(passed))

    def test_every_scenario_fails(self):
        dims = {"%s: %s" % (area, line): dict(names) for area, names, lines in scenario_lines.GROUPS for line in lines}
        passed = []
        for line, scenario in sorted(c.SCENARIOS.items()):
            if line in c.STORED_LINES:
                continue
            names = dims[line]
            claims = line.split(":")[0] in c.CLUSTER_AREAS
            for values in itertools.product(*names.values()):
                w = self.world(dict(zip(names, values)))
                before = w.ctx.env.acts
                try:
                    scenario(w)
                except BROKEN as e:
                    passed.append("%s %s is broken: %s: %s" % (line, values, type(e).__name__, e))
                except c.NotClaimed:
                    continue
                except Exception:  # a failed comparison or a wait that ran out
                    claims = True
                    if w.ctx.env.acts == before:
                        passed.append("%s %s only looks: it changes nothing" % (line, values))
                    continue
                else:
                    passed.append("%s %s, %d checks" % (line, values, len(w.ctx.recorder.checks)))
            if not claims:
                passed.append("%s proves nothing for any of its dimensions" % line)
        self.assertEqual(passed, [], "%d scenarios are broken or pass on a product that does nothing" % len(passed))


class J614Manifests(unittest.TestCase):
    """Every J614 group's base, value-0, and value-1 manifests must satisfy
    the CRD schema (types, required, unknown fields, enums, patterns, CEL)."""

    def test_every_group_manifest_validates(self):
        import crd_validate
        jdir = str(ROOT / "tests/system/journeys")
        if jdir not in sys.path:
            sys.path.insert(0, jdir)
        import j614_live_sweep as j614  # noqa: E402
        gs = j614._groups(c)
        bad = []
        for (kind, effect, gname), rows in sorted(gs.items()):
            names = {k: "j614-%s-%s" % (kind.lower()[:8], sfx)
                     for k, sfx in (("Project", "p"), ("Agent", "a"),
                                    ("AgentTemplate", "t"), ("KubeadpConfig", "k"),
                                    ("Job", "j"), ("AgentSession", "s"),
                                    ("CronJob", "c"), ("Team", "tm"),
                                    ("A2APolicy", "ap"))}
            if kind == "KubeadpConfig":
                names["KubeadpConfig"] = "cluster"
            ns = None if kind == "KubeadpConfig" else "ns"
            for label, spec in (
                ("base", j614._base(kind, "opencode", names)),
                ("v0", j614._merge_spec(j614._base(kind, "opencode", names), j614._group_spec(rows, 0))),
                ("v1", j614._merge_spec(j614._base(kind, "opencode", names), j614._group_spec(rows, 1))),
            ):
                cr = j614._obj(kind, names[kind], ns, spec)
                try:
                    crd_validate.validate_cr(cr, str(ROOT), existing=None)
                except Exception as exc:
                    msg = str(exc).replace("\n", " ")
                    bad.append("%s/%s [%s]: %s" % (kind, gname, label, msg[:220]))
        self.assertEqual(bad, [], "%d invalid J614 manifests:\n%s" % (len(bad), "\n".join(bad[:30])))

    def test_every_row_has_a_place_and_no_placeholder_refs(self):
        import live_arrivals as la
        import surfaces
        missing = []
        for crd in surfaces.load_crds():
            k = crd["kind"]
            for p in crd["spec_field_paths"]:
                if p != "spec" and not la.with_place(k, p):
                    missing.append("%s.%s" % (k, p))
        self.assertEqual(missing, [], "rows without a delivered place: %s" % missing[:20])
        jdir = str(ROOT / "tests/system/journeys")
        if jdir not in sys.path:
            sys.path.insert(0, jdir)
        import j614_live_sweep as j614
        bad_refs = []
        for (kind, _eff, gname), rows in sorted(j614._groups(c).items()):
            if kind in ("Job", "AgentSession") and all((kind, r.path) in j614._IMMUTABLE_REFUSAL for r in rows):
                continue
            for r in rows:
                if r.path in ("spec.agentRef", "spec.agentRef.name", "spec.project"):
                    if j614._pair_for(r, 0) in ("one", {"name": "one"}):
                        bad_refs.append("%s/%s: %s" % (kind, gname, r.path))
        self.assertEqual(bad_refs, [], "placeholder refs in non-immutable groups: %s" % bad_refs)


if __name__ == "__main__":
    unittest.main()
