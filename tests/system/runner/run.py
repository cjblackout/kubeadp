#!/usr/bin/env python3
"""kubeadp system-test runner (phase 1).

Usage:
  python3 tests/system/runner/run.py                 # real cluster mode
  python3 tests/system/runner/run.py --fake          # offline, real mock engines
  python3 tests/system/runner/run.py --self-proof    # fault-injecting stub; every case MUST fail
  python3 tests/system/runner/run.py --only J1-05    # subset (substring match on case id)
  python3 tests/system/runner/run.py --runtime gvisor  # real cluster: only the gvisor pass
  python3 tests/system/runner/run.py --runtime both  # real cluster: the default-runtime pass,
                                                     # then the gvisor pass (needs the RuntimeClass)
  python3 tests/system/runner/run.py --lanes         # real cluster: one lane per engine in
                                                     # parallel, whole-cluster cases alone after

Modes:
  real       kubectl + KUBEADP_API_BASE REST. Precondition errors are case errors.
  --fake     in-memory product (fake_product.py) driving the real mock engine binaries.
  --self-proof  stub target (stub.py) that answers empty; the run FAILS if any case
             passes, proving each case detects a broken product.

Exit codes: 0 all pass (self-proof: all fail), 1 failures, 2 usage/env error.
"""

from __future__ import annotations

import argparse
import dataclasses
import importlib.util
import json
import os
import re
import socket
import subprocess
import sys
import threading
import time
from concurrent.futures import ThreadPoolExecutor
from typing import Any, Dict, List, Optional

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__)))))
sys.path.insert(0, HERE)
sys.path.insert(0, os.path.join(ROOT, "tests", "system"))
sys.path.insert(0, os.path.join(ROOT, "tests", "system", "mocks"))

import framework  # noqa: E402
from framework import CaseResult, discover_cases, run_case  # noqa: E402
from record import merge as merge_surfaces  # noqa: E402
from rest import RestClient, make_real_rest  # noqa: E402
from truth import Cluster, ClusterError, DEFAULT_MODEL, DEFAULT_PROJECT, PodFS, RUNTIME_CLASS_NAME, real_agent_name  # noqa: E402

JOURNEYS_DIR = os.path.join(HERE, "..", "journeys")
MOCKS_DIR = os.path.join(HERE, "..", "mocks")

_JOB_SEQ = 0  # per-process job-name suffix (keeps same-second jobs distinct)

# Mock-engine Agents provisioned so far, ACROSS cases (one shared Agent per
# logical agent and engine): cases share the agents so that at most three
# agent pods (one per engine for the shared 'mock-agent') run at a time.
# provision_agent is idempotent, so a fresh process re-applies the same
# objects instead of recreating pods.
_PROVISIONED: set = set()


