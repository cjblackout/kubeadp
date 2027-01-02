#!/usr/bin/env python3
"""Unit tests and planted-defect proofs for the Hypothesis AgentSession trial."""

from __future__ import annotations

import json
import os
import tempfile
import unittest
from pathlib import Path
from typing import Any, Dict, List, Optional
from unittest import mock

import machine


class FakeCluster:
    """Minimal in-memory Cluster mirroring tests/system/runner/truth.py."""

    is_fake = True

    def __init__(
        self,
        *,
        server: str = "https://trial-api.example.invalid:6443",
        existing_ns: Optional[set[str]] = None,
        defect: Optional[str] = None,
    ) -> None:
        self.server = server
        self.existing_ns: Dict[str, Dict[str, str]] = {
            n: {} for n in (existing_ns or set())
        }
        self.commands: List[List[str]] = []
        self.created_ns_manifests: List[Dict[str, Any]] = []
        self.deleted_namespaces: List[str] = []
        self.defect = defect
        self.reset_for_example()

    def reset_for_example(self) -> None:
        self.agent_suspended = False
        self.session: Optional[Dict[str, Any]] = None
        self.daemon_sessions: List[str] = []
        self.delivered: List[str] = []
        self.repo_note: Optional[str] = None

    def _run(self, *args: str, input_text: Optional[str] = None, allow_fail: bool = False) -> Optional[str]:
        self.commands.append(list(args))
        if args[:3] == ("kubectl", "config", "view"):
            return self.server + "\n"
        if args[:3] == ("kubectl", "create", "-f") and input_text:
            obj = json.loads(input_text)
            if obj.get("kind") == "Namespace":
                name = obj["metadata"]["name"]
                if name in self.existing_ns:
                    raise RuntimeError("already exists")
                self.existing_ns[name] = dict(obj["metadata"].get("labels") or {})
                self.created_ns_manifests.append(obj)
            return f"namespace/{obj['metadata']['name']} created\n"
        if args[:3] == ("kubectl", "delete", "namespace"):
            ns = args[3]
            self.deleted_namespaces.append(ns)
            self.existing_ns.pop(ns, None)
            return ""
        return ""

    def namespace_state(self, namespace: str) -> str:
        if namespace not in self.existing_ns:
            return "absent"
        labels = self.existing_ns[namespace]
        return "owned" if labels.get(machine.OWNER_LABEL) == "true" else "foreign"

    def _sync_session(self) -> None:
        if self.session is None:
            return
        spec = self.session["spec"]
        deleting = bool((self.session.get("metadata") or {}).get("deletionTimestamp"))
        desired_susp = bool(spec.get("suspended"))
        conds: List[Dict[str, Any]] = []

        if deleting:
            if not self.agent_suspended:
                self.daemon_sessions.clear()
                self.session = None
                return
            if self.defect == "b77cb421":
                # Defect before b77cb421: finalizer removed after timeout while
                # daemon still retains session state.
                self.session = None
                return
            phase = "Pending"
            conds.append({"type": "Supervised", "status": "False", "reason": "DeleteWaitingForAgent"})
        elif self.agent_suspended:
            # Mirrors internal/controller/agentsession_controller.go:397-410 (reportSessionOfSuspendedAgent).
            phase = "Stopped"
            conds.append({"type": "AgentReady", "status": "False", "reason": "AgentSuspended"})
            conds.append({"type": "Supervised", "status": "False", "reason": "AgentSuspended"})
        else:
            phase = "Stopped" if desired_susp else "Running"
            conds.append({"type": "Supervised", "status": "True", "reason": "Synchronized"})
            if self.session["metadata"]["name"] not in self.daemon_sessions:
                self.daemon_sessions.append(self.session["metadata"]["name"])

        if spec.get("repo"):
            self.repo_note = "ref-blocked feature: uncommitted changes"
            if self.defect == "c4b9c649":
                # Defect before c4b9c649: ref-blocked written to Applied=False
                # instead of RepositoryInSync=False/RefChangeBlocked.
                conds.append({"type": "Applied", "status": "False", "reason": "ApplyFailed", "message": self.repo_note})
            else:
                conds.append({"type": "RepositoryInSync", "status": "False", "reason": "RefChangeBlocked", "message": self.repo_note})

        st: Dict[str, Any] = {"phase": phase, "conditions": conds}
        if self.repo_note:
            st["repoNote"] = self.repo_note
        self.session["status"] = st

    def get(self, kind: str, name: str, namespace: str) -> Optional[Dict[str, Any]]:
        if kind == "agent":
            return {
                "apiVersion": "kubeadp.io/v1alpha1",
                "kind": "Agent",
                "metadata": {"name": name, "namespace": namespace},
                "spec": {"suspend": self.agent_suspended, "hosts": ["jobs", "sessions"]},
                "status": {"suspended": self.agent_suspended},
            }
        if kind == "agentsession":
            if self.session and self.session["metadata"]["name"] == name:
                return json.loads(json.dumps(self.session))
            return None
        return None

    def list(self, kind: str, namespace: str) -> List[Dict[str, Any]]:
        if kind == "agentsession" and self.session is not None:
            return [json.loads(json.dumps(self.session))]
        return []

    def apply(self, obj: Dict[str, Any], server_side: bool = False) -> Dict[str, Any]:
        if obj.get("kind") == "AgentSession":
            self.session = json.loads(json.dumps(obj))
            self._sync_session()
        return {"stdout": "applied"}

    def put(self, obj: Dict[str, Any]) -> Dict[str, Any]:
        if obj.get("kind") == "Agent":
            self.agent_suspended = bool((obj.get("spec") or {}).get("suspend"))
            self._sync_session()
            return {"stdout": "applied"}
        if obj.get("kind") == "AgentSession":
            self.session = json.loads(json.dumps(obj))
            self._sync_session()
            return {"stdout": "applied"}
        return {"stdout": "applied"}

    def delete_kind(self, kind: str, name: str, namespace: str, wait: bool = True) -> None:
        if kind == "agentsession" and self.session is not None:
            self.session.setdefault("metadata", {})["deletionTimestamp"] = "2027-01-02T00:00:00Z"
            self._sync_session()

    def send_session_message(self, name: str, namespace: str, text: str) -> int:
        if self.session is None:
            return 404
        phase = (self.session.get("status") or {}).get("phase")
        if phase != "Running" or self.agent_suspended:
            return 409
        if self.defect == "3e6730b9":
            # Defect before 3e6730b9: combined jobs+sessions agent never started
            # the queue supervisor, so accepted messages stay undelivered.
            return 202
        self.delivered.append(text)
        return 200

    def session_delivered_messages(self, name: str, namespace: str) -> List[str]:
        return list(self.delivered)

    def daemon_session_names(self, agent: str, namespace: str) -> List[str]:
        return list(self.daemon_sessions)

    def create_agent(self, name: str, namespace: str, spec: Dict[str, Any], wait_ready: bool = True) -> Dict[str, Any]:
        return {"metadata": {"name": name, "namespace": namespace}}

    def cleanup_case_leftovers(self, namespace: str) -> None:
        self.reset_for_example()


