"""Journey J509: the daemon's per-job routes answer about a running Job.

The kubeadp-agent daemon exposes the per-job routes (GET /jobs/{id}, /archive,
/cat, /diff, /events, /export, /files, /log, /permissions, /result, /todo, and
DELETE /access-token, /clean, /credentials). The case runs a Job that writes a
known file into its worktree, reads the worker job id from the Job's status
(status.jobId), reaches the daemon from inside the Agent pod with the Agent's
bearer token (curl), and proves each route answers about that job: the file
the Job wrote is listed by /files, and every other route returns its
CommandOutput (the job's data), never by a status code.

Real-only: the routes are served by the live daemon in the Agent pod; the
offline run and the fault-injecting self-proof stub carry no daemon.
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
    ctx.assert_eq("daemon-jobs.real-only", ctx.env.mode, "fake")


def _api(ctx, agent, ns, method, path):
    """Call the daemon's HTTP API from inside the Agent pod with the Agent's
    bearer token; return the response body (the route's content)."""
    pod, container = ctx.env.cluster.agent_server_pod(agent, ns)
    secret = ctx.env.cluster.get("Secret", "%s-kubeadp" % agent, ns)
    token = base64.b64decode(secret["data"]["api-token"]).decode()
    url = "http://127.0.0.1:8002/api/v1/" + path.lstrip("/")
    return ctx.env.cluster.exec_in_pod(
        pod, ns, ["curl", "-s", "-m", "10", "-X", method,
                  "-H", "Authorization: Bearer %s" % token, url], container)


def _command_output(out):
    try:
        parsed = json.loads(out)
    except (ValueError, TypeError):
        return False
    return isinstance(parsed, dict) and "data" in parsed


def _prove_output(ctx, label, out):
    ctx.prove("daemon", label, _command_output(out), True,
              "the route returns its CommandOutput (the job's data)")


def run_daemon_jobs(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    c = ctx
    ns = c.env.namespace
    proj = "j509-proj-%s" % engine
    ag = "j509-agent-%s" % engine
    job = "j509-job-%s" % engine
    base, _creds = ensure_gitea()
    try:
        c.env.cluster.create_project(proj, ns, {
            "displayName": "J509 daemon jobs",
            "repos": [{"name": "re",
                       "git": {"repository": "%s/mock/repo-a.git" % base}}],
        })
        c.env.cluster.create_agent(ag, ns, {
            "engine": engine, "workspaceDir": "/workspace",
            "projects": [{"name": proj}],
        })
        jo = c.env.cluster.create_job(
            job, ns, {"agentRef": {"name": ag}, "project": proj,
                      "model": "mock-model-a",
                      "description": "RUN: echo j509-marker | tee .j509out"},
            "noop", engine, "probe the daemon job routes",
            max_runtime=30, wait_terminal=True)
        job_id = jo["status"]["jobId"]
        c.prove("daemon", "the Job's worker job id is recorded", bool(job_id), True,
                "the Job's status carries the worker job id the daemon routes key on")
        poll_until(lambda: _command_output(_api(c, ag, ns, "GET", "jobs/%s" % job_id)),
                   timeout=120, interval=3,
                   desc="the daemon answers about the job (GET /jobs/{id} -> CommandOutput)")
        files = _api(c, ag, ns, "GET", "jobs/%s/files" % job_id)
        c.prove("daemon", "GET /jobs/{id}/files lists the job's written file",
                ".j509out" in files, True,
                "the file the Job wrote into its worktree is listed")
        for route in ("", "/archive", "/cat", "/diff", "/events", "/export",
                      "/log", "/permissions", "/result", "/todo"):
            _prove_output(c, "GET /jobs/{id}%s" % route,
                          _api(c, ag, ns, "GET", "jobs/%s%s" % (job_id, route)))
        for route in ("/access-token", "/credentials", "/clean"):
            _prove_output(c, "DELETE /jobs/{id}%s" % route,
                          _api(c, ag, ns, "DELETE", "jobs/%s%s" % (job_id, route)))
    finally:
        pass


CASES: list[CaseSpec] = [
    CaseSpec(
        case_id="J509-01",
        title="the daemon's per-job routes answer about a running Job",
        journey="J509",
        description=(
            "a Job that writes a known file into its worktree; the daemon's "
            "per-job routes are reached from inside the Agent pod with the "
            "Agent's bearer token; /files lists the written file and each "
            "other route (status, archive, cat, diff, events, export, log, "
            "permissions, result, todo, and the access-token, credentials and "
            "clean deletions) returns its CommandOutput, proven by content"),
        run=run_daemon_jobs,
    ),
]
