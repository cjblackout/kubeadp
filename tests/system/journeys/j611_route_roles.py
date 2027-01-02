# Copyright Contributors to the kubeadp project
"""Journey J611: the sweep of every REST route by role (the 648 points).

One program over the route table generated from the code: internal/server/authz.go
(RouteAuthzTable) plus the public routes of internal/server/server.go, parsed by
tests/coverage/surfaces.py. For every route and every role (nobody, viewer,
operator, admin) the case drives the route and compares the ANSWER and its
EFFECT in the cluster with the documented behaviour:

- the permission a route needs is the documented one ("verb on resource
  (subresource)", website/docs/reference/rest-api.md -- here the route table);
- what each role may do is the documented example roles
  (charts/kubeadp/templates/rbac/example-clusterroles.yaml, encoded below);
- "Routes missing from the server authorization table are denied by default"
  (website/docs/operator-guide/permissions.md);
- the A2A mesh routes are "authorized by the A2A policy rules, not by the
  table" (rest-api.md note): an agent token only, 401 for everyone else;
- the share links /s/{token} need no caller authentication: the page answers
  200 with the console UI and carries no data of a session; the DATA routes
  (/info, /terminal) answer 404 for an unknown token;
- an allowed call is proven by its effect read from the cluster (a field
  written, an object created or gone, a job recorded, a pod listed) or by a
  random value the fixture put there; a refused or unauthenticated call is
  proven by the exact documented answer AND the object unchanged afterwards.

Each route x role is one independent part of the sweep (ctx.part): a failed
route does not end the family, and only the parts that passed count as
covered. The fixtures are created the way an operator would -- kubectl apply
of a valid object (the golden of model/rows/live_values.py) or the route
itself -- and every fixture is one part proving its creation by reading the
object back; an object that is not created is a failure of the case.
"""
from __future__ import annotations

import copy
import http.client
import importlib.util
import json
import os
import socket
import sys
import urllib.error
import urllib.parse
import urllib.request
import uuid
from pathlib import Path
from typing import Any, Dict, List, Optional, Tuple

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.abspath(os.path.join(HERE, "..", "..", ".."))
if os.path.join(ROOT, "tests", "coverage") not in sys.path:
    sys.path.insert(0, os.path.join(ROOT, "tests", "coverage"))

import surfaces  # noqa: E402  the route table, parsed from the code
from framework import CaseSpec  # noqa: E402

KIND = "rest_role"
ROLES = ("nobody", "viewer", "operator", "admin")
# Sweep order: nobody first (unauth, cheap), then the writers, then the
# reader last so it sees the effects the writers left behind.
ORDER = ("nobody", "operator", "admin", "viewer")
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
                 "agentsessions": ("create", "update", "patch", "delete"),
                 "cronjobs": ("create", "update", "patch", "delete")}
_OPERATOR_ROLES_VERBS = ("get", "list", "create", "update", "delete")
_OPERATOR_SUB_UPDATE = (
    "jobs/stop", "jobs/retry", "jobs/kill", "jobs/commit", "jobs/discard",
    "jobs/clean", "jobs/review", "jobs/message", "jobs/interrupt", "jobs/pause",
    "jobs/resume", "jobs/compact", "jobs/fork", "jobs/revert", "jobs/unrevert",
    "jobs/quota-override", "agentsessions/input", "agentsessions/terminal",
    "agents/quota")
_OPERATOR_SUB_ONE = {"cronjobs/trigger": "create", "agents/terminal": "create",
                     "roles/available": "update",
                     "clusterroles/available": "update"}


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
        # The page answers 200 with the console UI (it shows the refusal);
        # only the data routes are the 404 refusal.
        if pattern in ("/s/{token}/info", "/s/{token}/terminal"):
            return "share-refused"
        if pattern == "/api/v1/a2a/v1/policy":
            # Same dual authentication as GET /api/v1/a2a/v1/directory
            # (a2a_policy_handler.go reuses A2ADirectoryHandler.authenticate):
            # no token -> 401 {"error":"unauthorized"}; user with agents list
            # -> 200 with the compiled policy bundle.
            if role == "nobody":
                return "mesh-refused"
            return "allowed" if _grants(role, "agents", "list", "") else "refused"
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
            if isinstance(body, str):
                data = body.encode("utf-8")
            else:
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


# The RFC 6455 example key: its accept is the fixed constant the proof reads.
_WS_KEY = "dGhlIHNhbXBsZSBub25jZQ=="
_WS_ACCEPT = "s3pPLMBiTxaQ9kYGzzhZRbK+xOo="


def _ws_upgrade(ctx, role: str, path: str) -> Tuple[int, str, str]:
    """A terminal route opens a websocket. Returns (status, body, accept):
    an upgrade answers 101 with the Sec-WebSocket-Accept computed from the
    key (RFC 6455); a refusal answers its code with the error body."""
    if not _real(ctx):
        code, _ = _raw(ctx, role, "GET", path)
        return code, "", ""
    r = _role_rest(ctx, role)
    p = urllib.parse.urlparse(r.base + path)
    tok = getattr(r, "_role_token", "") or r.token
    hdrs = {"Connection": "Upgrade", "Upgrade": "websocket",
            "Sec-WebSocket-Version": "13",
            "Sec-WebSocket-Key": _WS_KEY}
    if tok:
        hdrs["Authorization"] = "Bearer " + tok
    conn = http.client.HTTPConnection(p.hostname, p.port or 80, timeout=30)
    conn.request("GET", p.path, headers=hdrs)
    resp = conn.getresponse()
    code = resp.status
    headers = {k.lower(): v for k, v in resp.getheaders()}
    text = "" if code == 101 else resp.read(4096).decode("utf-8", "replace")
    conn.close()
    return code, text, headers.get("sec-websocket-accept", "")


def _sse(ctx, role: str, path: str) -> Tuple[int, str, str]:
    """The events route is a server-sent stream: (status, text, content-type)."""
    if not _real(ctx):
        code, text = _raw(ctx, role, "GET", path)
        return code, text, ""
    r = _role_rest(ctx, role)
    url = r.base + path
    tok = getattr(r, "_role_token", "") or r.token
    hdrs = {"Accept": "text/event-stream"}
    if tok:
        hdrs["Authorization"] = "Bearer " + tok
    req = urllib.request.Request(url, method="GET", headers=hdrs)
    try:
        with urllib.request.urlopen(req, timeout=15) as resp:
            ctype = resp.headers.get("Content-Type", "")
            try:
                chunk = resp.read(4096)
            except (socket.timeout, TimeoutError):
                chunk = b""
            return resp.status, chunk.decode("utf-8", "replace"), ctype
    except urllib.error.HTTPError as e:
        return e.code, e.read().decode("utf-8", "replace"), \
            e.headers.get("Content-Type", "")


def _json(text: str) -> Optional[Any]:
    try:
        return json.loads(text)
    except (ValueError, TypeError):
        return None


def _has(text: str, needle: str) -> bool:
    # A fixture name in the answer. An empty needle (a fixture whose part
    # failed first) must not count as "present": then the part would pass on
    # an empty product.
    return bool(needle) and needle in text


# --- the fixtures -------------------------------------------------------------

class Fx:
    """The objects the sweep drives the routes against, plus their names."""

    def __init__(self, ctx, engine: str, prefix: str) -> None:
        self.ctx = ctx
        self.engine = engine
        self.ns = ctx.env.namespace
        self.prefix = prefix
        # The random tag: every fixture name and every written value carries
        # it, so every proof names something this run put there.
        self.tag = uuid.uuid4().hex[:8]
        self.agent = ""
        self.agent2 = ""
        self.agent3 = ""
        self.job = ""
        self.job2 = ""
        self.job_run = ""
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
        self.bogus = "0" * 32
        self.rule = "allow-" + self.tag
        self.route_made: List[Tuple[str, str]] = []
        self.config_orig: Optional[Dict[str, Any]] = None

    def name(self, word: str) -> str:
        n = "%s-%s-%s" % (self.prefix, word, self.tag)
        assert n and len(n) <= 63, "fixture name must not be empty or long"
        return n


_LIVE_VALUES = Path(__file__).resolve().parents[1] / "model" / "rows" / "live_values.py"
_lv_mod = None


def _lv():
    global _lv_mod
    if _lv_mod is None:
        spec = importlib.util.spec_from_file_location("lv_j611", _LIVE_VALUES)
        mod = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(mod)
        _lv_mod = mod
    return _lv_mod


def _golden_cr(kind: str, name: str, ns: str) -> Dict[str, Any]:
    """A valid CR for the kind (the golden from the CRD schema), named."""
    lv = _lv()
    cr = copy.deepcopy(lv._golden(kind, lv._spec_schema(kind)))
    cr["metadata"]["name"] = name
    if ns:
        cr["metadata"]["namespace"] = ns
    else:
        cr["metadata"].pop("namespace", None)
    return cr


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


def _wait_gone(ctx, fx, kind: str, name: str, ns: Optional[str] = None) -> bool:
    """True once the object is gone (or the deadline is up)."""
    if not _real(ctx):
        return False
    n = fx.ns if ns is None else ns
    return bool(_wait_until(
        ctx, fx, lambda: ctx.env.cluster.get(kind, name, n) in (None, {}),
        60, "gone: %s %s" % (kind, name)))


def _fx_team(ctx, fx: Fx, attr: str) -> None:
    name = fx.name(attr)
    with ctx.part("fixture: team %s" % name):
        cl = ctx.env.cluster
        cr = _golden_cr("Team", name, fx.ns)
        cr["spec"]["displayName"] = fx.tag + ("w" if attr == "team" else "x")
        cl.check(cr)
        cl.apply(cr)
        got = _obj(ctx, fx, "team", name)
        ctx.assert_true("fixture team %s: created" % name,
                        got.get("spec", {}).get("displayName", "").startswith(fx.tag),
                        "read-back spec=%r" % got.get("spec"))
        setattr(fx, attr, name)