class GuardTests(unittest.TestCase):
    def test_refuses_missing_kubeconfig(self) -> None:
        cluster = FakeCluster()
        with mock.patch.dict(os.environ, {}, clear=True):
            with self.assertRaises(machine.TrialGuardError):
                machine.check_kubeconfig_and_server(cluster, "https://trial-api.example.invalid:6443")

    def test_refuses_nonexistent_kubeconfig_file(self) -> None:
        cluster = FakeCluster()
        with mock.patch.dict(os.environ, {"KUBECONFIG": "/nonexistent/kc.yaml"}, clear=True):
            with self.assertRaises(machine.TrialGuardError):
                machine.check_kubeconfig_and_server(cluster, "https://trial-api.example.invalid:6443")

    def test_refuses_wrong_api_server(self) -> None:
        with tempfile.NamedTemporaryFile() as tf:
            cluster = FakeCluster(server="https://prod-api.example.invalid:6443")
            with mock.patch.dict(os.environ, {"KUBECONFIG": tf.name}, clear=True):
                with self.assertRaises(machine.TrialGuardError) as ctx:
                    machine.check_kubeconfig_and_server(cluster, "https://trial-api.example.invalid:6443")
                self.assertIn("API server mismatch", str(ctx.exception))

    def test_accepts_matching_api_server_with_trailing_slash(self) -> None:
        with tempfile.NamedTemporaryFile() as tf:
            cluster = FakeCluster(server="https://trial-api.example.invalid:6443/")
            with mock.patch.dict(os.environ, {"KUBECONFIG": tf.name}, clear=True):
                got = machine.check_kubeconfig_and_server(cluster, "https://trial-api.example.invalid:6443")
                self.assertEqual(got, "https://trial-api.example.invalid:6443")

    def test_namespace_prefix_and_labels_enforced(self) -> None:
        cluster = FakeCluster(existing_ns={"kubeadp-trial-taken"})
        with self.assertRaises(machine.TrialGuardError):
            machine.create_trial_namespace(cluster, "kubeadp-system")
        with self.assertRaises(machine.TrialGuardError):
            machine.create_trial_namespace(cluster, "kubeadp-trial-taken")
        with self.assertRaises(machine.TrialGuardError):
            machine.delete_trial_namespace(cluster, "kubeadp-system")

        ns = machine.make_trial_namespace("abc123")
        machine.create_trial_namespace(cluster, ns)
        labels = cluster.created_ns_manifests[0]["metadata"]["labels"]
        self.assertEqual(labels[machine.TRIAL_LABEL], "true")
        self.assertEqual(labels[machine.POD_SECURITY_LABEL], "baseline")
        machine.delete_trial_namespace(cluster, ns)
        self.assertEqual(cluster.deleted_namespaces, [ns])

    def test_main_deletes_namespace_on_interrupt(self) -> None:
        with tempfile.NamedTemporaryFile() as kc, tempfile.TemporaryDirectory() as rdir:
            cluster = FakeCluster()
            with (
                mock.patch.dict(os.environ, {"KUBECONFIG": kc.name}, clear=True),
                mock.patch.object(machine, "Cluster", return_value=cluster),
                mock.patch.object(machine, "run_state_machine", side_effect=KeyboardInterrupt("ctrl-c")),
            ):
                rc = machine.main([
                    "--expect-server", "https://trial-api.example.invalid:6443",
                    "--budget-minutes", "1",
                    "--report-dir", rdir,
                ])
            self.assertEqual(rc, 130)
            self.assertEqual(len(cluster.deleted_namespaces), 1)
            self.assertTrue(cluster.deleted_namespaces[0].startswith("kubeadp-trial-"))


