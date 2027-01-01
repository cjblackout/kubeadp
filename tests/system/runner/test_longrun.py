# Copyright Contributors to the kubeadp project
"""The long run's evaluation is not a no-op, and the sampler survives.

Every rule rejects the defect its line names and accepts the healthy series:
a flat memory that drifts, a thousand jobs that leak, a schedule that misses
or doubles a run, a viewer that doubles a line, a store that keeps growing,
runs that are lost.  A green test that proves nothing is worse than an open
point, so each rule is checked both ways here, offline, on recorded series
defined in this file (the driver itself carries no fixture data).  And the
sampler itself is run for three scaled minutes against a stubbed product:
a program that dies at its first line writes no rows, and that is the fault
this test exists to catch.
"""

import base64
import json
import os
import re
import sqlite3
import sys
import tempfile
import unittest
from pathlib import Path

sys.path[:0] = [str(Path(__file__).resolve().parent)]

import longrun as lr


# -- recorded series: each is a list of (t, value) the rules must judge ----
def _flat(n, base):
    return [(t, base) for t in range(n)]


def _leak(n, start, step):
    return [(t, start + step * t) for t in range(n)]


def _cadence_ok(total, every):
    return [(t, 1) for t in range(0, total + 1, every)]


def _cadence_miss(total, every, at):
    return [(t, 1) for t in range(0, total + 1, every) if t != at]


def _lines_ok(n):
    return [(t, t + 1) for t in range(n)]


def _doubled_line(n, at):
    out = []
    for t in range(n):
        out.append((t, t if t == at else t + 1))
    return out


def _drift_ok(n, base):
    return [(t, base) for t in range(n)]


