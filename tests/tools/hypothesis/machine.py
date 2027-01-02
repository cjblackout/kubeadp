#!/usr/bin/env python3
"""Hypothesis rule-based state machine trial for AgentSession.

Usage (cluster run):
  KUBECONFIG=/path/to/kubeconfig \\
    tests/tools/hypothesis/.venv/bin/python3 tests/tools/hypothesis/machine.py \\
    --expect-server https://api.example.invalid:6443 \\
    --budget-minutes 30 \\
    --report-dir tests/tools/hypothesis/reports/run-1
"""

from __future__ import annotations

import argparse
import json
import os
import secrets
import signal
import sys
import time
from pathlib import Path
from typing import Any, Callable, Dict, List, Optional

from hypothesis import HealthCheck, Phase, settings
from hypothesis.database import DirectoryBasedExampleDatabase
from hypothesis.errors import Flaky, StopTest
from hypothesis.stateful import RuleBasedStateMachine, invariant, precondition, rule
from hypothesis import strategies as st

HERE = Path(__file__).resolve().parent
REPO_ROOT = HERE.parents[2]
SYSTEM_RUNNER = REPO_ROOT / "tests" / "system" / "runner"
SYSTEM_DIR = REPO_ROOT / "tests" / "system"
for p in (str(HERE), str(SYSTEM_RUNNER), str(SYSTEM_DIR)):
    if p not in sys.path:
        sys.path.insert(0, p)

from lib.wait import poll_until  # noqa: E402
from model import SessionModel, check_invariants  # noqa: E402
from truth import Cluster, ClusterError, DEFAULT_MODEL, DEFAULT_PROJECT, OWNER_LABEL  # noqa: E402

TRIAL_LABEL = "kubeadp.io/tool-trial"
POD_SECURITY_LABEL = "pod-security.kubernetes.io/enforce"
TRIAL_NS_PREFIX = "kubeadp-trial-"
DEFAULT_AGENT = "trial-session-agent"
DEFAULT_SESSION = "trial-session"


class TrialGuardError(RuntimeError):
    """Raised when a safety precondition (KUBECONFIG, server, namespace) fails."""


class BudgetExhausted(BaseException):
    """Raised when the wall-clock time budget is reached."""


def _norm_url(url: str) -> str:
    return (url or "").strip().rstrip("/")


def check_kubeconfig_and_server(cluster: Any, expect_server: str) -> str:
    """Verify explicit KUBECONFIG and exact API server match using truth.Cluster."""
    kc = os.environ.get("KUBECONFIG", "").strip()
    if not kc:
        raise TrialGuardError("KUBECONFIG must be set explicitly for a trial run")
    first_kc = kc.split(os.pathsep)[0]
    if not os.path.isfile(first_kc):
        raise TrialGuardError(f"KUBECONFIG file does not exist: {first_kc}")
    if not expect_server or not expect_server.strip():
        raise TrialGuardError("--expect-server is required")

    actual = _norm_url(
        cluster._run(
            "kubectl", "config", "view", "--minify",
            "-o", "jsonpath={.clusters[0].cluster.server}",
        ) or ""
    )
    want = _norm_url(expect_server)
    if not actual or actual != want:
        raise TrialGuardError(
            f"API server mismatch: kubeconfig points to {actual!r}, expected {want!r}"
        )
    return actual


def make_trial_namespace(suffix: Optional[str] = None) -> str:
    tok = suffix or secrets.token_hex(4)
    ns = f"{TRIAL_NS_PREFIX}{tok}"
    if not ns.startswith(TRIAL_NS_PREFIX):
        raise TrialGuardError(f"namespace must start with {TRIAL_NS_PREFIX!r}, got {ns!r}")
    return ns


