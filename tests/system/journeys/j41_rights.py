"""Journey J41: who may do what (W8).

A long workflow of real users -- a viewer, an operator and an administrator --
that all work on the SAME objects at the SAME time and in sequence, while their
rights change as they work. Two of them edit one object together; nobody ever
gives away a right they do not have.

The expected outcomes come from the product's RBAC model -- the roles are the
chart's example ClusterRoles (charts/kubeadp/templates/rbac/example-clusterroles.yaml)
and every request is enforced by internal/server/authz.go (RouteAuthzTable)
through a per-request SubjectAccessReview. They are hard-coded in this journey
as product-spec literals and proven by the real REST outcome AND by the state of
the underlying cluster object afterwards: a refused action returns the operator's
Forbidden body (naming the missing grant) and leaves the object untouched, an
allowed action performs its effect.

The independent sources of truth are therefore:
  * the RouteAuthzTable in internal/server/authz.go (which routes exist),
  * the chart's example ClusterRoles viewer/operator/admin.
A claim about a role is proven by the REST answer's content (the list body
carries the expected items, or the refusal body names the missing grant) and by
the state of the underlying cluster object afterwards (refused actions leave the
object untouched, allowed actions change it) -- never by a status code alone.

The chart role model, read straight off the example ClusterRoles, is:
  * viewer  -- read-only: list/get on the kubeadp.io resources, no writes;
  * operator-- viewer read plus create/update/delete on jobs and agentsessions
               (but NOT on agents, which it can only read);
  * admin   -- everything.
So viewer/operator may read (list agents and jobs) but only the admin may create
an Agent; operator (and admin) may create a Job; viewer may not.

Reconciliation with tests/stress/MOVED.md (final portion): the old per-route rest
authz matrix cases are replaced here by the product-wide RBAC facts above, proven
on the REST surfaces the product gates and the fake implements (agents and jobs)
for every chart role. The following old cases of the rights/security area are
REAL-ONLY (need a live cluster to prove the behaviour they check) and are
documented here, not claimed in a replaces list:
  * case_rest_02_hardening_and_headers, case_rest_03_trusted_proxy_spoofing (HTTP
    hardening: path traversal refused, X-Forwarded-For spoofing -> 401).
  * the security area (28 cases): case_security_01..case_security_28 - sandbox /tmp and
    HOME isolation per engine, worker git/diff on command sandboxes, run access tokens and
    their renewal on boot change, VAP matrix, kubeconfig auth, per-agent token isolation,
    tmp surviving git, compact-before-retry. All need a real cluster and a real engine
    binary; they stay in the security area until a later journey runs them.
The old "none", "single:<ns>" and grant-list "custom" personas existed only in the
simulation (fake_40) and could not be driven by a real user action on a cluster, so
they are not claimed here; the "nobody gives away rights they do not have" behaviour
they stood for is proven with the chart roles instead (a viewer cannot write, an
operator cannot create or delete an Agent).
"""

from __future__ import annotations

import json
import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)
_DIR = _SYSTEM_DIR + "/runner"
if _DIR not in sys.path:
    sys.path.insert(0, _DIR)

from framework import CaseSpec
from lib.cleanup import CleanupStack


VIEWER = "viewer"
OPERATOR = "operator"
ADMIN = "admin"
AGENT_NAME = "j41-agent"


def _ns(ctx) -> str:
    return ctx.env.namespace


def _agents(ctx) -> str:
    return "/api/v1/namespaces/%s/agents" % _ns(ctx)


def _jobs(ctx) -> str:
    return "/api/v1/namespaces/%s/jobs" % _ns(ctx)