class Environment:
    """What a case sees: cluster truth, REST, pod exec truth, job factory."""

    def __init__(self, mode: str, namespace: str, cluster: Any, rest: Any, workdir_root: str) -> None:
        self.mode = mode
        self.namespace = namespace
        self.cluster = cluster
        self.rest = rest
        self.workdir_root = workdir_root
        self.mocks_dir = MOCKS_DIR
        self.jobs: List[str] = []

    def pod_fs(self, job: Dict[str, Any]) -> PodFS:
        name = job["metadata"]["name"]
        if self.mode == "stub":
            from stub import StubPodFS

            return StubPodFS()
        if self.mode == "fake":
            from fake_product import FakePodFS

            return FakePodFS(self.cluster.worktrees[name])
        # The worktree lives in the server pod of the Agent.
        from truth import job_spec_agent

        agent = job_spec_agent(job)
        if not agent:
            raise ClusterError("job %s has no spec.agentRef; cannot resolve its server pod" % name)
        status = job.get("status") or {}
        worktree = status.get("worker", {}).get("worktree", "")
        if not worktree:
            # Fallback: <workspaceDir>/<project>/jobs/<jobId>. A create_job that
            # returned before the run started has empty status.jobId/worker.worktree
            # (the worker only assigns them once it starts), so wait for the live
            # job to expose an id before building the path -- otherwise the path
            # ends in a trailing slash ('.../jobs//notes/...') and misses the file.
            deadline = time.monotonic() + 60.0
            while time.monotonic() < deadline:
                live = self.cluster.get("job", name, self.namespace) or {}
                lst = live.get("status") or {}
                worktree = lst.get("worker", {}).get("worktree", "")
                jobid = lst.get("jobId", "")
                if worktree or jobid:
                    job = live
                    status = lst
                    break
                time.sleep(2.0)
            if not worktree:
                agent_cr = self.cluster.get("agent", agent, self.namespace) or {}
                ws = (agent_cr.get("spec") or {}).get("workspaceDir") or "/workspace"
                project = (job.get("spec") or {}).get("project") or DEFAULT_PROJECT
                worktree = "%s/%s/jobs/%s" % (ws, project, status.get("jobId") or "")
        pod, container = self.cluster.agent_server_pod(agent, self.namespace)
        return PodFS(self.cluster, pod, self.namespace, worktree,
                     workspace_root=self._agent_workspace_root(agent),
                     container=container)

    def agent_binaries(self, agent: str, namespace: str, engine: str, names: List[str]) -> List[str]:
        """Which of `names` the Agent's image carries on its PATH."""
        if self.mode == "stub":
            return []
        self.cluster.create_agent(agent, namespace, {"engine": engine})
        if self.mode == "fake":
            return [n for n in names if n == "kubeadp-cli"]
        pod, container = self.cluster.agent_server_pod(agent, namespace)
        script = "for n in %s; do command -v $n >/dev/null && echo $n; done; :" % " ".join(names)
        return self.cluster.exec_in_pod(pod, namespace, ["sh", "-c", script], container=container).split()

    def _agent_workspace_root(self, agent: str) -> str:
        agent_cr = self.cluster.get("agent", agent, self.namespace) or {}
        return (agent_cr.get("spec") or {}).get("workspaceDir") or "/workspace"

    def create_job(self, case_id: str, engine: str, scenario: str, prompt: str,
                   agent: Optional[str] = "mock-agent", description: str = "",
                   spec: Optional[Dict[str, Any]] = None,
                   max_runtime: Optional[float] = None,
                   spec_override: Optional[Dict[str, Any]] = None,
                   wait_terminal: bool = True) -> Dict[str, Any]:
        # A monotonically-increasing suffix keeps job names unique even when a
        # case creates several jobs in the same second (a collision would make
        # them overwrite one another in the cluster object store and mask the
        # capacity admission the queueing cases rely on).
        global _JOB_SEQ
        _JOB_SEQ += 1
        name = "sys-%s-%s-%d-%d" % (re.sub(r"[^a-z0-9]", "", case_id.lower()), engine,
                                    int(time.time()) % 100000, _JOB_SEQ)
        # Real mode is self-contained: the mock-engine Agents are not
        # pre-installed. Provision the Agent for this (agent, engine) once, and
        # point the Job at the real, per-engine Agent name.
        # An Agent the case created itself (with its own limits, quota,
        # projects, ...) is used under its literal name.
        if self.mode == "real" and agent is not None \
                and agent not in self.cluster.created_agents(self.namespace):
            logical, agent = agent, real_agent_name(agent, engine)
            # Per runtime as well: the gvisor pass must re-apply the shared
            # agents with the RuntimeClass set (provision_agent is
            # idempotent; the rollout restarts the server pods).
            key = (agent, engine, getattr(self.cluster, "runtime", "default"))
            if key not in _PROVISIONED:
                # provision_agent derives the real name itself: pass the
                # logical one so Job and Agent agree
                self.cluster.provision_agent(self.namespace, logical, engine, self.mocks_dir)
                _PROVISIONED.add(key)
        if spec_override is not None:
            # A case supplies the whole spec verbatim (e.g. an incomplete Job
            # CR with no agentRef to exercise admission rejection).
            s = dict(spec_override)
        else:
            s = {
                # spec.agentRef is an OBJECT {name} per the Job CRD (a bare
                # string is rejected: "spec.agentRef in body must be of type object")
                "agentRef": {"name": agent},
                "description": description or ("scenario:%s" % scenario),
                "model": DEFAULT_MODEL,
            }
            if spec:
                s.update(spec)
            if "project" not in s:
                # a Job runs in a Project of its Agent; the first one unless the
                # case names another
                agent_cr = self.cluster.get("agent", agent or "", self.namespace) or {}
                attached = (agent_cr.get("spec") or {}).get("projects") or []
                s["project"] = attached[0]["name"] if attached else DEFAULT_PROJECT
        job = self.cluster.create_job(name, self.namespace, s, scenario, engine, prompt,
                                       max_runtime=max_runtime, wait_terminal=wait_terminal)
        self.jobs.append(name)
        return job


def make_env(args: argparse.Namespace) -> Environment:
    namespace = args.namespace
    if args.self_proof:
        from stub import make_stub_env

        cluster, rest, _podfs = make_stub_env(args.workdir)
        return Environment("stub", namespace, cluster, rest, args.workdir)
    if args.fake:
        import scenarios  # noqa: F401  (mocks dir on path)
        from fake_product import FakeCluster, FakeREST

        cluster = FakeCluster(args.workdir)
        rest = FakeREST(cluster, namespace)
        return Environment("fake", namespace, cluster, rest, args.workdir)
    cluster = Cluster()
    rest = make_real_rest()
    return Environment("real", namespace, cluster, rest, args.workdir)


