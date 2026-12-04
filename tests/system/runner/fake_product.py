"""In-memory fake product for offline development (--fake).

It is NOT a fake answer key: it launches the real mock engine binaries with
the exact argv/env the worker uses, in a real temp worktree, captures their
stdout as the job log, and serves the J1/J2/J3/J4 REST routes from that state.
Cases therefore exercise the same assertion code paths as real mode without a
cluster. The stub (stub.py) is the opposite: it answers everything empty.

J2 run-control actions mirror the operator's declarative actionRequests
(internal/server/handlers/job_actions.go + internal/controller/job_actions.go):
a successful action answers 200 {status:<verb>,actionId} and is recorded in
status.actions[] + status.worker.lastAction. Stop mirrors handleStop /
handleQueuedJob. Fork creates a child Job CR <parent>-fork-<12ch> labelled
kubeadp.io/forked-from. A job's structured /todo is empty (KA-104): the worker
never feeds the emulated todo store for jobs.

J3 mirrors the Project CR + repo-sync sidecar: a project's repos are checked
out under the worktree at <repo.name>/; a job without spec.project runs in the
first repo, a job with spec.project runs in that repo.

J4 mirrors admission (job_controller.go: capacity then quota) and the
handleTimeout / ActionQueued state machines.
"""

from __future__ import annotations

import difflib
import gzip
import hashlib
import io
import json
import os
import re
import shutil
import subprocess
import tarfile
import time
import uuid
from typing import Any, Dict, List, Optional, Tuple

from crd_validate import validate_cr
from rest import RESTMixin
from truth import ClusterError, PodFS

MOCKS_DIR = os.path.join(os.path.dirname(os.path.dirname(os.path.abspath(__file__))), "mocks")
# charts/kubeadp/crds lives at the repository root, three levels up from here
# (runner -> system -> tests -> repo root).
REPO_ROOT = os.path.abspath(os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "..", ".."))


def _agent_name(spec: Dict[str, Any]) -> str:
    """The agent name referenced by a Job spec: spec.agentRef.name (agentRef and
    templateRef are OBJECTS in the CRD, never bare strings)."""
    ref = (spec or {}).get("agentRef")
    if isinstance(ref, dict):
        return ref.get("name", "")
    return ""


def _now() -> str:
    return time.strftime("%Y-%m-%dT%H:%M:%SZ")


def job_to_response(job: Dict[str, Any]) -> Dict[str, Any]:
    """Mirror internal/server/handlers/job_handler.go jobToResponse: the REST
    surface of a Job is NOT the raw CR (only ?output=yaml is); it is this
    transformed shape, with status-side agentRef/templateRef overriding spec."""
    meta = job.get("metadata") or {}
    spec = job.get("spec") or {}
    status = job.get("status") or {}
    resp: Dict[str, Any] = {
        "name": meta.get("name", ""),
        "namespace": meta.get("namespace", ""),
        "phase": status.get("phase", ""),
    }
    if spec.get("description"):
        resp["description"] = spec["description"]
    if spec.get("timeout"):
        resp["timeout"] = spec["timeout"]
    if status.get("podName"):
        resp["podName"] = status["podName"]
    if spec.get("agentRef"):
        resp["agentRef"] = {"name": spec["agentRef"].get("name", "")}
    if status.get("agentRef"):
        resp["agentRef"] = {"name": status["agentRef"].get("name", "")}
    if spec.get("templateRef"):
        resp["templateRef"] = {"name": spec["templateRef"].get("name", "")}
    if status.get("templateRef"):
        resp["templateRef"] = {"name": status["templateRef"].get("name", "")}
    if status.get("session"):
        resp["session"] = status["session"]
    if status.get("startTime"):
        resp["startTime"] = status["startTime"]
    if status.get("completionTime"):
        resp["completionTime"] = status["completionTime"]
    if resp.get("startTime") and resp.get("completionTime"):
        try:
            from datetime import datetime
            t0 = datetime.strptime(resp["startTime"], "%Y-%m-%dT%H:%M:%SZ")
            t1 = datetime.strptime(resp["completionTime"], "%Y-%m-%dT%H:%M:%SZ")
            resp["duration"] = "%ds" % int((t1 - t0).total_seconds())
        except ValueError:
            pass
    if meta.get("creationTimestamp"):
        resp["createdAt"] = meta["creationTimestamp"]
    else:
        resp["createdAt"] = resp.get("startTime", resp.get("completionTime", _now()))
    if status.get("conditions"):
        resp["conditions"] = [
            {k: c.get(k) for k in ("type", "status", "reason", "message") if c.get(k) is not None}
            for c in status["conditions"]
        ]
    if meta.get("labels"):
        resp["labels"] = meta["labels"]
    if status.get("jobId"):
        resp["jobId"] = status["jobId"]
    if status.get("worker"):
        resp["worker"] = status["worker"]
    if status.get("stall"):
        resp["stall"] = status["stall"]
    if spec.get("actionRequests"):
        resp["actionRequests"] = spec["actionRequests"]
    if status.get("actions"):
        resp["actions"] = status["actions"]
    return resp
# Mirror the product's quota classification (src/kubeadp-agent/src/core/job.rs):
# matched case-insensitively, and "429" is ONLY matched through full phrases
# (never a bare "429", which would false-positive on a hex session id).
QUOTA_MARKERS = [
    "resource_exhausted",
    "insufficient_quota",
    "quota exceeded",
    "quota-exhausted",
    "quota limit",
    "exceeded your quota",
    "rate limit",
    "too many requests",
    "429 too many requests",
    "http/1.1 429",
    "http/2 429",
    "http 429",
    "status 429",
    "status: 429",
    "status=429",
    "status code 429",
]


# ---------------------------------------------------------------------------
# J5/J6 engine capability matrix.
# Flags mirror src/kubeadp-agent/src/engine/mod.rs: only agy supports native
# auth and remote control. The model list is per engine and never falls back
# across engines (server/mod.rs models_cmd: "never a cross-engine fallback").
# ---------------------------------------------------------------------------
ENGINE_MODELS = {
    "agy": [("mock-model-a", "Mock Model A"), ("mock-model-b", "Mock Model B")],
    "claude": [("mock-model-a", "Mock Model A")],
    "opencode": [("mock/provider-a", "Mock Provider A"),
                 ("mock/provider-b", "Mock Provider B")],
}
# Every engine has a native login (agy OAuth flow, claude `auth login`, opencode
# `auth login` device flow) -- the worker's auth surfaces are engine-native, not
# an agy-only fallback (KA-123). remote_control mirrors the product's per-engine
# native endpoint.
ENGINE_SUPPORTS = {
    "agy": {"auth": True, "remote_control": True},
    "claude": {"auth": True, "remote_control": False},
    "opencode": {"auth": True, "remote_control": False},
}


def disk_stats(root: str) -> Dict[str, Any]:
    """Mirror the worker's disk_usage (core/commands/info.rs, statvfs)."""
    st = os.statvfs(root)
    frsize = st.f_frsize or 1
    total = st.f_blocks * frsize
    free = st.f_bfree * frsize
    avail = st.f_bavail * frsize
    used = total - free
    pct = (used / total * 100.0) if total else 0.0
    return {"total_bytes": total, "used_bytes": used, "available_bytes": avail,
            "used_percent": pct}


def _instructions_state() -> Dict[str, Any]:
    """Mirror core/commands/info.rs instructions_section: whether the worker's
    global instruction file is loaded, and if not, why (content never exposed)."""
    env = os.environ.get("KUBEADP_INSTRUCTIONS_FILE", "")
    if env:
        if os.path.isfile(env):
            return {"state": "loaded", "path": env, "size_bytes": os.path.getsize(env)}
        return {"state": "missing", "path": env}
    default = "/etc/kubeadp-agent/instructions/global.md"
    if os.path.isfile(default):
        return {"state": "loaded", "path": default, "size_bytes": os.path.getsize(default)}
    return {"state": "not_configured", "path": default}


def _engine_mock(engine: str) -> str:
    return os.path.join(MOCKS_DIR, engine)


def build_job_argv(engine: str, prompt: str, workdir: str, resume: bool = False) -> Tuple[List[str], Optional[str]]:
    """Return (argv, stdin_first_line) exactly as the worker builds it."""
    mock = _engine_mock(engine)
    if engine == "agy":
        argv = [mock, "--dangerously-skip-permissions", "--mode", "default", "--output-format", "stream-json"]
        if resume:
            argv += ["--continue"]
        else:
            argv += ["-p", prompt]
        return argv, None
    if engine == "claude":
        argv = [
            mock, "--dangerously-skip-permissions", "-p",
            "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
        ]
        if resume:
            argv += ["--resume", ""]
        line = json.dumps(
            {"type": "user", "message": {"role": "user", "content": [{"type": "text", "text": prompt}]}}
        )
        return argv, line
    if engine == "opencode":
        argv = [mock, "run", "--format", "json", "--auto", "--dir", workdir, prompt]
        return argv, None
    raise ClusterError("unknown engine %r" % engine)


