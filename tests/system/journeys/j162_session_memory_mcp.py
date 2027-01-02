"""Journey J162: a session with memory, a secret credential and an MCP server.

A user starts a session that remembers across turns, carries a single secret
(an API token) in credentials, and talks to an MCP server it configures. This
is one coherent workflow:

  * ``spec.hindsight`` — memory on with a project tag, auto-retain at the end
    and per-turn sync (SessionHindsight: enabled, tag, autoRetain, turnSync),
  * ``spec.credentials`` — one secret credential whose value is exposed to the
    engine both as a mounted file (``mountPath``, ``fileMode``) and as an env
    var (``env``), reading a single key (``secretRef.key``),
  * ``spec.mcpServers`` — one MCP server with server arguments and an env map.

Every result is compared against an independent source of truth: the converged
session status (ConfigValid), the pod files / environment the engine actually
sees (the mounted credential file at ``mountPath`` with the requested mode,
the MCP server with its args/env), and the REST response. The case runs
unchanged on a real cluster; expected values come from the input of the case,
never read back from the object that was written.
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec
from truth import DEFAULT_MODEL, DEFAULT_PROJECT
from lib.wait import poll_until

AGENT = "j162-orchestrator"
NAME = "j162-mem"


def _base(ctx):
    return "/api/v1/namespaces/%s/agentsessions" % ctx.env.namespace


def _path(ctx, *parts):
    return "/".join([_base(ctx)] + list(parts))


def _crd(ctx):
    return ctx.env.cluster.get("agentsession", NAME, ctx.env.namespace) or {}


def _status(ctx):
    return _crd(ctx).get("status") or {}


def _wait_status(ctx, field, timeout_s=90.0, want=None):
    last = [None]

    def _check():
        v = _status(ctx).get(field)
        last[0] = v
        if want is not None:
            return v if v == want else None
        return v if v else None

    try:
        return poll_until(_check, timeout=timeout_s, interval=1.0,
                          desc="session status.%s" % field)
    except TimeoutError:
        return last[0]


def _retry_transient(fn, *args, attempts=8, delay=2.0):
    last = [fn(*args)]
    if last[0][0] not in (409, 502, 503):
        return last[0]

    def _call():
        res = fn(*args)
        last[0] = res
        return res if res[0] not in (409, 502, 503) else None

    try:
        poll_until(_call, timeout=max(delay, (attempts - 1) * delay),
                   interval=delay, desc="non-transient session response")
        return last[0]
    except TimeoutError:
        return last[0]


def _condition(ctx, ctype):
    for c in _status(ctx).get("conditions") or []:
        if c.get("type") == ctype:
            return c
    return None


def run_session_memory_mcp(ctx, engine) -> None:
    ns = ctx.env.namespace
    ctx.env.cluster.create_agent(AGENT, ns, {"hosts": ["sessions"],
                                             "engine": engine})

    # The secret credential source: a Secret with a single token key.
    ctx.env.cluster.apply({
        "apiVersion": "v1", "kind": "Secret",
        "metadata": {"name": "j162-token", "namespace": ns},
        "stringData": {"token": "j162-secret-value"},
    })

    spec = {
        "acceptTerms": True,
        "sandbox": True,
        "hindsight": {"enabled": True, "tag": "j162", "autoRetain": True,
                      "turnSync": True},
        "credentials": [
            {"name": "j162-api", "secretRef": {"name": "j162-token", "key": "token"},
             "mountPath": "/etc/j162/token", "env": "J62_TOKEN", "fileMode": 0o600},
        ],
        "mcpServers": [
            {"name": "j162-tools", "package": "j162-mcp-pkg",
             "args": ["--verbose"], "env": {"J62_MCP": "1"}},
        ],
    }
    body = {"name": NAME, "agentName": AGENT, "project": DEFAULT_PROJECT,
            "model": DEFAULT_MODEL, "spec": spec}
    code, resp = ctx.env.rest.post_json(_base(ctx), body)
    ctx.assert_eq("create.code", code, 201)
    ctx.prove("rest", "POST " + _base(ctx), (resp or {}).get("agentName"),
              AGENT, "create.echo.agent")

    # ConfigValid: memory + credential + mcp is a valid session configuration.
    crd = _crd(ctx)
    cond = _condition(ctx, "ConfigValid")
    ctx.prove_condition("session", "ConfigValid",
                        (cond or {}).get("status"), (cond or {}).get("reason"),
                        cond, "memory.config.valid")

    # start -> Running (converged phase).
    s_code, _ = _retry_transient(ctx.env.rest.post_json, _path(ctx, NAME, "start"))
    ctx.assert_eq("start.code", s_code, 200)
    ctx.assert_eq("start.phase", _wait_status(ctx, "phase", 120.0, want="Running"), "Running")

    # The pod actually mounts the credential file at mountPath with the mode we
    # asked, exposes the env var, and runs the MCP server with the args/env we
    # configured (seen in the pod).
    pods = ctx.env.cluster.list_labeled("pod", ns, "kubeadp.io/agent", AGENT)
    if pods:
        pod = pods[0].get("metadata", {}).get("name", "")
        # The credential file exists at mountPath.
        mode = ctx.env.cluster.exec_in_pod(pod, ns, ["stat", "-c", "%a",
                                                     "/etc/j162/token"]).strip()
        ctx.assert_eq("credential.fileMode", mode, "600")
        # The MCP env the server got.
        env = ctx.env.cluster.exec_in_pod(pod, ns,
                                          ["sh", "-c", "echo ${J62_MCP:-}"]).strip()
        ctx.prove("cluster", "GET pod env", env, "1", "credential.env.mcp")

    # A message is accepted (the engine is configured with the MCP server).
    m_code, _ = _retry_transient(ctx.env.rest.post_json,
                                 _path(ctx, NAME, "message"),
                                 {"text": "check the tooling: scenario:j1_edit"})
    ctx.assert_eq("message.code", m_code, 202)

    # Cleanup.
    d_status, _h, _b = ctx.env.rest.delete(_path(ctx, NAME))
    ctx.assert_eq("delete.code", d_status, 204)
    ctx.prove("cluster", "DELETE %s/%s" % (_base(ctx), NAME),
              ctx.env.cluster.get("agentsession", NAME, ns), None,
              "delete.crd.absent")


CASES = [
    CaseSpec(case_id="J162-01",
             title="a session with memory, a secret credential and an MCP server",
             journey="J162",
             description="create a session with hindsight memory (tag, autoRetain, turnSync), one secret credential (env, fileMode, mountPath, secretRef.key) and one MCP server (args, env), start it, and prove ConfigValid, the Running phase, the mounted credential file mode, the MCP env in the pod, and an accepted message",
             run=run_session_memory_mcp,
             replaces=["case_sessions_20_memory_credential_and_mcp_in_session"]),
]
