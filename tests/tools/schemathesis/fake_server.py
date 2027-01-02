#!/usr/bin/env python3
# Copyright Contributors to the kubeadp project
"""Small in-memory HTTP server matching the kubeadp API trial slice.

Supports toggling three real defects from the repository's Git history:
  - ignore_unknown_fields (pre-436cdd86): POST/PATCH silently ignore unknown
    JSON fields and return 201/200 instead of 400.
  - missing_auth_on_jobs_list (pre-c62547f5): unauthenticated GET on the jobs
    collection returns 200 HTML instead of 401.
  - omit_session_project (pre-f74af580): AgentSessionResponse omits `project`.
"""

from __future__ import annotations

import json
import re
import threading
import uuid
from datetime import datetime, timezone
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from typing import Any
from urllib.parse import parse_qs, urlparse

VALID_TOKEN = "trial-valid-token"
DNS_LABEL_RE = re.compile(r"^[a-z0-9]([-a-z0-9]*[a-z0-9])?$")

JOB_CREATE_FIELDS = {
    "name", "displayName", "description", "agentRef", "project", "model",
    "repository", "gitRef", "effort", "sandbox", "addDirs", "plan", "proxy",
    "fromWorktree", "contexts", "access", "credentials", "grants", "skills",
    "mcpServers", "instructions",
}
SESSION_CREATE_FIELDS = {
    "name", "displayName", "agentName", "project", "model", "repository",
    "baseBranch", "sandbox", "access", "repoURL", "repoRef",
    "instructionsName", "instructionsKey", "spec",
}
CRONJOB_CREATE_FIELDS = {
    "name", "displayName", "description", "agentRef", "project", "model",
    "schedule", "timeZone", "concurrencyPolicy", "suspend", "skipOnFailure",
    "startingDeadlineSeconds", "maxRetainedJobs", "timeout", "repository",
    "gitRef", "effort", "sandbox", "contexts", "access", "grants", "skills",
    "credentials", "mcpServers", "instructions", "jobTemplateAnnotations",
}
SESSION_PATCH_FIELDS = {
    "displayName", "suspended", "sandbox", "baseBranch", "model",
    "readinessPollSecs", "hangTimeoutSecs", "killGraceSecs",
}
CRONJOB_PATCH_FIELDS = {
    "schedule", "timeZone", "concurrencyPolicy", "suspend", "skipOnFailure",
    "startingDeadlineSeconds", "maxRetainedJobs",
}


def _now_iso() -> str:
    return datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


def _valid_name(name: str) -> bool:
    return bool(name) and len(name) <= 63 and bool(DNS_LABEL_RE.match(name))


class TrialState:
    def __init__(self, namespace: str, defect: str | None = None, token: str = VALID_TOKEN) -> None:
        self.namespace = namespace
        self.defect = defect
        self.token = token
        self.lock = threading.Lock()
        self.jobs: dict[str, dict[str, Any]] = {}
        self.sessions: dict[str, dict[str, Any]] = {}
        self.cronjobs: dict[str, dict[str, Any]] = {}
        self.agents: list[dict[str, Any]] = [
            {
                "name": "trial-agent",
                "namespace": namespace,
                "credentialsCount": 0,
                "pluginsCount": 0,
                "createdAt": _now_iso(),
                "resourceVersion": "1",
                "generation": 1,
            }
        ]
        self.projects: list[dict[str, Any]] = [
            {
                "name": "trial-project",
                "namespace": namespace,
                "generation": 1,
                "repos": [],
                "agents": ["trial-agent"],
                "valid": True,
            }
        ]


