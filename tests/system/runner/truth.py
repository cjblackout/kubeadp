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
import time
from typing import Any, Dict, List, Optional

# Real-mode mock delivery (product features only, no test-only switches). The
# three mock engine scripts + their shared helpers are carried to the worker
# pod as a ConfigMap -- one key per file, each well under the 1MiB per-key cap
# ("pieces small enough for slow API connections") -- mounted at /mocks, and
# the worker is pointed at them via AGENT_RUN_*_PATH (the environment always
# wins over the operator-rendered config.toml, which never sets the *_path
# keys). See Cluster.provision_agent.
MOCK_ENGINES = ["agy", "claude", "opencode"]
MOCK_FILES = ["agy", "claude", "opencode", "common.py", "scenarios.py"]
MOCK_CONFIGMAP = "sys-mock-engines"
MOCK_SERVICEACCOUNT = "sys-mock-sa"
MOCK_MOUNT = "/mocks"
# Only a namespace carrying this label was created by a run and may be reused
# or deleted by one.
OWNER_LABEL = "kubeadp.io/system-test"


def agent_image() -> Dict[str, str]:
    """KUBEADP_AGENT_IMAGE selects the agent image under test and
    KUBEADP_EXECUTOR_IMAGE the executor image, which must provide python3 for
    the mock engines; unset uses the operator's defaults."""
    spec: Dict[str, str] = {}
    for key, var in (("kubeadpImage", "KUBEADP_AGENT_IMAGE"),
                     ("executorImage", "KUBEADP_EXECUTOR_IMAGE")):
        if os.environ.get(var):
            spec[key] = os.environ[var]
    return spec


# Kinds of this product, always asked for with their group: "job" and
# "cronjob" alone name the built-in batch resources.
_OWN_KINDS = {"job": "jobs", "cronjob": "cronjobs", "agent": "agents",
              "agenttemplate": "agenttemplates", "agentsession": "agentsessions",
              "project": "projects", "registry": "registries",
              "kubeadpconfig": "kubeadpconfigs"}


def resource(kind: str) -> str:
    key = kind.lower()
    for single, plural in _OWN_KINDS.items():
        if key in (single, plural):
            return plural + ".kubeadp.io"
    return kind


def real_agent_name(agent: str, engine: str) -> str:
    """A deterministic, k8s-safe Agent name unique per (agent, engine) so each
    case agent the journeys use maps to a real, per-engine Agent in the
    cluster. The case's literal agent string (e.g. 'mock-agent') is a logical
    name; in real mode the Job must name the actually-provisioned Agent."""
    import re as _re

    sanitized = _re.sub(r"[^a-z0-9-]", "-", (agent or "mock").lower())
    sanitized = _re.sub(r"-+", "-", sanitized).strip("-") or "mock"
    name = "sys-%s-%s" % (sanitized, engine)
    name = name[:63].rstrip("-")
    return name or "sys-mock"


