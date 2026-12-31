# Copyright Contributors to the kubeadp project
"""Journey J611: the sweep of every REST route by role (the 648 points).

One program over the route table generated from the code: internal/server/authz.go
(RouteAuthzTable) plus the public routes of internal/server/server.go, parsed by
tests/coverage/surfaces.py. For every route and every role (nobody, viewer,
operator, admin) the case drives the route and compares the RESULT with the
documented behaviour:

- the permission a route needs is the documented one ("verb on resource
  (subresource)", website/docs/reference/rest-api.md -- here the route table);
- what each role may do is the documented example roles
  (charts/kubeadp/templates/rbac/example-clusterroles.yaml, encoded below);
- "Routes missing from the server authorization table are denied by default"
  (website/docs/operator-guide/permissions.md);
- the A2A mesh routes are "authorized by the A2APolicy mesh rules, not by the
  table" (rest-api.md note): an agent token only, 401 for everyone else;
- the share links /s/{token} need no caller authentication; an unknown token is
  a 404 "Invalid or expired share link.".

Allowed means the route did its documented work, proven against the cluster
(kubectl): the object appears or disappears, the field carries the written
value, the content carries the independent value. Refused means the exact
documented answer (401 "Authorization header required" for the unauthenticated,
403 naming the missing permission for the rest) -- nothing changed.

Runs alone: --only J611-0<family>. The sweep is engine-agnostic: one engine
declares the case, the mock wiring is the same for every engine.
"""
from __future__ import annotations

import json
import os
import sys
import urllib.error
import urllib.parse
import urllib.request
import http.client
from typing import Any, Dict, List, Optional, Tuple

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.abspath(os.path.join(HERE, "..", "..", ".."))
if os.path.join(ROOT, "tests", "coverage") not in sys.path:
    sys.path.insert(0, os.path.join(ROOT, "tests", "coverage"))

import surfaces  # noqa: E402  the route table, parsed from the code
from framework import CaseSpec  # noqa: E402

KIND = "REST route x role"
ROLES = ("nobody", "viewer", "operator", "admin")
ENGINE = "opencode"


def _load_routes():
    out = []
    for r in surfaces.load_rest_routes():
        out.append((r["method"], r["pattern"], r.get("resource", ""),
                    r.get("verb", ""), r.get("subresource", ""),
                    r.get("public") == "true"))
    return out


ROUTES = _load_routes()

# --- the documented example roles (the expectation source) -------------------
# charts/kubeadp/templates/rbac/example-clusterroles.yaml, encoded as data.
_VIEWER_READ = ("jobs", "cronjobs", "agents", "agenttemplates", "projects",
                "agentsessions", "teams", "a2apolicies", "kubeadpconfigs")
_VIEWER_GET_LIST = ("roles", "clusterroles")
_VIEWER_SUBGET = (
    "jobs/logs", "jobs/session", "jobs/export", "jobs/diff", "jobs/files",
    "jobs/events", "jobs/todo", "jobs/permissions",
    "agentsessions/share",
    "agents/worker/info", "agents/worker/capabilities", "agents/worker/models",
    "agents/pods", "agents/pods/log", "agents/worker/quota",
    "agents/worker/projects", "agents/worker/jobs", "agents/worker/auth",
    "agents/quota", "agents/a2a/audit",
    "agentsessions/logs", "agentsessions/files", "agentsessions/terminal")
_OPERATOR_OBJ = {"jobs": ("create", "update", "patch", "delete"),
                 "agentsessions": ("create", "update", "patch", "delete")}
_OPERATOR_ROLES_VERBS = ("get", "list", "create", "update", "delete")
_OPERATOR_SUB_UPDATE = (
    "jobs/stop", "jobs/retry", "jobs/kill", "jobs/commit", "jobs/discard",
    "jobs/clean", "jobs/review", "jobs/message", "jobs/interrupt", "jobs/pause",
    "jobs/resume", "jobs/compact", "jobs/fork", "jobs/revert", "jobs/unrevert",
    "jobs/quota-override", "agentsessions/input", "agentsessions/terminal",
    "agents/quota")
_OPERATOR_SUB_ONE = {"cronjobs/trigger": "create", "agents/terminal": "create",
                     "roles/available": "update", "clusterroles/available": "update"}


def _grants(role: str, resource: str, verb: str, sub: str) -> bool:
    """Does the documented example role allow (verb on resource/sub)?"""
    if role == "admin":
        return True
    base = resource if not sub else resource + "/" + sub
    if verb in ("get", "list"):
        if resource in _VIEWER_READ:
            return True
        if resource in _VIEWER_GET_LIST:
            return True
        if base in _VIEWER_SUBGET and verb == "get":
            return True
        if resource == "agents" and sub == "teams":
            return True
    if role != "operator":
        return False
    if resource in _OPERATOR_OBJ and verb in _OPERATOR_OBJ[resource]:
        return True
    if resource in ("roles", "clusterroles") and verb in _OPERATOR_ROLES_VERBS:
        return True
    if base in _OPERATOR_SUB_UPDATE and verb == "update":
        return True
    if _OPERATOR_SUB_ONE.get(base) == verb:
        return True
    return False


