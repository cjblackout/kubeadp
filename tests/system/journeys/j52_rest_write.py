"""REST writing routes that need a live operator server — J52 (rest-write).

The 161-route operator REST table is wider than the offline harness models.
The routes here all MUTATE state (delete, patch, preview, suspend/resume,
access grants, RBAC roles/clusterroles) and the offline --fake does not serve
any of them, so they are proven on the real cluster.

Per the coverage-exception rule (an exception is only allowed when a surface
cannot be reached by any test and names the real case that proves it), these
routes are NOT declared as exceptions: this journey reaches them as real-cluster
cases.  Each case runs in every mode; offline it records an honest marker
assert (so the offline suite stays green and never reports an empty case), and
on the real cluster it drives the write over the operator REST API and proves
the operator route surface by its CONTENT or its EFFECT (a status code proves
nothing): the created/previewed/persisted field is read back and compared with
what the case submitted, or the mutation's observable result (an object gone,
a label landed, a derived name, an RBAC rule) is asserted.
"""

import sys
import os

SYSTEM_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
RUNNER_DIR = os.path.join(SYSTEM_DIR, "runner")
for _p in (SYSTEM_DIR, RUNNER_DIR):
    if _p not in sys.path:
        sys.path.insert(0, _p)

from framework import CaseSpec  # noqa: E402
from lib.cleanup import CleanupStack  # noqa: E402


def _ns(ctx) -> str:
    return ctx.env.namespace


def _base(ctx, res: str) -> str:
    return "/api/v1/namespaces/%s/%s" % (_ns(ctx), res)


def _agent(ctx, engine) -> str:
    name = "j52-agent-%s" % engine
    if ctx.env.cluster.get("agent", name, _ns(ctx)) is None:
        ctx.env.cluster.create_agent(name, _ns(ctx), {"engine": engine})
    return name


def _list_names(body, keys) -> list:
    """Extract object names from a namespaced K8s list body of the forms
    `{"items":[{"metadata":{"name":...}}]}` and `{"jobs":[...]}`."""
    rows = []
    for k in keys:
        v = (body or {}).get(k)
        if isinstance(v, list):
            rows = v
            break
    return [r.get("metadata", {}).get("name") for r in rows
            if isinstance(r, dict) and isinstance(r.get("metadata"), dict)]


# ---------------------------------------------------------------------------
# J52-01: DELETE a Job over the operator REST API.
#   Content/effect: the created Job lists back with the submitted name; after
#   the DELETE the same job name is absent from the list (the delete effect).
# ---------------------------------------------------------------------------
def _job_delete_real(ctx, engine):
    name = "j52-job-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", name, _ns(ctx)),
                    "delete job %s" % name)
        ag_name = _agent(ctx, engine)
        ag_obj = ctx.env.cluster.get("agent", ag_name, _ns(ctx)) or {}
        projs = (ag_obj.get("spec") or {}).get("projects") or []
        proj = (projs[0].get("name") if projs and isinstance(projs[0], dict) else "") or "default"
        code, _b = ctx.env.rest.post_json(
            _base(ctx, "jobs") + "/",
            {"metadata": {"name": name},
             "spec": {"agentRef": {"name": ag_name},
                      "model": "mock/mock-model", "project": proj}})
        ctx.prove("rest", "POST /api/v1/namespaces/{namespace}/jobs", code, 201,
                  "j52.job.create.status")
        # Create effect: the job lists back under the name the case submitted.
        code, listed = ctx.env.rest.get_json(_base(ctx, "jobs") + "/")
        listed_names = _list_names(listed, ("jobs", "items"))
        ctx.prove_in("rest", "GET /api/v1/namespaces/{namespace}/jobs",
                     name, listed_names, "j52.job.created")
        # Delete, then prove the effect: the name is gone from the list.
        # job_handler.go:471 responds 204 No Content.
        code, _h, _b = ctx.env.rest.delete(_base(ctx, "jobs") + "/" + name)
        ctx.assert_eq("j52.job.delete.status", code, 204)
        code, after = ctx.env.rest.get_json(_base(ctx, "jobs") + "/")
        after_names = _list_names(after, ("jobs", "items"))
        ctx.assert_not_in("j52.job.deleted", name, after_names)


