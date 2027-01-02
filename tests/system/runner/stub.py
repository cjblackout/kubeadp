"""Fault-injecting stub for --self-proof.

The stub mimics a BROKEN product: empty lists, empty objects, empty text,
204 No Content, 501 for every action. It also seeds a fake job that "finished"
with an empty worktree. Every real case must FAIL against this target; the
runner fails the whole run if any case passes (proving the case can actually
detect a product that does nothing).
"""

from __future__ import annotations

import copy
import json
import os
import re
from typing import Any, Dict, List, Optional, Tuple

import agent_image
from rest import RESTMixin
from stub_j7 import StubSessionBackend
from stub_j8 import StubCronBackend
from truth import ClusterError, PodFS

STUB_POD = "stub-worker-pod"
STUB_WORKDIR = "/workspace/job"


class StubCluster:
    def __init__(self) -> None:
        # The API server STORES every accepted write: the stub does too, so
        # the read path answers the stored value (object-root spec). A
        # broken read path (reading spec.spec.x) then reads the wrong value
        # offline, the way it would on the cluster - it cannot hide.
        self._store: Dict[Tuple[str, str, str], Dict[str, Any]] = {}

    def role_token(self, role: str, namespace: str) -> str:
        return "stub-token-" + role

    def sa_token(self, name: str, namespace: str) -> str:
        return "stub-token-" + name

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
                    "worker": {"status": "done", "engine": "", "conversationId": "",
                               "log": "", "response": ""},
                    "actions": [],
                },
            }
        stored = self._store.get((kind.lower(), namespace, name))
        if stored is not None:
            return stored
        return {"metadata": {"name": name, "namespace": namespace}, "spec": {}}

    def list(self, kind: str, namespace: str) -> List[Dict[str, Any]]:
        return []

    def apply(self, obj: Dict[str, Any]) -> Dict[str, Any]:
        out = {"stdout": ""}
        rec = getattr(self, "surface_recorder", None)
        if rec is not None:
            rec.manifest(obj)
        return out

    def check(self, obj: Dict[str, Any]) -> tuple:
        # The broken product accepts everything: a case expecting a refusal
        # fails here.
        return 0, ""

    def check_create(self, obj: Dict[str, Any]) -> tuple:
        # The broken product accepts everything: a case expecting a refusal
        # fails here.
        return 0, ""

    def check_create_object(self, obj: Dict[str, Any]) -> tuple:
        # The broken product fills in no defaults: the object comes back
        # with none of them, so a case expecting the server value fails.
        return 0, None

    def check_replace(self, obj: Dict[str, Any]) -> tuple:
        # The broken product accepts everything.
        return 0, ""

    def check_replace_object(self, obj: Dict[str, Any]) -> tuple:
        # The broken product fills in no defaults.
        return 0, None

    def events_for(self, kind: str, name: str, namespace: str) -> List:
        # The broken product records nothing: an outcome check fails here.
        return []

    def agent_metrics_text(self, agent: str, namespace: str, engine: str = "") -> str:
        # The broken product exposes no counters: a delta check fails here.
        return ""

    def controller_metrics_text(self) -> str:
        # The broken product exposes no controller counters.
        return ""

    def metrics_text(self, pod: str, namespace: str, port: int) -> str:
        """The stub answers nothing."""
        return ""

    def delete_kind(self, kind: str, name: str, namespace: str,
                    wait: bool = True) -> None:
        del wait
        self._store.pop((kind.lower(), namespace, name), None)

    def put(self, obj: Dict[str, Any]) -> Dict[str, Any]:
        # The API server persists every accepted write: the stub stores it
        # (a later get answers the stored object, object-root spec).
        meta = obj.get("metadata") or {}
        key = (str(obj.get("kind", "")).lower(),
               meta.get("namespace", ""), meta.get("name", ""))
        self._store[key] = copy.deepcopy(obj)
        return obj

    def delete(self, kind: str, name: str, namespace: str) -> None:
        self._store.pop((kind.lower(), namespace, name), None)

    def create_job(self, name: str, namespace: str, spec: Dict[str, Any],
                   scenario: str, engine: str, prompt: str,
                   max_runtime: Optional[float] = None,
                   wait_terminal: bool = True) -> Dict[str, Any]:
        return self.get("job", name, namespace) or {}

    def record_action(self, job: Dict[str, Any], action_type: str, err: str = "") -> str:
        return ""

    # J3/J4 harness surface: the broken product has none of this, so every
    # call answers a broken (empty / unlimited) value. A case must FAIL on an
    # assertion about these, not error on a missing method (which would break
    # --self-proof, where a case that raises is not a pass).
    def create_project(self, name: str, namespace: str, spec: Dict[str, Any]) -> Dict[str, Any]:
        obj = {"apiVersion": "kubeadp.io/v1alpha1", "kind": "Project",
               "metadata": {"name": name, "namespace": namespace,
                            "uid": "stub-uid", "generation": 1},
               "spec": dict(spec or {}),
               "status": {"secrets": [], "agents": [], "conditions": []}}
        self.put(obj)
        return obj

    def create_agent(self, name: str, namespace: str, spec: Dict[str, Any],
                     wait_ready: bool = True) -> Dict[str, Any]:
        del wait_ready
        obj = {"apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent",
               "metadata": {"name": name, "namespace": namespace,
                            "uid": "stub-uid", "generation": 1},
               "spec": dict(spec or {}),
               "status": {"conditions": []}}
        self.put(obj)
        return obj

    def delete_agent(self, name: str, namespace: str) -> None:
        self._store.pop(("agent", namespace, name), None)

    def delete_project(self, name: str, namespace: str) -> None:
        self._store.pop(("project", namespace, name), None)

    def created_agents(self, namespace: str) -> List[str]:
        return []

    def created_projects(self, namespace: str) -> List[str]:
        return []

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

    def default_disk(self, namespace: str = "") -> Dict[str, Any]:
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

    def server_ref(self):
        return "kubeadp-server"

    def controller_ref(self) -> tuple:
        return ("", "")

    def deployment_pod(self, namespace: str, deployment: str) -> Optional[str]:
        return None

    def agent_server_pod(self, agent: str, namespace: str) -> tuple:
        # The broken product has no server pod: an exec in it yields nothing,
        # so a case asserting on the daemon's answer fails, not errors.
        return ("stub-agent-pod", "kubeadp-agent")

    def exec_in_pod(self, pod: str, namespace: str, command,
                    container: Optional[str] = None) -> str:
        # The broken product's pods answer nothing. The image knowledge is
        # present (a program the agent image does not have is an error at
        # once), but the stub swallows it and answers nothing, so a case that
        # execs a missing program fails on the empty answer instead of
        # erroring (self-proof: every case must fail, none may error).
        try:
            agent_image.check(command)
        except ClusterError:
            return ""
        return ""

    def pod_memory_mb(self, pod: str, namespace: str) -> Optional[float]:
        return None

    def deny_controller_egress(self) -> str:
        return ""

    def restore_controller_egress(self) -> None:
        return None

    def agent_pod_image(self, agent: str, namespace: str) -> str:
        return ""

    def run_cli_pod(self, name: str, namespace: str, image: str) -> str:
        return ""

    def exec_cli(self, pod: str, namespace: str, args) -> tuple:
        return 1, ""

    def delete_pod(self, name: str, namespace: str) -> None:
        return None

    def delete_job(self, name: str, namespace: str) -> None:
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
    base = "http://127.0.0.1:9"  # nothing listens here
    token = "stub"  # the CLI way carries it like the real client


    def __init__(self, cluster: StubCluster, namespace: str) -> None:
        self.cluster = cluster
        self.namespace = namespace
        self._sessions = StubSessionBackend(namespace)
        self._cron = StubCronBackend(namespace)
        # J10: the stub product denies every role-gated mutation and answers
        # share surfaces broken, so every J10 assertion fails in --self-proof.
        self._role = "viewer"
        self._client_ip = "127.0.0.1"

    def _empty_json(self, status: int = 200) -> Tuple[int, Dict[str, str], bytes]:
        return status, {"Content-Type": "application/json"}, b"{}"

    def _r_cron(self, method: str, path: str, body: Optional[Any],
                params: Dict[str, str]) -> Tuple[int, Dict[str, str], bytes]:
        """J8 CronJob routes -> broken (empty) answers (stub_j8)."""
        b = self._cron
        if re.match(r"^/api/v1/cronjobs$", path) and method == "GET":
            res = b.list()
        elif re.match(r"^/api/v1/namespaces/[^/]+/cronjobs/?$", path):
            if method == "GET":
                res = b.list()
            elif method == "POST":
                res = b.create(body or {})
            else:
                return 405, {}, b"{}"
        else:
            m = re.match(r"^/api/v1/namespaces/[^/]+/cronjobs/([^/]+)$", path)
            if m and method == "GET":
                res = b.get(m.group(1))
            elif m and method == "PUT":
                res = b.update(m.group(1), body or {})
            elif m and method == "DELETE":
                res = b.delete(m.group(1))
            else:
                m = re.match(r"^/api/v1/namespaces/[^/]+/cronjobs/([^/]+)/(\w+)$", path)
                if m and method == "POST":
                    sub = m.group(2)
                    if sub == "suspend":
                        res = b.suspend(m.group(1))
                    elif sub == "resume":
                        res = b.resume(m.group(1))
                    elif sub == "trigger":
                        res = b.trigger(m.group(1))
                    else:
                        return 404, {}, b"{}"
                elif m and method == "GET" and m.group(2) == "history":
                    res = b.history(m.group(1))
                else:
                    return 404, {}, b"{}"
        code = res["code"]
        obj = res.get("obj")
        if obj is None:
            return code, {}, b""
        return code, {"Content-Type": "application/json"}, json.dumps(obj).encode("utf-8")

    def _r_session(self, method: str, path: str, body: Optional[Any],
                   params: Dict[str, str]) -> Tuple[int, Dict[str, str], bytes]:
        """J7 AgentSession routes -> broken (empty) answers (stub_j7)."""
        b = self._sessions
        if re.match(r"^/api/v1/agentsessions$", path) and method == "GET":
            res = b.list()
        elif re.match(r"^/api/v1/namespaces/[^/]+/agentsessions/?$", path):
            if method == "GET":
                res = b.list()
            elif method == "POST":
                res = b.create(body or {})
            else:
                return 405, {}, b"{}"
        else:
            m = re.match(r"^/api/v1/namespaces/[^/]+/agentsessions/([^/]+)$", path)
            if m and method == "GET":
                res = b.get(m.group(1))
            elif m and method == "DELETE":
                res = b.delete(m.group(1))
            else:
                m = re.match(r"^/api/v1/namespaces/[^/]+/agentsessions/([^/]+)/(\w+)$", path)
                if m and method == "POST":
                    sub = m.group(2)
                    if sub == "start":
                        res = b.start(m.group(1))
                    elif sub == "stop":
                        res = b.stop(m.group(1))
                    elif sub == "restart":
                        res = b.restart(m.group(1))
                    elif sub == "message":
                        res = b.message(m.group(1), body or {})
                    else:
                        return 404, {}, b"{}"
                elif m and method == "GET" and m.group(2) == "log":
                    res = b.log(m.group(1), params or {})
                else:
                    return 404, {}, b"{}"
        code = res["code"]
        if "text" in res:
            return code, {"Content-Type": "text/plain; charset=utf-8"}, res["text"].encode("utf-8")
        obj = res.get("obj")
        if obj is None:
            return code, {}, b""
        return code, {"Content-Type": "application/json"}, json.dumps(obj).encode("utf-8")

    def _r_patch_agent(self, path: str, body: Dict[str, Any]) -> Tuple[int, Dict[str, str], bytes]:
        # The API server accepts and STORES a valid change (RFC 7386 merge,
        # object-root spec). The stub does the same, so a wrong read path
        # reads the wrong value offline, the way it would on the cluster.
        m = re.match(r"^/api/v1/namespaces/([^/]+)/agents/([^/]+)$", path)
        if not m:
            return self._empty_json()
        ns, name = m.group(1), m.group(2)
        obj = dict(self.cluster.get("agent", name, ns) or {})
        spec = dict(obj.get("spec") or {})
        for k, v in (body.get("spec") or {}).items():
            if v is None:
                spec.pop(k, None)
            else:
                spec[k] = v
        obj["spec"] = spec
        self.cluster.put(obj)
        return self._empty_json()

    def _r_j10(self, method: str, path: str,
               body: Optional[Any] = None) -> Tuple[int, Dict[str, str], bytes]:
        """J10 routes -> broken answers: share /s/ + agent-share 404, role-gated
        mutations 403, a valid agent patch stored like the real server,
        everything else empty, so J10 assertions fail cleanly."""
        if re.match(r"^/s/[^/]+/info$", path):
            return 404, {"Content-Type": "application/json"}, b'{}'
        if re.match(r"^/api/v1/namespaces/[^/]+/agents/[^/]+/share$", path):
            return 404, {"Content-Type": "application/json"}, b'{}'
        if re.match(r"^/api/v1/namespaces/[^/]+/agents/?$", path) and method == "POST":
            return 403, {"Content-Type": "application/json"}, b'{}'
        if re.match(r"^/api/v1/namespaces/[^/]+/agents/[^/]+$", path) and method in ("PUT", "DELETE"):
            return 403, {"Content-Type": "application/json"}, b'{}'
        if re.match(r"^/api/v1/namespaces/[^/]+/agents/[^/]+$", path) and method == "PATCH":
            return self._r_patch_agent(path, body or {})
        if re.match(r"^/api/v1/namespaces/[^/]+/jobs/?$", path) and method == "POST":
            return 403, {"Content-Type": "application/json"}, b'{}'
        return self._empty_json()

    def request(self, method: str, path: str, body: Optional[Any] = None,
                params: Optional[Dict[str, str]] = None,
                headers: Optional[Dict[str, str]] = None) -> Tuple[int, Dict[str, str], bytes]:
        status, headers, data = self._request_unrecorded(method, path, body, params, headers)
        rec = getattr(self, "surface_recorder", None)
        if rec is not None:
            rec.rest(method, path, status)
        return status, headers, data

    def _request_unrecorded(self, method: str, path: str, body: Optional[Any] = None,
                            params: Optional[Dict[str, str]] = None,
                            headers: Optional[Dict[str, str]] = None) -> Tuple[int, Dict[str, str], bytes]:
        # Real-mode callers may pass an Authorization header; the stub ignores it.
        # J11: health + ready are broken (not ready) in the stub.
        if method == "GET" and path in ("/health", "/ready"):
            return self._empty_json(503)
        if re.match(r"^/s/[^/]+/info$", path):
            return self._r_j10(method, path)
        # J10 agent share + agent CRUD only (worker proxy / quota routes for J6
        # must still fall through to their own broken answers).
        if re.match(r"^/api/v1/namespaces/[^/]+/agents/[^/]+/share$", path):
            return self._r_j10(method, path)
        if re.match(r"^/api/v1/namespaces/[^/]+/agents/?$", path) and method in ("GET", "POST"):
            return self._r_j10(method, path)
        if re.match(r"^/api/v1/namespaces/[^/]+/agents/[^/]+$", path):
            return self._r_j10(method, path, body)
        if re.match(r"^/api/v1/namespaces/[^/]+/jobs/?$", path) and method == "POST":
            return self._r_j10(method, path)
        if "/cronjobs" in path:
            return self._r_cron(method, path, body, params or {})
        if "/agentsessions" in path:
            return self._r_session(method, path, body, params or {})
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
        status, events = self._sse_unrecorded(path, timeout_s)
        rec = getattr(self, "surface_recorder", None)
        if rec is not None:
            rec.rest("GET", path, status)
        return status, events

    def _sse_unrecorded(self, path: str, timeout_s: float = 10.0) -> Tuple[int, List[Tuple[str, str]]]:
        return 200, []


def make_stub_env(root: str) -> Tuple[StubCluster, StubREST, StubPodFS]:
    cluster = StubCluster()
    rest = StubREST(cluster, "default")
    podfs = StubPodFS()
    return cluster, rest, podfs