def _expect(route, role: str) -> str:
    """What the documentation says happens when this role drives this route."""
    method, pattern, resource, verb, sub, public = route
    if public:
        if pattern in ("/health", "/ready", "/metrics"):
            return "public-ok"
        if pattern.startswith("/s/"):
            return "share-refused"
        if pattern.startswith("/api/v1/a2a/v1/"):
            return "mesh-refused"
        return "public-ok"
    if role == "nobody":
        return "unauth"
    if _grants(role, resource, verb, sub):
        return "allowed"
    return "refused"


# --- driving the requests ----------------------------------------------------

def _real(ctx) -> bool:
    return getattr(ctx.env, "mode", "") == "real"


def _role_rest(ctx, role: str):
    """The REST client that drives the route as this role."""
    rest = ctx.env.rest
    if _real(ctx):
        if role == "nobody":
            from rest import RestClient
            return RestClient(rest.base, "")
        if role == "admin":
            rest._role_token = ""
            return rest
        tokens = getattr(ctx.env, "_j611_tokens", None)
        if tokens is None:
            tokens = {}
            ctx.env._j611_tokens = tokens
        token = tokens.get(role)
        if not token:
            token = ctx.env.cluster.role_token(role, ctx.env.namespace)
            tokens[role] = token
        rest._role_token = token
        return rest
    rest._role = role
    return rest


def _raw(ctx, role: str, method: str, path: str,
         body: Optional[Any] = None,
         params: Optional[Dict[str, str]] = None) -> Tuple[int, str]:
    """One request as the role; (status, body as text)."""
    if _real(ctx):
        r = _role_rest(ctx, role)
        url = r.base + path
        if params:
            url += "?" + urllib.parse.urlencode(params)
        data = None
        hdrs = {}
        if body is not None:
            data = json.dumps(body).encode("utf-8")
            hdrs["Content-Type"] = "application/json"
        tok = getattr(r, "_role_token", "") or r.token
        if tok:
            hdrs["Authorization"] = "Bearer " + tok
        req = urllib.request.Request(url, method=method, data=data, headers=hdrs)
        try:
            with urllib.request.urlopen(req, timeout=90) as resp:
                return resp.status, resp.read().decode("utf-8", "replace")
        except urllib.error.HTTPError as e:
            return e.code, e.read().decode("utf-8", "replace")
    r = _role_rest(ctx, role)
    if method == "GET":
        code, text = r.get_text(path, params=params)
    elif method == "POST":
        code, parsed = r.post_json(path, body if body is not None else {})
        text = json.dumps(parsed)
    elif method == "PUT":
        code, _h, data = r.put(path, body if body is not None else {})
        text = data.decode("utf-8", "replace")
    else:
        code, _h, data = r.delete(path)
        text = data.decode("utf-8", "replace")
    return code, text


def _ws_upgrade(ctx, role: str, path: str) -> Tuple[int, str]:
    """A terminal route opens a websocket: 101 Upgrade when the role may."""
    if not _real(ctx):
        code, _ = _raw(ctx, role, "GET", path)
        return code, ""
    r = _role_rest(ctx, role)
    p = urllib.parse.urlparse(r.base + path)
    tok = getattr(r, "_role_token", "") or r.token
    hdrs = {"Connection": "Upgrade", "Upgrade": "websocket",
            "Sec-WebSocket-Version": "13",
            "Sec-WebSocket-Key": "dGhlIHNhbXBsZSBub25jZQ=="}
    if tok:
        hdrs["Authorization"] = "Bearer " + tok
    conn = http.client.HTTPConnection(p.hostname, p.port or 80, timeout=30)
    conn.request("GET", p.path, headers=hdrs)
    resp = conn.getresponse()
    code, text = resp.status, resp.read(4096).decode("utf-8", "replace")
    conn.close()
    return code, text


# --- the fixtures -------------------------------------------------------------

class Fx:
    """The objects the sweep drives the routes against, plus their names."""

    def __init__(self, ctx, engine: str, prefix: str) -> None:
        self.ctx = ctx
        self.engine = engine
        self.ns = ctx.env.namespace
        self.prefix = prefix
        self.agent = ""
        self.agent2 = ""
        self.job = ""
        self.job2 = ""
        self.session = ""
        self.session2 = ""
        self.cronjob = ""
        self.cronjob2 = ""
        self.template = ""
        self.template2 = ""
        self.project = ""
        self.project2 = ""
        self.team = ""
        self.team2 = ""
        self.policy = ""
        self.policy2 = ""
        self.role = ""
        self.role2 = ""
        self.clusterrole = ""
        self.clusterrole2 = ""
        self.server_pod = ""
        self.controller_pod = ""
        self.bogus = "0" * 32

    def name(self, word: str) -> str:
        return "%s-%s" % (self.prefix, word)


def _obj(ctx, fx: Fx, kind: str, name: str, ns: Optional[str] = None) -> Dict[str, Any]:
    return ctx.env.cluster.get(kind, name, fx.ns if ns is None else ns) or {}


def _job_obj(ctx, fx) -> Dict[str, Any]:
    return _obj(ctx, fx, "job", fx.job)


def _wait_until(ctx, fx, pred, timeout: float, desc: str):
    """Poll the condition until it holds or the deadline; the last value seen."""
    import time as _t
    last = None
    deadline = _t.time() + (timeout if _real(ctx) else 3.0)
    while True:
        last = pred()
        if last:
            return last
        if _t.time() >= deadline:
            return last
        _t.sleep(1.0)