class Cluster:
    """kubectl-backed truth. All calls raise ClusterError on failure."""

    def __init__(self) -> None:
        if shutil.which("kubectl") is None:
            raise ClusterError("kubectl not found on PATH; a case that needs cluster truth cannot run")

    def get(self, kind: str, name: str, namespace: str) -> Optional[Dict[str, Any]]:
        out = self._run(
            "kubectl", "get", resource(kind), name, "-n", namespace, "-o", "json",
        )
        if out is None:
            return None
        try:
            return json.loads(out)
        except json.JSONDecodeError as e:
            raise ClusterError("kubectl get %s/%s returned non-JSON: %s" % (kind, name, e))

    def list(self, kind: str, namespace: str) -> List[Dict[str, Any]]:
        out = self._run("kubectl", "get", resource(kind), "-n", namespace, "-o", "json")
        data = json.loads(out or "null")
        if data is None:
            return []
        return data.get("items", [])

    def apply(self, obj: Dict[str, Any], server_side: bool = False) -> Dict[str, Any]:
        rendered = json.dumps(obj)
        extra = ["--server-side"] if server_side else []
        out = self._run("kubectl", "apply", *extra, "-f", "-", input_text=rendered)
        return {"stdout": out or ""}

    def exec_in_pod(self, pod: str, namespace: str, command: List[str],
                    container: Optional[str] = None) -> str:
        args = ["kubectl", "exec", pod, "-n", namespace]
        if container:
            args += ["-c", container]
        args += ["--"] + command
        return self._run(*args, input_text=None, allow_fail=False) or ""

    def pod_for_job(self, job_pod_name: str, namespace: str) -> Optional[str]:
        """Return the live worker pod name, or None if absent."""
        out = self._run("kubectl", "get", "pod", job_pod_name, "-n", namespace, "-o", "json", allow_fail=True)
        if out is None:
            return None
        return job_pod_name

    def agent_server_pod(self, agent: str, namespace: str) -> tuple:
        """The Agent's server (executor) pod as (pod_name, container_name).

        Job worktrees live in the Agent server Deployment pod, not in the
        Job's submit pod (status.podName). The server pod is labelled
        app.kubernetes.io/component=server + app.kubernetes.io/instance=<agent>
        + kubeadp.io/agent=<agent>; the executor container is "kubeadp-agent".
        """
        out = self._run(
            "kubectl", "get", "pod", "-n", namespace,
            "-l", "app.kubernetes.io/component=server,app.kubernetes.io/instance=%s,kubeadp.io/agent=%s" % (agent, agent),
            "-o", "json", allow_fail=True,
        )
        if out is None:
            raise ClusterError("no server pod found for agent %s in %s" % (agent, namespace))
        items = (json.loads(out) or {}).get("items", []) or []
        for pod in items:
            if (pod.get("status") or {}).get("phase") != "Running":
                continue
            for cond in (pod.get("status") or {}).get("conditions", []) or []:
                if cond.get("type") == "Ready" and cond.get("status") == "True":
                    return (pod["metadata"]["name"], "kubeadp-agent")
        raise ClusterError("no ready server pod for agent %s in %s (pods: %d)"
                           % (agent, namespace, len(items)))

    def _exists(self, kind: str, name: str, namespace: str) -> bool:
        out = self._run("kubectl", "get", resource(kind), name, "-n", namespace,
                        "-o", "name", allow_fail=True)
        return out is not None and out.strip() != ""

    def provision_agent(self, namespace: str, agent: str, engine: str,
                        mocks_dir: str) -> str:
        """Make the run self-contained: ensure the namespace + the mock-engine
        delivery (ConfigMap, ServiceAccount, RBAC) and one Agent for `engine`
        that runs the mock binaries, all via product features. Idempotent.
        Returns the Agent name the Job should set in spec.agentRef.

        Not exercised against a live cluster in this release (the suite's gate
        is --fake + --self-proof); correct-by-construction against the Agent
        CRD and deploy/local-dev/agent.yaml.
        """
        self.claim_namespace(namespace)
        # One ConfigMap per file keeps every upload small (some API paths drop
        # large request bodies); server-side apply avoids doubling the size.
        sources = []
        for fn in MOCK_FILES:
            cm = "%s-%s" % (MOCK_CONFIGMAP, re.sub(r"[^a-z0-9]", "-", fn.lower()))
            sources.append({"configMap": {"name": cm}})
            if self._exists("configmap", cm, namespace):
                continue
            with open(os.path.join(mocks_dir, fn), "r", encoding="utf-8") as f:
                data = {fn: f.read()}
            self.apply({"apiVersion": "v1", "kind": "ConfigMap",
                        "metadata": {"name": cm, "namespace": namespace},
                        "data": data}, server_side=True)
        self.apply({"apiVersion": "v1", "kind": "ServiceAccount",
                    "metadata": {"name": MOCK_SERVICEACCOUNT, "namespace": namespace}})
        self.apply({
            "apiVersion": "rbac.authorization.k8s.io/v1", "kind": "Role",
            "metadata": {"name": MOCK_SERVICEACCOUNT, "namespace": namespace},
            "rules": [{"apiGroups": ["kubeadp.io"], "resources": ["jobs"],
                       "verbs": ["get"]}],
        })
        self.apply({
            "apiVersion": "rbac.authorization.k8s.io/v1", "kind": "RoleBinding",
            "metadata": {"name": MOCK_SERVICEACCOUNT, "namespace": namespace},
            "roleRef": {"apiGroup": "rbac.authorization.k8s.io", "kind": "Role",
                        "name": MOCK_SERVICEACCOUNT},
            "subjects": [{"kind": "ServiceAccount", "name": MOCK_SERVICEACCOUNT,
                          "namespace": namespace}],
        })
        name = real_agent_name(agent, engine)
        self.apply({
            "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent",
            "metadata": {"name": name, "namespace": namespace},
            "spec": {
                **agent_image(),
                "engine": engine,
                "workspaceDir": "/workspace",
                "serviceAccountName": MOCK_SERVICEACCOUNT,
                "podSpec": {
                    "extraEnv": [
                        {"name": "AGENT_RUN_AGY_PATH", "value": MOCK_MOUNT + "/agy"},
                        {"name": "AGENT_RUN_CLAUDE_PATH", "value": MOCK_MOUNT + "/claude"},
                        {"name": "AGENT_RUN_OPENCODE_PATH", "value": MOCK_MOUNT + "/opencode"},
                    ],
                    "extraVolumeMounts": [{"name": "mocks", "mountPath": MOCK_MOUNT}],
                    # 0o755: the engine binaries must be executable
                    "extraVolumes": [{"name": "mocks",
                                      "projected": {"defaultMode": 0o755, "sources": sources}}],
                },
            },
        })
        self.wait_agent_ready(name, namespace)
        return name

    def wait_agent_ready(self, agent: str, namespace: str, timeout: float = 600.0) -> None:
        """Wait for the Agent server to roll out, so that a first image pull
        does not count against the time a case gives its Job."""
        deadline = time.time() + timeout
        while self._run("kubectl", "rollout", "status", "deployment/%s-server" % agent,
                        "-n", namespace, "--timeout=60s", allow_fail=True) is None:
            if time.time() > deadline:
                raise ClusterError("Agent %s did not become ready in %ds" % (agent, timeout))
            time.sleep(5)

    def delete_job(self, name: str, namespace: str) -> None:
        self._run("kubectl", "delete", resource("job"), name, "-n", namespace,
                  "--ignore-not-found", "--wait=false", allow_fail=True)

    def namespace_state(self, namespace: str) -> str:
        """"absent", "owned" (created by a run) or "foreign"."""
        out = self._run("kubectl", "get", "namespace", namespace,
                        "--ignore-not-found", "-o", "json")
        if not out or not out.strip():
            return "absent"
        labels = json.loads(out).get("metadata", {}).get("labels") or {}
        return "owned" if labels.get(OWNER_LABEL) == "true" else "foreign"

    def claim_namespace(self, namespace: str) -> None:
        """Create the run's namespace, or reuse one an earlier run created.
        A namespace that exists without the label is never touched."""
        state = self.namespace_state(namespace)
        if state == "foreign":
            raise ClusterError("namespace %s exists and was not created by this suite "
                               "(label %s missing); choose another --namespace" % (namespace, OWNER_LABEL))
        if state == "absent":
            # create, not apply: losing a race must fail instead of adopting
            self._run("kubectl", "create", "-f", "-", input_text=json.dumps(
                {"apiVersion": "v1", "kind": "Namespace",
                 "metadata": {"name": namespace, "labels": {OWNER_LABEL: "true"}}}))

    def teardown(self, namespace: str) -> None:
        """Delete the run's namespace (cascades to everything created in it),
        only when a run of this suite created it."""
        if self.namespace_state(namespace) != "owned":
            return
        self._run("kubectl", "delete", "namespace", namespace,
                  "--ignore-not-found", "true", allow_fail=True)

    def create_job(self, name: str, namespace: str, spec: Dict[str, Any],
                   scenario: str, engine: str, prompt: str,
                   timeout_s: float = 180.0,
                   max_runtime: Optional[float] = None) -> Dict[str, Any]:
        """Apply a Job CR and poll until it reaches a terminal phase.

        Real mode is self-contained: the runner provisions the mock-engine
        Agents via Cluster.provision_agent before any Job is created, so the
        scenario named in the prompt executes against the mock binaries.
        """
        import time

        spec = dict(spec)
        if max_runtime is not None and not spec.get("timeout"):
            spec["timeout"] = duration_str(max_runtime)
        obj = {
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "Job",
            "metadata": {"name": name, "namespace": namespace},
            "spec": spec,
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

    def __init__(self, cluster: Cluster, pod: str, namespace: str, workdir: str,
                 workspace_root: str = "", container: str = "") -> None:
        self.cluster = cluster
        self.pod = pod
        self.namespace = namespace
        self.workdir = workdir
        self.container = container
        # Project checkouts live at <workspace_root>/projects/<name>, OUTSIDE
        # the per-job worktree; "projects/..." paths resolve there.
        self.workspace_root = workspace_root.rstrip("/") if workspace_root else ""

    def _exec(self, command: List[str]) -> str:
        return self.cluster.exec_in_pod(self.pod, self.namespace, command, self.container or None)

    def read(self, rel: str) -> str:
        return self._exec(["cat", self._path(rel)])

    def exists(self, rel: str) -> bool:
        # an absent file is an answer, not a failed exec
        return self._exec(["sh", "-c", "if test -f '%s'; then echo present; else echo absent; fi"
                           % self._path(rel)]).strip() == "present"

    def list_dir(self, rel: str = ".") -> List[str]:
        out = self._exec(["sh", "-c", "cd '%s' && ls -1" % self._path(rel)])
        return [l for l in out.splitlines() if l.strip()]

    def _path(self, rel: str) -> str:
        rel = rel.lstrip("/")
        if rel.startswith("projects/") and self.workspace_root:
            return self.workspace_root + "/" + rel
        return self.workdir.rstrip("/") + "/" + rel


def scenario_expected(scenario: str, scenarios: Dict[str, Any]) -> Dict[str, Any]:
    """What the scripted model was told to do — the third independent source."""
    if scenario not in scenarios:
        raise ClusterError("unknown scenario %r in scenario_expected" % scenario)
    return scenarios[scenario]


def job_spec_agent(job: Dict[str, Any]) -> str:
    """spec.agentRef/templateRef are OBJECTS ({name}); return the name."""
    spec = job.get("spec", {}) or {}
    for key in ("agentRef", "templateRef"):
        ref = spec.get(key)
        if isinstance(ref, dict) and ref.get("name"):
            return ref["name"]
        if isinstance(ref, str) and ref:
            return ref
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
