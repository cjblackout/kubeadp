#!/usr/bin/env python3
"""kubeadp system-test runner (phase 1).

Usage:
  python3 tests/system/runner/run.py                 # real cluster mode
  python3 tests/system/runner/run.py --fake          # offline, real mock engines
  python3 tests/system/runner/run.py --self-proof    # fault-injecting stub; every case MUST fail
  python3 tests/system/runner/run.py --only J1-05    # subset (substring match on case id)

Modes:
  real       kubectl + KUBEADP_API_BASE REST. Precondition errors are case errors.
  --fake     in-memory product (fake_product.py) driving the real mock engine binaries.
  --self-proof  stub target (stub.py) that answers empty; the run FAILS if any case
             passes, proving each case detects a broken product.

Exit codes: 0 all pass (self-proof: all fail), 1 failures, 2 usage/env error.
"""

from __future__ import annotations

import argparse
import importlib.util
import json
import os
import sys
import time
from typing import Any, Dict, List, Optional

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__)))))
sys.path.insert(0, HERE)
sys.path.insert(0, os.path.join(ROOT, "tests", "system"))
sys.path.insert(0, os.path.join(ROOT, "tests", "system", "mocks"))

import framework  # noqa: E402
from framework import CaseSpec, CaseResult, discover_cases, run_case  # noqa: E402
from rest import RestClient, make_real_rest  # noqa: E402
from truth import Cluster, ClusterError, DEFAULT_MODEL, DEFAULT_PROJECT, PodFS, real_agent_name  # noqa: E402

JOURNEYS_DIR = os.path.join(HERE, "..", "journeys")
MOCKS_DIR = os.path.join(HERE, "..", "mocks")
MATRIX_PATH = os.path.join(HERE, "..", "matrix.yaml")

_JOB_SEQ = 0  # per-process job-name suffix (keeps same-second jobs distinct)


class Environment:
    """What a case sees: cluster truth, REST, pod exec truth, job factory."""

    def __init__(self, mode: str, namespace: str, cluster: Any, rest: Any, workdir_root: str) -> None:
        self.mode = mode
        self.namespace = namespace
        self.cluster = cluster
        self.rest = rest
        self.workdir_root = workdir_root
        self.mocks_dir = MOCKS_DIR
        self._provisioned = set()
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
            # Fallback: <workspaceDir>/.agent-jobs/<project>/<jobId>
            agent_cr = self.cluster.get("agent", agent, self.namespace) or {}
            ws = (agent_cr.get("spec") or {}).get("workspaceDir") or "/workspace"
            project = (job.get("spec") or {}).get("project") or DEFAULT_PROJECT
            worktree = "%s/.agent-jobs/%s/%s" % (ws, project, status.get("jobId") or "")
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
        name = "sys-%s-%s-%d-%d" % (case_id.lower().replace("-", ""), engine,
                                    int(time.time()) % 100000, _JOB_SEQ)
        # Real mode is self-contained: the mock-engine Agents are not
        # pre-installed. Provision the Agent for this (agent, engine) once, and
        # point the Job at the real, per-engine Agent name.
        # An Agent the case created itself (with its own limits, quota,
        # projects, ...) is used under its literal name.
        if self.mode == "real" and agent is not None \
                and agent not in self.cluster.created_agents(self.namespace):
            logical, agent = agent, real_agent_name(agent, engine)
            key = (agent, engine)
            if key not in self._provisioned:
                # provision_agent derives the real name itself: pass the
                # logical one so Job and Agent agree
                self.cluster.provision_agent(self.namespace, logical, engine, self.mocks_dir)
                self._provisioned.add(key)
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


def check_matrix(cases: List[CaseSpec]) -> List[str]:
    """Gate: the matrix must cover every product surface and reference only
    real case ids. Returns the list of holes (empty = ok)."""
    import matrix_check

    case_ids = {c.case_id for c in cases}
    return matrix_check.check(MATRIX_PATH, ROOT, case_ids)