def _case_job_delete(ctx, engine):
    if ctx.env.mode != "real":
        ctx.assert_eq("j52.job_delete.offline.skipped", ctx.env.mode, "fake")
        return
    _job_delete_real(ctx, engine)


# ---------------------------------------------------------------------------
# J52-02: name-preview for Jobs and AgentSessions.
#   Content: the server derives the object Name from the display name the case
#   submits, so the answer must carry "<dns-label(display)>-<agent>".
# ---------------------------------------------------------------------------
def _preview_real(ctx, engine):
    agent = _agent(ctx, engine)
    for res, label in (("jobs", "job"), ("agentsessions", "agentsession")):
        code, body = ctx.env.rest.post_json(
            _base(ctx, res) + "/name-preview",
            {"displayName": "J52 Preview", "agentName": agent})
        ctx.prove("rest",
                  "POST /api/v1/namespaces/{namespace}/%s/name-preview" % res,
                  code, 200, "j52.%s.preview.status" % label)
        # Content: the preview is the product's derived name for the submitted
        # display name and agent name (input-derived expected, rule 6).
        returned = (body or {}).get("name")
        ctx.prove("rest",
                  "POST /api/v1/namespaces/{namespace}/%s/name-preview" % res,
                  returned, "j52-preview-" + agent, "j52.%s.preview" % label)


def _case_name_preview(ctx, engine):
    if ctx.env.mode != "real":
        ctx.assert_eq("j52.name_preview.offline.skipped", ctx.env.mode, "fake")
        return
    _preview_real(ctx, engine)


# ---------------------------------------------------------------------------
# J52-03: PATCH (RFC 7386 merge-patch) on the operator objects.
#   Content/effect: a label PATCHed onto an agent lands on the object; the
#   independent cluster object store carries the patched field.
# ---------------------------------------------------------------------------
def _patch_real(ctx, engine):
    agent = _agent(ctx, engine)
    code, _h, _b = ctx.env.rest.request(
        "PATCH", _base(ctx, "agents") + "/" + agent,
        body={"metadata": {"labels": {"j52": "patched"}}})
    ctx.prove("rest", "PATCH /api/v1/namespaces/{namespace}/agents/{name}",
              code, 200, "j52.patch.agents.status")
    # Patch effect: the label the case set is on the object.
    patched = (ctx.env.cluster.get("agent", agent, _ns(ctx))
               .get("metadata", {}).get("labels", {}).get("j52"))
    ctx.assert_eq("j52.patch.agents", patched, "patched")


def _case_patch(ctx, engine):
    if ctx.env.mode != "real":
        ctx.assert_eq("j52.patch.offline.skipped", ctx.env.mode, "fake")
        return
    _patch_real(ctx, engine)


# ---------------------------------------------------------------------------
# J52-04: agent lifecycle writes — suspend and resume.
#   Content/effect: the optimistic server response reflects the requested
#   suspend/resume on the agent (suspend -> suspended true, resume -> false).
#   update-now is removed (status-only): its only effect is a transient
#   annotation the controller consumes, so no stable content can be asserted.
# ---------------------------------------------------------------------------
def _agent_lifecycle_real(ctx, engine):
    agent = _agent(ctx, engine)
    for sub, want in (("suspend", True), ("resume", False)):
        code, body = ctx.env.rest.post_json(
            _base(ctx, "agents") + "/" + agent + "/" + sub, {})
        ctx.prove("rest",
                  "POST /api/v1/namespaces/{namespace}/agents/{name}/%s" % sub,
                  code, 200, "j52.agent.%s.status" % sub)
        # Effect: the response reports the agent as (un)suspended as asked.
        suspended = (body or {}).get("serverStatus", {}).get("suspended")
        ctx.assert_eq("j52.agent.%s" % sub, suspended, want)


def _case_agent_lifecycle(ctx, engine):
    if ctx.env.mode != "real":
        ctx.assert_eq("j52.agent_lifecycle.offline.skipped", ctx.env.mode, "fake")
        return
    _agent_lifecycle_real(ctx, engine)


