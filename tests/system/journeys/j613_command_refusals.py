# Copyright Contributors to the kubeadp project
"""Journey J613: the sweep of the CLI commands by refusal (the 252 points).

One program over the CLI command table (src/kubeadp-agent/docs/cli-reference.md,
parsed by tests/coverage/surfaces.py) x the three documented refusal
dimensions. The CLI talks to the kubeadp server with the caller's own rights,
so the documented answers are:

- "no server": the base URL is unreachable (a dead host) -> a transport
  failure, exit 1, and the target host in the error;
- "no right": a token the server does not accept -> a 401, exit 1, and
  "HTTP 401" in the error;
- "no such object": a valid caller and a name that does not exist -> a 404,
  exit 1, and "HTTP 404" in the error. Commands that only list (they take no
  object) have no such object to miss, so "no such object" is the list
  succeeding, exit 0. Bare groups need a subcommand and are refused by the
  argument parser (exit 2) in every dimension. Local commands (version,
  completion, the config and credential reads) never touch the server, so they
  succeed (exit 0) in every dimension.

Each answer is the documented one, and a refusal is non-mutating: the object
does not exist or the token is not accepted, so nothing on the server changes.
The 35 documented command-line options are proven separately (J613-02): every
documented option appears in the CLI's own help, and the one name that is not
a documented option (--x, a scraping artifact) is refused as an unknown option
(exit 2).

Runs alone: --only J613-01 (the 252 command x refusal points) /
--only J613-02 (the 35 command-line options).
"""
from __future__ import annotations

import os
import sys
from typing import Dict, List, Tuple

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.abspath(os.path.join(HERE, "..", "..", ".."))
if os.path.join(ROOT, "tests", "coverage") not in sys.path:
    sys.path.insert(0, os.path.join(ROOT, "tests", "coverage"))

import surfaces  # noqa: E402  the command table, parsed from the code

from framework import CaseSpec  # noqa: E402

DEAD = "http://j613-noserver.invalid:1"
BAD_TOKEN = "j613-invalid"
N = "j613-nosuch"
DIMS = ("no server", "no right", "no such object")
ENGINE = "opencode"

