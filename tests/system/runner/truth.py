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
import sys
import time
from pathlib import Path
from typing import Any, Dict, List, Optional

import yaml

_SYSTEM_DIR = os.path.normpath(os.path.join(os.path.dirname(os.path.abspath(__file__)), ".."))
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from lib.wait import poll_until

# Real-mode mock delivery (product features only, no test-only switches). The
# three mock engine scripts + their shared helpers are carried to the worker
# pod as a ConfigMap -- one key per file, each well under the 1MiB per-key cap
# ("pieces small enough for slow API connections") -- mounted at /mocks, and
# the worker is pointed at them via AGENT_RUN_*_PATH (the environment always
# wins over the operator-rendered config.toml, which never sets the *_path
# keys). See Cluster.provision_agent.
MOCK_ENGINES = ["antigravity", "claude-code", "opencode"]
MOCK_FILES = ["antigravity", "claude-code", "opencode", "common.py", "scenarios.py", "cli_matrix.py"]
MOCK_CONFIGMAP = "sys-mock-engines"
MOCK_MOUNT = "/mocks"
# The mock engines are Python and the agent image has none: the interpreter
# comes from an image volume, under /usr so that a job sees it too.
PYTHON_IMAGE = "docker.io/library/python:3.13-slim-bookworm"
PYTHON_MOUNT = "/usr/local/mock-python"
# The first line stays short: gVisor cuts it after 128 characters. The second one
# starts the interpreter for sh and is a string without effect for Python.
MOCK_SHEBANG = ("#!/bin/sh\n"
                "'exec' 'env' 'LD_LIBRARY_PATH={0}/lib' 'PYTHONHOME={0}' 'PYTHONDONTWRITEBYTECODE=1' "
                "'{0}/bin/python3' \"$0\" \"$@\""
                .format(PYTHON_MOUNT + "/usr/local"))
MOCK_VOLUME_MOUNTS = [{"name": "mocks", "mountPath": MOCK_MOUNT},
                      {"name": "python", "mountPath": PYTHON_MOUNT, "readOnly": True}]


def mock_volumes(sources: list) -> list:
    return [{"name": "mocks", "projected": {"defaultMode": 0o755, "sources": sources}},
            {"name": "python", "image": {"reference": PYTHON_IMAGE, "pullPolicy": "IfNotPresent"}}]


def mock_file(path: str) -> str:
    """The text of a mock as the pod runs it."""
    with open(path, "r", encoding="utf-8") as f:
        return f.read().replace("#!/usr/bin/env python3", MOCK_SHEBANG, 1)

# Only a namespace carrying this label was created by a run and may be reused
# or deleted by one.
OWNER_LABEL = "kubeadp.io/system-test"


def agent_image() -> Dict[str, str]:
    """KUBEADP_AGENT_IMAGE selects the agent image under test; unset uses the
    operator's default."""
    spec: Dict[str, str] = {}
    if os.environ.get("KUBEADP_AGENT_IMAGE"):
        spec["kubeadpImage"] = os.environ["KUBEADP_AGENT_IMAGE"]
    return spec


# The mock-engine scripts, relative to this file (Cluster.create_agent provisions
# with these when a case creates a self-contained agent before any Job).
_MOCKS_DIR = os.path.normpath(os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "mocks"))


def duration_str(seconds: float) -> str:
    """A k8s/Go duration string for a number of seconds (Job.spec.timeout)."""
    return "%ds" % max(1, int(round(float(seconds))))


# Kinds of this product, always asked for with their group: "job" and
# "cronjob" alone name the built-in batch resources.
_OWN_KINDS = {"job": "jobs", "cronjob": "cronjobs", "agent": "agents",
              "agenttemplate": "agenttemplates", "agentsession": "agentsessions",
              "project": "projects", "team": "teams", "kubeadpconfig": "kubeadpconfigs",
              "a2apolicy": "a2apolicies"}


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


def agent_sa_name(agent_name: str) -> str:
    """The operator-managed per-Agent ServiceAccount name for an Agent
    (mirrors internal/a2a AgentSAName): kubeadp-agent-<name>, truncated with
    an 8-hex SHA-256 suffix when the name would exceed the 63-char limit."""
    import hashlib as _hashlib

    prefix = "kubeadp-agent-"
    full = prefix + (agent_name or "")
    if len(full) <= 63:
        return full
    suffix = "-" + _hashlib.sha256(full.encode("utf-8")).hexdigest()[:8]
    keep = max(63 - len(suffix), len(prefix))
    return full[:keep].rstrip("-") + suffix


def mock_agent_resources() -> Dict[str, Any]:
    """Small limits for Agents that only run mock engines, so a run fits a
    namespace or cluster memory quota. A case may set its own."""
    return {"requests": {"cpu": "50m", "memory": "128Mi"},
            "limits": {"cpu": "500m", "memory": "1Gi"}}


# The Project of Agents and Jobs of cases that do not care about projects.
DEFAULT_PROJECT = "mock-project"
# Every job and session names its model; the mock programs accept any.
DEFAULT_MODEL = "mock-model-a"
# The pod runtime of the gvisor pass: with --runtime gvisor the runner sets
# Cluster.runtime to this and every object with a podSpec that the runner
# applies then runs on it, so the pass proves the product on the second
# runtime production uses.
RUNTIME_CLASS_NAME = "gvisor"


def with_runtime(obj: Dict[str, Any], runtime: str) -> Dict[str, Any]:
    """Set spec.podSpec.runtimeClassName on `obj` unless the object already
    carries an explicit value.

    This is the ONE place a non-default pass puts its runtime onto the
    cluster: the runner's shared agents and every object a case applies
    itself go through Cluster.apply, so they all run on the pass's runtime.
    A value the object (or the case, through it) chose always wins --
    setdefault, never overwrite -- and a case that manages the runtime
    itself (template or cluster-default propagation) pins it off entirely
    (SurfaceRecorder.pin_runtime)."""
    spec = (obj or {}).get("spec")
    if isinstance(spec, dict):
        pod_spec = spec.get("podSpec")
        if isinstance(pod_spec, dict):
            pod_spec.setdefault("runtimeClassName", runtime)
    return obj


def engine_prompts(env, job: dict) -> List[str]:
    """The full prompts the engine of ``job`` received, read back from the mock
    engine's stand-in record -- the faithful record of what the product delivered
    to the run (tests/system/mocks/common.py record_prompt), one
    ``{"prompt": ...}`` line per launch. An independent source of truth for the
    message/retry/resume actions: the engine got the text, not just that the
    route answered. The record's location is the single line below; when the
    mock moves it out of the run's worktree to $HOME/.kubeadp-mock, only that
    line changes."""
    fs = env.pod_fs(job)  # location: the job's worktree
    raw = ""
    for _ in range(15):
        if fs.exists(".engine.messages.jsonl"):
            raw = fs.read(".engine.messages.jsonl")
            if (raw or "").strip():
                break
        time.sleep(1.0)
    prompts: List[str] = []
    for line in (raw or "").splitlines():
        if not line.strip():
            continue
        try:
            prompts.append(json.loads(line).get("prompt") or "")
        except ValueError:
            continue
    return prompts