def _drift_bad(n, base, rise):
    return [(t, base + rise * t // n) for t in range(n)]


def _oldest_first_ok(n):
    return [(t, t // 2) for t in range(n)]


def _oldest_first_bad(n):
    return [(t, 1000 - t // 2) for t in range(n)]


def _each_ends_ok(n, limit):
    return [(t, min(t, limit)) for t in range(n)]


def _each_ends_lost(n, limit):
    return [(t, min(t, limit - 1)) for t in range(n)]


class Rules(unittest.TestCase):
    def _ok(self, *a, **k):
        ok, detail = lr.evaluate(*a, **k)
        self.assertTrue(ok, detail)

    def _bad(self, *a, **k):
        ok, detail = lr.evaluate(*a, **k)
        self.assertFalse(ok, detail)

    def test_flat(self):
        self._ok("flat", _flat(60, 1024), tolerance=64)
        self._bad("flat", [(t, 1024 + 2 * t if t > 40 else 1024) for t in range(60)],
                  tolerance=64)

    def test_no_leak(self):
        self._ok("no-leak", _flat(60, 5), tolerance=4)
        self._bad("no-leak", _leak(60, 0, 2), tolerance=4)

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
        self._ok("cadence", _cadence_ok(120, 5), every=5)
        self._bad("cadence", _cadence_miss(120, 5, 30), every=5)

    def test_no_dupes(self):
        self._ok("no-dupes", _lines_ok(60))
        self._bad("no-dupes", _doubled_line(60, 30))

    def test_drift(self):
        self._ok("drift", _drift_ok(1440, 1024), tolerance=64)
        self._bad("drift", _drift_bad(1440, 1024, 256), tolerance=64)

    def test_oldest_first(self):
        self._ok("oldest-first", _oldest_first_ok(1440))
        self._bad("oldest-first", _oldest_first_bad(1440))

    def test_each_ends(self):
        self._ok("each-ends", _each_ends_ok(1440, 1000), limit=1000)
        self._bad("each-ends", _each_ends_lost(1440, 1000), limit=1000)

    def test_not_enough_samples_never_ok(self):
        for rule in ("flat", "no-leak", "cadence", "drift", "each-ends",
                     "oldest-first", "no-dupes"):
            ok, detail = lr.evaluate(rule, [])
            self.assertFalse(ok, rule)
            self.assertIn("not enough samples", detail, rule)
            ok, _d = lr.evaluate(rule, [(0, 1)])
            self.assertFalse(ok, rule)

    def test_unknown_rule(self):
        ok, detail = lr.evaluate("no-such-rule", _flat(60, 1))
        self.assertFalse(ok)
        self.assertIn("unknown rule", detail)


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


# -- the stub product: enough of the runner API to run the sampler offline --
class _StubCluster:
    def __init__(self, db_b64):
        self._db_b64 = db_b64

    def _run(self, *args, **kw):
        if "get" in args and "pods" in args:
            return "stub-pod\n"
        return ""

    def exec_in_pod(self, pod, ns, cmd, container=None):
        sh = cmd[2] if len(cmd) > 2 and cmd[0] == "sh" else ""
        if "memory.current" in sh:
            return "104857600\n"
        if "grep -c" in sh and "/proc" in sh:
            return "42\n"
        if "ls -1d /workspace/*/" in sh:
            return "3\n"
        if "/proc/[0-9]*/fd/" in sh:
            return "100\n"
        if "state.sqlite-wal" in sh:
            return ""
        if "state.sqlite-shm" in sh:
            return ""
        if "state.sqlite" in sh:
            return self._db_b64
        if "du -sb /workspace/.roots" in sh:
            return "1048576\n"
        if "du -sb /workspace/.logs" in sh:
            return "2097152\n"
        if "ls -1 /data/sessions/logs" in sh:
            return "job1\njob2\n"
        if "invocations.jsonl" in sh:
            return ""
        if "grep -c lr-first-task" in sh:
            return "1\n"
        return ""

    def get(self, kind, name, ns):
        return {"status": {"containerStatuses": [{"restartCount": 0}]}}

    def list(self, kind, ns):
        return []

    def list_labeled(self, kind, ns, key, value):
        return []

    def create_project(self, name, ns, spec):
        return None

    def create_agent(self, name, ns, spec, wait_ready=True):
        return None

    def wait_agent_ready(self, name, ns, timeout=240):
        return None

    def create_job(self, name, ns, spec, agent=None, wait_terminal=True):
        return None

    def apply(self, obj, server_side=False):
        return None


class _StubRest:
    # The session event log grows by one turn line per message, exactly like
    # the product: r_latency captures the log, sends a message, and waits for
    # the NEW line. A static log would already contain that line (the install
    # sends a first turn) and the poll would never see anything new.
    def __init__(self):
        self.base = "http://127.0.0.1:1"
        self.token = "t"
        self._turns = 0

    def dispatch(self, method, path, body):
        if method == "GET" and "/info" in path:
            return 200, {"version": "stub-1.0"}
        if method == "POST" and path.endswith("/message"):
            self._turns += 1
            return 200, {"ok": True}
        if method == "GET" and "/log" in path:
            lines = ["turn %d completed" % i for i in range(1, self._turns + 1)]
            return 200, "\n".join(lines)
        if method == "POST" and path.endswith("/agentsessions"):
            return 200, {"id": "conv-1"}
        if method == "GET" and re.search(r"/agentsessions/[^/]+$", path):
            return 200, {"id": "conv-1"}
        if method == "POST" and "/compact" in path:
            return 200, {"ok": True}
        if method == "GET" and "/job-log" in path:
            return 200, "job log content"
        return 200, {}


def _stub_db_b64():
    # a real, tiny state database, so r_db_rows runs a genuine sqlite3 count
    d = tempfile.mkdtemp()
    db = os.path.join(d, "state.sqlite")
    con = sqlite3.connect(db)
    con.execute("create table jobs (id integer primary key, name text)")
    con.execute("insert into jobs (name) values ('a'), ('b'), ('c')")
    con.commit()
    con.close()
    with open(db, "rb") as f:
        return base64.b64encode(f.read()).decode()


class SamplerSmoke(unittest.TestCase):
    """The sampler survives its first lines and writes rows, offline.

    Three scaled minutes against a stubbed product.  A program that dies at
    its first line (a wrong exec type, a missing file, an unhandled route)
    writes no data rows, and this test fails.
    """

    def test_three_minutes_writes_rows(self):
        ns = "stub-ns"
        root = tempfile.mkdtemp()
        old = os.environ.get("KUBEADP_LONGRUN_DIR")
        os.environ["KUBEADP_LONGRUN_DIR"] = root
        try:
            cluster = _StubCluster(_stub_db_b64())
            rest = _StubRest()
            lr._sampler(ns, ["opencode"], 3, 0.0, cluster=cluster, rest=rest)
            path = lr.samples_path(ns)
            self.assertTrue(path.exists(), "the sampler wrote no samples file")
            rows = [json.loads(l) for l in path.read_text().splitlines() if l.strip()]
            data = [r for r in rows if r["signal"] != "start"]
            self.assertGreaterEqual(len(data), 3, "the sampler wrote almost no rows")
            for r in data:
                for key in ("t", "engine", "signal", "value", "raw"):
                    self.assertIn(key, r)
            # the state database was really counted (three rows in the stub db)
            dbs = [r for r in data if r["signal"] == "db_rows" and r["value"] is not None]
            self.assertTrue(dbs, "the state db rows were never read")
            self.assertEqual(dbs[0]["value"], 3)
        finally:
            if old is None:
                os.environ.pop("KUBEADP_LONGRUN_DIR", None)
            else:
                os.environ["KUBEADP_LONGRUN_DIR"] = old


if __name__ == "__main__":
    unittest.main()
