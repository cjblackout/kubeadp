"""Journey J505: the operator's worker-maintenance routes.

A user drives the maintenance surface of a live Agent's worker through the
operator: POST /worker/gc (garbage collect old worker jobs), POST
/worker/init (re-initialise the worker), POST /worker/jobs (start a job on
the worker) and POST /worker/jobs/repair (repair the worker's job records).
Each route proxies to the Agent daemon over the operator
(resolveAgentClient -> internal/server/handlers/agent_worker.go,
worker_proxy_handler.go) and returns the daemon's answer, which the case
proves by its content -- never by a status code.

- GC answers with the GCResult object: {removed_jobs, removed_orphan_logs,
  skipped_jobs, dry_run} (system.go GCResult). A dry-run GC is non-destructive
  and its answer carries the four keys.
- init answers {"status":"initialized"}; jobs/repair answers
  {"status":"repaired"}.
- POST /worker/jobs starts a real worker job (body: the same StartRequest the
  controller sends, project=<project>/<repository> per WorkerRepository) and
  the started job appears in the worker's own job list -- an effect on the
  worker, proven independently of the create response.

Covered REST routes: POST /api/v1/namespaces/{namespace}/agents/{name}/worker/gc;
POST .../worker/init; POST .../worker/jobs; POST .../worker/jobs/repair.

Real-only: the offline product has no worker daemon, so the offline path
records one honest marker.
"""
from __future__ import annotations

import json
import sys

sys.path.insert(0, "/tests/system/runner")

from framework import CaseSpec     # noqa: E402
from gitea import ensure_gitea     # noqa: E402
from lib.wait import poll_until    # noqa: E402


def _offline_marker(ctx) -> None:
    # The self-proof stub runs with mode "stub", not "real", so this case
    # fails there (required); the offline run runs with mode "fake".
    ctx.assert_eq("worker-maintenance.real-only", ctx.env.mode, "fake")


def _worker_base(ctx, agent) -> str:
    return ("/api/v1/namespaces/%s/agents/%s/worker"
            % (ctx.env.namespace, agent))


def run_worker_maintenance(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    c = ctx
    ns = c.env.namespace
    proj = "j505-%s-proj" % engine
    ag = "j505-%s-agent" % engine
    base, _creds = ensure_gitea()
    base_w = _worker_base(c, ag)
    try:
        c.env.cluster.create_project(proj, ns, {
            "displayName": "j505 worker maintenance",
            "repositories": [{"name": "repo-e",
                              "git": {"repository": "%s/mock/repo-e.git" % base}}],
        })
        c.env.cluster.create_agent(ag, ns, {"hosts": ["jobs"],
                                            "engine": engine,
                                            "workspaceDir": "/workspace",
                                            "projects": [{"name": proj}]})

        # GC: a dry-run collects nothing, so the answer proves the route by
        # its content (the GCResult keys), non-destructively.
        code, resp = c.env.rest.post_json(
            "%s/gc" % base_w, {"dry_run": True})
        c.assert_eq("j505.gc.code", code, 200)
        c.prove("rest", "%s/gc" % base_w,
                sorted((resp or {}).keys()),
                ["dry_run", "removed_jobs", "removed_orphan_logs", "skipped_jobs"],
                "a dry-run GC answers with the GCResult object")

        # init: the worker re-initialises and says so in the answer.
        code, resp = c.env.rest.post_json("%s/init" % base_w, {})
        c.assert_eq("j505.init.code", code, 200)
        c.prove("rest", "%s/init" % base_w,
                ((resp or {}).get("status") or ""), "initialized",
                "the worker init route answers status=initialized")

        # repairs: the worker repairs its job records and says so.
        code, resp = c.env.rest.post_json("%s/jobs/repair" % base_w, {})
        c.assert_eq("j505.repair.code", code, 200)
        c.prove("rest", "%s/jobs/repair" % base_w,
                ((resp or {}).get("status") or ""), "repaired",
                "the worker repair route answers status=repaired")

        # start a job: the same StartRequest the controller sends. The worker
        # project key is <project>/<repository> (WorkerRepository), and the
        # started job is then listed by the worker itself.
        jkey = "%s/repo-e" % proj
        code, resp = c.env.rest.post_json(
            "%s/jobs" % base_w, {
                "project": jkey,
                "prompt": "RUN: sleep 30",
                "idempotency_key": "j505-%s-start" % engine,
                "engine": engine,
                "model": "mock-model-a",
                "git_ref": "main",
            })
        c.assert_eq("j505.start.code", code, 200)
        job_id = ((resp or {}).get("data") or {}).get("job_id") or ""
        last = [False]
        if job_id:

            def _await_listed():
                state = [False]

                def _chk():
                    lc, lb = c.env.rest.get_json("%s/jobs" % base_w)
                    if lc == 200:
                        state[0] = job_id in json.dumps(lb or {})
                        return True if state[0] else None
                    return None

                try:
                    poll_until(_chk, timeout=60.0, interval=2.0,
                               desc="worker lists started job")
                except TimeoutError:
                    return state
                return state

            last = _await_listed()
        c.prove("rest", "%s/jobs" % base_w, last[0], True,
                "the started worker job is listed by the worker")
    finally:
        c.env.cluster.delete_agent(ag, ns)
        c.env.cluster.delete_kind("project", proj, ns)


CASES = [
    CaseSpec(
        "J505-01",
        title="the operator's worker-maintenance routes",
        journey="J505",
        description=(
            "drive a live Agent's worker through the operator: a dry-run GC "
            "(GCResult content), init (status=initialized), jobs/repair "
            "(status=repaired) and a started worker job that the worker lists"),
        run=run_worker_maintenance,
        replaces=["case_jobs_08_job_tooling_and_ref"]),
]
