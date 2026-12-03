"""In-memory fake product for offline development (--fake).

It is NOT a fake answer key: it launches the real mock engine binaries with
the exact argv/env the worker uses, in a real temp worktree, captures their
stdout as the job log, and serves the J1 REST routes from that state. Cases
therefore exercise the same assertion code paths as real mode without a
cluster. The stub (stub.py) is the opposite: it answers everything empty.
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

from rest import RESTMixin
from truth import ClusterError, PodFS

MOCKS_DIR = os.path.join(os.path.dirname(os.path.dirname(os.path.abspath(__file__))), "mocks")
QUOTA_MARKERS = ["insufficient_quota", "quota exceeded", "rate limit", "429"]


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
    if any(m in last for m in QUOTA_MARKERS):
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
    def __init__(self, root: str) -> None:
        self.root = root
        self.objects: Dict[Tuple[str, str, str], Dict[str, Any]] = {}  # (kind, ns, name)
        self.worktrees: Dict[str, FakeWorktree] = {}

    def get(self, kind: str, name: str, namespace: str) -> Optional[Dict[str, Any]]:
        return self.objects.get((kind, namespace, name))

    def list(self, kind: str, namespace: str) -> List[Dict[str, Any]]:
        return [o for (k, ns, _n), o in self.objects.items() if k == kind and ns == namespace]

    def apply(self, obj: Dict[str, Any]) -> Dict[str, Any]:
        kind = obj["kind"].lower()
        meta = obj["metadata"]
        key = (kind, meta.get("namespace", "default"), meta["name"])
        self.objects[key] = obj
        return {"stdout": "%s/%s created" % (kind, meta["name"])}

    def put(self, obj: Dict[str, Any]) -> Dict[str, Any]:
        return self.apply(obj)

    def create_job(self, name: str, namespace: str, spec: Dict[str, Any],
                   scenario: str, engine: str, prompt: str) -> Dict[str, Any]:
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
        self.apply(obj)
        self._run_job(obj, scenario, engine, prompt)
        return obj

    def _run_job(self, job: Dict[str, Any], scenario: str, engine: str, prompt: str) -> None:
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
        worker["status"] = status
        worker["engine"] = engine
        worker["model"] = model_for(scenario)
        worker["conversationId"] = extract_conversation_id(engine, log)
        worker["log"] = log
        worker["result"] = resp
        worker["response"] = resp
        if usage:
            worker["usage"] = normalize_usage(engine, usage)
        if status in ("failed", "quota-exhausted"):
            worker["error"] = _first_error_text(log)
        job["status"]["phase"] = "Completed" if status == "done" else "Failed"
        job["status"]["completionTime"] = time.strftime("%Y-%m-%dT%H:%M:%SZ")
        key = ("job", job["metadata"]["namespace"], name)
        self.objects[key] = job

    def record_action(self, job: Dict[str, Any], action_type: str, err: str = "") -> str:
        action = {"id": str(uuid.uuid4())[:8], "type": action_type, "error": err}
        job["status"].setdefault("actions", []).append(action)
        return action["id"]

    def pod_for_job(self, pod_name: str, namespace: str) -> Optional[str]:
        return pod_name


class FakeREST(RESTMixin):
    """Implements the J1 controller routes against a FakeCluster."""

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

    def _err(self, msg: str, status: int) -> Tuple[int, Dict[str, str], bytes]:
        return self._ok({"Error": msg, "Message": msg, "Code": status}, status)

    # -- routes ------------------------------------------------------------
    def request(self, method: str, path: str, body: Optional[Any] = None,
                params: Optional[Dict[str, str]] = None) -> Tuple[int, Dict[str, str], bytes]:
        params = params or {}
        m = re.match(r"^/api/v1/namespaces/[^/]+/jobs/([^/]+)$", path)
        if m and method == "GET":
            job = self._job(m.group(1))
            if job is None:
                return self._err("job not found", 404)
            return self._ok(job)
        m = re.match(r"^/api/v1/namespaces/[^/]+/jobs/([^/]+)/(\w+)$", path)
        if not m:
            return self._err("unknown route %s %s" % (method, path), 404)
        name, sub = m.group(1), m.group(2)
        job = self._job(name)
        if job is None:
            return self._err("job not found", 404)
        handler = getattr(self, "_r_%s_%s" % (method.lower(), sub), None)
        if handler is None:
            return self._err("unsupported fake route %s /jobs/%s/%s" % (method, name, sub), 501)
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

    # -- GET subresources ----------------------------------------------------
    def _r_get_log(self, job, name, body, params):
        wt = self.cluster.worktrees[name]
        joblog = (job["status"].get("worker") or {}).get("log", "")
        return self._ok({"log": joblog, "next_offset": 0})

    def _r_get_events(self, job, name, body, params):
        """Emit the worker's real SSE wire format (src/server/events.rs):
        `event: status`, then `event: log` carrying the log bytes, then
        `event: end` with the terminal status when the job is done."""
        worker = job["status"].get("worker") or {}
        log = worker.get("log", "")
        status = worker.get("status", "running")
        out = io.StringIO()
        out.write("event: status\ndata: ")
        out.write(json.dumps({"status": "running", "elapsed_seconds": 0}) + "\n\n")
        out.write("event: log\ndata: ")
        out.write(json.dumps({"offset": len(log.encode("utf-8")), "text": log}) + "\n\n")
        if status != "running":
            out.write("event: end\ndata: ")
            out.write(json.dumps({"status": status}) + "\n\n")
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
                entries.append({"name": rel_name, "type": "d",
                                "size": os.path.getsize(os.path.join(full, n))})
            for n in files:
                rel_name = rel + "/" + n if rel else n
                entries.append({"name": rel_name, "type": "f",
                                "size": os.path.getsize(os.path.join(full, n))})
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
        worker = job["status"].get("worker") or {}
        base: Dict[str, str] = worker.get("_base", {})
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
            files = []
            for rel in sorted(set(base) | set(current)):
                if base.get(rel) == current.get(rel):
                    continue
                size = len(current.get(rel, "").encode("utf-8"))
                st = "A" if rel not in base else ("D" if rel not in current else "M")
                files.append({"status": st, "size": size, "path": rel})
            data = {"job_id": name, "stat": " ".join("%s %d %s" % (f["status"], f["size"], f["path"]) for f in files),
                    "diff": diff_text, "files": files}
            return self._ok({"stdout_lines": diff_text.splitlines(), "stderr_lines": [], "exit_code": 0, "data": data})
        return self._text(diff_text)

    def _r_get_export(self, job, name, body, params):
        wt = self.cluster.worktrees[name]
        buf = io.BytesIO()
        with tarfile.open(fileobj=buf, mode="w") as tf:
            for rel in sorted(wt.all_files().keys()):
                tf.add(os.path.join(wt.root, rel), arcname=rel)
        gz = gzip.compress(buf.getvalue())
        return 200, {"Content-Type": "application/gzip",
                     "Content-Disposition": 'attachment; filename="%s.tar.gz"' % name}, gz

    def _r_get_result(self, job, name, body, params):
        worker = job["status"].get("worker") or {}
        data = {"job_id": name, "status": worker.get("status", ""), "live": False,
                "response": worker.get("response", ""), "error": worker.get("error", "")}
        if worker.get("usage"):
            data["usage"] = worker["usage"]
        return self._ok(data)

    # -- POST actions --------------------------------------------------------
    def _do_action(self, job, name, action_type: str, body: Dict[str, Any]) -> Tuple[int, Dict[str, str], bytes]:
        wt = self.cluster.worktrees[name]
        worker = job["status"].setdefault("worker", {})
        if action_type == "commit":
            if not body.get("message"):
                return self._err("message required", 400)
            snapshot = wt.all_files()
            sha = hashlib.sha256(json.dumps(snapshot, sort_keys=True).encode()).hexdigest()[:12]
            worker["_base"] = snapshot
            worker["commit"] = sha
            worker.setdefault("commits", []).append(sha)
            self.cluster.record_action(job, "commit")
            return self._ok({"status": "committed", "actionId": str(uuid.uuid4())[:8]})
        if action_type == "discard":
            files = body.get("files")
            if not files:
                return self._err("files required", 400)
            for rel in files:
                p = os.path.join(wt.root, rel)
                if os.path.isfile(p):
                    os.remove(p)
            self.cluster.record_action(job, "discard")
            return self._ok({"status": "discarded", "actionId": str(uuid.uuid4())[:8]})
        if action_type == "review":
            self.cluster.record_action(job, "review")
            return self._ok({"status": "reviewed", "actionId": str(uuid.uuid4())[:8]})
        if action_type == "retry":
            self.cluster.record_action(job, "retry")
            return self._ok({"status": "retried", "actionId": str(uuid.uuid4())[:8]})
        return self._err("unsupported fake action %s" % action_type, 501)

    def _r_post_commit(self, job, name, body, params):
        return self._do_action(job, name, "commit", body if isinstance(body, dict) else {})

    def _r_post_discard(self, job, name, body, params):
        return self._do_action(job, name, "discard", body if isinstance(body, dict) else {})

    def _r_post_review(self, job, name, body, params):
        return self._do_action(job, name, "review", body if isinstance(body, dict) else {})

    def _r_post_retry(self, job, name, body, params):
        return self._do_action(job, name, "retry", body if isinstance(body, dict) else {})