def load_journeys() -> List[Any]:
    mods = []
    for fn in sorted(os.listdir(JOURNEYS_DIR)):
        if not fn.endswith(".py") or fn.startswith("_") or fn.startswith("test"):
            continue
        path = os.path.join(JOURNEYS_DIR, fn)
        spec = importlib.util.spec_from_file_location("journey_" + fn[:-3], path)
        mod = importlib.util.module_from_spec(spec)
        sys.modules[spec.name] = mod
        spec.loader.exec_module(mod)
        mods.append(mod)
    return mods


def _write_surface(report_dir: str, r: "CaseResult") -> None:
    """Write one case's surfaces record at once and atomically (a temp file
    renamed over the old one), merging with the record of an earlier run of
    the same case and engine. The record of a case that passes is written
    the moment it passes: a run that is stopped must not lose it."""
    if r.status != "pass" and r.parts:
        # A sweep with a failed part: only what its passed parts proved.
        r = dataclasses.replace(r, status="pass", surfaces=dict(r.surfaces, covered=r.parts, applied={}))
    if r.status != "pass" or not r.surfaces:
        return
    surfaces_dir = os.path.join(report_dir, "surfaces")
    os.makedirs(surfaces_dir, exist_ok=True)
    # r.surfaces already carries mode/case/engine/covered/applied.
    payload = dict(r.surfaces)
    payload.setdefault("case", r.case_id)
    payload.setdefault("engine", r.engine)
    payload.setdefault("runtime", r.runtime or "default")
    # The gvisor pass writes its own record file, so the default-runtime
    # records stay comparable with earlier runs of the suite.
    suffix = "" if (r.runtime or "default") == "default" else ".%s" % r.runtime
    path = os.path.join(surfaces_dir, "%s.%s%s.json" % (r.case_id, r.engine, suffix))
    if os.path.exists(path):
        # Accumulate: a later run must not erase what an earlier passing
        # run of the same case proved (the pair plan draws from these
        # records). Only the covered buckets are unioned; the newest run
        # decides mode and the applied-only view.
        try:
            with open(path, "r") as f:
                old = json.load(f)
            payload["covered"] = merge_surfaces([old, payload])
        except (OSError, ValueError):
            pass
    tmp = "%s.tmp-%d" % (path, os.getpid())
    with open(tmp, "w") as f:
        json.dump(payload, f, indent=1, sort_keys=True)
    os.replace(tmp, path)
    unmatched = (r.surfaces.get("covered") or {}).get("unmatched")
    if unmatched:
        print("warning: %s %s recorded unmatched surfaces: %s"
              % (r.case_id, r.engine, ", ".join(unmatched[:5])), flush=True)


def write_surfaces(report_dir: str, results: List[CaseResult]) -> str:
    """Write one surfaces record per passing case run into
    <report-dir>/surfaces/. These are the raw input of
    tests/system/coverage.py: which surfaces a case actually exercised while
    passing. The records are written per case as the run proceeds (see
    _write_surface); this pass re-merges them at the end. Returns the
    surfaces directory."""
    for r in results:
        _write_surface(report_dir, r)
    return os.path.join(report_dir, "surfaces")


def _rewrite_reports(json_path: str, junit_path: str, results: List[CaseResult],
                     mode: str) -> None:
    """Rewrite the run's reports at once and atomically (each to a temp file
    in the same directory, renamed over the old one): a run that is stopped
    leaves the report of everything that ran, never a torn file."""
    for path, writer in ((json_path, framework.write_json_report),
                         (junit_path, framework.write_junit_report)):
        tmp = "%s.tmp-%d" % (path, os.getpid())
        writer(tmp, results, mode)
        os.replace(tmp, path)


