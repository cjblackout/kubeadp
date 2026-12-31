"""Journey J511: the daemon's run control routes answer for a live run.

A Job on the daemon is a run: its run id is the worker job id the controller
records in the Job's status.jobId. The daemon answers the run's control routes
GET /api/v1/runs/{run_id}/permissions and /api/v1/runs/{run_id}/todo with the
run id and its permission and todo state. The case creates an Agent and a Job,
and proves each run route by the run id it echoes and the shape of its state,
reaching the daemon through the Agent pod with the Agent's own api-token.

Real-only: the routes answer for a live run on the cluster; the offline run and
the fault-injecting self-proof stub carry no live run, so the offline path
records one honest marker.
"""
from __future__ import annotations

import base64
import json
import sys

sys.path.insert(0, "/tests/system/runner")

from framework import CaseSpec  # noqa: E402
from gitea import ensure_gitea  # noqa: E402
from lib.wait import poll_until  # noqa: E402


def _offline_marker(ctx) -> None:
    # The self-proof stub runs with mode "stub", not "real", so this case
    # fails there (required); the offline run runs with mode "fake".
    ctx.assert_eq("j511.real-only", ctx.env.mode, "fake")


def _repo_source(ctx, repo):
    if ctx.env.mode != "real":
        return "https://git.example/mock/%s.git" % repo
    base, _creds = ensure_gitea()
    return "%s/mock/%s.git" % (base, repo)


def _api(c, agent, ns, method, path):
    """Call one daemon (kubeadp-agent worker) HTTP route from inside the Agent
    pod with the Agent's own api-token; return the answer body (content)."""
    pod, container = c.env.cluster.agent_server_pod(agent, ns)
    secret = c.env.cluster.get("Secret", "%s-kubeadp" % agent, ns)
    token = base64.b64decode(secret["data"]["api-token"]).decode()
    cmd = ["curl", "-s", "-X", method,
           "-H", "Authorization: Bearer %s" % token,
           "http://127.0.0.1:8002/api/v1/" + path.lstrip("/")]
    return c.env.cluster.exec_in_pod(pod, ns, cmd, container)


def run_daemon_runs(ctx, engine) -> None:
    """The two run routes: /runs/{id}/permissions and /runs/{id}/todo answer
    for a Job's run (its status.jobId), echoing the run id and its state."""
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    c = ctx
    ns = c.env.namespace
    proj = "j511-proj-%s" % engine
    ag = "j511-agent-%s" % engine
    job = "j511-job-%s" % engine
    _repo_source(c, "repo-a")
    try:
        c.env.cluster.create_project(proj, ns, {
            "displayName": "j511 runs",
            "repos": [{"name": "re",
                       "git": {"repository": _repo_source(c, "repo-a")}}],
        })
        c.env.cluster.create_agent(ag, ns, {
            "engine": engine, "workspaceDir": "/workspace",
            "projects": [{"name": proj}],
        })
        jo = c.env.cluster.create_job(
            job, ns, {
                "agentRef": {"name": ag},
                "project": proj,
                "model": "mock-model-a",
                "description": "RUN: echo j511-done > .out",
            },
            "noop", engine, "probe", max_runtime=30, wait_terminal=True)
        job_id = (jo.get("status") or {}).get("jobId", "")
        assert job_id, "the Job has no status.jobId to use as a run id"

        def _run(leaf):
            out = _api(c, ag, ns, "GET", "runs/%s/%s" % (job_id, leaf))
            try:
                return json.loads(out)
            except (ValueError, TypeError):
                return {}

        poll_until(lambda: "run_id" in _run("permissions"), timeout=60, interval=2,
                   desc="the daemon knows the run (its job id)")
        perm = _run("permissions")
        c.prove("daemon", "J511 GET /runs/{id}/permissions echoes the run id",
                perm.get("run_id"), job_id,
                "the run's permissions endpoint names the run")
        c.prove("daemon", "J511 GET /runs/{id}/permissions is a list",
                isinstance(perm.get("permissions"), list), True,
                "the run's permissions are returned as a list")
        todo = _run("todo")
        c.prove("daemon", "J511 GET /runs/{id}/todo echoes the run id",
                todo.get("run_id"), job_id,
                "the run's todo endpoint names the run")
        c.prove("daemon", "J511 GET /runs/{id}/todo is a list",
                isinstance(todo.get("todos"), list), True,
                "the run's todos are returned as a list")
    finally:
        pass


CASES: list[CaseSpec] = [
    CaseSpec(
        case_id="J511-01",
        title="the daemon's run control routes answer for a live run",
        journey="J511",
        description=(
            "an Agent and a Job (a run, whose run id is the Job's "
            "status.jobId); the daemon's GET /runs/{id}/permissions and "
            "/runs/{id}/todo echo the run id and return its permission and "
            "todo state as lists"),
        run=run_daemon_runs,
    ),
]
