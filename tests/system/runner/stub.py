"""Fault-injecting stub for --self-proof.

The stub mimics a BROKEN product: empty lists, empty objects, empty text,
204 No Content, 501 for every action. It also seeds a fake job that "finished"
with an empty worktree. Every real case must FAIL against this target; the
runner fails the whole run if any case passes (proving the case can actually
detect a product that does nothing).
"""

from __future__ import annotations

import json
import os
from typing import Any, Dict, List, Optional, Tuple

from rest import RESTMixin
from truth import PodFS

STUB_POD = "stub-worker-pod"
STUB_WORKDIR = "/workspace/job"


class StubCluster:
    def get(self, kind: str, name: str, namespace: str) -> Optional[Dict[str, Any]]:
        if kind.lower() in ("job", "jobs"):
            return {
                "apiVersion": "kubeadp.io/v1alpha1",
                "kind": "Job",
                "metadata": {"name": name, "namespace": namespace, "uid": "stub-uid"},
                "spec": {},
                "status": {
                    "phase": "Completed",
                    "jobId": "",
                    "podName": STUB_POD,
                    "worker": {"status": "done", "engine": "", "conversationId": "",
                               "log": "", "response": ""},
                    "actions": [],
                },
            }
        return {"metadata": {"name": name, "namespace": namespace}, "spec": {}}

    def list(self, kind: str, namespace: str) -> List[Dict[str, Any]]:
        return []

    def apply(self, obj: Dict[str, Any]) -> Dict[str, Any]:
        return {"stdout": ""}

    def create_job(self, name: str, namespace: str, spec: Dict[str, Any],
                   scenario: str, engine: str, prompt: str,
                   max_runtime: Optional[float] = None) -> Dict[str, Any]:
        return self.get("job", name, namespace) or {}

    def record_action(self, job: Dict[str, Any], action_type: str, err: str = "") -> str:
        return ""

    # J3/J4 harness surface: the broken product has none of this, so every
    # call answers a broken (empty / unlimited) value. A case must FAIL on an
    # assertion about these, not error on a missing method (which would break
    # --self-proof, where a case that raises is not a pass).
    def create_project(self, name: str, namespace: str, spec: Dict[str, Any]) -> Dict[str, Any]:
        return {"metadata": {"name": name, "namespace": namespace}, "spec": {},
                "status": {"secrets": [], "agents": [], "conditions": []}}

    def create_agent(self, name: str, namespace: str, spec: Dict[str, Any]) -> Dict[str, Any]:
        return {"metadata": {"name": name, "namespace": namespace}, "spec": {},
                "status": {"conditions": []}}

    def list_labeled(self, kind: str, namespace: str, label_key: str,
                     label_value: str) -> List[Dict[str, Any]]:
        return []

    def worker_projects(self, agent: str, namespace: str) -> List[Dict[str, Any]]:
        return []

    def running_count(self, namespace: str, agent: str, except_name: str = "") -> int:
        return 0

    def first_repo(self, project: Dict[str, Any]) -> Dict[str, Any]:
        return {}

    def _agent_max(self, namespace: str, spec: Dict[str, Any]) -> int:
        return 0

    def free_job(self, name: str, namespace: str) -> Dict[str, Any]:
        return {}

    def dequeue(self, namespace: str, agent: str) -> List[Dict[str, Any]]:
        return []

    def retry_job(self, job: Dict[str, Any], prompt: str,
                  engine: Optional[str] = None) -> Dict[str, Any]:
        return job

    def cancel_retry(self, job: Dict[str, Any]) -> None:
        return None

    def promote_retry(self, job: Dict[str, Any]) -> Dict[str, Any]:
        return job

    def fork_job(self, job: Dict[str, Any], namespace: str) -> str:
        return ""

    def pod_for_job(self, pod_name: str, namespace: str) -> Optional[str]:
        return STUB_POD

    def worktrees(self, name: str):
        raise KeyError("stub has no worktrees")

    # J5/J6 harness surface (restart / lost-job / disk): the broken product
    # answers a broken (zero / unchanged) value so the case FAILS on an
    # assertion, never errors on a missing method (which would break
    # --self-proof, where a raising case is not a pass).
    def disk_stats(self, root: str) -> Dict[str, Any]:
        return {"total_bytes": 0, "used_bytes": 0, "available_bytes": 0,
                "used_percent": 0.0}

    def default_disk(self) -> Dict[str, Any]:
        return {"total_bytes": 0, "used_bytes": 0, "available_bytes": 0,
                "used_percent": 0.0}

    def restart_worker_job(self, name: str, namespace: str,
                           persist: bool = True) -> Dict[str, Any]:
        # The broken product does not re-attach: the job keeps its (wrong)
        # state, so the restart case fails its assertion about recovery/loss.
        return self.get("job", name, namespace) or {}

    def stall_abort(self, name: str, namespace: str, attempts: int = 2) -> Dict[str, Any]:
        # The broken product leaves the stalled job in its (wrong) state.
        return self.get("job", name, namespace) or {}

    def restart_controller(self) -> None:
        return None

    def purge_job_row(self, name: str, namespace: str) -> None:
        return None


class StubPodFS(PodFS):
    """Pod exec truth that answers nothing: no files, empty reads."""

    def __init__(self) -> None:
        pass

    def read(self, rel: str) -> str:
        return ""

    def exists(self, rel: str) -> bool:
        return False

    def list_dir(self, rel: str = ".") -> List[str]:
        return []


class StubREST(RESTMixin):
    """Every J1 route answers with empty/zero values (a product that does nothing)."""

    def __init__(self, cluster: StubCluster, namespace: str) -> None:
        self.cluster = cluster
        self.namespace = namespace

    def _empty_json(self, status: int = 200) -> Tuple[int, Dict[str, str], bytes]:
        return status, {"Content-Type": "application/json"}, b"{}"

    def request(self, method: str, path: str, body: Optional[Any] = None,
                params: Optional[Dict[str, str]] = None) -> Tuple[int, Dict[str, str], bytes]:
        if method == "GET":
            if path.rstrip("/").endswith(("/log", "/job-log")):
                return self._empty_json()
            if path.rstrip("/").endswith(("/files",)):
                return 200, {"Content-Type": "application/json"}, b"[]"
            if path.rstrip("/").endswith(("/cat",)):
                return 200, {"Content-Type": "text/plain; charset=utf-8"}, b""
            if path.rstrip("/").endswith(("/events",)):
                return 200, {"Content-Type": "text/event-stream"}, b""
            if path.rstrip("/").endswith(("/export",)):
                return 204, {}, b""
            if path.rstrip("/").endswith(("/diff",)):
                return 200, {"Content-Type": "text/plain; charset=utf-8"}, b""
            if path.rstrip("/").endswith(("/result",)):
                return self._empty_json()
            return self._empty_json()
        if method == "POST":
            return 204, {}, b""
        return 501, {}, b"{}"

    def get_sse(self, path: str, timeout_s: float = 10.0) -> Tuple[int, List[Tuple[str, str]]]:
        return 200, []


def make_stub_env(root: str) -> Tuple[StubCluster, StubREST, StubPodFS]:
    cluster = StubCluster()
    rest = StubREST(cluster, "default")
    podfs = StubPodFS()
    return cluster, rest, podfs
