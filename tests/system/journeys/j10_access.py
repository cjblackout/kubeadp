"""Journey J10: access control (RBAC roles + agent share links).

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

import time

from framework import CaseSpec


VIEWER = "viewer"
OPERATOR = "operator"
ADMIN = "admin"
# An agent no non-admin role can create (operator has no agents create).
PROTECTED_AGENT = "j10-protected"


def _ns(ctx) -> str:
    return ctx.env.namespace


def _agents(ctx) -> str:
    return "/api/v1/namespaces/%s/agents" % _ns(ctx)


def _jobs(ctx) -> str:
    return "/api/v1/namespaces/%s/jobs" % _ns(ctx)


def _share(ctx, name: str) -> str:
    return _agents(ctx) + "/" + name + "/share"


def _as(ctx, role: str) -> None:
    ctx.env.rest._role = role


def _agent_names(ctx) -> list:
    return sorted(o["metadata"]["name"] for o in ctx.env.cluster.list("agent", _ns(ctx)))


def _job(ctx, name: str):
    return ctx.env.cluster.get("job", name, _ns(ctx))


def _job_phase(ctx, name: str) -> str:
    return (((_job(ctx, name) or {}).get("status")) or {}).get("phase") or ""


def _job_spec(agent: str) -> dict:
    return {"agentRef": {"name": agent}, "description": "j10 job"}


def _agent_spec(name: str, engine: str) -> dict:
    return {"name": name, "engine": engine, "workspaceDir": "/ws",
            "serviceAccountName": "default"}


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
    code, _b = c.env.rest.post_json(_agents(c) + "/", _agent_spec("j10-admin-agent", engine))
    c.assert_eq("admin POST agent (allowed)", code, 201)
    code, _b = c.env.rest.post_json(_jobs(c) + "/", _job_spec("j10-admin-agent"))
    c.assert_eq("admin POST job (allowed)", code, 201)


# ---------------------------------------------------------------------------
# J10-04: admin enables a share link; the config is readable and active.
def run_j10_04(ctx, engine) -> None:
    c = ctx
    c.env.cluster.create_agent("j10-share", _ns(c), {"engine": engine})
    _as(c, ADMIN)
    code, _b = c.env.rest.post_json(_share(c, "j10-share"),
                                    {"enabled": True, "allowedIPs": ["10.0.0.0/8"], "expiresIn": "24h"})
    c.assert_eq("admin POST share (allowed)", code, 200)

    code, body = c.env.rest.get_json(_share(c, "j10-share"))
    c.assert_eq("GET share", code, 200)
    c.assert_eq("share enabled", (body or {}).get("enabled"), True)
    c.assert_eq("share active", (body or {}).get("active"), True)
    c.assert_eq("share allowedIPs", (body or {}).get("allowedIPs"), ["10.0.0.0/8"])
    c.assert_regex("share token issued", r"^[0-9a-f]{32}$", (body or {}).get("token") or "")
    c.assert_eq("share path is /s/<token>",
                (body or {}).get("path"), "/s/" + str((body or {}).get("token")))


# ---------------------------------------------------------------------------
# J10-05: a valid share token resolves for an allowed IP and is denied (403)
# for an IP outside the allow-list.
def run_j10_05(ctx, engine) -> None:
    c = ctx
    c.env.cluster.create_agent("j10-share", _ns(c), {"engine": engine})
    _as(c, ADMIN)
    c.env.rest.post_json(_share(c, "j10-share"),
                         {"enabled": True, "allowedIPs": ["10.0.0.0/8"], "expiresIn": "24h"})
    _code, s = c.env.rest.get_json(_share(c, "j10-share"))
    token = (s or {}).get("token")
    c.assert_regex("token present", r"^[0-9a-f]{32}$", token or "")

    c.env.rest._client_ip = "10.1.2.3"
    code, body = c.env.rest.get_json("/s/" + token + "/info")
    c.assert_eq("info for allowed IP (200)", code, 200)
    c.assert_eq("info agentName", (body or {}).get("agentName"), "j10-share")

    c.env.rest._client_ip = "8.8.8.8"
    code, _b = c.env.rest.get_json("/s/" + token + "/info")
    c.assert_eq("info for disallowed IP (403)", code, 403)


# ---------------------------------------------------------------------------
# J10-06: a share link with a short expiry stops resolving once it lapses.
def run_j10_06(ctx, engine) -> None:
    c = ctx
    c.env.cluster.create_agent("j10-share", _ns(c), {"engine": engine})
    _as(c, ADMIN)
    code, _b = c.env.rest.post_json(_share(c, "j10-share"),
                                    {"enabled": True, "allowedIPs": [], "expiresIn": "1s"})
    c.assert_eq("admin POST share (allowed)", code, 200)
    _code, s = c.env.rest.get_json(_share(c, "j10-share"))
    token = (s or {}).get("token")
    c.assert_regex("token present", r"^[0-9a-f]{32}$", token or "")

    time.sleep(1.2)
    c.env.rest._client_ip = "127.0.0.1"
    code, body = c.env.rest.get_json("/s/" + token + "/info")
    c.assert_eq("expired share link (404)", code, 404)
    c.assert_in("expired share message", "Invalid or expired share link",
                str((body or {}).get("Message") or (body or {}).get("Error") or ""))


# ---------------------------------------------------------------------------
# J10-07: an unknown share token is rejected.
def run_j10_07(ctx, engine) -> None:
    c = ctx
    c.env.cluster.create_agent("j10-share", _ns(c), {"engine": engine})
    _as(c, ADMIN)
    c.env.rest._client_ip = "127.0.0.1"
    code, _b = c.env.rest.get_json("/s/not-a-real-token/info")
    c.assert_eq("invalid share token (404)", code, 404)


# ---------------------------------------------------------------------------
# J10-08: deleting a share link disables it and voids its token.
def run_j10_08(ctx, engine) -> None:
    c = ctx
    c.env.cluster.create_agent("j10-share", _ns(c), {"engine": engine})
    _as(c, ADMIN)
    c.env.rest.post_json(_share(c, "j10-share"),
                         {"enabled": True, "allowedIPs": [], "expiresIn": "24h"})
    _code, s = c.env.rest.get_json(_share(c, "j10-share"))
    token = (s or {}).get("token")
    c.assert_regex("token present", r"^[0-9a-f]{32}$", token or "")

    status, _h, _b = c.env.rest.delete(_share(c, "j10-share"))
    c.assert_eq("admin DELETE share (allowed)", status, 200)

    code, body = c.env.rest.get_json(_share(c, "j10-share"))
    c.assert_eq("share disabled", (body or {}).get("enabled"), False)
    c.assert_eq("share no longer active", (body or {}).get("active"), False)

    c.env.rest._client_ip = "127.0.0.1"
    code, _b = c.env.rest.get_json("/s/" + str(token) + "/info")
    c.assert_eq("deleted share link (404)", code, 404)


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