def parse_args(argv: List[str]) -> argparse.Namespace:
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--only", action="append", default=[], help="case id or substring; repeatable")
    p.add_argument("--self-proof", action="store_true", help="run against the fault-injecting stub; any passing case fails the run")
    p.add_argument("--fake", action="store_true", help="in-memory product with real mock engine binaries")
    p.add_argument("--namespace", default="kubeadp-system-test",
                   help="dedicated namespace; a real run creates and deletes it and refuses one it did not create")
    p.add_argument("--keep", action="store_true", help="real run: keep the namespace for inspection")
    p.add_argument("--workdir", default=os.path.join("/tmp", "kubeadp-system-%d" % os.getpid()))
    p.add_argument("--no-plan", action="store_true",
                   help="skip the pair-plan draw even when records exist")
    p.add_argument("--report-dir", default=os.path.join(HERE, "..", "reports"))
    p.add_argument("--engines", default=",".join(framework.ENGINES))
    p.add_argument("--runtime", default="default", choices=("default", "gvisor", "both"),
                   help="real mode only: which pod runtime(s) the run exercises. "
                        "'gvisor' runs only the gvisor pass; 'both' runs the default-runtime "
                        "pass first and then the gvisor pass (every runner-created Agent gets "
                        "the RuntimeClass; in 'both', cases that start no pod run once). "
                        "Refuses to run the gvisor pass if the RuntimeClass is not installed")
    p.add_argument("--lanes", action="store_true",
                   help="real mode only: run one lane per engine in parallel, then the "
                        "cases that change the whole cluster (shared=True) alone; a case "
                        "already passed in the report dir is not run again")
    args = p.parse_args(argv)
    args.engine_list = [e for e in args.engines.split(",") if e]
    unknown = [e for e in args.engine_list if e not in framework.ENGINES]
    if unknown or not args.engine_list:
        p.error(
            "unknown engine(s) %s; valid engines: %s"
            % (", ".join(unknown) or "<empty>", ", ".join(framework.ENGINES))
        )
    if args.lanes and (args.fake or args.self_proof):
        p.error("--lanes needs a real cluster (not with --fake/--self-proof)")
    return args


def skip_waiting() -> None:
    """Waiting takes no time from here on: a sleep only moves the clock.

    The stub never changes its answers, so a wait there always runs to its
    limit, and hundreds of cases with limits of minutes add up to hours."""
    real_monotonic, real_time, skipped = time.monotonic, time.time, [0.0]

    def sleep(seconds: float) -> None:
        skipped[0] += max(0.0, seconds)

    time.sleep = sleep
    time.monotonic = lambda: real_monotonic() + skipped[0]
    time.time = lambda: real_time() + skipped[0]