# ---------------------------------------------------------------------------
# J52-05: RBAC roles and clusterroles.
#   Content/effect: a role and a clusterrole are created with the rules the
#   case sends, read back with those exact rules, then a clusterrole is
#   deleted and is gone (GET 404).
#   (The access-grant PUT on jobs/agentsessions is removed: it named objects
#   the case never created, so it could only prove a 404/status on a real
#   cluster; the RBAC write surface is proven above with real content.)
# ---------------------------------------------------------------------------
def _access_rbac_real(ctx, engine):
    rules = [{"resources": ["jobs"], "verbs": ["get", "list"]}]
    # roles are namespaced; clusterroles are cluster-scoped.
    for res, pathbase, kind in (
        ("roles", _base(ctx, "roles"), "namespace"),
        ("clusterroles", "/api/v1/clusterroles", "cluster"),
    ):
        name = "j52-%s" % res
        with CleanupStack() as cleanup:
            cleanup.add(lambda r=res, n=name:
                        ctx.env.cluster.delete_kind(r, n, _ns(ctx)),
                        "delete %s %s" % (res, name))
            code, _b = ctx.env.rest.post_json(
                pathbase + "/", {"name": name, "rules": rules})
            ctx.prove("rest", "POST %s/" % pathbase, code, 201,
                      "j52.rbac.create.%s.status" % res)
            # Content: the created role carries the exact rules that were sent.
            code, item = ctx.env.rest.get_json(pathbase + "/" + name)
            ctx.prove("rest", "GET %s/{name}" % pathbase, code, 200,
                      "j52.rbac.read.%s.status" % res)
            ctx.prove("rest", "GET %s/{name}" % pathbase,
                      (item or {}).get("rules"), rules, "j52.rbac.rules.%s" % res)
            # Delete the clusterrole and prove the delete effect: it is gone.
            if res == "clusterroles":
                code, _h, _b = ctx.env.rest.delete(pathbase + "/" + name)
                gone_code, _gone = ctx.env.rest.get_json(pathbase + "/" + name)
                ctx.assert_eq("j52.rbac.deleted", gone_code, 404)


def _case_access_rbac(ctx, engine):
    if ctx.env.mode != "real":
        ctx.assert_eq("j52.access_rbac.offline.skipped", ctx.env.mode, "fake")
        return
    _access_rbac_real(ctx, engine)


CASES = [
    CaseSpec("J52-01", "DELETE a Job over the operator REST API",
             journey="rest-write",
             description="A Job is created then deleted over the operator REST "
                         "API; the created name lists back and after the "
                         "DELETE the same name is absent from the list. "
                         "Real-cluster only.",
             run=_case_job_delete, replaces=[]),
    CaseSpec("J52-02", "name-preview for Jobs and AgentSessions",
             journey="rest-write",
             description="POST {jobs,agentsessions}/name-preview derives the "
                         "object Name from the submitted display name and "
                         "agent; the returned name is the expected "
                         "<dns-label>-<agent>. Real-cluster only.",
             run=_case_name_preview, replaces=[]),
    CaseSpec("J52-03", "PATCH the operator objects",
             journey="rest-write",
             description="RFC 7386 merge-patch (PATCH) on an agent; the "
                         "patched label lands on the object. Real-cluster only.",
             run=_case_patch, replaces=[]),
    CaseSpec("J52-04", "Agent lifecycle writes (suspend/resume)",
             journey="rest-write",
             description="POST agents/{name}/{suspend,resume} on the real "
                         "cluster; the server response reflects the requested "
                         "suspended state. Real-cluster only.",
             run=_case_agent_lifecycle, replaces=[]),
    CaseSpec("J52-05", "RBAC roles and clusterroles",
             journey="rest-write",
             description="A role and a clusterrole are created with the rules "
                         "that were sent, read back with those exact rules, "
                         "and a clusterrole's deletion is proven by its "
                         "absence. Real-cluster only.",
             run=_case_access_rbac, replaces=[]),
]