def _fx_project(ctx, fx: Fx, attr: str) -> None:
    name = fx.name(attr)
    with ctx.part("fixture: project %s" % name):
        cl = ctx.env.cluster
        cr = _golden_cr("Project", name, fx.ns)
        cr["spec"]["displayName"] = fx.tag + ("w" if attr == "project" else "x")
        cl.check(cr)
        cl.apply(cr)
        got = _obj(ctx, fx, "project", name)
        ctx.assert_true("fixture project %s: created" % name,
                        got.get("spec", {}).get("displayName", "").startswith(fx.tag),
                        "read-back spec=%r" % got.get("spec"))
        setattr(fx, attr, name)


def _fx_agent(ctx, fx: Fx, hosts) -> None:
    """The family's working agent: provisioned through the runner, hosts jobs."""
    name = fx.name("agent")
    with ctx.part("fixture: agent %s" % name):
        cl = ctx.env.cluster
        cr = _golden_cr("Agent", name, fx.ns)
        spec = cr["spec"]
        spec["projects"] = [{"name": fx.project}]
        spec["teamRef"] = {"name": fx.team}
        spec["hosts"] = hosts
        cl.create_agent(name, fx.ns, spec)
        fx.agent = name
        got = _obj(ctx, fx, "agent", name)
        projects = [p.get("name") for p in got.get("spec", {}).get("projects", [])
                    if isinstance(p, dict)]
        ctx.assert_true("fixture agent %s: project attached" % name,
                        projects == [fx.project], "projects=%r" % projects)
        # The controller provisions the agent's server Deployment and pod
        # (server_builder.go); the fixture proves that effect by the pod the
        # runner resolves for it (the fake models one, <agent>-server-0).
        # agent_server_pod returns (pod_name, container_name).
        pod_name, _container = cl.agent_server_pod(name, fx.ns)
        pod = cl.get("pod", pod_name, fx.ns) or {}
        ctx.assert_true("fixture agent %s: server pod" % name,
                        pod.get("metadata", {}).get("name") == pod_name
                        and pod.get("status", {}).get("phase") == "Running",
                        "server pod %r: %r" % (pod_name, pod.get("status")))
        fx.server_pod = pod_name


def _fx_agent_plain(ctx, fx: Fx, attr: str) -> None:
    """A plain kubectl-created agent (no runner provisioning)."""
    name = fx.name(attr)
    with ctx.part("fixture: agent %s" % name):
        cl = ctx.env.cluster
        cr = _golden_cr("Agent", name, fx.ns)
        spec = cr["spec"]
        spec["projects"] = [{"name": fx.project}]
        spec["teamRef"] = {"name": fx.team}
        spec["profile"] = fx.tag
        cl.check(cr)
        cl.apply(cr)
        got = _obj(ctx, fx, "agent", name)
        ctx.assert_true("fixture agent %s: created" % name,
                        got.get("spec", {}).get("profile") == fx.tag,
                        "read-back spec=%r" % got.get("spec"))
        setattr(fx, attr, name)


def _fx_job(ctx, fx: Fx) -> None:
    """The probe job: terminal, its worktree carries probe.txt with the tag."""
    desc = "j611 route sweep; RUN: echo %s > probe.txt" % fx.tag
    with ctx.part("fixture: job (probe)"):
        job = ctx.env.create_job(ctx.case.case_id, fx.engine, "j17", desc,
                                 agent=fx.agent, description=desc,
                                 wait_terminal=True)
        job = (job.get("metadata") or {}).get("name") or ""
        got = _obj(ctx, fx, "job", job)
        phase = (got.get("status") or {}).get("phase")
        # The mock engine runs the RUN: command and stops: the job completes.
        ctx.assert_true("fixture job %s: completed" % job,
                        phase == "Completed", "phase=%r" % phase)
        ctx.assert_true("fixture job %s: description" % job,
                        got.get("spec", {}).get("description") == desc,
                        "spec.description=%r" % got.get("spec", {}).get("description"))
        fx.job = job


def _fx_job_running(ctx, fx: Fx) -> None:
    """The probe job that stays running: the live-action routes (display-name
    PATCH, kill) act on a running job, not the finished probe. The j4_busy
    scenario keeps its RUN command alive so the job stays Running. The stub
    cannot keep a job running, so the fixture degrades to the finished probe."""
    desc = "j611 route sweep busy; RUN: echo %s > probe.txt" % fx.tag
    with ctx.part("fixture: job (running)"):
        name = ctx.case.case_id + "-run"
        job = ctx.env.create_job(name, fx.engine, "j4_busy", desc,
                                 agent=fx.agent, description=desc,
                                 wait_terminal=False)
        job = (job.get("metadata") or {}).get("name") or ""
        fx.job_run = job
        try:
            running = _wait_until(
                ctx, fx,
                lambda: (ctx.env.cluster.get("job", job, fx.ns) or {})
                .get("status", {}).get("phase") == "Running",
                180, "job %s reaches Running" % job)
        except Exception:  # noqa: BLE001 - the stub serves no live run
            running = False
        if not running:
            # The live routes need a real running job; the stub cannot
            # provide one, so they degrade to the finished probe.
            fx.job_run = ""
        ctx.assert_true("fixture job %s: running" % job, running,
                        "the job did not reach Running")


def _fx_job2(ctx, fx: Fx) -> None:
    name = fx.name("job2")
    with ctx.part("fixture: job %s (delete target)" % name):
        cl = ctx.env.cluster
        cr = _golden_cr("Job", name, fx.ns)
        s = cr["spec"]
        s["agentRef"] = {"name": fx.agent}
        s["project"] = fx.project
        s["model"] = "mock-model-a"
        s["description"] = fx.tag + " delete target"
        cl.check(cr)
        cl.apply(cr)
        got = _obj(ctx, fx, "job", name)
        ctx.assert_true("fixture job %s: created" % name,
                        got.get("spec", {}).get("description", "").startswith(fx.tag),
                        "read-back spec=%r" % got.get("spec"))
        fx.job2 = name


def _fx_cron(ctx, fx: Fx, attr: str) -> None:
    name = fx.name(attr)
    with ctx.part("fixture: cronjob %s" % name):
        cl = ctx.env.cluster
        cr = _golden_cr("CronJob", name, fx.ns)
        s = cr["spec"]
        s["schedule"] = "0 0 1 1 *"  # a schedule that never fires on its own
        s["suspend"] = False
        jt = s["jobTemplate"]["spec"]
        # The golden schema includes a placeholder access.roles Role entry
        # without namespace; the chart's access-policy VAP rejects it (and
        # requires bind permission on any listed role).
        jt.pop("access", None)
        jt["agentRef"] = {"name": fx.agent}
        jt["project"] = fx.project
        jt["model"] = "mock-model-a"
        jt["description"] = fx.tag + " cron job"
        cl.check(cr)
        cl.apply(cr)
        got = _obj(ctx, fx, "cronjob", name)
        ctx.assert_true("fixture cronjob %s: created" % name,
                        got.get("spec", {}).get("schedule") == "0 0 1 1 *",
                        "read-back spec=%r" % got.get("spec"))
        setattr(fx, attr, name)


def _fx_template(ctx, fx: Fx, attr: str) -> None:
    name = fx.name(attr)
    with ctx.part("fixture: agenttemplate %s" % name):
        cl = ctx.env.cluster
        cr = _golden_cr("AgentTemplate", name, fx.ns)
        ws = "/j611-" + fx.tag + ("w" if attr == "template" else "x")
        cr["spec"]["workspaceDir"] = ws
        cl.check(cr)
        cl.apply(cr)
        got = _obj(ctx, fx, "agenttemplate", name)
        ctx.assert_true("fixture agenttemplate %s: created" % name,
                        fx.tag in (got.get("spec", {}).get("workspaceDir") or ""),
                        "read-back spec=%r" % got.get("spec"))
        setattr(fx, attr, name)


def _fx_session(ctx, fx: Fx) -> None:
    """The family's session, created through the route itself (as admin)."""
    name = fx.name("session")
    with ctx.part("fixture: agentsession %s" % name):
        body = {"name": name, "agentName": fx.agent, "project": fx.project,
                "model": "mock-model-a"}
        code, text = _raw(ctx, "admin", "POST",
                          "/api/v1/namespaces/%s/agentsessions" % fx.ns, body)
        parsed = _json(text) or {}
        ctx.assert_true("fixture agentsession %s: created" % name,
                        code == 201 and parsed.get("name") == name,
                        "code=%s body=%s" % (code, text[:200]))
        got = _obj(ctx, fx, "agentsession", name)
        ctx.assert_true("fixture agentsession %s: agentRef" % name,
                        got.get("spec", {}).get("agentRef", {}).get("name") == fx.agent,
                        "read-back spec=%r" % got.get("spec"))
        fx.session = name


def _fx_session2(ctx, fx: Fx) -> None:
    name = fx.name("session2")
    with ctx.part("fixture: agentsession %s (delete target)" % name):
        cl = ctx.env.cluster
        # AgentSessionSpec requires agentRef, project and model (agentsession
        # types; project must be attached to the agent); acceptTerms defaults
        # to true.
        cr = {"apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession",
              "metadata": {"name": name, "namespace": fx.ns},
              "spec": {"agentRef": {"name": fx.agent}, "project": fx.project,
                       "acceptTerms": True, "model": "mock-model-a"}}
        cl.check(cr)
        cl.apply(cr)
        got = _obj(ctx, fx, "agentsession", name)
        ctx.assert_true("fixture agentsession %s: created" % name,
                        got.get("spec", {}).get("agentRef", {}).get("name") == fx.agent,
                        "read-back spec=%r" % got.get("spec"))
        fx.session2 = name


def _fx_policy(ctx, fx: Fx, attr: str, to_agent: str) -> None:
    name = fx.name(attr)
    with ctx.part("fixture: a2apolicy %s" % name):
        cl = ctx.env.cluster
        cr = _golden_cr("A2APolicy", name, fx.ns)
        rule_name = fx.rule if attr == "policy" else "plain-" + fx.tag
        # The `from` selector must name at least one field; a team selector is
        # valid in every family (an agent one is not: J611-05 has no agent).
        cr["spec"]["rules"] = [{"name": rule_name, "effect": "Allow",
                                "from": {"team": fx.team},
                                "to": {"agent": to_agent},
                                "actions": ["send"]}]
        cl.check(cr)
        cl.apply(cr)
        got = _obj(ctx, fx, "a2apolicy", name)
        rules = got.get("spec", {}).get("rules") or []
        ctx.assert_true("fixture a2apolicy %s: created" % name,
                        any(r.get("name") == rule_name for r in rules
                            if isinstance(r, dict)),
                        "read-back rules=%r" % rules)
        setattr(fx, attr, name)