def main(argv: Optional[List[str]] = None) -> int:
    args = parse_args(argv if argv is not None else sys.argv[1:])
    os.makedirs(args.workdir, exist_ok=True)
    os.makedirs(args.report_dir, exist_ok=True)

    # The world plan: the still-open pairs and triples of settings of the
    # LAST run's coverage records, drawn into run settings for the sweep
    # journey (J19 walks one world per plan entry through its life).
    # Deterministic for one seed. On a fresh checkout (no records yet) the
    # plan draws from the FULL sweep universe, so the documented procedure
    # -- run the offline suite twice -- makes the figure reproducible.
    from plan import draw_worlds as draw_plan_worlds
    from plan import plan_stats as plan_world_stats
    from plan import targeted_worlds as targeted_plan_worlds
    from plan import refused_triples as refused_plan_triples
    record_dir = os.path.join(ROOT, "tests", "system", "reports", "surfaces")
    plan_worlds: list = []
    seed = int(os.environ.get("KUBEADP_PLAN_SEED", "42"))
    if not args.no_plan:
        plan_worlds = draw_plan_worlds(seed, [record_dir], max_worlds=96)
        plan_worlds = plan_worlds + targeted_plan_worlds(plan_worlds, [record_dir])
        refused = refused_plan_triples(plan_worlds, [record_dir])
        total_open, carried = plan_world_stats(plan_worlds, [record_dir])
        with open(os.path.join(args.report_dir, "plan.json"), "w") as fh:
            json.dump({"seed": seed, "worlds": plan_worlds,
                       "refused_triples": refused}, fh, indent=1)
        print("world plan: %d world(s), seed %d, carrying %d of %d open "
              "pair+triple points" % (len(plan_worlds), seed, carried,
                                      total_open))
    # The sweep applies plan worlds to objects. The runtime is not an object
    # field here: the pass itself carries it (the harness injects it into
    # every Agent it applies), so it is stripped from the worlds.
    plan_worlds = [{k: v for k, v in world.items() if k != "runtime"}
                   for world in plan_worlds]
    # The sweep journeys build one case per drawn world at import; the plan
    # is published to them here, so they read it instead of redrawing it.
    # With --no-plan the plan is empty and they run their baseline world.
    os.environ["KUBEADP_PLAN_JSON"] = json.dumps(plan_worlds)
    os.environ["KUBEADP_PLAN_SEED"] = str(seed)

    journey_modules = load_journeys()
    all_cases = discover_cases(journey_modules)
    if args.only:
        selected = [c for c in all_cases if any(f in c.case_id for f in args.only)]
    else:
        selected = all_cases
    selected_ids = {c.case_id for c in selected}
    if not selected:
        # A run that proves nothing has to say so and fail: an --only value
        # that matches nothing used to end with exit 0 and "cases=0".
        if args.only:
            print("refusing to run: --only %s matches no case"
                  % ", ".join(args.only))
        else:
            print("refusing to run: no case is available")
        return 2

    results: List[CaseResult] = []
    if args.self_proof:
        skip_waiting()
    mode = "self-proof" if args.self_proof else ("fake" if args.fake else "real")
    if args.lanes:
        return run_lanes(args)
    # Which pod runtime(s) this run exercises. Only a real run can change the
    # runtime its pods get: the offline modes always run the default runtime.
    # "both" runs the default-runtime pass first and then the gvisor pass;
    # "gvisor" runs the gvisor pass alone.
    runtimes = ["default"]
    if mode == "real" and args.runtime == "both":
        runtimes = ["default", "gvisor"]
    elif mode == "real" and args.runtime == "gvisor":
        runtimes = ["gvisor"]
    elif args.runtime != "default":
        print("note: --runtime only affects real runs; this run uses the default runtime")
    # runtime -> {(case_id, engine)} that the default pass showed start no pod
    no_pod: Dict[str, set] = {}
    if mode == "real":
        # Refuse a namespace that is not ours before any case touches it.
        try:
            run_cluster = Cluster()
            run_cluster.claim_namespace(args.namespace)
            # A previous run that was killed mid-case left its objects
            # behind: sweep the owned namespace so this start is clean.
            run_cluster.cleanup_run_leftovers(args.namespace)
        except ClusterError as e:
            print("refusing to run: %s" % e)
            return 2
        if "gvisor" in runtimes and run_cluster.runtime_class(RUNTIME_CLASS_NAME) is None:
            # Never a silent pass: without the RuntimeClass the pods would
            # run on the default runtime and the gvisor results would lie.
            print("refusing to run: RuntimeClass %r is not installed on this cluster; "
                  "the gvisor pass cannot prove anything" % RUNTIME_CLASS_NAME)
            return 2
    # The reports are rewritten as the run goes (atomically): a run cut off
    # by a time limit leaves the report of everything that ran.
    stamp = time.strftime("%Y%m%d-%H%M%S")
    json_path = os.path.join(args.report_dir, "system-%s-%s.json" % (mode, stamp))
    junit_path = os.path.join(args.report_dir, "system-%s-%s.junit.xml" % (mode, stamp))
    for runtime in runtimes:
        pass_results: List[CaseResult] = []
        for case in selected:
            for engine in [e for e in case.engines if e in args.engine_list]:
                if runtime != "default" and (case.case_id, engine) in no_pod.get(runtime, ()):
                    # The default pass showed this case starts no pod, so the
                    # runtime cannot affect it: it runs once, on the default.
                    continue
                env = make_env(args)
                env.plan = plan_worlds
                if mode == "real":
                    env.cluster.engine = engine
                    env.cluster.runtime = runtime
                result = run_case(case, engine, env)
                if args.self_proof and result.status == "pass":
                    result.status = "fail"
                    result.failures = ["self-proof violation: case PASSED against the fault-injecting stub"]
                pass_results.append(result)
                results.append(result)
                # A passed case is recorded the moment it passes.
                _write_surface(args.report_dir, result)
                if mode == "real":
                    # A real run is long: report each case as it ends, so a run
                    # cut off by a time limit still shows how far it got.
                    print("case %s %s: %s %ds %s" % (result.case_name, result.engine, result.status,
                          result.duration, "; ".join(result.failures[:2])[:300]), flush=True)
                    _rewrite_reports(json_path, junit_path, results, mode)
                if mode == "real" and (result.status == "pass" or not args.keep):
                    # Finished Jobs keep their pods, which count against a pod
                    # quota; a case's own Agents (server Deployments) and Projects
                    # too. With --keep those of failed cases stay for inspection.
                    for name in env.jobs:
                        env.cluster.delete_job(name, env.namespace)
                    for name in env.cluster.created_agents(env.namespace):
                        env.cluster.delete_agent(name, env.namespace)
                    for name in env.cluster.created_projects(env.namespace):
                        env.cluster.delete_project(name, env.namespace)
                    # Sessions and CronJobs are created via REST under fixed names
                    # the runner cannot track per case; sweep them so the next
                    # engine/case does not hit a 409 on the leftover.
                    if hasattr(env.cluster, "cleanup_case_leftovers"):
                        env.cluster.cleanup_case_leftovers(env.namespace)
        if mode == "real" and runtime == "default":
            no_pod["gvisor"] = {(r.case_id, r.engine) for r in pass_results
                                if not r.pods_started}
            if no_pod["gvisor"]:
                print("gvisor pass: %d case run(s) start no pod and run only once"
                      % len(no_pod["gvisor"]), flush=True)

    _rewrite_reports(json_path, junit_path, results, mode)
    surfaces_dir = write_surfaces(args.report_dir, results)

    summary = framework.summarize(results)
    print("mode=%s cases=%d pass=%d fail=%d error=%d" % (mode, summary["total"], summary["pass"], summary["fail"], summary["error"]))
    per_engine = {e: sum(1 for r in results if r.engine == e) for e in args.engine_list}
    print("per-engine: " + " ".join("%s=%d" % (e, per_engine[e]) for e in args.engine_list))
    # Engine parity, per runtime: every engine ran exactly the cases that
    # declare it (a case may restrict its engines), minus the no-pod runs the
    # gvisor pass skips by rule.
    counts = {}
    for r in results:
        key = (r.engine, r.runtime or "default")
        counts[key] = counts.get(key, 0) + 1
    engine_counts_ok = True
    for runtime in runtimes:
        expected = {e: sum(1 for c in all_cases
                           if e in c.engines and c.case_id in selected_ids
                           and (c.case_id, e) not in no_pod.get(runtime, ()))
                    for e in args.engine_list}
        actual = {e: counts.get((e, runtime), 0) for e in args.engine_list}
        if actual != expected or (not args.only
                                  and not all(c > 0 for c in expected.values())):
            engine_counts_ok = False
            print("ERROR: case counts for runtime %r must match the declared "
                  "engines: %s (expected %s)" % (runtime, actual, expected))
    for r in results:
        if r.status != "pass":
            print("  [%s] %s %s: %s" % (r.status.upper(), r.case_name, r.engine, "; ".join(r.failures[:3])))

    if args.self_proof:
        passed_parts = ["%s %s: %s" % (r.case_id, k, p) for r in results for k, v in r.parts.items() for p in v]
        for line in passed_parts:
            print("  [PART] proven against the stub: %s" % line)
        ok = (summary["fail"] == summary["total"] and summary["total"] > 0 and engine_counts_ok
              and not passed_parts)
        print("self-proof: %s (all %d case runs must FAIL against the stub)" % ("OK" if ok else "BROKEN", summary["total"]))
    else:
        ok = summary["fail"] == 0 and summary["error"] == 0 and engine_counts_ok
    print("reports: %s ; %s ; %s" % (json_path, junit_path, surfaces_dir))
    if mode == "real" and not args.keep:
        # Self-contained run: clean up the namespace the runner provisioned.
        try:
            Cluster().teardown(args.namespace)
        except Exception as e:  # noqa: BLE001
            print("teardown: %s: %s" % (type(e).__name__, e))
    return 0 if ok else 1