class Cluster:
    """kubectl-backed truth. All calls raise ClusterError on failure."""

    def __init__(self) -> None:
        if shutil.which("kubectl") is None:
            raise ClusterError("kubectl not found on PATH; a case that needs cluster truth cannot run")
        # Per-namespace records of the Agents / Projects a run created, so the
        # runner can delete them after a case passes (the test cluster has a
        # pod quota; an Agent owns a server Deployment pod).
        self._agents: Dict[str, List[str]] = {}
        self._projects: Dict[str, List[str]] = {}
        # The pod runtime this pass runs on: "default" (never injected) or a
        # RuntimeClass name; the runner sets it per pass before cases run.
        self.runtime = "default"

    def get(self, kind: str, name: str, namespace: str) -> Optional[Dict[str, Any]]:
        try:
            out = self._run(
                "kubectl", "get", resource(kind), name, "-n", namespace, "-o", "json",
            )
        except ClusterError as e:
            # A missing object is the documented None result (the fake
            # Cluster.get returns None too); any other kubectl failure still
            # raises.
            if "NotFound" in str(e):
                return None
            raise
        if out is None:
            return None
        try:
            return json.loads(out)
        except json.JSONDecodeError as e:
            raise ClusterError("kubectl get %s/%s returned non-JSON: %s" % (kind, name, e))

    def runtime_class(self, name: str) -> Optional[Dict[str, Any]]:
        """A cluster-scoped RuntimeClass by name, None when it is absent.

        The runner calls this before a non-default pass: a pass whose
        RuntimeClass the cluster does not have must end with an error,
        never with a silent pass of cases that never ran on that runtime."""
        try:
            out = self._run("kubectl", "get", "runtimeclass", name, "-o", "json")
        except ClusterError as e:
            if "NotFound" in str(e):
                return None
            raise
        return json.loads(out or "null")

    def list(self, kind: str, namespace: str) -> List[Dict[str, Any]]:
        out = self._run("kubectl", "get", resource(kind), "-n", namespace, "-o", "json")
        data = json.loads(out or "null")
        if data is None:
            return []
        return data.get("items", [])

    def apply(self, obj: Dict[str, Any], server_side: bool = False) -> Dict[str, Any]:
        # The non-default pass: every applied object with a podSpec runs on
        # the pass's runtime (one place, so runner agents and case objects
        # share it), unless the case manages the runtime itself.
        rec = getattr(self, "surface_recorder", None)
        if (getattr(self, "runtime", "default") or "default") != "default" \
                and not (rec is not None and rec.runtime_pinned):
            with_runtime(obj, self.runtime)
        rendered = json.dumps(obj)
        extra = ["--server-side"] if server_side else []
        out = self._run("kubectl", "apply", *extra, "-f", "-", input_text=rendered)
        # Record only AFTER the API server accepted the object: what a case
        # merely applied lands in the 'applied' bucket, not in 'covered'.
        if rec is not None:
            rec.manifest(obj)
        return {"stdout": out or ""}

    def check(self, obj: Dict[str, Any]) -> tuple:
        """Validate `obj` against the API server WITHOUT storing it.

        Returns (rc, output) where rc 0 means the API server accepted the
        object and a refusal output carries the API server's message (the
        same schema + CEL evaluation a real apply would hit).
        """
        proc = subprocess.run(
            ["kubectl", "apply", "--dry-run=server", "-f", "-"],
            input=json.dumps(obj).encode(), capture_output=True,
        )
        return proc.returncode, (proc.stderr + proc.stdout).decode("utf-8", "replace")

    def check_create(self, obj: Dict[str, Any]) -> tuple:
        """Validate `obj` as a NEW object against the API server WITHOUT
        storing it (create semantics: no merge with an existing object of
        the same name, so required fields the stored object already carries
        are still refused)."""
        proc = subprocess.run(
            ["kubectl", "create", "--dry-run=server", "-f", "-"],
            input=json.dumps(obj).encode(), capture_output=True,
        )
        return proc.returncode, (proc.stderr + proc.stdout).decode("utf-8", "replace")

    def check_create_object(self, obj: Dict[str, Any]) -> tuple:
        """Validate `obj` as a NEW object against the API server WITHOUT
        storing it, and return the object the server WOULD create: (rc,
        defaulted_object). The server-side dry run applies the defaults the
        API server fills in, so the returned object carries them; a product
        that leaves a default out returns it missing. The object is None when
        the dry run is refused (rc != 0)."""
        proc = subprocess.run(
            ["kubectl", "create", "--dry-run=server", "-o", "json", "-f", "-"],
            input=json.dumps(obj).encode(), capture_output=True,
        )
        out = proc.stdout.decode("utf-8", "replace")
        if proc.returncode != 0:
            return proc.returncode, None
        return 0, json.loads(out)

    def check_replace(self, obj: Dict[str, Any]) -> tuple:
        """Validate `obj` as a full replacement of an existing object WITHOUT
        storing it (`kubectl replace --dry-run=server`). Used for singleton
        CRDs such as KubeadpConfig `cluster` whose name already exists."""
        proc = subprocess.run(
            ["kubectl", "replace", "--dry-run=server", "-f", "-"],
            input=json.dumps(obj).encode(), capture_output=True,
        )
        return proc.returncode, (proc.stderr + proc.stdout).decode("utf-8", "replace")

    def check_replace_object(self, obj: Dict[str, Any]) -> tuple:
        """Validate `obj` via `kubectl replace --dry-run=server -o json` and
        return `(rc, defaulted_object)` without modifying the stored object."""
        proc = subprocess.run(
            ["kubectl", "replace", "--dry-run=server", "-o", "json", "-f", "-"],
            input=json.dumps(obj).encode(), capture_output=True,
        )
        out = proc.stdout.decode("utf-8", "replace")
        if proc.returncode != 0:
            return proc.returncode, None
        return 0, json.loads(out)

    def delete_kind(self, kind: str, name: str, namespace: str,
                    wait: bool = True) -> None:
        # wait=False issues the delete (setting the deletionTimestamp) and
        # returns without waiting for the object to disappear: a deletion a
        # finalizer blocks would hang the call otherwise.
        extra = [] if wait else ["--wait=false"]
        self._run(
            "kubectl", "delete", resource(kind), name, "-n", namespace,
            "--ignore-not-found", *extra, allow_fail=True,
        )

    def exec_in_pod(self, pod: str, namespace: str, command: List[str],
                    container: Optional[str] = None) -> str:
        args = ["kubectl", "exec", pod, "-n", namespace]
        if container:
            args += ["-c", container]
        args += ["--"] + command
        return self._run(*args, input_text=None, allow_fail=False) or ""

    def cut_off(self, pod: str, namespace: str) -> None:
        """Nobody reaches the pod any more; the pod itself stays healthy.

        A stop signal does not do this: the kernel ignores it for process 1
        when it comes from inside the container."""
        labels = ((self.get("pod", pod, namespace) or {}).get("metadata") or {}).get("labels") or {}
        self.apply({
            "apiVersion": "networking.k8s.io/v1", "kind": "NetworkPolicy",
            "metadata": {"name": self._cut_name(pod), "namespace": namespace},
            "spec": {"podSelector": {"matchLabels": {"kubeadp.io/agent": labels["kubeadp.io/agent"]}},
                     "policyTypes": ["Ingress"]},
        })

    def reconnect(self, pod: str, namespace: str) -> None:
        """Undo cut_off."""
        self._run("kubectl", "delete", "networkpolicy", self._cut_name(pod),
                  "-n", namespace, "--ignore-not-found")

    @staticmethod
    def _cut_name(pod: str) -> str:
        return ("cut-off-" + pod)[:63].rstrip("-.")

    def pod_for_job(self, job_pod_name: str, namespace: str) -> Optional[str]:
        """Return the live worker pod name, or None if absent."""
        out = self._run("kubectl", "get", "pod", job_pod_name, "-n", namespace, "-o", "json", allow_fail=True)
        if out is None:
            return None
        return job_pod_name

    def deployment_pod(self, namespace: str, deployment: str) -> Optional[str]:
        """The first live pod of a deployment (None when there is none)."""
        dep = self._run("kubectl", "get", "deployment", deployment, "-n", namespace,
                        "-o", "json", allow_fail=True)
        if not dep or not dep.strip():
            return None
        sel = ((json.loads(dep).get("spec") or {}).get("selector") or {}).get("matchLabels") or {}
        if not sel:
            return None
        args = ["kubectl", "get", "pod", "-n", namespace, "-o", "json"]
        for k, v in sorted(sel.items()):
            args += ["-l", "%s=%s" % (k, v)]
        out = self._run(*args, allow_fail=True)
        items = (json.loads(out or "null") or {}).get("items") or []
        for item in items:
            name = ((item.get("metadata") or {}).get("name") or "")
            if name:
                return name
        return None

    def pod_memory_mb(self, pod: str, namespace: str) -> Optional[float]:
        """The pod's cgroup memory in MiB, read from inside the container
        (cgroup v2 memory.current, v1 memory.usage_in_bytes); None when the
        file is not readable, so the case can fail loudly instead of guessing."""
        for path in ("/sys/fs/cgroup/memory.current",
                     "/sys/fs/cgroup/memory.usage_in_bytes"):
            p = subprocess.run(
                ["kubectl", "exec", pod, "-n", namespace, "--", "cat", path],
                capture_output=True, timeout=60,
            )
            out = (p.stdout or b"").decode("utf-8", "replace").strip()
            if p.returncode == 0 and out.isdigit():
                return int(out) / (1024.0 * 1024.0)
        return None

    def agent_server_pod(self, agent: str, namespace: str) -> tuple:
        """The Agent's server (executor) pod as (pod_name, container_name).

        Job worktrees live in the Agent server Deployment pod, which is labelled
        app.kubernetes.io/component=server + app.kubernetes.io/instance=<agent>
        + kubeadp.io/agent=<agent>; the server container is "kubeadp-agent".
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
            # A pod being replaced by a rollout still reads Running and Ready.
            if (pod.get("metadata") or {}).get("deletionTimestamp"):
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

    def _ensure_team(self, namespace: str, name: str = "journeys") -> str:
        """Ensure a Team exists in `namespace` so Agent.spec.teamRef is valid."""
        self.apply({
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "Team",
            "metadata": {"name": name, "namespace": namespace},
            "spec": {},
        })
        return name

    def _ensure_project(self, namespace: str, name: str = DEFAULT_PROJECT) -> str:
        """Ensure the Project of Agents that name none exists in `namespace`.
        It lists no repository: its jobs run in an empty one of the same name."""
        if not self._exists("project", name, namespace):
            self.apply({
                "apiVersion": "kubeadp.io/v1alpha1",
                "kind": "Project",
                "metadata": {"name": name, "namespace": namespace},
                "spec": {},
            })
        return name

    def provision_agent(self, namespace: str, agent: str, engine: str,
                        mocks_dir: str) -> str:
        """Make the run self-contained: ensure the namespace + the mock-engine
        delivery (ConfigMap, RBAC) and one Agent for `engine`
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
            data = {fn: mock_file(os.path.join(mocks_dir, fn))}
            self.apply({"apiVersion": "v1", "kind": "ConfigMap",
                        "metadata": {"name": cm, "namespace": namespace},
                        "data": data}, server_side=True)
        # The operator always creates the per-Agent ServiceAccount
        # (kubeadp-agent-<name>); extra rights are bound to it with a Role.
        sa = agent_sa_name(real_agent_name(agent, engine))
        self.apply({
            "apiVersion": "rbac.authorization.k8s.io/v1", "kind": "Role",
            "metadata": {"name": sa, "namespace": namespace},
            "rules": [{"apiGroups": ["kubeadp.io"], "resources": ["jobs"],
                       "verbs": ["get"]}],
        })
        self.apply({
            "apiVersion": "rbac.authorization.k8s.io/v1", "kind": "RoleBinding",
            "metadata": {"name": sa, "namespace": namespace},
            "roleRef": {"apiGroup": "rbac.authorization.k8s.io", "kind": "Role",
                        "name": sa},
            "subjects": [{"kind": "ServiceAccount", "name": sa,
                          "namespace": namespace}],
        })
        team_name = self._ensure_team(namespace)
        project_name = self._ensure_project(namespace)
        name = real_agent_name(agent, engine)
        self.apply({
            "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent",
            "metadata": {"name": name, "namespace": namespace},
            "spec": {
                **agent_image(),
                "engine": engine,
                "teamRef": {"name": team_name},
                "projects": [{"name": project_name}],
                "workspaceDir": "/workspace",
                # Small volumes: the shared agents live for the whole run and
                # the product's 10Gi workspace default would starve the test
                # cluster's storage (see create_agent).
                "persistence": {
                    "sessions": {"size": "1Gi"},
                    "workspace": {"size": "1Gi"},
                },
                "podSpec": {
                    "extraEnv": [
                        {"name": "AGENT_RUN_ANTIGRAVITY_PATH", "value": MOCK_MOUNT + "/antigravity"},
                        {"name": "AGENT_RUN_CLAUDE_CODE_PATH", "value": MOCK_MOUNT + "/claude-code"},
                        {"name": "AGENT_RUN_OPENCODE_PATH", "value": MOCK_MOUNT + "/opencode"},
                    ],
                    "extraVolumeMounts": MOCK_VOLUME_MOUNTS,
                    "resources": mock_agent_resources(),
                    # 0o755: the engine binaries must be executable
                    "extraVolumes": mock_volumes(sources),
                },
            },
        })
        self.wait_agent_ready(name, namespace)
        return name

    def wait_agent_ready(self, agent: str, namespace: str, timeout: float = 240.0) -> None:
        """Wait for the Agent controller to observe the latest generation and
        for the Agent server Deployment to roll out."""
        deadline = time.monotonic() + timeout

        def _gen_observed() -> bool:
            obj = self.get("agent", agent, namespace) or {}
            gen = obj.get("metadata", {}).get("generation") or 0
            obs = obj.get("status", {}).get("observedGeneration") or 0
            return obs >= gen and gen > 0

        try:
            poll_until(
                _gen_observed,
                timeout=timeout,
                interval=2.0,
                desc=f"Agent {agent} generation observed",
            )
        except TimeoutError as exc:
            raise ClusterError("Agent %s generation was not observed in %ds" % (agent, timeout)) from exc

        remaining = max(1.0, deadline - time.monotonic())
        try:
            poll_until(
                lambda: self._run(
                    "kubectl", "rollout", "status", "deployment/%s-server" % agent,
                    "-n", namespace, "--timeout=60s", allow_fail=True,
                ) is not None,
                timeout=remaining,
                interval=5.0,
                desc=f"Agent {agent} deployment rollout",
            )
        except TimeoutError as exc:
            raise ClusterError("Agent %s did not become ready in %ds" % (agent, timeout)) from exc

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
                    max_runtime: Optional[float] = None,
                    wait_terminal: bool = True) -> Dict[str, Any]:
        """Apply a Job CR and poll until it reaches a terminal phase (or, with
        ``wait_terminal=False``, until it first runs).

        Real mode is self-contained: the runner provisions the mock-engine
        Agents via Cluster.provision_agent before any Job is created, so the
        scenario named in the prompt executes against the mock binaries.

        ``wait_terminal`` defaults True: the Job runs to Completed/Failed. A case
        that must act on a job that STAYS Running (the scripted mock holds the
        engine process alive until the case stops/kills it) passes
        ``wait_terminal=False``; the call then returns as soon as the Job is
        Running (or Queued->Running) rather than blocking for the timeout, which
        a holding job would otherwise hit.
        """
        import time

        spec = dict(spec)
        if max_runtime is not None and not spec.get("timeout"):
            spec["timeout"] = duration_str(max_runtime)
        # The agent refuses a job without a prompt: one that names neither a
        # description nor contexts runs the scenario it was asked for.
        if not spec.get("description") and not spec.get("contexts"):
            spec["description"] = ("scenario:%s %s" % (scenario, prompt)).strip()
        obj = {
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "Job",
            "metadata": {"name": name, "namespace": namespace},
            "spec": spec,
        }
        self.apply(obj)
        deadline = time.time() + timeout_s
        job: Optional[Dict[str, Any]] = None
        last_job: List[Optional[Dict[str, Any]]] = [None]

        def _ready_phase() -> Optional[Dict[str, Any]]:
            job = self.get("job", name, namespace)
            last_job[0] = job
            phase = ((job or {}).get("status") or {}).get("phase", "")
            if wait_terminal:
                if phase in ("Completed", "Failed"):
                    return job or {}
            elif phase in ("Completed", "Failed", "Running", "Queued") or (
                    phase == "Pending" and any(
                        (c or {}).get("type") == "QuotaWarning" and (c or {}).get("status") == "True"
                        for c in ((job or {}).get("status") or {}).get("conditions") or [])):
                # Return once the job is in a stable, observable state rather
                # than still being created/accepted. A holding job reports
                # Running (the case then acts on it); a job the Agent is at
                # capacity for reports Queued (the case observes the wait); a
                # holding job that finished on its own (a race with the case's
                # action) still returns: the case sees the real outcome.
                return job or {}
            return None

        try:
            return poll_until(
                _ready_phase,
                timeout=timeout_s,
                interval=2.0,
                desc=f"job {name} {'terminal' if wait_terminal else 'Running/Queued'}",
            )
        except TimeoutError as exc:
            st = (last_job[0] or {}).get("status") or {}
            last = st.get("phase")
            conds = "; ".join(
                "%s=%s/%s(%s)" % (c.get("type"), c.get("status"), c.get("reason"), c.get("message", ""))
                for c in (st.get("conditions") or [])
            )
            detail = "last: %r" % (last,) + (" conditions=[%s]" % conds if conds else "")
            if wait_terminal:
                raise ClusterError("job %s did not reach a terminal phase in %ds (%s)"
                                   % (name, int(timeout_s), detail)) from exc
            raise ClusterError("job %s did not reach Running/Queued in %ds (%s)"
                               % (name, int(timeout_s), detail)) from exc

    # -- case-facing surface (J3-J11): the same operations the simulated
    #    cluster offers, driven only by product features (kubectl against the
    #    CRDs, the operator REST API, and exec into the Agent server pod).
    #    A situation the real product cannot produce raises ClusterError (a
    #    case error), never a silent pass.

    def list_labeled(self, kind: str, namespace: str, label_key: str,
                     label_value: str) -> List[Dict[str, Any]]:
        out = self._run("kubectl", "get", resource(kind), "-n", namespace,
                        "-l", "%s=%s" % (label_key, label_value), "-o", "json")
        data = json.loads(out or "null")
        return (data or {}).get("items", []) or []

    def put(self, obj: Dict[str, Any]) -> Dict[str, Any]:
        """Apply a full object (e.g. an AgentSession CR with a changed
        spec field); the API server drops any status the body carried.

        Server-assigned fields from a prior read are stripped: carrying
        metadata.resourceVersion into `kubectl apply` makes the computed
        patch conflict with a concurrent controller write that bumps the
        version between the read and the apply (Error from server (Conflict)).
        """
        o = {k: v for k, v in (obj or {}).items() if k != "status"}
        meta = dict(o.get("metadata") or {})
        for f in ("resourceVersion", "uid", "generation", "creationTimestamp",
                  "managedFields", "selfLink", "deletionTimestamp",
                  "deletionGracePeriodSeconds", "ownerReferences"):
            meta.pop(f, None)
        o["metadata"] = meta
        return self.apply(o)

    def _terminating(self, kind: str, name: str, namespace: str) -> bool:
        obj = self.get(kind, name, namespace) or {}
        return bool((obj.get("metadata") or {}).get("deletionTimestamp"))

    def create_agent(self, name: str, namespace: str, spec: Dict[str, Any],
                     wait_ready: bool = True) -> Dict[str, Any]:
        """Provision (or re-configure) an Agent the case names by its literal
        name, self-contained like provision_agent: the mock-engine delivery
        (ConfigMap, RBAC) is ensured and the Agent runs the mock binaries.
        A Job on this Agent must name it; the Job's engine picks the mock.
        wait_ready=False leaves a deliberately not-ready Agent as it is and
        returns right after the apply (a case that wants a broken Agent).

        The case's spec (engine, role, maxConcurrentJobs, quota, persistence,
        projects, podSpec, ...) is merged with the mock wiring and the per-run
        image. Re-applying is idempotent."""
        spec = dict(spec or {})
        # a case that does not care runs its Agent on the engine under test
        spec.setdefault("engine", getattr(self, "engine", "opencode"))
        # The product always creates both PVCs and sizes them 1Gi sessions +
        # 10Gi workspace by default (server_builder.go DefaultSessionPVCSize /
        # DefaultWorkspacePVCSize); a test cluster hosts only a handful of
        # volumes, so a case that does not name its own persistence asks for
        # 1 Gi volumes.
        spec.setdefault("persistence",
                        {"sessions": {"size": "1Gi"},
                         "workspace": {"size": "1Gi"}})
        self.claim_namespace(namespace)
        sources = []
        for fn in MOCK_FILES:
            cm = "%s-%s" % (MOCK_CONFIGMAP, re.sub(r"[^a-z0-9]", "-", fn.lower()))
            sources.append({"configMap": {"name": cm}})
            if self._exists("configmap", cm, namespace):
                continue
            self.apply({"apiVersion": "v1", "kind": "ConfigMap",
                            "metadata": {"name": cm, "namespace": namespace},
                            "data": {fn: mock_file(os.path.join(_MOCKS_DIR, fn))}}, server_side=True)
        # The operator always creates the per-Agent ServiceAccount
        # (kubeadp-agent-<name>); extra rights are bound to it with a Role.
        sa = agent_sa_name(name)
        self.apply({"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "Role",
                    "metadata": {"name": sa, "namespace": namespace},
                    "rules": [{"apiGroups": ["kubeadp.io"], "resources": ["jobs"],
                               "verbs": ["get"]}]})
        self.apply({"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "RoleBinding",
                    "metadata": {"name": sa, "namespace": namespace},
                    "roleRef": {"apiGroup": "rbac.authorization.k8s.io", "kind": "Role",
                                "name": sa},
                    "subjects": [{"kind": "ServiceAccount", "name": sa,
                                  "namespace": namespace}]})
        team_name = (spec.get("teamRef") or {}).get("name") or "journeys"
        self._ensure_team(namespace, team_name)
        if not spec.get("projects"):
            spec["projects"] = [{"name": self._ensure_project(namespace)}]
        agent = {
            "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent",
            "metadata": {"name": name, "namespace": namespace},
            "spec": {
                **agent_image(),
                "teamRef": {"name": team_name},
                "workspaceDir": "/workspace",
                "podSpec": {
                    "extraEnv": [
                        {"name": "AGENT_RUN_ANTIGRAVITY_PATH", "value": MOCK_MOUNT + "/antigravity"},
                        {"name": "AGENT_RUN_CLAUDE_CODE_PATH", "value": MOCK_MOUNT + "/claude-code"},
                        {"name": "AGENT_RUN_OPENCODE_PATH", "value": MOCK_MOUNT + "/opencode"},
                    ],
                    "extraVolumeMounts": MOCK_VOLUME_MOUNTS,
                    "resources": mock_agent_resources(),
                    "extraVolumes": mock_volumes(sources),
                },
            },
        }
        for key, value in spec.items():
            if key in ("podSpec",):
                merged = dict(agent["spec"].get("podSpec") or {})
                for pk, pv in (value or {}).items():
                    if pk in ("extraEnv", "extraVolumes") and isinstance(pv, list):
                        base = list(merged.get(pk) or [])
                        names = {x.get("name") for x in pv if isinstance(x, dict)}
                        merged[pk] = [x for x in base if not (isinstance(x, dict) and x.get("name") in names)] + list(pv)
                    elif pk == "extraVolumeMounts" and isinstance(pv, list):
                        base = list(merged.get(pk) or [])
                        paths = {x.get("mountPath") for x in pv if isinstance(x, dict)}
                        merged[pk] = [x for x in base if not (isinstance(x, dict) and x.get("mountPath") in paths)] + list(pv)
                    else:
                        merged[pk] = pv
                agent["spec"][key] = merged
            else:
                agent["spec"][key] = value
        if "sessions" in (spec.get("hosts") or ["jobs", "sessions"]):
            pod_spec = agent["spec"].setdefault("podSpec", {})
            extra_env = list(pod_spec.get("extraEnv") or [])
            if not any(e.get("name") == "PATH" for e in extra_env):
                extra_env.append({
                    "name": "PATH",
                    "value": MOCK_MOUNT + ":/tools:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
                })
            pod_spec["extraEnv"] = extra_env
        # The Agent of the case before may still be going under the same name.
        if self._terminating("agent", name, namespace):
            self._run("kubectl", "wait", "--for=delete", resource("agent") + "/" + name, "-n", namespace,
                      "--timeout=110s", allow_fail=True)
        self.apply(agent)
        if wait_ready:
            self.wait_agent_ready(name, namespace)
        self._agents.setdefault(namespace, [])
        if name not in self._agents[namespace]:
            self._agents[namespace].append(name)
        return self.get("agent", name, namespace) or agent

    def create_project(self, name: str, namespace: str, spec: Dict[str, Any]) -> Dict[str, Any]:
        """Apply a Project CR. The operator (or a repo-sync sidecar) checks the
        repos out; nothing here clones. The case asserts the resulting worker
        listing / pod filesystem, not this call's return."""
        obj = {"apiVersion": "kubeadp.io/v1alpha1", "kind": "Project",
               "metadata": {"name": name, "namespace": namespace},
               "spec": dict(spec or {})}
        self.apply(obj)
        self._projects.setdefault(namespace, [])
        if name not in self._projects[namespace]:
            self._projects[namespace].append(name)
        return self.get("project", name, namespace) or obj

    def default_disk(self, namespace: str) -> Dict[str, Any]:
        """The filesystem the worker mounts, via `df` in the Agent server pod of
        the namespace (pods of other namespaces may run on another node).
        Returns {total_bytes, used_bytes, available_bytes, used_percent}."""
        pods = self._run("kubectl", "get", "pod", "-n", namespace,
                         "-l", "app.kubernetes.io/component=server", "-o", "json",
                         allow_fail=True)
        items = (json.loads(pods or "null") or {}).get("items", []) or []
        for pod in items:
            if (pod.get("status") or {}).get("phase") != "Running":
                continue
            ns = pod["metadata"]["namespace"]
            out = self.exec_in_pod(pod["metadata"]["name"], ns,
                                   ["df", "-B1", "/workspace"])
            for line in (out or "").splitlines()[1:]:
                parts = line.split()
                if len(parts) >= 4 and parts[0].startswith("/"):
                    total, used, avail = int(parts[1]), int(parts[2]), int(parts[3])
                    used_pct = round(100.0 * used / total, 2) if total else 0.0
                    return {"total_bytes": total, "used_bytes": used,
                            "available_bytes": avail, "used_percent": used_pct}
        raise ClusterError("no Agent server pod available to read disk stats")

    def free_job(self, name: str, namespace: str) -> Dict[str, Any]:
        """Free a job's capacity slot the way the product does: stamp the
        user-stop annotation and wait for the controller to kill it (the
        Running job's terminal phase frees the slot)."""
        self._run("kubectl", "annotate", resource("job"), name, "-n", namespace,
                  "kubeadp.io/stop=true", "--overwrite")
        last_job: List[Optional[Dict[str, Any]]] = [None]

        def _done() -> Optional[Dict[str, Any]]:
            job = self.get("job", name, namespace)
            last_job[0] = job
            phase = ((job or {}).get("status") or {}).get("phase", "")
            return (job or {}) if phase in ("Completed", "Failed") else None

        try:
            return poll_until(_done, timeout=180.0, interval=2.0, desc=f"job {name} finish after stop")
        except TimeoutError as exc:
            raise ClusterError("job %s did not finish after stop in 180s (last: %r)"
                               % (name, ((last_job[0] or {}).get("status") or {}).get("phase"))) from exc

    def dequeue(self, namespace: str, agent: str) -> List[Dict[str, Any]]:
        """Wait for the controller to admit the agent's waiting Queued jobs
        FIFO (handleQueuedJob). Returns once no Queued jobs remain or the
        agent's Running count reaches spec.maxConcurrentJobs."""
        ag = self.get("agent", agent, namespace) or {}
        maxc = int(((ag.get("spec") or {}).get("maxConcurrentJobs")) or 0)
        admitted: List[Dict[str, Any]] = []

        def _dequeued() -> bool:
            jobs = self.list("job", namespace)
            agent_jobs = [j for j in jobs if job_spec_agent(j) == agent]
            waiting = [j for j in agent_jobs
                       if (j.get("status") or {}).get("phase") == "Queued"]
            running = [j for j in agent_jobs
                       if (j.get("status") or {}).get("phase") == "Running"]
            return not waiting or (maxc > 0 and len(running) >= maxc)

        try:
            poll_until(_dequeued, timeout=180.0, interval=2.0, desc=f"agent {agent} dequeue")
        except TimeoutError as exc:
            raise ClusterError("agent %s still has Queued jobs after 180s" % agent) from exc
        return admitted

    def promote_retry(self, job: Dict[str, Any]) -> Dict[str, Any]:
        """Wait for a held (ActionQueued) retry to be admitted and run: the
        controller re-runs it once capacity frees. Returns the job at its
        terminal phase with the ActionQueued condition cleared."""
        name = job["metadata"]["name"]
        ns = job["metadata"]["namespace"]

        def _promoted() -> Optional[Dict[str, Any]]:
            cur = self.get("job", name, ns) or job
            status = cur.get("status") or {}
            if status.get("phase") in ("Completed", "Failed"):
                conds = status.get("conditions") or []
                if not any((c or {}).get("type") == "ActionQueued" and (c or {}).get("status") == "True"
                           for c in conds):
                    return cur
            return None

        try:
            return poll_until(_promoted, timeout=180.0, interval=2.0, desc=f"retry on job {name}")
        except TimeoutError as exc:
            raise ClusterError("retry on job %s did not run in 180s" % name) from exc

    def wait_recorded_action(self, name: str, namespace: str, action_type: str,
                             action_id: Optional[str] = None,
                             timeout: float = 120.0) -> Optional[Dict[str, Any]]:
        """Wait for an action of `action_type` to be recorded in status.actions
        (and, when given, carrying `action_id`). The operator answers a POSTed
        action with 202 queued when the controller has not executed it within
        its short wait window (e.g. the Job's worker job id is not bound yet);
        the action is still appended to spec.actionRequests and the controller
        executes and records it on its next reconcile, so the recorded entry is
        the authoritative outcome. Returns the record, or None on timeout."""
        def _find_action() -> Optional[Dict[str, Any]]:
            job = self.get("job", name, namespace)
            for a in (job.get("status") or {}).get("actions") or []:
                if (a or {}).get("type") != action_type:
                    continue
                if action_id and (a or {}).get("id") != action_id:
                    continue
                return a
            return None

        try:
            return poll_until(
                _find_action,
                timeout=timeout,
                interval=2.0,
                desc=f"action {action_type} recorded on job {name}",
            )
        except TimeoutError:
            return None

    def restart_worker_job(self, name: str, namespace: str,
                           persist: bool = True) -> Dict[str, Any]:
        """Restart the Agent's server Deployment (the product's only worker
        restart) and wait for the controller's verdict on the job. Every Agent
        is persistent: the worker's job row survives the restart and the
        worker continues the interrupted job, never lost. `persist` only
        selects what this helper waits for: True waits for any Running
        state, False until the job runs on in the new worker or has ended."""
        job = self.get("job", name, namespace)
        if job is None:
            raise ClusterError("no such job %s" % name)
        agent = job_spec_agent(job)
        if not agent:
            raise ClusterError("job %s has no spec.agentRef; cannot restart its worker" % name)
        # The controller records the start id of the worker a moment after the
        # job runs; without it the new worker cannot be told from the old one.
        if (job.get("status") or {}).get("phase") == "Running":
            job = poll_until(
                lambda: (lambda j: j if job_worker(j).get("bootId") else None)(
                    self.get("job", name, namespace) or {}),
                timeout=90.0, interval=2.0, desc=f"job {name} worker start id")
        self._run("kubectl", "rollout", "restart", "deployment/%s-server" % agent,
                  "-n", namespace)
        self.wait_agent_ready(agent, namespace)
        last_cur: List[Dict[str, Any]] = [job]
        boot_before = job_worker(job).get("bootId")

        def _converged() -> Optional[Dict[str, Any]]:
            cur = self.get("job", name, namespace) or job
            cur["bootIdBefore"] = boot_before
            last_cur[0] = cur
            status = cur.get("status") or {}
            phase = status.get("phase", "")
            if persist and phase == "Running":
                return cur
            if not persist and (phase in ("Completed", "Failed")
                                or job_continued(cur)):
                return cur
            return None

        try:
            return poll_until(
                _converged,
                timeout=180.0,
                interval=2.0,
                desc=f"job {name} post-restart convergence",
            )
        except TimeoutError:
            return last_cur[0]

    def restart_controller(self) -> None:
        """Restart the operator controller Deployment. The API server is the
        source of truth, so a mid-run job keeps Running; the case verifies that
        nothing is marked lost. Raises if the controller Deployment cannot be
        found with the suite's identity (the controller namespace/name is not
        fixed, so it is discovered by label)."""
        out = self._run("kubectl", "get", "deployment", "-A",
                        "-l", "app.kubernetes.io/component=controller", "-o", "json",
                        allow_fail=True)
        items = (json.loads(out or "null") or {}).get("items", []) or []
        if not items:
            raise ClusterError("no controller Deployment found "
                               "(label app.kubernetes.io/component=controller); "
                               "set KUBEADP_CONTROLLER_DEPLOYMENT=<ns>/<name> to point at it")
        item = items[0]
        ns = item["metadata"]["namespace"]
        dep = item["metadata"]["name"]
        if os.environ.get("KUBEADP_CONTROLLER_DEPLOYMENT"):
            ns, _, dep = os.environ["KUBEADP_CONTROLLER_DEPLOYMENT"].partition("/")
        self._run("kubectl", "rollout", "restart", "deployment/%s" % dep, "-n", ns)
        self._run("kubectl", "rollout", "status", "deployment/%s" % dep, "-n", ns,
                  "--timeout=180s")

    def delete_pod(self, name: str, namespace: str) -> None:
        """Delete a pod (the load journey kills one agent server pod mid-run);
        the product's controller must replace it without container restarts."""
        self._run("kubectl", "delete", "pod", name, "-n", namespace,
                  "--ignore-not-found", "--wait=false")

    def server_ref(self) -> str:
        """The name of the operator server Deployment beside the controller, by its label."""
        out = self._run("kubectl", "get", "deployment", "-n", self.controller_ref()[0],
                        "-l", "app.kubernetes.io/component=server", "-o",
                        "jsonpath={.items[*].metadata.name}")
        names = (out or "").split()
        if len(names) != 1:
            raise ClusterError("expected one server Deployment, found %r" % names)
        return names[0]

    def controller_ref(self) -> tuple:
        """(namespace, name) of the operator controller Deployment, found by
        label; KUBEADP_CONTROLLER_DEPLOYMENT=<ns>/<name> overrides."""
        out = self._run("kubectl", "get", "deployment", "-A",
                        "-l", "app.kubernetes.io/component=controller", "-o", "json",
                        allow_fail=True)
        items = (json.loads(out or "null") or {}).get("items", []) or []
        if not items:
            raise ClusterError("no controller Deployment found "
                               "(label app.kubernetes.io/component=controller); "
                               "set KUBEADP_CONTROLLER_DEPLOYMENT=<ns>/<name> to point at it")
        item = items[0]
        ns, dep = item["metadata"]["namespace"], item["metadata"]["name"]
        if os.environ.get("KUBEADP_CONTROLLER_DEPLOYMENT"):
            ns, _, dep = os.environ["KUBEADP_CONTROLLER_DEPLOYMENT"].partition("/")
        return ns, dep

    def deny_controller_egress(self) -> str:
        """Cut the operator controller off from the API server: a NetworkPolicy
        in the controller's namespace denies ALL egress from its pods (the
        controller's only remote peer is the API server). Returns the policy
        name; restore_controller_egress removes it. Raises loudly when the
        policy cannot be applied (rights, missing CRD) — a cluster that cannot
        express the outage must fail the case, not pass it silently."""
        ns, dep = self.controller_ref()
        out = self._run("kubectl", "get", "deployment", dep, "-n", ns, "-o", "json")
        selector = ((json.loads(out).get("spec") or {}).get("selector") or {}).get("matchLabels") or {}
        policy = "sys-api-outage"
        self._run("kubectl", "apply", "-f", "-", input_text=json.dumps({
            "apiVersion": "networking.k8s.io/v1", "kind": "NetworkPolicy",
            "metadata": {"name": policy, "namespace": ns},
            "spec": {"podSelector": {"matchLabels": selector},
                     "policyTypes": ["Egress"], "egress": []},
        }))
        return "%s/%s" % (ns, policy)

    def restore_controller_egress(self) -> None:
        """Remove the API-outage NetworkPolicy (best effort: every path,
        including a failed case, must undo the cut)."""
        ns, _ = self.controller_ref()
        self._run("kubectl", "delete", "networkpolicy", "sys-api-outage",
                  "-n", ns, "--ignore-not-found", "--wait=false", allow_fail=True)

    def agent_pod_image(self, agent: str, namespace: str) -> str:
        """The container image of an existing agent server pod: the
        command-line caller pod must run the same image the agents run
        (it bundles kubeadp-cli). KUBEADP_AGENT_IMAGE overrides."""
        if os.environ.get("KUBEADP_AGENT_IMAGE"):
            return os.environ["KUBEADP_AGENT_IMAGE"]
        out = self._run("kubectl", "get", "pod", "-n", namespace,
                        "-l", "kubeadp.io/agent=%s" % agent, "-o", "json",
                        allow_fail=True)
        for item in (json.loads(out or "null") or {}).get("items", []):
            for c in (item.get("spec") or {}).get("containers") or []:
                if c.get("image"):
                    return c["image"]
        raise ClusterError("no agent pod to take the CLI caller image from")

    def run_cli_pod(self, name: str, namespace: str, image: str) -> str:
        """Start the command-line caller: a pod of its own from the agent
        image, idle, with the in-cluster server address and the caller token
        in its env (kubeadp-cli reads KUBEADP_SERVER / KUBEADP_TOKEN).
        KUBEADP_SERVER_ADDR overrides the server address. Returns the pod
        name once the pod is Running (or past it, so a broken image fails
        in the exec, not here)."""
        ns_op, _dep = self.controller_ref()
        server = os.environ.get("KUBEADP_SERVER_ADDR") or (
            "http://kubeadp-server.%s.svc:2746" % ns_op)
        self.apply({
            "apiVersion": "v1", "kind": "Pod",
            "metadata": {"name": name, "namespace": namespace,
                         "labels": {OWNER_LABEL: "true"}},
            "spec": {"restartPolicy": "Never",
                     "containers": [{"name": "cli", "image": image,
                                     "command": ["sleep", "3600"],
                                     "env": [
                                         {"name": "KUBEADP_SERVER", "value": server},
                                         {"name": "KUBEADP_TOKEN",
                                          "value": os.environ.get("KUBEADP_API_TOKEN", "")},
                                     ]}]}})
        deadline = time.time() + 180.0
        while time.time() < deadline:
            phase = ((self.get("pod", name, namespace) or {}).get("status")
                     or {}).get("phase")
            if phase in ("Running", "Failed", "Succeeded"):
                break
            time.sleep(2.0)
        return name

    def exec_cli(self, pod: str, namespace: str, args: List[str]) -> tuple:
        """Run kubeadp-cli inside the caller pod; returns (rc, output)."""
        proc = subprocess.run(
            ["kubectl", "exec", "-n", namespace, pod, "--", "kubeadp-cli"] + list(args),
            capture_output=True, timeout=120.0)
        return proc.returncode, (proc.stdout + proc.stderr).decode("utf-8", "replace")

    def stall_abort(self, name: str, namespace: str, attempts: int = 2) -> Dict[str, Any]:
        """Wait for the controller's stall decision (job_state.go): after
        maxRetries stalled attempts a stalled job is ABORTED (Phase Failed,
        JobStalled condition), never left Running. Returns the job at that
        verdict. The timeout is generous: real stall detection runs on the
        product's backoff schedule, not the test's clock."""
        last_job: List[Optional[Dict[str, Any]]] = [None]

        def _stalled() -> Optional[Dict[str, Any]]:
            job = self.get("job", name, namespace)
            last_job[0] = job
            status = (job or {}).get("status") or {}
            conds = status.get("conditions") or []
            if status.get("phase") == "Failed" and any(
                    (c or {}).get("type") == "JobStalled" for c in conds):
                return job or {}
            return None

        try:
            return poll_until(_stalled, timeout=600.0, interval=3.0, desc=f"job {name} stall abort")
        except TimeoutError as exc:
            raise ClusterError("job %s was not aborted as stalled in 600s (last: %r)"
                               % (name, ((last_job[0] or {}).get("status") or {}).get("phase"))) from exc

    def purge_job_row(self, name: str, namespace: str) -> None:
        """Make the worker really no longer know the job: append a `clean`
        action request (force + purgeLog) to the Job, which the controller
        forwards to the worker's DELETE /jobs/{id}/clean endpoint; the worker
        removes the job row from its state database. Afterwards the controller
        sees WorkerNotFound for the job and marks it lost -- the same
        Failed/JobLost verdict this case asserts."""
        job = self.get("job", name, namespace) or {}
        existing = ((job.get("spec") or {}).get("actionRequests")) or []
        action_id = "purge-%d" % int(time.time() * 1000)
        requests = list(existing) + [{
            "id": action_id,
            "type": "clean",
            "force": True,
            "purgeLog": True,
        }]
        self._run("kubectl", "patch", resource("job"), name, "-n", namespace,
                  "--type=merge", "-p",
                  json.dumps({"spec": {"actionRequests": requests}}))
        record = self.wait_recorded_action(name, namespace, "clean",
                                           action_id, timeout=180)
        if record is None:
            raise ClusterError(
                "clean action %s on job %s was not recorded in 180s"
                % (action_id, name))
        if record.get("error"):
            raise ClusterError("clean action on job %s failed: %s"
                               % (name, record.get("error")))

    def delete_agent(self, name: str, namespace: str) -> None:
        self._run("kubectl", "delete", resource("agent"), name, "-n", namespace,
                  "--ignore-not-found", "--wait=false", allow_fail=True)
        # The volumes a case's agent asked for go with it: the PVCs carry
        # deterministic names (server_builder.go ServerSessionPVCName /
        # ServerWorkspacePVCName) and a Retain policy would otherwise keep
        # them past the case's end.
        self._run("kubectl", "delete", "pvc",
                  name + "-server-sessions", name + "-server-workspace",
                  "-n", namespace, "--ignore-not-found", "--wait=false",
                  allow_fail=True)

    def delete_project(self, name: str, namespace: str) -> None:
        self._run("kubectl", "delete", resource("project"), name, "-n", namespace,
                  "--ignore-not-found", "--wait=false", allow_fail=True)

    def cleanup_case_leftovers(self, namespace: str) -> None:
        """Delete the AgentSessions and CronJobs (with their child Jobs) a case
        left behind in the namespace.

        Cases create these through the REST API under fixed literal names
        (j7-session, j8-basic, ...). Unlike Jobs/Agents/Projects the runner
        cannot track them per case, so they survive past a case's engines and
        collide with the next engine's create (409). Deleting whatever is in
        the namespace between cases makes each case start from a clean slate.
        A CronJob's child Jobs carry the kubeadp.io/cronjob label and an
        ownerRef to the CronJob, so deleting the CronJob cascades to them;
        the label-based sweep removes any orphaned children. Best effort: the
        namespace's teardown deletes everything at the end of the run anyway.
        """
        for kind, label in (("agentsession", None), ("cronjob", None)):
            for item in self.list(kind, namespace):
                name = (item.get("metadata") or {}).get("name")
                if name:
                    self._run("kubectl", "delete", resource(kind), name, "-n", namespace,
                              "--ignore-not-found", "--wait=false", allow_fail=True)
        # A deleted session exists until its agent has ended it: the next case
        # may use the same name.
        self._run("kubectl", "wait", "--for=delete", resource("agentsession"), "--all",
                  "-n", namespace, "--timeout=90s", allow_fail=True)
        out = self._run("kubectl", "get", resource("job"), "-n", namespace,
                        "-l", "kubeadp.io/cronjob", "-o", "json", allow_fail=True)
        for job in (json.loads(out or "null") or {}).get("items", []):
            name = (job.get("metadata") or {}).get("name")
            if name:
                self._run("kubectl", "delete", resource("job"), name, "-n", namespace,
                          "--ignore-not-found", "--wait=false", allow_fail=True)

    def events_for(self, kind: str, name: str, namespace: str) -> List[str]:
        """The event reasons the controller emitted for one object, read
        from the API server's Event objects (the independent record)."""
        out = self._run("kubectl", "get", "events", "-n", namespace,
                        "--field-selector", "involvedObject.name=" + name,
                        "-o", "json", allow_fail=True)
        reasons: List[str] = []
        for ev in (json.loads(out or "null") or {}).get("items", []):
            io = ev.get("involvedObject") or {}
            if io.get("kind", "").lower() != kind.lower():
                continue
            reason = ev.get("reason") or ""
            if reason and reason not in reasons:
                reasons.append(reason)
        return reasons

    def agent_metrics_text(self, agent: str, namespace: str,
                           engine: str = "") -> str:
        """The agent daemon's own /metrics, read with the Agent's bearer token
        (obs.rs:166-170 puts /metrics behind BearerAuthLayer)."""
        name = real_agent_name(agent, engine) if engine else agent
        try:
            pod, _container = self.agent_server_pod(name, namespace)
        except ClusterError:
            return ""
        if not pod:
            return ""
        # the token is read in the pod, so that it never stands in a command
        out = self.exec_in_pod(
            pod, namespace,
            ["sh", "-c",
             'curl -sf -m 10 -H "Authorization: Bearer $(cat /etc/kubeadp/api-token)" '
             '"http://127.0.0.1:${AGENT_RUN_API_LISTEN##*:}/metrics"'],
            "kubeadp-agent")
        return out or ""

    def metrics_text(self, pod: str, namespace: str, port: int) -> str:
        """A pod's own /metrics (e.g. the controller's), read through the
        API server's pod proxy."""
        out = self._run("kubectl", "get", "--raw",
                        "/api/v1/namespaces/%s/pods/%s:%d/proxy/metrics"
                        % (namespace, pod, int(port)),
                        allow_fail=True)
        if not out:
            raise ClusterError("pod %s metrics not readable through the pod proxy" % pod)
        return out

    def controller_metrics_text(self) -> str:
        """The controller's /metrics (:8080, controller-runtime registry),
        which serves kubeadp_jobs_total (internal/controller/metrics.go:14)."""
        pod = self._run("kubectl", "get", "pods", "-n", "kubeadp-system",
                        "-l", "app.kubernetes.io/component=controller",
                        "-o", "jsonpath={.items[0].metadata.name}",
                        allow_fail=True).strip()
        if not pod:
            return ""
        try:
            return self.metrics_text(pod, "kubeadp-system", 8080)
        except ClusterError:
            return ""

    def created_agents(self, namespace: str) -> List[str]:
        """Agents THIS run's cases created via create_agent (not the shared
        mock-engine Agents provision_agent provisions). The runner deletes
        these after a case passes so they do not count against the pod quota."""
        return list(self._agents.get(namespace, []))

    def cleanup_run_leftovers(self, namespace: str) -> None:
        """Delete everything a previous killed run left in the suite's own
        namespace: Jobs, Agents, Projects, AgentSessions and CronJobs (a
        CronJob's child Jobs cascade; orphaned children are swept by label).

        Called once when a real run starts, after the namespace was claimed:
        the namespace carries the suite's owner label, so everything in it
        belongs to this suite and a killed run must not leak into this one.
        """
        for kind in ("job", "agent", "project", "agentsession", "cronjob"):
            self._run("kubectl", "delete", resource(kind), "--all",
                      "-n", namespace, "--ignore-not-found", "--wait=false",
                      allow_fail=True)

    def created_projects(self, namespace: str) -> List[str]:
        return list(self._projects.get(namespace, []))

    # -- J10: real per-role ServiceAccounts ----------------------------------
    # The product authorizes every REST call by running a SubjectAccessReview
    # as the authenticated identity (internal/server/authz.go). A real run has
    # one admin token, so to exercise the viewer/operator RBAC surface the
    # journey mints a short-lived token for a ServiceAccount bound to the
    # chart's example ClusterRole and sends it as the Authorization header.
    def _j10_role_rules(self, role: str):
        """The rules of an example role as the chart ships it."""
        text = (Path(__file__).resolve().parents[3] /
                "charts/kubeadp/templates/rbac/example-clusterroles.yaml").read_text()
        text = re.sub(r"\{\{ include .*?\}\}", "chart", text)
        text = "\n".join(l for l in text.splitlines() if "{{" not in l)
        for doc in yaml.safe_load_all(text):
            if doc and doc["metadata"]["name"] == "chart-" + role:
                return doc["rules"]
        raise ValueError("unknown role: %s" % role)

    def role_token(self, role: str, namespace: str) -> str:
        """Mint a bearer token for a ServiceAccount bound to the chart's
        `<role>` example ClusterRole, so a case can drive the API as that role.
        The ClusterRole/SA/Binding are idempotently applied and left in place
        (the namespace teardown removes them at the end of the run)."""
        cr = {"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "ClusterRole",
              "metadata": {"name": "j10-%s" % role},
              "rules": self._j10_role_rules(role)}
        sa = {"apiVersion": "v1", "kind": "ServiceAccount",
              "metadata": {"name": "j10-%s" % role, "namespace": namespace}}
        crb = {"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "ClusterRoleBinding",
               "metadata": {"name": "j10-%s" % role},
               "roleRef": {"apiGroup": "rbac.authorization.k8s.io", "kind": "ClusterRole",
                           "name": "j10-%s" % role},
               "subjects": [{"kind": "ServiceAccount", "name": "j10-%s" % role,
                             "namespace": namespace}]}
        for obj in (cr, sa, crb):
            self._run("kubectl", "apply", "-f", "-", input_text=json.dumps(obj))
        out = self._run("kubectl", "create", "token", "j10-%s" % role,
                        "-n", namespace, "--duration=15m", allow_fail=True)
        return (out or "").strip()

    def sa_token(self, name: str, namespace: str) -> str:
        """Mint a short-lived bearer token for an existing ServiceAccount,
        so a case can drive the API as that identity."""
        out = self._run("kubectl", "create", "token", name,
                        "-n", namespace, "--duration=15m", allow_fail=True)
        return (out or "").strip()

    def apply_as(self, obj: Dict[str, Any], token: str) -> tuple:
        """Apply one manifest AS the token's identity (kubectl --token);
        the answer is (exit code, combined output), so a refusal is an
        answer the case can assert on instead of an error."""
        proc = subprocess.run(
            ["kubectl", "--token", token, "apply", "-f", "-"],
            input=json.dumps(obj), capture_output=True, text=True, timeout=120,
        )
        return proc.returncode, (proc.stderr or "") + (proc.stdout or "")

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
            raise ClusterError("kubectl %s failed: %s" % (" ".join(args[1:4]), stderr))
        except (OSError, subprocess.TimeoutExpired) as e:
            raise ClusterError("kubectl %s unavailable: %s" % (" ".join(args[1:4]), e))
        if proc.returncode != 0:
            if allow_fail:
                return None
            raise ClusterError("kubectl %s exited %d: %s" % (" ".join(args[1:4]), proc.returncode, (proc.stderr or "").strip()))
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
        # Repositories live at <workspace_root>/<project>/contexts/<name>, OUTSIDE
        # the per-job worktree; "<project>/contexts/..." paths resolve there.
        self.workspace_root = workspace_root.rstrip("/") if workspace_root else ""

    def _exec(self, command: List[str]) -> str:
        return self.cluster.exec_in_pod(self.pod, self.namespace, command, self.container or None)

    def read(self, rel: str) -> str:
        return self._exec(["cat", self._path(rel)])

    def read_when(self, rel: str, timeout: float = 60.0, want: Optional[str] = None) -> str:
        """Read *rel* repeatedly until it equals *want* (or, when *want* is
        None, is non-empty) within *timeout* seconds, returning the content it
        finally shows, or \"\" on timeout. A file that is written only after
        the run starts (e.g. once the job id is assigned) needs this instead of
        a bare read: the wait is the proof, the value is from the product."""
        deadline = time.monotonic() + timeout
        while True:
            content = self.read(rel)
            if want is None:
                if content.strip():
                    return content
            elif content == want:
                return content
            if time.monotonic() >= deadline:
                return ""
            time.sleep(2.0)


    def exists(self, rel: str) -> bool:
        # an absent file is an answer, not a failed exec
        return self._exec(["sh", "-c", "if test -f '%s'; then echo present; else echo absent; fi"
                           % self._path(rel)]).strip() == "present"

    def list_dir(self, rel: str = ".") -> List[str]:
        out = self._exec(["sh", "-c", "cd '%s' && ls -1" % self._path(rel)])
        return [l for l in out.splitlines() if l.strip()]

    def _path(self, rel: str) -> str:
        rel = rel.lstrip("/")
        if rel.split("/")[1:2] == ["contexts"] and self.workspace_root:
            return self.workspace_root + "/" + rel
        return self.workdir.rstrip("/") + "/" + rel


