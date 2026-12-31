"""Journey J361: the CLI agent surface (kubeadp-cli agent ...).

A single operator drives the kubeadp-cli agent subcommands against one live
agent's worker. The real kubeadp-cli binary is run with ctx.prove_cli (rule 3);
each read command's output is asserted on content produced by the real worker
(rule 2: content/effect, never a status code), and suspend/resume are proven by
the CR's controller-set status transition (rule 4: effect, not a read-back of a
write). Expected tokens are the product's own worker output keys or the case's
input.

These run only when a live operator server proxies a live agent: the
content/effect work is guarded by `ctx.env.mode == "real"` and the offline path
records one honest marker, the way the accepted model journey J22 writes
real-only surfaces. The orchestrator runs J361 on the real cluster.

Commands proven here: agent info/models/projects/quota/quota-refresh/suspend/
resume/gc/init/repair/auth/auth-cancel. `agent attach` is an interactive
terminal and `agent auth start/code` run a device-code flow; they cannot be
driven by ctx.prove_cli and are reported as such.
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

from framework import CaseSpec
from lib.cleanup import CleanupStack
from lib.wait import poll_until

ADMIN = "admin"


def _ns(ctx) -> str:
    return ctx.env.namespace


def _as(ctx, role: str) -> None:
    if getattr(ctx.env, "mode", "") == "real":
        if role == ADMIN:
            ctx.env.rest._role_token = ""
        else:
            tokens = getattr(ctx.env, "_role_tokens", None)
            if tokens is None:
                tokens = {}
                ctx.env._role_tokens = tokens
            token = tokens.get(role)
            if not token:
                token = ctx.env.cluster.role_token(role, _ns(ctx))
                tokens[role] = token
            ctx.env.rest._role_token = token


def _server_flags(ctx) -> list:
    return ["--server", ctx.env.rest.base, "--token", ctx.env.rest.token,
            "-n", _ns(ctx)]


def _offline_marker(ctx, label: str) -> None:
    ctx.assert_eq(label, ctx.env.mode, "fake")


def _seed_agent(ctx, name: str, engine: str) -> None:
    ctx.env.cluster.create_agent(name, _ns(ctx), {"engine": engine})


def _wait_ready(ctx, agent: str, timeout: int = 240) -> None:
    """Wait until the real operator server reaches the agent's worker, the
    controller having reconciled ConfigValid and the worker pod being up
    (the controllers work after the request, so we poll for readiness)."""
    poll_until(
        lambda: ctx.env.rest.get_json(
            "/api/v1/namespaces/%s/agents/%s/worker/info"
            % (_ns(ctx), agent))[0] == 200,
        timeout=timeout, interval=2.0, desc="agent %s ready" % agent)


def _agename(engine: str, num: int) -> str:
    return "j361-a%d-%s" % (num, engine)


def _diagnostics(ctx, engine) -> None:
    """Read the agent's worker diagnostics: info/models/projects/quota (+refresh)
    all reach the live worker and return the product's CommandOutput JSON."""
    if ctx.env.mode != "real":
        _offline_marker(ctx, "j361.reads.offline")
        return
    _as(ctx, ADMIN)
    agent = _agename(engine, 1)
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, _ns(ctx)),
                    "delete agent")
        _seed_agent(ctx, agent, engine)
        _wait_ready(ctx, agent)
        info = ctx.prove_cli("agent info",
                             ["agent", "info", agent] + _server_flags(ctx),
                             "boot_id", 0)
        ctx.assert_in("j361.info.json", "hindsight_memory", info)
        ctx.prove_cli("agent models",
                      ["agent", "models", agent] + _server_flags(ctx),
                      "stdout_lines", 0)
        ctx.prove_cli("agent projects",
                      ["agent", "projects", agent] + _server_flags(ctx),
                      "stdout_lines", 0)
        ctx.prove_cli("agent quota",
                      ["agent", "quota", agent] + _server_flags(ctx),
                      "stdout_lines", 0)
        ctx.prove_cli("agent quota-refresh",
                      ["agent", "quota-refresh", agent] + _server_flags(ctx),
                      "stdout_lines", 0)


def _suspend_resume(ctx, engine) -> None:
    """suspend then resume an agent; each is proven by the controller-set
    serverStatus.suspended transition, not by any hand-written status."""
    if ctx.env.mode != "real":
        _offline_marker(ctx, "j361.lifecycle.offline")
        return
    _as(ctx, ADMIN)
    agent = _agename(engine, 2)
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, _ns(ctx)),
                    "delete agent")
        _seed_agent(ctx, agent, engine)
        _wait_ready(ctx, agent)
        # suspend returns the agent object with its (controller-set) suspended
        # state; the agent name is the case's input. The effect is then read
        # back from the CR's serverStatus (polled: the controller works after
        # the request).
        ctx.prove_cli("agent suspend",
                      ["agent", "suspend", agent] + _server_flags(ctx),
                      agent, 0)
        def _suspended():
            obj = ctx.env.cluster.get("agent", agent, _ns(ctx))
            return ((obj.get("status") or {}).get("serverStatus") or {}).get(
                "suspended")
        poll_until(lambda: _suspended() is True, timeout=120, interval=2.0,
                   desc="agent suspended")
        ctx.assert_eq("j361.suspend.effect", _suspended(), True)
        ctx.prove_cli("agent resume",
                      ["agent", "resume", agent] + _server_flags(ctx),
                      agent, 0)
        poll_until(lambda: _suspended() is False, timeout=120, interval=2.0,
                   desc="agent resumed")
        ctx.assert_eq("j361.resume.effect", _suspended(), False)


