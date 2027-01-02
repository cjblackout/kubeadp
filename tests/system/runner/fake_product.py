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
import sys

_SYSTEM_DIR = os.path.normpath(os.path.join(os.path.dirname(os.path.abspath(__file__)), ".."))
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from lib.wait import poll_until
import tarfile
import time
import uuid
from typing import Any, Dict, List, Optional, Tuple

import agent_image
from crd_validate import validate_cr
from rest import RESTMixin
from truth import ClusterError, DEFAULT_PROJECT, PodFS


# Defaulting: the API server fills spec defaults at admission time. Mirror
# that so a stored read-back in the fake matches a real cluster's answer.
_DEFAULTS_CACHE: Dict[str, Any] = {"loaded": False, "by_kind": {}}


def _crd_defaults() -> Dict[str, Any]:
    if not _DEFAULTS_CACHE["loaded"]:
        _DEFAULTS_CACHE["loaded"] = True
        try:
            sys.path.insert(0, str(
                __import__("pathlib").Path(__file__).resolve().parents[2]
                / "coverage"))
            import surfaces  # tests/coverage/surfaces.py
            for c in surfaces.load_crds():
                _DEFAULTS_CACHE["by_kind"][c["kind"]] = [
                    (d["path"], d["value"]) for d in c["defaults"]]
        except Exception:
            pass
    return _DEFAULTS_CACHE["by_kind"]


def _apply_spec_defaults(obj: Dict[str, Any]) -> None:
    """Fill absent spec fields with the CRD's declared defaults.

    Only when the parent chain already exists: the API server does not
    conjure a parent (spec.share) just to set a leaf default (readOnly) —
    a freshly created parent would violate the schema's required siblings.
    """
    for path, value in _crd_defaults().get(obj.get("kind"), []):
        if "[]" in path or ".*" in path:
            continue
        parts = path.split(".")
        node: Any = obj
        ok = True
        for part in parts[:-1]:
            if not isinstance(node, dict) or part not in node:
                ok = False
                break
            node = node[part]
        if ok and isinstance(node, dict) and parts[-1] not in node:
            node[parts[-1]] = json.loads(json.dumps(value))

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
    transformed shape, with status-side agentRef overriding spec."""
    meta = job.get("metadata") or {}
    spec = job.get("spec") or {}
    status = job.get("status") or {}
    resp: Dict[str, Any] = {
        "name": meta.get("name", ""),
        "namespace": meta.get("namespace", ""),
        "phase": status.get("phase", ""),
    }
    if spec.get("displayName"):
        resp["displayName"] = spec["displayName"]
    if spec.get("description"):
        resp["description"] = spec["description"]
    if spec.get("timeout"):
        resp["timeout"] = spec["timeout"]
    if spec.get("agentRef"):
        resp["agentRef"] = {"name": spec["agentRef"].get("name", "")}
    if status.get("agentRef"):
        resp["agentRef"] = {"name": status["agentRef"].get("name", "")}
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
# Flags mirror src/kubeadp-agent/src/engine/mod.rs: every engine has a native
# login (supports_auth). The worker's old remote-control daemon routes are
# gone (404); remote control is per-session, reported in the AgentSession
# status. The model list is per engine and never falls back across engines
# (server/mod.rs models_cmd: "never a cross-engine fallback").
# ---------------------------------------------------------------------------
ENGINE_MODELS = {
    "antigravity": [("mock-model-a", "Mock Model A"), ("mock-model-b", "Mock Model B")],
    "claude-code": [("mock-model-a", "Mock Model A")],
    "opencode": [("mock/provider-a", "Mock Provider A"),
                 ("mock/provider-b", "Mock Provider B")],
}
# Every engine has a native login (antigravity OAuth flow, claude `auth login`, opencode
# `auth login` device flow) -- the worker's auth surfaces are engine-native, not
# an antigravity-only fallback (KA-123).
ENGINE_SUPPORTS = {
    "antigravity": {"auth": True},
    "claude-code": {"auth": True},
    "opencode": {"auth": True},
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
    if engine == "antigravity":
        argv = [mock, "--dangerously-skip-permissions", "--mode", "default", "--output-format", "stream-json"]
        if resume:
            argv += ["--continue"]
        else:
            argv += ["-p", prompt]
        return argv, None
    if engine == "claude-code":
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
    if engine == "antigravity":
        if '"status":"ERROR"' in last or '"status": "ERROR"' in last:
            return "failed"
        if '"status":"SUCCESS"' in last or '"status": "SUCCESS"' in last:
            return "done"
        return "incomplete"
    if engine == "claude-code":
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
    if engine == "antigravity":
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
    if engine == "claude-code":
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
        if engine == "antigravity" and isinstance(obj, dict) and obj.get("event") == "init":
            return obj.get("conversation_id", "")
        if engine == "claude-code" and isinstance(obj, dict) and obj.get("type") == "system":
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
    {content, status?} (the native format has no per-item id). antigravity keeps the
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
        if engine == "antigravity":
            su = obj.get("step_update")
            if obj.get("event") == "step_update" and isinstance(su, dict) \
                    and su.get("step_type") == "tool":
                params = ((su.get("tool_info") or {}).get("parameters")) or {}
                todos = params.get("todos")
                if isinstance(todos, list):
                    parsed = [it for it in (_item(t) for t in todos) if it is not None]
                    if parsed:
                        latest = parsed
        elif engine == "claude-code":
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
    repo is checked out at ${WORKSPACE_DIR}/<project>/contexts/<repo.name> (a real git
    repo, so the worker's projects listing picks it up), carrying the ref it was
    synced at. A project without repositories gets one of its own name.
    The job's own writes land at the worktree root, outside contexts/."""
    repos: List[Dict[str, Any]] = []
    owner = ((project or {}).get("metadata") or {}).get("name") or DEFAULT_PROJECT
    if project:
        repos = ((project.get("spec") or {}).get("repos") or [])
    for repo in repos:
        _seed_repo(wt, owner, repo.get("name", ""), (repo.get("git") or {}).get("ref", "HEAD"))
    if not repos:
        _seed_repo(wt, owner, owner, "HEAD")


