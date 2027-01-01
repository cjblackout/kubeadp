"""Journey J507: setting a run's access over REST.

A user grants Kubernetes access to a running job and to an agent session
through the operator: PUT /api/v1/namespaces/{namespace}/jobs/{name}/access
and PUT /api/v1/namespaces/{namespace}/agentsessions/{name}/access. Both take
an UpdateAccessRequest{access, generation} (types.go:1140) -- the generation
is required, so the case reads the object's metadata.generation first -- set
spec.access to the submitted rules and answer with the updated object, whose
content the case proves.

- Jobs: a still-running job is updated with an access rule (get on pods); the
  finished-job refusal (409) is a separate product behaviour outside this
  route's happy path, so the case uses a running job.
- Agent sessions: the session is created first (POST /agentsessions), then
  its access is set the same way.

Both proofs read the submitted rules back from the route's own answer -- an
effect on the object's desired access, not a status code.

Covered REST routes: PUT /api/v1/namespaces/{namespace}/jobs/{name}/access;
PUT /api/v1/namespaces/{namespace}/agentsessions/{name}/access.

Real-only: the offline product has no live server to persist these, so the
offline path records one honest marker.
"""
from __future__ import annotations

import json
import sys

sys.path.insert(0, "/tests/system/runner")

from framework import CaseSpec   # noqa: E402


def _offline_marker(ctx) -> None:
    # The self-proof stub runs with mode "stub", not "real", so this case
    # fails there (required); the offline run runs with mode "fake".
    ctx.assert_eq("run-access.real-only", ctx.env.mode, "fake")


def _generation(ctx, kind: str, name: str) -> int:
    obj = ctx.env.cluster.get(kind, name, ctx.env.namespace) or {}
    return (obj.get("metadata") or {}).get("generation") or 0


def _access_body(generation: int) -> dict:
    return {
        "access": {"rules": [
            {"apiGroups": [""], "resources": ["pods"], "verbs": ["get"]},
        ]},
        "generation": generation,
    }


def _put_parsed(ctx, path, body):
    status, _h, data = ctx.env.rest.put(path, body)
    resp = json.loads(data.decode("utf-8", "replace") or "{}")
    return status, resp


def run_run_access(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    c = ctx
    ns = c.env.namespace
    proj = "j507-%s-proj" % engine
    ag = "j507-%s-agent" % engine
    job = "j507-%s-job" % engine
    sess = "j507-%s-sess" % engine
    try:
        c.env.cluster.create_project(proj, ns, {"displayName": "j507 access"})
        c.env.cluster.create_agent(ag, ns, {"engine": engine,
                                            "workspaceDir": "/workspace",
                                            "projects": [{"name": proj}]})

        # A running job (not finished -- the finished-job route refuses with
        # 409) starts, then its access is set over REST.
        c.env.cluster.create_job(
            job, ns, {
                "agentRef": {"name": ag},
                "project": proj,
                "model": "mock-model-a",
                "description": "RUN: sleep 60",
            },
            "noop", engine, "access target", max_runtime=120, wait_terminal=False)
        jpath = "/api/v1/namespaces/%s/jobs/%s/access" % (ns, job)
        status, resp = _put_parsed(c, jpath, _access_body(_generation(c, "job", job)))
        c.assert_eq("j507.job.access.code", status, 200)
        c.prove("rest", jpath,
                ((resp.get("access") or {}).get("rules") or [{}])[0].get("verbs"),
                ["get"], "the job answers with the submitted access rule")

        # An agent session, created first, then its access set the same way.
        code, _sr = c.env.rest.post_json(
            "/api/v1/namespaces/%s/agentsessions" % ns,
            {"name": sess, "agentName": ag, "project": proj,
             "model": "mock-model-a", "sandbox": False})
        c.assert_eq("j507.session.create.code", code, 201)
        spath = "/api/v1/namespaces/%s/agentsessions/%s/access" % (ns, sess)
        status, resp = _put_parsed(
            c, spath, _access_body(_generation(c, "agentsession", sess)))
        c.assert_eq("j507.session.access.code", status, 200)
        c.prove("rest", spath,
                ((resp.get("access") or {}).get("rules") or [{}])[0].get("verbs"),
                ["get"], "the session answers with the submitted access rule")
    finally:
        c.env.cluster.delete_kind("job", job, ns)
        c.env.cluster.delete_kind("agentsession", sess, ns)
        c.env.cluster.delete_agent(ag, ns)
        c.env.cluster.delete_kind("project", proj, ns)


CASES = [
    CaseSpec(
        "J507-01",
        title="setting a running job's and a session's access over REST",
        journey="J507",
        description=(
            "PUT a job's access (get on pods) and a session's access (same "
            "rule) with their generation; each route answers with the "
            "submitted access rule, proven from the answer"),
        run=run_run_access,
        replaces=["case_jobs_08_job_tooling_and_ref"]),
]