# ---------------------------------------------------------------------------
# --lanes: one lane per engine in parallel, whole-cluster cases alone after.
#
# A lane is a sequence of child `run.py` invocations (one per journey file)
# that share one port-forward to the server. A journey file is SHARED when
# any of its cases declares shared=True (rule R3-1): shared files run alone,
# after the parallel lanes, because they change the whole cluster. A case
# already passed in the report dir is not run again.
# ---------------------------------------------------------------------------
LANE_FILE_TIMEOUT = 5400  # seconds per journey file inside a lane


def _natver_sort(files: List[str]) -> List[str]:
    """Version sort of journey file names (j10 after j9), newest first."""
    def key(fn):
        return [int(t) if t.isdigit() else t for t in re.findall(r"\d+|\D+", fn)]
    return sorted(files, key=key, reverse=True)


def _free_port() -> int:
    s = socket.socket()
    s.bind(("127.0.0.1", 0))
    port = s.getsockname()[1]
    s.close()
    return port


def _passed_case_names(report_dir: str) -> set:
    """(case, engine) pairs that PASSED in a run report anywhere under the
    report dir. The case name carries the runtime suffix (J20-A/gvisor), so
    the caller checks the suffixes its own run will produce; the engine is
    part of the key, so a pass of another engine never hides this one."""
    names = set()
    for dirpath, _dirnames, filenames in os.walk(report_dir):
        for fn in filenames:
            if not (fn.startswith("system-") and fn.endswith(".json")):
                continue
            try:
                with open(os.path.join(dirpath, fn), "r") as f:
                    data = json.load(f)
            except (OSError, ValueError):
                continue
            for r in data.get("results", []):
                if isinstance(r, dict) and r.get("status") == "pass" \
                        and r.get("case") and r.get("engine"):
                    names.add((r["case"], r["engine"]))
    return names


def _wait_port(port: int, timeout: float = 90.0) -> bool:
    """Wait until something accepts on 127.0.0.1:<port> (the lane's
    port-forward): the first child run must not race the tunnel coming up."""
    t0 = time.time()
    while time.time() - t0 < timeout:
        s = socket.socket()
        s.settimeout(1)
        try:
            s.connect(("127.0.0.1", port))
            return True
        except OSError:
            time.sleep(0.5)
        finally:
            s.close()
    return False


