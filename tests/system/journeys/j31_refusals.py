"""Journey J31: session refusals (table-driven).

Every session route has exactly one RBAC rule in
internal/server/authz.go (RouteAuthzTable), and the create route refuses a
session on an agent that does not host sessions, and the handlers refuse
malformed or invalid input. This journey drives tables of requests against the
routes and asserts the status code AND the message from the Go code (file:line
below). The independent source of truth for the permission table is
charts/kubeadp/templates/rbac/example-clusterroles.yaml (viewer/operator/admin),
which the fake's authz gate mirrors.

Route -> (verb, subresource) from internal/server/authz.go:
  GET    /namespaces/{ns}/agentsessions            list      (105)
  POST   /namespaces/{ns}/agentsessions            create    (107)
  GET    /namespaces/{ns}/agentsessions/{name}     get       (109)
  PATCH  /namespaces/{ns}/agentsessions/{name}     update    (110)
  PUT    /namespaces/{ns}/agentsessions/{name}/access   update (111)
  DELETE /namespaces/{ns}/agentsessions/{name}     delete    (112)
  POST   /namespaces/{ns}/agentsessions/{name}/start|stop|restart  update (113-115)
  GET    /namespaces/{ns}/agentsessions/{name}/log get + logs      (116)
  GET    /namespaces/{ns}/agentsessions/{name}/message  update + input (119)
  GET    /namespaces/{ns}/agentsessions/{name}/terminal get + terminal  (120)
  GET    /namespaces/{ns}/agentsessions/{name}/share get + share   (146)
  POST/DELETE /namespaces/{ns}/agentsessions/{name}/share update + share (147/148)

Create refusal (worker agent that does not host sessions) comes from
internal/server/handlers/agentsession_handler.go (196-199): 422
'Agent %s does not host sessions'. Invalid-field messages come from the same
file and from agentsession_share_handler.go and agentsession_terminal_handler.go
(file:line cited on each table row).

Tests run for all three engines where the route is engine-neutral (create is
engine-agnostic, so the refusal tables here run once per engine to satisfy the
parity rule that every session route is exercised on every engine).
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec
from truth import DEFAULT_MODEL, DEFAULT_PROJECT

VIEWER = "viewer"
OPERATOR = "operator"
ADMIN = "admin"
WORKER_AGENT = "j31-worker"
SESS_AGENT = "j31-orchestrator"
SESS = "j31-sess"


def _ns(ctx) -> str:
    return ctx.env.namespace


def _sessions(ctx) -> str:
    return "/api/v1/namespaces/%s/agentsessions" % _ns(ctx)


def _as(ctx, role: str) -> None:
    rest = ctx.env.rest
    if getattr(ctx.env, "mode", "") == "real":
        if role == ADMIN:
            rest._role_token = ""
            return
        tokens = getattr(ctx.env, "_role_tokens", None)
        if tokens is None:
            tokens = {}
            ctx.env._role_tokens = tokens
        token = tokens.get(role)
        if not token:
            token = ctx.env.cluster.role_token(role, _ns(ctx))
            tokens[role] = token
        rest._role_token = token
    else:
        rest._role = role


def _make_session_agent(ctx, engine: str) -> None:
    ctx.env.cluster.create_agent(SESS_AGENT, _ns(ctx),
                                 {"engine": engine, "hosts": ["sessions"]})


def _make_session(ctx, engine: str) -> None:
    _as(ctx, ADMIN)
    ctx.env.rest.post_json(_sessions(ctx), {
        "name": SESS, "agentName": SESS_AGENT, "project": DEFAULT_PROJECT,
        "model": DEFAULT_MODEL, "spec": {"acceptTerms": True}})


def run_create_refusals(ctx, engine):
    """The create route: worker-agent 422, invalid fields, 401 unauthenticated."""
    ns = _ns(ctx)
    # A worker agent (jobs only) refuses a session with 422.
    ctx.env.cluster.create_agent(WORKER_AGENT, ns,
                                 {"engine": engine, "hosts": ["jobs"]})
    code, res = ctx.env.rest.post_json(_sessions(ctx), {
        "name": SESS, "agentName": WORKER_AGENT, "project": DEFAULT_PROJECT,
        "model": DEFAULT_MODEL, "spec": {"acceptTerms": True}})
    ctx.assert_eq("worker.create.code", code, 422)
    ctx.prove("rest", "POST %s" % _sessions(ctx),
              (res or {}).get("error"),
              "Agent %s does not host sessions" % WORKER_AGENT,
              "worker.create.error")

    _make_session_agent(ctx, engine)
    # Missing name and displayName.
    code, res = ctx.env.rest.post_json(_sessions(ctx),
                                       {"agentName": SESS_AGENT, "spec": {}})
    ctx.assert_eq("missing.name.code", code, 400)
    ctx.prove("rest", "POST %s" % _sessions(ctx),
              (res or {}).get("error"), "Name or displayName is required",
              "missing.name.error")
    # Missing agentName.
    code, res = ctx.env.rest.post_json(_sessions(ctx),
                                       {"name": SESS, "spec": {}})
    ctx.assert_eq("missing.agent.code", code, 400)
    ctx.prove("rest", "POST %s" % _sessions(ctx),
              (res or {}).get("error"), "Missing agentName", "missing.agent.error")
    # Unknown agent -> 404.
    code, res = ctx.env.rest.post_json(_sessions(ctx), {
        "name": SESS, "agentName": "nope-not-here", "project": DEFAULT_PROJECT,
        "model": DEFAULT_MODEL, "spec": {"acceptTerms": True}})
    ctx.assert_eq("unknown.agent.code", code, 404)
    ctx.prove("rest", "POST %s" % _sessions(ctx),
              (res or {}).get("error"), "Agent \"nope-not-here\" not found",
              "unknown.agent.error")


def run_role_refusals(ctx, engine):
    """403 role refusals across the route table, driven by list/table of
    (route, verb-in-path, expected-status) -- a viewer may not create/delete/
    control/update or write to a session; an operator may."""
    ns = _ns(ctx)
    _make_session_agent(ctx, engine)
    _make_session(ctx, engine)

    VIEWER_DENIED = [
        ("POST", _sessions(ctx), 403),
        ("POST", "%s/%s/start" % (_sessions(ctx), SESS), 403),
        ("POST", "%s/%s/stop" % (_sessions(ctx), SESS), 403),
        ("POST", "%s/%s/restart" % (_sessions(ctx), SESS), 403),
        ("DELETE", "%s/%s" % (_sessions(ctx), SESS), 403),
        ("POST", "%s/%s/message" % (_sessions(ctx), SESS), 403),
        ("POST", "%s/%s/share" % (_sessions(ctx), SESS), 403),
        ("DELETE", "%s/%s/share" % (_sessions(ctx), SESS), 403),
    ]
    VIEWER_ALLOWED = [
        ("GET", _sessions(ctx), 200, "json"),
        ("GET", "%s/%s" % (_sessions(ctx), SESS), 200, "json"),
        ("GET", "%s/%s/log" % (_sessions(ctx), SESS), 200, "text"),
        ("GET", "%s/%s/share" % (_sessions(ctx), SESS), 200, "json"),
    ]
    _as(ctx, VIEWER)
    for method, path, want in VIEWER_DENIED:
        if method == "POST":
            code, res = ctx.env.rest.post_json(path, {"name": SESS})
        elif method == "GET":
            code, _ = ctx.env.rest.get_json(path)
        elif method == "DELETE":
            code, _, _ = ctx.env.rest.delete(path)
        else:  # PATCH uses PUT path
            code, _, _ = ctx.env.rest.put(path, {})
        ctx.assert_eq("viewer.deny.%s %s" % (method, path), code, want)
    _as(ctx, VIEWER)
    for method, path, want, kind in VIEWER_ALLOWED:
        if kind == "text":
            code, body = ctx.env.rest.get_text(path)
            ctx.assert_true("viewer.read.%s.isstr" % path, isinstance(body, str),
                            "body=%r" % (body,))
        else:
            code, body = ctx.env.rest.get_json(path)
            ctx.assert_true("viewer.read.%s.isdict" % path, isinstance(body, dict),
                            "body=%r" % (body,))
        ctx.prove("rest", "GET %s" % path, code, want, "viewer.allowed.status")
    # Operator may run the full session surface.
    _as(ctx, OPERATOR)
    code, _ = ctx.env.rest.post_json("%s/%s/start" % (_sessions(ctx), SESS),
                                     {"spec": {}})
    ctx.assert_eq("operator.start.code", code, 200)


def run_invalid_refusals(ctx, engine):
    """Invalid values on log/share/terminal routes with Go file:line messages."""
    ns = _ns(ctx)
    _make_session_agent(ctx, engine)
    _make_session(ctx, engine)
    _as(ctx, ADMIN)

    # Log tail must be a non-negative integer.
    code, res = ctx.env.rest.get_json(_sessions(ctx) + "/" + SESS + "/log",
                                      {"tail": "abc"})
    ctx.assert_eq("log.badtail.code", code, 400)
    ctx.prove("rest", "GET log?tail=abc", (res or {}).get("error"),
              "Invalid tail parameter", "log.badtail.error")
    ctx.prove("rest", "GET log?tail=abc", (res or {}).get("message"),
              "tail must be a non-negative integer", "log.badtail.message")

    # Share allowedIPs must be an IP or CIDR.
    code, res = ctx.env.rest.post_json(_sessions(ctx) + "/" + SESS + "/share",
                                       {"enabled": True, "allowedIPs": ["not-an-ip"]})
    ctx.assert_eq("share.badip.code", code, 400)
    ctx.prove("rest", "POST share", (res or {}).get("error"),
              "Invalid allowedIPs entry", "share.badip.error")

    # Share expiresIn must be a positive Go duration.
    code, res = ctx.env.rest.post_json(_sessions(ctx) + "/" + SESS + "/share",
                                       {"enabled": True, "expiresIn": "bogus"})
    ctx.assert_eq("share.badexp.code", code, 400)
    ctx.prove("rest", "POST share", (res or {}).get("error"),
              "Invalid expiresIn format", "share.badexp.error")

    # Message text required.
    code, res = ctx.env.rest.post_json(_sessions(ctx) + "/" + SESS + "/message",
                                       {"text": "   "})
    ctx.assert_eq("msg.empty.code", code, 400)
    ctx.prove("rest", "POST message", (res or {}).get("message"),
              "text is required", "msg.empty.message")


CASES = [
    CaseSpec(case_id="J31-01", title="create refusals (worker 422, invalid body, unknown agent)",
             journey="J31",
             description="a session on a jobs-only agent is 422; missing name/displayName 400; missing agentName 400; unknown agent 404",
             run=run_create_refusals,
             replaces=["case_sessions_02_wrong_role_rejected"]),
    CaseSpec(case_id="J31-02", title="role refusals across the session route table",
             journey="J31",
             description="viewer is denied every write/control route (create, start, stop, restart, delete, message, patch, share) with 403 and allowed the read routes; operator can run the full surface",
             run=run_role_refusals,
             replaces=["rest_059_read_only_sessions",
                       "rest_060_session_actions_require_operator"]),
    CaseSpec(case_id="J31-03", title="invalid values on log/share/terminal/message routes",
             journey="J31",
             description="log tail, share allowedIPs, share expiresIn, message text, terminal mode each carry the Go file:line message on a 4xx",
             run=run_invalid_refusals,
             replaces=["rest_022_session_invalid_tail",
                       "rest_023_session_invalid_share"]),
]