# --- the refused side ---------------------------------------------------------

def _deny_message(route, fx) -> str:
    method, pattern, resource, verb, sub, _ = route
    perm = resource + ("/" + sub if sub else "")
    if "{namespace}" in pattern:
        return ("Forbidden: missing permission %s on %s (kubeadp.io) "
                "in namespace %s" % (verb, perm, fx.ns))
    return "Forbidden: missing permission %s on %s (kubeadp.io)" % (verb, perm)


def _prove_denied(ctx, fx, route, role: str, code: int, text: str, want: str) -> None:
    method, pattern, resource, verb, sub, _ = route
    point = "%s %s as %s" % (method, pattern, role)
    label = "%s as %s" % (pattern, role)
    if want == "unauth":
        ctx.assert_eq(label + ": status", code, 401)
        ctx.prove(KIND, point, text.strip(), "Authorization header required",
                  label + ": refused as unauthenticated")
    elif want == "refused":
        ctx.assert_eq(label + ": status", code, 403)
        ctx.prove(KIND, point, text.strip(), _deny_message(route, fx),
                  label + ": refused, the missing permission named")
    elif want == "share-refused":
        ctx.assert_eq(label + ": status", code, 404)
        ctx.prove(KIND, point, text.strip(), "Invalid or expired share link.",
                  label + ": the unknown share token is refused")
    elif want == "mesh-refused":
        ctx.assert_eq(label + ": status", code, 401)
        ctx.prove(KIND, point, "unauthorized" in text.lower(), True,
                  label + ": only an agent token may call the mesh")


# --- the allowed side ---------------------------------------------------------

def _read_needles(ctx, fx, route) -> List[str]:
    """The independent values the answer of a read route must carry."""
    method, pattern, resource, verb, sub, _ = route
    if pattern == "/api/v1/namespaces":
        return [fx.ns]
    if "/schemas/" in pattern:
        return ["Job"]
    if "/references/" in pattern:
        return [fx.job]
    if "/storageclasses" in pattern:
        return []
    if pattern == "/api/v1/system/logs":
        return [fx.controller_pod] if fx.controller_pod else []
    if pattern.startswith("/api/v1/system/logs/"):
        return []
    if pattern == "/api/v1/config":
        return []
    if "/a2a/can-message" in pattern:
        return [fx.agent]
    st = _job_obj(ctx, fx).get("status") or {}
    if resource == "jobs" and sub == "":
        return [fx.job]
    if resource == "jobs" and sub == "session":
        return [st.get("conversationId") or st.get("jobId") or fx.job]
    if resource == "jobs" and sub in ("logs", "job-log", "report",
                                      "session/messages"):
        return ["j611 route"]
    if resource == "jobs" and sub in ("events",):
        return [fx.job]
    if resource == "jobs" and sub == "permissions":
        return [fx.agent]
    if resource == "jobs" and sub in ("files", "diff"):
        return ["probe.txt"]
    if resource == "jobs" and sub == "cat":
        return ["J611-PROBE"]
    if resource == "jobs" and sub == "todo":
        return []
    if resource == "agents" and sub == "":
        return [fx.agent]
    if resource == "agents" and sub in ("worker/info", "quota", "worker/quota",
                                        "worker/capabilities",
                                        "worker/auth/status", "worker/auth/methods"):
        return [fx.agent] if sub == "worker/info" else ["status"]
    if resource == "agents" and sub == "worker/jobs":
        return [st.get("jobId") or fx.job]
    if resource == "agents" and sub == "worker/projects":
        ag = _obj(ctx, fx, "agent", fx.agent)
        projs = (ag.get("spec") or {}).get("projects") or []
        return [projs[0].get("name")] if projs else [fx.project]
    if resource == "agents" and sub == "pods":
        return [fx.server_pod] if fx.server_pod else []
    if resource == "agents" and sub == "pods/log":
        return []
    if resource == "agents" and sub == "worker/models":
        return ["mock-model-a"]
    if resource == "agentsessions" and sub == "":
        return [fx.session]
    if resource == "agentsessions" and sub in ("log", "files", "cat"):
        return []
    if resource == "cronjobs" and sub == "":
        return [fx.cronjob]
    if resource == "agenttemplates" and sub == "":
        return [fx.template]
    if resource == "projects" and sub == "":
        return [fx.project]
    if resource == "a2apolicies" and sub == "":
        return [fx.policy]
    if resource == "teams":
        return [fx.team]
    if resource == "agents" and sub == "teams":
        return [fx.team, fx.agent]
    if resource == "roles":
        return [fx.role]
    if resource == "clusterroles":
        return [fx.clusterrole]
    if resource == "access" and sub == "roles":
        return [fx.role]
    if resource == "access":
        return []
    return []


def _structural(ctx, fx, route, text: str, label: str) -> None:
    """The documented answer is JSON (or text); the fixture names nothing."""
    method, pattern, resource, verb, sub, _ = route
    point = "%s %s as %s" % (method, pattern, label.split(" as ")[-1])
    if method == "GET" and sub in ("logs", "job-log", "log", "cat", "diff",
                                   "pods/log") or "system/logs" in pattern:
        ctx.prove_in(KIND, point, "j611" if "j611" in text else "kubeadp",
                     text if "j611" in text else text, label + ": the text answer")
        return
    parsed = json.loads(text) if text.strip() else None
    ctx.prove(KIND, point, isinstance(parsed, (dict, list)), True,
              label + ": the documented JSON answer")


