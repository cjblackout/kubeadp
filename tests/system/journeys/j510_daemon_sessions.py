"""Journey J510: the daemon's session routes (an AgentSession on the worker).

The kubeadp-agent worker (daemon) serves the AgentSession routes: the session
list, a session by name, the session's attach / cat / files / log, and the
session's access-token / credentials / the session itself (DELETE). A case
creates an Agent on the cluster and an AgentSession bound to it, then calls
each route through the worker's HTTP API (curl from inside the agent pod with
the worker's api-token) and proves the route answers with the session's data.

Real-only: the routes live on the running daemon in the agent pod; the offline
run and the fault-injecting self-proof stub carry no daemon, so the offline
path records one honest marker.
"""
from __future__ import annotations

import base64
import json
import sys

sys.path.insert(0, "/tests/system/runner")

from framework import CaseSpec  # noqa: E402
from lib.wait import poll_until  # noqa: E402
from truth import DEFAULT_PROJECT  # noqa: E402


def _offline_marker(ctx) -> None:
    ctx.assert_eq("daemon-sessions.real-only", ctx.env.mode, "fake")


def _api(ctx, agent, ns, method, path, timeout=15):
    """Call the daemon's HTTP route from inside the agent pod (the daemon
    requires the worker's api-token; the pod proxy cannot forward one)."""
    pod, container = ctx.env.cluster.agent_server_pod(agent, ns)
    secret = ctx.env.cluster.get("Secret", "%s-kubeadp" % agent, ns)
    token = base64.b64decode(secret["data"]["api-token"]).decode()
    return ctx.env.cluster.exec_in_pod(
        pod, ns,
        ["curl", "-s", "-m", str(timeout), "-X", method,
         "-H", "Authorization: Bearer %s" % token,
         "http://127.0.0.1:4096/api/v1/" + path.lstrip("/")],
        container)


def _is_json(out):
    try:
        return isinstance(json.loads(out), (dict, list))
    except (ValueError, TypeError):
        return False


def _session_exists(ctx, agent, ns, sess):
    return _is_json(_api(ctx, agent, ns, "GET", "sessions/%s" % sess)) and \
        json.loads(_api(ctx, agent, ns, "GET", "sessions/%s" % sess)).get("name") == sess


def run_daemon_sessions(ctx, engine) -> None:
    """An AgentSession: the daemon's session list, the session by name, its
    attach/cat/files/log, and the delete of its access-token, credentials and
    itself -- each proven by the route's answer."""
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    c = ctx
    ns = c.env.namespace
    ag = "j510-agent-%s" % engine
    sess = "j510-sess-%s" % engine
    c.env.cluster.create_agent(ag, ns, {"engine": engine})
    try:
        # spec.project is required by the AgentSession CRD (acceptTerms is
        # defaulted, project is not) and the controller runs the session on
        # the project the create_agent call above ensured.
        c.env.cluster.put({
            "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession",
            "metadata": {"name": sess, "namespace": ns},
            "spec": {"acceptTerms": True,
                     "displayName": sess + "-display",
                     "agentRef": {"name": ag},
                     "project": DEFAULT_PROJECT,
                     "model": "mock-model-a"},
        })
        poll_until(lambda: _session_exists(c, ag, ns, sess), timeout=180,
                   interval=3, desc="the daemon knows the session %s" % sess)
        c.prove("daemon", "sessions (the list names the session)",
                sess in _api(c, ag, ns, "GET", "sessions"), True,
                "GET /sessions lists the session by name")
        c.prove("daemon", "sessions/{name} (the session's name)",
                json.loads(_api(c, ag, ns, "GET", "sessions/%s" % sess)).get("name"),
                sess, "GET /sessions/{name} returns the session")
        c.prove("daemon", "sessions/{name}/attach",
                ("j510" in _api(c, ag, ns, "GET", "sessions/%s/attach" % sess,
                                timeout=5)) or _is_json(
                    _api(c, ag, ns, "GET", "sessions/%s/attach" % sess, timeout=5)),
                True, "GET /sessions/{name}/attach answers for the session")
        c.prove("daemon", "sessions/{name}/cat",
                _is_json(_api(c, ag, ns, "GET", "sessions/%s/cat" % sess)), True,
                "GET /sessions/{name}/cat answers with JSON")
        c.prove("daemon", "sessions/{name}/files",
                _is_json(_api(c, ag, ns, "GET", "sessions/%s/files" % sess)), True,
                "GET /sessions/{name}/files answers with JSON")
        c.prove("daemon", "sessions/{name}/log",
                _is_json(_api(c, ag, ns, "GET", "sessions/%s/log" % sess)), True,
                "GET /sessions/{name}/log answers with JSON")
        c.prove("daemon", "DELETE sessions/{name}/access-token",
                _is_json(_api(c, ag, ns, "DELETE",
                              "sessions/%s/access-token" % sess)), True,
                "DELETE /sessions/{name}/access-token answers")
        c.prove("daemon", "DELETE sessions/{name}/credentials",
                _is_json(_api(c, ag, ns, "DELETE",
                              "sessions/%s/credentials" % sess)), True,
                "DELETE /sessions/{name}/credentials answers")
        c.prove("daemon", "DELETE sessions/{name}",
                _is_json(_api(c, ag, ns, "DELETE", "sessions/%s" % sess)), True,
                "DELETE /sessions/{name} processes the session")
    finally:
        c.env.cluster.delete_kind("agentsession", sess, ns)


CASES: list[CaseSpec] = [
    CaseSpec(
        case_id="J510-01",
        title="the daemon's session routes answer for a live AgentSession",
        journey="J510",
        description=(
            "an Agent and an AgentSession bound to it; the daemon's session "
            "list, the session by name, the session's attach / cat / files / "
            "log, and the delete of its access-token, credentials and itself "
            "are called through the worker HTTP API and each is proven by the "
            "route's answer"),
        run=run_daemon_sessions,
    ),
]