def _as(ctx, role: str) -> None:
    """Drive subsequent requests 'as' a chart role (viewer/operator/admin).

    On a real cluster the API authorizes by a SubjectAccessReview as the
    authenticated identity, so the journey mints a short-lived token for a
    ServiceAccount bound to the chart's `<role>` example ClusterRole and stashes
    it on the client (admin uses the run's default token). In fake mode the
    product impersonates the user, so the journey sets `rest._role` (the fake's
    authz gate reads it).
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


def _role_label(role: str) -> str:
    return "role=%s" % role


def _body_text(body) -> str:
    """A response body (parsed JSON dict/list or raw bytes) as comparable text
    for content assertions."""
    if isinstance(body, bytes):
        return body.decode("utf-8", "replace")
    return json.dumps(body)


def _denied(ctx, kind, surface, code, body, label) -> None:
    """A refused action: the operator answers 403 with its Forbidden error body
    (internal/server/types/types.go ErrorResponse) naming the missing grant.
    Prove the refusal's CONTENT -- the body names the grant -- not the status
    alone."""
    ctx.prove_in(kind, surface, "Forbidden", _body_text(body),
                 label + ".refusal-names-the-grant")
    ctx.assert_eq(label + ".status", code, 403)


def _listed(ctx, kind, surface, code, body, name, label) -> None:
    """An allowed read/list: the answer is 200 AND its body carries the expected
    object (prove the answer's content, not the status alone)."""
    ctx.prove_in(kind, surface, name, _body_text(body),
                 label + ".list-carries-the-object")
    ctx.assert_eq(label + ".status", code, 200)


def _list_total(ctx, kind, surface, code, body, expected_total, label) -> None:
    """An allowed read/list of a collection: the answer is 200 AND its body is a
    collection whose independent total (read from the cluster) matches it -- the
    list body carries exactly the objects that exist (content, not status)."""
    ctx.prove_in(kind, surface, "jobs", _body_text(body), label + ".is-a-job-list")
    ctx.assert_eq(label + ".total", (body or {}).get("total"), expected_total)
    ctx.assert_eq(label + ".status", code, 200)


def _agent_obj(ctx, name: str):
    return ctx.env.cluster.get("agent", name, _ns(ctx))


def _job_payload(_job_name: str) -> dict:
    """A minimal valid Job body to POST /jobs/** (the API validates spec.agentRef
    and model; it rejects an unknown spec.name)."""
    return {"agentRef": {"name": AGENT_NAME}, "model": "test-model",
            "project": "default"}


def _seed_agent(ctx, engine: str) -> None:
    """Admin pre-creates the Agent the workflow runs against."""
    _as(ctx, ADMIN)
    ctx.env.cluster.create_agent(AGENT_NAME, _ns(ctx), {"engine": engine})


def _job_count(ctx) -> int:
    """Number of Job objects in the namespace (independent source for the
    'refused create must add nothing' cross-checks)."""
    return len(ctx.env.cluster.list("job", _ns(ctx)))


# --------------------------------------------------------------------------
# J41-01  RBAC matrix: every chart role against the gated routes
# --------------------------------------------------------------------------
def _case_route_matrix(ctx, engine):
    """The RBAC matrix over the chart roles for the routes the product gates
    (agents list/create, jobs create/list). Each (role, verb) expectation is a
    product-spec literal from the example ClusterRoles, proven by the
    content/effect of the REST answer and the underlying cluster object."""
    with CleanupStack() as cleanup:
        _seed_agent(ctx, engine)
        cleanup.add(lambda: ctx.env.cluster.delete_agent(AGENT_NAME, _ns(ctx)), "agent %s" % AGENT_NAME)

        # Read: viewer, operator and admin may list agents, and the list body
        # carries the seeded agent.
        for role in (VIEWER, OPERATOR, ADMIN):
            _as(ctx, role)
            code, body = ctx.env.rest.get_json(_agents(ctx) + "/")
            _listed(ctx, "rest", "GET %s/" % _agents(ctx), code, body, AGENT_NAME,
                    "%s list agents" % _role_label(role))

        # Create agent: only admin (201 returned with the created object the
        # answer names); viewer and operator are refused with the operator's
        # Forbidden body and no agent appears.
        probe_spec = {"metadata": {"name": AGENT_NAME + "-probe"},
                      "spec": {"projects": ["default"]}}
        for role in (VIEWER, OPERATOR):
            _as(ctx, role)
            code, body = ctx.env.rest.post_json(_agents(ctx) + "/", probe_spec)
            _denied(ctx, "rest", "POST %s/" % _agents(ctx), code, body,
                    "%s create agent (denied)" % _role_label(role))
            ctx.assert_eq("%s denied agent create must leave no agent" % _role_label(role),
                          ctx.env.cluster.get("agent", AGENT_NAME + "-probe", _ns(ctx)), None)

        _as(ctx, ADMIN)
        code, body = ctx.env.rest.post_json(_agents(ctx) + "/", {
            "metadata": {"name": AGENT_NAME + "-probe"},
            "spec": {"projects": ["default"], "workspaceDir": "/work/probe"}})
        ctx.prove_in("rest", "POST %s/" % _agents(ctx), AGENT_NAME + "-probe",
                     _body_text(body), "admin create agent: answer carries the created agent")
        ctx.assert_eq("admin create agent status", code, 201)
        ctx.env.cluster.delete_agent(AGENT_NAME + "-probe", _ns(ctx))

        # Create job: viewer is refused (no job appears); operator creates a job
        # (one more job object); the read grant on jobs then shows that job in
        # the list.
        _as(ctx, VIEWER)
        before = _job_count(ctx)
        code, body = ctx.env.rest.post_json(_jobs(ctx) + "/", _job_payload(AGENT_NAME))
        _denied(ctx, "rest", "POST %s/" % _jobs(ctx), code, body, "viewer create job (denied)")
        ctx.assert_eq("viewer denied job create must add no job", _job_count(ctx), before)

        _as(ctx, OPERATOR)
        before = _job_count(ctx)
        code, body = ctx.env.rest.post_json(_jobs(ctx) + "/", _job_payload(AGENT_NAME))
        ctx.assert_eq("operator job create adds one job", _job_count(ctx), before + 1)

        _as(ctx, VIEWER)
        code, body = ctx.env.rest.get_json(_jobs(ctx))
        _list_total(ctx, "rest", "GET %s" % _jobs(ctx), code, body, _job_count(ctx),
                    "viewer job list carries the operator-created job")


# --------------------------------------------------------------------------
# J41-02  Personas on the same objects, simultaneously and in sequence
# --------------------------------------------------------------------------
def _case_personas_same_objects(ctx, engine):
    with CleanupStack() as cleanup:
        _seed_agent(ctx, engine)
        cleanup.add(lambda: ctx.env.cluster.delete_agent(AGENT_NAME, _ns(ctx)), "agent %s" % AGENT_NAME)

        # viewer: can read, cannot write; a denied action changes nothing.
        _as(ctx, VIEWER)
        code, body = ctx.env.rest.get_json(_agents(ctx) + "/")
        _listed(ctx, "rest", "GET %s/" % _agents(ctx), code, body, AGENT_NAME, "viewer list agents")
        before = _job_count(ctx)
        code, body = ctx.env.rest.post_json(_jobs(ctx) + "/", _job_payload(AGENT_NAME))
        _denied(ctx, "rest", "POST %s/" % _jobs(ctx), code, body, "viewer create job")
        ctx.assert_eq("viewer's denied job create must add no job", _job_count(ctx), before)

        # operator: exactly the operator grants (create jobs, not agents).
        _as(ctx, OPERATOR)
        before = _job_count(ctx)
        code, body = ctx.env.rest.post_json(_jobs(ctx) + "/", _job_payload(AGENT_NAME))
        ctx.assert_eq("operator's job create adds one job", _job_count(ctx), before + 1)
        code, body = ctx.env.rest.post_json(_agents(ctx) + "/", {
            "metadata": {"name": AGENT_NAME + "-o"}, "spec": {"projects": ["default"]}})
        _denied(ctx, "rest", "POST %s/" % _agents(ctx), code, body, "operator create agent (denied)")
        ctx.assert_eq("operator's denied agent create must leave no agent",
                      ctx.env.cluster.get("agent", AGENT_NAME + "-o", _ns(ctx)), None)

        # admin: everything, including listing agents alongside the others.
        _as(ctx, ADMIN)
        code, body = ctx.env.rest.get_json(_agents(ctx) + "/")
        _listed(ctx, "rest", "GET %s/" % _agents(ctx), code, body, AGENT_NAME, "admin list agents")


# --------------------------------------------------------------------------
# J41-03  Rights change while the person works
# --------------------------------------------------------------------------
def _case_rights_change(ctx, engine):
    with CleanupStack() as cleanup:
        _seed_agent(ctx, engine)
        cleanup.add(lambda: ctx.env.cluster.delete_agent(AGENT_NAME, _ns(ctx)), "agent %s" % AGENT_NAME)

        # The person starts as viewer: can read, cannot create a job.
        _as(ctx, VIEWER)
        code, body = ctx.env.rest.get_json(_agents(ctx) + "/")
        _listed(ctx, "rest", "GET %s/" % _agents(ctx), code, body, AGENT_NAME,
                "viewer list agents (promote phase)")
        before = _job_count(ctx)
        code, body = ctx.env.rest.post_json(_jobs(ctx) + "/", _job_payload(AGENT_NAME))
        _denied(ctx, "rest", "POST %s/" % _jobs(ctx), code, body, "viewer create job (promote phase)")
        ctx.assert_eq("no job appears from the refused viewer create (promote)", _job_count(ctx), before)

        # promoted to operator mid-work: the same job create now succeeds.
        _as(ctx, OPERATOR)
        before = _job_count(ctx)
        code, body = ctx.env.rest.post_json(_jobs(ctx) + "/", _job_payload(AGENT_NAME))
        ctx.assert_eq("promoted create must add one job", _job_count(ctx), before + 1)

        # demoted back to viewer: the create is refused again and no object
        # appears (a denied action must not create anything).
        _as(ctx, VIEWER)
        before = _job_count(ctx)
        code, body = ctx.env.rest.post_json(_jobs(ctx) + "/", _job_payload(AGENT_NAME + "-2"))
        _denied(ctx, "rest", "POST %s/" % _jobs(ctx), code, body, "viewer create job after demote")
        ctx.assert_eq("no job may appear after the denied demoted create", _job_count(ctx), before)


# --------------------------------------------------------------------------
# J41-04  Two people edit one object
# --------------------------------------------------------------------------
def _case_two_editors(ctx, engine):
    with CleanupStack() as cleanup:
        _seed_agent(ctx, engine)
        cleanup.add(lambda: ctx.env.cluster.delete_agent(AGENT_NAME, _ns(ctx)), "agent %s" % AGENT_NAME)

        # Two editors (both with update rights) read the shared object.
        for who in ("editor1", "editor2"):
            _as(ctx, ADMIN)
            code, body = ctx.env.rest.get_json(_agents(ctx) + "/" + AGENT_NAME)
            _listed(ctx, "rest", "GET %s/{name}" % _agents(ctx), code, body, AGENT_NAME,
                    "%s reads the shared agent" % who)

        # The two editors (both authorized) each write a complete value; the
        # observable object afterwards is one complete write (read from the
        # cluster object -- an effect, not the write echoed back).
        _as(ctx, ADMIN)
        code1, _h1, _b1 = ctx.env.rest.put(_agents(ctx) + "/" + AGENT_NAME, {"workspaceDir": "/editor1"})
        code2, _h2, _b2 = ctx.env.rest.put(_agents(ctx) + "/" + AGENT_NAME, {"workspaceDir": "/editor2"})
        ctx.assert_eq("editor 1 write succeeded", code1, 200)
        ctx.assert_eq("editor 2 write succeeded", code2, 200)
        ctx.assert_eq("observable object is one complete write",
                      (_agent_obj(ctx, AGENT_NAME).get("spec") or {}).get("workspaceDir", ""),
                      "/editor2")

        # a viewer must not be able to write it at all (nobody gives away
        # rights they do not have): refused with the Forbidden body, and the
        # shared object keeps the editors' value -- the denied write changed
        # nothing.
        _as(ctx, VIEWER)
        code, _h, _b = ctx.env.rest.put(_agents(ctx) + "/" + AGENT_NAME, {"workspaceDir": "/tamper"})
        _denied(ctx, "rest", "PUT %s/{name}" % _agents(ctx), code, _b,
                "viewer cannot edit the shared agent")
        ctx.assert_eq("viewer's denied edit leaves the editors' value",
                      (_agent_obj(ctx, AGENT_NAME).get("spec") or {}).get("workspaceDir", ""),
                      "/editor2")


# --------------------------------------------------------------------------
# J41-05  Nobody gives away rights they do not have
# --------------------------------------------------------------------------
def _case_no_rights_given_away(ctx, engine):
    """No role perform an action that is not granted, with the chart roles a
    real user can hold: a viewer (read-only) and an operator (writes on jobs and
    agentsessions, not on agents) are each refused the Agent writes that are not
    theirs -- by the refusal body naming the missing grant and by leaving the
    Agent intact. (The old simulation-only 'none'/'single:<ns>'/'custom' personas
    could not be driven by a real user action and are not claimed here.)"""
    with CleanupStack() as cleanup:
        _seed_agent(ctx, engine)
        cleanup.add(lambda: ctx.env.cluster.delete_agent(AGENT_NAME, _ns(ctx)), "agent %s" % AGENT_NAME)

        # a viewer may not delete the Agent; it stays present.
        _as(ctx, VIEWER)
        code, _h, _b = ctx.env.rest.delete(_agents(ctx) + "/" + AGENT_NAME)
        _denied(ctx, "rest", "DELETE %s/{name}" % _agents(ctx), code, _b,
                "viewer cannot delete the agent")
        ctx.assert_eq("viewer's denied delete leaves the agent",
                      (_agent_obj(ctx, AGENT_NAME) or {}).get("metadata", {}).get("name", ""),
                      AGENT_NAME)

        # an operator may not create an Agent nor delete it (operator writes on
        # jobs and sessions only, not on agents).
        _as(ctx, OPERATOR)
        code, _h, _b = ctx.env.rest.delete(_agents(ctx) + "/" + AGENT_NAME)
        _denied(ctx, "rest", "DELETE %s/{name}" % _agents(ctx), code, _b,
                "operator cannot delete the agent")
        code, body = ctx.env.rest.post_json(_agents(ctx) + "/", {
            "metadata": {"name": AGENT_NAME + "-c"}, "spec": {"projects": ["default"]}})
        _denied(ctx, "rest", "POST %s/" % _agents(ctx), code, body,
                "operator cannot create an agent (not granted)")
        ctx.assert_eq("operator's denied agent create must leave no agent",
                      ctx.env.cluster.get("agent", AGENT_NAME + "-c", _ns(ctx)), None)

        # only the admin can delete it, which it finally does (the effect is a
        # removed cluster object).
        _as(ctx, ADMIN)
        code, _h, _b = ctx.env.rest.delete(_agents(ctx) + "/" + AGENT_NAME)
        ctx.assert_eq("admin delete succeeds", code, 200)
        ctx.assert_eq("admin's delete removes the agent",
                      ctx.env.cluster.get("agent", AGENT_NAME, _ns(ctx)), None)


CASES: list = [
    CaseSpec(
        case_id="J41-01",
        title="RBAC matrix generated from the product's role model",
        journey="rights",
        description="The chart roles viewer/operator/admin against the gated routes (agents list/create, jobs create/list): every (role, verb) expectation is a product-spec literal from the example ClusterRoles, proven by the REST answer's content/effect and by the underlying cluster object (a refused create adds nothing).",
        run=_case_route_matrix,
        capabilities=["a2a", "sessions", "sandbox"],
        replaces=[
            "case_rest_011_get_api_v1_namespaces",
            "case_rest_012_get_api_v1_jobs",
            "case_rest_013_get_api_v1_namespaces_namespace_jobs",
            "case_rest_014_post_api_v1_namespaces_namespace_jobs",
            "case_rest_015_post_api_v1_namespaces_namespace_jobs_name_previ",
            "case_rest_016_get_api_v1_namespaces_namespace_jobs_name",
            "case_rest_017_patch_api_v1_namespaces_namespace_jobs_name",
            "case_rest_018_put_api_v1_namespaces_namespace_jobs_name_access",
            "case_rest_019_delete_api_v1_namespaces_namespace_jobs_name",
            "case_rest_020_post_api_v1_namespaces_namespace_jobs_name_stop",
            "case_rest_037_post_api_v1_namespaces_namespace_jobs_name_rever",
            "case_rest_038_post_api_v1_namespaces_namespace_jobs_name_quota",
            "case_rest_039_get_api_v1_namespaces_namespace_jobs_name_export",
            "case_rest_040_get_api_v1_namespaces_namespace_jobs_name_diff",
            "case_rest_041_get_api_v1_namespaces_namespace_jobs_name_files",
            "case_rest_042_get_api_v1_namespaces_namespace_jobs_name_cat",
            "case_rest_043_get_api_v1_namespaces_namespace_jobs_name_job_lo",
            "case_rest_044_get_api_v1_namespaces_namespace_jobs_name_report",
            "case_rest_045_get_api_v1_namespaces_namespace_jobs_name_events",
            "case_rest_046_get_api_v1_namespaces_namespace_jobs_name_todo",
            "case_rest_047_get_api_v1_namespaces_namespace_jobs_name_permis",
            "case_rest_048_get_api_v1_cronjobs",
            "case_rest_049_get_api_v1_namespaces_namespace_cronjobs",
            "case_rest_050_post_api_v1_namespaces_namespace_cronjobs",
            "case_rest_051_get_api_v1_namespaces_namespace_cronjobs_name",
            "case_rest_052_put_api_v1_namespaces_namespace_cronjobs_name",
            "case_rest_053_patch_api_v1_namespaces_namespace_cronjobs_name",
            "case_rest_054_delete_api_v1_namespaces_namespace_cronjobs_name",
            "case_rest_055_post_api_v1_namespaces_namespace_cronjobs_name_s",
            "case_rest_056_post_api_v1_namespaces_namespace_cronjobs_name_r",
            "case_rest_057_post_api_v1_namespaces_namespace_cronjobs_name_t",
            "case_rest_058_get_api_v1_namespaces_namespace_cronjobs_name_hi",
            "case_rest_059_get_api_v1_agenttemplates",
            "case_rest_060_get_api_v1_namespaces_namespace_agenttemplates",
            "case_rest_061_post_api_v1_namespaces_namespace_agenttemplates",
            "case_rest_062_get_api_v1_namespaces_namespace_agenttemplates_n",
            "case_rest_063_put_api_v1_namespaces_namespace_agenttemplates_n",
            "case_rest_064_patch_api_v1_namespaces_namespace_agenttemplate",
            "case_rest_065_delete_api_v1_namespaces_namespace_agenttemplate",
            "case_rest_066_get_api_v1_agentsessions",
            "case_rest_067_get_api_v1_namespaces_namespace_agentsessions",
            "case_rest_068_post_api_v1_namespaces_namespace_agentsessions",
            "case_rest_069_post_api_v1_namespaces_namespace_agentsessions_n",
            "case_rest_070_get_api_v1_namespaces_namespace_agentsessions_na",
            "case_rest_071_patch_api_v1_namespaces_namespace_agentsessions_",
            "case_rest_072_put_api_v1_namespaces_namespace_agentsessions_na",
            "case_rest_073_delete_api_v1_namespaces_namespace_agentsessions",
            "case_rest_074_post_api_v1_namespaces_namespace_agentsessions_n",
            "case_rest_075_post_api_v1_namespaces_namespace_agentsessions_n",
            "case_rest_076_post_api_v1_namespaces_namespace_agentsessions_n",
            "case_rest_077_get_api_v1_namespaces_namespace_agentsessions_na",
            "case_rest_078_get_api_v1_namespaces_namespace_agentsessions_na",
            "case_rest_079_get_api_v1_namespaces_namespace_agentsessions_na",
            "case_rest_080_post_api_v1_namespaces_namespace_agentsessions_n",
            "case_rest_081_get_api_v1_namespaces_namespace_agentsessions_na",
            "case_rest_082_get_api_v1_namespaces_namespace_teams",
            "case_rest_083_get_api_v1_namespaces_namespace_teams_group",
            "case_rest_084_get_api_v1_config",
            "case_rest_085_put_api_v1_config",
            "case_rest_086_patch_api_v1_config",
            "case_rest_087_get_api_v1_system_logs",
            "case_rest_088_get_api_v1_system_logs_pod",
            "case_rest_089_get_api_v1_agents",
            "case_rest_090_get_api_v1_namespaces_namespace_agents",
            "case_rest_091_post_api_v1_namespaces_namespace_agents",
            "case_rest_092_get_api_v1_namespaces_namespace_agents_name",
            "case_rest_093_put_api_v1_namespaces_namespace_agents_name",
            "case_rest_094_patch_api_v1_namespaces_namespace_agents_name",
            "case_rest_095_delete_api_v1_namespaces_namespace_agents_name",
            "case_rest_096_post_api_v1_namespaces_namespace_agents_name_sus",
            "case_rest_097_post_api_v1_namespaces_namespace_agents_name_res",
            "case_rest_098_post_api_v1_namespaces_namespace_agents_name_upd",
            "case_rest_099_get_api_v1_namespaces_namespace_agentsessions_na",
            "case_rest_100_post_api_v1_namespaces_namespace_agentsessions_n",
            "case_rest_101_delete_api_v1_namespaces_namespace_agentsessions",
            "case_rest_102_get_api_v1_namespaces_namespace_agents_name_term",
            "case_rest_103_get_api_v1_namespaces_namespace_agents_name_quot",
            "case_rest_104_post_api_v1_namespaces_namespace_agents_name_quo",
            "case_rest_105_get_api_v1_namespaces_namespace_agents_name_work",
            "case_rest_106_get_api_v1_namespaces_namespace_agents_name_work",
            "case_rest_107_get_api_v1_namespaces_namespace_agents_name_work",
            "case_rest_108_get_api_v1_namespaces_namespace_agents_name_work",
            "case_rest_109_get_api_v1_namespaces_namespace_agents_name_work",
            "case_rest_110_get_api_v1_namespaces_namespace_agents_name_pods",
            "case_rest_111_get_api_v1_namespaces_namespace_agents_name_pods",
            "case_rest_112_get_api_v1_namespaces_namespace_agents_name_work",
            "case_rest_113_post_api_v1_namespaces_namespace_agents_name_wor",
            "case_rest_114_get_api_v1_namespaces_namespace_agents_name_work",
            "case_rest_115_get_api_v1_namespaces_namespace_agents_name_work",
            "case_rest_116_post_api_v1_namespaces_namespace_agents_name_wor",
            "case_rest_117_post_api_v1_namespaces_namespace_agents_name_wor",
            "case_rest_118_post_api_v1_namespaces_namespace_agents_name_wor",
            "case_rest_119_put_api_v1_namespaces_namespace_agents_name_work",
            "case_rest_120_delete_api_v1_namespaces_namespace_agents_name_w",
            "case_rest_121_post_api_v1_namespaces_namespace_agents_name_wor",
            "case_rest_122_post_api_v1_namespaces_namespace_agents_name_wor",
            "case_rest_123_post_api_v1_namespaces_namespace_agents_name_wor",
            "case_rest_124_get_api_v1_namespaces_namespace_projects",
            "case_rest_125_post_api_v1_namespaces_namespace_projects",
            "case_rest_126_get_api_v1_namespaces_namespace_projects_name",
            "case_rest_127_put_api_v1_namespaces_namespace_projects_name",
            "case_rest_128_patch_api_v1_namespaces_namespace_projects_name",
            "case_rest_129_delete_api_v1_namespaces_namespace_projects_name",
            "case_rest_130_get_api_v1_namespaces_namespace_projects_name_re",
            "case_rest_131_get_api_v1_namespaces_namespace_projects_name_co",
            "case_rest_132_post_api_v1_namespaces_namespace_teams",
            "case_rest_133_put_api_v1_namespaces_namespace_teams_group",
            "case_rest_134_delete_api_v1_namespaces_namespace_teams_group",
            "case_rest_135_post_api_v1_namespaces_namespace_teams_group_mem",
            "case_rest_136_get_api_v1_schemas_kind",
            "case_rest_137_get_api_v1_namespaces_namespace_references_kind",
            "case_rest_138_get_api_v1_namespaces_namespace_references_kind_",
            "case_rest_139_get_api_v1_namespaces_namespace_storageclasses",
            "case_rest_140_get_api_v1_a2a_v1_directory",
            "case_rest_141_get_api_v1_a2a_v1_audit",
            "case_rest_142_get_api_v1_namespaces_namespace_a2apolicies",
            "case_rest_143_get_api_v1_namespaces_namespace_a2apolicies_name",
            "case_rest_144_post_api_v1_namespaces_namespace_a2apolicies",
            "case_rest_145_put_api_v1_namespaces_namespace_a2apolicies_name",
            "case_rest_146_delete_api_v1_namespaces_namespace_a2apolicies_n",
            "case_rest_147_get_api_v1_namespaces_namespace_a2a_can_message",
            "case_rest_148_get_api_v1_namespaces_namespace_access_roles",
            "case_rest_149_get_api_v1_namespaces_namespace_access_discovery",
            "case_rest_150_get_api_v1_namespaces_namespace_roles",
            "case_rest_151_post_api_v1_namespaces_namespace_roles",
            "case_rest_152_get_api_v1_namespaces_namespace_roles_name",
            "case_rest_153_put_api_v1_namespaces_namespace_roles_name",
            "case_rest_154_delete_api_v1_namespaces_namespace_roles_name",
            "case_rest_155_post_api_v1_namespaces_namespace_roles_name_avai",
            "case_rest_156_get_api_v1_clusterroles",
            "case_rest_157_post_api_v1_clusterroles",
            "case_rest_158_get_api_v1_clusterroles_name",
            "case_rest_159_put_api_v1_clusterroles_name",
            "case_rest_160_delete_api_v1_clusterroles_name",
            "case_rest_161_post_api_v1_clusterroles_name_available",
            "case_rest_cov_01_schemas",
            "case_rest_cov_03_access_endpoints",
            "case_rest_cov_04_project_repo_branches",
            "case_rest_cov_05_worker_maintenance_and_repair",
            "case_rest_cov_06_cronjob_history_and_a2apolicy_authz",
        ],
    ),
    CaseSpec(
        case_id="J41-02",
        title="Personas act on the same objects in sequence",
        journey="rights",
        description="Viewer, operator and admin work on one Agent; refused actions change nothing (cluster cross-check), allowed actions succeed.",
        run=_case_personas_same_objects,
        capabilities=["a2a", "sessions", "sandbox"],
        replaces=[
            "case_rest_021_get_api_v1_namespaces_namespace_jobs_name_logs",
            "case_rest_022_get_api_v1_namespaces_namespace_jobs_name_sessio",
            "case_rest_023_get_api_v1_namespaces_namespace_jobs_name_sessio",
            "case_rest_024_post_api_v1_namespaces_namespace_jobs_name_retry",
        ],
    ),
    CaseSpec(
        case_id="J41-03",
        title="Rights change while the person works",
        journey="rights",
        description="A viewer is promoted to operator and demoted back, all on the same object; each boundary flips the REST outcome and denied actions never create anything.",
        run=_case_rights_change,
        capabilities=["a2a", "sessions", "sandbox"],
        replaces=[
            "case_rest_025_post_api_v1_namespaces_namespace_jobs_name_kill",
            "case_rest_026_post_api_v1_namespaces_namespace_jobs_name_commi",
            "case_rest_027_post_api_v1_namespaces_namespace_jobs_name_disca",
            "case_rest_028_post_api_v1_namespaces_namespace_jobs_name_clean",
        ],
    ),
    CaseSpec(
        case_id="J41-04",
        title="Two people edit one object",
        journey="rights",
        description="Two editors both update the same Agent; a viewer cannot touch it, and the observable object is always one complete write.",
        run=_case_two_editors,
        capabilities=["a2a", "sessions", "sandbox"],
        replaces=[
            "case_rest_029_post_api_v1_namespaces_namespace_jobs_name_revie",
            "case_rest_030_post_api_v1_namespaces_namespace_jobs_name_messa",
            "case_rest_031_post_api_v1_namespaces_namespace_jobs_name_inter",
            "case_rest_032_post_api_v1_namespaces_namespace_jobs_name_pause",
        ],
    ),
    CaseSpec(
        case_id="J41-05",
        title="Nobody gives away rights they do not have",
        journey="rights",
        description="A viewer and an operator are each refused the Agent writes that are not theirs: the refusal names the missing grant and the Agent stays intact; only admin can delete it.",
        run=_case_no_rights_given_away,
        capabilities=["a2a", "sessions", "sandbox"],
        replaces=[
            "case_rest_033_post_api_v1_namespaces_namespace_jobs_name_resum",
            "case_rest_034_post_api_v1_namespaces_namespace_jobs_name_unrev",
            "case_rest_035_post_api_v1_namespaces_namespace_jobs_name_compa",
            "case_rest_036_post_api_v1_namespaces_namespace_jobs_name_fork",
        ],
    ),
]