class StateMachineAndDefectTests(unittest.TestCase):
    def test_healthy_fake_passes(self) -> None:
        with tempfile.TemporaryDirectory() as dbdir:
            cluster = FakeCluster()
            adapter = machine.SessionAdapter(cluster, "kubeadp-trial-ok")
            cls = machine.build_machine_class(adapter, enable_repo=True)
            res = machine.run_state_machine(
                cls, max_examples=25, stateful_step_count=12,
                example_db_dir=Path(dbdir), seed=12345,
            )
            self.assertEqual(res["status"], "passed", res)

    def test_suspended_agent_session_restarts_after_resume(self) -> None:
        cluster = FakeCluster()
        cluster.create_agent(machine.DEFAULT_AGENT, "kubeadp-trial-res", {"hosts": ["jobs", "sessions"]})
        adapter = machine.SessionAdapter(cluster, "kubeadp-trial-res")
        adapter.set_agent_suspended(True)
        adapter.apply_session(suspended=True)
        adapter.set_session_suspended(False)
        obj = adapter.get_session()
        self.assertIsNotNone(obj)
        self.assertEqual(obj["status"]["phase"], "Stopped")
        conds = {c["type"]: c for c in obj["status"]["conditions"]}
        self.assertEqual(conds["AgentReady"]["reason"], "AgentSuspended")
        self.assertEqual(conds["Supervised"]["reason"], "AgentSuspended")
        adapter.set_agent_suspended(False)
        resumed = adapter.get_session()
        self.assertEqual(resumed["status"]["phase"], "Running")

    def test_transient_pending_after_resume_passes_and_records_duration(self) -> None:
        cluster = FakeCluster()
        pending_reads = [2]
        orig_get = cluster.get

        def _delayed_get(kind: str, name: str, namespace: str):
            obj = orig_get(kind, name, namespace)
            if kind == "agentsession" and obj is not None and not cluster.agent_suspended and pending_reads[0] > 0:
                pending_reads[0] -= 1
                obj["status"]["phase"] = "Pending"
            return obj

        cluster.get = _delayed_get  # type: ignore[method-assign]
        adapter = machine.SessionAdapter(
            cluster, "kubeadp-trial-pend", transient_timeout=2.0, poll_interval=0.01,
        )
        cls = machine.build_machine_class(adapter)
        m = cls()
        m.create(suspended=True, has_repo=False)
        m.suspend_agent()
        m.resume_agent()
        m.state_matches_model()
        self.assertEqual(len(cls.transient_pending_s), 1)
        self.assertGreaterEqual(cls.transient_pending_s[0], 0.0)

    def test_stuck_pending_after_resume_fails(self) -> None:
        cluster = FakeCluster()
        orig_get = cluster.get

        def _stuck_get(kind: str, name: str, namespace: str):
            obj = orig_get(kind, name, namespace)
            if kind == "agentsession" and obj is not None and not cluster.agent_suspended:
                obj["status"]["phase"] = "Pending"
            return obj

        cluster.get = _stuck_get  # type: ignore[method-assign]
        adapter = machine.SessionAdapter(
            cluster, "kubeadp-trial-stuck", transient_timeout=0.05, poll_interval=0.01,
        )
        cls = machine.build_machine_class(adapter)
        m = cls()
        m.create(suspended=True, has_repo=False)
        m.suspend_agent()
        m.resume_agent()
        with self.assertRaises(AssertionError) as ctx:
            m.state_matches_model()
        self.assertIn("stayed in transient Pending/mismatch", str(ctx.exception))

    def test_missing_agent_raises_instead_of_skipping(self) -> None:
        cluster = FakeCluster()
        cluster.get = lambda kind, name, ns: None  # type: ignore[method-assign]
        adapter = machine.SessionAdapter(cluster, "kubeadp-trial-missing")
        with self.assertRaises(machine.ClusterError):
            adapter.set_agent_suspended(True)
        with self.assertRaises(machine.ClusterError):
            adapter.set_session_suspended(True)
        with self.assertRaises(machine.ClusterError):
            adapter.restart_session()

    def test_no_shrink_default_prints_seed_and_replay(self) -> None:
        cluster = FakeCluster(defect="3e6730b9")
        adapter = machine.SessionAdapter(cluster, "kubeadp-trial-noshrink")
        cls = machine.build_machine_class(adapter)
        res = machine.run_state_machine(
            cls, max_examples=60, stateful_step_count=12, seed=42, replay_args="--expect-server https://x",
        )
        self.assertEqual(res["status"], "failed")
        self.assertFalse(res["allow_shrink"])
        self.assertEqual(res["seed"], 42)
        self.assertIn("--seed 42", res["replay_cmd"])

    def test_planted_defect_b77cb421_delete_while_suspended(self) -> None:
        cluster = FakeCluster(defect="b77cb421")
        adapter = machine.SessionAdapter(cluster, "kubeadp-trial-d1")
        cls = machine.build_machine_class(adapter)
        res = machine.run_state_machine(
            cls, max_examples=120, stateful_step_count=12, seed=42, allow_shrink=True,
        )
        self.assertEqual(res["status"], "failed")
        self.assertIn("expected AgentSession in phase Pending, got missing object", res["error"])
        print("\n[b77cb421 shrunk]:", res["shortest_steps"])

    def test_planted_defect_c4b9c649_repo_note_in_applied(self) -> None:
        cluster = FakeCluster(defect="c4b9c649")
        adapter = machine.SessionAdapter(cluster, "kubeadp-trial-d2")
        cls = machine.build_machine_class(adapter, enable_repo=True)
        res = machine.run_state_machine(
            cls, max_examples=40, stateful_step_count=10, seed=42, allow_shrink=True,
        )
        self.assertEqual(res["status"], "failed")
        self.assertIn("ref-blocked leaked into Applied=False", res["error"])
        print("\n[c4b9c649 shrunk]:", res["shortest_steps"])

    def test_planted_defect_3e6730b9_undelivered_message(self) -> None:
        cluster = FakeCluster(defect="3e6730b9")
        adapter = machine.SessionAdapter(cluster, "kubeadp-trial-d3")
        cls = machine.build_machine_class(adapter)
        res = machine.run_state_machine(
            cls, max_examples=60, stateful_step_count=12, seed=42, allow_shrink=True,
        )
        self.assertEqual(res["status"], "failed")
        self.assertIn("accepted messages never delivered", res["error"])
        print("\n[3e6730b9 shrunk]:", res["shortest_steps"])


if __name__ == "__main__":
    unittest.main(verbosity=2)