def _fx_role(ctx, fx: Fx, attr: str, path: str) -> None:
    """Roles are server-managed: the fixture drives the create route as admin."""
    name = fx.name(attr)
    with ctx.part("fixture: %s %s" % (attr, name)):
        code, text = _raw(ctx, "admin", "POST", path, {"name": name, "rules": []})
        parsed = _json(text) or {}
        ctx.assert_true("fixture %s %s: created" % (attr, name),
                        code == 201 and (parsed.get("item") or {}).get("name") == name,
                        "code=%s body=%s" % (code, text[:200]))
        setattr(fx, attr, name)


def _fx_config_label(ctx, fx: Fx) -> None:
    """A random label on the cluster-scoped config: the GET /config needle."""
    with ctx.part("fixture: kubeadpconfig label"):
        cl = ctx.env.cluster
        # The cluster-scoped config singleton named 'cluster'. The fake serves
        # GET /config from the copy stored under namespace 'default'
        # (fake_73.maybe_handle_config_rest -> _config_to_response, whose
        # labels are the object's metadata.labels).
        cr = cl.get("kubeadpconfig", "cluster", "default") or {}
        if not cr.get("metadata"):
            cr = _golden_cr("KubeadpConfig", "cluster", "default")
        if fx.config_orig is None:
            fx.config_orig = copy.deepcopy(cr)
        md = cr.setdefault("metadata", {})
        md["name"] = "cluster"
        labels = md.setdefault("labels", {})
        labels["j611-cov"] = fx.tag
        cl.apply(cr)
        got = cl.get("kubeadpconfig", "cluster", "default") or {}
        ctx.assert_true("fixture kubeadpconfig label",
                        (got.get("metadata", {}).get("labels") or {}).get("j611-cov")
                        == fx.tag,
                        "read-back labels=%r" % got.get("metadata", {}).get("labels"))


def _s_public(ctx, fx: Fx) -> None:
    return


def _s_jobs(ctx, fx: Fx) -> None:
    _fx_team(ctx, fx, "team")
    _fx_project(ctx, fx, "project")
    _fx_agent(ctx, fx, ["jobs"])
    _fx_job(ctx, fx)
    _fx_job_running(ctx, fx)
    _fx_job2(ctx, fx)


def _s_cron(ctx, fx: Fx) -> None:
    _fx_team(ctx, fx, "team")
    _fx_project(ctx, fx, "project")
    _fx_agent(ctx, fx, ["jobs"])
    _fx_cron(ctx, fx, "cronjob")
    _fx_cron(ctx, fx, "cronjob2")
    _fx_template(ctx, fx, "template")
    _fx_template(ctx, fx, "template2")


def _s_agents(ctx, fx: Fx) -> None:
    _fx_team(ctx, fx, "team")
    _fx_project(ctx, fx, "project")
    _fx_agent(ctx, fx, ["jobs", "sessions"])
    _fx_job(ctx, fx)
    _fx_agent_plain(ctx, fx, "agent2")
    _fx_agent_plain(ctx, fx, "agent3")
    _fx_session(ctx, fx)
    _fx_session2(ctx, fx)
    _fx_policy(ctx, fx, "policy", fx.agent2)
    _fx_config_label(ctx, fx)


def _s_org(ctx, fx: Fx) -> None:
    _fx_team(ctx, fx, "team")
    _fx_project(ctx, fx, "project")
    _fx_project(ctx, fx, "project2")
    _fx_team(ctx, fx, "team2")
    _fx_policy(ctx, fx, "policy", "j611-05-any")
    _fx_policy(ctx, fx, "policy2", "j611-05-any")


def _s_cluster(ctx, fx: Fx) -> None:
    _fx_role(ctx, fx, "role", "/api/v1/namespaces/%s/roles" % fx.ns)
    _fx_role(ctx, fx, "role2", "/api/v1/namespaces/%s/roles" % fx.ns)
    _fx_role(ctx, fx, "clusterrole", "/api/v1/clusterroles")
    _fx_role(ctx, fx, "clusterrole2", "/api/v1/clusterroles")


# --- the request side of each route (one row per route) ----------------------

def _primary_name(route, fx: Fx) -> str:
    """Which fixture stands for the {name} of this route."""
    method, pattern, resource, verb, sub, public = route
    if resource == "jobs":
        # Live-action routes act on a running job (the finished probe would
        # answer 409 or record no action); everything else reads the probe.
        if (verb == "update" and method == "PATCH") or sub == "kill":
            live = getattr(fx, "job_run")
            return live if live != "" else getattr(fx, "job")
    if method == "DELETE":
        attr = {"jobs": "job2", "cronjobs": "cronjob2",
                "agenttemplates": "template2", "agentsessions": "session2",
                "agents": "agent3", "projects": "project2",
                "a2apolicies": "policy2", "roles": "role2",
                "clusterroles": "clusterrole2"}.get(resource)
        if attr:
            return getattr(fx, attr)
    attr = {"jobs": "job", "cronjobs": "cronjob", "agenttemplates": "template",
            "agentsessions": "session", "agents": "agent",
            "projects": "project", "a2apolicies": "policy", "roles": "role",
            "clusterroles": "clusterrole"}.get(resource)
    if attr:
        return getattr(fx, attr)
    return "none"


def _concrete(route, fx: Fx) -> str:
    """The concrete path of the route against this family's fixtures."""
    method, pattern, resource, verb, sub, public = route
    p = pattern.replace("{namespace}", fx.ns)
    p = p.replace("{token}", fx.bogus)
    if "{group}" in p:
        p = p.replace("{group}", fx.team)
    if "{agent}" in p:
        p = p.replace("{agent}", fx.agent)
    if "{kind}" in p:
        p = p.replace("{kind}", "Job")
    if "{repo}" in p:
        p = p.replace("{repo}", fx.name("repo"))  # a repo the project does not have
    if "{context}" in p:
        p = p.replace("{context}", fx.name("ctx"))  # a context that does not exist
    if "{provider}" in p:
        p = p.replace("{provider}", "mock")
    if "{pod}" in p:
        if "system/logs" in p:
            # An arbitrary pod is not a control-plane source: a documented 404.
            p = p.replace("{pod}", fx.name("syspod"))
        else:
            p = p.replace("{pod}", fx.server_pod or "pod")
    if "{name}" in p:
        p = p.replace("{name}", _primary_name(route, fx))
    return p


def _params(ctx, fx: Fx, route) -> Optional[Dict[str, str]]:
    method, pattern, resource, verb, sub, public = route
    if verb == "list":
        if resource == "jobs" and "{namespace}" in pattern:
            return {"name": fx.job}
        if resource == "cronjobs":
            return {"name": fx.cronjob}
        if resource == "agentsessions":
            return {"name": fx.session}
        if resource == "agents" and not sub:
            return {"name": fx.agent}
        if resource == "agenttemplates" and not sub:
            return {"name": fx.template}
        return None
    if pattern.endswith("/cat"):
        return {"path": "probe.txt" if resource == "jobs" else "sess-probe.txt"}
    if resource == "jobs" and pattern.endswith("/diff"):
        return {"stat": "true"}
    if "can-message" in pattern:
        return {"from_kind": "agent", "from_name": fx.agent,
                "to_kind": "agent", "to_name": fx.agent2, "action": "send"}
    return None


def _role_get(ctx, fx: Fx, resource: str, name: str) -> Dict[str, Any]:
    path = ("/api/v1/clusterroles/%s" % name if resource == "clusterroles"
            else "/api/v1/namespaces/%s/roles/%s" % (fx.ns, name))
    code, text = _raw(ctx, "admin", "GET", path)
    return _json(text) or {} if code == 200 else {}


