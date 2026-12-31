"""Journey J360: the CLI auth and config surface (kubeadp-cli auth/config).

A single operator drives the kubeadp-cli auth and config commands end to end.
The real kubeadp-cli binary is run with ctx.prove_cli (rule 3) against the real
server and a private KUBEADP_CLI_CONFIG file, so nothing here reads back through
the simulation. Every expected token is a literal the CLI itself prints or the
input the case supplies (rule 6).

The auth/config commands are LOCAL (they read and write the CLI config file and,
for login/whoami, reach the operator server). They therefore run only when a
live operator server and an operator token are present: the content/effect work
is guarded by `ctx.env.mode == "real"` and the offline path records one honest
marker, exactly the way the accepted model journey J22 writes real-only
surfaces. The orchestrator runs J360 on the real cluster where the real branches
actually run kubeadp-cli.

Commands proven here: auth login/status/token/whoami/logout, config
context add/list/use/delete, config view. `completion` is already proven by J42.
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

ADMIN = "admin"
NS_LABEL = "j360"


def _ns(ctx) -> str:
    return ctx.env.namespace


def _as(ctx, role: str) -> None:
    """Switch the caller authority to `role` on the REAL server (offline modes
    never reach here). Empty token = the runner's admin caller."""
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
    """The cluster-plane flags a real kubeadp-cli needs to reach the operator
    server the runner drives (its base URL and caller's bearer token)."""
    return ["--server", ctx.env.rest.base, "--token", ctx.env.rest.token,
            "-n", _ns(ctx)]


def _offline_marker(ctx, label: str) -> None:
    """Honest marker for a real-only surface: offline the fake does not model a
    live operator server, so the case records that the content/effect work is
    carried by the orchestrator's real run."""
    ctx.assert_eq(label, ctx.env.mode, "fake")


def _cfg_path(ctx) -> str:
    """A fresh per-case CLI config file, so local config/auth commands never
    touch a shared config and never affect other cases."""
    return "/tmp/j360-%s-%s.toml" % (ctx.env.namespace, ctx.case.case_id)


def _cfg_env(ctx) -> dict:
    return {"KUBEADP_CLI_CONFIG": _cfg_path(ctx)}


def run_auth_lifecycle(ctx, engine) -> None:
    """auth login/status/token/whoami/logout as one workflow against the real
    operator server and a private CLI config file."""
    if ctx.env.mode != "real":
        _offline_marker(ctx, "j360.auth.offline")
        return
    _as(ctx, ADMIN)
    ctx_name = "j360-ctx-%s" % ctx.case.case_id
    with CleanupStack() as cleanup:
        cleanup.add(lambda: _rm(_cfg_path(ctx)), "remove cli config")
        token = ctx.env.rest.token
        # login hits the operator server (GET /api/v1/info) and persists a context.
        ctx.prove_cli("auth login",
                      ["auth", "login", "--server", ctx.env.rest.base,
                       "--namespace", _ns(ctx), "--auth-method", "token",
                       "--name", ctx_name, "--token", token] + _server_flags(ctx),
                      "Logged in to", 0, env=_cfg_env(ctx))
        # status and token resolve the (flag) credential locally.
        ctx.prove_cli("auth status",
                      ["auth", "status", "--token", token], "Authenticated", 0,
                      env=_cfg_env(ctx))
        ctx.prove_cli("auth token",
                      ["auth", "token", "--token", token], "Authenticated", 0,
                      env=_cfg_env(ctx))
        # whoami reads the operator server identity.
        ctx.prove_cli("auth whoami",
                      ["auth", "whoami"] + _server_flags(ctx), "User:", 0,
                      env=_cfg_env(ctx))
        # logout removes the active context.
        ctx.prove_cli("auth logout", ["auth", "logout"],
                      "removed active context", 0, env=_cfg_env(ctx))


def _rm(path: str) -> None:
    try:
        import os
        os.remove(path)
    except OSError:
        return None


def run_config_lifecycle(ctx, engine) -> None:
    """config context add/list/use/delete and config view as one workflow, all
    local to a private CLI config file."""
    if ctx.env.mode != "real":
        _offline_marker(ctx, "j360.config.offline")
        return
    _as(ctx, ADMIN)
    name = "j360-cfg-%s" % ctx.case.case_id
    with CleanupStack() as cleanup:
        cleanup.add(lambda: _rm(_cfg_path(ctx)), "remove cli config")
        ctx.prove_cli("config context",
                      ["config", "context", "add", "--name", name,
                       "--server", ctx.env.rest.base, "--namespace", _ns(ctx),
                       "--auth-method", "token", "--use-now"],
                      "saved", 0, env=_cfg_env(ctx))
        ctx.prove_cli("config view", ["config", "view"],
                      "[contexts]", 0, env=_cfg_env(ctx))
        # list shows the saved context row (the saved name is the content proof).
        ctx.prove_cli("config context", ["config", "context", "list"],
                      name, 0, env=_cfg_env(ctx))
        ctx.prove_cli("config context", ["config", "context", "use", name],
                      "Switched", 0, env=_cfg_env(ctx))
        ctx.prove_cli("config context", ["config", "context", "delete", name],
                      "deleted", 0, env=_cfg_env(ctx))


CASES = [
    CaseSpec(
        "J360-01",
        "auth login, status, token, whoami and logout as one workflow",
        journey="cli-auth",
        description="The real kubeadp-cli authenticates against the operator "
                    "server (auth login), reports the resolved credential (auth "
                    "status/token), asks who is calling (auth whoami) and logs "
                    "out, against a private CLI config file. Real only: needs a "
                    "live operator server and the operator token.",
        run=run_auth_lifecycle,
        capabilities=[],
        replaces=["case_cli_097_auth_login_and_whoami",
                  "case_cli_099_auth_whoami_no_config"],
    ),
    CaseSpec(
        "J360-02",
        "config context add, view, list, use and delete as one workflow",
        journey="cli-auth",
        description="The real kubeadp-cli manages a private CLI config file: "
                    "context add saves it, config view prints the toml, list "
                    "shows the current-context row, use switches and delete "
                    "removes it. Real only: needs the kubeadp-cli binary with a "
                    "writable KUBEADP_CLI_CONFIG.",
        run=run_config_lifecycle,
        capabilities=[],
        replaces=["case_cli_093_config_contexts",
                  "case_cli_094_config_view"],
    ),
]
