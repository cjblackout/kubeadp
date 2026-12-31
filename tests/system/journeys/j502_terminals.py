"""Journey J502: the operator terminal routes over WebSocket.

Three long-lived terminal routes no earlier journey proves (a plain HTTP GET
cannot complete the WebSocket upgrade, so none is provable over REST). Each is
proven by the content that really flows over the socket:

  GET /api/v1/namespaces/{namespace}/agents/{name}/terminal
      A shell into the agent's server pod. The case connects, types an echo
      command and proves the marker comes back over the stream.

  GET /api/v1/namespaces/{namespace}/agentsessions/{name}/terminal
      The session terminal, bridged to the orchestrator daemon. The case
      creates a session on a running agent, waits until it is Running, and
      proves a state (JSON text) or terminal (binary) frame arrives in
      read-only mode.

  GET /s/{token}/terminal
      The shared terminal behind a session share link. The case enables the
      share, takes the token from the share Secret, and proves frames arrive
      with the token as the only credential.

Real-only: they need a live agent pod, a live session and the share Secret.
The offline path records one honest marker. The orchestrator runs J502 on
the real cluster.
"""

from __future__ import annotations

import base64
import json
import pathlib
import sys
import time
import uuid

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)
_RUNNER_DIR = _SYSTEM_DIR + "/runner"
if _RUNNER_DIR not in sys.path:
    sys.path.insert(0, _RUNNER_DIR)

from framework import CaseSpec  # noqa: E402
from lib.cleanup import CleanupStack  # noqa: E402
from truth import DEFAULT_MODEL, DEFAULT_PROJECT  # noqa: E402
from ws import connect, WsError  # noqa: E402


def _ns(ctx) -> str:
    return ctx.env.namespace


def _base(ctx) -> str:
    return "/api/v1/namespaces/%s" % ctx.env.namespace


def _poll(ctx, desc, predicate, state, timeout_s, interval_s):
    """Poll predicate until truthy; on timeout fail naming the last state."""
    deadline = time.monotonic() + timeout_s
    while True:
        try:
            val = predicate()
        except Exception as exc:  # noqa: BLE001
            val = None
        if val:
            return val
        if time.monotonic() >= deadline:
            ctx.assert_true(desc, False,
                            "timed out after %ss; last state: %s"
                            % (int(timeout_s), state()))
        time.sleep(interval_s)


# ---------------------------------------------------------------------------
# J502-01: the agent terminal -- a live shell into the server pod, proven by
# an echo marker round-trip over the stream.
# ---------------------------------------------------------------------------
def _agent_terminal_real(ctx, engine) -> None:
    ns = _ns(ctx)
    rest = ctx.env.rest
    # A held job provisions (in real mode) and runs on a real mock agent:
    # the agent is the case's, and the terminal opens a shell into its pod.
    job = ctx.env.create_job(ctx.case.case_id, engine, "j4_busy",
                             "scenario:j4_busy", wait_terminal=False)
    jobname = job["metadata"]["name"]
    agent = (job.get("spec") or {}).get("agentRef", {}).get("name")
    marker = "j502mk%s" % uuid.uuid4().hex[:8]

    with CleanupStack() as cleanup:
        # The agent is run infrastructure provisioned once per run: deleting it
        # here would break the next case's create (the runner caches the
        # provisioning), so the agent is left to the runner's cleanup.
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", jobname, ns),
                    "delete the held job")
        cleanup.add(lambda: rest.post_json(
            "%s/jobs/%s/kill" % (_base(ctx), jobname), {}),
            "stop the held job")

        # The server pod is READY once the held job runs on it.
        last = {"phase": None}

        def _running():
            code, item = rest.get_json("%s/jobs/%s" % (_base(ctx), jobname))
            last["phase"] = (item or {}).get("phase") \
                if isinstance(item, dict) else None
            return True if code == 200 and last["phase"] == "Running" else None

        _poll(ctx, "j502.job.running", _running,
              lambda: "job phase %s" % last["phase"], 120.0, 3.0)

        ws = connect("/api/v1/namespaces/%s/agents/%s/terminal" % (ns, agent))
        try:
            ws.send_binary(("echo %s\n" % marker).encode())
            seen = b""
            deadline = time.monotonic() + 25.0
            while time.monotonic() < deadline and marker.encode() not in seen:
                try:
                    op, payload = ws.recv(2.0)
                except WsError:
                    break
                if op in (0x1, 0x2) and payload:
                    seen += payload
                elif op == 0x8:
                    break
            ctx.assert_true("j502.agents.echo", marker.encode() in seen,
                            "the shell never echoed the marker; last bytes: %r"
                            % seen[-400:])
            ctx.prove("rest",
                      "GET /api/v1/namespaces/{namespace}/agents/{name}/terminal",
                      marker.encode() in seen, True,
                      "the agent terminal runs a live shell into the server pod")
        finally:
            ws.close()


def _case_agent_terminal(ctx, engine) -> None:
    if ctx.env.mode != "real":
        ctx.assert_eq("j502.agents.offline.skipped", ctx.env.mode, "fake")
        return
    _agent_terminal_real(ctx, engine)