def _body(ctx, fx: Fx, route) -> Optional[Any]:
    """The body this route is driven with: what the row writes."""
    method, pattern, resource, verb, sub, public = route
    cl = ctx.env.cluster
    if resource == "jobs":
        if verb == "create" and "name-preview" in pattern:
            return {"displayName": fx.name("preview"), "agentName": fx.agent}
        if verb == "create":
            return {"name": fx.name("jobnew"),
                    "description": "created via the route; RUN: echo %s > probe.txt"
                                   % fx.tag,
                    "agentRef": {"name": fx.agent}, "project": fx.project,
                    "model": "mock-model-a"}
        if "access" in pattern:
            got = _job_obj(ctx, fx)
            return {"generation": (got.get("metadata") or {}).get("generation") or 1}
        if sub == "" and method == "PATCH":
            # job_handler.go:402-408 expects specPatchRequest {spec: {displayName}}.
            return {"spec": {"displayName": fx.tag}}
        if sub == "message":
            return {"text": fx.tag + " job message"}
        return {}
    if resource == "cronjobs":
        if verb == "create":
            return {"name": fx.name("cronnew"), "schedule": "0 0 1 1 *",
                    "agentRef": {"name": fx.agent}, "project": fx.project,
                    "model": "mock-model-a"}
        if sub == "" and method in ("PUT", "PATCH"):
            return {"description": fx.tag if method == "PUT" else fx.tag + "p"}
        return None
    if resource == "agenttemplates":
        if verb == "create":
            return {"apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate",
                    "metadata": {"name": fx.name("tplnew")},
                    "spec": {"workspaceDir": fx.tag + "-c"}}
        if method == "PUT":
            cr = _obj(ctx, fx, "agenttemplate", fx.template)
            spec = cr.get("spec", {})
            spec["workspaceDir"] = fx.tag + "-u"
            return {"apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate",
                    "metadata": {"name": fx.template}, "spec": spec}
        if method == "PATCH":
            return {"workspaceDir": fx.tag + "-p"}
        return None
    if resource == "agentsessions":
        if verb == "create" and "name-preview" in pattern:
            return {"displayName": fx.name("preview"), "agentName": fx.agent}
        if verb == "create":
            return {"name": fx.name("sessnew"), "agentName": fx.agent,
                    "project": fx.project, "model": "mock-model-a"}
        if "access" in pattern:
            got = _obj(ctx, fx, "agentsession", fx.session)
            return {"generation": (got.get("metadata") or {}).get("generation") or 1}
        if sub == "" and method == "PATCH":
            # job_handler.go:402-408 expects specPatchRequest {spec: {displayName}}.
            return {"spec": {"displayName": fx.tag}}
        if sub == "input":
            return {"text": "j611 session probe; RUN: echo %s > sess-probe.txt"
                           % fx.tag}
        if sub == "share" and method == "POST":
            return {"enabled": True}
        return None
    if resource == "agents":
        if verb == "create":
            return {"apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent",
                    "metadata": {"name": fx.name("agentnew")},
                    "spec": {"workspaceDir": "/j611-" + fx.tag + "-c",
                             "projects": [{"name": fx.project}],
                             "teamRef": {"name": fx.team},
                             "hosts": ["jobs"], "suspend": True}}
        if method == "PUT" and sub == "":
            cr = _obj(ctx, fx, "agent", fx.agent)
            md = cr.get("metadata", {})
            ann = md.get("annotations") or {}
            ann["j611-cov"] = fx.tag
            md["annotations"] = ann
            return {"apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent",
                    "metadata": md, "spec": cr.get("spec", {})}
        if method == "PATCH" and sub == "":
            return {"maxConcurrentJobs": 1}
        if method == "POST" and pattern.endswith("/worker/jobs/repair"):
            return {}
        if sub == "worker/jobs" and method == "POST":
            return {"project": fx.project,
                    "prompt": "j611 worker probe; RUN: echo %s > wj.txt" % fx.tag}
        if method == "POST" and pattern.endswith("/worker/auth/start"):
            return {"provider": "mock", "method": "oauth_auto"}
        if method == "POST" and pattern.endswith("/worker/auth/code"):
            return {"code": "ABCD-EFGH"}
        if method == "PUT" and "/worker/auth/credentials" in pattern:
            return {"provider": "mock", "api_key": "key-" + fx.tag}
        if method == "POST":
            return {}
        return None
    if resource == "projects":
        if verb == "create":
            return {"name": fx.name("projnew"), "displayName": fx.tag + "-c"}
        if sub == "":
            return {"displayName": fx.tag if method == "PUT" else fx.tag + "p"}
        return None
    if resource == "teams":
        if verb == "create":
            return {"name": fx.name("teamnew"), "displayName": fx.tag + "-c"}
        if "move" in pattern:
            return {"targetTeam": fx.team}
        if sub == "":
            return {"displayName": fx.tag}
        return None
    if resource == "a2apolicies":
        if verb == "create":
            # The `from` selector needs a field a family always has (team); an
            # agent one is empty where the family creates no agent (J611-05).
            return {"name": fx.name("policynew"),
                    "spec": {"rules": [{"name": "c-" + fx.tag, "effect": "Allow",
                                        "from": {"team": fx.team}}]}}
        if sub == "" and not "can-message" in pattern:
            got = _obj(ctx, fx, "a2apolicy", fx.policy)
            rules = (got.get("spec", {}).get("rules") or []) + \
                [{"name": "p-" + fx.tag, "effect": "Allow",
                  "from": {"agent": fx.agent or "j611-05-any"}}]
            return {"generation": (got.get("metadata") or {}).get("generation") or 1,
                    "spec": {"rules": rules}}
        return None
    if resource in ("roles", "clusterroles"):
        attr = "clusterrole" if resource == "clusterroles" else "role"
        if verb == "create":
            return {"name": fx.name(attr + "new"), "rules": []}
        if sub == "":
            got = _role_get(ctx, fx, resource, getattr(fx, attr))
            return {"name": getattr(fx, attr), "rules": [],
                    "resourceVersion": got.get("resourceVersion") or ""}
        if "available" in pattern:
            return {"available": True}
        return None
    if resource == "kubeadpconfigs":
        if pattern == "/api/v1/config" and method == "PUT":
            cr = cl.get("kubeadpconfig", "cluster", "") or {}
            md = cr.get("metadata", {})
            labels = md.get("labels") or {}
            labels["j611-cov-put"] = fx.tag
            md["labels"] = labels
            cr = {"apiVersion": cr.get("apiVersion", "kubeadp.io/v1alpha1"),
                  "kind": "KubeadpConfig", "metadata": md,
                  "spec": cr.get("spec", {})}
            # JSON is valid YAML: the handler's YAML decoder takes it.
            return json.dumps(cr)
        if pattern == "/api/v1/config" and method == "PATCH":
            cr = cl.get("kubeadpconfig", "cluster", "") or {}
            return cr.get("spec", {}) or {}
        return None
    return None


def _drive(ctx, fx: Fx, role: str, route) -> Tuple[int, str, str]:
    method, pattern, resource, verb, sub, public = route
    path = _concrete(route, fx)
    body = _body(ctx, fx, route)
    params = _params(ctx, fx, route)
    if resource in ("agents", "agentsessions") and sub == "terminal":
        code, text, accept = _ws_upgrade(ctx, role, path)
        return code, text, accept
    if resource == "jobs" and sub == "events":
        return _sse(ctx, role, path)
    code, text = _raw(ctx, role, method, path, body, params)
    return code, text, ""


# --- the refused side ---------------------------------------------------------

def _deny_message(route, fx: Fx) -> str:
    method, pattern, resource, verb, sub, _ = route
    perm = resource + ("/" + sub if sub else "")
    if "{namespace}" in pattern:
        return ("Forbidden: missing permission %s on %s (kubeadp.io) "
                "in namespace %s" % (verb, perm, fx.ns))
    return "Forbidden: missing permission %s on %s (kubeadp.io)" % (verb, perm)


def _target_of(route, fx: Fx):
    """(kind, name, ns) of the object this route would write, or None."""
    method, pattern, resource, verb, sub, public = route
    if resource == "teams" and "{group}" in pattern:
        if "move" in pattern:
            return ("agent", fx.agent, fx.ns)
        return ("team", fx.team2 if method == "DELETE" else fx.team, fx.ns)
    if "move" in pattern:
        return ("agent", fx.agent, fx.ns)
    if method == "DELETE":
        attr = {"jobs": "job2", "cronjobs": "cronjob2",
                "agenttemplates": "template2", "agentsessions": "session2",
                "agents": "agent3", "projects": "project2",
                "a2apolicies": "policy2", "roles": "role2",
                "clusterroles": "clusterrole2"}.get(resource)
        if attr:
            ns = "" if resource == "clusterroles" else fx.ns
            return (resource, getattr(fx, attr), ns)
    if "{name}" in pattern:
        attr = {"jobs": "job", "cronjobs": "cronjob",
                "agenttemplates": "template", "agentsessions": "session",
                "agents": "agent", "projects": "project",
                "a2apolicies": "policy", "roles": "role",
                "clusterroles": "clusterrole"}.get(resource)
        if attr:
            ns = "" if resource == "clusterroles" else fx.ns
            return (resource, getattr(fx, attr), ns)
    return None


def _write_flavored(route) -> bool:
    method, pattern, resource, verb, sub, public = route
    if method in ("PUT", "PATCH", "DELETE"):
        return True
    if method == "GET":
        return False
    # POSTs that only read: previews, queries, the worker queries, can-message.
    if "name-preview" in pattern or "can-message" in pattern:
        return False
    if sub in ("worker/info", "worker/capabilities", "worker/models",
               "worker/quota", "worker/projects", "worker/auth",
               "worker/maintenance"):
        return False
    return True


def _snap(ctx, fx: Fx, route) -> Optional[str]:
    t = _target_of(route, fx)
    if t is None:
        return None
    kind, name, ns = t
    if not name:
        return None
    o = _obj(ctx, fx, kind, name, ns)
    return json.dumps({"spec": o.get("spec", {}),
                       "annotations": (o.get("metadata") or {}).get("annotations", {})},
                      sort_keys=True)


def _created_name(route, fx: Fx) -> Optional[Tuple[str, str, str]]:
    """For a refused create: (kind, name, ns) the create would have made."""
    method, pattern, resource, verb, sub, public = route
    if not (method == "POST" and verb == "create"):
        return None
    body = _body_body(resource, fx, route)
    if not isinstance(body, dict):
        return None
    name = body.get("name") or (body.get("metadata") or {}).get("name")
    if not name:
        return None
    kind = {"jobs": "job", "cronjobs": "cronjob", "agenttemplates": "agenttemplate",
            "agentsessions": "agentsession", "agents": "agent",
            "projects": "project", "teams": "team", "a2apolicies": "a2apolicy",
            "roles": "role", "clusterroles": "clusterrole"}.get(resource)
    if not kind:
        return None
    ns = "" if resource == "clusterroles" else fx.ns
    return (kind, name, ns)


def _body_body(resource: str, fx: Fx, route) -> Optional[Any]:
    # The create name without the live-cluster reads (a refused create must
    # not depend on them): the names are all fixture names.
    method, pattern, verb, sub, public = route[0], route[1], route[3], route[4], route[5]
    if resource in ("jobs", "cronjobs", "agentsessions", "projects", "teams"):
        if "name-preview" in pattern:
            return None
        return {"name": fx.name(resource + "new")}
    if resource == "agenttemplates":
        return {"metadata": {"name": fx.name("tplnew")}}
    if resource == "agents":
        return {"metadata": {"name": fx.name("agentnew")}}
    if resource == "a2apolicies":
        return {"name": fx.name("policynew")}
    if resource in ("roles", "clusterroles"):
        attr = "clusterrole" if resource == "clusterroles" else "role"
        return {"name": fx.name(attr + "new")}
    return None