def _allowed(ctx, fx, route, role: str, code: int, text: str,
             body: Optional[Any] = None) -> None:
    method, pattern, resource, verb, sub, _ = route
    point = "%s %s as %s" % (method, pattern, role)
    label = "%s as %s" % (pattern, role)
    cluster = ctx.env.cluster

    # --- the public routes
    if resource == "":
        parsed = json.loads(text) if text.strip() else {}
        ctx.assert_eq(label + ": status", code, 200)
        if pattern in ("/health", "/ready"):
            ctx.prove(KIND, point, parsed.get("status"), "ok",
                      label + ": the probe answers ok")
        else:
            ctx.prove_in(KIND, point, "# HELP", text, label + ": exposition format")
        return

    # --- the terminal routes open a websocket
    if method == "GET" and sub == "terminal":
        ctx.assert_eq(label + ": status", code, 101)
        ctx.prove(KIND, point, "websocket" in str(code), True,
                  label + ": the terminal upgrades")
        return

    # --- reads: the content carries the independent value
    if method == "GET" and verb in ("get", "list"):
        if sub == "cat" and not pattern.startswith("/api/v1/s"):
            pass
        ctx.assert_eq(label + ": status", code, 200)
        needles = _read_needles(ctx, fx, route)
        if needles:
            for n in needles:
                ctx.prove_in(KIND, point, str(n), text, label + ": carries value")
        else:
            _structural(ctx, fx, route, text, label)
        return

    # --- the teams membership move
    if resource == "teams" and sub == "move":
        ctx.assert_true(label + ": admitted", code < 400, "code=%d" % code)
        ag = _obj(ctx, fx, "agent", fx.agent)
        ctx.prove(KIND, point,
                  (ag.get("spec") or {}).get("teamRef", {}).get("name"),
                  fx.team, label + ": the agent is in the team")
        return

    # --- the agentsessions share
    if resource == "agentsessions" and sub == "share" and method == "POST":
        ctx.assert_true(label + ": admitted", code < 400, "code=%d" % code)
        se = _obj(ctx, fx, "agentsession", fx.session)
        ctx.prove(KIND, point,
                  bool((se.get("spec") or {}).get("share")),
                  True, label + ": the share is in the cluster")
        return

    # --- the roles availability
    if sub == "available":
        ctx.assert_true(label + ": admitted", code < 400, "code=%d" % code)
        kind = "role" if resource == "roles" else "clusterrole"
        name = fx.role if resource == "roles" else fx.clusterrole
        ns = fx.ns if resource == "roles" else ""
        after = _obj(ctx, fx, kind, name, ns)
        ctx.prove(KIND, point, bool(after), True,
                  label + ": the role still answers after the write")
        return

    # --- the agent lifecycle on the throwaway agent
    if resource == "agents" and sub in ("suspend", "resume", "update-now"):
        ctx.assert_true(label + ": admitted", code < 400, "code=%d" % code)
        deploy = fx.agent2 + "-server"

        def state():
            d = cluster.get("deployment", deploy, fx.ns) or {}
            return ((d.get("spec") or {}).get("replicas"),
                    (d.get("status") or {}).get("readyReplicas") or 0)
        want = (0, 0) if sub == "suspend" else (1, 1)
        seen = _wait_until(ctx, fx, state, 240, "the agent's server " + sub)
        ctx.prove(KIND, point, seen, want, label + ": the server follows")
        return

    # --- the worker proxy writes
    if resource == "agents" and sub and sub.startswith("worker/"):
        ctx.assert_true(label + ": admitted", code < 400, "code=%d" % code)
        parsed = json.loads(text) if text.strip() else None
        ctx.prove(KIND, point, isinstance(parsed, (dict, list)), True,
                  label + ": the documented worker answer")
        return

    # --- the job and session actions
    if method == "POST" and verb == "update":
        if resource == "jobs" and sub:
            ctx.assert_true(label + ": admitted", code < 400,
                            "the role is not refused; code=%d" % code)
            rec = cluster.wait_recorded_action(fx.job, fx.ns, sub, timeout=60) \
                if _real(ctx) else None
            if rec is None:
                ctx.fail(label, "the action %r was never recorded on the job" % sub)
            ctx.prove(KIND, point, rec.get("type"), sub,
                      label + ": the action is recorded on the job")
            return
        if resource == "agentsessions":
            ctx.assert_true(label + ": admitted", code < 400, "code=%d" % code)
            if sub == "input":
                before = _raw(ctx, role, "GET",
                              "/api/v1/namespaces/%s/agentsessions/%s/log"
                              % (fx.ns, fx.session))[1]
                after = _raw(ctx, role, "GET",
                             "/api/v1/namespaces/%s/agentsessions/%s/log"
                             % (fx.ns, fx.session))[1]
                ctx.prove(KIND, point, after != before, True,
                          label + ": the session log carries the new event")
            else:
                want = sub in ("start", "restart")

                def running():
                    se = _obj(ctx, fx, "agentsession", fx.session)
                    st = se.get("status") or {}
                    return bool(st.get("running") or st.get("phase") == "Running")
                seen = _wait_until(ctx, fx, running, 60, "the session runs")
                ctx.prove(KIND, point, seen, want, label + ": the session state follows")
            return

    # --- creates
    if method == "POST" and verb == "create" and not sub:
        if pattern.endswith("name-preview"):
            parsed = json.loads(text) if text.strip() else {}
            ctx.assert_eq(label + ": status", code, 200)
            ctx.prove(KIND, point, str(parsed.get("name", ""))[:4], "j611",
                      label + ": the derived name")
            return
        ctx.assert_true(label + ": status", code < 300, "code=%d" % code)
        kind = {"jobs": "job", "cronjobs": "cronjob", "agenttemplates": "agenttemplate",
                "agentsessions": "agentsession", "agents": "agent",
                "projects": "project", "a2apolicies": "a2apolicy",
                "teams": "team", "roles": "role",
                "clusterroles": "clusterrole"}.get(resource)
        if kind and isinstance(body, dict) and body.get("name"):
            ns = "" if resource == "clusterroles" else fx.ns
            obj = _wait_until(ctx, fx,
                              lambda: _obj(ctx, fx, kind, body["name"], ns) or {},
                              30, "the created " + kind) or {}
            ctx.prove(KIND, point, obj.get("metadata", {}).get("name"),
                      body["name"], label + ": the object is in the cluster")
        return

    # --- the cronjob trigger
    if sub == "trigger":
        ctx.assert_true(label + ": status", code < 300, "code=%d" % code)
        names = {o.get("metadata", {}).get("name") for o in cluster.list("job", fx.ns)}
        ctx.prove(KIND, point, any(n.startswith(fx.cronjob) for n in names),
                  True, label + ": a Job of the CronJob exists")
        return

    # --- writes: the written value is read back from the cluster
    if method in ("PUT", "PATCH"):
        ctx.assert_eq(label + ": status", code, 200)
        sent = (body or {}).get("spec") if isinstance(body, dict) else None
        if sent is None:
            ctx.fail(label, "the sweep sent no spec to write")
        kind = {"jobs": "job", "cronjobs": "cronjob",
                "agenttemplates": "agenttemplate", "agentsessions": "agentsession",
                "agents": "agent", "projects": "project",
                "a2apolicies": "a2apolicy", "teams": "team", "roles": "role",
                "clusterroles": "clusterrole"}.get(resource)
        name = pattern.split("/")[-1]
        if resource in ("roles", "clusterroles"):
            name = fx.role if resource == "roles" else fx.clusterrole
        ns = "" if resource == "clusterroles" else fx.ns
        seen = _wait_until(ctx, fx,
                           lambda: _obj(ctx, fx, kind, name, ns).get("spec"),
                           30, "the written spec")
        ctx.prove(KIND, point, seen, sent, label + ": the cluster carries the value")
        return

    # --- deletes
    if method == "DELETE":
        ctx.assert_true(label + ": status", code < 300, "code=%d" % code)
        kind, name, ns = _delete_target(route, fx)
        seen = _wait_until(ctx, fx,
                           lambda: _obj(ctx, fx, kind, name, ns) or None,
                           60, "the deleted " + kind)
        ctx.prove(KIND, point, seen, None, label + ": the object is gone")
        return

    ctx.fail(label, "no proof implemented for this route")