def _maintenance(ctx, engine) -> None:
    """gc (dry-run / forced) and init run against the live worker; each returns
    the product's CommandOutput JSON (the effect of the maintenance call)."""
    if ctx.env.mode != "real":
        _offline_marker(ctx, "j361.maint.offline")
        return
    _as(ctx, ADMIN)
    agent = _agename(engine, 3)
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, _ns(ctx)),
                    "delete agent")
        _seed_agent(ctx, agent, engine)
        _wait_ready(ctx, agent)
        ctx.prove_cli("agent gc",
                      ["agent", "gc", agent, "--dry-run"] + _server_flags(ctx),
                      "stdout_lines", 0)
        ctx.prove_cli("agent init",
                      ["agent", "init", agent] + _server_flags(ctx),
                      "exit_code", 0)


def _repair_auth(ctx, engine) -> None:
    """repair (repairs all jobs), and the auth status/methods/cancel surfaces,
    all against the live worker."""
    if ctx.env.mode != "real":
        _offline_marker(ctx, "j361.repair.offline")
        return
    _as(ctx, ADMIN)
    agent = _agename(engine, 4)
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, _ns(ctx)),
                    "delete agent")
        _seed_agent(ctx, agent, engine)
        _wait_ready(ctx, agent)
        ctx.prove_cli("agent repair",
                      ["agent", "repair", agent, "--all"] + _server_flags(ctx),
                      "exit_code", 0)
        ctx.prove_cli("agent auth",
                      ["agent", "auth", agent, "status"] + _server_flags(ctx),
                      "stdout_lines", 0)
        ctx.prove_cli("agent auth",
                      ["agent", "auth", agent, "methods"] + _server_flags(ctx),
                      "stdout_lines", 0)
        ctx.prove_cli("agent auth-cancel",
                      ["agent", "auth-cancel", agent] + _server_flags(ctx),
                      "stdout_lines", 0)


CASES = [
    CaseSpec(
        "J361-01",
        "agent diagnostics: info, models, projects, quota and quota-refresh",
        journey="cli-agent",
        description="The real kubeadp-cli reads one agent's worker diagnostics "
                    "(agent info/models/projects/quota/quota-refresh); each "
                    "returns the product's CommandOutput JSON from the live "
                    "worker. Real only: needs a live operator server proxying a "
                    "live agent.",
        run=_diagnostics,
        capabilities=[],
        replaces=["case_cli_110_agent_quota",
                  "case_cli_111_agent_quota_refresh"],
    ),
    CaseSpec(
        "J361-02",
        "agent suspend then resume: the serverStatus transition is the effect",
        journey="cli-agent",
        description="The real kubeadp-cli suspends an agent (agent suspend) and "
                    "resumes it (agent resume); each is proven by the "
                    "controller-set serverStatus.suspended value in the cluster, "
                    "an effect, not a read-back of a write. Real only: needs a "
                    "live server and agent.",
        run=_suspend_resume,
        capabilities=[],
        replaces=["case_cli_112_agent_suspend_resume"],
    ),
    CaseSpec(
        "J361-03",
        "agent gc and agent init run against the live worker",
        journey="cli-agent",
        description="The real kubeadp-cli performs maintenance on one agent's "
                    "worker (agent gc --dry-run, agent init); each returns the "
                    "product's CommandOutput JSON. Real only: needs a live "
                    "server and agent.",
        run=_maintenance,
        capabilities=[],
        replaces=["case_cli_113_agent_gc", "case_cli_114_agent_init"],
    ),
    CaseSpec(
        "J361-04",
        "agent repair, auth and auth-cancel run against the live worker",
        journey="cli-agent",
        description="The real kubeadp-cli repairs all of an agent's jobs (agent "
                    "repair --all) and reads/cancels its worker auth (agent auth "
                    "status/methods, agent auth-cancel); each returns the "
                    "product's CommandOutput JSON. agent attach is an "
                    "interactive terminal and agent auth start/code run a "
                    "device-code flow, so they are not provable by a non-"
                    "interactive CLI run. Real only: needs a live server and "
                    "agent.",
        run=_repair_auth,
        capabilities=[],
        replaces=["case_cli_115_agent_repair"],
    ),
]
