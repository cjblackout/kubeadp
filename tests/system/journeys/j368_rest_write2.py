"""Journey J368: the remaining operator REST read/write routes (J368).

A single operator drives the operator REST routes that earlier journeys do not
reach: the organisation list and read routes (projects, roles, teams), the
ClusterRole create/available routes, the A2APolicy create route and the PATCH
(write) routes for Project, CronJob and AgentTemplate. Each route is proven by
its CONTENT or EFFECT against the real cluster (rule 2), never by a bare status
code: list routes by the created object's name appearing in the list, read and
create routes by the object reading back with the sent values, and PATCHes by
GET reading back the changed field after the request.

Earlier reports already cover the routes this ref names that cannot be proven
over operator REST (reported, not rewritten here): GET /jobs/{name}/logs and
GET /jobs/{name}/permissions are live worker streams (job_handler.go:513/532,
job_actions.go:947), GET /system/logs/{pod} needs a control-plane pod name the
case cannot know, GET /projects/{name}/contexts/{context} needs a
system-generated context id (projects.go:132), PATCH /jobs/{name} needs a
running job and refuses finished ones, PATCH /agentsessions/{name} needs an
orchestrator agent, POST agents spins a real Agent Deployment, GET
/s/{token}(/terminal) are a browser share page and a WebSocket, and the
POST /a2a/v1/{audit,messages,read} mesh routes need a run's projected
kubeadp-mesh token + A2APolicy, not an operator token.

These run only when a live operator server exists: the work is guarded by
`ctx.env.mode == "real"` and the offline path records one honest marker, the
way the accepted model journeys J51/J52/J67 write real-only surfaces. The
orchestrator runs J368 on the real cluster.
"""
from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)
_RUNNER_DIR = _SYSTEM_DIR + "/runner"
if _RUNNER_DIR not in sys.path:
    sys.path.insert(0, _RUNNER_DIR)

from framework import CaseSpec
from lib.cleanup import CleanupStack
from lib.wait import poll_until

ADMIN = "admin"


def _ns(ctx) -> str:
    return ctx.env.namespace


def _as(ctx, role: str) -> None:
    if getattr(ctx.env, "mode", "") == "real":
        if role == ADMIN:
            ctx.env.rest._role_token = ""
        else:
            tokens = getattr(ctx.env, "_role_tokens", None)
            if tokens is None:
                tokens = {}
                ctx.env._role_tokens = tokens
            token = tokens.get(role)
            if not token:
                token = ctx.env.cluster.role_token(role, _ns(ctx))
                tokens[role] = token
            ctx.env.rest._role_token = token


def _offline_marker(ctx, label: str) -> None:
    ctx.assert_eq(label, ctx.env.mode, "fake")


def _ns_path(ctx, res: str) -> str:
    return "/api/v1/namespaces/%s/%s/" % (_ns(ctx), res)


def _ns_item(ctx, res: str, name: str) -> str:
    return "/api/v1/namespaces/%s/%s/%s" % (_ns(ctx), res, name)


def _proj(ctx, engine) -> str:
    return "j368-proj-%s" % engine


def _role(ctx, engine) -> str:
    return "j368-role-%s" % engine


def _team(ctx, engine) -> str:
    return "j368-team-%s" % engine


def _cron(ctx, engine) -> str:
    return "j368-cron-%s" % engine


def _tmpl(ctx, engine) -> str:
    return "j368-tmpl-%s" % engine


