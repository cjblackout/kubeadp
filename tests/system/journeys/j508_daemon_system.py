"""Journey J508: the daemon's system routes answer with their data.

The kubeadp-agent daemon exposes system routes: the project list and a
project's branches (GET /projects, /projects/{name}/branches), the quota and
its decisions (GET /quota, /quota/decisions), and the auth methods/status plus
a credential deletion (GET /auth/methods, /auth/status,
DELETE /auth/credentials/{provider}). The case attaches an Agent to a Project
whose repository is the seeded gitea repo-e (which has a main and a release
branch), reaches the daemon's HTTP API from inside the Agent pod with the
Agent's bearer token (curl), and proves each route answers with its data --
the project name, the release branch, a JSON answer -- never by a status code.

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
    ctx.assert_eq("daemon-system.real-only", ctx.env.mode, "fake")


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


def _is_json(ctx, label, out):
    try:
        parsed = json.loads(out)
    except (ValueError, TypeError):
        parsed = None
    ctx.prove("daemon", label, isinstance(parsed, (dict, list)), True,
              "the route answers with a JSON object or array")


def run_daemon_system(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    c = ctx
    ns = c.env.namespace
    proj = "j508-proj-%s" % engine
    ag = "j508-agent-%s" % engine
    base, _creds = ensure_gitea()
    try:
        c.env.cluster.create_project(proj, ns, {
            "displayName": "J508 daemon system",
            "repos": [{"name": "re",
                       "git": {"repository": "%s/mock/repo-e.git" % base}}],
        })
        c.env.cluster.create_agent(ag, ns, {
            "engine": engine, "workspaceDir": "/workspace",
            "projects": [{"name": proj}],
        })
        out = _api(c, ag, ns, "GET", "projects")
        c.prove("daemon", "GET /projects lists the attached project",
                proj in out, True,
                "the Project the Agent is attached to is in the daemon's list")
        poll_until(lambda: "release" in _api(c, ag, ns, "GET",
                                             "projects/%s/branches" % proj),
                   timeout=120, interval=3,
                   desc="the project's repository (repo-e) is synced with its branches")
        branches = _api(c, ag, ns, "GET", "projects/%s/branches" % proj)
        c.prove("daemon", "GET /projects/{name}/branches carries the release branch",
                "release" in branches, True,
                "the project's repository exposes its branches (main, release)")
        _is_json(c, "GET /quota answers JSON", _api(c, ag, ns, "GET", "quota"))
        _is_json(c, "GET /quota/decisions answers JSON",
                 _api(c, ag, ns, "GET", "quota/decisions"))
        _is_json(c, "GET /auth/methods answers JSON", _api(c, ag, ns, "GET", "auth/methods"))
        _is_json(c, "GET /auth/status answers JSON", _api(c, ag, ns, "GET", "auth/status"))
        _is_json(c, "DELETE /auth/credentials/{provider} answers JSON",
                 _api(c, ag, ns, "DELETE", "auth/credentials/openai"))
    finally:
        pass


CASES: list[CaseSpec] = [
    CaseSpec(
        case_id="J508-01",
        title="the daemon's system routes answer with their data",
        journey="J508",
        description=(
            "an Agent attached to a Project whose repository has a main and a "
            "release branch; the daemon's system routes are reached from inside "
            "the Agent pod with the Agent's bearer token; the project list, the "
            "project branches (release), the quota, the quota decisions, the "
            "auth methods and status, and a credential deletion each answer "
            "with their data, proven by content"),
        run=run_daemon_system,
    ),
]