def create_trial_namespace(cluster: Any, namespace: str) -> None:
    """Create a fresh trial namespace with required labels; never adopt an existing one."""
    if not namespace.startswith(TRIAL_NS_PREFIX):
        raise TrialGuardError(
            f"refusing to use namespace {namespace!r}: must start with {TRIAL_NS_PREFIX!r}"
        )
    if cluster.namespace_state(namespace) != "absent":
        raise TrialGuardError(
            f"refusing to reuse existing namespace {namespace!r}; trial must create its own"
        )
    manifest = {
        "apiVersion": "v1",
        "kind": "Namespace",
        "metadata": {
            "name": namespace,
            "labels": {
                TRIAL_LABEL: "true",
                POD_SECURITY_LABEL: "baseline",
                OWNER_LABEL: "true",
            },
        },
    }
    cluster._run("kubectl", "create", "-f", "-", input_text=json.dumps(manifest))


def delete_trial_namespace(cluster: Any, namespace: str) -> None:
    """Delete a trial namespace we created; refuse any other name."""
    if not namespace or not namespace.startswith(TRIAL_NS_PREFIX):
        raise TrialGuardError(f"refusing to delete non-trial namespace {namespace!r}")
    cluster._run(
        "kubectl", "delete", "namespace", namespace,
        "--ignore-not-found=true", allow_fail=True,
    )