# ---------------------------------------------------------------------------
# J368-01: the organisation list and read routes prove their content — each
# created object's name appears in its list and reads back by name.
# ---------------------------------------------------------------------------
def _org_reads(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx, "j368.org.offline")
        return
    _as(ctx, ADMIN)

    proj = _proj(ctx, engine)
    role = _role(ctx, engine)
    team = _team(ctx, engine)

    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("project", proj, _ns(ctx)),
                    "delete project")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("role", role, _ns(ctx)),
                    "delete role")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("team", team, _ns(ctx)),
                    "delete team")

        # A Project reads back in the list and by name (list route has NO
        # trailing slash per authz:179).
        ctx.env.cluster.create_project(proj, _ns(ctx), {"displayName": proj})
        code, body = ctx.env.rest.get_json(
            "/api/v1/namespaces/%s/projects" % _ns(ctx))
        ctx.assert_eq("j368.projects.list.status", code, 200)
        ctx.prove_in("rest", "GET /api/v1/namespaces/{namespace}/projects",
                     proj, body, "the created project appears in the projects list")
        code, item = ctx.env.rest.get_json(_ns_item(ctx, "projects", proj))
        ctx.prove("rest", "GET /api/v1/namespaces/{namespace}/projects/{name}",
                  (item or {}).get("metadata", {}).get("name"), proj,
                  "the project reads back by name")

        # A namespaced Role appears in the roles list (authz:235 trailing slash).
        code, _b = ctx.env.rest.post_json(
            _ns_path(ctx, "roles"),
            {"name": role,
             "rules": [{"apiGroups": [""], "resources": ["jobs"],
                        "verbs": ["get", "list"]}]})
        ctx.assert_eq("j368.role.create.status", code, 201)
        code, body = ctx.env.rest.get_json(_ns_path(ctx, "roles"))
        ctx.assert_eq("j368.roles.list.status", code, 200)
        ctx.prove_in("rest", "GET /api/v1/namespaces/{namespace}/roles/",
                     role, body, "the created role appears in the roles list")

        # A Team appears in the teams list (authz:123 trailing slash).
        code, _b = ctx.env.rest.post_json(
            _ns_path(ctx, "teams"),
            {"name": team, "displayName": team, "description": "org reads"})
        ctx.assert_eq("j368.team.create.status", code, 201)
        code, body = ctx.env.rest.get_json(_ns_path(ctx, "teams"))
        ctx.assert_eq("j368.teams.list.status", code, 200)
        ctx.prove_in("rest", "GET /api/v1/namespaces/{namespace}/teams/",
                     team, body, "the created team appears in the teams list")


# ---------------------------------------------------------------------------
# J368-02: ClusterRole create/available and A2APolicy create, proven by the
# object creating and reading back with the sent values.
# ---------------------------------------------------------------------------
def _roles_policies(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx, "j368.roles.offline")
        return
    _as(ctx, ADMIN)

    role = "j368-cl-%s" % engine
    rules = [{"apiGroups": [""], "resources": ["jobs"], "verbs": ["get", "list"]}]
    policy = "j368-pol-%s" % engine

    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("clusterrole", role, _ns(ctx)),
                    "delete clusterrole")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("a2apolicy", policy, _ns(ctx)),
                    "delete a2apolicy")

        # ClusterRole create over REST, reads back with the sent rules.
        code, item = ctx.env.rest.post_json(
            "/api/v1/clusterroles", {"name": role, "rules": rules})
        ctx.assert_eq("j368.clusterrole.create.status", code, 201)
        code, got = ctx.env.rest.get_json("/api/v1/clusterroles/%s" % role)
        ctx.prove("rest", "POST /api/v1/clusterroles",
                  (got or {}).get("rules"), rules,
                  "the created ClusterRole reads back with the sent rules")

        # ClusterRole availability toggle: content is the answer (roles_handler.go:1106).
        code, avail = ctx.env.rest.post_json(
            "/api/v1/clusterroles/%s/available" % role, {"available": True})
        ctx.assert_eq("j368.clusterrole.available.status", code, 200)
        ctx.prove("rest", "POST /api/v1/clusterroles/{name}/available",
                  (avail or {}).get("available"), True,
                  "the availability toggle answers the delivered value")

        # A2APolicy create over REST (authz:220, no trailing slash) reads back.
        code, made = ctx.env.rest.post_json(
            "/api/v1/namespaces/%s/a2apolicies" % _ns(ctx),
            {"name": policy,
             "spec": {"rules": [{"name": "deny-all", "effect": "Deny",
                                 "actions": ["send"],
                                 "from": {"agent": "*"},
                                 "to": {"agent": "*"}}]}})
        ctx.assert_eq("j368.a2apolicy.create.status", code, 201)
        ctx.prove("rest", "POST /api/v1/namespaces/{namespace}/a2apolicies",
                  (made or {}).get("name"), policy,
                  "the created A2APolicy reads back with its name")
        code, item = ctx.env.rest.get_json(_ns_item(ctx, "a2apolicies", policy))
        rules_read = ((item or {}).get("spec") or {}).get("rules") or []
        first_rule = (rules_read[0] if rules_read else {}).get("name")
        ctx.assert_eq("j368.a2apolicy.readback.rule", first_rule, "deny-all")