def classify_log(engine: str, log: str, rc: int) -> str:
    """Mimic the worker's status classification over the captured log."""
    last = log.split("==================== RETRY AT")[-1]
    if any(m in last.lower() for m in QUOTA_MARKERS):
        return "quota-exhausted"
    if engine == "agy":
        if '"status":"ERROR"' in last or '"status": "ERROR"' in last:
            return "failed"
        if '"status":"SUCCESS"' in last or '"status": "SUCCESS"' in last:
            return "done"
        return "incomplete"
    if engine == "claude":
        for line in reversed(log.splitlines()):
            try:
                obj = json.loads(line)
            except json.JSONDecodeError:
                continue
            if obj.get("type") == "result":
                if obj.get("is_error") or obj.get("subtype") == "error":
                    return "failed"
                return "done"
            if obj.get("type") == "system" and obj.get("subtype") == "error":
                return "failed"
        return "incomplete"
    if engine == "opencode":
        events = []
        for line in log.splitlines():
            try:
                obj = json.loads(line)
            except json.JSONDecodeError:
                continue
            if obj.get("type") in ("step_finish", "error"):
                events.append(obj)
        for obj in reversed(events):
            if obj.get("type") == "error":
                return "failed"
            if obj.get("type") == "step_finish" and (obj.get("part") or {}).get("reason") == "stop":
                return "done"
        return "incomplete"
    return "incomplete"


def extract_response_and_usage(engine: str, log: str) -> Tuple[str, Optional[Dict[str, Any]]]:
    if engine == "agy":
        resp, usage = "", None
        for line in log.splitlines():
            try:
                obj = json.loads(line)
            except json.JSONDecodeError:
                continue
            if isinstance(obj, dict) and obj.get("event") == "result":
                r = obj.get("result") or {}
                if r.get("response"):
                    resp = r["response"]
                if r.get("usage"):
                    usage = r["usage"]
        return resp, usage
    if engine == "claude":
        resp, usage = "", None
        for line in log.splitlines():
            try:
                obj = json.loads(line)
            except json.JSONDecodeError:
                continue
            if isinstance(obj, dict) and obj.get("type") == "result":
                if obj.get("result"):
                    resp = obj["result"]
                if obj.get("usage"):
                    usage = obj["usage"]
        return resp, usage
    if engine == "opencode":
        texts: List[str] = []
        usage: Dict[str, Any] = {}
        for line in log.splitlines():
            try:
                obj = json.loads(line)
            except json.JSONDecodeError:
                continue
            if not isinstance(obj, dict):
                continue
            if obj.get("type") == "text":
                texts.append((obj.get("part") or {}).get("text", ""))
            elif obj.get("type") == "step_finish":
                t = (obj.get("part") or {}).get("tokens") or {}
                for key in ("input", "output", "reasoning"):
                    if t.get(key) is not None:
                        usage[key] = usage.get(key, 0) + t[key]
                cache = t.get("cache") or {}
                usage["cache_read"] = usage.get("cache_read", 0) + cache.get("read", 0)
        if texts:
            texts.reverse()
        return "\n".join(t for t in texts if t), (usage or None)
    return "", None


def model_for(scenario: str) -> str:
    try:
        import scenarios
        return scenarios.get(scenario).get("model", "")
    except Exception:
        return ""


def scenario_status(scenario: str) -> str:
    try:
        import scenarios
        return (scenarios.get(scenario).get("status") or "")
    except Exception:
        return ""


def normalize_usage(engine: str, usage: Dict[str, Any]) -> Dict[str, Any]:
    """Map engine-native usage onto the CRD TokenUsage {input,output,reasoning,cache}."""
    def _get(*keys):
        for k in keys:
            if usage.get(k) is not None:
                return usage[k]
        return 0
    if engine == "opencode":
        inp = usage.get("input") or 0
        out = usage.get("output") or 0
        rea = usage.get("reasoning") or 0
        cache = usage.get("cache_read") or 0
    else:
        inp = _get("input_tokens", "input")
        out = _get("output_tokens", "output")
        rea = _get("thinking_tokens", "reasoning_tokens", "reasoning")
        cache = _get("cache_read_tokens", "cache_tokens", "cache_read")
    return {"input": inp, "output": out, "reasoning": rea, "cache": cache}


def _first_error_text(log: str) -> str:
    for line in log.splitlines():
        try:
            obj = json.loads(line)
        except json.JSONDecodeError:
            continue
        if not isinstance(obj, dict):
            continue
        if obj.get("type") == "error":
            return ((obj.get("error") or {}).get("data") or {}).get("message", "")
        if obj.get("type") == "result" and (obj.get("is_error") or obj.get("subtype") == "error"):
            return obj.get("result") or obj.get("error") or ""
        if obj.get("event") == "result":
            r = obj.get("result") or {}
            if r.get("error"):
                return r["error"]
    return ""


def extract_conversation_id(engine: str, log: str) -> str:
    for line in log.splitlines():
        try:
            obj = json.loads(line)
        except json.JSONDecodeError:
            continue
        if engine == "agy" and isinstance(obj, dict) and obj.get("event") == "init":
            return obj.get("conversation_id", "")
        if engine == "claude" and isinstance(obj, dict) and obj.get("type") == "system":
            return obj.get("session_id", "")
        if engine == "opencode" and isinstance(obj, dict) and obj.get("type") == "step_start":
            return obj.get("sessionID", "")
    m = re.search(r'"conversationID"\s*:\s*"([^"]+)"', log)
    if m:
        return m.group(1)
    return ""


def extract_todos(engine: str, log: str) -> List[Dict[str, Any]]:
    """Mirror the worker's per-engine `extract_todos` (origin/native): read the
    job's native log and return the to-do list the model last wrote, as
    {content, status?} (the native format has no per-item id). agy keeps the
    LATEST non-empty `todos` array from a tool `step_update`; claude and
    opencode take the latest matching TodoWrite block (an empty list resets it)."""

    def _item(raw: Any) -> Optional[Dict[str, Any]]:
        if not isinstance(raw, dict):
            return None
        content = raw.get("content")
        if not isinstance(content, str) or content == "":
            return None
        item: Dict[str, Any] = {"content": content}
        status = raw.get("status")
        if isinstance(status, str) and status != "":
            item["status"] = status
        return item

    latest: List[Dict[str, Any]] = []
    for line in log.splitlines():
        line = line.strip()
        if not line:
            continue
        try:
            obj = json.loads(line)
        except (json.JSONDecodeError, ValueError):
            continue
        if not isinstance(obj, dict):
            continue
        if engine == "agy":
            su = obj.get("step_update")
            if obj.get("event") == "step_update" and isinstance(su, dict) \
                    and su.get("step_type") == "tool":
                params = ((su.get("tool_info") or {}).get("parameters")) or {}
                todos = params.get("todos")
                if isinstance(todos, list):
                    parsed = [it for it in (_item(t) for t in todos) if it is not None]
                    if parsed:
                        latest = parsed
        elif engine == "claude":
            content = (obj.get("message") or {}).get("content")
            if not isinstance(content, list):
                content = obj.get("content")
            if isinstance(content, list):
                for block in content:
                    if isinstance(block, dict) and block.get("type") == "tool_use" \
                            and block.get("name") == "TodoWrite":
                        raw = (block.get("input") or {}).get("todos")
                        if isinstance(raw, list):
                            latest = [it for it in (_item(t) for t in raw) if it is not None]
        elif engine == "opencode":
            part = obj.get("part")
            if obj.get("type") == "tool_use" and isinstance(part, dict) \
                    and part.get("tool") == "todowrite":
                raw = ((part.get("state") or {}).get("input") or {}).get("todos")
                if isinstance(raw, list):
                    latest = [it for it in (_item(t) for t in raw) if it is not None]
        else:
            raise ValueError(engine)
    return latest


def seed_project_repos(wt: FakeWorktree, project: Optional[Dict[str, Any]]) -> None:
    """Materialize a project's repo checkouts before the job runs, mirroring the
    repo-sync sidecar + the workspace layout (core/workspace_layout.rs): every
    repo is checked out at ${WORKSPACE_DIR}/projects/<repo.name> (a real git
    repo, so the worker's projects listing picks it up), carrying the ref it was
    synced at. A job with no project runs on the default project, checked out at
    ${WORKSPACE_DIR}/projects/workspace (which the listing deliberately skips).
    The job's own writes land at the worktree root, outside projects/."""
    repos: List[Dict[str, Any]] = []
    if project:
        repos = ((project.get("spec") or {}).get("repos") or [])
    for repo in repos:
        _seed_repo(wt, repo.get("name", ""), (repo.get("git") or {}).get("ref", "HEAD"))
    if not repos:
        _seed_repo(wt, "workspace", "HEAD")


def _seed_repo(wt: FakeWorktree, rname: str, ref: str) -> None:
    if not rname:
        return
    base = os.path.join(wt.root, "projects", rname)
    head = os.path.join(base, ".git", "HEAD")
    os.makedirs(os.path.dirname(head), exist_ok=True)
    if not os.path.exists(head):
        with open(head, "w", encoding="utf-8") as f:
            f.write("ref: refs/heads/main\n")
    # The repo-sync sidecar always checks the ref out at its current state, so
    # re-syncing a repo to a new ref updates the checkout (latest ref wins).
    with open(os.path.join(base, "README.md"), "w", encoding="utf-8") as f:
        f.write("repo %s @ %s\n" % (rname, ref))