def _make_handler(state: TrialState) -> type[BaseHTTPRequestHandler]:
    ns_prefix = f"/api/v1/namespaces/{state.namespace}"

    class Handler(BaseHTTPRequestHandler):
        def log_message(self, fmt: str, *args: Any) -> None:  # noqa: A002
            return

        def _send_json(self, code: int, payload: Any) -> None:
            raw = json.dumps(payload).encode("utf-8")
            self.send_response(code)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(raw)))
            self.end_headers()
            self.wfile.write(raw)

        def _send_error(self, code: int, err: str, msg: str = "", err_code: Any = None) -> None:
            self._send_json(
                code,
                {"error": err, "message": msg, "code": code if err_code is None else err_code},
            )

        def _send_no_content(self) -> None:
            self.send_response(204)
            self.send_header("Content-Length", "0")
            self.end_headers()

        def _check_auth(self, path: str) -> bool:
            if state.defect == "missing_auth_on_jobs_list" and path == f"{ns_prefix}/jobs/" and self.command == "GET":
                auth = self.headers.get("Authorization", "")
                if auth != f"Bearer {state.token}":
                    raw = b"<html><body>console</body></html>"
                    self.send_response(200)
                    self.send_header("Content-Type", "text/html")
                    self.send_header("Content-Length", str(len(raw)))
                    self.end_headers()
                    self.wfile.write(raw)
                    return False
            auth = self.headers.get("Authorization", "")
            if auth != f"Bearer {state.token}":
                self._send_error(401, "Unauthorized", "missing or invalid bearer token")
                return False
            return True

        def _read_json(self) -> tuple[dict[str, Any] | None, str | None]:
            try:
                length = int(self.headers.get("Content-Length", "0"))
            except ValueError:
                return None, "invalid Content-Length"
            raw = self.rfile.read(length) if length > 0 else b""
            if not raw:
                return None, "empty body"
            try:
                body = json.loads(raw.decode("utf-8"))
            except Exception as exc:
                return None, f"invalid JSON: {exc}"
            if not isinstance(body, dict):
                return None, "request body must be a JSON object"
            return body, None

        def _reject_unknown(self, obj: dict[str, Any], allowed: set[str]) -> bool:
            if state.defect == "ignore_unknown_fields":
                return False
            extra = set(obj.keys()) - allowed
            if extra:
                self._send_error(400, "Invalid request body", f"unknown field(s): {sorted(extra)}")
                return True
            return False

        def _paginate(self, items: list[dict[str, Any]], query: dict[str, list[str]]) -> tuple[list[dict[str, Any]], int, dict[str, Any]] | None:
            try:
                limit = int(query.get("limit", ["100"])[0])
                offset = int(query.get("offset", ["0"])[0])
            except ValueError:
                self._send_error(400, "Invalid filter parameters", "limit and offset must be integers")
                return None
            if limit < 1 or limit > 1000 or offset < 0:
                self._send_error(400, "Invalid filter parameters", "limit/offset out of range")
                return None
            sort_order = query.get("sortOrder", ["desc"])[0]
            if sort_order not in ("asc", "desc"):
                self._send_error(400, "Invalid filter parameters", "sortOrder must be asc or desc")
                return None
            name_filter = query.get("name", [""])[0]
            if name_filter:
                items = [i for i in items if name_filter in i.get("name", "")]
            total = len(items)
            page = items[offset : offset + limit]
            return page, total, {
                "limit": limit,
                "offset": offset,
                "totalCount": total,
                "hasMore": offset + limit < total,
            }

        def do_GET(self) -> None:  # noqa: N802
            parsed = urlparse(self.path)
            path = parsed.path
            query = parse_qs(parsed.query)
            if not self._check_auth(path):
                return
            if not path.startswith(ns_prefix + "/"):
                self._send_error(404, "Not found", "route outside trial namespace")
                return

            if path == f"{ns_prefix}/agents/":
                with state.lock:
                    res = self._paginate(list(state.agents), query)
                if res:
                    page, total, pg = res
                    self._send_json(200, {"agents": page, "total": total, "pagination": pg})
                return

            if path == f"{ns_prefix}/projects":
                with state.lock:
                    self._send_json(200, {"projects": list(state.projects)})
                return

            if path == f"{ns_prefix}/jobs/":
                with state.lock:
                    res = self._paginate(list(state.jobs.values()), query)
                if res:
                    page, total, pg = res
                    self._send_json(200, {"jobs": page, "total": total, "pagination": pg})
                return

            if path.startswith(f"{ns_prefix}/jobs/"):
                name = path[len(f"{ns_prefix}/jobs/"):]
                with state.lock:
                    obj = state.jobs.get(name)
                if not obj:
                    self._send_error(404, "Job not found", f"job {name!r} not found")
                    return
                self._send_json(200, obj)
                return

            if path == f"{ns_prefix}/agentsessions/":
                with state.lock:
                    res = self._paginate(list(state.sessions.values()), query)
                if res:
                    page, total, pg = res
                    self._send_json(200, {"sessions": page, "total": total, "pagination": pg})
                return

            if path.startswith(f"{ns_prefix}/agentsessions/"):
                name = path[len(f"{ns_prefix}/agentsessions/"):]
                with state.lock:
                    obj = state.sessions.get(name)
                if not obj:
                    self._send_error(404, "AgentSession not found", f"session {name!r} not found")
                    return
                self._send_json(200, obj)
                return

            if path == f"{ns_prefix}/cronjobs/":
                with state.lock:
                    res = self._paginate(list(state.cronjobs.values()), query)
                if res:
                    page, total, pg = res
                    self._send_json(200, {"cronJobs": page, "total": total, "pagination": pg})
                return

            if path.startswith(f"{ns_prefix}/cronjobs/"):
                name = path[len(f"{ns_prefix}/cronjobs/"):]
                with state.lock:
                    obj = state.cronjobs.get(name)
                if not obj:
                    self._send_error(404, "CronJob not found", f"cronjob {name!r} not found")
                    return
                self._send_json(200, obj)
                return

            self._send_error(404, "Not found", path)

        def do_POST(self) -> None:  # noqa: N802
            path = urlparse(self.path).path
            if not self._check_auth(path):
                return
            body, err = self._read_json()
            if err or body is None:
                self._send_error(400, "Invalid request body", err or "invalid body")
                return

            if path == f"{ns_prefix}/jobs/":
                if self._reject_unknown(body, JOB_CREATE_FIELDS):
                    return
                desc = body.get("description")
                if not isinstance(desc, str) or not desc:
                    self._send_error(400, "Description is required")
                    return
                agent_ref = body.get("agentRef")
                if not isinstance(agent_ref, dict) or not isinstance(agent_ref.get("name"), str) or not agent_ref["name"]:
                    self._send_error(400, "Invalid request", "agentRef is required")
                    return
                project = body.get("project")
                if not isinstance(project, str) or not project:
                    self._send_error(400, "InvalidProject", "project is required", err_code="project_required")
                    return
                model = body.get("model")
                if not isinstance(model, str) or not model:
                    self._send_error(400, "Model is required", "a job or session names its model", err_code="model_required")
                    return
                name = body.get("name") or f"job-{uuid.uuid4().hex[:8]}"
                if not _valid_name(name):
                    self._send_error(400, "Invalid name", "name must be a DNS label")
                    return
                with state.lock:
                    if name in state.jobs:
                        self._send_error(409, "Job already exists", name)
                        return
                    obj = {
                        "name": name,
                        "namespace": state.namespace,
                        "phase": "Pending",
                        "description": desc,
                        "displayName": body.get("displayName", ""),
                        "agentRef": {"name": agent_ref["name"]},
                        "project": project,
                        "model": model,
                        "createdAt": _now_iso(),
                        "resourceVersion": "1",
                        "generation": 1,
                    }
                    state.jobs[name] = obj
                self._send_json(201, obj)
                return

            if path == f"{ns_prefix}/agentsessions/":
                if self._reject_unknown(body, SESSION_CREATE_FIELDS):
                    return
                agent_name = body.get("agentName")
                if not isinstance(agent_name, str) or not agent_name:
                    self._send_error(400, "Missing agentName", "agentName is required")
                    return
                name = body.get("name") or ""
                display = body.get("displayName") or ""
                if not name and not display:
                    self._send_error(400, "Name or displayName is required")
                    return
                project = body.get("project")
                if not isinstance(project, str) or not project:
                    self._send_error(400, "InvalidProject", "project is required", err_code="project_required")
                    return
                model = body.get("model")
                if not isinstance(model, str) or not model:
                    self._send_error(400, "Model is required", "a job or session names its model", err_code="model_required")
                    return
                if not name:
                    name = f"sess-{uuid.uuid4().hex[:8]}"
                if not _valid_name(name):
                    self._send_error(400, "Invalid name", "name must be a DNS label")
                    return
                with state.lock:
                    if name in state.sessions:
                        self._send_error(409, "Session already exists", name)
                        return
                    obj = {
                        "name": name,
                        "displayName": display or name,
                        "namespace": state.namespace,
                        "agentName": agent_name,
                        "phase": "Pending",
                        "paused": False,
                        "controlled": True,
                        "createdAt": _now_iso(),
                        "resourceVersion": "1",
                        "generation": 1,
                    }
                    if state.defect != "omit_session_project":
                        obj["project"] = project
                    state.sessions[name] = obj
                self._send_json(201, obj)
                return

            if path == f"{ns_prefix}/cronjobs/":
                if self._reject_unknown(body, CRONJOB_CREATE_FIELDS):
                    return
                sched = body.get("schedule")
                if not isinstance(sched, str) or len(sched.split()) != 5:
                    self._send_error(400, "Invalid cron schedule", "expected 5-field cron expression")
                    return
                cp = body.get("concurrencyPolicy", "Forbid")
                if cp not in ("Allow", "Forbid", "Replace"):
                    self._send_error(400, "Invalid concurrencyPolicy", "must be Allow, Forbid, or Replace")
                    return
                agent_ref = body.get("agentRef")
                if not isinstance(agent_ref, dict) or not isinstance(agent_ref.get("name"), str) or not agent_ref["name"]:
                    self._send_error(400, "Invalid request", "agentRef is required")
                    return
                project = body.get("project")
                if not isinstance(project, str) or not project:
                    self._send_error(400, "InvalidProject", "project is required", err_code="project_required")
                    return
                model = body.get("model")
                if not isinstance(model, str) or not model:
                    self._send_error(400, "Model is required", "a job or session names its model", err_code="model_required")
                    return
                name = body.get("name") or f"cronjob-{uuid.uuid4().hex[:8]}"
                if not _valid_name(name):
                    self._send_error(400, "Invalid name", "name must be a DNS label")
                    return
                with state.lock:
                    if name in state.cronjobs:
                        self._send_error(409, "CronJob already exists", name)
                        return
                    obj = {
                        "name": name,
                        "namespace": state.namespace,
                        "schedule": sched,
                        "concurrencyPolicy": cp,
                        "suspend": bool(body.get("suspend", False)),
                        "active": 0,
                        "totalExecutions": 0,
                        "jobTemplate": {
                            "description": body.get("description", ""),
                            "agentRef": {"name": agent_ref["name"]},
                            "project": project,
                        },
                        "createdAt": _now_iso(),
                        "resourceVersion": "1",
                        "generation": 1,
                    }
                    state.cronjobs[name] = obj
                self._send_json(201, obj)
                return

            self._send_error(404, "Not found", path)

        def do_PATCH(self) -> None:  # noqa: N802
            path = urlparse(self.path).path
            if not self._check_auth(path):
                return
            body, err = self._read_json()
            if err or body is None:
                self._send_error(400, "Invalid request body", err or "invalid body")
                return
            if self._reject_unknown(body, {"generation", "spec"}):
                return
            spec = body.get("spec")
            if not isinstance(spec, dict):
                self._send_error(400, "Invalid change", "spec must be an object")
                return

            if path.startswith(f"{ns_prefix}/jobs/"):
                name = path[len(f"{ns_prefix}/jobs/"):]
                if set(spec.keys()) != {"displayName"} or not isinstance(spec.get("displayName"), str) or not spec["displayName"]:
                    self._send_error(400, "Invalid change", "only spec.displayName can be changed on a job")
                    return
                with state.lock:
                    obj = state.jobs.get(name)
                    if not obj:
                        self._send_error(404, "Job not found", name)
                        return
                    gen = body.get("generation")
                    if gen and gen != obj["generation"]:
                        self._send_error(409, "Conflict", "generation mismatch")
                        return
                    obj["displayName"] = spec["displayName"]
                    obj["generation"] += 1
                    self._send_json(200, obj)
                return

            if path.startswith(f"{ns_prefix}/agentsessions/"):
                name = path[len(f"{ns_prefix}/agentsessions/"):]
                if self._reject_unknown(spec, SESSION_PATCH_FIELDS):
                    return
                with state.lock:
                    obj = state.sessions.get(name)
                    if not obj:
                        self._send_error(404, "AgentSession not found", name)
                        return
                    gen = body.get("generation")
                    if gen and gen != obj["generation"]:
                        self._send_error(409, "Conflict", "generation mismatch")
                        return
                    if "displayName" in spec and isinstance(spec["displayName"], str):
                        obj["displayName"] = spec["displayName"]
                    obj["generation"] += 1
                    self._send_json(200, obj)
                return

            if path.startswith(f"{ns_prefix}/cronjobs/"):
                name = path[len(f"{ns_prefix}/cronjobs/"):]
                if self._reject_unknown(spec, CRONJOB_PATCH_FIELDS):
                    return
                with state.lock:
                    obj = state.cronjobs.get(name)
                    if not obj:
                        self._send_error(404, "CronJob not found", name)
                        return
                    gen = body.get("generation")
                    if gen and gen != obj["generation"]:
                        self._send_error(409, "Conflict", "generation mismatch")
                        return
                    if "suspend" in spec and isinstance(spec["suspend"], bool):
                        obj["suspend"] = spec["suspend"]
                    if "schedule" in spec and isinstance(spec["schedule"], str):
                        obj["schedule"] = spec["schedule"]
                    obj["generation"] += 1
                    self._send_json(200, obj)
                return

            self._send_error(404, "Not found", path)

        def do_DELETE(self) -> None:  # noqa: N802
            path = urlparse(self.path).path
            if not self._check_auth(path):
                return
            for kind, store in (
                ("jobs", state.jobs),
                ("agentsessions", state.sessions),
                ("cronjobs", state.cronjobs),
            ):
                prefix = f"{ns_prefix}/{kind}/"
                if path.startswith(prefix):
                    name = path[len(prefix):]
                    with state.lock:
                        if name not in store:
                            self._send_error(404, f"{kind} not found", name)
                            return
                        del store[name]
                    self._send_no_content()
                    return
            self._send_error(404, "Not found", path)

    return Handler


def start_fake_server(
    namespace: str = "kubeadp-trial-demo",
    defect: str | None = None,
    token: str = VALID_TOKEN,
) -> tuple[ThreadingHTTPServer, threading.Thread, str, TrialState]:
    state = TrialState(namespace=namespace, defect=defect, token=token)
    server = ThreadingHTTPServer(("127.0.0.1", 0), _make_handler(state))
    host, port = server.server_address
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    return server, thread, f"http://{host}:{port}", state
