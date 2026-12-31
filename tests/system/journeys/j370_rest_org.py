"""Journey J370: name previews, roles, team move and cron trigger (J370).

A single operator drives the organisation and scheduling routes of the operator
REST API against the real cluster: the agentsession/job name preview routes, the
AgentTemplate create route, the role create/available/update routes (Role and
ClusterRole), the team member move route and the CronJob trigger route. Each is
proven by its CONTENT or EFFECT (rule 2): name previews by the derived resource
name, creates and updates by the object reading back with the sent values, the
role availability toggle by its answer, the team move by the agent's teamRef in
the cluster store, and the cron trigger by a child Job carrying the cronjob
label, polled until the controller has done the work (lesson 1).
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


def _as_admin(ctx) -> None:
    if getattr(ctx.env, "mode", "") == "real":
        ctx.env.rest._role_token = ""


def _ns_path(ctx, res) -> str:
    return "/api/v1/namespaces/%s/%s/" % (_ns(ctx), res)


def _ns_item(ctx, res, name) -> str:
    return "/api/v1/namespaces/%s/%s/%s" % (_ns(ctx), res, name)


def _agent_ready(ctx, name) -> None:
    poll_until(lambda: ctx.env.rest.get_json(
        "/api/v1/namespaces/%s/agents/%s/worker/info" % (_ns(ctx), name))[0] == 200,
        timeout=240, interval=2.0, desc="agent %s ready" % name)


# ---------------------------------------------------------------------------
# J70-01: the name preview routes derive a DNS-safe resource name, and the
# AgentTemplate create route stores the created template.
# ---------------------------------------------------------------------------
def _previews(ctx, engine) -> None:
    _as_admin(ctx)
    agent = "j70-preview"
    tmpl = "j70-tmpl-%s" % engine

    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind(
            "agenttemplate", tmpl, _ns(ctx)), "delete template")

        # agentsession name preview (authz:108).
        code, sess = ctx.env.rest.post_json(
            _ns_path(ctx, "agentsessions") + "name-preview",
            {"displayName": "My Case Job", "agentName": agent})
        ctx.assert_eq("j70.sess.preview.status", code, 200)
        sess_name = (sess or {}).get("name", "")
        ctx.assert_true("j70.sess.preview.derived",
                        sess_name == "my-case-job-" + agent,
                        "expected 'my-case-job-%s', got %r" % (agent, sess_name))
        ctx.prove("rest",
                  "POST /api/v1/namespaces/{namespace}/agentsessions/name-preview",
                  sess_name, "my-case-job-" + agent,
                  "the agentsession preview derives the DNS-safe name")

        # job name preview (authz:43).
        code, job = ctx.env.rest.post_json(
            _ns_path(ctx, "jobs") + "name-preview",
            {"displayName": "My Case Job", "agentName": agent})
        ctx.assert_eq("j70.job.preview.status", code, 200)
        job_name = (job or {}).get("name", "")
        ctx.assert_true("j70.job.preview.derived",
                        job_name == "my-case-job-" + agent,
                        "expected 'my-case-job-%s', got %r" % (agent, job_name))
        ctx.prove("rest",
                  "POST /api/v1/namespaces/{namespace}/jobs/name-preview",
                  job_name, "my-case-job-" + agent,
                  "the job preview derives the DNS-safe name")

        # AgentTemplate create (authz:98, trailing slash; full manifest).
        code, made = ctx.env.rest.post_json(
            _ns_path(ctx, "agenttemplates"),
            {"metadata": {"name": tmpl, "namespace": _ns(ctx)},
             "spec": {"engine": "opencode"}})
        ctx.assert_eq("j70.template.create.status", code, 201)
        code, item = ctx.env.rest.get_json(_ns_item(ctx, "agenttemplates", tmpl))
        got_name = (item or {}).get("metadata", {}).get("name") or ""
        ctx.prove("rest",
                  "POST /api/v1/namespaces/{namespace}/agenttemplates/",
                  got_name == tmpl, True,
                  "the created agenttemplate reads back by name")


# ---------------------------------------------------------------------------
# J70-02: roles — create, availability toggle and update (Role and ClusterRole),
# each proven by the read-back rules or the availability answer.
# ---------------------------------------------------------------------------
def _roles(ctx, engine) -> None:
    _as_admin(ctx)
    role = "j70-role-%s" % engine
    cr = "j70-cl-%s" % engine
    rules_a = [{"apiGroups": [""], "resources": ["jobs"], "verbs": ["get", "list"]}]
    rules_b = [{"apiGroups": [""], "resources": ["cronjobs"], "verbs": ["get"]}]

    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("role", role, _ns(ctx)),
                    "delete role")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("clusterrole", cr, _ns(ctx)),
                    "delete clusterrole")

        # Create a namespaced Role (authz:236, trailing slash).
        code, made = ctx.env.rest.post_json(
            _ns_path(ctx, "roles"), {"name": role, "rules": rules_a})
        ctx.assert_eq("j70.role.create.status", code, 201)
        code, item = ctx.env.rest.get_json(_ns_item(ctx, "roles", role))
        ctx.prove("rest", "POST /api/v1/namespaces/{namespace}/roles/",
                  (item or {}).get("rules"), rules_a,
                  "the created role reads back with its rules")

        # Availability toggle (authz:240): the answer carries the delivered value.
        code, avail = ctx.env.rest.post_json(
            _ns_item(ctx, "roles", role) + "/available", {"available": True})
        ctx.assert_eq("j70.role.available.status", code, 200)
        ctx.prove("rest",
                  "POST /api/v1/namespaces/{namespace}/roles/{name}/available",
                  (avail or {}).get("available"), True,
                  "the role availability toggle answers its delivered value")

        # Update the Role (authz:238): PUT requires a resourceVersion.
        code, item = ctx.env.rest.get_json(_ns_item(ctx, "roles", role))
        rv = (item or {}).get("resourceVersion", "")
        code, _h, _b = ctx.env.rest.put(
            _ns_item(ctx, "roles", role),
            {"name": role, "resourceVersion": rv, "rules": rules_b})
        ctx.assert_eq("j70.role.update.status", code, 200)
        code, item = ctx.env.rest.get_json(_ns_item(ctx, "roles", role))
        ctx.prove("rest", "PUT /api/v1/namespaces/{namespace}/roles/{name}",
                  (item or {}).get("rules"), rules_b,
                  "PUT replaces the role rules")

        # ClusterRole update (authz:244): create then PUT with a resourceVersion.
        code, made = ctx.env.rest.post_json(
            "/api/v1/clusterroles", {"name": cr, "rules": rules_a})
        ctx.assert_eq("j70.clusterrole.create.status", code, 201)
        code, item = ctx.env.rest.get_json("/api/v1/clusterroles/%s" % cr)
        rv = (item or {}).get("resourceVersion", "")
        code, _h, _b = ctx.env.rest.put(
            "/api/v1/clusterroles/%s" % cr,
            {"name": cr, "resourceVersion": rv, "rules": rules_b})
        ctx.assert_eq("j70.clusterrole.update.status", code, 200)
        code, item = ctx.env.rest.get_json("/api/v1/clusterroles/%s" % cr)
        ctx.prove("rest", "PUT /api/v1/clusterroles/{name}",
                  (item or {}).get("rules"), rules_b,
                  "PUT replaces the ClusterRole rules")


# ---------------------------------------------------------------------------
# J70-03: the team member move route moves an agent to the target Team, proven
# by the agent's teamRef in the cluster store.
# ---------------------------------------------------------------------------
def _team_move(ctx, engine) -> None:
    _as_admin(ctx)
    agent = "j70-ag-%s" % engine
    target = "j70-target-%s" % engine

    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agent", agent, _ns(ctx)),
                    "delete agent")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("team", target, _ns(ctx)),
                    "delete team")
        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1", "kind": "Team",
            "metadata": {"name": target, "namespace": _ns(ctx)},
            "spec": {"displayName": target}})
        ctx.env.cluster.create_agent(agent, _ns(ctx), {"engine": engine})
        _agent_ready(ctx, agent)

        code, moved = ctx.env.rest.post_json(
            "/api/v1/namespaces/%s/teams/%s/members/%s/move"
            % (_ns(ctx), target, agent),
            {"targetTeam": target})
        ctx.assert_eq("j70.team.move.status", code, 200)
        got = ctx.env.cluster.get("agent", agent, _ns(ctx)) or {}
        team_ref = ((got.get("spec") or {}).get("teamRef") or {}).get("name", "")
        ctx.prove("rest",
                  "POST /api/v1/namespaces/{namespace}/teams/{group}/members/{agent}/move",
                  team_ref, target,
                  "the move sets the agent's teamRef to the target team")


# ---------------------------------------------------------------------------
# J70-04: the CronJob trigger route creates a child Job carrying the cronjob
# label, polled until the controller has done the work.
# ---------------------------------------------------------------------------
def _cron_trigger(ctx, engine) -> None:
    _as_admin(ctx)
    cron = "j70-cron-%s" % engine

    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("cronjob", cron, _ns(ctx)),
                    "delete cronjob")
        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob",
            "metadata": {"name": cron, "namespace": _ns(ctx)},
            "spec": {"schedule": "0 0 * * *", "concurrencyPolicy": "Allow",
                     "suspend": False,
                     "jobTemplate": {"spec": {
                         "agentRef": {"name": "mock-agent"},
                         "project": "mock-project", "model": "mock-model-a"}}}})

        code, _b = ctx.env.rest.post_json(
            _ns_item(ctx, "cronjobs", cron) + "/trigger")
        ctx.assert_eq("j70.cron.trigger.status", code, 200)

        def _child_job() -> bool:
            for j in ctx.env.cluster.list("job", _ns(ctx)):
                labels = (j.get("metadata") or {}).get("labels") or {}
                if labels.get("kubeadp.io/cronjob") == cron:
                    return True
            return False

        try:
            poll_until(_child_job, timeout=120, interval=2.0,
                       desc="cronjob created its child job")
            child_present = True
        except TimeoutError:
            # The fault-injecting stub never creates the child Job, so this
            # falls through to the prove below, which then fails cleanly.
            child_present = False
        ctx.prove("rest",
                  "POST /api/v1/namespaces/{namespace}/cronjobs/{name}/trigger",
                  child_present, True,
                  "trigger creates a child job labelled with the cronjob")


CASES = [
    CaseSpec(
        "J370-01",
        "the name preview and agenttemplate create routes",
        journey="rest-org",
        description="The agentsession and job name preview routes derive a "
                    "DNS-safe resource name from displayName+agentName, and the "
                    "agenttemplate create route stores a created template that "
                    "reads back by name. Runs on the test cluster.",
        run=_previews,
        capabilities=[],
        replaces=[],
    ),
    CaseSpec(
        "J370-02",
        "role create, availability toggle and update routes",
        journey="rest-org",
        description="A namespaced Role and a ClusterRole are created, their "
                    "availability toggles answer, and both are updated over PUT "
                    "with a resourceVersion, proven by the read-back rules. "
                    "Runs on the test cluster.",
        run=_roles,
        capabilities=[],
        replaces=[],
    ),
    CaseSpec(
        "J370-03",
        "the team member move route",
        journey="rest-org",
        description="A member move request sends an agent to a target Team, "
                    "proven by the agent's teamRef in the cluster store. Runs "
                    "on the test cluster.",
        run=_team_move,
        capabilities=["agent"],
        replaces=[],
    ),
    CaseSpec(
        "J370-04",
        "the cronjob trigger route",
        journey="rest-org",
        description="A cronjob trigger request makes the controller create a "
                    "child Job labelled with the cronjob, polled until present. "
                    "Runs on the test cluster.",
        run=_cron_trigger,
        capabilities=[],
        replaces=[],
    ),
]