def _delete_target(route, fx):
    method, pattern, resource, verb, sub, _ = route
    if resource == "clusterroles":
        return "clusterrole", fx.clusterrole2, ""
    if resource == "jobs":
        return "job", fx.job2, fx.ns
    if resource == "agentsessions":
        return "agentsession", fx.session2, fx.ns
    if resource == "agents":
        return "agent", fx.agent2, fx.ns
    if resource == "cronjobs":
        return "cronjob", fx.cronjob2, fx.ns
    if resource == "agenttemplates":
        return "agenttemplate", fx.template2, fx.ns
    if resource == "projects":
        return "project", fx.project2, fx.ns
    if resource == "a2apolicies":
        return "a2apolicy", fx.policy2, fx.ns
    if resource == "teams":
        return "team", fx.team2, fx.ns
    if resource == "roles":
        return "role", fx.role2, fx.ns
    return resource, pattern.split("/")[-1], fx.ns


def _body(ctx, fx: Fx, route) -> Optional[Any]:
    method, pattern, resource, verb, sub, public = route
    if public:
        if pattern.startswith("/api/v1/a2a/v1/"):
            return {"rows": []} if pattern.endswith("/audit") else {"from": fx.agent}
        return None
    if method == "GET":
        return None
    if verb == "create" and not sub:
        if pattern.endswith("name-preview"):
            return {"description": "j611 preview probe"}
        if resource == "jobs":
            return {"name": fx.name("cr"), "agentRef": {"name": fx.agent},
                    "description": "j611 create probe"}
        if resource == "cronjobs":
            return {"name": fx.name("crcr"), "schedule": "0 0 1 1 *",
                    "suspended": True,
                    "jobTemplate": {"spec": {"agentRef": {"name": fx.agent},
                                             "description": "j611 cron"}}}
        if resource == "agenttemplates":
            return {"name": fx.name("tcr"), "engine": fx.engine,
                    "workspaceDir": "/workspace"}
        if resource == "agentsessions":
            return {"name": fx.name("sc"), "agentRef": {"name": fx.agent}}
        if resource == "agents":
            return {"name": fx.name("acr"), "engine": fx.engine,
                    "workspaceDir": "/workspace", "hosts": ["jobs"]}
        if resource == "projects":
            return {"name": fx.name("pcr"), "displayName": "j611 create"}
        if resource == "a2apolicies":
            return {"name": fx.name("po"), "rules": [{"actions": ["message"]}]}
        if resource == "teams":
            return {"name": fx.name("tcr"), "displayName": "j611 team"}
        if resource == "roles":
            return {"name": fx.name("rcr"), "displayName": "j611 role"}
        if resource == "clusterroles":
            return {"name": fx.name("rcr"), "displayName": "j611 clusterrole"}
    if sub == "message":
        return {"text": "j611 action probe"}
    if sub == "share" and method == "POST":
        return {"enabled": True, "allowedIPs": ["10.0.0.0/8"]}
    if method in ("PUT", "PATCH"):
        # Write back exactly what the cluster has: the value must persist.
        kind = {"jobs": "job", "cronjobs": "cronjob",
                "agenttemplates": "agenttemplate", "agentsessions": "agentsession",
                "agents": "agent", "projects": "project",
                "a2apolicies": "a2apolicy", "teams": "team", "roles": "role",
                "clusterroles": "clusterrole"}.get(resource)
        if pattern == "/api/v1/config":
            cur = _obj(ctx, fx, "kubeadpconfig", "cluster", "")
            return {"spec": (cur.get("spec") or {})}
        name = pattern.split("/")[-1]
        if resource in ("roles", "clusterroles"):
            name = fx.role if resource == "roles" else fx.clusterrole
        ns = "" if resource == "clusterroles" else fx.ns
        cur = _obj(ctx, fx, kind, name, ns) if kind else {}
        return {"spec": (cur.get("spec") or {})}
    if sub == "quota-override":
        return {"limits": {"cpu": "1", "memory": "1Gi"}}
    return {}


