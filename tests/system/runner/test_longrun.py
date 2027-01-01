# Copyright Contributors to the kubeadp project
"""The long run and its scenarios are not no-ops.

Three layers, all offline:

1. Every rule of ``longrun.evaluate`` rejects the defect its line names and
   accepts the healthy series, on recorded series defined in this file (the
   driver itself carries no fixture data).
2. The real sampler loop runs a FULL simulated day (1440 minutes, without
   waiting, on an injected clock) against a stub product, and the real
   eleven scenarios judge the ``samples.jsonl`` the sampler wrote.
3. For every scenario there is a faulty product (a leaked process, a missed
   schedule, a duplicated viewer line, a lost run, ...): exactly that
   scenario must fail, and the other ten must pass.

A green test that proves nothing is worse than an open point.
"""

import base64
import importlib.util
import json
import os
import re
import shutil
import sqlite3
import sys
import tempfile
import unittest
from pathlib import Path

sys.path[:0] = [str(Path(__file__).resolve().parent)]

import longrun as lr

MODEL_DIR = str(Path(__file__).resolve().parent.parent / "model")
if MODEL_DIR not in sys.path:
    sys.path.insert(0, MODEL_DIR)

import contract as c

_STUB_BUILD = "stub-build-1"

# the real scenario module, so the acceptance runs the real eleven scenarios.
# Another test (test_contract) may have loaded it already via contract.load();
# a second execution would re-register the scenarios and fail.
ROWS_LR = sys.modules.get("model_rows_longrun")
if ROWS_LR is None:
    _spec = importlib.util.spec_from_file_location(
        "model_rows_longrun", str(Path(MODEL_DIR) / "rows" / "longrun.py"))
    ROWS_LR = importlib.util.module_from_spec(_spec)
    sys.modules["model_rows_longrun"] = ROWS_LR
    _spec.loader.exec_module(ROWS_LR)


class Rules(unittest.TestCase):
    def _ok(self, *a, **k):
        ok, detail = lr.evaluate(*a, **k)
        self.assertTrue(ok, detail)

    def _bad(self, *a, **k):
        ok, detail = lr.evaluate(*a, **k)
        self.assertFalse(ok, detail)

    def test_drift(self):
        # quiet times: a slow leak (100 MiB a day on a scaled day) must show
        self._ok("drift", [(t, 1024) for t in range(60)], tolerance=64)
        self._bad("drift", [(t, 1024 + 2 * t) for t in range(60)], tolerance=64)

    def test_no_leak(self):
        # a legitimate rise to the cap early is steady state; a leak climbs on
        self._ok("no-leak", [(t, min(t, 10) * 100) for t in range(60)], tolerance=4)
        self._bad("no-leak", [(t, 30 + t) for t in range(60)], tolerance=4)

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
        ok, detail = lr.evaluate("within", [(t, 100) for t in range(10)])
        self.assertFalse(ok)
        self.assertIn("no limit", detail)

    def test_schedule(self):
        self._ok("schedule", [(0, 1), (5, 1), (10, 1), (15, 1)], every=5)
        self._bad("schedule", [(0, 1), (5, 1), (20, 1)], every=5)  # a run missed
        self._bad("schedule", [(0, 1), (5, 2)], every=5)           # a double start

    def test_each_ends(self):
        self._ok("each-ends", [(t, min(t, 3)) for t in range(6)], limit=3)
        self._bad("each-ends", [(t, min(t, 2)) for t in range(6)], limit=3)

    def test_not_enough_samples_never_ok(self):
        for rule in ("drift", "no-leak", "zero", "recall", "within",
                     "schedule", "each-ends"):
            ok, detail = lr.evaluate(rule, [])
            self.assertFalse(ok, rule)
            self.assertIn("not enough samples", detail, rule)
            ok, _d = lr.evaluate(rule, [(0, 1)])
            self.assertFalse(ok, rule)

    def test_unknown_rule(self):
        ok, detail = lr.evaluate("no-such-rule", [(0, 1), (1, 1)])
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
        import crd_validate

        ns = "longrun-ns"
        agent = "lr-opencode-quiet"
        crs = [
            {"apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent",
             "metadata": {"name": agent, "namespace": ns},
             "spec": lr.agent_spec("opencode", ns)},
            {"apiVersion": "kubeadp.io/v1alpha1", "kind": "Project",
             "metadata": {"name": "longrun", "namespace": ns},
             "spec": {"repos": [{"name": "longrun",
                                 "git": {"repository": lr.REPO_URL, "ref": "HEAD"}}]}},
            {"apiVersion": "kubeadp.io/v1alpha1", "kind": "Team",
             "metadata": {"name": "longrun", "namespace": ns},
             "spec": {"a2a": {"enabled": True}}},
            lr.cronjob_manifest(agent, ns, "opencode"),
            {"apiVersion": "kubeadp.io/v1alpha1", "kind": "Job",
             "metadata": {"name": "lr-allday-opencode", "namespace": ns},
             "spec": lr.job_spec(agent, "j1_turnwrite", "first turn sets %s" % lr.RECALL_MARK,
                                 hindsight={"enabled": True, "query": lr.RECALL_MARK})},
            {"apiVersion": "kubeadp.io/v1alpha1", "kind": "Job",
             "metadata": {"name": "lr-short-1", "namespace": ns},
             "spec": lr.job_spec(agent, "j1_discard", "short run 1")},
        ]
        for cr in crs:
            with self.subTest(kind=cr["kind"], name=cr["metadata"]["name"]):
                crd_validate.validate_cr(cr, self.repo)

    def test_routes_in_authz(self):
        authz = (self.repo / "internal" / "server" / "authz.go").read_text()
        for route in lr.ROUTES:
            with self.subTest(route=route):
                self.assertIn(route, authz)