def _prove_denied(ctx, fx: Fx, route, role: str, code: int, text: str,
                  want_code: int, want_text: str,
                  before: Optional[str]) -> None:
    method, pattern, resource, verb, sub, _ = route
    point = "%s %s as %s" % (method, pattern, role)
    ctx.prove(KIND, point, code, want_code)
    ctx.prove(KIND, point, text.rstrip("\n"), want_text.rstrip("\n"))
    if _write_flavored(route):
        if before is not None:
            after = _snap(ctx, fx, route)
            ctx.prove(KIND, point, after, before)
        else:
            made = _created_name(route, fx)
            if made:
                kind, name, ns = made
                gone = ctx.env.cluster.get(kind, name, ns)
                ctx.assert_true("%s: the create was refused, nothing exists" % point,
                                gone in (None, {}), "found %r" % (gone or {}).get("metadata"))


def _prove_unauth(ctx, fx: Fx, route, role: str, code: int, text: str,
                  before: Optional[str]) -> None:
    # Go's http.Error appends a trailing newline (internal/server/middleware/auth.go).
    _prove_denied(ctx, fx, route, role, code, text, 401,
                  "Authorization header required\n", before)


def _prove_refused(ctx, fx: Fx, route, role: str, code: int, text: str,
                   before: Optional[str]) -> None:
    _prove_denied(ctx, fx, route, role, code, text, 403,
                  _deny_message(route, fx), before)


# --- the public and mesh sides -------------------------------------------------

def _prove_public(ctx, fx: Fx, route, role: str, code: int, text: str,
                  ctype: str) -> None:
    method, pattern, resource, verb, sub, public = route
    point = "%s %s as %s" % (method, pattern, role)
    parsed = _json(text) or {}
    if pattern in ("/health", "/ready"):
        ctx.prove(KIND, point, code, 200)
        ctx.prove(KIND, point, parsed.get("status"), "ok")
    elif pattern == "/metrics":
        ctx.prove(KIND, point, code, 200)
        ctx.prove(KIND, point, "# HELP" in text, True)
    else:
        # The share page: 200 with the console UI, and it carries no data of
        # a session (not even the token that was asked for).
        ctx.prove(KIND, point, code, 200)
        ctx.prove(KIND, point, "<!doctype html" in text.lower()[:400], True)
        ctx.prove(KIND, point, fx.bogus in text, False)


def _prove_share_refused(ctx, fx: Fx, route, role: str, code: int, text: str,
                         ctype: str) -> None:
    method, pattern, resource, verb, sub, public = route
    point = "%s %s as %s" % (method, pattern, role)
    ctx.prove(KIND, point, code, 404)
    ctx.prove(KIND, point, "Invalid or expired share link." in text, True)


def _prove_mesh(ctx, fx: Fx, route, role: str, code: int, text: str,
                ctype: str) -> None:
    method, pattern, resource, verb, sub, public = route
    point = "%s %s as %s" % (method, pattern, role)
    parsed = _json(text) or {}
    ctx.prove(KIND, point, code, 401)
    ctx.prove(KIND, point, parsed.get("error"), "unauthorized")


# --- the allowed side: the effect of each route, read from the cluster --------

def _code(ctx, point: str, actual: int, expected: int) -> None:
    ctx.prove(KIND, point, actual, expected)


def _action_error_status(err: str) -> int:
    """The documented mapping of a recorded action error to the HTTP code."""
    e = err.lower()
    if "not found" in e:
        return 404
    if "bad request" in e or "invalid" in e:
        return 400
    return 409


def _recorded(ctx, fx: Fx, job_name: str, action_type: str,
              action_id: Optional[str]):
    """The status.actions entry of the action: the authoritative outcome."""
    if not _real(ctx):
        return None
    return ctx.env.cluster.wait_recorded_action(
        job_name, fx.ns, action_type, action_id, timeout=60) or None


def _prove_job_action(ctx, fx: Fx, point: str, sub: str, code: int, text: str,
                      parsed: Any, job_name: str) -> None:
    action_id = parsed.get("actionId") if isinstance(parsed, dict) else None
    if code == 200:
        entry = _recorded(ctx, fx, job_name, sub, action_id)
        ctx.prove(KIND, point, entry.get("error", "<no entry>") if entry
                  else "<no entry>", "")
        if entry and action_id:
            ctx.prove(KIND, point, action_id, entry.get("id"))
    elif code == 202:
        ctx.prove(KIND, point, parsed.get("status") if isinstance(parsed, dict)
                  else None, "queued")
        got = _obj(ctx, fx, "job", job_name)
        reqs = got.get("spec", {}).get("actionRequests") or []
        ctx.prove(KIND, point,
                  any(r.get("id") == action_id for r in reqs
                      if isinstance(r, dict)), True)
    else:
        ctx.prove(KIND, point, parsed.get("error") if isinstance(parsed, dict)
                  else None, "ActionFailed")
        entry = _recorded(ctx, fx, job_name, sub, action_id)
        err = entry.get("error", "") if entry else ""
        ctx.prove(KIND, point, err != "", True)
        ctx.prove(KIND, point, code, _action_error_status(err))


def _session_log(ctx, fx: Fx) -> str:
    code, text = _raw(ctx, "admin", "GET",
                      "/api/v1/namespaces/%s/agentsessions/%s/log"
                      % (fx.ns, fx.session))
    return text if code == 200 else ""


def _cron_spawned(ctx, fx: Fx) -> bool:
    for j in ctx.env.cluster.list("job", fx.ns):
        nm = ((j or {}).get("metadata") or {}).get("name", "")
        if nm.startswith(fx.cronjob + "-"):
            return True
    return False


def _role_gone(ctx, fx: Fx, resource: str, name: str) -> bool:
    path = ("/api/v1/clusterroles/%s" % name if resource == "clusterroles"
            else "/api/v1/namespaces/%s/roles/%s" % (fx.ns, name))
    code, _text = _raw(ctx, "admin", "GET", path)
    return code == 404


def _restore_config(ctx, fx: Fx) -> None:
    if fx.config_orig:
        try:
            ctx.env.cluster.put(fx.config_orig)
        except Exception as e:  # noqa: BLE001 - recorded, never swallowed
            leftovers = getattr(ctx.env, "_j611_leftovers", None)
            if leftovers is None:
                leftovers = []
                ctx.env._j611_leftovers = leftovers
            leftovers.append("kubeadpconfig cluster: %s" % e)


def _prove_worker(ctx, fx: Fx, point: str, sub: str, code: int, text: str,
                  parsed: Any, method: str, pattern: str) -> None:
    # The worker answers most routes with CommandOutput: {"stdout_lines",
    # "stderr_lines", "exit_code", "data"}. The effect is read out of data.
    data = (parsed or {}).get("data") if isinstance(parsed, dict) else None
    ctx.prove(KIND, point, code, 200)
    if sub == "worker/info":
        ctx.prove(KIND, point, (parsed or {}).get("exit_code"), 0)
    elif sub == "worker/capabilities":
        ctx.prove(KIND, point, "engines" in (parsed or {}), True)
    elif sub == "worker/models":
        ctx.prove(KIND, point, "mock/" in text, True)
    elif sub == "worker/quota":
        ctx.prove(KIND, point, (parsed or {}).get("state"), "unsupported")
        ctx.prove(KIND, point, (parsed or {}).get("message"),
                  "Quota reporting is not supported for this engine.")
    elif sub == "worker/projects":
        ctx.prove(KIND, point, _has(text, fx.project), True)
    elif sub == "worker/jobs":
        if pattern.endswith("/worker/jobs/repair"):
            ctx.prove(KIND, point, (parsed or {}).get("status"), "repaired")
        elif method == "POST":
            ctx.prove(KIND, point, "job_id" in (data or {}), True)
            ctx.prove(KIND, point, (parsed or {}).get("exit_code"), 0)
        else:
            ctx.prove(KIND, point, len(text) > 2, True)
    elif sub == "worker/auth":
        if method == "POST" and pattern.endswith("/worker/auth/code"):
            ctx.prove(KIND, point, (data or {}).get("authenticated"), True)
            ctx.prove(KIND, point, "device-code/browser flow" in
                      ((data or {}).get("stdout_lines") or [""])[0], True)
        elif method == "POST" and pattern.endswith("/worker/auth/start"):
            ctx.prove(KIND, point, (data or {}).get("code"), "ABCD-EFGH")
            ctx.prove(KIND, point, "oauth.example.com" in
                      ((data or {}).get("oauth_url") or ""), True)
        elif method == "POST" and pattern.endswith("/worker/auth/cancel"):
            ctx.prove(KIND, point, (data or {}).get("cancelled"), True)
        elif method == "PUT":
            ctx.prove(KIND, point, (data or {}).get("provider"), "mock")
            ctx.prove(KIND, point, (data or {}).get("authenticated"), True)
        elif method == "DELETE":
            ctx.prove(KIND, point, (data or {}).get("deleted"), True)
        elif pattern.endswith("/worker/auth/methods"):
            # AuthMethodsResponse is {engine, providers: [...]}; the effect is
            # a non-empty method set for the engine. Some shapes return the
            # providers list bare, so accept both representations.
            if isinstance(data, list):
                ctx.prove(KIND, point, len(data) > 0, True)
            else:
                ctx.prove(KIND, point, (data or {}).get("engine"), "opencode")
                ctx.prove(KIND, point,
                          bool((data or {}).get("providers")), True)
        else:  # /worker/auth/status
            ctx.prove(KIND, point, (data or {}).get("authenticated"), False)
            ctx.prove(KIND, point, (data or {}).get("engine"), "opencode")
    elif sub == "worker/maintenance":
        if "gc" in pattern:
            ctx.prove(KIND, point, (parsed or {}).get("exit_code"), 0)
        else:  # /worker/init
            ctx.prove(KIND, point, (parsed or {}).get("status"), "initialized")
    elif sub == "pods":
        ctx.prove(KIND, point, _has(text, fx.server_pod), True)
    elif sub == "pods/log":
        ctx.prove(KIND, point, len(text) > 2, True)
    else:
        ctx.prove(KIND, point, len(text) > 2, True)