class FakeWorktree:
    """A real directory standing in for the worker pod's worktree."""

    def __init__(self, root: str) -> None:
        self.root = root

    def read(self, rel: str) -> str:
        with open(os.path.join(self.root, rel), "r", encoding="utf-8") as f:
            return f.read()

    def exists(self, rel: str) -> bool:
        return os.path.isfile(os.path.join(self.root, rel))

    def list_dir(self, rel: str = ".") -> List[str]:
        d = os.path.join(self.root, rel)
        if not os.path.isdir(d):
            return []
        return sorted(os.listdir(d))

    def all_files(self) -> Dict[str, str]:
        out: Dict[str, str] = {}
        for dirpath, _dirnames, filenames in os.walk(self.root):
            for fn in filenames:
                full = os.path.join(dirpath, fn)
                rel = os.path.relpath(full, self.root)
                with open(full, "r", encoding="utf-8") as f:
                    out[rel] = f.read()
        return out

    def write(self, rel: str, content: str) -> None:
        path = os.path.join(self.root, rel)
        d = os.path.dirname(path)
        if d:
            os.makedirs(d, exist_ok=True)
        with open(path, "w", encoding="utf-8") as f:
            f.write(content)

    def remove(self, rel: str) -> None:
        path = os.path.join(self.root, rel)
        if os.path.isfile(path):
            os.remove(path)

    def clear(self) -> None:
        for dirpath, dirnames, filenames in os.walk(self.root, topdown=False):
            for fn in filenames:
                try:
                    os.remove(os.path.join(dirpath, fn))
                except OSError:
                    pass
            for dn in dirnames:
                try:
                    os.rmdir(os.path.join(dirpath, dn))
                except OSError:
                    pass


class FakePodFS(PodFS):
    """PodFS-compatible view over the fake worktree (same methods)."""

    def __init__(self, wt: FakeWorktree) -> None:
        self.wt = wt

    def read(self, rel: str) -> str:
        return self.wt.read(rel)

    def exists(self, rel: str) -> bool:
        return self.wt.exists(rel)

    def list_dir(self, rel: str = ".") -> List[str]:
        return self.wt.list_dir(rel)