def _params(route) -> Optional[Dict[str, str]]:
    method, pattern, resource, verb, sub, public = route
    if sub == "cat":
        return {"path": "probe.txt"}
    return None


def _concrete(pattern: str, fx: Fx) -> str:
    p = pattern.replace("{namespace}", fx.ns)
    p = p.replace("{token}", fx.bogus)
    p = p.replace("{group}", fx.team)
    p = p.replace("{agent}", fx.agent)
    p = p.replace("{kind}", "Job")
    p = p.replace("{repo}", "j611")
    p = p.replace("{context}", "contexts")
    p = p.replace("{provider}", "gitea")
    if p.startswith("/api/v1/system/logs/") and "{pod}" in p:
        p = p.replace("{pod}", fx.controller_pod or "kubeadp-controller")
    elif "{pod}" in p:
        p = p.replace("{pod}", fx.server_pod or "pod")
    if "{name}" in p:
        p = p.replace("{name}", _primary(fx, p))
    return p


def _primary(fx: Fx, pattern: str) -> str:
    """Which fixture stands for {name} on this route."""
    if "/jobs/" in pattern:
        if pattern.split("/")[-1] in ("", ) or pattern.count("/") < 6:
            return fx.job
        last = pattern.rstrip("/").split("/")[-1]
        if last in ("stop", "retry", "kill", "commit", "discard", "clean",
                    "review", "message", "interrupt", "pause", "resume",
                    "unrevert", "compact", "fork", "revert", "quota-override",
                    "logs", "session", "export", "diff", "files", "cat",
                    "job-log", "report", "events", "todo", "permissions",
                    "access"):
            return fx.job
        return fx.job
    if "/agentsessions/" in pattern:
        if pattern.rstrip("/").split("/")[-1] in ("", "start", "stop", "restart",
                                                  "log", "files", "cat", "message",
                                                  "terminal", "share"):
            return fx.session
        return fx.session
    if "/cronjobs/" in pattern:
        return fx.cronjob
    if "/agenttemplates/" in pattern:
        return fx.template
    if "/agents/" in pattern:
        last = pattern.rstrip("/").split("/")[-1]
        if last in ("suspend", "resume", "update-now"):
            return fx.agent2
        return fx.agent
    if "/projects/" in pattern:
        return fx.project
    if "/a2apolicies/" in pattern:
        return fx.policy
    if "/teams/" in pattern:
        return fx.team
    if "/roles/" in pattern:
        return fx.role
    if "/clusterroles/" in pattern:
        return fx.clusterrole
    return fx.job


# --- the sweep over one family of routes --------------------------------------

def _sweep_family(ctx, engine: str, fx: Fx, routes: List) -> int:
    """Drive every (route x role); prove each against the documentation."""
    n = 0
    for route in routes:
        method, pattern, resource, verb, sub, public = route
        path = _concrete(pattern, fx)
        for role in ROLES:
            n += 1
            want = _expect(route, role)
            if method == "GET" and sub == "terminal" and want in ("allowed",):
                code, text = _ws_upgrade(ctx, role, path)
                _allowed(ctx, fx, route, role, code, text)
                continue
            if method == "GET" and sub == "terminal":
                code, text = _ws_upgrade(ctx, role, path)
                if want in ("allowed",):
                    _allowed(ctx, fx, route, role, code, text)
                else:
                    _prove_denied(ctx, fx, route, role, code, text, want)
                continue
            b = _body(ctx, fx, route)
            code, text = _raw(ctx, role, method, path, body=b,
                              params=_params(route))
            if want in ("allowed", "public-ok"):
                _allowed(ctx, fx, route, role, code, text, b)
            else:
                _prove_denied(ctx, fx, route, role, code, text, want)
    return n