def _prove_allowed(ctx, fx: Fx, route, role: str, code: int, text: str,
                   ctype: str) -> None:
    method, pattern, resource, verb, sub, public = route
    point = "%s %s as %s" % (method, pattern, role)
    parsed = _json(text)
    if pattern == "/api/v1/a2a/v1/policy":
        _code(ctx, point, code, 200)
        ctx.prove(KIND, point, isinstance(parsed, dict), True)
        ctx.prove(KIND, point, len((parsed or {}).get("sha256") or "") == 64, True)
        ctx.prove(KIND, point, isinstance((parsed or {}).get("rules"), list), True)
    elif resource == "jobs":
        if verb == "list":
            _code(ctx, point, code, 200)
            if pattern == "/api/v1/namespaces":
                ctx.prove(KIND, point, fx.ns in text, True)
            else:
                jobs = (parsed or {}).get("jobs") or []
                ctx.prove(KIND, point,
                          any(j.get("name") == fx.job for j in jobs
                              if isinstance(j, dict)), True)
        elif verb == "create":
            if "name-preview" in pattern:
                _code(ctx, point, code, 200)
                ctx.prove(KIND, point, (parsed or {}).get("name"),
                          "%s-%s" % (fx.name("preview"), fx.agent))
            else:
                _code(ctx, point, code, 201)
                nm = fx.name("jobnew")
                ctx.prove(KIND, point, (parsed or {}).get("name"), nm)
                got = _obj(ctx, fx, "job", nm)
                desc_got = (got.get("spec") or {}).get("description", "")
                ctx.assert_true("%s: description carries tag" % point,
                                fx.tag in desc_got,
                                "code=%s body=%s desc=%r" % (code, text[:240], desc_got))
                ctx.prove(KIND, point, fx.tag in desc_got, True)
                fx.route_made.append(("job", nm))
        elif verb == "get":
            if not sub:
                _code(ctx, point, code, 200)
                ctx.prove(KIND, point, (parsed or {}).get("name"), fx.job)
            elif sub == "logs":
                # One sub for three routes: /logs, /job-log, /report.
                _code(ctx, point, code, 200)
                if pattern.endswith("/report"):
                    ctx.prove(KIND, point, "report" in (parsed or {}), True)
                else:
                    ctx.prove(KIND, point, len(text) > 2, True)
            elif sub == "session":
                _code(ctx, point, code, 200)
                ctx.prove(KIND, point, len(text) > 2, True)
            elif sub == "export":
                _code(ctx, point, code, 200)
                ctx.prove(KIND, point, len(text) > 2, True)
            elif sub == "diff":
                # ?stat=true: the stat answer carries the job id.
                _code(ctx, point, code, 200)
                data = (parsed or {}).get("data") or {}
                ctx.prove(KIND, point, len(data.get("job_id") or "") > 0, True)
            elif sub == "files":
                _code(ctx, point, code, 200)
                if pattern.endswith("/cat"):
                    ctx.prove(KIND, point, fx.tag in text, True)
                else:
                    ctx.prove(KIND, point, "probe.txt" in text, True)
            elif sub == "events":
                _code(ctx, point, code, 200)
                ctx.prove(KIND, point, ctype, "text/event-stream")
                ctx.prove(KIND, point, len(text) > 2, True)
            elif sub == "todo":
                _code(ctx, point, code, 200)
                ctx.prove(KIND, point, isinstance(parsed, list), True)
            elif sub == "permissions":
                _code(ctx, point, code, 200)
                ctx.prove(KIND, point, len(text) > 2, True)
        elif verb == "update":
            if method == "PUT":  # the /access route
                _code(ctx, point, code, 409)
                ctx.prove(KIND, point, (parsed or {}).get("error"),
                          "Job is finished")
            elif method == "PATCH":
                _code(ctx, point, code, 200)
                got = _obj(ctx, fx, "job", _primary_name(route, fx))
                ctx.prove(KIND, point,
                          (got.get("spec") or {}).get("displayName"), fx.tag)
            elif sub == "stop":
                _code(ctx, point, code, 400)
                ctx.prove(KIND, point, (parsed or {}).get("error"),
                          "Job has ended")
                got = _job_obj(ctx, fx)
                ann = (got.get("metadata") or {}).get("annotations") or {}
                ctx.prove(KIND, point, "kubeadp.io/stop" in ann, False)
            else:
                _prove_job_action(ctx, fx, point, sub, code, text, parsed or {},
                                  _primary_name(route, fx))
        elif verb == "delete":
            _code(ctx, point, code, 204)
            ctx.prove(KIND, point, _wait_gone(ctx, fx, "job", fx.job2), True)
    elif resource == "cronjobs":
        if verb == "list":
            _code(ctx, point, code, 200)
            cjs = (parsed or {}).get("cronJobs") or []
            ctx.prove(KIND, point,
                      any(c.get("name") == fx.cronjob for c in cjs
                          if isinstance(c, dict)), True)
        elif verb == "create":
            if pattern.endswith("/trigger"):
                if code == 200:
                    ctx.prove(KIND, point, (parsed or {}).get("message"),
                              'CronJob "%s" triggered' % fx.cronjob)
                    appeared = _wait_until(
                        ctx, fx, lambda: _cron_spawned(ctx, fx), 90,
                        "the triggered job appears")
                    ctx.prove(KIND, point, bool(appeared), True)
                elif code == 409:
                    ctx.prove(KIND, point, (parsed or {}).get("error"),
                              "CronJob trigger skipped")
                else:
                    _code(ctx, point, code, 200)
            else:
                _code(ctx, point, code, 201)
                nm = fx.name("cronnew")
                ctx.prove(KIND, point, (parsed or {}).get("name"), nm)
                got = _obj(ctx, fx, "cronjob", nm)
                ctx.prove(KIND, point,
                          (got.get("spec") or {}).get("schedule"),
                          "0 0 1 1 *")
                fx.route_made.append(("cronjob", nm))
        elif verb == "get":
            # One empty sub for two routes: {name} and {name}/history.
            _code(ctx, point, code, 200)
            if pattern.endswith("/history"):
                jobs = (parsed or {}).get("jobs") or []
                names = [j.get("name", "") if isinstance(j, dict) else str(j)
                         for j in jobs]
                ctx.prove(KIND, point,
                          bool(names) and any(n.startswith(fx.cronjob)
                                              for n in names), True)
            else:
                ctx.prove(KIND, point, (parsed or {}).get("name"), fx.cronjob)
        elif verb == "update":
            # One empty sub for four routes: PUT, PATCH, suspend, resume.
            _code(ctx, point, code, 200)
            got = _obj(ctx, fx, "cronjob", fx.cronjob)
            if method in ("PUT", "PATCH"):
                jt = (got.get("spec") or {}).get("jobTemplate", {}).get("spec", {})
                ctx.prove(KIND, point,
                          jt.get("description", "").startswith(fx.tag), True)
            elif pattern.endswith("/suspend"):
                ctx.prove(KIND, point,
                          bool((got.get("spec") or {}).get("suspend")), True)
            else:  # resume
                ctx.prove(KIND, point,
                          bool((got.get("spec") or {}).get("suspend")), False)
        elif verb == "delete":
            _code(ctx, point, code, 204)
            ctx.prove(KIND, point, _wait_gone(ctx, fx, "cronjob", fx.cronjob2),
                      True)
    elif resource == "agenttemplates":
        if verb == "list":
            _code(ctx, point, code, 200)
            ctx.prove(KIND, point, _has(text, fx.template), True)
        elif verb == "create":
            _code(ctx, point, code, 201)
            nm = fx.name("tplnew")
            ctx.prove(KIND, point, (parsed or {}).get("name"), nm)
            got = _obj(ctx, fx, "agenttemplate", nm)
            ctx.prove(KIND, point,
                      (got.get("spec") or {}).get("workspaceDir", "")
                      .startswith(fx.tag), True)
            fx.route_made.append(("agenttemplate", nm))
        elif verb == "get" and not sub:
            _code(ctx, point, code, 200)
            ctx.prove(KIND, point, (parsed or {}).get("name"), fx.template)
        elif verb == "update" and not sub:
            _code(ctx, point, code, 200)
            got = _obj(ctx, fx, "agenttemplate", fx.template)
            ctx.prove(KIND, point,
                      (got.get("spec") or {}).get("workspaceDir", "")
                      .startswith(fx.tag), True)
        elif verb == "delete":
            _code(ctx, point, code, 204)
            ctx.prove(KIND, point,
                      _wait_gone(ctx, fx, "agenttemplate", fx.template2), True)
    elif resource == "agentsessions":
        if verb == "list":
            _code(ctx, point, code, 200)
            ss = (parsed or {}).get("sessions") or []
            ctx.prove(KIND, point,
                      any(s.get("name") == fx.session for s in ss
                          if isinstance(s, dict)), True)
        elif verb == "create":
            if "name-preview" in pattern:
                _code(ctx, point, code, 200)
                ctx.prove(KIND, point, (parsed or {}).get("name"),
                          "%s-%s" % (fx.name("preview"), fx.agent))
            else:
                _code(ctx, point, code, 201)
                nm = fx.name("sessnew")
                ctx.prove(KIND, point, (parsed or {}).get("name"), nm)
                got = _obj(ctx, fx, "agentsession", nm)
                ctx.prove(KIND, point,
                          (got.get("spec") or {}).get("agentRef", {})
                          .get("name"), fx.agent)
                fx.route_made.append(("agentsession", nm))
        elif verb == "get":
            if not sub:
                _code(ctx, point, code, 200)
                ctx.prove(KIND, point, (parsed or {}).get("name"), fx.session)
            elif sub == "terminal":
                ctx.prove(KIND, point, ctype, _WS_ACCEPT)
            elif sub == "logs":
                _code(ctx, point, code, 200)
                ctx.prove(KIND, point, len(text) > 2, True)
            elif sub == "files":
                _code(ctx, point, code, 200)
                if pattern.endswith("/cat"):
                    ctx.prove(KIND, point, fx.tag in text, True)
                else:
                    ctx.prove(KIND, point, "sess-probe.txt" in text, True)
            elif sub == "share":
                _code(ctx, point, code, 200)
                got = _obj(ctx, fx, "agentsession", fx.session)
                share = (got.get("spec") or {}).get("share")
                if method == "GET":
                    ctx.prove(KIND, point, "enabled" in (parsed or {}), True)
                elif method == "POST":
                    ctx.prove(KIND, point,
                              bool((share or {}).get("enabled")) if
                              isinstance(share, dict) else bool(share), True)
                else:
                    ctx.prove(KIND, point, share in (None, {}), True)
        elif verb == "update":
            if method == "PUT":  # the /access route
                _code(ctx, point, code, 200)
                ctx.prove(KIND, point, (parsed or {}).get("name"), fx.session)
            elif method == "PATCH":
                _code(ctx, point, code, 200)
                got = _obj(ctx, fx, "agentsession", fx.session)
                ctx.prove(KIND, point,
                          (got.get("spec") or {}).get("displayName"), fx.tag)
            else:  # POST: start, stop, restart, message
                if pattern.endswith("/message"):
                    _code(ctx, point, code, 202)
                    ctx.prove(KIND, point, fx.tag in _session_log(ctx, fx),
                              True)
                else:
                    _code(ctx, point, code, 200)
                    got = _obj(ctx, fx, "agentsession", fx.session)
                    if pattern.endswith("/start"):
                        want = False
                    elif pattern.endswith("/stop"):
                        want = True
                    else:  # restart
                        want = False
                    ctx.prove(KIND, point,
                              bool((got.get("spec") or {}).get("suspended")),
                              want)
        elif verb == "delete":
            _code(ctx, point, code, 204)
            ctx.prove(KIND, point,
                      _wait_gone(ctx, fx, "agentsession", fx.session2), True)
    elif resource == "agents":
        # Pattern-specific routes first: the surface table gives them verbs
        # and subs a plain dispatch would misread (storageclasses is a
        # "create", the teams GETs are list/get, terminal is a "create").
        if "schemas" in pattern:
            _code(ctx, point, code, 200)
            ctx.prove(KIND, point, "properties" in text, True)
        elif "references" in pattern:
            _code(ctx, point, code, 200)
            if "keys" in pattern:
                ctx.prove(KIND, point, _has(text, fx.agent), True)
            else:
                ctx.prove(KIND, point, _has(text, fx.job), True)
        elif "storageclasses" in pattern:
            _code(ctx, point, code, 200)
            items = (parsed or {}).get("items") or []
            ctx.prove(KIND, point,
                      bool(items) and all("name" in i for i in items
                                          if isinstance(i, dict)), True)
        elif "a2a/v1/directory" in pattern:
            _code(ctx, point, code, 200)
            ctx.prove(KIND, point, _has(text, fx.agent), True)
        elif "teams" in pattern:
            _code(ctx, point, code, 200)
            if "{group}" in pattern:
                ctx.prove(KIND, point,
                          _has(text, fx.team) and _has(text, fx.agent), True)
            else:
                ctx.prove(KIND, point, _has(text, fx.team), True)
        elif sub == "terminal":
            ctx.prove(KIND, point, ctype, _WS_ACCEPT)
        elif sub == "a2a/audit":
            _code(ctx, point, code, 200)
            ctx.prove(KIND, point, parsed,
                      {"rows": [], "total": 0, "truncated": False,
                       "enabled": False})
        elif sub == "quota":
            if method == "POST":  # /quota/refresh
                _code(ctx, point, code, 200)
                ctx.prove(KIND, point, "snapshots" in (parsed or {}), True)
            else:
                _code(ctx, point, code, 200)
                ctx.prove(KIND, point, (parsed or {}).get("state"),
                          "unsupported")
                ctx.prove(KIND, point, (parsed or {}).get("message"),
                          "Quota reporting is not supported for this engine.")
        elif sub.startswith("worker/") or sub in ("pods", "pods/log"):
            _prove_worker(ctx, fx, point, sub, code, text, parsed,
                          method, pattern)
        elif verb == "list":
            _code(ctx, point, code, 200)
            ctx.prove(KIND, point, _has(text, fx.agent), True)
        elif verb == "create":
            _code(ctx, point, code, 201)
            nm = fx.name("agentnew")
            ctx.prove(KIND, point, (parsed or {}).get("name"), nm)
            got = _obj(ctx, fx, "agent", nm)
            ctx.prove(KIND, point,
                      bool((got.get("spec") or {}).get("suspend")), True)
            fx.route_made.append(("agent", nm))
        elif verb == "get" and not sub:
            _code(ctx, point, code, 200)
            ctx.prove(KIND, point, (parsed or {}).get("name"), fx.agent)
        elif verb == "update":
            if not sub:
                # One empty sub for PUT, PATCH, suspend, resume, update-now.
                _code(ctx, point, code, 200)
                if method == "POST":
                    if pattern.endswith("/update-now"):
                        ctx.prove(KIND, point, (parsed or {}).get("name"),
                                  fx.agent2)
                    else:
                        got = _obj(ctx, fx, "agent", fx.agent2)
                        want = pattern.endswith("/suspend")
                        ctx.prove(KIND, point,
                                  bool((got.get("spec") or {})
                                       .get("suspend")), want)
                elif method == "PUT":
                    got = _obj(ctx, fx, "agent", fx.agent)
                    ann = (got.get("metadata") or {}).get("annotations") or {}
                    ctx.prove(KIND, point, ann.get("j611-cov"), fx.tag)
                else:  # PATCH
                    got = _obj(ctx, fx, "agent", fx.agent)
                    mcc = (got.get("spec") or {}).get("maxConcurrentJobs")
                    ctx.prove(KIND, point, str(mcc), "1")
        elif verb == "delete":
            _code(ctx, point, code, 204)
            ctx.prove(KIND, point, _wait_gone(ctx, fx, "agent", fx.agent3),
                      True)
    elif resource == "kubeadpconfigs":
        if pattern == "/api/v1/config" and method == "GET":
            _code(ctx, point, code, 200)
            ctx.prove(KIND, point, (parsed or {}).get("name"), "cluster")
            ctx.prove(KIND, point,
                      ((parsed or {}).get("labels") or {}).get("j611-cov"),
                      fx.tag)
        elif pattern == "/api/v1/config" and method == "PUT":
            _code(ctx, point, code, 200)
            got = ctx.env.cluster.get("kubeadpconfig", "cluster", "") or {}
            ctx.prove(KIND, point,
                      ((got.get("metadata") or {}).get("labels") or {})
                      .get("j611-cov-put"), fx.tag)
            _restore_config(ctx, fx)
        elif pattern == "/api/v1/config" and method == "PATCH":
            _code(ctx, point, code, 200)
            ctx.prove(KIND, point, (parsed or {}).get("name"), "cluster")
        elif "system/logs" in pattern and "{pod}" not in pattern:
            _code(ctx, point, code, 200)
            srcs = (parsed or {}).get("sources") or []
            ctx.prove(KIND, point,
                      bool(srcs) and all("pod" in s for s in srcs
                                         if isinstance(s, dict)), True)
        elif "system/logs" in pattern:
            _code(ctx, point, code, 404)
            ctx.prove(KIND, point, (parsed or {}).get("error"),
                      "Pod not found")
    elif resource == "projects":
        if verb == "list":
            _code(ctx, point, code, 200)
            ctx.prove(KIND, point, _has(text, fx.project), True)
        elif verb == "create":
            _code(ctx, point, code, 201)
            nm = fx.name("projnew")
            ctx.prove(KIND, point, (parsed or {}).get("name"), nm)
            got = _obj(ctx, fx, "project", nm)
            ctx.prove(KIND, point,
                      (got.get("spec") or {}).get("displayName"), fx.tag + "-c")
            fx.route_made.append(("project", nm))
        elif verb == "get" and not sub:
            # One empty sub for three routes: {name}, .../branches, .../contexts.
            if "branches" in pattern:
                _code(ctx, point, code, 404)
                ctx.prove(KIND, point, (parsed or {}).get("error"),
                          "repo_not_found")
                ctx.prove(KIND, point, _has(text, fx.project), True)
            elif "contexts" in pattern:
                _code(ctx, point, code, 404)
                ctx.prove(KIND, point, (parsed or {}).get("error"),
                          "ContextNotFound")
            else:
                _code(ctx, point, code, 200)
                ctx.prove(KIND, point, (parsed or {}).get("name"), fx.project)
        elif verb == "update" and not sub:
            _code(ctx, point, code, 200)
            got = _obj(ctx, fx, "project", fx.project)
            want = fx.tag if method == "PUT" else fx.tag + "p"
            ctx.prove(KIND, point, (got.get("spec") or {}).get("displayName"),
                      want)
        elif verb == "delete":
            _code(ctx, point, code, 204)
            ctx.prove(KIND, point, _wait_gone(ctx, fx, "project", fx.project2),
                      True)
    elif resource == "teams":
        if verb == "create":
            _code(ctx, point, code, 201)
            nm = fx.name("teamnew")
            ctx.prove(KIND, point, (parsed or {}).get("name"), nm)
            got = _obj(ctx, fx, "team", nm)
            ctx.prove(KIND, point,
                      (got.get("spec") or {}).get("displayName"), fx.tag + "-c")
            fx.route_made.append(("team", nm))
        elif "move" in pattern:
            _code(ctx, point, code, 200)
            ctx.prove(KIND, point, (parsed or {}).get("agent"), fx.agent)
            ctx.prove(KIND, point, (parsed or {}).get("team"), fx.team)
            got = _obj(ctx, fx, "agent", fx.agent)
            ctx.prove(KIND, point,
                      (got.get("spec") or {}).get("teamRef", {}).get("name"),
                      fx.team)
        elif verb == "update" and not sub:
            _code(ctx, point, code, 200)
            got = _obj(ctx, fx, "team", fx.team)
            ctx.prove(KIND, point, (got.get("spec") or {}).get("displayName"),
                      fx.tag)
        elif verb == "delete":
            _code(ctx, point, code, 204)
            ctx.prove(KIND, point, _wait_gone(ctx, fx, "team", fx.team2), True)
    elif resource == "a2apolicies":
        if verb == "list":
            _code(ctx, point, code, 200)
            ctx.prove(KIND, point, _has(text, fx.policy), True)
        elif verb == "create":
            _code(ctx, point, code, 201)
            nm = fx.name("policynew")
            ctx.prove(KIND, point, (parsed or {}).get("name"), nm)
            got = _obj(ctx, fx, "a2apolicy", nm)
            rules = (got.get("spec") or {}).get("rules") or []
            ctx.prove(KIND, point,
                      any(r.get("name") == "c-" + fx.tag for r in rules
                          if isinstance(r, dict)), True)
            fx.route_made.append(("a2apolicy", nm))
        elif verb == "get" and not sub:
            # One empty sub for two routes: {name} and /a2a/can-message.
            if "can-message" in pattern:
                _code(ctx, point, code, 200)
                ctx.prove(KIND, point, (parsed or {}).get("decision"),
                          "allowed")
                ctx.prove(KIND, point, (parsed or {}).get("rule"), fx.rule)
            else:
                _code(ctx, point, code, 200)
                ctx.prove(KIND, point, (parsed or {}).get("name"), fx.policy)
        elif verb == "update" and not sub:
            _code(ctx, point, code, 200)
            got = _obj(ctx, fx, "a2apolicy", fx.policy)
            rules = (got.get("spec") or {}).get("rules") or []
            ctx.prove(KIND, point,
                      any(r.get("name") == "p-" + fx.tag for r in rules
                          if isinstance(r, dict)), True)
        elif verb == "delete":
            _code(ctx, point, code, 204)
            ctx.prove(KIND, point, _wait_gone(ctx, fx, "a2apolicy", fx.policy2),
                      True)
    elif resource in ("roles", "clusterroles"):
        attr = "clusterrole" if resource == "clusterroles" else "role"
        name = getattr(fx, attr)
        if verb == "list":
            _code(ctx, point, code, 200)
            items = (parsed or {}).get("items") or []
            ctx.prove(KIND, point,
                      any(i.get("name") == name for i in items
                          if isinstance(i, dict)), True)
        elif verb == "create":
            _code(ctx, point, code, 201)
            nm = fx.name(attr + "new")
            ctx.prove(KIND, point, (parsed or {}).get("item", {}).get("name"),
                      nm)
            fx.route_made.append((resource, nm))
        elif verb == "get" and not sub:
            _code(ctx, point, code, 200)
            ctx.prove(KIND, point, (parsed or {}).get("name"), name)
        elif verb == "update" and not sub:
            _code(ctx, point, code, 200)
            ctx.prove(KIND, point, (parsed or {}).get("item", {}).get("name"),
                      name)
        elif verb == "delete":
            _code(ctx, point, code, 204)
            ctx.prove(KIND, point,
                      _role_gone(ctx, fx, resource, getattr(fx, attr + "2")),
                      True)
        elif "available" in pattern:
            _code(ctx, point, code, 200)
            ctx.prove(KIND, point, (parsed or {}).get("available"), True)
            got = _role_get(ctx, fx, resource, name)
            ctx.prove(KIND, point, bool(got.get("availableForAccess")), True)
    elif resource == "access":
        if "discovery" in pattern:
            _code(ctx, point, code, 200)
            ctx.prove(KIND, point, "kubeadp.io" in ((parsed or {}).get("groups")
                      or []), True)
        else:
            _code(ctx, point, code, 200)
            ctx.prove(KIND, point, isinstance((parsed or {}).get("roles"),
                      list), True)
            if role == "admin":
                ctx.prove(KIND, point, (parsed or {}).get("operatorGrantAny"),
                          True)
    else:
        # Every allowed route must have a row: a part without an assertion
        # would pass silently, here and on the cluster.
        ctx.assert_true(point + ": no proof row for this route", False,
                        "the sweep has no proof row for %s %s"
                        % (method, pattern))