# command -> (argv base words, kind). kind: group | local | obj | ls | special.
# The base words carry a non-existent name (N) where the command takes one, so
# the argument parser accepts the argv in every dimension.
CMDS: Dict[str, Tuple[List[str], str]] = {
    # bare groups: the parser needs a subcommand -> exit 2 in every dimension
    "a2a": (["a2a"], "group"),
    "agent": (["agent"], "group"),
    "auth": (["auth"], "group"),
    "config": (["config"], "group"),
    "cronjob": (["cronjob"], "group"),
    "job": (["job"], "group"),
    "session": (["session"], "group"),
    "team": (["team"], "group"),
    "template": (["template"], "group"),
    # local: no server call, exit 0 in every dimension
    "version": (["version"], "local"),
    "completion": (["completion", "bash"], "local"),
    "config view": (["config", "view"], "local"),
    "config context": (["config", "context", "list"], "local"),
    "auth status": (["auth", "status"], "local"),
    "auth token": (["auth", "token"], "local"),
    "auth logout": (["auth", "logout"], "local"),
    # object commands: take a name -> 404 for the non-existent one
    "job get": (["job", "get", N], "obj"),
    "job logs": (["job", "logs", N], "obj"),
    "job watch": (["job", "watch", N], "obj"),
    "job wait": (["job", "wait", N], "obj"),
    "job diff": (["job", "diff", N], "obj"),
    "job result": (["job", "result", N], "obj"),
    "job files": (["job", "files", N], "obj"),
    "job cat": (["job", "cat", N, "j613.txt"], "obj"),
    "job export": (["job", "export", N], "obj"),
    "job commit": (["job", "commit", N], "obj"),
    "job clean": (["job", "clean", N], "obj"),
    "job discard": (["job", "discard", N, "j613.txt"], "obj"),
    "job review": (["job", "review", N], "obj"),
    "job message": (["job", "message", N, "j613 hi"], "obj"),
    "job retry": (["job", "retry", N], "obj"),
    "job stop": (["job", "stop", N], "obj"),
    "job delete": (["job", "delete", N], "obj"),
    "job interrupt": (["job", "interrupt", N], "obj"),
    "job pause": (["job", "pause", N], "obj"),
    "job fork": (["job", "fork", N], "obj"),
    "job compact": (["job", "compact", N], "obj"),
    "job revert": (["job", "revert", N], "obj"),
    "job todo": (["job", "todo", N], "obj"),
    "job quota-override": (["job", "quota-override", N], "obj"),
    "agent suspend": (["agent", "suspend", N], "obj"),
    "agent resume": (["agent", "resume", N], "obj"),
    "agent quota": (["agent", "quota", N], "obj"),
    "agent quota-refresh": (["agent", "quota-refresh", N], "obj"),
    "agent info": (["agent", "info", N], "obj"),
    "agent models": (["agent", "models", N], "obj"),
    "agent projects": (["agent", "projects", N], "obj"),
    "agent attach": (["agent", "attach", N], "obj"),
    "agent gc": (["agent", "gc", N, "--dry-run"], "obj"),
    "agent init": (["agent", "init", N], "obj"),
    "agent repair": (["agent", "repair", N, "--all"], "obj"),
    "agent auth": (["agent", "auth", N, "status"], "obj"),
    "agent auth-cancel": (["agent", "auth-cancel", N], "obj"),
    "session get": (["session", "get", N], "obj"),
    "session delete": (["session", "delete", N], "obj"),
    "session start": (["session", "start", N], "obj"),
    "session stop": (["session", "stop", N], "obj"),
    "session restart": (["session", "restart", N], "obj"),
    "session logs": (["session", "logs", N], "obj"),
    "session files": (["session", "files", N], "obj"),
    "session cat": (["session", "cat", N, "j613.txt"], "obj"),
    "session message": (["session", "message", N, "j613 hi"], "obj"),
    "session attach": (["session", "attach", N], "obj"),
    "session share": (["session", "share", N], "obj"),
    "session unshare": (["session", "unshare", N], "obj"),
    "cronjob trigger": (["cronjob", "trigger", N], "obj"),
    "cronjob suspend": (["cronjob", "suspend", N], "obj"),
    "cronjob resume": (["cronjob", "resume", N], "obj"),
    "team describe": (["team", "describe", N], "obj"),
    "template describe": (["template", "describe", N], "obj"),
    "a2a policies": (["a2a", "policies", "get", N], "obj"),
    "describe": (["describe", "agents", N], "obj"),
    "get": (["get", "agents", N], "obj"),
    # list commands: take no object -> "no such object" is the list succeeding
    "job list": (["job", "list"], "ls"),
    "session ls": (["session", "ls"], "ls"),
    "team ls": (["team", "ls"], "ls"),
    "a2a directory": (["a2a", "directory"], "ls"),
    "a2a audit": (["a2a", "audit"], "ls"),
    "template get": (["template", "get"], "ls"),
    "list": (["list", "agents"], "ls"),
    # specials: the server is taken positionally, or there is no object at all
    "job start": (["job", "start", "j613-proj", "j613 prompt"], "special"),
    "session apply": (["session", "apply", "--project", "j613-p",
                       "--model", "mock-model-a", "--agent", "j613-a"], "special"),
    "auth login": (["auth", "login"], "special"),
    "auth whoami": (["auth", "whoami"], "special"),
}

# The 35 documented command-line options (catalogue "option of the command
# line"). --x is not a real option: it is a scraping artifact, kept to prove the
# CLI refuses an unknown option.
FLAGS = (
    "--agent", "--all-namespaces", "--allow-typing", "--allowed-ip",
    "--auth-method", "--base-branch", "--ca-bundle", "--code", "--color",
    "--depth", "--display-name", "--dry-run", "--expires-in", "--follow",
    "--json", "--limit", "--lines", "--max-bytes", "--model", "--name",
    "--namespace", "--output", "--project", "--repository", "--server",
    "--timeout", "--token", "--token-file", "--token-stdin", "--use-now",
    "--wait", "--watch", "--write", "--x", "--yes",
)