class SessionAdapter:
    """Thin adapter over tests/system/runner/truth.py Cluster (no second client)."""

    def __init__(
        self,
        cluster: Any,
        namespace: str,
        agent: str = DEFAULT_AGENT,
        session: str = DEFAULT_SESSION,
        wait_timeout: float = 120.0,
        transient_timeout: float = 90.0,
        poll_interval: float = 2.0,
    ) -> None:
        self.cluster = cluster
        self.namespace = namespace
        self.agent = agent
        self.session = session
        self.wait_timeout = wait_timeout
        self.transient_timeout = transient_timeout
        self.poll_interval = poll_interval

    def get_session(self) -> Optional[Dict[str, Any]]:
        return self.cluster.get("agentsession", self.session, self.namespace)

    def list_sessions(self) -> List[Dict[str, Any]]:
        items = self.cluster.list("agentsession", self.namespace)
        return [i for i in items if (i.get("metadata") or {}).get("name") == self.session]

    def list_pods(self) -> List[Dict[str, Any]]:
        items = self.cluster.list("pod", self.namespace)
        return [
            p for p in items
            if ((p.get("metadata") or {}).get("labels") or {}).get("kubeadp.io/session") == self.session
        ]

    def delivered_messages(self) -> Optional[List[str]]:
        if hasattr(self.cluster, "session_delivered_messages"):
            return self.cluster.session_delivered_messages(self.session, self.namespace)
        return None

    def daemon_sessions(self) -> Optional[List[str]]:
        if hasattr(self.cluster, "daemon_session_names"):
            return self.cluster.daemon_session_names(self.agent, self.namespace)
        return None

    def wait_for(self, pred: Callable[[], bool], desc: str) -> None:
        if hasattr(self.cluster, "is_fake") and self.cluster.is_fake:
            pred()
            return
        poll_until(pred, timeout=self.wait_timeout, interval=2.0, desc=desc)

    def apply_session(self, suspended: bool, has_repo: bool = False) -> None:
        spec: Dict[str, Any] = {
            "agentRef": {"name": self.agent},
            "project": DEFAULT_PROJECT,
            "model": DEFAULT_MODEL,
            "acceptTerms": True,
            "suspended": suspended,
        }
        if has_repo:
            spec["repo"] = {"url": "https://example.invalid/trial/repo.git", "ref": "main"}
        obj = {
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "AgentSession",
            "metadata": {"name": self.session, "namespace": self.namespace},
            "spec": spec,
        }
        self.cluster.apply(obj)
        want = "Stopped" if suspended else "Running"
        self.wait_for(
            lambda: ((self.get_session() or {}).get("status") or {}).get("phase") in (want, "Stopped", "Pending"),
            desc=f"AgentSession {self.session} reconciled",
        )

    def ensure_agent_ready(self) -> Dict[str, Any]:
        """Provision a working Agent via truth.Cluster and verify it exists and is Ready."""
        self.cluster.create_agent(
            self.agent,
            self.namespace,
            {"hosts": ["jobs", "sessions"]},
            wait_ready=True,
        )
        ag = self.cluster.get("agent", self.agent, self.namespace)
        if ag is None:
            raise ClusterError(f"Agent {self.namespace}/{self.agent} missing after create_agent")
        return ag

    def set_session_suspended(self, suspended: bool) -> None:
        cur = self.get_session()
        if cur is None:
            raise ClusterError(f"AgentSession {self.namespace}/{self.session} does not exist")
        cur = dict(cur)
        cur.setdefault("apiVersion", "kubeadp.io/v1alpha1")
        cur.setdefault("kind", "AgentSession")
        cur["spec"] = dict(cur.get("spec") or {})
        cur["spec"]["suspended"] = suspended
        self.cluster.put(cur)
        want = "Stopped" if suspended else "Running"
        self.wait_for(
            lambda: ((self.get_session() or {}).get("status") or {}).get("phase") in (want, "Stopped", "Pending"),
            desc=f"AgentSession {self.session} suspended={suspended}",
        )

    def restart_session(self) -> None:
        cur = self.get_session()
        if cur is None:
            raise ClusterError(f"AgentSession {self.namespace}/{self.session} does not exist")
        cur = dict(cur)
        meta = dict(cur.get("metadata") or {})
        ann = dict(meta.get("annotations") or {})
        ann["kubeadp.io/restart-at"] = str(time.time_ns())
        meta["annotations"] = ann
        cur["metadata"] = meta
        self.cluster.put(cur)
        self.wait_for(
            lambda: ((self.get_session() or {}).get("status") or {}).get("phase") in ("Running", "Stopped", "Pending"),
            desc=f"AgentSession {self.session} restarted",
        )

    def set_agent_suspended(self, suspended: bool) -> None:
        ag = self.cluster.get("agent", self.agent, self.namespace)
        if ag is None:
            raise ClusterError(f"Agent {self.namespace}/{self.agent} does not exist")
        ag = dict(ag)
        ag.setdefault("apiVersion", "kubeadp.io/v1alpha1")
        ag.setdefault("kind", "Agent")
        ag["spec"] = dict(ag.get("spec") or {})
        ag["spec"]["suspend"] = suspended
        self.cluster.put(ag)
        if not suspended:
            self.wait_for(
                lambda: not ((self.cluster.get("agent", self.agent, self.namespace) or {}).get("status") or {}).get("suspended"),
                desc=f"Agent {self.agent} resumed",
            )

    def send_message(self, text: str) -> int:
        if hasattr(self.cluster, "send_session_message"):
            return int(self.cluster.send_session_message(self.session, self.namespace, text))
        pod, container = self.cluster.agent_server_pod(self.agent, self.namespace)
        payload = json.dumps({"text": text})
        out = self.cluster.exec_in_pod(
            pod,
            self.namespace,
            [
                "sh", "-c",
                'curl -sS -o /dev/null -w "%{http_code}" -m 15 '
                '-H "Authorization: Bearer $(cat /etc/kubeadp/api-token)" '
                '-H "Content-Type: application/json" '
                '-X POST --data-binary "$1" '
                '"http://127.0.0.1:${AGENT_RUN_API_LISTEN##*:}/api/v1/sessions/$2/message"',
                "_", payload, self.session,
            ],
            container,
        )
        return int((out or "0").strip() or "0")

    def delete_session(self) -> None:
        self.cluster.delete_kind("agentsession", self.session, self.namespace, wait=False)
        self.wait_for(
            lambda: self.get_session() is None or bool(((self.get_session() or {}).get("metadata") or {}).get("deletionTimestamp")),
            desc=f"AgentSession {self.session} delete observed",
        )