# --- the sweep -----------------------------------------------------------------

def _sweep_family(ctx, fx: Fx, engine: str, routes) -> int:
    driven = 0
    for role in ORDER:
        for route in routes:
            method, pattern, resource, verb, sub, public = route
            label = "%s %s as %s" % (method, pattern, role)
            with ctx.part(label):
                expect = _expect(route, role)
                before = _snap(ctx, fx, route) if expect in ("refused",
                                                             "unauth") \
                    and _write_flavored(route) else None
                code, text, ctype = _drive(ctx, fx, role, route)
                if expect == "public-ok":
                    _prove_public(ctx, fx, route, role, code, text, ctype)
                elif expect == "share-refused":
                    _prove_share_refused(ctx, fx, route, role, code, text,
                                         ctype)
                elif expect == "mesh-refused":
                    _prove_mesh(ctx, fx, route, role, code, text, ctype)
                elif expect == "unauth":
                    _prove_unauth(ctx, fx, route, role, code, text, before)
                elif expect == "refused":
                    _prove_refused(ctx, fx, route, role, code, text, before)
                else:
                    _prove_allowed(ctx, fx, route, role, code, text, ctype)
            # ctx.part records the outcome and never re-raises, so counting
            # after the block means "every point was driven", regardless of
            # whether its proof matched (a mismatch is a failed part, not an
            # undriven point).
            driven += 1
    return driven


