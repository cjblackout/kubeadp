"""Journey J10: access control (RBAC roles + session share links).

Each case checks that a role does EXACTLY what its chart ClusterRole allows:
an allowed action really succeeds, a denied action really changes nothing, and
a share link honours its expiry and IP allow-list. The independent source of
truth is the chart's example ClusterRoles
(charts/kubeadp/templates/rbac/example-clusterroles.yaml: viewer/operator/
admin), which the fake's authz gate mirrors -- so a case asserts the REST
outcome against the RBAC table, not against the fake's internal state.

The journey drives a request "as" a role by setting `rest._role` before each
call (the product impersonates the user; the fake reads this attribute). Share
IP checks read `rest._client_ip`.
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

import observe

from framework import CaseSpec
from truth import DEFAULT_MODEL, DEFAULT_PROJECT
from lib.wait import poll_until


VIEWER = "viewer"
OPERATOR = "operator"
ADMIN = "admin"
# An agent no non-admin role can create (operator has no agents create).
PROTECTED_AGENT = "j10-protected"
SHARED = "j10-share"


def _ns(ctx) -> str:
    return ctx.env.namespace


def _agents(ctx) -> str:
    return "/api/v1/namespaces/%s/agents" % _ns(ctx)


def _sessions(ctx) -> str:
    return "/api/v1/namespaces/%s/agentsessions" % _ns(ctx)


def _shared_session(ctx, engine: str) -> None:
    """A session named SHARED on its own Agent; share links belong to sessions."""
    ctx.env.cluster.create_agent(SHARED, _ns(ctx), {"engine": engine, "hosts": ["sessions"]})
    _as(ctx, ADMIN)
    code, body = ctx.env.rest.post_json(_sessions(ctx), {
        "name": SHARED, "agentName": SHARED, "project": DEFAULT_PROJECT, "model": DEFAULT_MODEL, "spec": {"acceptTerms": True}})
    ctx.assert_eq("admin POST session (allowed)", code, 201)


def _jobs(ctx) -> str:
    return "/api/v1/namespaces/%s/jobs" % _ns(ctx)


def _share(ctx, name: str) -> str:
    return _sessions(ctx) + "/" + name + "/share"


def _as(ctx, role: str) -> None:
    """Drive subsequent requests "as" a role.

    In fake/stub mode the product impersonates the user, so the journey sets
    `rest._role` (the fake's authz gate reads it). On a real cluster the API
    authorizes by a SubjectAccessReview as the authenticated identity, so the
    journey instead mints a token for a ServiceAccount bound to the chart's
    `<role>` example ClusterRole and stashes it on the client (admin uses the
    run's default token).
    """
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


def _wait_share(ctx, name: str, want, timeout_s=None):
    """Poll GET /agentsessions/<name>/share until `want(body)` holds, or the timeout.

    The product's share Secret + status are written by the agent controller
    AFTER UpdateShare persists spec.share, so a fresh enable needs a short
    wait before the token/active are readable (the fake converges instantly).
    Returns (code, body) of the last read; a timed-out read just yields the
    last body so the case proceeds to its (failing) assertion.
    """
    if timeout_s is None:
        timeout_s = 2.0 if ctx.env.mode == "stub" else 90.0
    last = [(0, {})]

    def _check():
        code, body = ctx.env.rest.get_json(_share(ctx, name))
        body = body or {}
        last[0] = (code, body)
        return (code, body) if want(body) else None

    try:
        return poll_until(_check, timeout=timeout_s, interval=1.0, desc=f"session {name} share state")
    except TimeoutError:
        return last[0]


def _wait_info_status(ctx, token: str, want_code: int, timeout_s=None):
    """Poll GET /s/<token>/info until it returns `want_code`, or the timeout."""
    if timeout_s is None:
        timeout_s = 2.0 if ctx.env.mode == "stub" else 90.0
    last = [(0, {})]

    def _check():
        code, body = ctx.env.rest.get_json("/s/" + str(token) + "/info")
        body = body or {}
        last[0] = (code, body)
        return (code, body) if code == want_code else None

    try:
        return poll_until(_check, timeout=timeout_s, interval=1.0, desc=f"share info status={want_code}")
    except TimeoutError:
        return last[0]


def _wait_info_404(ctx, token: str, timeout_s=None):
    """Poll GET /s/<token>/info until it returns 404, or the timeout."""
    return _wait_info_status(ctx, token, 404, timeout_s=timeout_s)


def _agent_names(ctx) -> list:
    return sorted(o["metadata"]["name"] for o in ctx.env.cluster.list("agent", _ns(ctx)))


def _job(ctx, name: str):
    return ctx.env.cluster.get("job", name, _ns(ctx))


def _job_phase(ctx, name: str) -> str:
    return (((_job(ctx, name) or {}).get("status")) or {}).get("phase") or ""


def _job_spec(agent: str) -> dict:
    return {"agentRef": {"name": agent}, "project": DEFAULT_PROJECT, "model": DEFAULT_MODEL,
            "description": "j10 job"}


def _agent_spec(name: str, engine: str) -> dict:
    return {"metadata": {"name": name},
            "spec": {"engine": engine, "workspaceDir": "/ws", "teamRef": {"name": "journeys"},
                     "projects": [{"name": DEFAULT_PROJECT}]}}


# ---------------------------------------------------------------------------
# J10-01: viewer can read a job but not create one; the denied create changes
# nothing.
def run_j10_01(ctx, engine) -> None:
    c = ctx
    c.env.cluster.create_agent("j10-agent", _ns(c), {"engine": engine})
    c.env.create_job(c.case.case_id, engine, "noop", "scenario:noop", agent="j10-agent")
    jobs = c.env.cluster.list("job", _ns(c))
    jname = jobs[-1]["metadata"]["name"] if jobs else "stub-job"
    before = _job_phase(c, jname)

    _as(c, VIEWER)
    code, body = c.env.rest.get_json(_jobs(c) + "/" + jname)
    c.assert_eq("viewer GET job (allowed)", code, 200)
    c.assert_eq("viewer GET job name", (body or {}).get("name"), jname)

    code, _b = c.env.rest.post_json(_jobs(c) + "/", _job_spec("j10-agent"))
    c.assert_eq("viewer POST job (denied)", code, 403)
    c.assert_eq("job phase unchanged after denied create", _job_phase(c, jname), before)


# ---------------------------------------------------------------------------
# J10-02: operator can create a job but not an agent; the denied create
# changes nothing.
def run_j10_02(ctx, engine) -> None:
    c = ctx
    c.env.cluster.create_agent("j10-agent", _ns(c), {"engine": engine})
    before = _agent_names(c)

    _as(c, OPERATOR)
    code, _b = c.env.rest.post_json(_jobs(c) + "/", _job_spec("j10-agent"))
    c.assert_eq("operator POST job (allowed)", code, 201)

    code, _b = c.env.rest.post_json(_agents(c) + "/", _agent_spec(PROTECTED_AGENT, engine))
    c.assert_eq("operator POST agent (denied)", code, 403)
    c.assert_true("denied create created no agent",
                  PROTECTED_AGENT not in _agent_names(c),
                  "agent unexpectedly created: %r" % _agent_names(c))
    c.assert_eq("agent set unchanged after denied create", _agent_names(c), before)


# ---------------------------------------------------------------------------
# J10-03: viewer is read-only on jobs and agents (create denied on both);
# admin can create both.
def run_j10_03(ctx, engine) -> None:
    c = ctx
    c.env.cluster.create_agent("j10-agent", _ns(c), {"engine": engine})
    before_agents = _agent_names(c)
    before_jobs = len(c.env.cluster.list("job", _ns(c)))

    _as(c, VIEWER)
    code, body = c.env.rest.get_json(_agents(c) + "/")
    c.assert_eq("viewer list agents (allowed)", code, 200)
    names = [a.get("name") for a in (body or {}).get("agents", [])]
    c.assert_in("viewer list contains the agent", "j10-agent", names)

    code, _b = c.env.rest.get_json(_agents(c) + "/j10-agent")
    c.assert_eq("viewer get agent (allowed)", code, 200)

    code, _b = c.env.rest.post_json(_jobs(c) + "/", _job_spec("j10-agent"))
    c.assert_eq("viewer POST job (denied)", code, 403)
    c.assert_true("job count unchanged after denied create",
                  len(c.env.cluster.list("job", _ns(c))) == before_jobs,
                  "jobs: %r" % [o["metadata"]["name"] for o in c.env.cluster.list("job", _ns(c))])

    code, _b = c.env.rest.post_json(_agents(c) + "/", _agent_spec(PROTECTED_AGENT, engine))
    c.assert_eq("viewer POST agent (denied)", code, 403)
    c.assert_true("denied create created no agent",
                  PROTECTED_AGENT not in _agent_names(c),
                  "agent unexpectedly created: %r" % _agent_names(c))
    c.assert_eq("agent set unchanged after denied create", _agent_names(c), before_agents)

    _as(c, ADMIN)
    admin_agent = "j10-admin-agent-%s" % engine
    code, _b = c.env.rest.post_json(_agents(c) + "/", _agent_spec(admin_agent, engine))
    c.assert_eq("admin POST agent (allowed)", code, 201)
    code, _b = c.env.rest.post_json(_jobs(c) + "/", _job_spec(admin_agent))
    c.assert_eq("admin POST job (allowed)", code, 201)
    c.env.cluster.delete_agent(admin_agent, _ns(c))


# ---------------------------------------------------------------------------
# J10-04: admin enables a share link; the config is readable and active.
def run_j10_04(ctx, engine) -> None:
    c = ctx
    _shared_session(c, engine)
    code, _b = c.env.rest.post_json(_share(c, SHARED),
                                    {"enabled": True, "allowedIPs": ["10.0.0.0/8"], "expiresIn": "24h"})
    c.assert_eq("admin POST share (allowed)", code, 200)

    # The link exists as soon as sharing is on, also while the session waits for
    # its engine; it is active exactly while the session runs.
    def _phase_matches(b):
        phase = ((c.env.cluster.get("agentsession", SHARED, _ns(c)) or {}).get("status") or {}).get("phase")
        return bool(b.get("token")) and bool(b.get("active")) == (phase == "Running")

    code, body = _wait_share(c, SHARED, _phase_matches)
    c.assert_eq("GET share", code, 200)
    c.prove("rest", "GET " + _share(c, SHARED), (body or {}).get("enabled"), True,
            "share enabled")
    c.assert_true("share active while the session runs", _phase_matches(body or {}), "share: %r" % body)
    c.prove("rest", "GET " + _share(c, SHARED), (body or {}).get("allowedIPs"), ["10.0.0.0/8"],
            "share allowedIPs")
    c.prove_pattern("rest", "GET " + _share(c, SHARED), (body or {}).get("token") or "",
                    r"^[A-Za-z0-9_-]{43}$", "share token issued")
    c.prove("rest", "GET " + _share(c, SHARED),
            (body or {}).get("path"), "/s/" + str((body or {}).get("token")),
            "share path is /s/<token>")
    # The share Secret carries the metadata the resolver reads it by.
    observe.prove_outcome(c, "secret", SHARED + "-share",
                          labels=["kubeadp.io/share-token"],
                          annotations=["kubeadp.io/session-name",
                                       "kubeadp.io/session-namespace"],
                          label="j10.outcome")


# ---------------------------------------------------------------------------
# J10-05: a valid share token resolves when the allow-list admits the client,
# and is denied (403) when the allow-list closes off every IP.
#
# An empty allow-list means "no restriction" (validateShareIP), so it admits
# the runner in every mode; closing the list to a single never-allocated host
# (TEST-NET-3, 203.0.113.0/24) denies the real client and any fake client IP.
def run_j10_05(ctx, engine) -> None:
    c = ctx
    _shared_session(c, engine)
    code, _b = c.env.rest.post_json(_share(c, SHARED),
                                    {"enabled": True, "allowedIPs": [], "expiresIn": "24h"})
    c.assert_eq("admin POST share", code, 200)
    _code, s = _wait_share(c, SHARED, lambda b: bool(b.get("token")))
    token = (s or {}).get("token")
    c.assert_regex("token present", r"^[A-Za-z0-9_-]{43}$", token or "")

    # The link answers 503 until the agent is ready.
    code, body = _wait_info_status(c, token, 200)
    c.assert_eq("info with open allow-list (200)", code, 200)
    c.prove("rest", "GET /s/" + str(token) + "/info", (body or {}).get("sessionName"), SHARED,
            "info sessionName")

    # Re-point the allow-list at a closed range; the same token is now denied.
    # Wait for the share handler's cached Agent view to observe the new allow-list.
    upd_code, _ub = c.env.rest.post_json(
        _share(c, SHARED),
        {"enabled": True, "allowedIPs": ["203.0.113.0/32"], "expiresIn": "24h"},
    )
    c.assert_eq("admin POST share allow-list update (200)", upd_code, 200)
    code, _b = _wait_info_status(c, token, 403, timeout_s=2.0 if c.env.mode == "stub" else 15.0)
    c.assert_eq("info with closed allow-list (403)", code, 403)


# ---------------------------------------------------------------------------
# J10-06: a share link with a short expiry stops resolving once it lapses.
def run_j10_06(ctx, engine) -> None:
    c = ctx
    _shared_session(c, engine)
    code, _b = c.env.rest.post_json(_share(c, SHARED),
                                    {"enabled": True, "allowedIPs": [], "expiresIn": "1s"})
    c.assert_eq("admin POST share (allowed)", code, 200)
    _code, s = _wait_share(c, SHARED, lambda b: bool(b.get("token")))
    token = (s or {}).get("token")
    c.assert_regex("token present", r"^[A-Za-z0-9_-]{43}$", token or "")

    # The link lapses after its 1s expiry; the token stops resolving (404).
    code, body = _wait_info_404(c, token)
    c.assert_eq("expired share link (404)", code, 404)
    c.prove_in("rest", "GET /s/" + str(token) + "/info", "Invalid or expired share link",
               str((body or {}).get("message") or (body or {}).get("error") or ""),
               "expired share message")


# ---------------------------------------------------------------------------
# J10-07: an unknown share token is rejected.
def run_j10_07(ctx, engine) -> None:
    c = ctx
    _shared_session(c, engine)
    c.env.rest._client_ip = "127.0.0.1"
    code, body = c.env.rest.get_json("/s/not-a-real-token/info")
    c.assert_eq("invalid share token (404)", code, 404)
    c.prove_in("rest", "GET /s/not-a-real-token/info", "Invalid or expired share link",
               str((body or {}).get("message") or (body or {}).get("error") or ""),
               "invalid share message")


# ---------------------------------------------------------------------------
# J10-08: deleting a share link disables it and voids its token.
def run_j10_08(ctx, engine) -> None:
    c = ctx
    _shared_session(c, engine)
    code, _b = c.env.rest.post_json(_share(c, SHARED),
                                    {"enabled": True, "allowedIPs": [], "expiresIn": "24h"})
    c.assert_eq("admin POST share", code, 200)
    _code, s = _wait_share(c, SHARED, lambda b: bool(b.get("token")))
    token = (s or {}).get("token")
    c.assert_regex("token present", r"^[A-Za-z0-9_-]{43}$", token or "")

    status, _h, _b = c.env.rest.delete(_share(c, SHARED))
    c.assert_eq("admin DELETE share (allowed)", status, 200)

    # Deleting the share drops spec.share (immediate) and the controller removes
    # the token Secret + clears status.share asynchronously; wait for the Secret
    # to be gone (the link stops resolving).
    code, _b = _wait_info_404(c, token)
    c.assert_eq("deleted share link (404)", code, 404)
    _code, body = c.env.rest.get_json(_share(c, SHARED))
    c.assert_eq("share disabled", (body or {}).get("enabled"), False)
    c.assert_eq("share no longer active", (body or {}).get("active"), False)


CASES = [
    CaseSpec(case_id="J10-01", title="viewer: job read allowed, job create denied, no change",
             journey="J10", description="A viewer reads a job and its state is untouched by a "
             "denied job create (403); the RBAC table grants no jobs create to viewer.",
             run=run_j10_01),
    CaseSpec(case_id="J10-02", title="operator: job create allowed, agent create denied, no change",
             journey="J10", description="An operator creates a job (201, allowed) but cannot create "
             "an agent (403) and no agent is created.",
             run=run_j10_02),
    CaseSpec(case_id="J10-03", title="viewer read-only on jobs/agents; admin can create both",
             journey="J10", description="A viewer lists/gets agents and cannot create a job or an "
             "agent (403, nothing created); an admin can create both (201).",
             run=run_j10_03),
    CaseSpec(case_id="J10-04", title="admin enables a share link (config readable + active)",
             journey="J10", description="An admin enables an agent share link; the config reads "
             "back enabled/active with the token and its /s/<token> path.",
             run=run_j10_04),
    CaseSpec(case_id="J10-05", title="share link: allowed IP 200, disallowed IP 403",
             journey="J10", description="A valid share token resolves for an IP inside the "
             "allow-list and is rejected (403) for one outside it.",
             run=run_j10_05),
    CaseSpec(case_id="J10-06", title="share link: expiry lapses the token",
             journey="J10", description="A share link with a 1s expiry stops resolving "
             "(404 invalid-or-expired) once the expiry lapses.",
             run=run_j10_06),
    CaseSpec(case_id="J10-07", title="share link: unknown token rejected",
             journey="J10", description="An unknown share token is rejected (404).",
             run=run_j10_07),
    CaseSpec(case_id="J10-08", title="admin deletes a share link (disabled + token void)",
             journey="J10", description="Deleting a share link disables it and the old token no "
             "longer resolves (404).",
             run=run_j10_08),
]
