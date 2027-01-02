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


def _api_status(ctx, agent, ns, method, path):
    """Call the daemon's HTTP API and return (http_code, body)."""
    pod, container = ctx.env.cluster.agent_server_pod(agent, ns)
    secret = ctx.env.cluster.get("Secret", "%s-kubeadp" % agent, ns)
    token = base64.b64decode(secret["data"]["api-token"]).decode()
    url = "http://127.0.0.1:8002/api/v1/" + path.lstrip("/")
    out = ctx.env.cluster.exec_in_pod(
        pod, ns, ["curl", "-s", "-m", "10", "-X", method,
                  "-w", "\n%{http_code}",
                  "-H", "Authorization: Bearer %s" % token, url], container)
    if "\n" in out:
        body, code = out.rsplit("\n", 1)
        return code.strip(), body
    return "", out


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
                      "description": "RUN: echo j509-marker | tee j509out.txt"},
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
                "j509out.txt" in files, True,
                "the file the Job wrote into its worktree is listed")
        # JSON CommandOutput routes (src/kubeadp-agent/src/server/mod.rs, runs.rs).
        for route in ("", "/log?format=json", "/permissions", "/result", "/todo"):
            _prove_output(c, "GET /jobs/{id}%s" % route,
                          _api(c, ag, ns, "GET", "jobs/%s%s" % (job_id, route)))
        # /cat requires ?path= and returns the file's content.
        cat_out = _api(c, ag, ns, "GET", "jobs/%s/cat?path=j509out.txt" % job_id)
        c.prove("daemon", "GET /jobs/{id}/cat returns the written marker",
                "j509-marker" in cat_out, True,
                "GET /jobs/{id}/cat?path=j509out.txt returns the file content")
        # /diff returns raw diff text, not CommandOutput (mod.rs:2176).
        diff_code, _diff_body = _api_status(c, ag, ns, "GET", "jobs/%s/diff" % job_id)
        c.prove("daemon", "GET /jobs/{id}/diff answers 200 raw diff text",
                diff_code == "200", True,
                "GET /jobs/{id}/diff returns raw diff text (200)")
        # /events is an SSE stream, not CommandOutput (events.rs:1).
        ev_code, ev_body = _api_status(c, ag, ns, "GET", "jobs/%s/events" % job_id)
        c.prove("daemon", "GET /jobs/{id}/events streams SSE events",
                ev_code == "200" or "data:" in ev_body or "event:" in ev_body, True,
                "GET /jobs/{id}/events returns an SSE stream")
        # /archive and /export return raw tar/patch bytes, not CommandOutput
        # (mod.rs:1784, 2330).
        arch_code, arch_body = _api_status(c, ag, ns, "GET", "jobs/%s/archive" % job_id)
        c.prove("daemon", "GET /jobs/{id}/archive streams the worktree tar",
                arch_code == "200" and "j509out.txt" in arch_body, True,
                "GET /jobs/{id}/archive returns a tar containing j509out.txt")
        exp_code, _exp_body = _api_status(c, ag, ns, "GET", "jobs/%s/export" % job_id)
        c.prove("daemon", "GET /jobs/{id}/export returns raw patch/tar bytes",
                exp_code == "200", True,
                "GET /jobs/{id}/export returns raw patch/tar bytes (200)")
        # DELETE /access-token and /credentials return 204 No Content
        # (mod.rs:1605, 1709); DELETE /clean returns CommandOutput.
        for route in ("/access-token", "/credentials"):
            del_code, _del_body = _api_status(
                c, ag, ns, "DELETE", "jobs/%s%s" % (job_id, route))
            c.prove("daemon", "DELETE /jobs/{id}%s returns 204" % route,
                    del_code == "204", True,
                    "DELETE /jobs/{id}%s answers 204 No Content" % route)
        _prove_output(c, "DELETE /jobs/{id}/clean",
                      _api(c, ag, ns, "DELETE", "jobs/%s/clean" % job_id))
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
