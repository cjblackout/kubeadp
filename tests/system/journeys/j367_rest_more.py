"""Journey J367: the remaining operator REST read and delete routes (J367).

A single operator runs the handful of operator REST routes that earlier
journeys do not reach yet: the NAMESPACED list GET routes (the cluster-scoped
lists are covered by J51/J47/J52), the single-item template GET, and the two
DELETE routes for Projects and namespaced Roles. Each route is proven by its
CONTENT or EFFECT against the real cluster (rule 2), never by a bare status
code; the list routes are proven by the created object's name appearing in the
list, and the DELETE routes by the object's absence from the cluster store
after polling (the controller does the work after the request, lesson 1).

Earlier reports already cover the other routes the ref names, so they are not
rewritten here: GET /api/v1/agentsessions + /cronjobs (J47), cluster lists
agents/agenttemplates/jobs/config/namespaces (J51-01), GET /a2a/v1/audit
(J51-02), access/* (J51-03), agents/{name} + PATCH (J51-04), clusterroles GET
(J52-05), agents/{name}/pods + /pods/{pod}/logs (J14), can-message + a2apolicies
list (J44), DELETE jobs/{name} (J52-01), and the two WebSocket terminal GET
routes (J51-04, reported not REST-provable). GET /api/v1/a2a/v1/policy is a
mesh-credential-only A2A route users cannot reach with an operator token and was
removed from J51-02 (reported).

These run only when a live operator server exists: the content work is guarded
by `ctx.env.mode == "real"` and the offline path records one honest marker, the
way the accepted model journeys J51/J52 write real-only surfaces. The
orchestrator runs J367 on the real cluster.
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
EDIT = "j1_edit"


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


def _list_path(ctx, res: str) -> str:
    return "/api/v1/namespaces/%s/%s/" % (_ns(ctx), res)


def _item_path(ctx, res: str, name: str) -> str:
    return "/api/v1/namespaces/%s/%s/%s" % (_ns(ctx), res, name)


def _wait_gone(ctx, kind: str, name: str, desc: str) -> None:
    """The controller or API server removes the object after the request: poll."""
    poll_until(lambda: ctx.env.cluster.get(kind, name, _ns(ctx)) is None,
               timeout=60.0, interval=2.0, desc=desc)


# ---------------------------------------------------------------------------
# J367-01: the namespaced list GET routes prove their content — each created
# object's name appears in the list it belongs to.
# ---------------------------------------------------------------------------
def _lists(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx, "j367.lists.offline")
        return
    _as(ctx, ADMIN)

    agent = "j367-agent-%s" % engine
    sess = "j367-sess-%s" % engine
    tmpl = "j367-tmpl-%s" % engine
    cron = "j367-cron-%s" % engine

    with CleanupStack() as cleanup:
        # Every object the list routes must show.
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agent", agent, _ns(ctx)),
                    "delete agent")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agentsession", sess, _ns(ctx)),
                    "delete session")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agenttemplate", tmpl, _ns(ctx)),
                    "delete agenttemplate")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("cronjob", cron, _ns(ctx)),
                    "delete cronjob")
        ctx.env.cluster.create_agent(agent, _ns(ctx), {"engine": engine})
        # Wait for the agent to exist before its sessions/jobs can be created.
        poll_until(lambda: ctx.env.rest.get_json(
            "/api/v1/namespaces/%s/agents/%s/worker/info" % (_ns(ctx), agent))[0] == 200,
            timeout=240, interval=2.0, desc="agent %s ready" % agent)

        # An AgentSession on that agent.
        code, body = ctx.env.rest.post_json(
            _list_path(ctx, "agentsessions"),
            {"name": sess, "agentName": agent, "project": "mock-project",
             "model": "mock-model-a"})
        ctx.assert_eq("j367.session.create.status", code, 200)

        # An AgentTemplate (spec has no required fields) and a CronJob.
        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate",
            "metadata": {"name": tmpl, "namespace": _ns(ctx)},
            "spec": {"engine": engine}})
        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob",
            "metadata": {"name": cron, "namespace": _ns(ctx)},
            "spec": {"schedule": "0 0 * * *", "concurrencyPolicy": "Forbid",
                     "suspend": False,
                     "jobTemplate": {"spec": {
                         "agentRef": {"name": agent},
                         "project": "mock-project", "model": "mock-model-a"}}}})

        # A Job on the mock-agent mock engine.
        job_obj = ctx.env.create_job(ctx.case.case_id, engine, EDIT,
                                     "scenario:j1_edit", agent="mock-agent",
                                     wait_terminal=False)
        job = (job_obj.get("metadata") or {}).get("name", "")

        # Each namespaced list route: the created name appears in the items.
        for res, name in (
            ("agents", agent),
            ("agentsessions", sess),
            ("agenttemplates", tmpl),
            ("cronjobs", cron),
            ("jobs", job),
        ):
            code, body = ctx.env.rest.get_json(_list_path(ctx, res))
            ctx.assert_eq("j367.%s.list.status" % res, code, 200)
            ctx.prove_in("rest", "GET /api/v1/namespaces/{namespace}/%s/" % res,
                         name, body, "the created %s appears in its list" % res)

        # The single-item template GET echoes the name.
        code, body = ctx.env.rest.get_json(_item_path(ctx, "agenttemplates", tmpl))
        ctx.prove("rest", "GET /api/v1/namespaces/{namespace}/agenttemplates/{name}",
                  (body or {}).get("metadata", {}).get("name"), tmpl,
                  "agenttemplate reads back by name")


# ---------------------------------------------------------------------------
# J367-02: the DELETE routes for a Project and a namespaced Role, proven by the
# object's absence from the cluster store after polling.
# ---------------------------------------------------------------------------
def _deletes(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx, "j367.deletes.offline")
        return
    _as(ctx, ADMIN)

    proj = "j367-proj-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("project", proj, _ns(ctx)),
                    "delete project")
        ctx.env.cluster.create_project(proj, _ns(ctx), {"displayName": proj})
        # The project is visible in the cluster store before the DELETE.
        poll_until(lambda: ctx.env.cluster.get("project", proj, _ns(ctx)) is not None,
                   timeout=60.0, interval=2.0, desc="project present")
        code, _h, _b = ctx.env.rest.delete(_item_path(ctx, "projects", proj))
        ctx.assert_eq("j367.project.delete.status", code, 200)
        _wait_gone(ctx, "project", proj, "project deleted")
        ctx.prove("rest", "DELETE /api/v1/namespaces/{namespace}/projects/{name}",
                  ctx.env.cluster.get("project", proj, _ns(ctx)), None,
                  "project removed from the cluster store by DELETE")

    # A namespaced Role: created over REST with a rule, deleted, then gone.
    role = "j367-role-%s" % engine
    rules = [{"apiGroups": [""], "resources": ["jobs"], "verbs": ["get", "list"]}]
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("role", role, _ns(ctx)),
                    "delete role")
        code, _b = ctx.env.rest.post_json(_list_path(ctx, "roles"),
                                          {"name": role, "rules": rules})
        ctx.assert_eq("j367.role.create.status", code, 201)
        code, item = ctx.env.rest.get_json(_item_path(ctx, "roles", role))
        ctx.prove("rest", "GET /api/v1/namespaces/{namespace}/roles/{name}",
                  (item or {}).get("rules"), rules,
                  "the role reads back with the sent rules")
        code, _h, _b = ctx.env.rest.delete(_item_path(ctx, "roles", role))
        ctx.assert_eq("j367.role.delete.status", code, 200)
        gone_code, _gone = ctx.env.rest.get_json(_item_path(ctx, "roles", role))
        ctx.assert_eq("j367.role.deleted.effect", gone_code, 404)
        ctx.prove("rest", "DELETE /api/v1/namespaces/{namespace}/roles/{name}",
                  gone_code, 404, "the role is gone after DELETE")


CASES = [
    CaseSpec(
        "J367-01",
        "the namespaced list routes show the objects a user created",
        journey="rest-more",
        description="The real operator's namespaced list GET routes "
                    "(agents/, agentsessions/, agenttemplates/, cronjobs/, "
                    "jobs/) are proven by content: each shows the object this "
                    "case created, and the single-item agenttemplates/{name} "
                    "echoes its name. Real only: needs a live operator server "
                    "and agents/jobs.",
        run=_lists,
        capabilities=[],
        replaces=["case_rest_150_list_agents_in_namespace",
                  "case_rest_151_list_jobs_in_namespace"],
    ),
    CaseSpec(
        "J367-02",
        "DELETE a Project and a namespaced Role over the operator REST API",
        journey="rest-more",
        description="A Project and a namespaced Role are created, then each is "
                    "deleted over the operator REST API; the Project's absence "
                    "from the cluster store and the Role's 404 on GET prove the "
                    "delete effect. Real only: needs a live operator server.",
        run=_deletes,
        capabilities=[],
        replaces=["case_rest_160_delete_project",
                  "case_rest_161_delete_role"],
    ),
]