def build_machine_class(
    adapter: SessionAdapter,
    *,
    deadline_monotonic: Optional[float] = None,
    enable_repo: bool = False,
) -> type[RuleBasedStateMachine]:
    """Build a Hypothesis RuleBasedStateMachine bound to one SessionAdapter."""
    failure_trace: List[List[str]] = []
    transient_pending_s: List[float] = []

    class AgentSessionMachine(RuleBasedStateMachine):
        def __init__(self) -> None:
            super().__init__()
            self.model = SessionModel()
            self.steps: List[str] = []
            self._msg_seq = 0
            if hasattr(adapter.cluster, "reset_for_example"):
                adapter.cluster.reset_for_example()

        def _guard_budget(self) -> None:
            if deadline_monotonic is not None and time.monotonic() >= deadline_monotonic:
                raise BudgetExhausted("time budget exhausted")

        def _record(self, line: str) -> None:
            self.steps.append(line)

        def teardown(self) -> None:
            if hasattr(adapter.cluster, "cleanup_case_leftovers"):
                adapter.cluster.cleanup_case_leftovers(adapter.namespace)

        @precondition(lambda self: not self.model.exists)
        @rule(
            suspended=st.booleans(),
            has_repo=st.booleans() if enable_repo else st.just(False),
        )
        def create(self, suspended: bool, has_repo: bool) -> None:
            self._guard_budget()
            self._record(f"create(suspended={suspended}, has_repo={has_repo})")
            adapter.apply_session(suspended=suspended, has_repo=has_repo)
            self.model.create(suspended=suspended, has_repo=has_repo)

        @precondition(lambda self: self.model.exists and not self.model.deleting)
        @rule()
        def start(self) -> None:
            self._guard_budget()
            self._record("start()")
            adapter.set_session_suspended(False)
            self.model.start()

        @precondition(lambda self: self.model.exists and not self.model.deleting)
        @rule()
        def stop(self) -> None:
            self._guard_budget()
            self._record("stop()")
            adapter.set_session_suspended(True)
            self.model.stop()

        @precondition(lambda self: self.model.exists and not self.model.deleting)
        @rule()
        def restart(self) -> None:
            self._guard_budget()
            self._record("restart()")
            adapter.restart_session()
            self.model.restart()

        @rule()
        def suspend_agent(self) -> None:
            self._guard_budget()
            self._record("suspend_agent()")
            adapter.set_agent_suspended(True)
            self.model.suspend_agent()

        @rule()
        def resume_agent(self) -> None:
            self._guard_budget()
            self._record("resume_agent()")
            adapter.set_agent_suspended(False)
            self.model.resume_agent()

        @precondition(lambda self: self.model.exists and not self.model.deleting)
        @rule(text=st.sampled_from(["ping", "status check", "summarize diff"]))
        def send_message(self, text: str) -> None:
            self._guard_budget()
            self._msg_seq += 1
            msg = f"{self._msg_seq}:{text}"
            self._record(f"send_message({msg!r})")
            code = adapter.send_message(msg)
            ok = self.model.send_message(msg)
            if ok and code not in (200, 202):
                raise AssertionError(f"expected message to be accepted (200/202), got HTTP {code}")
            if not ok and code in (200, 202):
                raise AssertionError(f"expected message to be refused while not running, got HTTP {code}")

        @precondition(lambda self: self.model.exists and not self.model.deleting)
        @rule()
        def delete(self) -> None:
            self._guard_budget()
            self._record("delete()")
            adapter.delete_session()
            self.model.delete()

        @invariant()
        def state_matches_model(self) -> None:
            def _eval() -> Tuple[Optional[Dict[str, Any]], List[str]]:
                obj = adapter.get_session()
                if obj is not None and self.model.has_repo:
                    note = (obj.get("status") or {}).get("repoNote")
                    if note is not None:
                        self.model.repo_note = str(note)
                return obj, check_invariants(
                    self.model,
                    obj,
                    adapter.list_sessions(),
                    adapter.list_pods(),
                    delivered_messages=adapter.delivered_messages(),
                    daemon_sessions=adapter.daemon_sessions(),
                )

            obj, errs = _eval()
            want_phase = self.model.expected_phase()
            # A start or a stop takes effect later, with Pending or the old phase until then; wait up to 90 s.
            if (
                errs
                and self.model.exists
                and not self.model.deleting
                and want_phase in ("Running", "Stopped")
                and obj is not None
                and ((obj.get("status") or {}).get("phase") != want_phase)
            ):
                t0 = time.monotonic()
                deadline = t0 + adapter.transient_timeout
                while errs and time.monotonic() < deadline:
                    time.sleep(min(adapter.poll_interval, max(0.01, deadline - time.monotonic())))
                    obj, errs = _eval()
                    cur_phase = ((obj or {}).get("status") or {}).get("phase")
                    if cur_phase == want_phase and not errs:
                        break
                waited = round(time.monotonic() - t0, 3)
                transient_pending_s.append(waited)
                if errs:
                    errs.append(f"did not reach {want_phase} for {waited}s (limit {adapter.transient_timeout}s)")

            if errs:
                if not failure_trace or len(self.steps) <= len(failure_trace[0]):
                    failure_trace[:] = [list(self.steps)]
                joined = "; ".join(errs)
                steps_txt = "\n".join(f"  {i + 1}. {s}" for i, s in enumerate(self.steps))
                raise AssertionError(f"{joined}\nShortest steps so far ({len(self.steps)}):\n{steps_txt}")

    AgentSessionMachine.failure_trace = failure_trace  # type: ignore[attr-defined]
    AgentSessionMachine.transient_pending_s = transient_pending_s  # type: ignore[attr-defined]
    return AgentSessionMachine


