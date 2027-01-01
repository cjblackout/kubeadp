# Copyright Contributors to the kubeadp project
"""The long run's evaluation is not a no-op.

Every rule rejects the defect its line names and accepts the healthy series:
a flat memory that drifts, a thousand jobs that leak, a schedule that misses
or doubles a run, a viewer that doubles a line, a store that keeps growing,
runs that are lost.  A green test that proves nothing is worse than an open
point, so each rule is checked both ways here, offline, on recorded series.
"""

import sys
import unittest
from pathlib import Path

sys.path[:0] = [str(Path(__file__).resolve().parent)]

import longrun as lr


class Rules(unittest.TestCase):
    def _ok(self, *a, **k):
        ok, detail = lr.evaluate(*a, **k)
        self.assertTrue(ok, detail)

    def _bad(self, *a, **k):
        ok, detail = lr.evaluate(*a, **k)
        self.assertFalse(ok, detail)

    def test_flat(self):
        self._ok("flat", lr.flat(60, 1024), tolerance=64)
        self._bad("flat", [(t, 1024 + 2 * t if t > 40 else 1024) for t in range(60)],
                  tolerance=64)

    def test_no_leak(self):
        self._ok("no-leak", lr.flat(60, 5), tolerance=4)
        self._bad("no-leak", lr.leak(60, 0, 2), tolerance=4)

    def test_zero(self):
        self._ok("zero", [(t, 0) for t in range(10)])
        self._bad("zero", [(0, 0), (1, 1)])

    def test_recall_and_intact(self):
        self._ok("recall", [(t, 1) for t in range(10)])
        self._ok("intact", [(t, 1) for t in range(10)])
        self._bad("recall", [(0, 1), (1, 0)])
        self._bad("intact", [(0, 1), (1, 0)])

    def test_within(self):
        self._ok("within", [(t, 100) for t in range(10)], limit=1000)
        self._bad("within", [(0, 2000), (1, 100)], limit=1000)
        self._bad("within", [(t, 100) for t in range(10)])  # no limit

    def test_cadence(self):
        self._ok("cadence", lr.cadence_ok(120, 5))
        self._bad("cadence", lr.cadence_miss(120, 5, 30))

    def test_no_dupes(self):
        self._ok("no-dupes", lr.lines_ok(60))
        self._bad("no-dupes", lr.doubled_line(60, 30))

    def test_drift(self):
        self._ok("drift", lr.drift_ok(1440, 1024), tolerance=64)
        self._bad("drift", lr.drift_bad(1440, 1024, 256), tolerance=64)

    def test_oldest_first(self):
        self._ok("oldest-first", lr.oldest_first_ok(1440))
        self._bad("oldest-first", lr.oldest_first_bad(1440))

    def test_each_ends(self):
        self._ok("each-ends", lr.each_ends_ok(1440, 1000), limit=1000)
        self._bad("each-ends", lr.each_ends_lost(1440, 1000), limit=1000)

    def test_not_enough_samples_never_ok(self):
        for rule in ("flat", "no-leak", "cadence", "drift", "each-ends",
                     "oldest-first", "no-dupes"):
            ok, detail = lr.evaluate(rule, [])
            self.assertFalse(ok, rule)
            self.assertIn("not enough samples", detail, rule)
            ok, _d = lr.evaluate(rule, [(0, 1)])
            self.assertFalse(ok, rule)

    def test_unknown_rule(self):
        ok, detail = lr.evaluate("no-such-rule", lr.flat(60, 1))
        self.assertFalse(ok)
        self.assertIn("no rule named", detail)


class InstallContracts(unittest.TestCase):
    """The program installs and calls only what the product accepts.

    Every object it installs must pass the CRD validation the server applies,
    and every REST route it calls must be granted in the RouteAuthzTable, so a
    manifest or route that is wrong is caught before the day starts.
    """

    def setUp(self):
        self.repo = Path(__file__).resolve().parents[3]

    def test_manifests_validate(self):
        # every object the program installs must pass the CRD validation the
        # server would apply: the Agent, the Project, the Team, the CronJob
        # (whose jobTemplate is a real JobSpec), and the Jobs it creates.
        import crd_validate

        ns = "longrun-ns"
        agent = "longrun-opencode"
        crs = [
            {"apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent",
             "metadata": {"name": agent, "namespace": ns},
             "spec": lr.agent_spec("opencode", ns)},
            {"apiVersion": "kubeadp.io/v1alpha1", "kind": "Project",
             "metadata": {"name": "longrun", "namespace": ns},
             "spec": {"repos": []}},
            {"apiVersion": "kubeadp.io/v1alpha1", "kind": "Team",
             "metadata": {"name": "longrun", "namespace": ns},
             "spec": {"a2a": {"enabled": True}}},
            lr.cronjob_manifest(agent, ns),
            {"apiVersion": "kubeadp.io/v1alpha1", "kind": "Job",
             "metadata": {"name": "longrun-allday", "namespace": ns},
             "spec": lr.job_spec(agent, "scenario:j2_stall hold the day")},
            {"apiVersion": "kubeadp.io/v1alpha1", "kind": "Job",
             "metadata": {"name": "lr-short-1", "namespace": ns},
             "spec": lr.job_spec(agent, "scenario:j1_discard short run 1")},
        ]
        for cr in crs:
            with self.subTest(kind=cr["kind"], name=cr["metadata"]["name"]):
                crd_validate.validate_cr(cr, self.repo)

    def test_routes_in_authz(self):
        # every REST route the program calls is granted in the RouteAuthzTable
        authz = (self.repo / "internal" / "server" / "authz.go").read_text()
        for route in lr.ROUTES:
            with self.subTest(route=route):
                self.assertIn(route, authz)


if __name__ == "__main__":
    unittest.main()