def parse_args(argv: List[str]) -> argparse.Namespace:
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--only", action="append", default=[], help="case id or substring; repeatable")
    p.add_argument("--self-proof", action="store_true", help="run against the fault-injecting stub; any passing case fails the run")
    p.add_argument("--fake", action="store_true", help="in-memory product with real mock engine binaries")
    p.add_argument("--namespace", default="kubeadp-system-test",
                   help="dedicated namespace; a real run creates and deletes it and refuses one it did not create")
    p.add_argument("--keep", action="store_true", help="real run: keep the namespace for inspection")
    p.add_argument("--workdir", default=os.path.join("/tmp", "kubeadp-system-%d" % os.getpid()))
    p.add_argument("--report-dir", default=os.path.join(HERE, "..", "reports"))
    p.add_argument("--engines", default=",".join(framework.ENGINES))
    p.add_argument("--skip-matrix", action="store_true", help="skip the coverage-hole gate (development only)")
    args = p.parse_args(argv)
    args.engine_list = [e for e in args.engines.split(",") if e]
    unknown = [e for e in args.engine_list if e not in framework.ENGINES]
    if unknown or not args.engine_list:
        p.error(
            "unknown engine(s) %s; valid engines: %s"
            % (", ".join(unknown) or "<empty>", ", ".join(framework.ENGINES))
        )
    return args


def main(argv: Optional[List[str]] = None) -> int:
    args = parse_args(argv if argv is not None else sys.argv[1:])
    os.makedirs(args.workdir, exist_ok=True)
    os.makedirs(args.report_dir, exist_ok=True)

    journey_modules = load_journeys()
    all_cases = discover_cases(journey_modules)
    if args.only:
        selected = [c for c in all_cases if any(f in c.case_id for f in args.only)]
    else:
        selected = all_cases

    # Coverage gate (rule 3): always runs unless explicitly skipped. In
    # self-proof mode the matrix gate still applies (a hole is a hole).
    holes: List[str] = []
    if not args.skip_matrix:
        try:
            holes = check_matrix(all_cases)
        except Exception as e:  # noqa: BLE001
            holes = ["matrix check crashed: %s: %s" % (type(e).__name__, e)]

    results: List[CaseResult] = []
    mode = "self-proof" if args.self_proof else ("fake" if args.fake else "real")
    if mode == "real":
        # Refuse a namespace that is not ours before any case touches it.
        try:
            Cluster().claim_namespace(args.namespace)
        except ClusterError as e:
            print("refusing to run: %s" % e)
            return 2
    for case in selected:
        for engine in [e for e in case.engines if e in args.engine_list]:
            env = make_env(args)
            if mode == "real":
                env.cluster.engine = engine
            result = run_case(case, engine, env)
            if args.self_proof and result.status == "pass":
                result.status = "fail"
                result.failures = ["self-proof violation: case PASSED against the fault-injecting stub"]
            results.append(result)
            if mode == "real":
                # A real run is long: report each case as it ends, so a run
                # cut off by a time limit still shows how far it got.
                print("case %s %s: %s %ds %s" % (result.case_id, result.engine, result.status,
                      result.duration, "; ".join(result.failures[:2])[:300]), flush=True)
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

    stamp = time.strftime("%Y%m%d-%H%M%S")
    json_path = os.path.join(args.report_dir, "system-%s-%s.json" % (mode, stamp))
    junit_path = os.path.join(args.report_dir, "system-%s-%s.junit.xml" % (mode, stamp))
    framework.write_json_report(json_path, results, mode, holes)
    framework.write_junit_report(junit_path, results, mode)

    summary = framework.summarize(results)
    print("mode=%s cases=%d pass=%d fail=%d error=%d" % (mode, summary["total"], summary["pass"], summary["fail"], summary["error"]))
    per_engine = {e: sum(1 for r in results if r.engine == e) for e in args.engine_list}
    print("per-engine: " + " ".join("%s=%d" % (e, per_engine[e]) for e in args.engine_list))
    counts = list(per_engine.values())
    engine_counts_ok = all(c > 0 for c in counts) and len(set(counts)) == 1
    if not engine_counts_ok:
        print("ERROR: engine case counts must be equal and non-zero: %s" % per_engine)
    for r in results:
        if r.status != "pass":
            print("  [%s] %s %s: %s" % (r.status.upper(), r.case_id, r.engine, "; ".join(r.failures[:3])))
    if holes:
        print("matrix holes:")
        for h in holes:
            print("  - " + h)

    if args.self_proof:
        ok = summary["fail"] == summary["total"] and summary["total"] > 0 and not holes and engine_counts_ok
        print("self-proof: %s (all %d case runs must FAIL against the stub)" % ("OK" if ok else "BROKEN", summary["total"]))
    else:
        ok = summary["fail"] == 0 and summary["error"] == 0 and not holes and engine_counts_ok
    print("reports: %s ; %s" % (json_path, junit_path))
    if mode == "real" and not args.keep:
        # Self-contained run: clean up the namespace the runner provisioned.
        try:
            Cluster().teardown(args.namespace)
        except Exception as e:  # noqa: BLE001
            print("teardown: %s: %s" % (type(e).__name__, e))
    return 0 if ok else 1


if __name__ == "__main__":
    sys.exit(main())