# -- the stub product: a whole simulated day, healthy or with one fault -----
class StubProduct:
    """Enough of the runner API to run the real sampler for a full day.

    It serves both roles the driver needs (the cluster and the REST API) from
    ONE object, so the clock state is shared.  The minute advances as the
    driver creates the short jobs and commits; the stub stays passive.  One
    ``fault`` switch breaks exactly one behaviour.
    """

    def __init__(self, fault=""):
        self.fault = fault
        self.m = 0
        self.job_objs = []
        self._pending = []      # (due minute, job obj)
        self._done_i = 0
        self.sched = {}         # engine -> [slot minutes]
        self.sessions = {}      # session name -> log lines
        self.turns = {}         # session name -> message count
        self.held = {}          # session name -> (text, polls left)
        self.joblog = {}        # job name -> log lines
        self.compactions = {}   # job name -> count

    # -- the cluster side ---------------------------------------------------
    def _run(self, *args, allow_fail=False):
        a = list(args)
        if a[0] == "kubectl":
            if a[1] == "get" and a[2] == "pods":
                lab = a[a.index("-l") + 1]
                return "stub-%s\n" % lab.split("=", 1)[1]
            if a[1] == "exec" and a[-1] == "/sys/fs/cgroup/memory.current":
                mi = 256 if a[2] == "stub-controller" else 128
                return str(mi * 1024 * 1024)
            if a[1] == "logs":
                comp = a[a.index("-l") + 1].rsplit("=", 1)[1]
                if self.fault == "renewal_failure" and comp == "controller" \
                        and self.m >= 600:
                    return ("2027-01-01T00:00:00Z token renewal failed: "
                            "tls handshake refused\n")
                return ""
            if a[1] == "delete":
                return ""
        return ""

    def exec_in_pod(self, pod, ns, cmd, container=None):
        sh = cmd[2] if len(cmd) > 2 else ""
        eng = pod.split("stub-lr-")[1].split("-quiet")[0] \
            if pod.startswith("stub-lr-") else ""
        return self._fs(sh, eng)

    def _fs(self, sh, eng):
        f = self.fault
        if sh.startswith("cat /sys/fs/cgroup/memory.current"):
            mi = 128 + (self.m // 12 if f == "memory_leak" else 0)
            return str(mi * 1024 * 1024)
        if "ls /proc" in sh and "grep -c" in sh:
            return str(30 + (self._completed() if f == "process_leak" else 0))
        if "ls -1d /workspace/*/" in sh:
            return str(1 + min(self._completed(), 23))
        if "/proc/[0-9]*/fd/" in sh:
            return "40"
        if sh.startswith("node -e"):
            if "state.sqlite'" in sh:
                return base64.b64encode(self._db_blob()).decode()
            return ""
        if "du -sb /workspace/.roots" in sh:
            mb = 10 + (self.m // 5 if f == "repo_growth" else 0)
            return str(mb * 1024 * 1024)
        if "du -sb /workspace/.logs" in sh:
            return str(1000 * 5)
        if "git -C %s rev-parse HEAD" % lr.WORK in sh or "git --git-dir" in sh:
            return "%040x" % (self.m // 5)
        if "ls -1 %s" % lr.JOB_LOGS in sh:
            return self._logs(eng)
        if "invocations.jsonl" in sh:
            return self._invocations(eng)
        if "ls -s %s/allday.txt" % lr.WORK in sh:
            if f == "job_log_lost" and self.m >= 1200:
                return ""
            return str(self.m // 60 + 1)
        m = re.search(r"commit -qm t(\d+)", sh)
        if m:
            self.m = max(self.m, int(m.group(1)))
        return ""

    def get(self, kind, name, ns):
        rc = 1 if self.fault == "restart" and self.m >= 600 else 0
        return {"status": {"containerStatuses": [{"restartCount": rc}]}}

    def _is_lost(self, o):
        return self.fault == "run_lost" and o["metadata"]["name"].split("-")[2] == "900"

    def list(self, kind, ns):
        while self._done_i < len(self._pending) \
                and self._pending[self._done_i][0] <= self.m:
            _due, o = self._pending[self._done_i]
            if not self._is_lost(o):
                o["status"]["phase"] = "Completed"
            self._done_i += 1
        return list(self.job_objs)

    def list_labeled(self, kind, ns, key, value):
        eng = value.split("schedule-")[-1]
        return [{"metadata": {"name": "lr-sched-%d-%s" % (t, eng)},
                 "status": {"phase": "Completed"}}
                for t in self.sched.get(eng, [])]

    def apply(self, obj, server_side=False):
        return None

    def create_project(self, name, ns, spec):
        return None

    def create_agent(self, name, ns, spec, wait_ready=True):
        return None

    def wait_agent_ready(self, name, ns, timeout=240):
        return None

    def create_job(self, name, ns, spec, scenario, engine, prompt,
                   timeout_s=180.0, max_runtime=None, wait_terminal=True):
        m = None
        if name.startswith("lr-short-"):
            m = int(name.split("-")[2])
            self.m = max(self.m, m)
            if m % 5 == 0:
                slots = self.sched.setdefault(engine, [])
                skip = self.fault == "schedule_miss" and m in (600, 605)
                if not skip and m not in slots:
                    slots.append(m)
                if self.fault == "schedule_double" and m == 600:
                    slots.append(m)
        if name.startswith("lr-allday-") and name not in self.joblog:
            self.joblog[name] = ["scenario:j1_turnwrite first turn sets %s" % lr.RECALL_MARK]
        o = {"metadata": {"name": name}, "status": {"phase": "Running"}, "_c": m}
        self.job_objs.append(o)
        if m is not None:
            self._pending.append((m + 1, o))
        return name

    def _completed(self):
        n = 0
        for o in self.job_objs:
            m = o.get("_c")
            if m is None or self._is_lost(o):
                continue
            if self.m > m or self.m >= lr.DAY:
                n += 1
        return n

    def _logs(self, eng):
        if self.fault == "newest_first_trim":
            # keeps the OLDEST logs: the newest survivor-chaser goes first
            cur = set(range(0, min(999, self.m + 1)))
            if self.m >= 1000:
                cur.add(self.m)
        else:
            cur = set(range(max(0, self.m - 999), self.m + 1))
        out = ["lr-short-%d-%s.log" % (t, eng) for t in sorted(cur)]
        out.append("lr-allday-%s.log" % eng)
        return "\n".join(out)

    def _invocations(self, eng):
        out = []
        for o in self.job_objs:
            name = o["metadata"]["name"]
            if not (name.startswith("lr-short-") and name.endswith("-" + eng)):
                continue
            if not (self.m > o["_c"] or self.m >= lr.DAY):
                continue
            out.append(json.dumps({"argv": ["mock", "--dir", "/work/" + name]}))
            if self.fault == "run_double" and name.split("-")[2] == "300":
                out.append(json.dumps({"argv": ["mock", "--dir", "/work/" + name]}))
        return "\n".join(out)

    def _db_blob(self):
        # a real state database, so r_db_rows runs a genuine sqlite3 count
        rows = 10 + min(self._completed(), 1000)
        con = sqlite3.connect(":memory:")
        con.execute("create table runs (id integer primary key)")
        con.executemany("insert into runs (id) values (?)",
                        [(i,) for i in range(rows)])
        b = con.serialize()
        con.close()
        return b

    # -- the REST side (the driver's _restcall dispatch hook) ---------------
    def dispatch(self, method, path, body):
        if path.endswith("/info"):
            return 200, {"version": _STUB_BUILD}
        m = re.match(r".*/agentsessions/([^/]+)$", path)
        if m and method == "GET":
            return 200, {"id": "conv-" + m.group(1)}
        if method == "POST" and path.endswith("/agentsessions"):
            name = (body or {}).get("name")
            self.sessions.setdefault(name, [])
            return 201, {"name": name}
        m = re.match(r".*/agentsessions/([^/]+)/message$", path)
        if m and method == "POST":
            name = m.group(1)
            self.turns[name] = self.turns.get(name, 0) + 1
            text = (body or {}).get("text", "")
            if self.fault == "viewer_lost" and self.m >= lr.DAY:
                pass  # the last reply is never delivered
            elif self.fault == "slow_session":
                self.held[name] = (text, min(self.turns[name], 20) + 1)
            else:
                self.sessions[name].append("reply to %s: turn done" % text)
            return 202, {}
        m = re.match(r".*/agentsessions/([^/]+)/log\?tail=\d+$", path)
        if m and method == "GET":
            name = m.group(1)
            held = self.held.get(name)
            if held:
                text, polls = held
                if polls >= 2:
                    self.held[name] = (text, polls - 1)
                else:
                    del self.held[name]
                    self.sessions[name].append("reply to %s: turn done" % text)
            if self.fault == "viewer_dup" and self.m == 720:
                lines = self.sessions[name]
                if lines:
                    lines.append(lines[0])
                return 200, "\n".join(self.sessions[name])
            return 200, "\n".join(self.sessions[name])
        m = re.match(r".*/jobs/([^/]+)/compact$", path)
        if m and method == "POST":
            name = m.group(1)
            self.compactions[name] = self.compactions.get(name, 0) + 1
            if self.fault == "forgotten_first_task" and self.compactions[name] >= 3:
                self.joblog[name] = [l for l in self.joblog[name]
                                     if lr.RECALL_MARK not in l]
            self.joblog.setdefault(name, []).append(
                "compaction %d" % self.compactions[name])
            return 200, {}
        m = re.match(r".*/jobs/([^/]+)/job-log$", path)
        if m and method == "GET":
            return 200, "\n".join(self.joblog.get(m.group(1), []))
        m = re.match(r".*/jobs/([^/]+)$", path)
        if m and method == "GET":
            return 200, {"metadata": {"name": m.group(1)},
                         "status": {"phase": "Running"}}
        return 404, {}


class _VClock:
    def __init__(self, t=1000.0):
        self.t = t

    def now(self):
        return self.t

    def sleep(self, dt):
        self.t += dt


class _FakeRest:
    def get_json(self, path):
        if path == "/api/v1/info":
            return 200, {"version": _STUB_BUILD}
        return 404, {}


class _FakeEnv:
    mode = "real"

    def __init__(self, ns):
        self.namespace = ns
        self.rest = _FakeRest()
        self.acts = []

    def create_job(self, case_id, engine, scenario, prompt, agent="mock-agent",
                   description="", spec=None, max_runtime=None, spec_override=None,
                   wait_terminal=True):
        self.acts.append((case_id, engine, scenario, prompt))
        return "sys-%s" % case_id


class _CaseFail(AssertionError):
    pass


class _FakeCtx:
    def __init__(self, env):
        self.env = env
        self.last_prove = None

    def assert_true(self, label, cond, detail=""):
        if not cond:
            raise _CaseFail("%s: %s" % (label, detail))

    def prove(self, kind, point, seen, wanted, label=""):
        self.assert_true("prove:%s:%s" % (kind, point), seen == wanted,
                         "seen %r wanted %r" % (seen, wanted))
        self.last_prove = seen


class DayAcceptance(unittest.TestCase):
    """A full simulated day through the REAL sampler loop, judged by the REAL
    eleven scenarios: the healthy day passes all eleven on all three engines,
    and every faulty product fails exactly its own scenario and no other."""

    LINES = list(ROWS_LR._TABLE)

    FAULTS = [
        ("restart", 0), ("memory_leak", 0),
        ("process_leak", 1),
        ("job_log_lost", 2),
        ("slow_session", 3),
        ("forgotten_first_task", 4),
        ("renewal_failure", 5),
        ("schedule_miss", 6), ("schedule_double", 6),
        ("viewer_dup", 7), ("viewer_lost", 7),
        ("repo_growth", 8),
        ("newest_first_trim", 9),
        ("run_lost", 10), ("run_double", 10),
    ]

    def setUp(self):
        self._old = os.environ.get("KUBEADP_LONGRUN_DIR")
        self._dir = tempfile.mkdtemp(prefix="lr-day-")
        os.environ["KUBEADP_LONGRUN_DIR"] = self._dir

    def tearDown(self):
        if self._old is None:
            os.environ.pop("KUBEADP_LONGRUN_DIR", None)
        else:
            os.environ["KUBEADP_LONGRUN_DIR"] = self._old
        shutil.rmtree(self._dir, ignore_errors=True)

    def _run_day(self, fault="", engines=lr.ENGINES, ns="lr-day"):
        stub = StubProduct(fault)
        clk = _VClock()
        old_now, old_sleep = lr._now, lr._sleep
        try:
            lr._now, lr._sleep = clk.now, clk.sleep
            lr._sampler(ns, engines, lr.DAY, 0.0, cluster=stub, rest=stub)
        finally:
            lr._now, lr._sleep = old_now, old_sleep
        return lr.samples_path(ns)

    def _judge(self, ns, eng):
        env = _FakeEnv(ns)
        ctx = _FakeCtx(env)
        world = c.World(ctx=ctx, settings={"engine": eng}, names={})
        fails = []
        for line in self.LINES:
            try:
                c.SCENARIOS["long run: " + line](world)
            except _CaseFail as e:
                fails.append((line, str(e)))
        return fails, ctx.last_prove, env.acts

    def test_healthy_day_passes_all_eleven_on_all_engines(self):
        path = self._run_day(ns="lr-healthy")
        self.assertTrue(path.exists(), "the sampler wrote no samples file")
        for eng in lr.ENGINES:
            fails, verdict, acts = self._judge("lr-healthy", eng)
            self.assertEqual(fails, [], "healthy %s: %r" % (eng, fails))
            self.assertEqual(verdict, ROWS_LR._TRIAL,
                             "a scaled day must say it is a trial")
            self.assertTrue(acts, "the counted act (the day's driver) ran")

    def test_each_fault_fails_exactly_its_scenario(self):
        for fault, i in self.FAULTS:
            ns = "lr-fault-%s" % fault
            self._run_day(fault=fault, engines=("opencode",), ns=ns)
            fails, _v, _a = self._judge(ns, "opencode")
            self.assertEqual([l for l, _d in fails], [self.LINES[i]],
                             "%s: wanted only %r to fail; got %r"
                             % (fault, self.LINES[i], fails))

    def test_every_signal_is_written_and_judged(self):
        path = self._run_day(ns="lr-coverage")
        rows = [json.loads(l) for l in path.read_text().splitlines() if l.strip()]
        written = {r["signal"] for r in rows if r["signal"] != "start"}
        judged = {s for pairs in ROWS_LR._TABLE.values() for s, *_ in pairs}
        self.assertEqual(written, set(lr.READINGS),
                         "every signal the driver writes is in _TABLE")
        self.assertEqual(judged, set(lr.READINGS),
                         "every reading is judged (none left as information)")


if __name__ == "__main__":
    unittest.main()