class _PortForward:
    """A kubectl port-forward that restarts if it dies, for the life of a lane."""

    def __init__(self, service: str, port: int) -> None:
        self.service = service
        self.port = port
        self._stop = threading.Event()
        self._proc: Optional[subprocess.Popen] = None
        self._thread = threading.Thread(target=self._loop, daemon=True)
        self._thread.start()

    def _loop(self) -> None:
        while not self._stop.is_set():
            self._proc = subprocess.Popen(
                ["kubectl", "-n", "kubeadp-system", "port-forward",
                 "svc/%s" % self.service, "%d:2746" % self.port],
                stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
            # Give the tunnel a moment to come up after each (re)start.
            while not self._stop.is_set():
                if self._proc.poll() is not None:
                    break
                time.sleep(2)

    def stop(self) -> None:
        self._stop.set()
        self._thread.join(timeout=5)
        if self._proc is not None and self._proc.poll() is None:
            self._proc.kill()


def _ensure_lane_identity() -> tuple:
    """Serviceaccount + clusterrolebinding a lane needs to reach the server.
    Returns (created_sa, created_crb, token); the token is never printed."""
    def exists(cmd: List[str]) -> bool:
        return subprocess.run(cmd, stdout=subprocess.DEVNULL,
                              stderr=subprocess.DEVNULL).returncode == 0
    created_sa = not exists(["kubectl", "get", "serviceaccount", "journeys",
                             "-n", "kubeadp-system"])
    if created_sa:
        r = subprocess.run(["kubectl", "create", "serviceaccount", "journeys",
                            "-n", "kubeadp-system"],
                           stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        if r.returncode != 0:
            raise ClusterError("cannot create serviceaccount journeys: %s"
                               % r.stdout.decode("utf-8", "replace"))
    created_crb = not exists(["kubectl", "get", "clusterrolebinding", "journeys-admin"])
    if created_crb:
        manifest = ("apiVersion: rbac.authorization.k8s.io/v1\n"
                    "kind: ClusterRoleBinding\n"
                    "metadata: {name: journeys-admin}\n"
                    "roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, "
                    "name: cluster-admin}\n"
                    "subjects: [{apiGroup: rbac.authorization.k8s.io, kind: ServiceAccount, "
                    "name: journeys, namespace: kubeadp-system}]\n")
        r = subprocess.run(["kubectl", "apply", "-f", "-"], input=manifest.encode(),
                           stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        if r.returncode != 0:
            raise ClusterError("cannot create clusterrolebinding journeys-admin: %s"
                               % r.stdout.decode("utf-8", "replace"))
    token = os.environ.get("KUBEADP_API_TOKEN", "")
    if not token:
        r = subprocess.run(["kubectl", "create", "token", "journeys",
                            "-n", "kubeadp-system", "--duration=8h"],
                           stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
        if r.returncode != 0:
            raise ClusterError("cannot mint a lane token: %s"
                               % r.stdout.decode("utf-8", "replace"))
        token = r.stdout.decode().strip()
    return created_sa, created_crb, token


def _drop_lane_identity(created_sa: bool, created_crb: bool) -> None:
    if created_sa:
        subprocess.run(["kubectl", "delete", "serviceaccount", "journeys",
                        "-n", "kubeadp-system"],
                       stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    if created_crb:
        subprocess.run(["kubectl", "delete", "clusterrolebinding", "journeys-admin"],
                       stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)


def _run_lane(engine: str, files: List[str], args, report_dir: str,
              passed: set, token: str, tmp_root: str, namespace: str, log) -> int:
    """Run one engine's journey files, newest first. Returns the OR of the
    child exit codes (0 = every case ran and passed, or was already passed)."""
    if args.runtime == "both":
        suffixes = ["", "/gvisor"]
    elif args.runtime == "gvisor":
        suffixes = ["/gvisor"]
    else:
        suffixes = [""]
    service = os.environ.get("KUBEADP_SERVER_SERVICE", "kadp-kubeadp-server")
    pf = _PortForward(service, _free_port())
    rc_all = 0
    try:
        if not _wait_port(pf.port):
            log("port-forward to %s did not come up; the lane's cases will "
                "fail until the tunnel is alive" % service)
        for fn in files:
            with open(os.path.join(JOURNEYS_DIR, fn), "r") as f:
                case_ids = re.findall(r'case_id="([^"]+)"', f.read())
            to_run = [c for c in case_ids
                      if any((c + s, engine) not in passed for s in suffixes)]
            if not to_run:
                log("skip %s: every case already passed" % fn)
                continue
            log("run  %s (%d case(s)) in %s" % (fn, len(to_run), namespace))
            workdir = os.path.join(tmp_root, engine, fn[:-3])
            cmd = [sys.executable, os.path.join(HERE, "run.py"),
                   "--engines", engine, "--namespace", namespace,
                   "--report-dir", os.path.join(report_dir, "lane-%s" % engine),
                   "--workdir", workdir, "--runtime", args.runtime]
            for c in to_run:
                cmd += ["--only", c]
            if args.keep:
                cmd.append("--keep")
            env = dict(os.environ)
            env["KUBEADP_API_BASE"] = "http://127.0.0.1:%d" % pf.port
            env["KUBEADP_API_TOKEN"] = token
            t0 = time.time()
            try:
                proc = subprocess.run(cmd, env=env, stdout=subprocess.PIPE,
                                      stderr=subprocess.STDOUT,
                                      timeout=LANE_FILE_TIMEOUT)
                out = proc.stdout.decode("utf-8", "replace")
                rc = proc.returncode
            except subprocess.TimeoutExpired as e:
                out = (e.stdout or b"").decode("utf-8", "replace")
                rc = 124
                log("TIMEOUT %s after %ds\n%s"
                    % (fn, LANE_FILE_TIMEOUT, out[-4000:]))
                rc_all |= rc
                continue
            log("%s done in %ds (rc=%d)\n%s" % (fn, int(time.time() - t0), rc, out[-4000:]))
            rc_all |= rc
    finally:
        pf.stop()
    return rc_all


def run_lanes(args) -> int:
    """Orchestrate --lanes (real mode only). 0 iff every lane's cases passed
    or were already passed in the report dir."""
    os.makedirs(args.report_dir, exist_ok=True)
    tmp_root = os.path.join(args.workdir, "lanes")
    os.makedirs(tmp_root, exist_ok=True)

    file_cases: Dict[str, list] = {}
    for mod in load_journeys():
        fn = os.path.basename(getattr(mod, "__file__", ""))
        file_cases[fn] = list(getattr(mod, "CASES", []) or [])
    if args.only:
        for fn in file_cases:
            file_cases[fn] = [c for c in file_cases[fn]
                              if any(f in c.case_id for f in args.only)]
    parallel_files, alone_files = [], []
    for fn in _natver_sort([fn for fn, cs in file_cases.items() if cs]):
        if any(c.shared for c in file_cases[fn]):
            alone_files.append(fn)
        else:
            parallel_files.append(fn)
    print("lanes: parallel %d files, alone %d files"
          % (len(parallel_files), len(alone_files)))
    with open(os.path.join(args.report_dir, "plan.txt"), "w") as f:
        f.write("parallel %d files, alone %d files\n"
                % (len(parallel_files), len(alone_files)))

    try:
        created_sa, created_crb, token = _ensure_lane_identity()
    except ClusterError as e:
        print("refusing to run lanes: %s" % e)
        return 2
    failures: List[str] = []
    try:
        # Phase 1: one lane per engine, in parallel (each lane its own
        # namespace, so the lanes cannot trip over each other's objects).
        with ThreadPoolExecutor(max_workers=3) as pool:
            futures = {}
            for e in args.engine_list:
                logf = open(os.path.join(args.report_dir, "lane-%s.log" % e), "a")
                log = lambda msg, f=logf: (f.write(msg + "\n"), f.flush())
                futures[e] = (pool.submit(_run_lane, e, parallel_files, args,
                                          args.report_dir, _passed_case_names(args.report_dir),
                                          token, tmp_root,
                                          "kubeadp-lane-%s" % e, log), logf)
            for e, (fut, logf) in futures.items():
                rc = fut.result()
                logf.close()
                if rc:
                    failures.append("lane %s rc=%d" % (e, rc))
        # Phase 2: the whole-cluster cases, one engine at a time in the
        # default run namespace.
        for e in args.engine_list:
            if not alone_files:
                break
            logf = open(os.path.join(args.report_dir, "alone-%s.log" % e), "a")
            log = lambda msg, f=logf: (f.write(msg + "\n"), f.flush())
            rc = _run_lane(e, alone_files, args, args.report_dir,
                           _passed_case_names(args.report_dir), token, tmp_root,
                           args.namespace, log)
            logf.close()
            if rc:
                failures.append("alone %s rc=%d" % (e, rc))
    finally:
        _drop_lane_identity(created_sa, created_crb)
    if failures:
        print("lanes FAILED: " + "; ".join(failures))
        return 1
    print("lanes: every lane finished with its cases passed or already passed")
    return 0


if __name__ == "__main__":
    sys.exit(main())