# ---------------------------------------------------------------------------
# J368-03: the PATCH write routes for Project, CronJob and AgentTemplate,
# proven by GET reading back the changed field after the request.
# ---------------------------------------------------------------------------
def _patches(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx, "j368.patches.offline")
        return
    _as(ctx, ADMIN)

    proj = _proj(ctx, engine) + "-p"
    cron = _cron(ctx, engine)
    tmpl = _tmpl(ctx, engine)

    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("project", proj, _ns(ctx)),
                    "delete project")
        cleanup.add(lambda: ctx.env.cluster.delete_kind(
            "cronjob", cron, _ns(ctx)), "delete cronjob")
        cleanup.add(lambda: ctx.env.cluster.delete_kind(
            "agenttemplate", tmpl, _ns(ctx)), "delete agenttemplate")

        # PATCH a Project's displayName, then GET proves the change.
        ctx.env.cluster.create_project(proj, _ns(ctx), {"displayName": "before"})
        poll_until(lambda: ctx.env.rest.get_json(
            _ns_item(ctx, "projects", proj))[0] == 200,
            timeout=60.0, interval=2.0, desc="project present")
        code, _h, _b = ctx.env.rest.request(
            "PATCH", _ns_item(ctx, "projects", proj),
            body={"spec": {"displayName": "after-patch"}})
        ctx.assert_eq("j368.project.patch.status", code, 200)
        code, item = ctx.env.rest.get_json(_ns_item(ctx, "projects", proj))
        ctx.prove("rest", "PATCH /api/v1/namespaces/{namespace}/projects/{name}",
                  (item or {}).get("displayName"), "after-patch",
                  "PATCH changes the project displayName")

        # PATCH a CronJob's suspend flag, then GET proves the change.
        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob",
            "metadata": {"name": cron, "namespace": _ns(ctx)},
            "spec": {"schedule": "0 0 * * *", "concurrencyPolicy": "Forbid",
                     "suspend": False,
                     "jobTemplate": {"spec": {
                         "agentRef": {"name": "mock-agent"},
                         "project": "mock-project", "model": "mock-model-a"}}}})
        code, _h, _b = ctx.env.rest.request(
            "PATCH", _ns_item(ctx, "cronjobs", cron),
            body={"spec": {"suspend": True}})
        ctx.assert_eq("j368.cronjob.patch.status", code, 200)
        code, item = ctx.env.rest.get_json(_ns_item(ctx, "cronjobs", cron))
        ctx.prove("rest", "PATCH /api/v1/namespaces/{namespace}/cronjobs/{name}",
                  (item or {}).get("suspend"), True,
                  "PATCH flips the cronjob suspend flag")

        # PATCH an AgentTemplate's engine, then GET proves the change.
        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate",
            "metadata": {"name": tmpl, "namespace": _ns(ctx)},
            "spec": {"engine": "opencode"}})
        code, _h, _b = ctx.env.rest.request(
            "PATCH", _ns_item(ctx, "agenttemplates", tmpl),
            body={"spec": {"engine": "claude-code"}})
        ctx.assert_eq("j368.template.patch.status", code, 200)
        code, item = ctx.env.rest.get_json(_ns_item(ctx, "agenttemplates", tmpl))
        ctx.prove("rest", "PATCH /api/v1/namespaces/{namespace}/agenttemplates/{name}",
                  (item or {}).get("engine"), "claude-code",
                  "PATCH changes the agenttemplate engine")


CASES = [
    CaseSpec(
        "J368-01",
        "the organisation list and read routes show the objects a user created",
        journey="rest-write2",
        description="The operator's projects list, projects single get, roles "
                    "list and teams list routes are proven by content: each "
                    "shows the object this case created. Real only: needs a "
                    "live operator server.",
        run=_org_reads,
        capabilities=[],
        replaces=[],
    ),
    CaseSpec(
        "J368-02",
        "ClusterRole create/available and A2APolicy create over operator REST",
        journey="rest-write2",
        description="A ClusterRole is created over POST /clusterroles and reads "
                    "back with its rules, its availability toggles, and an "
                    "A2APolicy is created over POST /a2apolicies and reads back "
                    "with its rule. Real only: needs a live operator server.",
        run=_roles_policies,
        capabilities=[],
        replaces=[],
    ),
    CaseSpec(
        "J368-03",
        "PATCH a Project, a CronJob and an AgentTemplate over operator REST",
        journey="rest-write2",
        description="The PATCH routes for projects, cronjobs and agenttemplates "
                    "change a spec field and GET reads the changed field back, "
                    "proving the write effect. Real only: needs a live operator "
                    "server.",
        run=_patches,
        capabilities=[],
        replaces=[],
    ),
]