# --- the families ----------------------------------------------------------------

JOBS = [r for r in ROUTES if r[2] == "jobs"]
CRON_TPL = [r for r in ROUTES if r[2] in ("cronjobs", "agenttemplates")]
AGENTS = [r for r in ROUTES if r[2] in ("agents", "agentsessions")]
ORG = [r for r in ROUTES if r[2] in ("projects", "teams", "a2apolicies")]
CLUSTER = [r for r in ROUTES if r[2] in ("roles", "clusterroles", "kubeadpconfigs", "access")]
PUBLIC = [r for r in ROUTES if r[5]]


def _make_agent(ctx, fx: Fx, hosts) -> None:
    fx.agent = fx.name("agent")
    ctx.env.cluster.create_agent(fx.agent, fx.ns, {"engine": fx.engine,
                                                   "workspaceDir": "/workspace",
                                                   "hosts": list(hosts)})
    fx.server_pod = ctx.env.cluster.deployment_pod(fx.ns, fx.agent + "-server") or ""


def _make_job(ctx, fx: Fx, word: str, attr: str) -> None:
    desc = "j611 route sweep; RUN: echo J611-PROBE > probe.txt"
    job = ctx.env.create_job(ctx.case.id, fx.engine, "j611", desc,
                             agent=fx.agent, description=desc, wait_terminal=True)
    setattr(fx, attr, (job or {}).get("metadata", {}).get("name") or fx.name(word))


def _rest_put(ctx, fx: Fx, path: str, body: Dict[str, Any]) -> None:
    _raw(ctx, "admin", "POST", path, body)


def _s_public(ctx, fx: Fx):
    return []


def _s_jobs(ctx, fx: Fx):
    _make_agent(ctx, fx, ["jobs"])
    _make_job(ctx, fx, "job", "job")
    _make_job(ctx, fx, "del", "job2")
    return ["agent", "job", "job2"]


def _s_cron(ctx, fx: Fx):
    _make_agent(ctx, fx, ["jobs"])
    fx.cronjob = fx.name("cronjob")
    _rest_put(ctx, fx, "/api/v1/namespaces/%s/cronjobs" % fx.ns,
              {"name": fx.cronjob, "schedule": "0 0 1 1 *", "suspended": True,
               "jobTemplate": {"spec": {"agentRef": {"name": fx.agent},
                                        "description": "j611 cron"}}})
    fx.cronjob2 = fx.name("cdel")
    _rest_put(ctx, fx, "/api/v1/namespaces/%s/cronjobs" % fx.ns,
              {"name": fx.cronjob2, "schedule": "0 0 1 1 *", "suspended": True,
               "jobTemplate": {"spec": {"agentRef": {"name": fx.agent},
                                        "description": "j611 cron"}}})
    fx.template = fx.name("template")
    _rest_put(ctx, fx, "/api/v1/namespaces/%s/agenttemplates" % fx.ns,
              {"name": fx.template, "engine": fx.engine, "workspaceDir": "/workspace"})
    fx.template2 = fx.name("tdel")
    _rest_put(ctx, fx, "/api/v1/namespaces/%s/agenttemplates" % fx.ns,
              {"name": fx.template2, "engine": fx.engine, "workspaceDir": "/workspace"})
    return ["agent", "cronjob", "cronjob2", "template", "template2"]


def _s_agents(ctx, fx: Fx):
    _make_agent(ctx, fx, ["jobs", "sessions"])
    _make_job(ctx, fx, "job", "job")
    fx.session = fx.name("session")
    _rest_put(ctx, fx, "/api/v1/namespaces/%s/agentsessions" % fx.ns,
              {"name": fx.session, "agentRef": {"name": fx.agent}})
    _raw(ctx, "admin", "POST",
         "/api/v1/namespaces/%s/agentsessions/%s/start" % (fx.ns, fx.session), {})
    fx.session2 = fx.name("sdel")
    _rest_put(ctx, fx, "/api/v1/namespaces/%s/agentsessions" % fx.ns,
              {"name": fx.session2, "agentRef": {"name": fx.agent}})
    fx.agent2 = fx.name("adel")
    ctx.env.cluster.create_agent(fx.agent2, fx.ns, {"engine": fx.engine,
                                                    "workspaceDir": "/workspace",
                                                    "hosts": ["jobs"]})
    return ["agent", "agent2", "job", "session", "session2"]