def scenario_expected(scenario: str, scenarios: Dict[str, Any]) -> Dict[str, Any]:
    """What the scripted model was told to do — the third independent source."""
    if scenario not in scenarios:
        raise ClusterError("unknown scenario %r in scenario_expected" % scenario)
    return scenarios[scenario]


def job_spec_agent(job: Dict[str, Any]) -> str:
    """The name of the Agent the Job runs on."""
    return ((job.get("spec") or {}).get("agentRef") or {}).get("name", "")


def job_worker(job: Dict[str, Any]) -> Dict[str, Any]:
    status = job.get("status", {}) or {}
    return status.get("worker") or {}


def job_state(job: Optional[Dict[str, Any]]) -> str:
    """The state of a Job as a user reads it. The phase alone does not say it:
    a paused Job keeps the phase Running and a failed run ends in the phase
    Completed (Failed is a Job that never ran); status.worker.status tells."""
    status = (job or {}).get("status") or {}
    worker = (status.get("worker") or {}).get("status")
    told = {("Running", "paused"): "Paused", ("Completed", "failed"): "Failed"}
    phase = status.get("phase") or ""
    return told.get((phase, worker), phase)


def wait_worker_worktree(cluster: Any, name: str, namespace: str,
                         timeout_s: float = 120.0) -> Dict[str, Any]:
    """Re-read a Job CR until the worker has mirrored its worktree.

    The controller copies the worker's worktree path into
    status.worker.worktree on a syncWorkerJob reconcile that returns the
    reachable worker's job, so it can still be empty on the first poll that
    reaches the terminal phase. Callers that go on to read the worktree with
    pod_fs must wait for it rather than trust the terminal-moment snapshot.
    Returns the freshest Job CR (with a non-empty status.worker.worktree).
    """
    last: Dict[str, Any] = {}
    def _ready() -> bool:
        nonlocal last
        last = (cluster.get("job", name, namespace) or {}) or {}
        return bool(((last.get("status") or {}).get("worker") or {}).get("worktree"))
    poll_until(_ready, timeout=timeout_s,
               interval=2.0,
               desc="worker worktree for job %s/%s" % (namespace, name))
    return last


def job_continued(job: Dict[str, Any]) -> bool:
    """Whether a job returned by `restart_worker_job` runs on in the new worker:
    a restarted worker continues the jobs the restart interrupted."""
    worker = job_worker(job)
    boot_id = worker.get("bootId")
    boot_id_before = job.get("bootIdBefore")
    return bool((job.get("status") or {}).get("phase") == "Running"
                and worker.get("status") == "running"
                and boot_id_before and boot_id and boot_id != boot_id_before)


def expected_usage_for_engine(engine: str, usage: Dict[str, Any]) -> Dict[str, Any]:
    """Normalize the scenario usage block (wire-shaped keys) into the
    engine-native wire shape the worker's result endpoint must report."""
    u = dict(usage or {})
    if engine == "antigravity":
        return {
            "input_tokens": u.get("input_tokens", 0),
            "output_tokens": u.get("output_tokens", 0),
            "thinking_tokens": u.get("thinking_tokens", 0),
            "cache_read_tokens": u.get("cache_read_tokens", 0),
            "total_tokens": u.get("total_tokens", 0),
        }
    if engine == "claude-code":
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
