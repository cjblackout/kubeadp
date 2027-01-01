# Copyright Contributors to the kubeadp project
"""The tables of model/rows/ fit the catalogue, and their probes can fail."""
import sys
import unittest
from pathlib import Path
from types import SimpleNamespace as NS

ROOT = Path(__file__).resolve().parents[3]
sys.path[:0] = [str(ROOT / p) for p in ("tests/system/model", "tests/system", "tests/coverage", "tests/system/runner")]

import contract as c  # noqa: E402
import coverage  # noqa: E402
import scenarios  # noqa: E402

c.load()


class Tables(unittest.TestCase):
    def test_tables_are_complete(self):
        points = set(coverage.universe()["crd_field"])
        lines = {"%s: %s" % (a, x) for a, _d, ls in scenarios.GROUPS for x in ls}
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


if __name__ == "__main__":
    unittest.main()