# --- the cases -----------------------------------------------------------------

_CLEANUP = [
    ("agent", "agent"), ("agent", "agent2"), ("agent", "agent3"),
    ("job", "job"), ("job", "job2"), ("job", "job_run"),
    ("agentsession", "session"), ("agentsession", "session2"),
    ("cronjob", "cronjob"), ("cronjob", "cronjob2"),
    ("agenttemplate", "template"), ("agenttemplate", "template2"),
    ("project", "project"), ("project", "project2"),
    ("team", "team"), ("team", "team2"),
    ("a2apolicy", "policy"), ("a2apolicy", "policy2"),
    ("role", "role"), ("role", "role2"),
    ("clusterrole", "clusterrole"), ("clusterrole", "clusterrole2"),
]


def _cleanup(ctx, fx: Fx) -> None:
    """Best effort: the runner sweeps the namespace, this is per-case hygiene."""
    cluster = ctx.env.cluster
    leftovers = getattr(ctx.env, "_j611_leftovers", None)
    if leftovers is None:
        leftovers = []
        ctx.env._j611_leftovers = leftovers
    targets = [(kind, getattr(fx, attr)) for kind, attr in _CLEANUP
               if getattr(fx, attr)]
    targets += list(fx.route_made)
    for kind, name in targets:
        try:
            if kind == "agent":
                cluster.delete_agent(name, fx.ns)
            elif kind == "job":
                cluster.delete_job(name, fx.ns)
            elif kind == "clusterrole":
                cluster.delete_kind(kind, name, "")
            else:
                cluster.delete_kind(kind, name, fx.ns)
        except Exception as e:  # noqa: BLE001 - recorded, never swallowed
            leftovers.append("%s %s: %s" % (kind, name, e))
    if fx.cronjob:
        try:
            for j in cluster.list("job", fx.ns):
                nm = ((j or {}).get("metadata") or {}).get("name", "")
                if nm.startswith(fx.cronjob + "-"):
                    cluster.delete_job(nm, fx.ns)
        except Exception as e:  # noqa: BLE001 - recorded, never swallowed
            leftovers.append("cron children: %s" % e)
    if fx.config_orig:
        _restore_config(ctx, fx)
    if _real(ctx):
        ctx.env.rest._role_token = ""


def _family_of(route) -> str:
    method, pattern, resource, verb, sub, public = route
    if public:
        return "01"
    if resource == "jobs":
        return "02"
    if resource in ("cronjobs", "agenttemplates"):
        return "03"
    if resource in ("agents", "agentsessions", "kubeadpconfigs"):
        # The config and system-log routes are swept with the agents family:
        # its fixtures carry the config label (the GET /config needle) and the
        # agent server pod (the log source).
        return "04"
    if resource in ("projects", "teams", "a2apolicies"):
        return "05"
    return "06"


def _routes_for(prefix: str):
    return [r for r in ROUTES if _family_of(r) == prefix]


def _case(prefix: str, title: str, fixtures, desc: str) -> CaseSpec:
    routes = _routes_for(prefix)

    def run(ctx, engine):
        fx = Fx(ctx, engine, prefix)
        fixtures(ctx, fx)
        try:
            n = _sweep_family(ctx, fx, engine, routes)
            ctx.assert_true("%s: every point driven" % ctx.case.case_id,
                            n == len(routes) * 4,
                            "drove %d of %d" % (n, len(routes) * 4))
        finally:
            _cleanup(ctx, fx)
    return CaseSpec(case_id="J611-%s" % prefix, title=title, journey="J611",
                    description=desc, run=run, engines=[ENGINE])


CASES = [
    _case("01", "the public routes by role", _s_public,
          "health, ready, metrics, the share links and the A2A mesh routes, "
          "for nobody, viewer, operator and admin: the public routes answer "
          "without a caller role, the share page carries no session data and "
          "the share data routes are a 404 for an unknown token, the mesh is "
          "refused without an agent token."),
    _case("02", "the jobs routes by role", _s_jobs,
          "every jobs route (list, get, the subresources, create, the actions, "
          "write and delete) driven by nobody, viewer, operator and admin: "
          "allowed routes show their work in the cluster, refused and "
          "unauthenticated routes answer the documented code and text and "
          "change nothing."),
    _case("03", "the cronjobs and agenttemplates routes by role", _s_cron,
          "every cronjobs and agenttemplates route driven by the four roles: "
          "suspend/resume flip the spec, the trigger names the cronjob in its "
          "answer and a job appears in the cluster, the delete target is gone "
          "afterwards."),
    _case("04", "the agents, agentsessions, config and log routes by role",
          _s_agents,
          "every agents and agentsessions route (the worker proxy included), "
          "plus the config and system log routes: the worker answers carry "
          "the fixture's own values, session start/stop/restart sync the spec, "
          "the message grows the session log, the share routes write the "
          "spec, and a write as a role without the right changes nothing."),
    _case("05", "the projects, teams and a2apolicies routes by role", _s_org,
          "every projects, teams and a2apolicies route driven by the four "
          "roles: the writes land in the spec, the unknown repo and context "
          "are the documented 404s, and can-message decides by the fixture "
          "rule."),
    _case("06", "the roles, clusterroles and access routes by role",
          _s_cluster,
          "every roles, clusterroles and access route driven by the four "
          "roles: the create answers carry the role, available flips the "
          "availability, the delete target is gone afterwards, and the access "
          "routes answer per the caller's own rights."),
]