class FakeCluster:
    def __init__(self, root: str, repo_root: str = REPO_ROOT) -> None:
        self.root = root
        self.repo_root = repo_root
        self.objects: Dict[Tuple[str, str, str], Dict[str, Any]] = {}  # (kind, ns, name)
        self.worktrees: Dict[str, FakeWorktree] = {}
        # Per-job engine scratch that the CRD does NOT carry (the raw engine
        # log, the last error text, the commit/revert snapshots, the held retry
        # prompt). The real product keeps these inside the worker process, not
        # in the Job CR, so the fake must not stash them in status.worker
        # either -- the CRD schema rejects unknown worker fields.
        self.meta: Dict[str, Dict[str, Any]] = {}

    def _cond(self, ctype: str, status: str, reason: str, message: str) -> Dict[str, Any]:
        """A k8s condition exactly as the CRD requires: all five fields set."""
        return {"type": ctype, "status": status, "reason": reason,
                "message": message, "lastTransitionTime": _now()}

    def _set_cond(self, job: Dict[str, Any], ctype: str, status: str, reason: str, message: str) -> None:
        conditions = job["status"].setdefault("conditions", [])
        for c in conditions:
            if c.get("type") == ctype:
                c.update({"status": status, "reason": reason, "message": message,
                          "lastTransitionTime": _now()})
                return
        conditions.append(self._cond(ctype, status, reason, message))

    def _drop_cond(self, job: Dict[str, Any], ctype: str) -> None:
        conditions = job["status"].setdefault("conditions", [])
        job["status"]["conditions"] = [c for c in conditions if c.get("type") != ctype]

    # -- generic object store --------------------------------------------
    def get(self, kind: str, name: str, namespace: str) -> Optional[Dict[str, Any]]:
        return self.objects.get((kind, namespace, name))

    def list(self, kind: str, namespace: str) -> List[Dict[str, Any]]:
        return [o for (k, ns, _n), o in self.objects.items() if k == kind and ns == namespace]

    def list_labeled(self, kind: str, namespace: str, label_key: str,
                     label_value: str) -> List[Dict[str, Any]]:
        out = []
        for o in self.list(kind, namespace):
            labels = ((o.get("metadata") or {}).get("labels") or {})
            if labels.get(label_key) == label_value:
                out.append(o)
        return out

    def running_count(self, namespace: str, agent: str,
                      except_name: str = "") -> int:
        """Jobs of `agent` currently in phase Running (the controller's
        agentLoad, read from the API server; a done/failed job frees its
        slot the moment its phase changes)."""
        n = 0
        for o in self.list("job", namespace):
            if (_agent_name(o.get("spec") or {}) == agent
                    and (o.get("status") or {}).get("phase") == "Running"
                    and o["metadata"]["name"] != except_name):
                n += 1
        return n

    def apply(self, obj: Dict[str, Any]) -> Dict[str, Any]:
        # Strict CRD validation, mirroring the API server: an object that does
        # not conform to charts/kubeadp/crds is REJECTED (422) before it ever
        # reaches the controller, so nothing invalid is ever stored.
        validate_cr(obj, self.repo_root)
        kind = obj["kind"].lower()
        meta = obj["metadata"]
        key = (kind, meta.get("namespace", "default"), meta["name"])
        self.objects[key] = obj
        return {"stdout": "%s/%s created" % (kind, meta["name"])}

    def put(self, obj: Dict[str, Any]) -> Dict[str, Any]:
        return self.apply(obj)

    # -- J3: Project / Agent ---------------------------------------------
    def create_project(self, name: str, namespace: str, spec: Dict[str, Any]) -> Dict[str, Any]:
        secrets = []
        for repo in spec.get("repos") or []:
            secret_ref = ((repo.get("git") or {}).get("secretRef") or {}).get("name", "")
            if secret_ref:
                secrets.append({"name": "git-%s" % repo.get("name", ""),
                                "secretName": secret_ref, "ready": True})
        obj = {
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "Project",
            "metadata": {"name": name, "namespace": namespace, "uid": str(uuid.uuid4())},
            "spec": spec,
            "status": {"secrets": secrets, "agents": [],
                       "conditions": [self._cond("Ready", "True", "Ready", "project is valid")]},
        }
        self.apply(obj)
        return obj

    def create_agent(self, name: str, namespace: str, spec: Dict[str, Any]) -> Dict[str, Any]:
        obj = {
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "Agent",
            "metadata": {"name": name, "namespace": namespace, "uid": str(uuid.uuid4())},
            "spec": spec,
            "status": {"ready": True, "url": "http://%s.%s.svc.cluster.local:4096" % (name, namespace),
                       "conditions": [self._cond("Ready", "True", "AgentReady", "agent server is ready")]},
        }
        self.apply(obj)
        return obj

    def first_repo(self, project: Dict[str, Any]) -> Dict[str, Any]:
        repos = ((project or {}).get("spec") or {}).get("repos") or []
        return repos[0] if repos else {"name": "repo-a", "git": {"repository": "mock/repo-a", "ref": "HEAD"}}

    def _agent_projects(self, agent: str, namespace: str) -> List[Dict[str, Any]]:
        agent_obj = self.get("agent", agent, namespace)
        projects: List[Dict[str, Any]] = []
        for ref in ((agent_obj or {}).get("spec") or {}).get("projects") or []:
            p = self.get("project", ref.get("name", ""), namespace)
            if p:
                projects.append(p)
        if not projects:
            p = self.get("project", "default", namespace)
            if p:
                projects.append(p)
        if not projects:
            # A job with no attached project runs on the default project, whose
            # checkout is <workspace>/projects/workspace (workspace_layout.rs);
            # it is never listed by the worker (see worker_projects).
            projects = [{"spec": {"repos": [{"name": "workspace",
                                               "git": {"repository": "", "ref": "HEAD"}}]}}]
        return projects

    def _project_for(self, spec: Dict[str, Any], namespace: str) -> Optional[Dict[str, Any]]:
        """The project a job runs in: the repo named by spec.project when the
        job names one (checked out under <repo.name>/), else the Agent's
        project (the job runs in the first repo)."""
        project_name = (spec or {}).get("project", "")
        if project_name:
            for p in self.list("project", namespace):
                for repo in ((p.get("spec") or {}).get("repos") or []):
                    if repo.get("name") == project_name:
                        return p
        return self._agent_projects(_agent_name(spec or {}), namespace)[0]

    def worker_projects(self, agent: str, namespace: str) -> List[Dict[str, Any]]:
        """The worker's GET /api/v1/projects BARE array (internal/kubeadp
        ProjectEntry): the real git repos directly under <workspace>/projects/,
        with the default `workspace` project, the `projects` dir itself,
        dot-dirs and non-repos all skipped."""
        out: List[Dict[str, Any]] = []
        for p in self._agent_projects(agent, namespace):
            for repo in (p.get("spec") or {}).get("repos") or []:
                name = repo.get("name", "")
                if not name or name.startswith(".") or name in ("projects", "workspace"):
                    continue
                git = repo.get("git") or {}
                if not git.get("repository"):
                    continue
                out.append({
                    "name": name,
                    "path": "/workspace/projects/%s" % name,
                    "source": git.get("repository", "created in the workspace"),
                    "branch": "main",
                    "head": "abc1234",
                    "shallow": bool(int(git.get("depth", 1)) == 1),
                    "checkout_time": "2026-01-01T10:00:00Z",
                    "jobs_count": self.running_count(namespace, agent),
                })
        return out

    # -- J4: capacity admission ------------------------------------------
    def _agent_max(self, namespace: str, spec: Dict[str, Any]) -> int:
        agent_name = _agent_name(spec or {})
        if not agent_name:
            return 0
        agent = self.get("agent", agent_name, namespace)
        if not agent:
            return 0
        return int(((agent.get("spec") or {}).get("maxConcurrentJobs")) or 0)

    def create_job(self, name: str, namespace: str, spec: Dict[str, Any],
                   scenario: str, engine: str, prompt: str,
                   max_runtime: Optional[float] = None) -> Dict[str, Any]:
        wt_root = os.path.join(self.root, "worktrees", name)
        os.makedirs(wt_root, exist_ok=True)
        wt = FakeWorktree(wt_root)
        self.worktrees[name] = wt
        obj = {
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "Job",
            "metadata": {"name": name, "namespace": namespace, "uid": str(uuid.uuid4())},
            "spec": spec,
            "status": {
                "phase": "Running",
                "jobId": name,
                "podName": "agent-worker-%s" % name,
                "worker": {"status": "running", "engine": engine, "conversationId": ""},
                "actions": [],
            },
        }
        # The API server validates the CRD schema (including the CEL rule that
        # a Job needs exactly one of agentRef/templateRef) BEFORE the job
        # exists: a non-conforming spec is rejected with a 422, so an
        # incomplete Job never enters the store.
        validate_cr(obj, self.repo_root)
        seed_project_repos(wt, self._project_for(spec, namespace))
        # Admission (job_controller.go: capacity then quota): an Agent with
        # maxConcurrentJobs keeps at most that many jobs Running; the rest
        # wait Queued (AgentAtCapacity).
        agent = _agent_name(spec or {})
        maxc = self._agent_max(namespace, spec)
        if maxc and self.running_count(namespace, agent, name) >= maxc:
            obj["status"]["phase"] = "Queued"
            obj["status"]["conditions"] = [self._cond(
                "Queued", "True", "AgentAtCapacity",
                'Waiting for agent "%s" capacity (max: %d)' % (agent, maxc))]
            obj["metadata"]["creationTimestamp"] = _now()
            key = ("job", namespace, name)
            self.objects[key] = obj
            return obj
        obj["metadata"]["creationTimestamp"] = _now()
        # Store first: _run_job mutates this same object in place (it may end
        # a stall run still Running without writing the store itself), so the
        # job must exist in the object store from the moment it is admitted.
        self.objects[("job", namespace, name)] = obj
        self._run_job(obj, scenario, engine, prompt, max_runtime=max_runtime)
        return obj

    def free_job(self, name: str, namespace: str) -> Dict[str, Any]:
        """Adjudicate a Running job (its engine process ended): its phase
        change to Completed frees the capacity slot, so queued jobs can be
        admitted."""
        job = self.get("job", name, namespace)
        if job is None:
            raise ClusterError("no such job %s" % name)
        job["status"]["phase"] = "Completed"
        job["status"]["completionTime"] = _now()
        worker = job["status"].setdefault("worker", {})
        if worker.get("status") == "running":
            worker["status"] = "done"
        self._set_cond(job, "Succeeded", "True", "Completed", "Job completed successfully")
        key = ("job", namespace, name)
        self.objects[key] = job
        return job

    def dequeue(self, namespace: str, agent: str) -> List[Dict[str, Any]]:
        """handleQueuedJob: admit waiting Queued jobs FIFO while capacity
        allows; NoLimits (an agent with no limit) runs immediately."""
        maxc = self._agent_max(namespace, {"agentRef": {"name": agent}})
        if not maxc:
            return []
        waited = [j for j in self.list("job", namespace)
                  if _agent_name(j.get("spec") or {}) == agent
                  and (j.get("status") or {}).get("phase") == "Queued"]
        admitted: List[Dict[str, Any]] = []
        for job in waited:
            if maxc and self.running_count(namespace, agent, job["metadata"]["name"]) >= maxc:
                break
            self._admit(job, agent, maxc)
            admitted.append(job)
        return admitted

    def _admit(self, job: Dict[str, Any], agent: str, maxc: int) -> None:
        name = job["metadata"]["name"]
        scenario = ""
        prompt = ((job.get("spec") or {}).get("description") or "")
        m = re.search(r"scenario:([a-z0-9_-]+)", prompt)
        if m:
            scenario = m.group(1)
        engine = (job.get("status") or {}).get("worker", {}).get("engine") or "agy"
        job["status"]["conditions"] = []
        job["status"]["startTime"] = time.strftime("%Y-%m-%dT%H:%M:%SZ")
        self._run_job(job, scenario or "noop", engine, "scenario:%s" % scenario)

    # -- J2: retry / fork / stop / cancel --------------------------------
    def retry_job(self, job: Dict[str, Any], prompt: str,
                  engine: Optional[str] = None) -> Dict[str, Any]:
        """resetForRetry + re-run the mock engine with the new prompt."""
        name = job["metadata"]["name"]
        namespace = job["metadata"]["namespace"]
        worker = job["status"].setdefault("worker", {})
        for key in ("result", "usage", "commit", "commits", "todo"):
            worker.pop(key, None)
        m = self.meta.setdefault(name, {})
        for key in ("response", "error", "_base", "forked", "message",
                    "pre_revert", "compacted", "_retry_prompt"):
            m.pop(key, None)
        worker["status"] = "running"
        job["status"]["phase"] = "Running"
        job["status"].pop("completionTime", None)
        job["status"]["conditions"] = []
        agent = _agent_name(job.get("spec") or {})
        maxc = self._agent_max(namespace, job.get("spec") or {})
        if maxc and self.running_count(namespace, agent, name) >= maxc:
            # admitRetry: no free slot -> the retry WAITS (ActionQueued), it
            # is NOT executed and NOT expired here (KA-117). Remember the
            # retry prompt so it runs when capacity frees (promote_retry).
            m["_retry_prompt"] = prompt if prompt else "scenario:noop"
            self._set_cond(job, "ActionQueued", "True", "WaitingForCapacity",
                           'Agent "%s" runs %d of %d Jobs, waiting ahead'
                           % (agent, self.running_count(namespace, agent, name), maxc))
            self.objects[("job", namespace, name)] = job
            return job
        eng = engine or worker.get("engine") or "agy"
        scenario = ""
        m = re.search(r"scenario:([a-z0-9_-]+)", prompt or "")
        if m:
            scenario = m.group(1)
        self._run_job(job, scenario or "noop", eng, prompt)
        return job

    def cancel_retry(self, job: Dict[str, Any]) -> None:
        """kill/stop cancels a still-waiting retry (job_actions.go:191-193)."""
        namespace = job["metadata"]["namespace"]
        job["status"]["conditions"] = []
        action = {"id": str(uuid.uuid4())[:8], "type": "retry",
                  "error": "cancelled while waiting", "time": _now()}
        job["status"].setdefault("actions", []).append(action)
        job["status"]["phase"] = "Completed"
        job["status"]["completionTime"] = _now()
        worker = job["status"].setdefault("worker", {})
        if worker.get("status") == "running":
            worker["status"] = "killed"
        self.objects[("job", namespace, job["metadata"]["name"])] = job

    def promote_retry(self, job: Dict[str, Any]) -> Dict[str, Any]:
        """A waiting retry runs once capacity frees up (the ActionQueued
        condition clears and the job executes the retry prompt)."""
        name = job["metadata"]["name"]
        namespace = job["metadata"]["namespace"]
        worker = job["status"].setdefault("worker", {})
        # The held retry re-runs the prompt it was given (held in the fake's
        # per-job meta, mirroring the worker's in-memory state); fall back to
        # the job description for a retry with no custom prompt.
        prompt = self.meta.get(name, {}).pop("_retry_prompt", None) or \
            ((job.get("spec") or {}).get("description") or "scenario:noop")
        eng = worker.get("engine") or "agy"
        scenario = ""
        m = re.search(r"scenario:([a-z0-9_-]+)", prompt)
        if m:
            scenario = m.group(1)
        job["status"]["conditions"] = []
        self._run_job(job, scenario or "noop", eng, prompt)
        return job

    def fork_job(self, job: Dict[str, Any], namespace: str) -> str:
        """Fork a finished job: a child Job CR <parent>-fork-<12ch> carrying
        the kubeadp.io/forked-from label and spec.attach.jobId."""
        parent = job["metadata"]["name"]
        worker = job["status"].setdefault("worker", {})
        if worker.get("status") not in ("done", "failed"):
            raise ClusterError("cannot fork job %s: worker status %r" % (parent, worker.get("status")))
        suffix = uuid.uuid4().hex[:12]
        child_name = "%s-fork-%s" % (parent, suffix)
        child_job_id = "f" + uuid.uuid4().hex[:15]
        self.meta[parent]["forked"] = child_name
        child_spec = dict(job.get("spec") or {})
        # A forked job ATTACHES to the worker job it was forked from: the
        # child's own status.jobId, carried in spec.attach.jobId (the controller
        # binds the child Job to the child worker job it spawns).
        child_spec["attach"] = {"jobId": child_job_id}
        child = {
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "Job",
            "metadata": {"name": child_name, "namespace": namespace, "uid": str(uuid.uuid4()),
                          "creationTimestamp": _now(),
                          "labels": {"kubeadp.io/forked-from": parent}},
            "spec": child_spec,
            "status": {
                "phase": "Running",
                "jobId": child_job_id,
                "podName": "agent-worker-%s" % child_name,
                "startTime": _now(),
                "worker": {"status": "running",
                           "engine": worker.get("engine", ""),
                           "conversationId": worker.get("conversationId", "")},
                "actions": [],
            },
        }
        self.apply(child)
        return child_name

    def stop_job(self, job: Dict[str, Any]) -> None:
        """The controller's handleStop (running): delete the pod, phase
        Completed, Stopped/UserStopped condition. Only a Running job is
        stoppable (the handler 400s anything else)."""
        job["status"]["phase"] = "Completed"
        job["status"]["completionTime"] = _now()
        self._set_cond(job, "Stopped", "True", "UserStopped",
                       "Job stopped by user via kubeadp.io/stop annotation")
        worker = job["status"].setdefault("worker", {})
        if worker.get("status") == "running":
            worker["status"] = "incomplete"
        self.objects[("job", job["metadata"]["namespace"], job["metadata"]["name"])] = job

    # -- run engine -------------------------------------------------------
    def record_action(self, job: Dict[str, Any], action_type: str, err: str = "") -> str:
        action = {"id": str(uuid.uuid4())[:8], "type": action_type, "error": err, "time": _now()}
        actions = job["status"].setdefault("actions", [])
        actions.append(action)
        worker = job["status"].setdefault("worker", {})
        # CRD WorkerJobStatus.lastAction is an object with required
        # time+type, not a bare string.
        worker["lastAction"] = {"time": _now(), "type": action_type}
        return action["id"]

    def pod_for_job(self, pod_name: str, namespace: str) -> Optional[str]:
        return pod_name

    # -- J5: failure / restart / lost-job mechanics -------------------------
    def disk_stats(self, root: str) -> Dict[str, Any]:
        return disk_stats(root)

    def default_disk(self) -> Dict[str, Any]:
        """The filesystem the fake worker pod mounts: the fake workdir root."""
        return disk_stats(self.root)

    def restart_worker_job(self, name: str, namespace: str,
                           persist: bool = True) -> Dict[str, Any]:
        """Simulate the worker pod restarting for a job.

        With persistence the job's state root (conversationId, worker log and
        result written to disk) survives and the job re-enters Running (the
        controller re-attaches to the persisted run). Without persistence the
        worker comes back with no state for the job: the controller cannot
        verify liveness and marks it lost (Phase Failed, Reason JobLost,
        worker.status 'lost') -- it never stays Running forever
        (internal/controller/job_state.go: JobDecisionLost)."""
        job = self.get("job", name, namespace)
        if job is None:
            raise ClusterError("no such job %s" % name)
        worker = job["status"].setdefault("worker", {})
        if persist:
            # A running job's state survives on disk: the controller re-attaches
            # and it simply keeps Running (a lost job re-enters Running here).
            if worker.get("status") == "lost":
                worker["status"] = "running"
                job["status"]["phase"] = "Running"
                job["status"]["conditions"] = []
        else:
            # The controller cannot verify liveness: Phase Failed with a
            # JobLost condition (ReasonJobLost = "lost").
            worker["status"] = "lost"
            job["status"]["phase"] = "Failed"
            job["status"]["completionTime"] = _now()
            job["status"]["conditions"] = [self._cond(
                "JobLost", "True", "lost",
                "Job %s lost: no positive liveness evidence within max staleness" % name)]
        self.objects[("job", namespace, name)] = job
        return job

    def stall_abort(self, name: str, namespace: str, attempts: int = 2) -> Dict[str, Any]:
        """The controller's final stall decision (job_state.go: after
        spec.stallPolicy.maxRetries stalled attempts the job is ABORTED, not
        left Running): Phase Failed, Reason JobStalled, the run is incomplete.
        The earlier backoff/restarts are the intermediate Waiting/Restarting
        phases; this is the terminal outcome a stalled job must reach."""
        job = self.get("job", name, namespace)
        if job is None:
            raise ClusterError("no such job %s" % name)
        # The controller kills the stalled run (worker "killed") and the Job
        # ends Failed with a JobStalled condition (there is no worker "stalled"
        # status in the CRD enum; "lost" and "killed" are the only terminal
        # non-done states the controller writes).
        worker = job["status"].setdefault("worker", {})
        worker["status"] = "killed"
        job["status"]["phase"] = "Failed"
        job["status"]["completionTime"] = _now()
        job["status"]["stall"] = {"abortedAt": _now(), "attempt": attempts, "enabled": True,
                                  "maxRetries": attempts, "phase": "aborted",
                                  "message": "aborted after %d stalled attempts" % attempts}
        job["status"]["conditions"] = [self._cond(
            "JobStalled", "True", "JobStalled",
            "aborted after %d stalled attempts" % attempts),
            self._cond("Succeeded", "False", "JobStalled",
                       "aborted after %d stalled attempts" % attempts)]
        self.objects[("job", namespace, name)] = job
        return job

    def restart_controller(self) -> None:
        """Simulate the operator restarting: no state is lost (the API server is
        the source of truth), so a job mid-run keeps running; nothing changes
        for a job already at a terminal phase."""
        for obj in self.objects.values():
            if obj.get("kind") != "Job":
                continue
            status = obj.get("status") or {}
            if status.get("phase") == "Running" and \
                    (status.get("worker") or {}).get("status") not in ("running", "lost"):
                raise ClusterError("controller restart lost a running job's state")

    def purge_job_row(self, name: str, namespace: str) -> None:
        """Simulate the worker losing its in-memory row for a job (the worker
        restarts without persistence and forgets the job). The Job CR stays,
        so the controller must classify the job as lost -- it cannot keep it
        Running with no reachable worker state."""
        job = self.get("job", name, namespace)
        if job is None:
            raise ClusterError("no such job %s" % name)
        worker = job["status"].setdefault("worker", {})
        worker["status"] = "lost"
        job["status"]["phase"] = "Failed"
        job["status"]["completionTime"] = _now()
        job["status"]["conditions"] = [self._cond(
            "JobLost", "True", "lost",
            "Job %s lost: no positive liveness evidence within max staleness" % name)]
        self.objects[("job", namespace, name)] = job

    def _run_job(self, job: Dict[str, Any], scenario: str, engine: str, prompt: str,
                 max_runtime: Optional[float] = None) -> None:
        name = job["metadata"]["name"]
        wt = self.worktrees[name]
        argv, stdin_line = build_job_argv(engine, prompt, wt.root)
        env = dict(os.environ)
        env["MOCK_ENGINE_SCENARIO"] = scenario
        env["MOCK_ENGINE_PROMPT"] = prompt
        env["HOME"] = os.path.join(self.root, "home", name)
        os.makedirs(env["HOME"], exist_ok=True)
        try:
            proc = subprocess.run(argv, input=(stdin_line + "\n") if stdin_line else None,
                                  capture_output=True, text=True, cwd=wt.root, env=env, timeout=60)
            log = proc.stdout
            rc = proc.returncode
        except subprocess.TimeoutExpired:
            log, rc = "", 124
        status = classify_log(engine, log, rc)
        resp, usage = extract_response_and_usage(engine, log)
        worker = job["status"]["worker"]
        worker["engine"] = engine
        worker["model"] = model_for(scenario)
        worker["conversationId"] = extract_conversation_id(engine, log)
        worker["result"] = resp
        if usage:
            worker["usage"] = normalize_usage(engine, usage)
        # The raw engine log and the first error line live in the worker
        # process (surfaced via /session and /job-log in the product), NOT in
        # the Job CR -- status.worker has no log/error fields in the CRD.
        m = self.meta.setdefault(name, {})
        m["log"] = log
        if status in ("failed", "quota-exhausted"):
            m["error"] = _first_error_text(log)
        # A silent run (the scripted model went quiet) keeps the engine
        # process alive: classify_log reports "incomplete", but the scenario
        # contract says the run never reached a terminal state. If it also
        # outlives Job.spec.timeout the controller stops it (handleTimeout:
        # Stopped/Timeout); otherwise the Job stays Running (the product's
        # stall detector is a later phase).
        if scenario_status(scenario) == "stall":
            worker["status"] = "running"
            if max_runtime is not None:
                self._set_terminal(job, status, max_runtime)
                return
            job["status"]["phase"] = "Running"
            self._set_cond(job, "Ready", "False", "PodPending", "waiting for work")
            return
        worker["status"] = status
        self._set_terminal(job, status, max_runtime)

    def _set_terminal(self, job: Dict[str, Any], status: str,
                      max_runtime: Optional[float] = None) -> None:
        worker = job["status"]["worker"]
        if max_runtime is not None:
            # the run outlived Job.spec.timeout: the controller deletes the
            # pod and marks Stopped/Timeout (handleTimeout).
            worker["status"] = "incomplete"
            job["status"]["phase"] = "Completed"
            job["status"]["completionTime"] = _now()
            self._set_cond(job, "Stopped", "True", "Timeout",
                           "Job stopped: exceeded max runtime %ss" % int(max_runtime))
            key = ("job", job["metadata"]["namespace"], job["metadata"]["name"])
            self.objects[key] = job
            return
        # The controller's terminal mapping (job_sync.go): every finished run
        # ends Phase Completed EXCEPT a lost job, which ends Failed.
        job["status"]["phase"] = "Completed" if status != "lost" else "Failed"
        job["status"]["completionTime"] = _now()
        if status == "done":
            self._set_cond(job, "Succeeded", "True", "Completed", "Job completed successfully")
        elif status == "killed":
            self._set_cond(job, "Stopped", "True", "Killed", "Job killed")
        elif status == "self-terminated":
            self._set_cond(job, "Stopped", "True", "SelfTerminated", "engine self-terminated")
        elif status == "failed":
            self._set_cond(job, "Succeeded", "False", "JobFailed", "Job failed")
        elif status == "incomplete":
            self._set_cond(job, "Succeeded", "False", "JobIncomplete", "Job incomplete")
        elif status == "quota-exhausted":
            self._set_cond(job, "Succeeded", "False", "QuotaExhausted", "Job quota exhausted")
        elif status == "lost":
            self._set_cond(job, "JobLost", "True", "lost", "Job lost")
        key = ("job", job["metadata"]["namespace"], job["metadata"]["name"])
        self.objects[key] = job