# ---------------------------------------------------------------------------
# J502-02/03: the session terminal (read-only) and the shared terminal
# behind a share token -- each proven by a state or terminal frame.
# ---------------------------------------------------------------------------
def _session_terminal_real(ctx, engine, share: bool) -> None:
    ns = _ns(ctx)
    base = _base(ctx)
    rest = ctx.env.rest
    tag = "sh" if share else "ro"
    sess = "j502-%s-%s" % (tag, engine)
    surface = ("GET /s/{token}/terminal" if share
               else "GET /api/v1/namespaces/{namespace}/agentsessions/{name}/terminal")
    token = ""
    # A held job provisions (in real mode) and runs on a real mock agent that
    # hosts sessions; the session is created on that agent.
    job = ctx.env.create_job(ctx.case.case_id, engine, "j4_busy",
                             "scenario:j4_busy", wait_terminal=False)
    jobname = job["metadata"]["name"]
    agent = (job.get("spec") or {}).get("agentRef", {}).get("name")

    with CleanupStack() as cleanup:
        # The agent is run infrastructure provisioned once per run: deleting it
        # here would break the next case's create (the runner caches the
        # provisioning), so the agent is left to the runner's cleanup.
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", jobname, ns),
                    "delete the held job")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agentsession", sess, ns),
                    "delete the session")
        cleanup.add(lambda: rest.post_json(
            "%s/jobs/%s/kill" % (base, jobname), {}),
            "stop the held job")

        code, _b = rest.post_json(
            "%s/agentsessions" % base,
            {"name": sess, "agentName": agent,
             "project": DEFAULT_PROJECT, "model": DEFAULT_MODEL,
             "spec": {"acceptTerms": True}})
        ctx.prove("rest", "POST /api/v1/namespaces/{namespace}/agentsessions",
                  code, 201, "create the session")

        # The daemon only attaches a session it is running: wait for Running.
        last = {"code": None, "phase": None}

        def _running():
            code, item = rest.get_json("%s/agentsessions/%s" % (base, sess))
            last["code"] = code
            last["phase"] = (item or {}).get("phase") \
                if isinstance(item, dict) else None
            return True if code == 200 and last["phase"] == "Running" else None

        def _state():
            return "HTTP %s, phase %s" % (last["code"], last["phase"])

        _poll(ctx, "j502.session.running", _running, _state, 120.0, 3.0)

        if share:
            code, _b = rest.post_json(
                "%s/agentsessions/%s/share" % (base, sess),
                {"enabled": True, "readOnly": True})
            ctx.prove("rest",
                      "POST /api/v1/namespaces/{namespace}/agentsessions/{name}/share",
                      code, 201, "enable the share link")
            sec = ctx.env.cluster.get("secret", "%s-share" % sess, ns) or {}
            token = base64.b64decode(
                (sec.get("data") or {}).get("token") or b"").decode()
            ctx.assert_true("j502.share.token", len(token) > 0,
                            "the share secret carries no token")
            path = "/s/%s/terminal" % token
        else:
            path = "%s/agentsessions/%s/terminal?mode=ro" % (base, sess)

        ws = connect(path, token=token)
        try:
            got_json = False
            got_binary = False
            first = None
            not_json = 0
            deadline = time.monotonic() + 20.0
            while time.monotonic() < deadline and not (got_json or got_binary):
                try:
                    op, payload = ws.recv(3.0)
                except WsError:
                    break
                if op == 0x1 and payload:
                    if first is None:
                        first = payload[:200]
                    try:
                        json.loads(payload)
                        got_json = True
                    except ValueError:
                        not_json += 1
                elif op == 0x2 and payload:
                    got_binary = True
            ctx.assert_true("j502.frames", got_json or got_binary,
                            "no state or terminal frame within 20s; first: %r, "
                            "non-json text frames: %d" % (first, not_json))
            ctx.prove("rest", surface, got_json or got_binary, True,
                      "the terminal stream delivers a state or terminal frame")
        finally:
            ws.close()


def _case_session_terminal(ctx, engine) -> None:
    if ctx.env.mode != "real":
        ctx.assert_eq("j502.sessions.offline.skipped", ctx.env.mode, "fake")
        return
    _session_terminal_real(ctx, engine, share=False)


def _case_share_terminal(ctx, engine) -> None:
    if ctx.env.mode != "real":
        ctx.assert_eq("j502.share.offline.skipped", ctx.env.mode, "fake")
        return
    _session_terminal_real(ctx, engine, share=True)


CASES = [
    CaseSpec(case_id="J502-01", title="the agent terminal",
             journey="J502",
             description="open the agent terminal over WebSocket, type an echo "
                         "command and prove the marker comes back: a live "
                         "shell into the server pod",
             run=_case_agent_terminal),
    CaseSpec(case_id="J502-02", title="the session terminal (read-only)",
             journey="J502",
             description="create a session on a running agent, wait for "
                         "Running, open the read-only session terminal and "
                         "prove a state or terminal frame arrives",
             run=_case_session_terminal),
    CaseSpec(case_id="J502-03", title="the shared session terminal",
             journey="J502",
             description="enable the share of a running session, take the "
                         "token from the share secret and prove frames arrive "
                         "on /s/{token}/terminal with the token as the only "
                         "credential",
             run=_case_share_terminal),
]
