"""Journey J501: the cluster role list and the run rename writes.

Two operator surfaces no earlier journey proves, each by content or effect:

  GET /api/v1/clusterroles
      The cluster-scoped role list. The case creates a ClusterRole over the
      REST API, proves the list answers with the created role, its scope and
      its rules, and proves the DELETE effect (the single read 404s
      afterwards).

  PATCH /api/v1/namespaces/{namespace}/jobs/{name} and
  PATCH /api/v1/namespaces/{namespace}/agentsessions/{name}
      The two run rename routes. Each is proven by its effect: after the
      PATCH the GET answers with the new displayName -- on a held-running
      job (the job route refuses finished jobs) and on a freshly created
      session of the job's agent.

Real-only: a live operator server, a running job and a live session. The
offline path records one honest marker. The orchestrator runs J501 on the
real cluster.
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

from framework import CaseSpec  # noqa: E402
from lib.cleanup import CleanupStack  # noqa: E402
from truth import DEFAULT_MODEL, DEFAULT_PROJECT  # noqa: E402


def _ns(ctx) -> str:
    return ctx.env.namespace


def _base(ctx) -> str:
    return "/api/v1/namespaces/%s" % ctx.env.namespace


# ---------------------------------------------------------------------------
# J501-01: GET /api/v1/clusterroles -- the list carries the created role and
# the DELETE removes it.
# ---------------------------------------------------------------------------
def _role_list_real(ctx, engine) -> None:
    ns = _ns(ctx)
    rest = ctx.env.rest
    name = "j501-role-%s" % engine
    rules = [{"resources": ["jobs"], "verbs": ["get", "list"]}]

    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("clusterrole", name, ns),
                    "delete the cluster role")

        code, _item = rest.post_json("/api/v1/clusterroles/",
                                     {"name": name, "rules": rules})
        ctx.prove("rest", "POST /api/v1/clusterroles/", code, 201,
                  "create the cluster role")

        code, listing = rest.get_json("/api/v1/clusterroles")
        ctx.prove("rest", "GET /api/v1/clusterroles", code, 200,
                  "list the cluster roles")
        items = (listing or {}).get("items") or []
        mine = [i for i in items if (i or {}).get("name") == name]
        ctx.assert_true("j501.rolist.one", len(mine) == 1,
                        "expected exactly one item named %s, got %d"
                        % (name, len(mine)))
        ctx.prove("rest", "GET /api/v1/clusterroles", mine[0].get("rules"),
                  rules, "the list item carries the created role's rules")
        ctx.prove("rest", "GET /api/v1/clusterroles", mine[0].get("scope"),
                  "cluster", "the list item is cluster-scoped")

        rest.delete("/api/v1/clusterroles/" + name)
        code, _item = rest.get_json("/api/v1/clusterroles/" + name)
        ctx.prove("rest", "GET /api/v1/clusterroles/{name}", code, 404,
                  "the role is gone after the DELETE")


def _case_role_list(ctx, engine) -> None:
    if ctx.env.mode != "real":
        ctx.assert_eq("j501.rolist.offline.skipped", ctx.env.mode, "fake")
        return
    _role_list_real(ctx, engine)


# ---------------------------------------------------------------------------
# J501-02: the PATCH rename routes for a held-running job and a session,
# each proven by the GET answering with the new displayName.
# ---------------------------------------------------------------------------
def _writes_real(ctx, engine) -> None:
    ns = _ns(ctx)
    base = _base(ctx)
    rest = ctx.env.rest
    job = ctx.env.create_job(ctx.case.case_id, engine, "j4_busy",
                             "scenario:j4_busy", wait_terminal=False)
    jobname = job["metadata"]["name"]
    agent = (job.get("spec") or {}).get("agentRef", {}).get("name")
    sess = "j501-sess-%s" % engine
    new_job = "j501-job-%s" % engine
    new_sess = "j501-dn-%s" % engine

    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agentsession", sess, ns),
                    "delete the session")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", jobname, ns),
                    "delete the job")
        cleanup.add(lambda: rest.post_json("%s/jobs/%s/kill" % (base, jobname), {}),
                    "stop the held job")

        # --- PATCH the held job's displayName; the GET answers the change.
        code, _h, _raw = rest.request(
            "PATCH", "%s/jobs/%s" % (base, jobname),
            body={"spec": {"displayName": new_job}})
        ctx.prove("rest", "PATCH /api/v1/namespaces/{namespace}/jobs/{name}",
                  code, 200, "rename the held-running job")
        code, item = rest.get_json("%s/jobs/%s" % (base, jobname))
        ctx.prove("rest", "PATCH /api/v1/namespaces/{namespace}/jobs/{name}",
                  (item or {}).get("displayName"), new_job,
                  "the job answers with the new displayName")

        # --- a session of the job's agent; PATCH its displayName the same
        #     way and prove the GET answers the change.
        code, _b = rest.post_json(
            "%s/agentsessions" % base,
            {"name": sess, "agentName": agent,
             "project": DEFAULT_PROJECT, "model": DEFAULT_MODEL,
             "spec": {"acceptTerms": True}})
        ctx.prove("rest", "POST /api/v1/namespaces/{namespace}/agentsessions",
                  code, 201, "create the session")
        code, _h, _raw = rest.request(
            "PATCH", "%s/agentsessions/%s" % (base, sess),
            body={"spec": {"displayName": new_sess}})
        ctx.prove("rest", "PATCH /api/v1/namespaces/{namespace}/agentsessions/{name}",
                  code, 200, "rename the session")
        code, item = rest.get_json("%s/agentsessions/%s" % (base, sess))
        ctx.prove("rest", "PATCH /api/v1/namespaces/{namespace}/agentsessions/{name}",
                  (item or {}).get("displayName"), new_sess,
                  "the session answers with the new displayName")


def _case_writes(ctx, engine) -> None:
    if ctx.env.mode != "real":
        ctx.assert_eq("j501.writes.offline.skipped", ctx.env.mode, "fake")
        return
    _writes_real(ctx, engine)


CASES = [
    CaseSpec(case_id="J501-01", title="the cluster role list",
             journey="J501",
             description="create a ClusterRole over the REST API; the cluster "
                         "role list answers with the role, its scope and its "
                         "rules, and the single read 404s after the DELETE",
             run=_case_role_list),
    CaseSpec(case_id="J501-02", title="the run rename writes",
             journey="J501",
             description="PATCH the displayName of a held-running job and of a "
                         "session; each GET afterwards answers with the new "
                         "displayName",
             run=_case_writes),
]