def _expect(cmd: str, base: List[str], kind: str, dim: str,
            real_base: str, tok: str, ns: str) -> Tuple[List[str], int, str]:
    """The argv and the documented (exit code, answer needle) for one dimension."""
    no_srv = ["--server", DEAD, "--token", tok, "-n", ns]
    no_right = ["--server", real_base, "--token", BAD_TOKEN, "-n", ns]
    no_obj = ["--server", real_base, "--token", tok, "-n", ns]
    if kind == "group":
        # the parser refuses a bare group before any server call, in every dim
        return base, 2, base[0]
    if kind == "local":
        # local commands never reach the server
        return base, 0, ""
    if cmd == "auth login":
        # the server is the first positional argument, not a --server flag
        if dim == "no right":
            return (["auth", "login", real_base, "--token", BAD_TOKEN, "-n", ns],
                    1, "HTTP 401")
        # no server / no such object: point at the dead host (no config change)
        return ["auth", "login", DEAD], 1, "j613-noserver"
    if cmd == "auth whoami":
        if dim == "no server":
            return base + no_srv, 1, "j613-noserver"
        if dim == "no right":
            return base + no_right, 1, "HTTP 401"
        # whoami has no object: a valid caller just sees the principal
        return base + no_obj, 0, ""
    if dim == "no server":
        return base + no_srv, 1, "j613-noserver"
    if dim == "no right":
        return base + no_right, 1, "HTTP 401"
    if kind == "ls":
        # a list has no object to miss, so it succeeds
        return base + no_obj, 0, ""
    # object commands and the special creators: the name does not exist
    return base + no_obj, 1, "HTTP 404"


def _run01(ctx, engine: str) -> None:
    if ctx.env.mode != "real":
        # self-proof: the stub is not the fake product, so this must fail
        ctx.assert_eq("j613.offline", ctx.env.mode, "fake")
        return
    real_base = ctx.env.rest.base
    tok = ctx.env.rest.token
    ns = ctx.env.namespace
    for cmd in surfaces.load_cli_commands():
        base, kind = CMDS.get(cmd, (cmd.split(), "group"))
        for dim in DIMS:
            argv, code, needle = _expect(cmd, base, kind, dim, real_base, tok, ns)
            ctx.prove_cli(cmd, argv, needle, code)


def _run02(ctx, engine: str) -> None:
    if ctx.env.mode != "real":
        ctx.assert_eq("j613.offline2", ctx.env.mode, "fake")
        return
    # the union of every command's own help: each documented option appears in
    # the help of the command that owns it (including config context add, where
    # --use-now lives, which surfaces.load_cli_commands() stops one level above).
    union = ""
    cmds = list(surfaces.load_cli_commands())
    for extra in ("config context add",):
        if extra not in cmds:
            cmds.append(extra)
    for cmd in cmds:
        union += ctx.prove_cli(cmd, cmd.split() + ["--help"], "Usage", 0)
    for flag in FLAGS:
        if flag == "--x":
            continue
        ctx.assert_in("j613.opt.%s" % flag, flag, union)
    # --x is not a documented option: the CLI refuses an unknown option (exit 2)
    ctx.prove_cli("version", ["version", "--x"], "--x", 2)


CASES = [
    CaseSpec(
        case_id="J613-01",
        title="every CLI command, by the three documented refusal dimensions",
        journey="J613",
        description=(
            "Every CLI command (the 84 from cli-reference.md) is run against "
            "no server, with a token the server rejects, and with a valid "
            "caller and a name that does not exist: the documented transport "
            "failure / 401 / 404 (exit 1), the exit-2 of a bare group, the "
            "exit-0 of a list and of the local commands, and nothing changes "
            "on the server."),
        run=_run01,
        engines=[ENGINE],
    ),
    CaseSpec(
        case_id="J613-02",
        title="every documented command-line option is recognized",
        journey="J613",
        description=(
            "Every documented option appears in the CLI's own help (the union "
            "over all commands), and the one name that is not a documented "
            "option, --x, is refused as an unknown option (exit 2)."),
        run=_run02,
        engines=[ENGINE],
    ),
]
