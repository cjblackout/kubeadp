"""Independent sources of truth: cluster (kubectl) and worker pod (exec).

Every case must compare what the API/UI claims against one of these. In
--fake mode the same functions run against the in-memory fake product so the
journey logic can be exercised without a cluster; in real mode they shell out
to kubectl. A missing kubectl or unreachable cluster is an ERROR (a case
failure), never a silent pass or skip.
"""

from __future__ import annotations

import json
import os
import re
import shutil
import subprocess
from typing import Any, Dict, List, Optional


class Cluster:
    """kubectl-backed truth. All calls raise ClusterError on failure."""

    def __init__(self) -> None:
        if shutil.which("kubectl") is None:
            raise ClusterError("kubectl not found on PATH; a case that needs cluster truth cannot run")

    def get(self, kind: str, name: str, namespace: str) -> Optional[Dict[str, Any]]:
        out = self._run(
            "kubectl", "get", kind, name, "-n", namespace, "-o", "json",
        )
        if out is None:
            return None
        try:
            return json.loads(out)
        except json.JSONDecodeError as e:
            raise ClusterError("kubectl get %s/%s returned non-JSON: %s" % (kind, name, e))

    def list(self, kind: str, namespace: str) -> List[Dict[str, Any]]:
        out = self._run("kubectl", "get", kind, "-n", namespace, "-o", "json")
        data = json.loads(out or "null")
        if data is None:
            return []
        return data.get("items", [])

    def apply(self, obj: Dict[str, Any]) -> Dict[str, Any]:
        rendered = json.dumps(obj)
        out = self._run("kubectl", "apply", "-f", "-", input_text=rendered)
        return {"stdout": out or ""}

    def exec_in_pod(self, pod: str, namespace: str, command: List[str]) -> str:
        args = ["kubectl", "exec", pod, "-n", namespace, "--"] + command
        return self._run(*args, input_text=None, allow_fail=False) or ""

    def pod_for_job(self, job_pod_name: str, namespace: str) -> Optional[str]:
        """Return the live worker pod name, or None if absent."""
        out = self._run("kubectl", "get", "pod", job_pod_name, "-n", namespace, "-o", "json", allow_fail=True)
        if out is None:
            return None
        return job_pod_name

    def create_job(self, name: str, namespace: str, spec: Dict[str, Any],
                   scenario: str, engine: str, prompt: str,
                   timeout_s: float = 180.0) -> Dict[str, Any]:
        """Apply a Job CR and poll until it reaches a terminal phase.

        Real mode assumes the target Agent already runs the mock engines
        (see mock_agent_manifest) so the scenario in the prompt executes.
        """
        import time

        obj = {
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "Job",
            "metadata": {"name": name, "namespace": namespace},
            "spec": dict(spec),
        }
        self.apply(obj)
        deadline = time.time() + timeout_s
        job: Optional[Dict[str, Any]] = None
        while time.time() < deadline:
            job = self.get("job", name, namespace)
            phase = ((job or {}).get("status") or {}).get("phase", "")
            if phase in ("Completed", "Failed"):
                return job or {}
            time.sleep(2)
        raise ClusterError("job %s did not reach a terminal phase in %ds (last: %r)"
                           % (name, int(timeout_s), ((job or {}).get("status") or {}).get("phase")))

    def _run(self, *args: str, input_text: Optional[str] = None, allow_fail: bool = False) -> Optional[str]:
        try:
            proc = subprocess.run(
                list(args),
                input=input_text,
                capture_output=True,
                text=True,
                timeout=120,
                check=not allow_fail,
            )
        except subprocess.CalledProcessError as e:
            stderr = (e.stderr or "").strip()
            if "NotFound" in stderr and allow_fail:
                return None
            raise ClusterError("kubectl %s failed: %s" % (" ".join(args[1:4]), stderr[:500]))
        except (OSError, subprocess.TimeoutExpired) as e:
            raise ClusterError("kubectl %s unavailable: %s" % (" ".join(args[1:4]), e))
        if proc.returncode != 0:
            if allow_fail:
                return None
            raise ClusterError("kubectl %s exited %d: %s" % (" ".join(args[1:4]), proc.returncode, (proc.stderr or "")[:500]))
        return proc.stdout


class PodFS:
    """Worker-pod filesystem truth via kubectl exec (the independent source
    a job's file claims must match)."""

    def __init__(self, cluster: Cluster, pod: str, namespace: str, workdir: str) -> None:
        self.cluster = cluster
        self.pod = pod
        self.namespace = namespace
        self.workdir = workdir

    def read(self, rel: str) -> str:
        out = self.cluster.exec_in_pod(self.pod, self.namespace, ["cat", self._path(rel)])
        return out

    def exists(self, rel: str) -> bool:
        out = self.cluster.exec_in_pod(self.pod, self.namespace, ["sh", "-c", "test -f '%s' && echo present" % self._path(rel)])
        return "present" in out

    def list_dir(self, rel: str = ".") -> List[str]:
        out = self.cluster.exec_in_pod(self.pod, self.namespace, ["sh", "-c", "cd '%s' && ls -1" % self._path(rel)])
        return [l for l in out.splitlines() if l.strip()]

    def _path(self, rel: str) -> str:
        return self.workdir.rstrip("/") + "/" + rel.lstrip("/")


def scenario_expected(scenario: str, scenarios: Dict[str, Any]) -> Dict[str, Any]:
    """What the scripted model was told to do — the third independent source."""
    if scenario not in scenarios:
        raise ClusterError("unknown scenario %r in scenario_expected" % scenario)
    return scenarios[scenario]


def job_spec_agent(job: Dict[str, Any]) -> str:
    spec = job.get("spec", {}) or {}
    if spec.get("agentRef"):
        return spec["agentRef"]
    if spec.get("templateRef"):
        return spec["templateRef"]
    return ""


def job_worker(job: Dict[str, Any]) -> Dict[str, Any]:
    status = job.get("status", {}) or {}
    return status.get("worker") or {}


def expected_usage_for_engine(engine: str, usage: Dict[str, Any]) -> Dict[str, Any]:
    """Normalize the scenario usage block (wire-shaped keys) into the
    engine-native wire shape the worker's result endpoint must report."""
    u = dict(usage or {})
    if engine == "agy":
        return {
            "input_tokens": u.get("input_tokens", 0),
            "output_tokens": u.get("output_tokens", 0),
            "thinking_tokens": u.get("thinking_tokens", 0),
            "cache_read_tokens": u.get("cache_read_tokens", 0),
            "total_tokens": u.get("total_tokens", 0),
        }
    if engine == "claude":
        return {
            "input_tokens": u.get("input_tokens", 0),
            "output_tokens": u.get("output_tokens", 0),
            "cache_creation_input_tokens": u.get("cache_creation_input_tokens", 0),
            "cache_read_input_tokens": u.get("cache_read_input_tokens", u.get("cache_read_tokens", 0)),
        }
    if engine == "opencode":
        return {
            "input_tokens": u.get("input_tokens", 0),
            "output_tokens": u.get("output_tokens", 0),
            "reasoning_tokens": u.get("thinking_tokens", u.get("reasoning_tokens", 0)),
            "cache_read_tokens": u.get("cache_read_tokens", 0),
        }
    raise ClusterError("no usage normalization for engine %r" % engine)


class ClusterError(Exception):
    pass