def run_state_machine(
    machine_cls: type[RuleBasedStateMachine],
    *,
    max_examples: int = 20,
    stateful_step_count: int = 12,
    example_db_dir: Optional[Path] = None,
    seed: Optional[int] = None,
    allow_shrink: bool = False,
    shrink_minutes: float = 2.0,
    replay_args: str = "",
) -> Dict[str, Any]:
    """Run Hypothesis stateful test with explicit deadline, no-shrink default, and seed replay."""
    chosen_seed = secrets.randbits(63) if seed is None else int(seed)
    phases = [Phase.explicit, Phase.reuse, Phase.generate, Phase.target]
    if allow_shrink:
        phases.append(Phase.shrink)
    db = DirectoryBasedExampleDatabase(str(example_db_dir)) if example_db_dir else None
    cfg = settings(
        max_examples=max_examples,
        stateful_step_count=stateful_step_count,
        deadline=None,
        database=db,
        phases=phases,
        suppress_health_check=[
            HealthCheck.too_slow,
            HealthCheck.filter_too_much,
            HealthCheck.data_too_large,
        ],
        print_blob=True,
        report_multiple_bugs=False,
    )
    from hypothesis import seed as hyp_seed

    class ConfiguredMachine(machine_cls):  # type: ignore[valid-type,misc]
        pass

    ConfiguredMachine.TestCase.settings = cfg
    ConfiguredMachine.TestCase.runTest = hyp_seed(chosen_seed)(ConfiguredMachine.TestCase.runTest)
    tc = ConfiguredMachine.TestCase("runTest")

    started = time.monotonic()
    outcome: Dict[str, Any] = {
        "status": "passed",
        "max_examples": max_examples,
        "stateful_step_count": stateful_step_count,
        "allow_shrink": allow_shrink,
        "shrink_minutes": shrink_minutes if allow_shrink else 0.0,
        "seed": chosen_seed,
    }
    try:
        tc.runTest()
    except BudgetExhausted:
        outcome["status"] = "budget_exhausted"
    except (AssertionError, Flaky, StopTest) as exc:
        outcome["status"] = "failed"
        outcome["error"] = str(exc)
        outcome["shortest_steps"] = list(getattr(machine_cls, "failure_trace", [[]])[0])
        suffix = f" {replay_args}" if replay_args else ""
        outcome["replay_cmd"] = (
            f"python3 tests/tools/hypothesis/machine.py{suffix} --seed {chosen_seed}"
        )
    outcome["elapsed_s"] = round(time.monotonic() - started, 3)
    pending_list = list(getattr(machine_cls, "transient_pending_s", []))
    outcome["transient_pending_s"] = pending_list
    outcome["max_pending_s"] = max(pending_list) if pending_list else 0.0
    return outcome