class FakeREST(RESTMixin):
    """Implements the J1-J4 controller routes against a FakeCluster."""

    def __init__(self, cluster: FakeCluster, namespace: str) -> None:
        self.cluster = cluster
        self.namespace = namespace

    # -- helpers -----------------------------------------------------------
    def _job(self, name: str) -> Optional[Dict[str, Any]]:
        return self.cluster.get("job", name, self.namespace)

    def _ok(self, obj: Any, status: int = 200) -> Tuple[int, Dict[str, str], bytes]:
        body = json.dumps(obj).encode("utf-8")
        return status, {"Content-Type": "application/json"}, body

    def _text(self, text: str, status: int = 200) -> Tuple[int, Dict[str, str], bytes]:
        return status, {"Content-Type": "text/plain; charset=utf-8"}, text.encode("utf-8")

    def _err(self, msg: str, status: int, error: str = "NotFound") -> Tuple[int, Dict[str, str], bytes]:
        # The operator's ErrorResponse (internal/server/types/types.go) uses
        # lowercase json tags: {error, message, code}.
        return self._ok({"error": error, "message": msg, "code": status}, status)

    def _werr(self, msg: str, status: int) -> Tuple[int, Dict[str, str], bytes]:
        # writeWorkerError passthrough: worker 4xx/501/503 errors surface as
        # {error: "WorkerError", message: "kubeadp api error (status <s>, code
        # unsupported): <worker msg>", code: <s>} (common.go).
        return self._ok({"error": "WorkerError",
                         "message": "kubeadp api error (status %d, code unsupported): %s" % (status, msg),
                         "code": status}, status)

    # -- routes ------------------------------------------------------------
    def request(self, method: str, path: str, body: Optional[Any] = None,
                params: Optional[Dict[str, str]] = None) -> Tuple[int, Dict[str, str], bytes]:
        params = params or {}
        m = re.match(r"^/api/v1/namespaces/[^/]+/agents/([^/]+)/worker/projects$", path)
        if m and method == "GET":
            agent = m.group(1)
            return self._ok(self.cluster.worker_projects(agent, self.namespace))
        m = re.match(
            r"^/api/v1/namespaces/[^/]+/agents/([^/]+)/worker/"
            r"(models|auth/status|auth/start|auth/code|auth/cancel|quota|quota/refresh"
            r"|info|capabilities|remote-control/status|remote-control/enable|remote-control/disable)$",
            path)
        if m:
            agent, sub = m.group(1), m.group(2)
            handler = {
                "models": self._w_models,
                "auth/status": self._w_auth_status,
                "auth/start": self._w_auth_start,
                "auth/code": self._w_auth_code,
                "auth/cancel": self._w_auth_cancel,
                "quota": self._w_quota,
                "quota/refresh": self._w_quota_refresh,
                "info": self._w_info,
                "capabilities": self._w_capabilities,
                "remote-control/status": self._w_rc_status,
                "remote-control/enable": self._w_rc_enable,
                "remote-control/disable": self._w_rc_disable,
            }[sub]
            return handler(agent, body, params)
        m = re.match(r"^/api/v1/namespaces/[^/]+/agents/([^/]+)/quota/refresh$", path)
        if m and method == "POST":
            return self._w_quota_refresh(m.group(1), body, params)
        m = re.match(r"^/api/v1/namespaces/[^/]+/jobs$", path)
        if m and method == "GET":
            jobs = self.cluster.list("job", self.namespace)
            return self._ok({"jobs": [job_to_response(j) for j in jobs],
                             "total": len(jobs),
                             "pagination": {"limit": 0, "offset": 0,
                                            "totalCount": len(jobs), "hasMore": False}})
        m = re.match(r"^/api/v1/namespaces/[^/]+/jobs/([^/]+)$", path)
        if m and method == "GET":
            job = self._job(m.group(1))
            if job is None:
                return self._err("job %s not found" % m.group(1), 404)
            # The default GET returns the TRANSFORMED JobResponse, never the
            # raw CR (job_handler.go Get / jobToResponse).
            return self._ok(job_to_response(job))
        # /session/messages is a two-segment subresource (the generic name
        # capture below would swallow "session" as part of the job name).
        m = re.match(r"^/api/v1/namespaces/[^/]+/jobs/([^/]+)/session/messages$", path)
        if m and method == "GET":
            job = self._job(m.group(1))
            if job is None:
                return self._err("job not found", 404)
            return self._r_get_session_messages(job, m.group(1), {}, params)
        m = re.match(r"^/api/v1/namespaces/[^/]+/jobs/([^/]+)/([A-Za-z0-9_-]+)$", path)
        if not m:
            return self._err("unknown route %s %s" % (method, path), 404)
        name, sub = m.group(1), m.group(2)
        job = self._job(name)
        if job is None:
            return self._err("job not found", 404)
        # The operator's chi subroutes include hyphenated names (job-log,
        # quota-override); the matching fake method uses an underscore.
        handler = getattr(self, "_r_%s_%s" % (method.lower(), sub.replace("-", "_")), None)
        if handler is None:
            # The operator's chi router has no such subroute: it 404s (there
            # is no /jobs/{n}/result, no /jobs/{n}/log, etc.).
            return self._err("the server could not find the requested route", 404, error="NotFound")
        return handler(job, name, body or {}, params)

    def get_sse(self, path: str, timeout_s: float = 10.0) -> Tuple[int, List[Tuple[str, str]]]:
        status, _h, body = self.request("GET", path)
        events: List[Tuple[str, str]] = []
        kind = "message"
        data_lines: List[str] = []
        for line in body.decode("utf-8", "replace").splitlines():
            if line.startswith("event: "):
                kind = line[7:].strip()
            elif line.startswith("data: "):
                data_lines.append(line[6:])
            elif line == "":
                if data_lines:
                    events.append((kind, "\n".join(data_lines)))
                kind = "message"
                data_lines = []
        if data_lines:
            events.append((kind, "\n".join(data_lines)))
        return status, events

    # -- agent-worker proxy routes (J6: the worker's own surfaces) --------
    # The controller proxies these to the agent's worker; the engine is the
    # agent's spec.engine (never another agent's, never a cross-engine
    # fallback -- server/mod.rs models_cmd / check_auth_supported /
    # check_remote_control_supported).
    def _agent_engine(self, agent: str) -> str:
        agent_obj = self.cluster.get("agent", agent, self.namespace)
        engine = ((agent_obj or {}).get("spec") or {}).get("engine", "") or "agy"
        return engine

    def _w_unsupported(self, kind: str, engine: str):
        # The worker returns 501 {"error": "<kind> is not supported by engine
        # <e>", "code": "unsupported"} (server/mod.rs); the operator proxies
        # it verbatim with writeWorkerError's wrapping message.
        return self._werr("%s is not supported by engine %s" % (kind, engine), 501)

    def _w_models(self, agent, body, params):
        engine = self._agent_engine(agent)
        # /worker/models writeJSONs the RAW bare []ModelEntry (no wrapper).
        models = [{"id": mid, "label": label} for mid, label in ENGINE_MODELS.get(engine, [])]
        return self._ok(models)

    def _w_auth_status(self, agent, body, params):
        engine = self._agent_engine(agent)
        if not ENGINE_SUPPORTS.get(engine, {}).get("auth"):
            return self._w_unsupported("auth", engine)
        return self._ok({"authenticated": False})

    def _w_auth_start(self, agent, body, params):
        engine = self._agent_engine(agent)
        if not ENGINE_SUPPORTS.get(engine, {}).get("auth"):
            return self._w_unsupported("auth", engine)
        return self._ok({"authenticated": False,
                          "oauth_url": "https://auth.mock/%s/start" % engine})

    def _w_auth_code(self, agent, body, params):
        engine = self._agent_engine(agent)
        if not ENGINE_SUPPORTS.get(engine, {}).get("auth"):
            return self._w_unsupported("auth", engine)
        return self._ok({"status": "ok"})

    def _w_auth_cancel(self, agent, body, params):
        engine = self._agent_engine(agent)
        if not ENGINE_SUPPORTS.get(engine, {}).get("auth"):
            return self._w_unsupported("auth", engine)
        return self._ok({"status": "cancelled"})

    def _w_quota(self, agent, body, params):
        engine = self._agent_engine(agent)
        # /worker/quota writeJSONs the raw QuotaResponse.
        return self._ok({"buckets": [{"name": "requests", "limit": 1000, "used": 12}],
                         "fetched_at": "2026-01-01T10:00:00Z",
                         "pacing": {"active": False},
                         "snapshots": [{"engine": engine, "provider": "mock"}],
                         "decision": {"mode": "requests", "allowed": True,
                                       "reasons": ["within quota"]}})

    def _w_quota_refresh(self, agent, body, params):
        engine = self._agent_engine(agent)
        # /agents/{n}/quota and /agents/{n}/quota/refresh return the operator's
        # quotaV2Response {enforcement, snapshots, decision, status}.
        return self._ok({"enforcement": "Off",
                         "snapshots": [{"engine": engine, "provider": "mock",
                                        "fetched_at": "2026-01-01T10:00:01Z"}],
                         "decision": {"allowed": True, "reasons": ["within quota"]},
                         "status": "ok"})

    def _w_info(self, agent, body, params):
        # /worker/info writeJSONs the raw ServerInfo (src/kubeadp-agent
        # commands/info.rs): config / disk / instructions / sandbox / ... and
        # NOTHING else (there is no "mounts" field).
        engine = self._agent_engine(agent)
        disk = self.cluster.default_disk()
        return self._ok({"boot_id": "fake-boot",
                         "config": {"workspace_root": "/workspace",
                                    "jobs_dir_name": ".agent-jobs"},
                         "capacity": {"engine": engine},
                         "disk": {"workspace_root": dict(disk)},
                         "auth": {},
                         "toolchains": {},
                         "sandbox": {},
                         "instructions": _instructions_state()})

    def _w_capabilities(self, agent, body, params):
        engine = self._agent_engine(agent)
        sup = ENGINE_SUPPORTS.get(engine, {})
        return self._ok({"capabilities": [
            {"engine": engine,
             "endpoints": {"auth": sup.get("auth", False),
                           "remote_control": sup.get("remote_control", False)}}],
                         "engines": [engine],
                         "defaults": {"model": ENGINE_MODELS.get(engine, [["default", "Default"]])[0][0]},
                         "features": []})

    def _w_rc_status(self, agent, body, params):
        engine = self._agent_engine(agent)
        if not ENGINE_SUPPORTS.get(engine, {}).get("remote_control"):
            return self._w_unsupported("remote control", engine)
        return self._ok({"enabled": False, "suppressed": False, "status": "off"})

    def _w_rc_enable(self, agent, body, params):
        engine = self._agent_engine(agent)
        if not ENGINE_SUPPORTS.get(engine, {}).get("remote_control"):
            return self._w_unsupported("remote control", engine)
        return self._ok({"status": "enabled"})

    def _w_rc_disable(self, agent, body, params):
        engine = self._agent_engine(agent)
        if not ENGINE_SUPPORTS.get(engine, {}).get("remote_control"):
            return self._w_unsupported("remote control", engine)
        return self._ok({"status": "disabled"})

    # -- GET subresources (J1) --------------------------------------------
    def _r_get_job_log(self, job, name, body, params):
        # The operator's job log surface is /jobs/{n}/job-log (job_actions.go
        # Log): {"log": str, "next_offset": N}. There is no /jobs/{n}/log.
        joblog = self.cluster.meta.get(name, {}).get("log", "")
        try:
            offset = int(params.get("offset", "0"))
        except ValueError:
            offset = 0
        if offset and offset <= len(joblog):
            joblog = joblog[offset:]
        return self._ok({"log": joblog, "next_offset": 0})

    _r_get_log = _r_get_job_log  # alias: the fake keeps a dead /log too, harmlessly

    def _r_get_events(self, job, name, body, params):
        """Emit the worker's real SSE wire format (src/server/events.rs):
        `event: <kind>` where kind is the worker Event's `kind` field
        (status|log|end), and the data line is the FULL Event object
        {kind, status, elapsed_seconds, offset, text}."""
        worker = job["status"].get("worker") or {}
        log = self.cluster.meta.get(name, {}).get("log", "")
        status = worker.get("status", "running")
        out = io.StringIO()
        out.write("event: status\ndata: ")
        out.write(json.dumps({"kind": "status", "status": "running", "elapsed_seconds": 0}) + "\n\n")
        out.write("event: log\ndata: ")
        out.write(json.dumps({"kind": "log", "status": "running", "elapsed_seconds": 1,
                              "offset": len(log.encode("utf-8")), "text": log}) + "\n\n")
        if status != "running":
            out.write("event: end\ndata: ")
            out.write(json.dumps({"kind": "end", "status": status}) + "\n\n")
        return 200, {"Content-Type": "text/event-stream"}, out.getvalue().encode("utf-8")

    def _r_get_files(self, job, name, body, params):
        # Mirror the worker files listing: name = path relative to the listed
        # directory (root by default); directories first, then names; depth
        # (default 1) = how many levels below the root are listed.
        wt = self.cluster.worktrees[name]
        try:
            depth = int(params.get("depth", "1"))
        except ValueError:
            depth = 1
        depth = max(1, min(depth, 8))
        entries = []

        def walk(rel: str, depth_left: int) -> None:
            if depth_left <= 0:
                return
            full = os.path.join(wt.root, rel) if rel else wt.root
            if not os.path.isdir(full):
                return
            names = sorted(n for n in os.listdir(full) if n != ".git")
            dirs = [n for n in names if os.path.isdir(os.path.join(full, n))]
            files = [n for n in names if not os.path.isdir(os.path.join(full, n))]
            for n in dirs:
                rel_name = rel + "/" + n if rel else n
                p = os.path.join(full, n)
                entries.append({"name": rel_name, "type": "d",
                                "size": os.path.getsize(p),
                                "mtime": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(os.path.getmtime(p)))})
            for n in files:
                rel_name = rel + "/" + n if rel else n
                p = os.path.join(full, n)
                entries.append({"name": rel_name, "type": "f",
                                "size": os.path.getsize(p),
                                "mtime": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(os.path.getmtime(p)))})
            for n in dirs:
                walk(rel + "/" + n if rel else n, depth_left - 1)

        walk("", depth)
        return self._ok(entries)

    def _r_get_cat(self, job, name, body, params):
        path = params.get("path", "")
        if not path:
            return self._err("path required", 400)
        wt = self.cluster.worktrees[name]
        if not wt.exists(path):
            return self._err("no such file", 404)
        return self._text(wt.read(path))

    def _r_get_diff(self, job, name, body, params):
        wt = self.cluster.worktrees[name]
        base: Dict[str, str] = self.cluster.meta.get(name, {}).get("_base", {})
        current = wt.all_files()
        diff_lines = []
        for rel in sorted(set(base) | set(current)):
            a = base.get(rel, "").splitlines(keepends=True)
            b = current.get(rel, "").splitlines(keepends=True)
            if a == b:
                continue
            diff_lines.extend(difflib.unified_diff(a, b, fromfile="a/" + rel, tofile="b/" + rel))
        diff_text = "".join(diff_lines)
        if params.get("stat") == "true":
            # The worker's ?stat=true returns PLAIN TEXT stat lines
            # (`{status}  {size:>w}  {path}`, size right-aligned), not JSON
            # (src/kubeadp-agent diff.rs format_stat_lines).
            lines = []
            for rel in sorted(set(base) | set(current)):
                if base.get(rel) == current.get(rel):
                    continue
                size = len(current.get(rel, "").encode("utf-8"))
                st = "A" if rel not in base else ("D" if rel not in current else "M")
                lines.append((st, size, rel))
            if not lines:
                return self._text("")
            width = max(max(len(str(s)) for _st, s, _p in lines), 4)
            return self._text("\n".join("%s  %*d  %s" % (st, width, size, path)
                                         for st, size, path in lines) + "\n")
        return self._text(diff_text)

    def _r_get_export(self, job, name, body, params):
        wt = self.cluster.worktrees[name]
        message = params.get("message", "")
        fmt = params.get("format", "")
        # The operator (job_actions.go Export) accepts only tar/patch and
        # rejects anything else with 400 before reaching the worker; the fake
        # mirrors the real worker's format semantics (default patch, tar as
        # documented).
        if fmt not in ("", "tar", "patch"):
            return self._ok({"error": "WorkerError",
                             "message": 'unsupported export format %r' % fmt, "code": 400}, 400)
        # The worker refuses to export a worktree with uncommitted changes,
        # unless a commit message is given: then it commits first (export.rs),
        # exactly like an explicit /commit action, and exports from the new base.
        committed = bool(((job.get("status") or {}).get("worker") or {}).get("commit"))
        if message and not committed:
            m = self.cluster.meta.setdefault(name, {})
            worker = job["status"].setdefault("worker", {})
            snapshot = wt.all_files()
            sha = hashlib.sha256(json.dumps(snapshot, sort_keys=True).encode()).hexdigest()[:12]
            m["_base"] = snapshot
            worker["commit"] = sha
            worker.setdefault("commits", []).append(sha)
            self.cluster.record_action(job, "commit")
            committed = True
        if wt.all_files() and not committed:
            return self._ok({"error": "WorkerError",
                             "message": "kubeadp api error (status 400, code export_uncommitted): "
                                        "Job has uncommitted changes", "code": 400}, 400)
        if fmt == "patch":
            # A git format-patch stream, passed through by the operator as
            # text/x-patch without gzip (job_actions.go Export).
            base = self.cluster.meta.get(name, {}).get("_base", {})
            current = wt.all_files()
            diff_lines = []
            for rel in sorted(set(base) | set(current)):
                a = base.get(rel, "").splitlines(keepends=True)
                b = current.get(rel, "").splitlines(keepends=True)
                if a == b:
                    continue
                diff_lines.extend(difflib.unified_diff(a, b, fromfile="a/" + rel, tofile="b/" + rel))
            patch_text = "".join(diff_lines)
            job_id = (job.get("status") or {}).get("jobId") or name
            return 200, {"Content-Type": "text/x-patch; charset=utf-8",
                         "Content-Disposition": 'attachment; filename="%s-%s.patch"' % (name, job_id)}, \
                patch_text.encode("utf-8")
        buf = io.BytesIO()
        with tarfile.open(fileobj=buf, mode="w") as tf:
            for rel in sorted(wt.all_files().keys()):
                tf.add(os.path.join(wt.root, rel), arcname=rel)
        gz = gzip.compress(buf.getvalue())
        # The operator names the archive "<jobName>-<jobID>.tar.gz" where
        # jobID is status.jobId (job_actions.go Export).
        job_id = (job.get("status") or {}).get("jobId") or name
        return 200, {"Content-Type": "application/gzip",
                      "Content-Disposition": 'attachment; filename="%s-%s.tar.gz"' % (name, job_id)}, gz

    # NOTE: there is no /jobs/{n}/result route in the operator; the fake
    # deliberately has no _r_get_result, so an unknown /result request falls
    # through to the 501 "unsupported fake route" error like a real 404 would.

    # -- GET subresources (J2/J3) -----------------------------------------
    def _r_get_todo(self, job, name, body, params):
        # The job's structured /todo, mirroring the fixed worker (KA-104): the
        # emulated todo store is empty for jobs, so the worker falls back to
        # extract_todos over the job's native log (the model's last TodoWrite).
        # The operator unwraps the worker's data to a bare JSON array.
        worker = job["status"].get("worker") or {}
        todos = extract_todos(worker.get("engine", "agy"),
                              self.cluster.meta.get(name, {}).get("log", ""))
        return self._ok(todos)

    def _r_get_session(self, job, name, body, params):
        # The operator's /session returns the RAW worker Job JSON
        # (job_session_handler.go GetSession: writeJSON(wjob)), snake_case.
        worker = job["status"].get("worker") or {}
        spec = job.get("spec") or {}
        status = (job.get("status") or {})
        phase = status.get("phase", "")
        wstatus = worker.get("status", "running")
        exit_code = 0 if wstatus in ("done", "incomplete") else 1
        m = self.cluster.meta.get(name, {})
        return self._ok({
            "job_id": status.get("jobId") or name,
            "status": wstatus,
            "project": spec.get("project", ""),
            "prompt": spec.get("description", ""),
            "engine": worker.get("engine", ""),
            "created_at": (job.get("metadata") or {}).get("creationTimestamp", ""),
            "started_at": status.get("startTime", ""),
            "completed_at": status.get("completionTime", ""),
            "exit_code": exit_code,
            "error": m.get("error", ""),
            "origin": "job",
            "live": {"pid_alive": phase == "Running",
                      "pid_start_time_match": phase == "Running",
                      "last_activity_at": worker.get("finishedAt", "")},
        })

    def _r_get_session_messages(self, job, name, body, params):
        # The worker /log proxy: plain text.
        return self._text(self.cluster.meta.get(name, {}).get("log", ""))

    # -- POST: stop (J2) ----------------------------------------------------
    def _r_post_stop(self, job, name, body, params):
        # The operator only stops a Running job (job_handler.go Stop); a
        # Queued or terminal job gets a 400 "Job is not running".
        phase = (job.get("status") or {}).get("phase", "")
        if phase != "Running":
            return self._err("Job is not running", 400, error="BadRequest")
        self.cluster.stop_job(job)
        self.cluster.record_action(job, "stop")
        return self._ok(job_to_response(job))

    # -- POST actions (J1 + J2) -------------------------------------------
    def _do_action(self, job, name, action_type: str, body: Dict[str, Any]) -> Tuple[int, Dict[str, str], bytes]:
        wt = self.cluster.worktrees[name]
        worker = job["status"].setdefault("worker", {})
        m = self.cluster.meta.setdefault(name, {})
        if action_type == "commit":
            # The commit message is OPTIONAL in the operator's CommitRequest.
            snapshot = wt.all_files()
            sha = hashlib.sha256(json.dumps(snapshot, sort_keys=True).encode()).hexdigest()[:12]
            m["_base"] = snapshot
            worker["commit"] = sha
            worker.setdefault("commits", []).append(sha)
            self.cluster.record_action(job, "commit")
            return self._ok({"status": "committed", "actionId": str(uuid.uuid4())[:8]})
        if action_type == "discard":
            files = body.get("files")
            if not files:
                return self._err("files required", 400)
            for rel in files:
                wt.remove(rel)
            self.cluster.record_action(job, "discard")
            return self._ok({"status": "discarded", "actionId": str(uuid.uuid4())[:8]})
        if action_type == "review":
            self.cluster.record_action(job, "review")
            return self._ok({"status": "reviewed", "actionId": str(uuid.uuid4())[:8]})
        if action_type == "retry":
            prompt = body.get("prompt", "")
            self.cluster.retry_job(job, prompt or ("scenario:%s" % (body.get("scenario") or "noop")))
            self.cluster.record_action(job, "retry")
            return self._ok({"status": "retried", "actionId": str(uuid.uuid4())[:8]})
        if action_type == "kill":
            worker["status"] = "killed"
            job["status"]["phase"] = "Completed"
            job["status"]["completionTime"] = _now()
            self.cluster.record_action(job, "kill")
            self.cluster._set_cond(job, "Stopped", "True", "Killed", "Job killed")
            # Killing cancels a still-waiting retry (job_actions.go:191-193):
            # the held ActionQueued retry is recorded as cancelled, not run.
            if any((c or {}).get("type") == "ActionQueued"
                   for c in (job["status"].get("conditions") or [])):
                job["status"]["actions"].append({"id": str(uuid.uuid4())[:8],
                                                 "type": "retry",
                                                 "error": "cancelled while waiting",
                                                 "time": _now()})
                self.cluster._drop_cond(job, "ActionQueued")
            return self._ok({"status": "killed", "actionId": str(uuid.uuid4())[:8]})
        if action_type == "interrupt":
            if worker.get("status") != "running":
                return self._err("job is not running", 409, error="ActionFailed")
            # The interrupt terminates the engine process but the Job does not
            # complete (the run is incomplete, not done): the worker status
            # flips to incomplete and the Job keeps its Running phase, with a
            # Stopped/UserStopped condition recorded.
            worker["status"] = "incomplete"
            self.cluster._set_cond(job, "Stopped", "True", "UserStopped", "Job interrupted by user")
            self.cluster.record_action(job, "interrupt")
            return self._ok({"status": "interrupted", "actionId": str(uuid.uuid4())[:8]})
        if action_type == "pause":
            if worker.get("status") != "running":
                return self._err("job is not running", 409, error="ActionFailed")
            # The operator records the pause as an action; the worker keeps
            # status "running" (the CRD enum has no "paused" worker state).
            self.cluster.record_action(job, "pause")
            return self._ok({"status": "paused", "actionId": str(uuid.uuid4())[:8]})
        if action_type == "resume":
            if worker.get("status") != "running":
                return self._err("job is not running", 409, error="ActionFailed")
            self.cluster.record_action(job, "resume")
            return self._ok({"status": "resumed", "actionId": str(uuid.uuid4())[:8]})
        if action_type == "message":
            text = body.get("text", "")
            if not text:
                return self._err("text required", 400)
            # The sent message lands in the engine (visible in /session
            # messages); the Job CR has no worker.message field, so the fake
            # keeps it in the per-job meta.
            m.setdefault("message", []).append(text)
            self.cluster.record_action(job, "message")
            return self._ok({"status": "sent", "actionId": str(uuid.uuid4())[:8]})
        if action_type == "compact":
            m["compacted"] = True
            self.cluster.record_action(job, "compact")
            return self._ok({"status": "compacted", "actionId": str(uuid.uuid4())[:8]})
        if action_type == "fork":
            try:
                self.cluster.fork_job(job, self.namespace)
            except ClusterError as e:
                return self._err(str(e), 409, error="ActionFailed")
            self.cluster.record_action(job, "fork")
            return self._ok({"status": "fork requested", "actionId": str(uuid.uuid4())[:8]})
        if action_type == "revert":
            commit = body.get("commit", "")
            if commit:
                snapshot = m.get("_base")
                if not snapshot:
                    return self._err("no such commit", 400)
                m["pre_revert"] = wt.all_files()
                wt.clear()
                for rel, content in snapshot.items():
                    wt.write(rel, content)
                worker["commit"] = commit
                self.cluster.record_action(job, "revert")
                return self._ok({"status": "reverted", "actionId": str(uuid.uuid4())[:8]})
            # revert with no commit: back to the pre-job base (empty)
            m["pre_revert"] = wt.all_files()
            wt.clear()
            m["_base"] = {}
            self.cluster.record_action(job, "revert")
            return self._ok({"status": "reverted", "actionId": str(uuid.uuid4())[:8]})
        if action_type == "unrevert":
            pre_revert = m.get("pre_revert")
            if not pre_revert:
                return self._err("nothing to unrevert", 409, error="ActionFailed")
            wt.clear()
            for rel, content in pre_revert.items():
                wt.write(rel, content)
            m.pop("pre_revert", None)
            self.cluster.record_action(job, "unrevert")
            return self._ok({"status": "unreverted", "actionId": str(uuid.uuid4())[:8]})
        return self._err("unsupported fake action %s" % action_type, 501, error="ActionFailed")

    def _r_post_commit(self, job, name, body, params):
        return self._do_action(job, name, "commit", body if isinstance(body, dict) else {})

    def _r_post_discard(self, job, name, body, params):
        return self._do_action(job, name, "discard", body if isinstance(body, dict) else {})

    def _r_post_review(self, job, name, body, params):
        return self._do_action(job, name, "review", body if isinstance(body, dict) else {})

    def _r_post_retry(self, job, name, body, params):
        return self._do_action(job, name, "retry", body if isinstance(body, dict) else {})

    def _r_post_kill(self, job, name, body, params):
        return self._do_action(job, name, "kill", body if isinstance(body, dict) else {})

    def _r_post_interrupt(self, job, name, body, params):
        return self._do_action(job, name, "interrupt", body if isinstance(body, dict) else {})

    def _r_post_pause(self, job, name, body, params):
        b = body if isinstance(body, dict) else {}
        # the operator maps POST /pause{paused:false} to the resume action
        if b.get("paused") is False:
            return self._do_action(job, name, "resume", b)
        return self._do_action(job, name, "pause", b)

    def _r_post_resume(self, job, name, body, params):
        return self._do_action(job, name, "resume", body if isinstance(body, dict) else {})

    def _r_post_message(self, job, name, body, params):
        return self._do_action(job, name, "message", body if isinstance(body, dict) else {})

    def _r_post_compact(self, job, name, body, params):
        return self._do_action(job, name, "compact", body if isinstance(body, dict) else {})

    def _r_post_fork(self, job, name, body, params):
        return self._do_action(job, name, "fork", body if isinstance(body, dict) else {})

    def _r_post_revert(self, job, name, body, params):
        return self._do_action(job, name, "revert", body if isinstance(body, dict) else {})

    def _r_post_unrevert(self, job, name, body, params):
        return self._do_action(job, name, "unrevert", body if isinstance(body, dict) else {})