def _seed_repo(wt: FakeWorktree, project: str, rname: str, ref: str) -> None:
    if not rname:
        return
    base = os.path.join(wt.root, project, "contexts", rname)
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

    def read_when(self, rel: str, timeout: float = 60.0, want: Optional[str] = None) -> str:
        deadline = time.monotonic() + timeout
        while True:
            try:
                content = self.wt.read(rel)
            except OSError:
                content = ""
            if want is None:
                if content.strip():
                    return content
            elif content == want:
                return content
            if time.monotonic() >= deadline:
                return ""
            time.sleep(0.05)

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
        self._agent_boot: Dict[str, str] = {}  # J11: agent -> stable worker bootId
        # What the planes counted and emitted: the controller's counters
        # (internal/controller/metrics.go, internal/a2a/metrics.go) and the
        # events its r.Recorder emitted, so a case can read both back.
        self._events: List[Dict[str, str]] = []
        self._counters: Dict[str, float] = {}
        # The agent lifecycle the controller reconciles (agent_state.go
        # decideAgentState + agent_controller.go suspend/standby): one
        # entry per agent name, keyed like the stored object.
        self._agent_life: Dict[str, Dict[str, Any]] = {}

    # Real-only dual surfaces (present so the LINT R1-8 contract that both
    # harnesses define these methods holds). Never executed in fake mode: the
    # calling journey guards them behind ctx.env.mode == "real".
    def agent_server_pod(self, agent: str, ns: str):
        pname = "%s-server-0" % agent
        return (pname if ("pod", ns, pname) in self.objects else None), "kubeadp-agent"

    def exec_in_pod(self, pod, ns: str, cmd, container: str = None):
        # The agent image's programs are known: a command naming one the image
        # does not have (python3, sqlite3, base64, ps) is an error at once, the
        # way kubectl exec answers "executable file not found in $PATH".
        agent_image.check(cmd)
        return ""

    def cut_off(self, pod, ns: str) -> None:
        return None

    def reconnect(self, pod, ns: str) -> None:
        return None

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

    def _bump(self, metric: str, by: float = 1.0) -> None:
        """Count one product action on a metric the planes export."""
        self._counters[metric] = self._counters.get(metric, 0.0) + by

    def _emit(self, kind: str, name: str, reason: str) -> None:
        """Record an event the controller emits for the object
        (the r.Recorder.Eventf sites) so a case can read it back."""
        self._events.append({"kind": kind, "name": name, "reason": reason})

    def events_for(self, kind: str, name: str, namespace: str) -> List[str]:
        reasons: List[str] = []
        for ev in self._events:
            if ev["name"] == name and ev["kind"].lower() == kind.lower() \
                    and ev["reason"] not in reasons:
                reasons.append(ev["reason"])
        return reasons

    def server_metrics_text(self) -> str:
        """The operator server's /metrics: the controller, A2A and webhook
        registries from the fake's counters; the gauges a workflow does not
        drive carry fixed plausible values."""
        c = self._counters
        lines: List[str] = []
        for name in ("kubeadp_jobs_total", "kubeadp_job_state_decisions_total",
                     "kubeadp_quota_decisions_total", "kubeadp_a2a_messages_total",
                     "kubeadp_a2a_denied_total"):
            lines += ["# TYPE %s counter" % name, "%s %g" % (name, c.get(name, 0.0))]
        jobs = c.get("kubeadp_jobs_total", 0.0)
        if jobs:
            # The controller's duration histogram (metrics.md: exponential
            # buckets from 10s, factor 2, count 10); the fake's runs finish
            # inside the first bucket.
            lines.append("# TYPE kubeadp_job_duration_seconds histogram")
            le = 10.0
            for _ in range(10):
                lines.append('kubeadp_job_duration_seconds_bucket{le="%g"} %g'
                             % (le, jobs))
                le *= 2
            lines.append('kubeadp_job_duration_seconds_bucket{le="+Inf"} %g' % jobs)
            lines.append("kubeadp_job_duration_seconds_sum %g" % (jobs * 0.05))
            lines.append("kubeadp_job_duration_seconds_count %g" % jobs)
        for name, val in (("kubeadp_agent_capacity", 2.0),
                          ("kubeadp_agent_queue_length", 0.0),
                          ("kubeadp_quota_remaining_percent", 100.0),
                          ("kubeadp_quota_can_use_percent", 0.0),
                          ("kubeadp_webhook_certificate_ready", 1.0),
                          ("kubeadp_a2a_bundle_age_seconds", 0.0)):
            lines += ["# TYPE %s gauge" % name, "%s %g" % (name, val)]
        return "\n".join(lines) + "\n"

    def controller_metrics_text(self) -> str:
        """The controller's /metrics in the fake (same registry as server)."""
        return self.server_metrics_text()

    def agent_metrics_text(self, agent: str, namespace: str, engine: str = "") -> str:
        """The agent daemon's own /metrics (server/obs.rs names) from the
        fake's counters."""
        reqs = self._counters.get("agent_requests_total", 0.0)
        return "\n".join([
            "# TYPE agent_requests_total counter",
            "agent_requests_total %g" % reqs,
            "# TYPE agent_process_uptime_seconds gauge",
            "agent_process_uptime_seconds 120",
            "# TYPE agent_state gauge",
            'agent_state{status="idle"} 1',
            "",
        ])

    # -- generic object store --------------------------------------------
    def metrics_text(self, pod: str, namespace: str, port: int) -> str:
        """The simulation has no controller metrics to serve."""
        return ""

    def get(self, kind: str, name: str, namespace: str) -> Optional[Dict[str, Any]]:
        # kubectl resolves kinds case-insensitively; so does the fake.
        obj = self.objects.get((kind.lower(), namespace, name))
        if obj is not None and kind.lower() == "agent":
            self._reconcile_agent(obj)
        return obj

    def _scale_agent_server(self, agent: str, ns: str, replicas: int) -> None:
        dep = self.objects.get(("deployment", ns, "%s-server" % agent))
        if dep is None:
            return
        dep["spec"]["replicas"] = replicas
        dep["status"]["readyReplicas"] = replicas

    def _reconcile_agent(self, agent: Dict[str, Any]) -> None:
        """The controller's agent reconcile, as far as the journeys read
        it (agent_state.go decideAgentState, agent_controller.go
        suspend/resume/standby): one Pending read before Ready, the
        UpdatePending condition around a spec change, resume on a fresh
        connection, Degraded when the server pod is gone, auto-suspend
        when a standby agent idles past its timeout."""
        name = agent["metadata"]["name"]
        ns = agent["metadata"]["namespace"]
        life = self._agent_life.setdefault(
            name, {"seens": 0, "state": "pending", "activity": time.time(),
                   "upd": ""})
        spec = agent.setdefault("spec", {})
        st = agent.setdefault("status", {})
        conds = st.setdefault("conditions", [])
        # The UpdatePending condition the spec change raised: the first
        # read still shows it, the next one clears it (the controller
        # holds the update only while jobs run, then applies).
        if life["upd"] == "set":
            life["upd"] = "shown"
        elif life["upd"] == "shown":
            life["upd"] = ""
            st["conditions"] = [c for c in conds if c.get("type") != "UpdatePending"]
            conds = st["conditions"]
        # A fresh connection annotation resets the idle clock and wakes
        # a suspended agent (agent_controller.go:1824-1833).
        ann = ((agent.get("metadata") or {}).get("annotations") or {}).get(
            "kubeadp.io/last-connection-active", "")
        if ann:
            try:
                seen = time.mktime(time.strptime(ann, "%Y-%m-%dT%H:%M:%SZ"))
                if time.time() - seen < 600:
                    life["activity"] = time.time()
                    if life["state"] == "suspended":
                        spec["suspend"] = False
            except ValueError:
                pass
        if life["state"] == "pending":
            # The deployment appears after one reconcile round
            # (agent_state.go:88-101 DeploymentNotReady, then :116-127).
            life["seens"] += 1
            if life["seens"] >= 2:
                life["state"] = "ready"
                st["ready"] = True
                self._set_cond(agent, "Ready", "True", "Ready",
                               "Agent deployment and service are ready")
            else:
                st["ready"] = False
            return
        if life["state"] == "degraded":
            return
        if spec.get("suspend"):
            if life["state"] != "suspended":
                life["state"] = "suspended"
                st["ready"] = False
                self._scale_agent_server(name, ns, 0)
                standby = spec.get("standby") or {}
                idle = standby.get("idleTimeout", "") if isinstance(standby, dict) else ""
                if idle:
                    self._set_cond(
                        agent, "Ready", "False", "Suspended",
                        "Agent is suspended (standby configured with %s idle timeout)" % idle)
                else:
                    self._set_cond(agent, "Ready", "False", "Suspended",
                                   "Agent is suspended")
            return
        if life["state"] == "suspended":
            # Resumed: the controller scales the deployment back up.
            life["state"] = "ready"
            self._scale_agent_server(name, ns, 1)
            life["activity"] = time.time()
            st["ready"] = True
            self._set_cond(agent, "Ready", "True", "Ready",
                           "Agent deployment and service are ready")
            return
        # Ready: the server pod gone is Degraded
        # (agent_state.go:102-115 WorkerUnreachable).
        if self.objects.get(("pod", ns, "%s-server-0" % name)) is None:
            life["state"] = "degraded"
            st["ready"] = False
            self._set_cond(agent, "Ready", "False", "WorkerUnreachable",
                           "The agent does not answer")
            return
        # Standby: idle past the timeout auto-suspends
        # (agent_controller.go:1846-1855).
        standby = spec.get("standby") or {}
        idle = standby.get("idleTimeout") if isinstance(standby, dict) else None
        if idle:
            from fake_j7 import parse_go_duration
            secs = parse_go_duration(str(idle))
            busy = any(
                j.get("spec", {}).get("agentRef", {}).get("name") == name
                and j.get("status", {}).get("phase") not in ("Completed", "Failed", "Stopped")
                for j in self.list("job", ns))
            if secs and not busy and time.time() - life["activity"] > secs:
                spec["suspend"] = True
                life["state"] = "suspended"
                st["ready"] = False
                self._scale_agent_server(name, ns, 0)
                self._set_cond(
                    agent, "Ready", "False", "Suspended",
                    "Agent is suspended (standby configured with %s idle timeout)" % idle)

    def list(self, kind: str, namespace: str) -> List[Dict[str, Any]]:
        return [o for (k, ns, _n), o in self.objects.items() if k == kind and ns == namespace]

    def wait_recorded_action(self, name: str, namespace: str, action_type: str,
                             action_id: Optional[str] = None,
                             timeout: float = 120.0) -> Optional[Dict[str, Any]]:
        """The fake records an action synchronously (the fake REST layer plays
        both the operator and the controller in one call), so a 202 answer still
        carries the recorded entry already -- return it, or None on timeout."""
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
                interval=0.1,
                desc=f"fake action {action_type} recorded on job {name}",
            )
        except TimeoutError:
            return None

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
        # Defaulting happens BEFORE validation, exactly like on the API
        # server (a required field with default is filled first).
        _apply_spec_defaults(obj)
        validate_cr(obj, self.repo_root)
        rec = getattr(self, "surface_recorder", None)
        if rec is not None:
            rec.manifest(obj)
        kind = obj["kind"].lower()
        meta = obj["metadata"]
        key = (kind, meta.get("namespace", "default"), meta["name"])
        prev = self.objects.get(key)
        self.objects[key] = obj
        import fake_76; fake_76.on_apply(self, obj, prev)
        return {"stdout": "%s/%s created" % (kind, meta["name"])}

    def check(self, obj: Dict[str, Any]) -> tuple:
        """Validate like the API server's --dry-run=server: nothing stored.

        Immutable fields (oldSelf CEL) are evaluated against the stored
        object of the same kind/name, mirroring what the API server sees.
        """
        kind = obj["kind"].lower()
        meta = obj["metadata"]
        key = (kind, meta.get("namespace", "default"), meta["name"])
        try:
            validate_cr(obj, self.repo_root, existing=self.objects.get(key))
        except Exception as e:  # CRDValidationError
            return 1, str(e)
        return 0, ""

    def check_create(self, obj: Dict[str, Any]) -> tuple:
        """Create semantics: validated as a NEW object, no stored object of
        the same name is considered (defaults still fill, exactly like the
        API server's create --dry-run=server)."""
        try:
            validate_cr(obj, self.repo_root, existing=None)
        except Exception as e:  # CRDValidationError
            return 1, str(e)
        return 0, ""

    def check_replace(self, obj: Dict[str, Any]) -> tuple:
        """Replace semantics in the fake: validates against existing object
        if present without storing."""
        return self.check(obj)

    def check_replace_object(self, obj: Dict[str, Any]) -> tuple:
        """Replace semantics returning `(rc, defaulted_object)`."""
        return self.check_create_object(obj)

    def delete_kind(self, kind: str, name: str, namespace: str,
                    wait: bool = True) -> None:
        # The fake deletes immediately and never blocks, so `wait` only keeps
        # the signature in sync with the real cluster client.
        del wait
        self.objects.pop((kind.lower(), namespace, name), None)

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
                       # project_controller.go:56: ConditionTypeProjectValid
                       "conditions": [self._cond("Valid", "True", "Valid", "Configuration is valid")]},
        }
        self.apply(obj)
        return obj

    def create_agent(self, name: str, namespace: str, spec: Dict[str, Any],
                     wait_ready: bool = True) -> Dict[str, Any]:
        # The fake never blocks on readiness; the parameter keeps the
        # signature in sync with the real cluster client.
        del wait_ready
        spec = dict(spec or {})
        spec.setdefault("teamRef", {"name": "journeys"})
        if not spec.get("projects"):
            # The default Project exists as a CR with the Valid condition the
            # project controller writes (truth.py:_ensure_project +
            # project_controller.go:56).
            if not self.get("project", DEFAULT_PROJECT, namespace):
                self.create_project(DEFAULT_PROJECT, namespace, {})
            spec["projects"] = [{"name": DEFAULT_PROJECT}]
        obj = {
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "Agent",
            "metadata": {"name": name, "namespace": namespace, "uid": str(uuid.uuid4())},
            "spec": spec,
            # The controller needs one reconcile round to see the
            # deployment ready (agent_state.go:88-101 then :116-127);
            # the first read shows Pending.
            "status": {"ready": False, "url": "http://%s.%s.svc.cluster.local:4096" % (name, namespace),
                       "conditions": [self._cond("Ready", "False", "DeploymentNotReady", "the agent deployment is not ready yet")]},
        }
        labels = spec.pop("_labels", None)
        if labels:
            obj["metadata"]["labels"] = labels
        role = spec.pop("_role", None)
        if role:
            obj["metadata"]["role"] = role
        spiffe = spec.pop("_spiffe", None)
        if spiffe:
            obj["metadata"]["spiffe"] = spiffe
        self.apply(obj)
        self._agent_life[name] = {"seens": 0, "state": "pending",
                                  "activity": time.time(), "upd": ""}
        # agent_controller.go:721/:957: creating the agent creates its server
        # Deployment and Service, and the controller emits both.
        self._emit("Agent", name, "DeploymentCreated")
        self._emit("Agent", name, "ServiceCreated")
        # The team controller mirrors the Agent's teamRef into the Team's
        # status.members.
        team = (spec.get("teamRef") or {}).get("name", "")
        if team:
            self._sync_team_member(namespace, team, name, add=True)
        # The server Deployment pod (server_builder.go BuildServerDeployment,
        # deployment <agent>-server): the fake models one Running pod labelled
        # kubeadp.io/agent=<name> with the kubeadp-agent executor container.
        self.objects[("pod", namespace, "%s-server-0" % name)] = {
            "apiVersion": "v1", "kind": "Pod",
            "metadata": {"name": "%s-server-0" % name, "namespace": namespace,
                         "uid": str(uuid.uuid4()),
                         "labels": {"kubeadp.io/agent": name}},
            "spec": {"containers": [{"name": "kubeadp-agent"}]},
            "status": {"phase": "Running",
                       "containerStatuses": [{"ready": True, "restartCount": 0}]}}
        # The server Deployment the suspend/resume probes read: suspend
        # scales it to zero, resume scales it back.
        self.objects[("deployment", namespace, "%s-server" % name)] = {
            "apiVersion": "apps/v1", "kind": "Deployment",
            "metadata": {"name": "%s-server" % name, "namespace": namespace,
                         "uid": str(uuid.uuid4())},
            "spec": {"replicas": 1},
            "status": {"readyReplicas": 1}}
        if (spec.get("templateRef") or {}).get("name"):
            import fake_73; fake_73.reconcile_agent_template_with_creds(self, name, namespace)
        elif self.get("kubeadpconfig", "cluster", "default") is not None:
            import fake_73; fake_73.reconcile_agent_with_cluster_defaults(self, name, namespace)
        return obj

    def _roll_agent_pod(self, agent: str, namespace: str) -> None:
        """The operator rolls the agent server pod on a pod-classified
        change (ClassifySessionChange, orchestrator.go:366-369): the pod is
        replaced by the controller itself - a new pod, a new uid, same
        labels and container."""
        pname = "%s-server-0" % agent
        key = ("pod", namespace, pname)
        old = self.objects.get(key)
        if old is None:
            return
        meta = old.get("metadata") or {}
        self.objects[key] = {
            "apiVersion": "v1", "kind": "Pod",
            "metadata": {"name": pname, "namespace": namespace,
                         "uid": str(uuid.uuid4()),
                         "labels": dict(meta.get("labels") or {})},
            "spec": dict(old.get("spec") or {"containers": [{"name": "kubeadp-agent"}]}),
            "status": {"phase": "Running",
                       "containerStatuses": [{"ready": True, "restartCount": 0}]}}

    def delete_project(self, name: str, namespace: str) -> None:
        self.objects.pop(("project", namespace, name), None)

    def delete_agent(self, name: str, namespace: str) -> None:
        import fake_76; fake_76.on_delete_agent(self, name, namespace)
        team = (((self.get("agent", name, namespace) or {}).get("spec")
                 or {}).get("teamRef") or {}).get("name", "")
        self.objects.pop(("agent", namespace, name), None)
        self.objects.pop(("pod", namespace, "%s-server-0" % name), None)
        self.objects.pop(("deployment", namespace, "%s-server" % name), None)
        if team:
            self._sync_team_member(namespace, team, name, add=False)

    def _sync_team_member(self, namespace: str, team: str, agent: str, add: bool) -> None:
        """The team controller mirrors Agent spec.teamRef into Team
        status.members (entries carry the 'agent' name)."""
        t = self.get("team", team, namespace)
        if t is None:
            return
        members = [m for m in (t.get("status") or {}).get("members") or []
                   if m.get("agent") != agent]
        if add:
            members.append({"agent": agent, "ready": True})
        t.setdefault("status", {})["members"] = members
        self.apply(t)

    def move_team_member(self, old: str, new: str, agent: str, namespace: str) -> None:
        if old:
            self._sync_team_member(namespace, old, agent, add=False)
        self._sync_team_member(namespace, new, agent, add=True)

    def ensure_team_policy(self, team: str, namespace: str, a2a_enabled: bool) -> None:
        """The team controller's operator-managed A2APolicy team-<team>
        (internal/controller/team_controller.go reconcileTeamA2APolicy): the
        base job-start rule, plus team-mesh when the Team's A2A is enabled."""
        rules = [{"name": "team-sessions-jobs-start", "effect": "Allow",
                  "from": {"team": team, "principalKind": "session"},
                  "to": {"team": team, "role": "jobs"},
                  "actions": ["jobs:start"]}]
        if a2a_enabled:
            rules.append({"name": "team-mesh", "effect": "Allow",
                          "from": {"team": team}, "to": {"team": team},
                          "actions": ["send", "reply", "read-task", "list"]})
        self.apply({"apiVersion": "kubeadp.io/v1alpha1", "kind": "A2APolicy",
                    "metadata": {"name": "team-" + team, "namespace": namespace,
                                 "labels": {"kubeadp.io/managed": "true",
                                            "kubeadp.io/team": team}},
                    "spec": {"rules": rules}})

    def sa_token(self, name: str, namespace: str) -> str:
        """The fake authenticates by role (FakeREST._role), not by a k8s
        ServiceAccount token, so this is a no-op; the journey only reads the
        real harness's token. Kept so the case runs unchanged in fake mode."""
        return ""

    def apply_as(self, obj, token: str) -> tuple:
        """The fake has no identities to apply as; the refusal keeps
        token-bearing cases failing."""
        return 1, ""

    def role_token(self, role: str, namespace: str) -> str:
        """The fake authenticates by role (FakeREST._role), not by a k8s
        ServiceAccount token, so this is a no-op; the journey only reads the
        real harness's token. Kept so the case runs unchanged in fake mode."""
        return ""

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
        """The Project a Job names in spec.project; the first Project of its
        Agent when it does not exist."""
        named = self.get("project", (spec or {}).get("project", ""), namespace)
        if named:
            return named
        return self._agent_projects(_agent_name(spec or {}), namespace)[0]

    def worker_projects(self, agent: str, namespace: str) -> List[Dict[str, Any]]:
        """The worker's GET /api/v1/projects BARE array (internal/kubeadp
        ProjectEntry): the real git repos at <workspace>/<project>/contexts/,
        with the default `workspace` project, the `projects` dir itself,
        dot-dirs and non-repos all skipped."""
        out: List[Dict[str, Any]] = []
        for p in self._agent_projects(agent, namespace):
            # A Project without repositories works in a checkout of its own name.
            repos = (p.get("spec") or {}).get("repos") or [
                {"name": p["metadata"]["name"], "git": {"repository": "created in the workspace"}}]
            for repo in repos:
                name = repo.get("name", "")
                if not name or name.startswith(".") or name in ("projects", "workspace"):
                    continue
                git = repo.get("git") or {}
                if not git.get("repository"):
                    continue
                out.append({
                    "name": "%s/%s" % (p["metadata"]["name"], name),
                    "path": "/workspace/%s/contexts/%s" % (p["metadata"]["name"], name),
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
                   max_runtime: Optional[float] = None,
                   wait_terminal: bool = True) -> Dict[str, Any]:
        # wait_terminal is accepted for parity with the real Cluster: the fake
        # already answers the equivalent state synchronously (a stall job is
        # returned Running, every other job at its terminal phase).
        wt_root = os.path.join(self.root, "worktrees", name)
        os.makedirs(wt_root, exist_ok=True)
        wt = FakeWorktree(wt_root)
        self.worktrees[name] = wt
        obj = {
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "Job",
            "metadata": {"name": name, "namespace": namespace,
                         "uid": str(uuid.uuid4()),
                         "finalizers": ["kubeadp.io/worker-job"]},
            "spec": spec,
            "status": {
                "phase": "Running",
                "jobId": name,
                "worker": {"status": "running", "engine": engine, "conversationId": ""},
                "actions": [],
            },
        }
        # The API server validates the CRD schema (including the CEL rule that
        # a Job needs agentRef) BEFORE the job
        # exists: a non-conforming spec is rejected with a 422, so an
        # incomplete Job never enters the store.
        validate_cr(obj, self.repo_root)
        # The API server accepted the object: the manifest reaches the
        # surface recorder here, like Cluster.apply does for the real
        # kubectl apply (the workload's settings belong to the run).
        rec = getattr(self, "surface_recorder", None)
        if rec is not None:
            rec.manifest(obj)
        seed_project_repos(wt, self._project_for(spec, namespace))
        # Admission (job_controller.go: capacity then quota): an Agent with
        # maxConcurrentJobs keeps at most that many jobs Running; the rest
        # wait Queued (AgentAtCapacity).
        agent = _agent_name(spec or {})
        # job_state.go:235 (decidePreJobIDState): an agent that is suspended
        # keeps its jobs Queued (ReasonAgentServerNotReady) - nothing is
        # admitted while the agent is scaled down.
        agent_obj0 = self.get("agent", agent, namespace)
        # job_controller.go:824: an agent that does not host jobs fails
        # the job in its documented form, before any other admission. An agent
        # the Job names but that does not exist leaves nothing to check (the
        # controller fails the Job on the missing ref, it never crashes).
        hosts0 = ((agent_obj0 or {}).get("spec") or {}).get("hosts") or []
        if hosts0 and "jobs" not in hosts0:
            obj["status"]["phase"] = "Failed"
            obj["status"]["completionTime"] = _now()
            obj["status"]["conditions"] = [self._cond(
                "Ready", "False", "AgentDoesNotHostJobs",
                "Agent %s does not host jobs" % agent)]
            obj["metadata"]["creationTimestamp"] = _now()
            self._bump("kubeadp_job_state_decisions_total")
            self.objects[("job", namespace, name)] = obj
            return obj
        if agent_obj0 and (agent_obj0.get("spec") or {}).get("suspend"):
            # agent_controller.go reconcileStandby: a standby agent wakes
            # for its queued jobs: the resume happens at admission and the
            # run goes on (the offline product does it synchronously; the
            # next agent read re-reconciles it ready).
            if (agent_obj0.get("spec") or {}).get("standby"):
                agent_obj0["spec"]["suspend"] = False
            else:
                obj["status"]["phase"] = "Queued"
                obj["status"]["conditions"] = [self._cond(
                    "Queued", "True", "AgentServerNotReady",
                    "Waiting for the agent server (suspended)")]
                obj["metadata"]["creationTimestamp"] = _now()
                self._bump("kubeadp_job_state_decisions_total")
                self.objects[("job", namespace, name)] = obj
                return obj
        maxc = self._agent_max(namespace, spec)
        if maxc and self.running_count(namespace, agent, name) >= maxc:
            obj["status"]["phase"] = "Queued"
            obj["status"]["conditions"] = [self._cond(
                "Queued", "True", "AgentAtCapacity",
                'Waiting for agent "%s" capacity (max: %d)' % (agent, maxc))]
            obj["metadata"]["creationTimestamp"] = _now()
            # job_controller.go:647: the controller emits Queued when the job
            # waits for the agent's capacity, and the decision counted.
            self._bump("kubeadp_job_state_decisions_total")
            self._emit("Job", name, "Queued")
            key = ("job", namespace, name)
            self.objects[key] = obj
            return obj
        # Provider quota admission (quota_gate.go + admitJobProviderQuota): a
        # Job is admitted against the agent's CURRENT ledger -- the input+output
        # the agent's earlier jobs' models reported. Strict + would-deny -> the
        # Job is Failed (QuotaDenied/ProviderQuotaDenied); Warn + would-deny ->
        # held Pending (QuotaWarning/HeldForQuota, label kubeadp.io/quota-warning);
        # Audit + would-deny -> the Job runs, the reasons recorded on the
        # kubeadp.io/quota-audit annotation.
        agent_obj = self.get("agent", agent, namespace)
        from fake_j9 import (provider_admit, ANNOTATION_QUOTA_AUDIT,
                             CONDITION_QUOTA_DENIED, REASON_PROVIDER_QUOTA_DENIED,
                             CONDITION_QUOTA_WARNING, REASON_HELD_FOR_QUOTA,
                             LABEL_QUOTA_WARNING)
        used = self._agent_ledger(namespace, agent)
        verdict, info = provider_admit(agent_obj, used)
        self._bump("kubeadp_quota_decisions_total")
        if verdict in ("failed", "held"):
            self._emit("Job", name, "QuotaDenied" if verdict == "failed" else "QuotaHeld")
            can = info["can_use_percent"]
            window = info["window"]
            reasons = "; ".join(info["reasons"])
            obj["status"]["phase"] = "Failed" if verdict == "failed" else "Pending"
            obj["status"]["completionTime"] = _now()
            if verdict == "failed":
                self._set_cond(obj, CONDITION_QUOTA_DENIED, "True",
                               REASON_PROVIDER_QUOTA_DENIED,
                               "Provider quota denied: can use %s%%, window %r, reasons: %s"
                               % (can, window, reasons))
            else:
                obj["metadata"].setdefault("labels", {})[LABEL_QUOTA_WARNING] = window
                self._set_cond(obj, CONDITION_QUOTA_WARNING, "True",
                               REASON_HELD_FOR_QUOTA,
                               "Provider quota warning: can use %s%%, reasons: %s"
                               % (can, reasons))
            key = ("job", namespace, name)
            self.objects[key] = obj
            return obj
        audit_reasons = list(info.get("reasons") or []) if verdict == "run" else []
        obj["metadata"]["creationTimestamp"] = _now()
        # Store first: _run_job mutates this same object in place (it may end
        # a stall run still Running without writing the store itself), so the
        # job must exist in the object store from the moment it is admitted.
        self.objects[("job", namespace, name)] = obj
        self._bump("agent_requests_total")
        self._bump("kubeadp_job_state_decisions_total")
        self._run_job(obj, scenario, engine, prompt, max_runtime=max_runtime)
        self._reconcile_action_requests(obj)
        # Job.spec.compaction.beforeRetry overrides the Agent's value for this
        # Job alone: the controller mirrors it into the worker StartRequest
        # (internal/controller/job_direct_submit.go). Surface that value on the
        # worker view so the override is independently provable.
        compaction = (obj.get("spec") or {}).get("compaction") or {}
        if compaction.get("beforeRetry") is not None:
            obj["status"].setdefault("worker", {})["compactBeforeRetry"] = \
                compaction.get("beforeRetry")
        if audit_reasons:
            job = self.get("job", name, namespace)
            job["metadata"].setdefault("annotations", {})[ANNOTATION_QUOTA_AUDIT] = "; ".join(audit_reasons)
            key = ("job", namespace, name)
            self.objects[key] = job
        return obj

    def _agent_ledger(self, namespace: str, agent: str) -> int:
        """The agent's current ledger: the sum of the input+output tokens its
        jobs' models reported (thinking and cache are not billed)."""
        total = 0
        for job in self.list("job", namespace):
            if _agent_name(job.get("spec") or {}) != agent:
                continue
            usage = (((job.get("status") or {}).get("worker") or {}).get("usage")) or {}
            total += int(usage.get("input", 0)) + int(usage.get("output", 0))
        return total

    def free_job(self, name: str, namespace: str) -> Dict[str, Any]:
        """Free a job's capacity slot. A Running job's engine process ended
        (phase Completed frees the slot so queued jobs are admitted); a job
        that is still waiting is stopped by the user instead (the controller's
        queued-stop path: Completed with Stopped/UserStopped)."""
        job = self.get("job", name, namespace)
        if job is None:
            raise ClusterError("no such job %s" % name)
        if (job["status"].get("phase") or "") in ("Pending", "Queued"):
            job["status"]["phase"] = "Completed"
            job["status"]["completionTime"] = _now()
            self._set_cond(job, "Stopped", "True", "UserStopped",
                           "Job stopped by user via kubeadp.io/stop annotation")
            # job_controller.go:1902: the controller emits Stopped on the
            # user-stop path.
            self._emit("Job", name, "Stopped")
            self._bump("kubeadp_jobs_total")
            self._bump("kubeadp_job_state_decisions_total")
            self.objects[("job", namespace, name)] = job
            return job
        job["status"]["phase"] = "Completed"
        job["status"]["completionTime"] = _now()
        worker = job["status"].setdefault("worker", {})
        if worker.get("status") == "running":
            worker["status"] = "done"
        self._set_cond(job, "Succeeded", "True", "Completed", "Job completed successfully")
        self._bump("kubeadp_jobs_total")
        self._bump("kubeadp_job_state_decisions_total")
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
        engine = (job.get("status") or {}).get("worker", {}).get("engine") or "antigravity"
        job["status"]["conditions"] = []
        job["status"]["startTime"] = time.strftime("%Y-%m-%dT%H:%M:%SZ")
        self._run_job(job, scenario or "noop", engine, "scenario:%s" % scenario)
        self._bump("agent_requests_total")
        self._bump("kubeadp_job_state_decisions_total")

    # -- J2: retry / fork / stop / cancel --------------------------------
    def retry_job(self, job: Dict[str, Any], prompt: str,
                  engine: Optional[str] = None) -> Dict[str, Any]:
        """resetForRetry + re-run the mock engine with the new prompt."""
        name = job["metadata"]["name"]
        namespace = job["metadata"]["namespace"]
        worker = job["status"].setdefault("worker", {})
        m = self.meta.setdefault(name, {})
        agent = _agent_name(job.get("spec") or {})
        maxc = self._agent_max(namespace, job.get("spec") or {})
        if maxc and self.running_count(namespace, agent, name) >= maxc:
            # admitRetry: no free slot -> the retry WAITS (ActionQueued), it
            # is NOT executed and NOT expired here (KA-117). Keep the first
            # run's phase and worker result intact until the retry actually runs.
            m["_retry_prompt"] = prompt if prompt else "scenario:noop"
            self._set_cond(job, "ActionQueued", "True", "WaitingForCapacity",
                           'Agent "%s" runs %d of %d Jobs, waiting ahead'
                           % (agent, self.running_count(namespace, agent, name), maxc))
            self.objects[("job", namespace, name)] = job
            return job
        for key in ("result", "usage", "commit", "commits", "todo"):
            worker.pop(key, None)
        for key in ("response", "error", "_base", "_commit_snapshot", "forked", "message",
                    "pre_revert", "compacted", "_retry_prompt"):
            m.pop(key, None)
        worker["status"] = "running"
        job["status"]["phase"] = "Running"
        job["status"].pop("completionTime", None)
        job["status"]["conditions"] = []
        eng = engine or worker.get("engine") or "antigravity"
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
                  "error": "cancelled: the Job was killed", "time": _now()}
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
        eng = worker.get("engine") or "antigravity"
        scenario = ""
        m = re.search(r"scenario:([a-z0-9_-]+)", prompt)
        if m:
            scenario = m.group(1)
        job["status"]["conditions"] = []
        self._set_cond(job, "ActionQueued", "False", "NoQueuedActions",
                       "No retry waits for the Agent")
        self._run_job(job, scenario or "noop", eng, prompt)
        return job

    def fork_job(self, job: Dict[str, Any], namespace: str) -> str:
        """Fork a finished job: a new Job CR <parent>-fork-<12ch> is created
        first, labelled kubeadp.io/forked-from, that starts from the parent's
        worker worktree via spec.fromWorktree (the parent worker job id). The
        child's own reconcile submits it with the child's UID as idempotency
        key."""
        parent = job["metadata"]["name"]
        worker = job["status"].setdefault("worker", {})
        if worker.get("status") not in ("done", "failed"):
            raise ClusterError("cannot fork job %s: worker status %r" % (parent, worker.get("status")))
        suffix = uuid.uuid4().hex[:12]
        child_name = "%s-fork-%s" % (parent, suffix)
        child_job_id = "f" + uuid.uuid4().hex[:15]
        self.meta[parent]["forked"] = child_name
        child_spec = dict(job.get("spec") or {})
        # The child Job is created FIRST as an ordinary Job that starts from
        # the parent's worker worktree (spec.fromWorktree is the parent worker
        # job id); it does not attach to an existing worker job.
        parent_job_id = (job.get("status") or {}).get("jobId") or parent
        child_spec["fromWorktree"] = parent_job_id
        child = {
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "Job",
            "metadata": {"name": child_name, "namespace": namespace, "uid": str(uuid.uuid4()),
                          "creationTimestamp": _now(),
                          "labels": {"kubeadp.io/forked-from": parent}},
            "spec": child_spec,
            # The fork repeats the prompt of its parent and finishes at once.
            "status": {
                "phase": "Completed",
                "jobId": child_job_id,
                "startTime": _now(),
                "completionTime": _now(),
                "worker": {"status": "done",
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
        self._bump("kubeadp_jobs_total")
        self._emit("Job", job["metadata"]["name"], "Stopped")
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

    def _reconcile_action_requests(self, job: Dict[str, Any]) -> None:
        """Mirror internal/controller/job_actions.go reconcileJobActions +
        executeWorkerAction: a pending spec.actionRequests request is executed
        once per ID (deduped against status.actions[].ID) and its outcome is
        recorded into status.actions with id/by/type/result, and for a few
        requests the worktree effect is real (discard removes files, message
        appends to the log, revert restores a commit snapshot)."""
        reqs = (job.get("spec") or {}).get("actionRequests") or []
        if not reqs:
            return
        name = job["metadata"]["name"]
        ns = job["metadata"]["namespace"]
        done = {a.get("id") for a in (job["status"].get("actions") or [])}
        wt = self.worktrees.get(name)
        m = self.meta.setdefault(name, {})
        worker = job["status"].setdefault("worker", {})
        for req in reqs:
            rid = req.get("id")
            if rid is None:
                continue
            if rid in done:
                continue  # de-dupe: executed once per ID
            rtype = req.get("type") or ""
            result = rtype
            if rtype == "retry":
                prompt = req.get("prompt") or "scenario:noop"
                self.retry_job(job, prompt, engine=None)
                # the retry options the worker call would carry
                worker["retryOptions"] = {
                    "model": req.get("model"),
                    "hindsight": req.get("hindsight"),
                    "hindsightQuery": req.get("hindsightQuery"),
                    "hindsightTurnSync": req.get("hindsightTurnSync"),
                    "compact": req.get("compact"),
                }
                worker["retryPrompt"] = prompt
                result = "retried"
            elif rtype == "message":
                text = req.get("prompt") or ""
                if text:
                    m.setdefault("message", []).append(text)
                result = "delivered"
            elif rtype == "discard":
                for rel in (req.get("files") or []):
                    if wt is not None:
                        wt.remove(rel)
                result = "discarded"
            elif rtype == "compact":
                if worker.get("status") == "running":
                    result = "compacted"
                else:
                    m["compacted"] = True
                    worker["compacted"] = True
            elif rtype == "commit":
                if wt is not None:
                    m["_commit_snapshot"] = wt.all_files()
                    worker["commit"] = hashlib.sha256(
                        "".join(sorted(wt.all_files())).encode()).hexdigest()[:12]
                worker["commitOnly"] = req.get("only") or []
                worker["commitExclude"] = req.get("exclude") or []
                result = "committed"
            elif rtype == "clean":
                worker["cleanOpts"] = {"force": req.get("force", False),
                                       "purgeLog": req.get("purgeLog", False)}
                result = "cleaned"
            elif rtype == "revert":
                if wt is not None and m.get("_commit_snapshot"):
                    m["pre_revert"] = wt.all_files()
                    wt.clear()
                    for f, content in m["_commit_snapshot"].items():
                        wt.write(f, content)
                    worker["commit"] = req.get("commit") or ""
                result = "reverted"
            elif rtype == "unrevert":
                if m.get("pre_revert"):
                    m.pop("pre_revert", None)
                result = "unreverted"
            # record the outcome; the recorded id/type/by/result prove the
            # request's own id, by and type fields.
            action = {"id": rid, "type": rtype, "by": req.get("by"),
                      "result": result, "time": _now()}
            (job["status"].setdefault("actions", [])).append(action)
            worker["lastAction"] = {"time": _now(), "type": rtype}
            done.add(rid)
        self.objects[("job", ns, name)] = job

    def pod_for_job(self, pod_name: str, namespace: str) -> Optional[str]:
        return pod_name

    # -- J5: failure / restart / lost-job mechanics -------------------------
    def disk_stats(self, root: str) -> Dict[str, Any]:
        return disk_stats(root)

    def default_disk(self, namespace: str = "") -> Dict[str, Any]:
        """The filesystem the fake worker pod mounts: the fake workdir root."""
        return disk_stats(self.root)

    def restart_worker_job(self, name: str, namespace: str,
                           persist: bool = True) -> Dict[str, Any]:
        """Simulate the worker pod restarting for a job. Every Agent is
        persistent: the job's state root (conversationId, worker log and result
        written to disk) survives the restart, so the job is never lost. A
        Running job is terminated with the pod (SIGTERM); on boot the worker
        classifies the orphaned row from its persisted log as self-terminated,
        and the controller maps that to Phase Completed with a Stopped
        (SelfTerminated) condition and worker.status 'self-terminated'. A job
        already at a terminal phase is unchanged. `persist` is accepted for
        call compatibility and ignored."""
        job = self.get("job", name, namespace)
        if job is None:
            raise ClusterError("no such job %s" % name)
        status = job["status"]
        if status.get("phase") == "Running":
            worker = status.setdefault("worker", {})
            worker["status"] = "self-terminated"
            status["phase"] = "Completed"
            status["completionTime"] = _now()
            status["conditions"] = [self._cond(
                "Stopped", "True", "SelfTerminated",
                "Job %s self-terminated: worker pod restarted and the "
                "persisted run was terminated" % name)]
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
        self._bump("kubeadp_jobs_total")
        self.objects[("job", namespace, name)] = job
        return job

    def server_ref(self):
        return "kubeadp-server"

    def controller_ref(self) -> tuple:
        """(controller namespace, controller deployment) — the fake has no
        deployments; j17's memory phase is real-only and never calls this."""
        return (getattr(self, "namespace", "") or "kubeadp-system", "kubeadp-controller")

    def deployment_pod(self, namespace: str, deployment: str) -> Optional[str]:
        return None

    def pod_memory_mb(self, pod: str, namespace: str) -> Optional[float]:
        return None

    def deny_controller_egress(self) -> str:
        """The fake has no controller process to cut from the API server;
        the outage phase is real-mode only. Return the policy reference the
        real harness reports so both harnesses share the signature."""
        return "%s/sys-api-outage" % (getattr(self, "namespace", "") or "kubeadp-system")

    def restore_controller_egress(self) -> None:
        return None

    def agent_pod_image(self, agent: str, namespace: str) -> str:
        return "fake-agent-image"

    def run_cli_pod(self, name: str, namespace: str, image: str) -> str:
        """The fake stores the caller pod so cluster reads see it; the CLI
        calls themselves are real-mode only."""
        self.objects[("pod", namespace, name)] = {
            "kind": "Pod", "metadata": {"name": name, "namespace": namespace},
            "spec": {"containers": [{"name": "cli", "image": image}]},
            "status": {"phase": "Running"}}
        return name

    def exec_cli(self, pod: str, namespace: str, args) -> tuple:
        return 0, "cli caller (fake): %s" % " ".join(args)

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

    def delete_pod(self, name: str, namespace: str) -> None:
        """The fake's pods live in the object store; deleting one simulates the
        pod loss the controller must recover from (a replacement pod appears
        on the next sync)."""
        self.objects.pop(("pod", namespace, name), None)

    def delete_job(self, name: str, namespace: str) -> None:
        """Delete a Job CR (the load journey cleans its own work up and
        verifies nothing is left over)."""
        self.objects.pop(("job", namespace, name), None)

    def purge_job_row(self, name: str, namespace: str) -> None:
        """Simulate the worker really no longer knowing the job: the clean
        action (force + purgeLog) removed the job row from the worker's state
        database. The Job CR stays, so the controller must classify the job as
        lost -- it cannot keep it Running with no reachable worker state."""
        job = self.get("job", name, namespace)
        if job is None:
            raise ClusterError("no such job %s" % name)
        worker = job["status"].setdefault("worker", {})
        worker["status"] = "lost"
        job["status"]["phase"] = "Failed"
        job["status"]["completionTime"] = _now()
        job["status"]["conditions"] = [self._cond(
            "JobLost", "True", "Lost",
            "Job %s lost: no positive liveness evidence within max staleness" % name)]
        self._bump("kubeadp_jobs_total")
        self._emit("Job", name, "JobLost")
        self.objects[("job", namespace, name)] = job

    def _run_job(self, job: Dict[str, Any], scenario: str, engine: str, prompt: str,
                 max_runtime: Optional[float] = None) -> None:
        name = job["metadata"]["name"]
        wt = self.worktrees[name]
        argv, stdin_line = build_job_argv(engine, prompt, wt.root)
        env = dict(os.environ)
        env["MOCK_ENGINE_SCENARIO"] = scenario
        env["MOCK_ENGINE_PROMPT"] = prompt
        # The fake sets the Job's CR state itself (the stall branch below); its
        # synchronous subprocess must not hold, so the scripted mock exits at
        # once instead of the long real-mode stall hold.
        env["MOCK_ENGINE_HOLD_S"] = "0"
        env["HOME"] = os.path.join(self.root, "home", name)
        os.makedirs(env["HOME"], exist_ok=True)
        # Run-environment fidelity: the real agent daemon gives each run its
        # own server, namespace and a short-lived token file; the fake run
        # carries the same three (the token is a fixed fake value).
        ns = job["metadata"]["namespace"]
        tok_file = os.path.join(env["HOME"], ".kubeadp-token")
        with open(tok_file, "w") as fh:
            fh.write("fake-run-token\n")
        env["KUBEADP_SERVER"] = "http://kubeadp-server.%s.svc:2746" % ns
        env["KUBEADP_NAMESPACE"] = ns
        env["KUBEADP_TOKEN_FILE"] = tok_file
        try:
            proc = subprocess.run(argv, input=(stdin_line + "\n") if stdin_line else "",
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
        # J11: every job the agent's worker pod serves carries the pod's bootId;
        # a pod restart would mint a new one. Stable across concurrent jobs.
        ref = _agent_name(job.get("spec") or {})
        if ref:
            bid = self._agent_boot.get(ref) or ("boot-" + ref[:12] + "-0001")
            self._agent_boot[ref] = bid
            worker["bootId"] = bid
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
        # The controller mirrors the worker-reported termination reason
        # into status.worker.reason (job_sync.go: "empty clears it"); the
        # first error line of the engine log is that reason.
        if status in ("failed", "quota-exhausted"):
            worker["reason"] = m["error"]
        self._set_terminal(job, status, max_runtime)

    def _set_terminal(self, job: Dict[str, Any], status: str,
                      max_runtime: Optional[float] = None) -> None:
        worker = job["status"]["worker"]
        if max_runtime is not None:
            # the run outlived Job.spec.timeout: the controller kills the worker
            # (killWorkerJob -> worker status "killed") and marks Stopped/Timeout
            # (handleTimeout).
            worker["status"] = "killed"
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
            self._set_cond(job, "Succeeded", "False", "Failed", "Job failed")
        elif status == "incomplete":
            self._set_cond(job, "Succeeded", "False", "JobIncomplete", "Job incomplete")
        elif status == "quota-exhausted":
            self._set_cond(job, "Succeeded", "False", "QuotaExhausted", "Job quota exhausted")
        elif status == "lost":
            self._set_cond(job, "JobLost", "True", "Lost", "Job lost")
        self._bump("kubeadp_jobs_total")
        key = ("job", job["metadata"]["namespace"], job["metadata"]["name"])
        self.objects[key] = job


class FakeREST(RESTMixin):
    """Implements the J1-J4 controller routes against a FakeCluster."""
    base = "http://127.0.0.1:9"  # nothing listens here: a CLI way offline
    # fails on the connection, not on the interface, like against the stub
    # The token-leak invariant scans every stored object for the token
    # string; the fake's must not be a substring of fixture data (a real
    # cluster token is a long random string, never one).
    token = "fake-rest-credential"  # the CLI way carries it like the real client

    def __init__(self, cluster: FakeCluster, namespace: str) -> None:
        self.cluster = cluster
        self.namespace = namespace
        from fake_j7 import FakeSessionBackend
        from fake_30 import FakeSessionBackend30
        from fake_j8 import FakeCronBackend

        self._sessions = FakeSessionBackend30(cluster, namespace, self)
        self._cron = FakeCronBackend(cluster, namespace)
        # J10: the caller's role (chart ClusterRole name) and client IP. The
        # journey sets these per request; the product impersonates the user and
        # answers each request as that role. Default admin: everything allowed.
        self._role = "admin"
        self._client_ip = "127.0.0.1"

    # -- helpers -----------------------------------------------------------
    def _job(self, name: str) -> Optional[Dict[str, Any]]:
        return self.cluster.get("job", name, self.namespace)

    def _ok(self, obj: Any, status: int = 200) -> Tuple[int, Dict[str, str], bytes]:
        body = json.dumps(obj).encode("utf-8")
        return status, {"Content-Type": "application/json"}, body

    def _action_resp(self, queued: bool, action_id: str, status: str) -> Tuple[int, Dict[str, str], bytes]:
        # Mirror the operator's action answer (respondWithActionResult): the
        # controller records the action within its short wait window -> 200
        # with the per-action status; not yet (a just-started Running job whose
        # worker job id is not bound yet, or a retry held for capacity) -> 202
        # "queued". The journey then reads the recorded result back from
        # status.actions either way.
        if queued:
            return self._ok({"status": "queued", "actionId": action_id}, 202)
        return self._ok({"status": status, "actionId": action_id}, 200)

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

    # -- J10: RBAC gate + agent/share routes --------------------------------
    def _r_authz(self, resource: str, verb: str, subresource: str = ""):
        """403 if the current role lacks the (resource, verb, subresource)
        grant; else None. Mirrors the chart's example ClusterRoles (viewer/
        operator/admin) via fake_j10.allowed."""
        import fake_40
        if not fake_40.allowed(self._role, self.namespace, resource, verb, subresource):
            return self._err(
                "Forbidden: missing permission %s on %s (kubeadp.io) in namespace %s"
                % (verb, resource, self.namespace), 403)
        return None

    def _agent_resp(self, agent: Dict[str, Any]) -> Dict[str, Any]:
        meta = agent.get("metadata") or {}
        spec = agent.get("spec") or {}
        share = spec.get("share")
        sshare = (agent.get("status") or {}).get("share") or {}
        resp: Dict[str, Any] = {
            "name": meta.get("name", ""),
            "namespace": meta.get("namespace", ""),
            "engine": spec.get("engine") or "antigravity",
            "hosts": spec.get("hosts") or ["jobs", "sessions"],
            "createdAt": "2026-01-01T00:00:00Z",
        }
        if share is not None:
            rshare: Dict[str, Any] = {"enabled": bool(share.get("enabled", False)),
                                      "allowedIPs": share.get("allowedIPs") or []}
            if share.get("expiresAt"):
                rshare["expiresAt"] = share["expiresAt"]
            resp["share"] = rshare
        if sshare:
            resp["serverStatus"] = {"ready": not agent.get("status", {}).get("suspended", False),
                                    "suspended": agent.get("status", {}).get("suspended", False)}
        return resp

    def _r_merge_patch(self, kind: str, name: str, body: Optional[Any]):
        """RFC 7386 merge-patch on one stored object: null deletes a key,
        an object value merges recursively, everything else replaces. The
        merged object is stored through the same put() a PUT uses (CRD
        validation, manifest recording), and the answer is the stored
        object like the product's PATCH handlers return it."""
        kindmap = {"agents": "agent", "agentsessions": "agentsession",
                   "agenttemplates": "agenttemplate", "cronjobs": "cronjob",
                   "jobs": "job", "projects": "project",
                   "kubeadpconfigs": "kubeadpconfig"}
        denied = self._r_authz(kind, "update")
        if denied:
            return denied
        kind = kindmap.get(kind, kind)
        obj = self.cluster.get(kind, name, self.namespace)
        if obj is None:
            return self._err('%s "%s" not found' % (kind, name), 404)

        def merge(dst, patch):
            for k, v in (patch or {}).items():
                if v is None:
                    dst.pop(k, None)
                elif isinstance(v, dict) and isinstance(dst.get(k), dict):
                    merge(dst[k], v)
                else:
                    dst[k] = v

        spec_before = json.dumps(obj.get("spec"), sort_keys=True)
        anns_before = json.dumps((obj.get("metadata") or {}).get("annotations"),
                                 sort_keys=True)
        # The product's PATCH rules, answered like the real server (a
        # refusal stores nothing).
        if kind == "job":
            # Job PatchDisplayName: only spec.displayName may change
            # (job_handler.go:402-413).
            bad = [k for k in ((body or {}).get("spec") or {})
                   if k != "displayName"]
            if bad:
                return self._err(
                    "only spec.displayName can be changed on a job", 400,
                    error="BadRequest")
        if kind == "agentsession":
            # The CRD rules refuse the immutable fields (agentsession_types
            # .go:91/:98); the write lands nowhere.
            im = [k for k in ((body or {}).get("spec") or {})
                  if k in ("agentRef", "project")]
            if im:
                return self._err(
                    'AgentSession.kubeadp.io "%s" is invalid: spec.%s: '
                    "Forbidden: %s is immutable" % (name, im[0], im[0]),
                    422)
        merge(obj, body or {})
        self.cluster.put(obj)
        if kind == "agentsession":
            # A repo/instructions change rolls the agent pod by itself
            # (ClassifySessionChange, orchestrator.go:366-369); a model
            # change restarts the engine child in place (no roll).
            spec = obj.get("spec") or {}
            before = json.loads(spec_before) or {}
            if (json.dumps(spec.get("repo"), sort_keys=True)
                    != json.dumps(before.get("repo"), sort_keys=True)
                    or json.dumps(spec.get("instructions"), sort_keys=True)
                    != json.dumps(before.get("instructions"), sort_keys=True)):
                ref = ((spec.get("agentRef") or {}).get("name"))
                if ref:
                    self.cluster._roll_agent_pod(ref, self.namespace)
        if kind == "agent":
            life = self.cluster._agent_life.setdefault(
                name, {"seens": 2, "state": "ready", "activity": time.time(),
                       "upd": ""})
            if json.dumps(obj.get("spec"), sort_keys=True) != spec_before:
                # A spec change the controller must roll out: the
                # UpdatePending condition shows the held update
                # (agent_controller.go:552-568); a get clears it again.
                self.cluster._set_cond(obj, "UpdatePending", "True",
                                       "JobsRunning",
                                       "An update waits for running jobs to finish")
                life["upd"] = "set"
            elif json.dumps((obj.get("metadata") or {}).get("annotations"),
                            sort_keys=True) != anns_before:
                # A fresh connection annotation is activity for standby.
                life["activity"] = time.time()
        return self._ok(obj)

    def _r_agent(self, method: str, name: Optional[str], body: Optional[Any]) -> Tuple[int, Dict[str, str], bytes]:
        body = body or {}
        if method == "POST" and name is None:
            denied = self._r_authz("agents", "create")
            if denied:
                return denied
            # The API takes the Agent manifest.
            new = (body.get("metadata") or {}).get("name")
            spec = body.get("spec") or {}
            if not new:
                return self._err("metadata.name is required", 400)
            if not spec.get("projects"):
                return self._err("project is required: every Agent belongs to at least one Project", 400)
            if self.cluster.get("agent", new, self.namespace) is not None:
                return self._err("Agent already exists", 409)
            agent = self.cluster.create_agent(new, self.namespace, {
                "engine": spec.get("engine") or "antigravity",
                "workspaceDir": spec.get("workspaceDir", ""),
            })
            return self._ok(self._agent_resp(agent), 201)
        agent = self.cluster.get("agent", name, self.namespace)
        if agent is None:
            return self._err('Agent "%s" not found' % name, 404)
        if method == "GET":
            return self._ok(self._agent_resp(agent))
        if method == "PUT":
            denied = self._r_authz("agents", "update")
            if denied:
                return denied
            agent.setdefault("spec", {}).update(body)
            self.cluster.put(agent)
            return self._ok(self._agent_resp(agent))
        if method == "DELETE":
            denied = self._r_authz("agents", "delete")
            if denied:
                return denied
            self.cluster.objects.pop(("agent", self.namespace, name), None)
            return self._ok(None)
        return self._err("unsupported fake route %s /agents/%s" % (method, name), 501)

    def _r_agent_list(self, method: str, body: Optional[Any] = None) -> Tuple[int, Dict[str, str], bytes]:
        if method == "POST":
            return self._r_agent("POST", None, body)
        denied = self._r_authz("agents", "list")
        if denied:
            return denied
        denied = self._r_authz("agents", "list")
        if denied:
            return denied
        agents = self.cluster.list("agent", self.namespace)
        return self._ok({"agents": [self._agent_resp(a) for a in agents], "total": len(agents)})

    def _share_token_session(self, token: str) -> Optional[Dict[str, Any]]:
        """Resolve a share token to its session the way the public resolver
        does (internal/server/handlers/share_handler.go resolveShareToken):
        the Secret labelled kubeadp.io/share-token whose data.token matches,
        annotated with the session name/namespace."""
        for s in self.cluster.list("secret", self.namespace):
            if ((s.get("data") or {}).get("token")) != token:
                continue
            labels = (s.get("metadata") or {}).get("labels") or {}
            if labels.get("kubeadp.io/share-token") != "true":
                continue
            ann = (s.get("metadata") or {}).get("annotations") or {}
            name = ann.get("kubeadp.io/session-name")
            ns = ann.get("kubeadp.io/session-namespace") or self.namespace
            if not name:
                return None
            return self.cluster.get("agentsession", name, ns)
        return None

    def _r_share_info(self, token: str) -> Tuple[int, Dict[str, str], bytes]:
        """GET /s/{token}/info (share_handler.go): the public, token-based
        session share resolver; errors mirror shareErrorStatusAndMessage."""
        import datetime
        import fake_j10
        session = self._share_token_session(token)
        now = datetime.datetime.now(datetime.timezone.utc)

        def _invalid() -> Tuple[int, Dict[str, str], bytes]:
            return self._ok({"error": "Not found",
                             "message": "Invalid or expired share link", "code": 404}, 404)
        if session is None:
            # No (or an unannotated) token Secret: unknown or deleted link.
            return _invalid()
        spec = session.get("spec") or {}
        share = spec.get("share")
        if not share or not share.get("enabled"):
            return _invalid()
        if share.get("expiresAt"):
            try:
                exp = datetime.datetime.strptime(share["expiresAt"], "%Y-%m-%dT%H:%M:%SZ")
                exp = exp.replace(tzinfo=datetime.timezone.utc)
                if now >= exp:
                    return _invalid()
            except ValueError:
                return _invalid()
        if not fake_j10.ip_allowed(share.get("allowedIPs") or [], self._client_ip):
            return self._err("This address is not allowed to open the share link.", 403)
        st = session.get("status") or {}
        if st.get("suspended") or st.get("paused") or st.get("phase") == "Stopped":
            return self._err("This session is currently paused.", 409)
        agent_name = (spec.get("agentRef") or {}).get("name", "")
        agent = self.cluster.get("agent", agent_name, self.namespace)
        if agent is None or not (agent.get("status") or {}).get("ready") \
                or (agent.get("status") or {}).get("suspended"):
            return self._err("The agent of this session is not running. Try again later.", 503)
        resp: Dict[str, Any] = {"sessionName": session["metadata"]["name"],
                                "agentName": agent_name,
                                "namespace": session["metadata"]["namespace"],
                                "readOnly": bool(share.get("readOnly", True))}
        if share.get("expiresAt"):
            resp["expiresAt"] = share["expiresAt"]
        return self._ok(resp)

    # -- routes ------------------------------------------------------------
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
        params = params or {}
        # Real-mode callers pass an Authorization header to drive a specific
        # ServiceAccount role; the fake authenticates via self._role instead,
        # so the header is accepted and ignored here.
        # J11: health + ready (mounted before auth in the product; no authz).
        if method == "GET" and path == "/metrics":
            # server.go:456 r.Handle("/metrics", promhttp.Handler()): the
            # controller, A2A and webhook registries.
            return self._text(self.cluster.server_metrics_text(), 200)
        if method == "GET" and path in ("/health", "/ready"):
            return self._ok({"status": "ok", "version": "dev", "uptime": "0s"})
        if method == "PATCH":
            # The operator's RFC 7386 merge-patch routes (authz.go PATCH on
            # the named objects; the merged object goes through the same
            # validation and storage as a PUT, so its spec fields record
            # like any applied one).
            m = re.match(
                r"^/api/v1/namespaces/[^/]+/(agents|agentsessions|agenttemplates|cronjobs|jobs|projects)/([^/?]+)$",
                path)
            if m:
                return self._r_merge_patch(m.group(1), m.group(2), body)
            if path == "/api/v1/config":
                return self._r_merge_patch("kubeadpconfigs", "cluster", body)
        m = re.match(r"^/api/v1/namespaces/[^/]+/agents/([^/]+)/worker/projects$", path)
        if m and method == "GET":
            agent = m.group(1)
            return self._ok(self.cluster.worker_projects(agent, self.namespace))
        m = re.match(
            r"^/api/v1/namespaces/[^/]+/agents/([^/]+)/worker/auth/credentials(?:/([^/]+))?$",
            path,
        )
        if m and method in ("PUT", "DELETE"):
            return self._w_auth_credentials(m.group(1), method, m.group(2), body)
        m = re.match(
            r"^/api/v1/namespaces/[^/]+/agents/([^/]+)/worker/"
            r"(models|auth/status|auth/methods|auth/start|auth/code|auth/cancel|quota"
            r"|quota/refresh|info|capabilities|gc|init)$",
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
                "auth/methods": self._w_auth_methods,
                "gc": self._w_gc,
                "init": self._w_init,
            }[sub]
            return handler(agent, body, params)
        # J46: engine-parity pass-through for the raw worker route manifest
        # (src/kubeadp-agent/docs/routes.json) under /worker/api/v1/*.
        m = re.match(r"^/api/v1/namespaces/[^/]+/agents/([^/]+)/worker/(api/v1.*)$", path)
        if m:
            import fake_46
            return fake_46.worker_parity(self.cluster, self.namespace,
                                         m.group(1), method, path, body)
        m = re.match(r"^/api/v1/namespaces/[^/]+/agents/([^/]+)/quota/refresh$", path)
        if m and method == "POST":
            return self._w_quota_refresh(m.group(1), body, params)
        m = re.match(r"^/api/v1/namespaces/[^/]+/agents/([^/]+)/quota$", path)
        if m and method == "GET":
            return self._agent_quota_v2(m.group(1))
        # J10: share links (public, token-based) + RBAC-gated agent/job routes.
        # /s/{token} is mounted at the root (outside /api/v1) in the product.
        m = re.match(r"^/s/([^/]+)/info$", path)
        if m and method == "GET":
            return self._r_share_info(m.group(1))
        m = re.match(r"^/api/v1/namespaces/[^/]+/agents/?$", path)
        if m and method in ("GET", "POST"):
            return self._r_agent_list(method, body)
        m = re.match(r"^/api/v1/namespaces/[^/]+/agents/([^/]+)$", path)
        if m and method in ("GET", "PUT", "DELETE"):
            return self._r_agent(method, m.group(1), body)
        m = re.match(r"^/api/v1/namespaces/[^/]+/jobs/?$", path)
        if m and method == "POST":
            denied = self._r_authz("jobs", "create")
            if denied:
                return denied
            spec = (body or {}) if isinstance(body, dict) else {}
            if not spec.get("agentRef"):
                # internal/server/handlers/job_handler.go writeError:
                # {error: "Invalid request", message: "agentRef is required:
                # a job runs on an Agent", code: 400} (no field message).
                return self._err("agentRef is required: a job runs on an Agent",
                                 400, error="Invalid request")
            import uuid as _uuid
            jname = "j10-%s" % _uuid.uuid4().hex[:12]
            job = self.cluster.create_job(jname, self.namespace, spec, "noop",
                                          spec.get("engine") or "opencode",
                                          spec.get("description", ""),
                                          max_runtime=None)
            return self._ok(job, 201)
        # J7: AgentSession lifecycle (before the jobs block; "agentsessions"
        # would otherwise fall through to the 404 unknown-route branch).
        # J8: CronJob lifecycle (before the jobs block; "cronjobs" would
        # otherwise fall through to the 404 unknown-route branch).
        if "/cronjobs" in path:
            import fake_70; return fake_70.route_cron(self, method, path, body, params)
        if path.startswith("/api/v1/agentsessions") or "/agentsessions" in path:
            import fake_73; r73 = fake_73.maybe_handle_session_rest(self.cluster, self.namespace, method, path, body)
            if r73 is not None: return r73
            return self._r_session(method, path, body, params)
        # J13: Teams (Team CRs; the fake emulates the team controller's
        # status.members and the operator-managed A2APolicy team-<name>).
        if "/teams" in path:
            return self._r_teams(method, path, body)
        # J44: AgentTemplates + A2APolicies (agenttemplate_handler.go,
        # a2apolicy_handler.go) routed to runner/fake_44.py.
        if "/agenttemplates" in path:
            import fake_44, fake_73
            res = fake_44.r_agenttemplates(self.cluster, self.namespace, method, path, body)
            m_t = re.match(r"^/api/v1/namespaces/[^/]+/agenttemplates/([^/]+)$", path)
            if method == "PUT" and m_t and res[0] == 200: fake_73.reconcile_agents_for_template(self.cluster, m_t.group(1), self.namespace)
            return res
        if "/a2apolicies" in path or "/a2a/can-message" in path:
            import fake_44
            return fake_44.r_a2apolicies(self.cluster, self.namespace, method, path, body, params)
        if path.startswith("/api/v1/a2a/v1/directory"):
            return self._r_a2a_directory(params)
        if path.startswith("/api/v1/a2a/v1/audit"):
            # The audit sink (a2a_audit_handler.go): daemons POST batches with
            # mesh tokens, users GET the ring. The in-memory suite has no mesh
            # daemons (J34: the message plane is real only), so the ring
            # stays empty; the route answers with the product's shape.
            return self._ok({"Rows": []})
        if "/a2a/can-message" in path:
            head, _, qs = path.partition("?")
            ns = head.split("/api/v1/namespaces/", 1)[1].split("/", 1)[0]
            qp = dict(params or {})
            for kv in qs.split("&"):
                if kv and "=" in kv:
                    k, _, v = kv.partition("=")
                    qp.setdefault(k, v)
            return self._r_a2a_canmessage(ns, qp)
        # J14: the operator proxies the worker's job list and serves the
        # agent's pods (agent_worker.go / agent_handler.go).
        m = re.match(r"^/api/v1/namespaces/[^/]+/agents/([^/]+)/worker/jobs$", path)
        if m and method == "GET":
            return self._r_worker_jobs(m.group(1))
        m = re.match(r"^/api/v1/namespaces/[^/]+/agents/([^/]+)/pods$", path)
        if m and method == "GET":
            return self._r_agent_pods(m.group(1))
        m = re.match(r"^/api/v1/namespaces/[^/]+/agents/([^/]+)/pods/([^/]+)/logs$", path)
        if m and method == "GET":
            return self._r_pod_logs(m.group(1), m.group(2))
        # J15: Projects CRUD (projects.go; the worker/projects proxy route is
        # matched above, so "/projects" here is the CR surface only).
        m = re.match(
            r"^/api/v1/namespaces/[^/]+/projects/([^/]+)/repos/([^/]+)/branches$", path)
        if m and method == "GET":
            # projects.go Branches proxies the worker's ProjectBranches
            # (GET /api/v1/projects/{name}/branches); the fake checkout
            # answers the one branch its repo has.
            return self._ok({"branches": ["main"], "default": "main"})
        if "/projects" in path:
            return self._r_projects(method, path, body)
        # J48: the access roles the Roles console page reads (namespace roles,
        # cluster roles, and the access discovery the role form uses).
        if "/roles" in path or "/clusterroles" in path or "/access/discovery" in path:
            return self._r_roles(method, path, body)
        # J14: the control-plane log sources the Logs console page reads.
        if "/system/logs" in path:
            return self._r_system_logs(method, path)
        # J49: the cluster configuration the Configuration console page reads.
        if "/config" in path:
            return self._r_config(method, path, body)
        m = re.match(r"^/api/v1/namespaces/[^/]+/jobs$", path)
        if m and method == "GET":
            denied = self._r_authz("jobs", "list")
            if denied:
                return denied
            jobs = self.cluster.list("job", self.namespace)
            return self._ok({"jobs": [job_to_response(j) for j in jobs],
                             "total": len(jobs),
                             "pagination": {"limit": 0, "offset": 0,
                                            "totalCount": len(jobs), "hasMore": False}})
        m = re.match(r"^/api/v1/namespaces/[^/]+/jobs/([^/]+)$", path)
        if m and method == "GET":
            denied = self._r_authz("jobs", "get")
            if denied:
                return denied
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
        if m and method == "POST" and m.group(2) == "quota-override":
            # Mirror the route table (authz.go:68 jobs/update/quota-override).
            denied = self._r_authz("jobs", "update", "quota-override")
            if denied:
                return denied
            from fake_j9 import ANNOTATION_QUOTA_OVERRIDE
            job = self._job(m.group(1))
            if job is None:
                return self._err("job not found", 404)
            job["metadata"].setdefault("annotations", {})[ANNOTATION_QUOTA_OVERRIDE] = "true"
            self.cluster.objects[("job", self.namespace, m.group(1))] = job
            # job_controller.go:1840: a start with an override emits
            # QuotaOverride; the decision itself is counted.
            self.cluster._bump("kubeadp_quota_decisions_total")
            self.cluster._emit("Job", m.group(1), "QuotaOverride")
            return self._ok({"overridden": True})
        if not m:
            return self._err("unknown route %s %s" % (method, path), 404)
        name, sub = m.group(1), m.group(2)
        denied = self._r_authz("jobs", "update", sub)
        if denied:
            return denied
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

    # -- J13: Teams, A2A policies, directory -------------------------------
    def _r_teams(self, method: str, path: str, body: Optional[Any]) -> Tuple[int, Dict[str, str], bytes]:
        """J13 Teams (team_handler.go, Team CRs) + the team controller's
        status.members and the operator-managed A2APolicy team-<name>
        (internal/controller/team_controller.go reconcileTeamA2APolicy)."""
        ns = self.namespace
        m = re.match(r"^/api/v1/namespaces/[^/]+/teams/?$", path)
        if m:
            if method == "GET":
                teams = self.cluster.list("team", ns)
                return self._ok({"teams": teams, "total": len(teams)})
            if method == "POST":
                body = body or {}
                name = body.get("name", "")
                if not name:
                    return self._err("name is required", 400, error="invalid_request")
                if self.cluster.get("team", name, ns) is not None:
                    return self._err("team already exists", 409)
                spec = {"displayName": body.get("displayName", ""),
                        "description": body.get("description", "")}
                a2a = body.get("a2a")
                if a2a is not None:
                    spec["a2a"] = a2a
                obj = {"apiVersion": "kubeadp.io/v1alpha1", "kind": "Team",
                       "metadata": {"name": name, "namespace": ns},
                       "spec": spec,
                       "status": {"members": [],
                                  "conditions": [self.cluster._cond("Ready", "True", "Ready", "team is ready")]}}
                self.cluster.apply(obj)
                self.cluster.ensure_team_policy(name, ns, bool((a2a or {}).get("enabled", True)))
                return self._ok(obj, 201)
            return self._err("method not allowed", 405)
        m = re.match(r"^/api/v1/namespaces/[^/]+/teams/([^/]+)$", path)
        if m:
            name = m.group(1)
            team = self.cluster.get("team", name, ns)
            if method == "GET":
                if team is None:
                    return self._err("Team not found", 404)
                # team_handler.go toTeamResponse: members live at the TOP level
                # of TeamResponse (each with .name), not under status.
                raw_members = ((team.get("status") or {}).get("members")) or []
                members = [{"name": m.get("agent"), "hosts": [],
                            "ready": True} for m in raw_members]
                resp = {
                    "group": team.get("metadata", {}).get("name"),
                    "namespace": ns,
                    "valid": True,
                    "members": members,
                    "jobs": {"running": 0, "queued": 0},
                    "conditions": ((team.get("status") or {}).get("conditions")) or [],
                    "displayName": (team.get("spec") or {}).get("displayName", ""),
                }
                return self._ok(resp)
            if method == "PUT":
                if team is None:
                    return self._err("Team not found", 404)
                team.setdefault("spec", {}).update(body or {})
                self.cluster.apply(team)
                a2a = (body or {}).get("a2a")
                if a2a is not None:
                    self.cluster.ensure_team_policy(name, ns, bool(a2a.get("enabled", True)))
                return self._ok(team)
            if method == "DELETE":
                if team is None:
                    return self._err("Team not found", 404)
                members = [a["metadata"]["name"] for a in self.cluster.list("agent", ns)
                           if ((a.get("spec") or {}).get("teamRef") or {}).get("name") == name]
                if members:
                    return self._err('Cannot delete team "%s": %d member agent(s) still belong to it (%s)'
                                     % (name, len(members), ", ".join(members)),
                                     409, error="team_has_members")
                del self.cluster.objects[("team", ns, name)]
                self.cluster.objects.pop(("a2apolicy", ns, "team-" + name), None)
                return 204, {}, b""
            return self._err("method not allowed", 405)
        m = re.match(r"^/api/v1/namespaces/[^/]+/teams/([^/]+)/members/([^/]+)/move$", path)
        if m and method == "POST":
            team_name, agent_name = m.group(1), m.group(2)
            target = (body or {}).get("targetTeam", "")
            if not target:
                return self._err("targetTeam is required", 400)
            if self.cluster.get("team", target, ns) is None:
                return self._err("Target team not found", 404)
            agent = self.cluster.get("agent", agent_name, ns)
            if agent is None:
                return self._err("Agent not found", 404)
            old = ((agent.get("spec") or {}).get("teamRef") or {}).get("name", "")
            agent["spec"]["teamRef"] = {"name": target}
            self.cluster.apply(agent)
            self.cluster.move_team_member(old, target, agent_name, ns)
            return self._ok({"agent": agent_name, "team": target})
        return self._err("unknown route %s %s" % (method, path), 404)

    # -- A2A can-message (a2a_canmessage_handler.go) -----------------------
    _A2A_ACTIONS = ("send", "reply", "read-task", "list", "interrupt",
                    "jobs:start", "jobs:control")

    def _r_a2a_canmessage(self, ns: str, params: Dict[str, str]) -> Tuple[int, Dict[str, str], bytes]:
        """GET /api/v1/namespaces/{ns}/a2a/can-message: the same policy
        evaluation the messages path performs, answered as a question."""
        from_name = params.get("from") or ""
        to_name = params.get("to") or ""
        from_kind = params.get("fromKind") or "agent"
        to_kind = params.get("toKind") or "agent"
        to_ns = params.get("toNamespace") or ns
        action = params.get("action") or "send"
        if action not in self._A2A_ACTIONS:
            return self._err("unknown action: %s" % action, 400)
        src = self._a2a_principal(ns, from_kind, from_name)
        dst = self._a2a_principal(to_ns, to_kind, to_name)
        resp = {
            "from": self._a2a_ref(ns, from_kind, from_name, src),
            "to": self._a2a_ref(to_ns, to_kind, to_name, dst),
            "action": action,
        }
        if src is None:
            resp.update({"allowed": False, "decision": "unknown_sender",
                         "reason": "The sender does not exist or is not running."})
            return self._ok(resp)
        if dst is None:
            resp.update({"allowed": False, "decision": "unknown_receiver",
                         "reason": "The receiver does not exist or is not running."})
            return self._ok(resp)
        rules = []
        for pol in self.cluster.list("a2apolicy", ns):
            for r in ((pol.get("spec") or {}).get("rules") or []):
                rules.append(r)
        denying, allowing = "", ""
        for r in rules:
            acts = r.get("actions") or []
            if acts and action not in acts:
                continue
            if not self._a2a_selector(r.get("from"), src):
                continue
            if not self._a2a_selector(r.get("to"), dst):
                continue
            if (r.get("effect") or "") == "Deny":
                denying = denying or r.get("name", "")
            elif (r.get("effect") or "") == "Allow":
                allowing = allowing or r.get("name", "")
        if denying:
            resp.update({"allowed": False, "decision": "denied_by_rule",
                         "rule": denying,
                         "reason": "Refused by rule %s." % denying})
        elif allowing:
            resp.update({"allowed": True, "decision": "allowed",
                         "rule": allowing,
                         "reason": "Allowed by rule %s." % allowing})
        else:
            resp.update({"allowed": False, "decision": "denied_by_default",
                         "reason": "No rule allows this; everything that no "
                                   "rule allows is refused."})
        return self._ok(resp)

    def _a2a_principal(self, ns: str, kind: str, name: str):
        obj = self.cluster.get(kind, name, ns)
        if not obj:
            return None
        ref = ((obj.get("spec") or {}).get("agentRef") or {}).get("name", "")
        team = ""
        if kind == "agent":
            team = ((obj.get("spec") or {}).get("teamRef") or {}).get("name", "")
            agent = name
        else:
            host = self.cluster.get("agent", ref, ns) or {}
            team = ((host.get("spec") or {}).get("teamRef") or {}).get("name", "")
            agent = ref
        return {"kind": kind, "name": name, "team": team, "agent": agent}

    @staticmethod
    def _a2a_ref(ns: str, kind: str, name: str, p):
        ref = {"kind": kind, "name": name, "namespace": ns}
        if p:
            ref["agent"] = p["agent"]
        return ref

    @staticmethod
    def _a2a_selector(sel: Any, p: Dict[str, str]) -> bool:
        """PrincipalSelector.Matches for the keys the fake policies use."""
        if not isinstance(sel, dict) or not sel:
            return True
        if sel.get("principalKind") and sel["principalKind"] != p["kind"]:
            return False
        if sel.get("team") and sel["team"] != p["team"]:
            return False
        if sel.get("agent") and sel["agent"] != p["agent"]:
            return False
        return True

    def _r_a2a_directory(self, params: Dict[str, str]) -> Tuple[int, Dict[str, str], bytes]:
        """GET /api/v1/a2a/v1/directory (a2a_directory_handler.go): the A2A
        directory of a namespace."""
        ns = params.get("namespace") or self.namespace
        entries = []
        for a in self.cluster.list("agent", ns):
            spec = a.get("spec") or {}
            st = a.get("status") or {}
            entries.append({
                "name": a["metadata"]["name"], "namespace": ns, "kind": "agent",
                "engine": spec.get("engine", ""),
                "team": (spec.get("teamRef") or {}).get("name", ""),
                "state": "ready" if st.get("ready") else "unknown",
                "url": st.get("url", ""),
            })
        return self._ok({"entries": entries, "total": len(entries)})

    # -- J14: worker job list proxy + agent pods ---------------------------
    def _r_worker_jobs(self, agent: str) -> Tuple[int, Dict[str, str], bytes]:
        """GET /agents/{name}/worker/jobs (agent_worker.go): the operator
        proxies the worker's job list; entries carry the worker job_id."""
        if self.cluster.get("agent", agent, self.namespace) is None:
            return self._err("Agent not found", 404)
        out = []
        for j in self.cluster.list("job", self.namespace):
            if ((j.get("spec") or {}).get("agentRef") or {}).get("name", "") != agent:
                continue
            st = j.get("status") or {}
            worker = st.get("worker") or {}
            out.append({"job_id": st.get("jobId", ""),
                        "name": j["metadata"]["name"],
                        "project": j["spec"].get("project", ""),
                        "engine": worker.get("engine", ""),
                        "status": worker.get("status", ""),
                        "phase": st.get("phase", ""),
                        "created_at": (j.get("metadata") or {}).get("creationTimestamp", ""),
                        "updated_at": st.get("completionTime", "")})
        return self._ok(out)

    def _r_agent_pods(self, agent: str) -> Tuple[int, Dict[str, str], bytes]:
        """GET /agents/{name}/pods (agent_handler.go): pods labelled
        kubeadp.io/agent=<name> (controller.AgentLabelKey)."""
        if self.cluster.get("agent", agent, self.namespace) is None:
            return self._err("Agent not found", 404)
        pods = []
        for p in self.cluster.list("pod", self.namespace):
            if ((p.get("metadata") or {}).get("labels") or {}).get("kubeadp.io/agent") != agent:
                continue
            st = p.get("status") or {}
            css = st.get("containerStatuses") or []
            pods.append({
                "name": p["metadata"]["name"],
                "phase": st.get("phase", ""),
                "containers": [c.get("name", "") for c in ((p.get("spec") or {}).get("containers") or [])],
                "ready": bool(css) and all(c.get("ready") for c in css),
                "restarts": sum(int(c.get("restartCount", 0)) for c in css),
            })
        return self._ok({"pods": pods})

    def _r_pod_logs(self, agent: str, pod: str) -> Tuple[int, Dict[str, str], bytes]:
        """GET /agents/{name}/pods/{pod}/logs: plain-text log lines."""
        found = [q for q in self.cluster.list("pod", self.namespace)
                 if q["metadata"]["name"] == pod
                 and ((q.get("metadata") or {}).get("labels") or {}).get("kubeadp.io/agent") == agent]
        if not found:
            return self._err("Pod not found", 404)
        return self._text('\n'.join([
            '{"level":"info","msg":"agent server ready"}',
            '{"level":"info","msg":"worker listening on 127.0.0.1:4096"}',
        ]))

    # -- J15: Projects ------------------------------------------------------
    def _project_to_response(self, proj: Dict[str, Any]) -> Dict[str, Any]:
        """Mirror internal/server/handlers/projects.go projectToResponse:
        the REST surface of a Project is a flat view (top-level scalars)
        that still carries the full spec. The offline consumers that keep
        reading metadata get it alongside the documented fields."""
        meta = proj.get("metadata") or {}
        spec = proj.get("spec") or {}
        status = proj.get("status") or {}
        conditions = status.get("conditions") or []
        repos: List[Dict[str, Any]] = []
        for r in spec.get("repos") or []:
            git = r.get("git") or {}
            repos.append({"name": r.get("name", ""),
                          "url": git.get("repository", ""),
                          "defaultBranch": git.get("ref", "")})
        resp: Dict[str, Any] = {
            "name": meta.get("name", ""),
            "namespace": meta.get("namespace", self.namespace),
            "generation": meta.get("generation", 0),
            "displayName": spec.get("displayName", ""),
            "description": spec.get("description", ""),
            "repos": repos,
            "agents": status.get("agents") or [],
            # The real view carries the spec's contexts as items (with
            # stable ids); offline the spec items are the view.
            "contexts": spec.get("contexts") or [],
            "valid": any(c.get("type") == "Valid" and c.get("status") == "True"
                         for c in conditions),
            "spec": spec,
            "secrets": status.get("secrets") or [],
            "metadata": meta,
        }
        if status.get("hindsightBank"):
            resp["hindsightBank"] = status["hindsightBank"]
        if conditions:
            resp["conditions"] = [
                {"type": c.get("type", ""), "status": str(c.get("status", "")),
                 "reason": c.get("reason", ""), "message": c.get("message", "")}
                for c in conditions]
        if meta.get("creationTimestamp"):
            resp["createdAt"] = meta["creationTimestamp"]
        return resp

    def _r_projects(self, method: str, path: str, body: Optional[Any]) -> Tuple[int, Dict[str, str], bytes]:
        """J15 Projects (projects.go): POST creates the Project CR (inline
        spec fields), PUT/DELETE manage it; DELETE is refused while an Agent
        references the project."""
        ns = self.namespace
        m = re.match(r"^/api/v1/namespaces/[^/]+/projects/?$", path)
        if m:
            if method == "GET":
                projects = self.cluster.list("project", ns)
                return self._ok({"projects": [self._project_to_response(p)
                                               for p in projects],
                                 "total": len(projects)})
            if method == "POST":
                body = body or {}
                name = body.get("name", "")
                if not name:
                    return self._err("name is required", 400, error="invalid_request")
                if self.cluster.get("project", name, ns) is not None:
                    return self._err("project already exists", 409)
                spec = dict(body.get("spec") or {})
                for k, v in body.items():
                    if k not in ("name", "namespace", "spec", "apiVersion", "kind"):
                        spec[k] = v
                return self._ok(self.cluster.create_project(name, ns, spec), 201)
            return self._err("method not allowed", 405)
        m = re.match(r"^/api/v1/namespaces/[^/]+/projects/([^/]+)$", path)
        if m:
            name = m.group(1)
            proj = self.cluster.get("project", name, ns)
            if method == "GET":
                if proj is None:
                    return self._err("Project not found", 404)
                return self._ok(self._project_to_response(proj))
            if method == "PUT":
                if proj is None:
                    return self._err("Project not found", 404)
                proj.setdefault("spec", {}).update(body or {})
                self.cluster.apply(proj)
                return self._ok(proj)
            if method == "DELETE":
                if proj is None:
                    return self._err("Project not found", 404)
                users = [a["metadata"]["name"] for a in self.cluster.list("agent", ns)
                         if name in [q.get("name", "") for q in (a.get("spec") or {}).get("projects") or []]]
                if users:
                    return self._err("project is referenced by %d agent(s): %s"
                                     % (len(users), ", ".join(users)), 409)
                del self.cluster.objects[("project", ns, name)]
                return 204, {}, b""
            return self._err("method not allowed", 405)
        return self._err("unknown route %s %s" % (method, path), 404)

    # -- agent-worker proxy routes (J6: the worker's own surfaces) --------
    # The controller proxies these to the agent's worker; the engine is the
    # agent's spec.engine (never another agent's, never a cross-engine
    # fallback -- server/mod.rs models_cmd / check_auth_supported).
    def _r_session(self, method: str, path: str, body: Optional[Any],
                   params: Dict[str, str]) -> Tuple[int, Dict[str, str], bytes]:
        """J7 AgentSession routes -> runner/fake_j7.FakeSessionBackend. The
        backend returns {code, obj} (JSON), {code, obj:None} (204), or
        {code, text} (log, text/plain)."""
        b = self._sessions
        if re.match(r"^/api/v1/agentsessions$", path) and method == "GET":
            res = b.list()
        elif re.match(r"^/api/v1/namespaces/[^/]+/agentsessions/?$", path):
            if method == "GET":
                res = b.list()
            elif method == "POST":
                res = b.create(body or {})
            else:
                return self._err("method not allowed", 405)
        else:
            m = re.match(r"^/api/v1/namespaces/[^/]+/agentsessions/([^/]+)$", path)
            if m and method == "GET":
                res = b.get(m.group(1))
            elif m and method == "DELETE":
                res = b.delete(m.group(1))
            else:
                m = re.match(r"^/api/v1/namespaces/[^/]+/agentsessions/([^/]+)/share$", path)
                if m and method == "GET":
                    res = b.share_get(m.group(1))
                elif m and method == "POST":
                    res = b.share_post(m.group(1), body or {})
                elif m and method == "DELETE":
                    res = b.share_delete(m.group(1))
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
                            return self._err("unknown session subresource %s" % sub, 404)
                    elif m and method == "GET" and m.group(2) == "log":
                        res = b.log(m.group(1), params or {})
                    elif m and method == "GET" and m.group(2) == "files":
                        res = b.files(m.group(1), params or {})
                    elif m and method == "GET" and m.group(2) == "cat":
                        res = b.cat(m.group(1), params or {})
                    else:
                        return self._err("unknown session route %s %s" % (method, path), 404)
        code = res["code"]
        if "text" in res:
            return code, {"Content-Type": "text/plain; charset=utf-8"}, res["text"].encode("utf-8")
        obj = res.get("obj")
        if obj is None:
            return code, {}, b""
        return self._ok(obj, code)

    def _role_item(self, kind: str, name: str, ns: str):
        """The RoleItem the Roles console page renders for a stored role."""
        key = (kind, ns if kind == "role" else "", name)
        data = self.cluster.objects.get(key)
        if data is None:
            return None
        item = {
            "kind": "Role" if kind == "role" else "ClusterRole",
            "name": name,
            "scope": "namespace" if kind == "role" else "cluster",
            "system": bool(data.get("system", False)),
            "rules": data.get("rules", []),
            "availableForAccess": data.get("availableForAccess"),
            "releasedHere": True,
            "usedBy": self._role_used_by(kind, name),
            "creationTimestamp": data.get("creationTimestamp", "2026-01-01T00:00:00Z"),
            "resourceVersion": data.get("resourceVersion", "1"),
        }
        if kind == "role":
            item["namespace"] = ns
        return item

    def _role_used_by(self, kind: str, name: str) -> List[Dict[str, Any]]:
        """The jobs/sessions/cron jobs whose spec.access.roles name this role
        (the Used By column of the Roles page)."""
        want = "Role" if kind == "role" else "ClusterRole"
        kindmap = {"job": "Job", "agentsession": "AgentSession", "cronjob": "CronJob"}
        users: List[Dict[str, Any]] = []
        for (ckind, cns, cname), obj in list(self.cluster.objects.items()):
            ru_kind = kindmap.get(ckind)
            if not ru_kind:
                continue
            acc = ((obj.get("spec") or {}).get("access")) or {}
            for r in acc.get("roles") or []:
                if r.get("kind") == want and r.get("name") == name:
                    user = {"kind": ru_kind, "name": cname, "namespace": cns}
                    if user not in users:
                        users.append(user)
        return users

    def _r_roles(self, method: str, path: str, body: Optional[Any]) -> Tuple[int, Dict[str, str], bytes]:
        """J44 Role/ClusterRole + access discovery -> the access roles the
        Roles console page reads. Mirrors
        internal/server/handlers/roles_handler.go response shapes."""
        body = body or {}

        m = re.match(r"^/api/v1/namespaces/([^/]+)/access/discovery$", path)
        if m and method == "GET":
            denied = self._r_authz("access", "list", "discovery")
            if denied:
                return denied
            return self._ok({"groups": [
                {"name": "kubeadp.io", "resources": [
                    {"name": "jobs", "namespaced": True, "verbs": ["create", "get", "list"]},
                    {"name": "agentsessions", "namespaced": True, "verbs": ["create", "get", "list"]},
                    {"name": "cronjobs", "namespaced": True, "verbs": ["create", "get", "list"]},
                ]},
                {"name": "", "resources": [
                    {"name": "pods", "namespaced": True, "verbs": ["get", "list"]},
                ]},
            ]})

        m = re.match(r"^/api/v1/namespaces/([^/]+)/roles/?$", path)
        if m:
            ns = m.group(1)
            if method == "GET":
                denied = self._r_authz("roles", "list")
                if denied:
                    return denied
                items = [self._role_item("role", kname, kns) for (k, kns, kname) in list(self.cluster.objects) if k == "role" and kns == ns]
                return self._ok({"items": items})
            if method == "POST":
                denied = self._r_authz("roles", "create")
                if denied:
                    return denied
                name = body.get("name")
                if not name:
                    return self._err("name is required", 400, "BadRequest")
                key = ("role", ns, name)
                if key in self.cluster.objects:
                    return self._err("role %s already exists" % name, 409, "AlreadyExists")
                if name.startswith("system:"):
                    return self._err("role %s is a system role and is read-only" % name, 403, "Forbidden")
                self.cluster.objects[key] = {
                    "name": name, "namespace": ns, "rules": body.get("rules", []),
                    "availableForAccess": body.get("availableForAccess", True),
                    "system": False, "creationTimestamp": "2026-01-01T00:00:00Z",
                    "resourceVersion": "1",
                }
                return self._ok({"item": self._role_item("role", name, ns), "warning": None}, 201)

        m = re.match(r"^/api/v1/namespaces/([^/]+)/roles/([^/]+)$", path)
        if m:
            ns, name = m.group(1), m.group(2)
            key = ("role", ns, name)
            if method == "GET":
                denied = self._r_authz("roles", "get")
                if denied:
                    return denied
                item = self._role_item("role", name, ns)
                return self._ok(item) if item else self._err("role %s not found" % name, 404)
            if method == "PUT":
                denied = self._r_authz("roles", "update")
                if denied:
                    return denied
                if key not in self.cluster.objects:
                    return self._err("role %s not found" % name, 404)
                if not body.get("resourceVersion"):
                    return self._err("resourceVersion is required to update a role", 400, "BadRequest")
                if name.startswith("system:"):
                    return self._err("role %s is a system role and is read-only" % name, 403, "Forbidden")
                data = self.cluster.objects[key]
                if "rules" in body:
                    data["rules"] = body["rules"]
                if body.get("availableForAccess") is not None:
                    data["availableForAccess"] = body["availableForAccess"]
                data["resourceVersion"] = str(int(data.get("resourceVersion", "1")) + 1)
                return self._ok({"item": self._role_item("role", name, ns), "warning": None})
            if method == "DELETE":
                denied = self._r_authz("roles", "delete")
                if denied:
                    return denied
                if key not in self.cluster.objects:
                    return self._err("role %s not found" % name, 404)
                if name.startswith("system:"):
                    return self._err("role %s is a system role and is read-only" % name, 403, "Forbidden")
                del self.cluster.objects[key]
                return 204, {}, b""

        m = re.match(r"^/api/v1/namespaces/([^/]+)/roles/([^/]+)/available$", path)
        if m and method == "POST":
            ns, name = m.group(1), m.group(2)
            denied = self._r_authz("roles", "update", "available")
            if denied:
                return denied
            key = ("role", ns, name)
            if key not in self.cluster.objects:
                return self._err("role %s not found" % name, 404)
            avail = bool(body.get("available", False))
            self.cluster.objects[key]["availableForAccess"] = avail
            return self._ok({"available": avail})

        m = re.match(r"^/api/v1/clusterroles/?$", path)
        if m:
            if method == "GET":
                denied = self._r_authz("clusterroles", "list")
                if denied:
                    return denied
                items = [self._role_item("clusterrole", kname, "") for (k, _kns, kname) in list(self.cluster.objects) if k == "clusterrole"]
                return self._ok({"items": items})
            if method == "POST":
                denied = self._r_authz("clusterroles", "create")
                if denied:
                    return denied
                name = body.get("name")
                if not name:
                    return self._err("name is required", 400, "BadRequest")
                key = ("clusterrole", "", name)
                if key in self.cluster.objects:
                    return self._err("cluster role %s already exists" % name, 409, "AlreadyExists")
                if name.startswith("system:"):
                    return self._err("cluster role %s is a system role and is read-only" % name, 403, "Forbidden")
                self.cluster.objects[key] = {
                    "name": name, "namespace": None, "rules": body.get("rules", []),
                    "availableForAccess": body.get("availableForAccess", True),
                    "system": False, "creationTimestamp": "2026-01-01T00:00:00Z",
                    "resourceVersion": "1",
                }
                return self._ok({"item": self._role_item("clusterrole", name, ""), "warning": None}, 201)

        m = re.match(r"^/api/v1/clusterroles/([^/]+)$", path)
        if m:
            name = m.group(1)
            key = ("clusterrole", "", name)
            if method == "GET":
                denied = self._r_authz("clusterroles", "get")
                if denied:
                    return denied
                item = self._role_item("clusterrole", name, "")
                return self._ok(item) if item else self._err("cluster role %s not found" % name, 404)
            if method == "PUT":
                denied = self._r_authz("clusterroles", "update")
                if denied:
                    return denied
                if key not in self.cluster.objects:
                    return self._err("cluster role %s not found" % name, 404)
                if not body.get("resourceVersion"):
                    return self._err("resourceVersion is required to update a role", 400, "BadRequest")
                if name.startswith("system:"):
                    return self._err("cluster role %s is a system role and is read-only" % name, 403, "Forbidden")
                data = self.cluster.objects[key]
                if "rules" in body:
                    data["rules"] = body["rules"]
                if body.get("availableForAccess") is not None:
                    data["availableForAccess"] = body["availableForAccess"]
                data["resourceVersion"] = str(int(data.get("resourceVersion", "1")) + 1)
                return self._ok({"item": self._role_item("clusterrole", name, ""), "warning": None})
            if method == "DELETE":
                denied = self._r_authz("clusterroles", "delete")
                if denied:
                    return denied
                if key not in self.cluster.objects:
                    return self._err("cluster role %s not found" % name, 404)
                if name.startswith("system:"):
                    return self._err("cluster role %s is a system role and is read-only" % name, 403, "Forbidden")
                del self.cluster.objects[key]
                return 204, {}, b""

        m = re.match(r"^/api/v1/clusterroles/([^/]+)/available$", path)
        if m and method == "POST":
            name = m.group(1)
            denied = self._r_authz("clusterroles", "update", "available")
            if denied:
                return denied
            key = ("clusterrole", "", name)
            if key not in self.cluster.objects:
                return self._err("cluster role %s not found" % name, 404)
            avail = bool(body.get("available", False))
            self.cluster.objects[key]["availableForAccess"] = avail
            return self._ok({"available": avail})

        return self._err("unknown route %s %s" % (method, path), 404)

    def _r_system_logs(self, method: str, path: str) -> Tuple[int, Dict[str, str], bytes]:
        # GET /api/v1/system/logs (internal/server/handlers/system_logs_handler.go
        # ListSources): the control-plane pods of this release (controller,
        # server, tracker-bridge) with their containers, start, restarts and
        # readiness. The Logs console page renders exactly this list.
        m = re.match(r"^/api/v1/system/logs$", path)
        if m and method == "GET":
            return self._ok({"sources": [
                {"component": "controller",
                 "pod": "kubeadp-controller-0",
                 "containers": ["kubeadp-agent"],
                 "start": "2026-12-29T00:00:00Z",
                 "restarts": 0, "ready": True},
                {"component": "server",
                 "pod": "kubeadp-server-0",
                 "containers": ["kubeadp-agent"],
                 "start": "2026-12-29T00:00:00Z",
                 "restarts": 0, "ready": True},
                {"component": "tracker-bridge",
                 "pod": "kubeadp-tracker-bridge-0",
                 "containers": ["kubeadp-agent"],
                 "start": "2026-12-29T00:00:00Z",
                 "restarts": 0, "ready": True},
            ]})
        return self._err("unknown route %s %s" % (method, path), 404)

    def _r_config(self, method: str, path: str, body: Optional[Any]) -> Tuple[int, Dict[str, str], bytes]:
        # GET/PUT /api/v1/config (internal/server/handlers/config_handler.go):
        # the cluster-scoped KubeadpConfig the Configuration console page
        # reads and edits. The page renders the cleanup policy, the worker
        # defaults and the raw spec; it stores one singleton named 'cluster'.
        m = re.match(r"^/api/v1/config$", path)
        if not m:
            return self._err("unknown route %s %s" % (method, path), 404)
        import fake_73; r73 = fake_73.maybe_handle_config_rest(self.cluster, method, path, body)
        if r73 is not None: return r73
        if method == "GET":
            denied = self._r_authz("kubeadpconfigs", "get")
            if denied:
                return denied
            cfg = self.cluster.get("kubeadpconfig", "cluster", "")
            if cfg is None:
                return self._err("configuration not found", 404)
            return self._ok(cfg["response"])
        if method in ("PUT", "PATCH"):
            denied = self._r_authz("kubeadpconfigs", "update")
            if denied:
                return denied
            current = self.cluster.get("kubeadpconfig", "cluster", "")
            if current is None:
                return self._err("configuration not found", 404)
            spec = body or {}
            current["response"].setdefault("cleanup", {}).update({
                k: v for k, v in spec.get("cleanup", {}).items() if v is not None})
            for k in ("systemImage", "jobDefaults", "workerDefaults"):
                if spec.get(k) is not None:
                    current["response"][k] = spec[k]
            current["response"]["rawSpec"] = spec.get("rawSpec") or current["response"].get("rawSpec")
            return self._ok(current["response"])
        return self._err("unknown route %s %s" % (method, path), 404)

    def _r_cron(self, method: str, path: str, body: Optional[Any],
                params: Dict[str, str]) -> Tuple[int, Dict[str, str], bytes]:
        """J8 CronJob routes -> runner/fake_j8.FakeCronBackend. The backend
        returns {code, obj} (JSON) or {code, obj:None} (204)."""
        b = self._cron
        if re.match(r"^/api/v1/cronjobs$", path) and method == "GET":
            res = b.list()
        elif re.match(r"^/api/v1/namespaces/[^/]+/cronjobs/?$", path):
            if method == "GET":
                res = b.list()
            elif method == "POST":
                res = b.create(body or {})
            else:
                return self._err("method not allowed", 405)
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
                        return self._err("unknown cronjob subresource %s" % sub, 404)
                elif m and method == "GET" and m.group(2) == "history":
                    res = b.history(m.group(1))
                else:
                    return self._err("unknown cronjob route %s %s" % (method, path), 404)
        code = res["code"]
        obj = res.get("obj")
        if obj is None:
            return code, {}, b""
        return self._ok(obj, code)

    def _agent_engine(self, agent: str) -> str:
        agent_obj = self.cluster.get("agent", agent, self.namespace)
        engine = ((agent_obj or {}).get("spec") or {}).get("engine", "") or "antigravity"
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
        creds = getattr(self, "_auth_creds", {}).get(agent, {})
        return self._ok({"authenticated": bool(creds)})

    def _w_auth_start(self, agent, body, params):
        engine = self._agent_engine(agent)
        if not ENGINE_SUPPORTS.get(engine, {}).get("auth"):
            return self._w_unsupported("auth", engine)
        if engine == "opencode":
            payload = body if isinstance(body, dict) else {}
            if not payload.get("provider") or not payload.get("method"):
                return self._err("opencode auth login requires provider and method", 500)
            return self._ok({
                "authenticated": False,
                "engine": engine,
                "oauth_url": "https://oauth.example.com/opencode/start?code=MOCK-OPENCODE-1",
                "flow_type": "auto",
                "code": "ABCD-EFGH",
            })
        return self._ok({
            "authenticated": False,
            "engine": engine,
            "oauth_url": "https://auth.mock/%s/start" % engine,
            "flow_type": "code",
        })

    def _w_auth_methods(self, agent, body, params):
        # GET /api/v1/auth/methods (mod.rs auth_methods): the engine's
        # providers and supported auth methods in the CommandOutput
        # envelope; the mock opencode engine answers /api/integration with
        # exactly these providers and methods.
        engine = self._agent_engine(agent)
        return self._ok({
            "stdout_lines": [], "stderr_lines": [], "exit_code": 0,
            "data": [{"id": p, "methods": [{"id": "key"}, {"id": "chatgpt-headless"}]}
                     for p in ("openai", "anthropic", "google")],
            "engine": engine,
        })

    def _w_gc(self, agent, body, params):
        # POST /api/v1/gc (mod.rs gc_job): the prune outcome in the
        # CommandOutput envelope (commands/gc.rs run -> PruneOutcome).
        return self._ok({
            "stdout_lines": ["gc: pruned 0 job records"],
            "stderr_lines": [], "exit_code": 0,
            "data": {"removed_jobs": 0, "removed_sessions": 0},
        })

    def _w_init(self, agent, body, params):
        # POST /api/v1/init (mod.rs init_job): the persisted hindsight
        # config paths in the CommandOutput envelope (commands/init.rs run).
        return self._ok({
            "stdout_lines": ["hindsight config persisted"],
            "stderr_lines": [], "exit_code": 0, "data": {"written": []},
        })

    def _w_auth_code(self, agent, body, params):
        engine = self._agent_engine(agent)
        if not ENGINE_SUPPORTS.get(engine, {}).get("auth"):
            return self._w_unsupported("auth", engine)
        return self._ok({"status": "ok"})

    def _w_auth_cancel(self, agent, body, params):
        # mod.rs cancel_auth: CommandOutput envelope, data.cancelled.
        engine = self._agent_engine(agent)
        if not ENGINE_SUPPORTS.get(engine, {}).get("auth"):
            return self._w_unsupported("auth", engine)
        return self._ok({
            "stdout_lines": [], "stderr_lines": [], "exit_code": 0,
            "data": {"cancelled": True, "engine": engine},
        })

    def _w_auth_credentials(self, agent, method, provider, body):
        engine = self._agent_engine(agent)
        if not ENGINE_SUPPORTS.get(engine, {}).get("auth"):
            return self._w_unsupported("auth", engine)
        store = getattr(self, "_auth_creds", None)
        if store is None:
            store = {}
            self._auth_creds = store
        agent_creds = store.setdefault(agent, {})
        if method == "PUT":
            payload = body if isinstance(body, dict) else {}
            prov = payload.get("provider") or ""
            key = payload.get("api_key") or ""
            if not prov or not key:
                return self._err("provider and api_key are required", 400)
            agent_creds[prov] = key
            # Operator proxy unwraps CommandOutput into AuthCredentialsResponse
            # (internal/server/handlers/agent_worker.go:680, internal/kubeadp/auth.go:82-86).
            return self._ok({
                "authenticated": True, "engine": engine, "provider": prov,
            })
        if method == "DELETE":
            prov = provider or ""
            agent_creds.pop(prov, None)
            # Operator proxy unwraps CommandOutput into AuthDeleteResponse
            # (internal/kubeadp/auth.go:89-93).
            return self._ok({
                "deleted": True, "engine": engine, "provider": prov,
            })
        return self._err("method not allowed", 405)

    def _quota_view(self, agent: str) -> Dict[str, Any]:
        """The worker's GET /api/v1/quota for the agent: the ledger-backed view
        when the Agent configures a provider, else the legacy request-count
        shape (J6-08)."""
        import fake_j9
        agent_obj = self.cluster.get("agent", agent, self.namespace)
        if fake_j9._provider(agent_obj):
            used = self.cluster._agent_ledger(self.namespace, agent)
            return fake_j9.quota_response(agent_obj, used)
        return fake_j9.legacy_quota_response(agent_obj)

    def _w_quota(self, agent, body, params):
        # /worker/quota writeJSONs the raw QuotaResponse. With a provider set
        # it is the ledger-backed view (J9); without one it is the legacy
        # request-count shape with data present (J6-08).
        return self._ok(self._quota_view(agent))

    def _w_quota_refresh(self, agent, body, params):
        if isinstance(body, dict) and body:
            bad = body.get("engine", "")
            if bad and bad not in ("antigravity", "claude-code", "opencode"):
                return self._ok({"error": "unknown engine %s" % bad,
                                 "code": "invalid_engine"}, 400)
        view = self._quota_view(agent)
        view["fetched_at"] = "2026-01-01T10:00:01Z"
        for snap in view.get("snapshots") or []:
            snap["fetched_at"] = "2026-01-01T10:00:01Z"
        return self._ok(view)

    def _agent_quota_v2(self, agent: str):
        """GET /agents/{name}/quota (QuotaV2): the enforcement level + the
        provider snapshots and decision the operator last cached."""
        import fake_j9
        agent_obj = self.cluster.get("agent", agent, self.namespace)
        provider = fake_j9._provider(agent_obj)
        if provider is None:
            return self._ok({"enforcement": "Off", "snapshots": [], "decision": {}})
        used = self.cluster._agent_ledger(self.namespace, agent)
        view = fake_j9.quota_response(agent_obj, used)
        return self._ok({"enforcement": provider.get("enforcement") or "Warn",
                         "snapshots": view["snapshots"],
                         "decision": view["decision"]})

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
             "endpoints": {"auth": sup.get("auth", False)}}],
                         "engines": [engine],
                         "defaults": {"model": ENGINE_MODELS.get(engine, [["default", "Default"]])[0][0]},
                         "features": []})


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
    _r_get_logs = _r_get_job_log  # the real route (authz.go jobs/{name}/logs)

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
            # The operator turns a message-bearing export into a controller-
            # executed commit (JobActionRequest) and then exports the clean
            # tree (job_actions.go Export). The diff/patch base is the job's
            # ORIGINAL base and is NOT advanced by the commit, so the committed
            # work stays visible in the patch (mirrors the real worker).
            m = self.cluster.meta.setdefault(name, {})
            worker = job["status"].setdefault("worker", {})
            snapshot = wt.all_files()
            sha = hashlib.sha256(json.dumps(snapshot, sort_keys=True).encode()).hexdigest()[:12]
            m["_commit_snapshot"] = snapshot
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

    # GET /jobs/{n}/report (job_actions.go Report) proxies the worker's
    # /api/v1/jobs/{job_id}/result and writeJSONs {"report": <engine
    # response>}; there is no operator /result route, so an unknown /result
    # request falls through to the 501 "unsupported fake route" error like
    # a real 404 would.
    def _r_get_report(self, job, name, body, params):
        result = ((job.get("status") or {}).get("worker") or {}).get("result") or ""
        return self._ok({"report": result})

    # -- GET subresources (J2/J3) -----------------------------------------
    def _r_get_todo(self, job, name, body, params):
        # The job's structured /todo, mirroring the fixed worker (KA-104): the
        # emulated todo store is empty for jobs, so the worker falls back to
        # extract_todos over the job's native log (the model's last TodoWrite).
        # The operator unwraps the worker's data to a bare JSON array.
        worker = job["status"].get("worker") or {}
        todos = extract_todos(worker.get("engine", "antigravity"),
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
            # The worker names a repository by its key <project>/<context>
            # (AGENTS.md): the job record's project is the resolved repo key
            # when the job names spec.repository.
            "project": ("%s/%s" % (spec["project"], spec["repository"])
                        if spec.get("project") and spec.get("repository")
                        else spec.get("project", "")),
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
        # The operator stops every job that has not ended (job_handler.go
        # Stop); an ended one gets a 400 "Job has ended".
        phase = (job.get("status") or {}).get("phase", "")
        if phase in ("Completed", "Failed"):
            return self._err("Job has ended", 400, error="BadRequest")
        self.cluster.stop_job(job)
        self.cluster.record_action(job, "stop")
        return self._ok(job_to_response(job))

    # -- POST actions (J1 + J2) -------------------------------------------
    def _do_action(self, job, name, action_type: str, body: Dict[str, Any]) -> Tuple[int, Dict[str, str], bytes]:
        # A job that never ran has no worktree (the offline product admits
        # the cron child but never finishes it): its actions on work are
        # refused like a non-running job's, not a crash.
        wt = self.cluster.worktrees.get(name)
        if wt is None:
            return self._err("job is not running", 409, error="ActionFailed")
        worker = job["status"].setdefault("worker", {})
        m = self.cluster.meta.setdefault(name, {})
        # The fake world is synchronous: an action that is executed is
        # recorded within the operator's wait window and answers 200. The only
        # action NOT executed in time is a retry held for a free slot
        # (ActionQueued) -- that one answers 202 "queued", exactly like the
        # operator when the controller has not recorded it yet (the journey
        # reads the recorded outcome from status.actions either way).
        if action_type == "commit":
            # The commit message is OPTIONAL in the operator's CommitRequest.
            # The diff/patch base is the job's ORIGINAL base (base_ref, fixed at
            # creation) and a commit does NOT advance it (src/kubeadp-agent
            # diff.rs / export.rs): the committed work stays visible. Only the
            # revert-to-commit snapshot is recorded (as _commit_snapshot).
            snapshot = wt.all_files()
            sha = hashlib.sha256(json.dumps(snapshot, sort_keys=True).encode()).hexdigest()[:12]
            m["_commit_snapshot"] = snapshot
            worker["commit"] = sha
            worker.setdefault("commits", []).append(sha)
            aid = self.cluster.record_action(job, "commit")
            return self._ok({"status": "committed", "actionId": aid})
        if action_type == "discard":
            files = body.get("files")
            if not files:
                return self._err("files required", 400)
            for rel in files:
                wt.remove(rel)
            aid = self.cluster.record_action(job, "discard")
            return self._ok({"status": "discarded", "actionId": aid})
        if action_type == "review":
            aid = self.cluster.record_action(job, "review")
            return self._ok({"status": "reviewed", "actionId": aid})
        if action_type == "retry":
            prompt = body.get("prompt", "")
            self.cluster.retry_job(job, prompt or ("scenario:%s" % (body.get("scenario") or "noop")))
            # A retry HELD for a free slot (ActionQueued) is not executed, so
            # it answers 202 queued even on a terminal job; an executed retry
            # is recorded within the wait window and answers 200.
            held = any((c or {}).get("type") == "ActionQueued"
                       for c in (job["status"].get("conditions") or []))
            aid = str(uuid.uuid4())[:8] if held else self.cluster.record_action(job, "retry")
            return self._action_resp(held, aid, "retried")
        if action_type == "kill":
            worker["status"] = "killed"
            job["status"]["phase"] = "Completed"
            job["status"]["completionTime"] = _now()
            aid = self.cluster.record_action(job, "kill")
            self.cluster._set_cond(job, "Stopped", "True", "Killed", "Job killed")
            self.cluster._bump("kubeadp_jobs_total")
            # Killing cancels a still-waiting retry (job_actions.go:191-193):
            # the held ActionQueued retry is recorded as cancelled, not run.
            if any((c or {}).get("type") == "ActionQueued"
                   for c in (job["status"].get("conditions") or [])):
                job["status"]["actions"].append({"id": str(uuid.uuid4())[:8],
                                                  "type": "retry",
                                                  "error": "cancelled: the Job was killed",
                                                  "time": _now()})
                self.cluster._drop_cond(job, "ActionQueued")
            return self._ok({"status": "killed", "actionId": aid})
        if action_type == "interrupt":
            if worker.get("status") != "running":
                return self._err("job is not running", 409, error="ActionFailed")
            # The interrupt terminates the engine process group; the run ends as
            # an incomplete exit (not done). job_sync maps worker status
            # "incomplete" to Completed + Succeeded=False/Incomplete -- NOT the
            # Stopped/UserStopped path that a user /stop takes.
            worker["status"] = "incomplete"
            job["status"]["phase"] = "Completed"
            job["status"]["completionTime"] = _now()
            self.cluster._set_cond(job, "Succeeded", "False", "Incomplete", "Job interrupted")
            aid = self.cluster.record_action(job, "interrupt")
            return self._ok({"status": "interrupted", "actionId": aid})
        if action_type == "pause":
            if worker.get("status") != "running":
                return self._err("job is not running", 409, error="ActionFailed")
            worker["status"] = "paused"
            aid = self.cluster.record_action(job, "pause")
            return self._ok({"status": "paused", "actionId": aid})
        if action_type == "resume":
            if worker.get("status") not in ("running", "paused"):
                return self._err("job is not running", 409, error="ActionFailed")
            worker["status"] = "running"
            aid = self.cluster.record_action(job, "resume")
            return self._ok({"status": "resumed", "actionId": aid})
        if action_type == "message":
            text = body.get("text", "")
            if not text:
                return self._err("text required", 400)
            # The sent message lands in the engine (visible in /session
            # messages); the Job CR has no worker.message field, so the fake
            # keeps it in the per-job meta.
            m.setdefault("message", []).append(text)
            aid = self.cluster.record_action(job, "message")
            return self._ok({"status": "sent", "actionId": aid})
        if action_type == "compact":
            if worker.get("status") == "running":
                why = "job is still running; wait for it to finish before compacting"
                self.cluster.record_action(job, "compact", err=why)
                return self._err(why, 409, error="ActionFailed")
            m["compacted"] = True
            aid = self.cluster.record_action(job, "compact")
            return self._ok({"status": "compacted", "actionId": aid})
        if action_type == "fork":
            try:
                self.cluster.fork_job(job, self.namespace)
            except ClusterError as e:
                return self._err(str(e), 409, error="ActionFailed")
            aid = self.cluster.record_action(job, "fork")
            return self._ok({"status": "fork requested", "actionId": aid})
        if action_type == "revert":
            commit = body.get("commit", "")
            if commit:
                # The revert-to-commit snapshot is the worktree state captured
                # at the commit (a commit does not advance the diff base, so
                # this is _commit_snapshot, not _base).
                snapshot = m.get("_commit_snapshot") or m.get("_base")
                if not snapshot:
                    return self._err("no such commit", 400)
                m["pre_revert"] = wt.all_files()
                wt.clear()
                for rel, content in snapshot.items():
                    wt.write(rel, content)
                worker["commit"] = commit
                aid = self.cluster.record_action(job, "revert")
                return self._ok({"status": "reverted", "actionId": aid})
            # revert with no commit is the UNREVERT: restore the work a revert
            # discarded. A run that was never reverted has no preserved work,
            # which the worker answers as a graceful no-op (200), not a conflict
            # (emulate.rs emulated_revert) -- the worktree stays untouched.
            aid = self.cluster.record_action(job, "revert")
            return self._ok({"status": "reverted", "actionId": aid})
        if action_type == "unrevert":
            pre_revert = m.get("pre_revert")
            if not pre_revert:
                return self._err("nothing to unrevert", 409, error="ActionFailed")
            wt.clear()
            for rel, content in pre_revert.items():
                wt.write(rel, content)
            m.pop("pre_revert", None)
            aid = self.cluster.record_action(job, "unrevert")
            return self._ok({"status": "unreverted", "actionId": aid})
        if action_type == "clean":
            # The worker deletes the job's workspace; the Job and its
            # records stay (commands/clean.rs). The fake keeps the worktree
            # and records the action like every other executed action.
            aid = self.cluster.record_action(job, "clean")
            return self._ok({"status": "cleaned", "actionId": aid})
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

    def _r_post_clean(self, job, name, body, params):
        return self._do_action(job, name, "clean", body if isinstance(body, dict) else {})

    def _r_post_fork(self, job, name, body, params):
        return self._do_action(job, name, "fork", body if isinstance(body, dict) else {})

    def _r_post_revert(self, job, name, body, params):
        return self._do_action(job, name, "revert", body if isinstance(body, dict) else {})

    def _r_post_unrevert(self, job, name, body, params):
        return self._do_action(job, name, "unrevert", body if isinstance(body, dict) else {})