def run_trial(
    cluster: Any,
    namespace: str,
    *,
    budget_minutes: float = 30.0,
    seed: Optional[int] = None,
    report_dir: Path,
    max_examples: int = 20,
    step_count: int = 12,
    allow_shrink: bool = False,
    shrink_minutes: float = 2.0,
    replay_args: str = "",
) -> Dict[str, Any]:
    """Callable entry point for kubeadp-test (tests/system/RULES.md:49)."""
    report_dir.mkdir(parents=True, exist_ok=True)
    deadline = time.monotonic() + max(0.05, budget_minutes) * 60.0
    adapter = SessionAdapter(cluster, namespace)
    adapter.ensure_agent_ready()
    machine_cls = build_machine_class(adapter, deadline_monotonic=deadline)
    result = run_state_machine(
        machine_cls,
        max_examples=max_examples,
        stateful_step_count=step_count,
        example_db_dir=report_dir / "examples",
        seed=seed,
        allow_shrink=allow_shrink,
        shrink_minutes=shrink_minutes,
        replay_args=replay_args,
    )
    result.update({"namespace": namespace, "budget_minutes": budget_minutes})
    (report_dir / "report.json").write_text(json.dumps(result, indent=2) + "\n", encoding="utf-8")
    return result


def main(argv: Optional[List[str]] = None) -> int:
    parser = argparse.ArgumentParser(description="Hypothesis AgentSession state-machine trial")
    parser.add_argument("--expect-server", required=True, help="Exact expected Kubernetes API server URL")
    parser.add_argument("--budget-minutes", type=float, default=30.0, help="Hard wall-clock budget in minutes")
    parser.add_argument("--report-dir", required=True, help="Directory for report JSON and example DB")
    parser.add_argument("--max-examples", type=int, default=20, help="Max Hypothesis sequences to try")
    parser.add_argument("--step-count", type=int, default=12, help="Max steps per sequence")
    parser.add_argument("--seed", type=int, default=None, help="Seed for exact replay")
    parser.add_argument("--shrink", action="store_true", help="Enable bounded Hypothesis shrinking (off by default)")
    parser.add_argument("--shrink-minutes", type=float, default=2.0, help="Max minutes spent shrinking when --shrink is set")
    args = parser.parse_args(argv)

    report_dir = Path(args.report_dir)
    report_dir.mkdir(parents=True, exist_ok=True)
    cluster = Cluster()

    try:
        server = check_kubeconfig_and_server(cluster, args.expect_server)
    except (TrialGuardError, ClusterError) as exc:
        print(f"ERROR: {exc}", file=sys.stderr)
        return 2

    namespace = make_trial_namespace()
    created = False

    def _handle_sigterm(signum: int, _frame: Any) -> None:
        raise KeyboardInterrupt(f"received signal {signum}")

    prev_sigterm = signal.signal(signal.SIGTERM, _handle_sigterm)

    try:
        create_trial_namespace(cluster, namespace)
        created = True
        replay_args = f"--expect-server {server} --budget-minutes {args.budget_minutes} --report-dir {report_dir}"
        result = run_trial(
            cluster,
            namespace,
            budget_minutes=args.budget_minutes,
            seed=args.seed,
            report_dir=report_dir,
            max_examples=args.max_examples,
            step_count=args.step_count,
            allow_shrink=args.shrink,
            shrink_minutes=args.shrink_minutes,
            replay_args=replay_args,
        )
        result["server"] = server
        (report_dir / "report.json").write_text(json.dumps(result, indent=2) + "\n", encoding="utf-8")
        print(json.dumps(result, indent=2))
        return 0 if result["status"] in ("passed", "budget_exhausted") else 1
    except KeyboardInterrupt:
        print(f"INTERRUPTED: cleaning up {namespace}", file=sys.stderr)
        return 130
    finally:
        signal.signal(signal.SIGTERM, prev_sigterm)
        if created:
            delete_trial_namespace(cluster, namespace)


if __name__ == "__main__":
    raise SystemExit(main())