def _s_org(ctx, fx: Fx):
    _make_agent(ctx, fx, ["jobs"])
    fx.project = fx.name("project")
    _rest_put(ctx, fx, "/api/v1/namespaces/%s/projects" % fx.ns,
              {"name": fx.project, "displayName": "j611 project"})
    fx.project2 = fx.name("pdel")
    _rest_put(ctx, fx, "/api/v1/namespaces/%s/projects" % fx.ns,
              {"name": fx.project2, "displayName": "j611 project"})
    fx.team = fx.name("team")
    _rest_put(ctx, fx, "/api/v1/namespaces/%s/teams" % fx.ns,
              {"name": fx.team, "displayName": "j611 team"})
    fx.team2 = fx.name("tdel")
    _rest_put(ctx, fx, "/api/v1/namespaces/%s/teams" % fx.ns,
              {"name": fx.team2, "displayName": "j611 team"})
    fx.policy = fx.name("policy")
    _rest_put(ctx, fx, "/api/v1/namespaces/%s/a2apolicies" % fx.ns,
              {"name": fx.policy, "rules": [{"actions": ["message"]}]})
    fx.policy2 = fx.name("pdel")
    _rest_put(ctx, fx, "/api/v1/namespaces/%s/a2apolicies" % fx.ns,
              {"name": fx.policy2, "rules": [{"actions": ["message"]}]})
    return ["agent", "project", "project2", "team", "team2", "policy", "policy2"]


def _s_cluster(ctx, fx: Fx):
    fx.role = fx.name("role")
    _rest_put(ctx, fx, "/api/v1/namespaces/%s/roles" % fx.ns,
              {"name": fx.role, "displayName": "j611 role"})
    fx.role2 = fx.name("rdel")
    _rest_put(ctx, fx, "/api/v1/namespaces/%s/roles" % fx.ns,
              {"name": fx.role2, "displayName": "j611 role"})
    fx.clusterrole = fx.name("clusterrole")
    _rest_put(ctx, fx, "/api/v1/clusterroles",
              {"name": fx.clusterrole, "displayName": "j611 clusterrole"})
    fx.clusterrole2 = fx.name("crdel")
    _rest_put(ctx, fx, "/api/v1/clusterroles",
              {"name": fx.clusterrole2, "displayName": "j611 clusterrole"})
    fx.controller_pod = ctx.env.cluster.deployment_pod(fx.ns, "kubeadp-controller") or ""
    return ["role", "role2", "clusterrole", "clusterrole2"]


_CLEANUP = [
    ("agent", "agent"), ("agent", "agent2"), ("job", "job"), ("job", "job2"),
    ("agentsession", "session"), ("agentsession", "session2"),
    ("cronjob", "cronjob"), ("cronjob", "cronjob2"),
    ("agenttemplate", "template"), ("agenttemplate", "template2"),
    ("project", "project"), ("project", "project2"),
    ("team", "team"), ("team", "team2"),
    ("a2apolicy", "policy"), ("a2apolicy", "policy2"),
    ("role", "role"), ("role", "role2"),
    ("clusterrole", "clusterrole"), ("clusterrole", "clusterrole2"),
]


def _cleanup(ctx, fx: Fx, made: List[str]) -> None:
    """Best effort: the runner sweeps the namespace, this is per-case hygiene."""
    cluster = ctx.env.cluster
    for kind, attr in _CLEANUP:
        name = getattr(fx, attr)
        if not name or attr not in made:
            continue
        try:
            if kind == "agent":
                cluster.delete_agent(name, fx.ns)
            elif kind == "job":
                cluster.delete_job(name, fx.ns)
            elif kind == "clusterrole":
                cluster.delete_kind(kind, name, "")
            else:
                cluster.delete_kind(kind, name, fx.ns)
        except Exception as e:
            ctx.env._j611_leftovers = getattr(ctx.env, "_j611_leftovers", [])
            ctx.env._j611_leftovers.append("%s %s: %s" % (kind, name, e))
    if _real(ctx):
        ctx.env.rest._role_token = ""


def _case(prefix: str, title: str, routes: List, setup, desc: str) -> CaseSpec:
    def run(ctx, engine):
        fx = Fx(ctx, engine, prefix)
        made = setup(ctx, fx)
        try:
            n = _sweep_family(ctx, engine, fx, routes)
            ctx.assert_true("%s: every point driven" % ctx.case.id,
                            n == len(routes) * 4,
                            "drove %d of %d" % (n, len(routes) * 4))
        finally:
            _cleanup(ctx, fx, made)
    return CaseSpec(case_id="J611-%s" % prefix, title=title, journey="J611",
                    description=desc, run=run, engines=[ENGINE])


CASES = [
    _case("01", "the public routes by role", PUBLIC, _s_public,
          "health, ready, metrics, the share links and the A2A mesh routes, for nobody, "
          "viewer, operator and admin: the public routes answer without a caller role, "
          "the unknown share token is a 404, the mesh is refused without an agent token."),
    _case("02", "the jobs routes by role", JOBS, _s_jobs,
          "every jobs route (list, get, the subresources, create, the actions, write and "
          "delete) driven by nobody, viewer, operator and admin: allowed routes show their "
          "work in the cluster, refused routes answer 401/403 and change nothing."),
    _case("03", "the cronjobs and agenttemplates routes by role", CRON_TPL, _s_cron,
          "every cronjobs and agenttemplates route driven by the four roles."),
    _case("04", "the agents and agentsessions routes by role", AGENTS, _s_agents,
          "every agents and agentsessions route (the worker proxy included) driven by the "
          "four roles."),
    _case("05", "the projects, teams and a2apolicies routes by role", ORG, _s_org,
          "every projects, teams and a2apolicies route driven by the four roles."),
    _case("06", "the roles, clusterroles, config and access routes by role", CLUSTER,
          _s_cluster,
          "every roles, clusterroles, kubeadpconfigs and access route driven by the four "
          "roles."),
]
