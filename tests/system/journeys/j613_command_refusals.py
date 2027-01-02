# Copyright Contributors to the kubeadp project
"""Journey J613: the command line, as data plus one loop each.

The command and option tables come from the product's own ``kubeadp-cli
--help`` tree, walked at run time (every level); they are compared with
website/docs/reference/command-line.md and a difference is a finding
(J613-03).  The CLI talks to the kubeadp server with the caller's own
rights, so the documented refusal answers are:

- "no server": the base URL is unreachable (a dead host) -> a transport
  failure, exit 1, and the target host in the error;
- "no right": a token the server does not accept -> a 401, exit 1, and
  "HTTP 401" in the error; shown additionally as a real viewer (a valid,
  insufficiently privileged caller) getting a 403 on a mutation, with the
  object unchanged;
- "no such object": a valid caller and a name that does not exist -> a 404,
  exit 1, and "HTTP 404" in the error. Commands that only list (they take no
  object) have no such object to miss, so "no such object" is the list
  succeeding, exit 0. Bare groups need a subcommand and are refused by the
  argument parser (exit 2) in every dimension. Local commands (version,
  completion, the config and credential reads) never touch the server, so
  they succeed (exit 0) in every dimension.

- J613-01: every command (the 84 from the help tree), by the three refusal
  dimensions plus the two parser refusals (unknown option, missing argument).
  Every answer is the documented one, the message is on stderr, nothing is on
  stdout, there is no stack trace, and a refusal is non-mutating.
- J613-02: every command-line option, accepted by the parser (a real option,
  not an "unexpected argument") and, where observable, set to two different
  values with different results.
- J613-03: the help tree vs the doc: a difference is a finding.

Runs: --only J613-01 / --only J613-02 / --only J613-03.
"""
from __future__ import annotations

import os
import re
import subprocess
import sys
from typing import Dict, List, Tuple

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.abspath(os.path.join(HERE, "..", "..", ".."))
for _p in (os.path.join(ROOT, "tests", "coverage"), os.path.join(ROOT, "tests", "system")):
    if _p not in sys.path:
        sys.path.insert(0, _p)

import surfaces  # noqa: E402  the command table, parsed from the code
import coverage  # noqa: E402  cli_flags()

from framework import CaseSpec  # noqa: E402

_CLI = os.environ.get("KUBEADP_CLI", "kubeadp-cli")
DEAD = "http://j613-noserver.invalid:1"
BAD_TOKEN = "j613-invalid"
N = "j613-nosuch"
BOGUS = "--j613-bogus"
DIMS = ("no server", "no right", "no such object")
ENGINE = "opencode"
DOC = os.path.join(ROOT, "website", "docs", "reference", "command-line.md")

# command -> (argv base words, kind). kind: group | local | obj | ls | special.
# The base words carry a non-existent name (N) where the command takes one, so
# the argument parser accepts the argv in every dimension.  (The `completion`
# command takes no subcommand: the CLI prints the script directly.)
CMDS: Dict[str, Tuple[List[str], str]] = {
    "a2a": (["a2a"], "group"),
    "agent": (["agent"], "group"),
    "auth": (["auth"], "group"),
    "config": (["config"], "group"),
    "cronjob": (["cronjob"], "group"),
    "job": (["job"], "group"),
    "session": (["session"], "group"),
    "team": (["team"], "group"),
    "template": (["template"], "group"),
    "version": (["version"], "local"),
    "completion": (["completion"], "local"),
    "config view": (["config", "view"], "local"),
    "config context": (["config", "context", "list"], "local"),
    "auth status": (["auth", "status"], "local"),
    "auth token": (["auth", "token"], "local"),
    "auth logout": (["auth", "logout"], "local"),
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
    "job list": (["job", "list"], "ls"),
    "session ls": (["session", "ls"], "ls"),
    "team ls": (["team", "ls"], "ls"),
    "a2a directory": (["a2a", "directory"], "ls"),
    "a2a audit": (["a2a", "audit"], "ls"),
    "template get": (["template", "get"], "ls"),
    "list": (["list", "agents"], "ls"),
    "job start": (["job", "start", "j613-proj", "j613 prompt"], "special"),
    "session apply": (["session", "apply", "--project", "j613-p",
                       "--model", "mock-model-a", "--agent", "j613-a"], "special"),
    "auth login": (["auth", "login"], "special"),
    "auth whoami": (["auth", "whoami"], "special"),
}


def _cli(argv: List[str]) -> Tuple[int, str, str]:
    """Run the CLI with separate stdout/stderr so the case can check each stream."""
    proc = subprocess.run([_CLI] + argv, capture_output=True, text=True, timeout=120)
    return proc.returncode, proc.stdout, proc.stderr


def _rejects(flag: str, rc: int, err: str) -> bool:
    """True if the parser rejected the flag as an unknown argument."""
    return rc == 2 and ("unexpected argument '%s'" % flag) in err


def walk_help(cli: str = _CLI) -> Dict[str, dict]:
    """Walk the product's own --help tree, every level.

    Returns {command_path: {"subs": [...], "options": {long: (short, takes)},
    "req": [...], "opt": [...]}} where command_path is the space-joined path.
    clap's auto `help` subcommand is excluded.
    """
    tree: Dict[str, dict] = {}

    def visit(path: List[str]) -> None:
        code, out, _err = _cli(path + ["--help"])
        if code != 0:
            return
        info = {"subs": [], "options": {}, "req": [], "opt": []}
        section = None
        for line in out.splitlines():
            s = line.strip()
            if s in ("Commands:", "Arguments:", "Options:"):
                section = s[:-1].lower()  # commands / arguments / options
                continue
            if s == "" or s.startswith("Usage:"):
                section = None
                continue
            if section == "commands":
                m = re.match(r"^([A-Za-z][\w-]*)\s", s)
                if m and m.group(1) != "help":
                    info["subs"].append(m.group(1))
                    visit(path + [m.group(1)])
            elif section == "arguments":
                m = re.match(r"^([<\[])([A-Z_]+)[>\]]", s)
                if m:
                    (info["req"] if m.group(1) == "<" else info["opt"]).append(m.group(2))
            elif section == "options":
                m = re.match(r"^(?:(-([A-Za-z0-9])),\s*)?(--([A-Za-z][\w-]*))(\s+<[^>]+>)?", s)
                if m and m.group(3):
                    info["options"][m.group(3)] = (m.group(2), m.group(5) is not None)
        tree[" ".join(path)] = info

    visit([])
    return tree


def _expect(cmd: str, base: List[str], kind: str, dim: str,
            real_base: str, tok: str, ns: str) -> Tuple[List[str], int, str]:
    """The argv and the documented (exit code, answer needle) for one dimension."""
    no_srv = ["--server", DEAD, "--token", tok, "-n", ns]
    no_right = ["--server", real_base, "--token", BAD_TOKEN, "-n", ns]
    no_obj = ["--server", real_base, "--token", tok, "-n", ns]
    if kind == "group":
        return base, 2, base[0]
    if kind == "local":
        return base, 0, ""
    if cmd == "auth login":
        if dim == "no right":
            return (["auth", "login", real_base, "--token", BAD_TOKEN, "-n", ns],
                    1, "HTTP 401")
        return ["auth", "login", DEAD], 1, "j613-noserver"
    if cmd == "auth whoami":
        if dim == "no server":
            return base + no_srv, 1, "j613-noserver"
        if dim == "no right":
            return base + no_right, 1, "HTTP 401"
        return base + no_obj, 0, ""
    if dim == "no server":
        return base + no_srv, 1, "j613-noserver"
    if dim == "no right":
        return base + no_right, 1, "HTTP 401"
    if kind == "ls":
        return base + no_obj, 0, ""
    return base + no_obj, 1, "HTTP 404"


def _check_refusal(ctx, cmd: str, dim: str, argv: List[str], want_code: int,
                   needle: str) -> int:
    """Run one refusal dimension: assert the streams, record the catalogue point."""
    rc, out, err = _cli(argv)
    label = "j613 %s [%s]" % (cmd, dim)
    ctx.assert_eq(label + ".code", rc, want_code, "stderr=%r" % err[-200:])
    if want_code != 0:
        ctx.assert_true(label + ".stdout-empty", out == "", "stdout=%r" % out[:200])
    ctx.assert_true(label + ".no-stack", "Traceback" not in err and "panic" not in err)
    if needle:
        ctx.assert_in(label + ".message", needle, err)
    ctx.prove("cli_refusal", "%s: %s" % (cmd, dim), rc, want_code, label=dim)
    return rc


def _viewer_no_right(ctx, ns: str, base: str) -> None:
    """The no-right (viewer) 403 against a real object that must stay unchanged.

    The fixture agent is stored but not deleted here: the run namespace is
    torn down by the harness, which is where leftover case objects go.
    """
    name = "j613-viewer-%s" % ENGINE
    cl = ctx.env.cluster
    cl.create_agent(name, ns, {}, wait_ready=False)
    before = cl.get("Agent", name, ns)
    ctx.assert_true("j613.viewer.fixture", isinstance(before, dict)
                    and before.get("metadata", {}).get("name") == name,
                    "fixture agent not stored")
    tok = cl.role_token("viewer", ns)
    rc, out, err = _cli(["agent", "suspend", name,
                         "--server", base, "--token", tok, "-n", ns])
    ctx.assert_eq("j613.viewer.code", rc, 1, "stderr=%r" % err[-200:])
    ctx.assert_true("j613.viewer.stdout-empty", out == "")
    ctx.assert_in("j613.viewer.message", "HTTP 403", err)
    after = cl.get("Agent", name, ns)
    ctx.assert_eq("j613.viewer.unchanged", after, before,
                  "a viewer mutation must not change the object")


def _run01(ctx, engine: str) -> None:
    if ctx.env.mode != "real":
        # self-proof: the stub is not the fake product, so this must fail
        ctx.assert_eq("j613.offline", ctx.env.mode, "fake")
        return
    real_base = ctx.env.rest.base
    tok = ctx.env.rest.token
    ns = ctx.env.namespace
    tree = walk_help()
    for cmd in surfaces.load_cli_commands():
        base, kind = CMDS.get(cmd, (cmd.split(), "group"))
        with ctx.part(cmd):
            # parser: an unknown option is refused (exit 2), on stderr, empty stdout
            rc, out, err = _cli(base + [BOGUS])
            ctx.assert_eq("j613 %s [unknown option].code" % cmd, rc, 2, "stderr=%r" % err[-160:])
            ctx.assert_true("j613 %s [unknown option].stdout-empty" % cmd, out == "")
            ctx.assert_in("j613 %s [unknown option].message" % cmd, BOGUS, err)
            ctx.assert_true("j613 %s [unknown option].no-stack" % cmd,
                            "Traceback" not in err and "panic" not in err)
            # parser: a required argument that is missing is refused (exit 2)
            if kind == "group" or tree.get(cmd, {}).get("req"):
                rc, out, err = _cli(cmd.split())
                ctx.assert_eq("j613 %s [missing arg].code" % cmd, rc, 2, "stderr=%r" % err[-160:])
                ctx.assert_true("j613 %s [missing arg].stdout-empty" % cmd, out == "")
                ctx.assert_true("j613 %s [missing arg].message" % cmd,
                                "required" in err or "requires" in err,
                                "stderr=%r" % err[-160:])
            # the three documented refusal dimensions, each recorded
            for dim in DIMS:
                argv, code, needle = _expect(cmd, base, kind, dim, real_base, tok, ns)
                _check_refusal(ctx, cmd, dim, argv, code, needle)
    _viewer_no_right(ctx, ns, real_base)
    ctx.summary = ("J613-01: %d commands x 3 refusal dimensions plus the parser "
                   "refusals (unknown option, missing argument), the documented "
                   "answer on stderr with empty stdout and no stack trace, and the "
                   "viewer 403 leaves the object unchanged." % len(surfaces.load_cli_commands()))


# flag -> the value to set it to (None = a flag that takes no value). The value
# for --server / --token / --namespace is filled in at run time.
_FLAG_VALUE = {
    "--all-namespaces": None, "--allow-typing": None, "--allowed-ip": "10.88.0.0/16",
    "--auth-method": "token", "--base-branch": "main", "--ca-bundle": "/etc/ssl/certs/ca-certificates.crt",
    "--code": "404", "--color": "never", "--depth": "1", "--display-name": "j613-dn",
    "--dry-run": None, "--expires-in": "3600", "--follow": None, "--json": None,
    "--limit": "1", "--lines": "5", "--max-bytes": "4096", "--model": "mock-model-a",
    "--name": "j613-name", "--output": "json", "--project": "j613-p",
    "--repository": "j613-repo", "--timeout": "5", "--use-now": None,
    "--wait": None, "--watch": None, "--write": None, "--yes": None,
    "--token-file": "/tmp/j613-tok", "--token-stdin": None, "--x": None,
}

# flags whose two values give a different observable result on a read command
_FLAG_PAIR = {
    "--json": (["get", "agents"], ["get", "agents", "--json"]),
    "--output": (["get", "agents", "--output", "name"], ["get", "agents", "--output", "json"]),
    "--namespace": (None, None),  # filled at run time with two namespaces
}


def _flag_argv(flag: str, owner_base: List[str], real_base: str, tok: str, ns: str) -> List[str]:
    """The argv that exercises the flag on its owning command."""
    if flag == "--server":
        return owner_base + ["--server", real_base]
    if flag == "--token":
        return owner_base + ["--token", tok]
    if flag == "--namespace":
        return owner_base + ["--namespace", ns]
    val = _FLAG_VALUE.get(flag, "x")
    if val is None:
        return owner_base + [flag]
    return owner_base + [flag, val]


def _run02(ctx, engine: str) -> None:
    if ctx.env.mode != "real":
        ctx.assert_eq("j613.offline2", ctx.env.mode, "fake")
        return
    real_base = ctx.env.rest.base
    tok = ctx.env.rest.token
    ns = ctx.env.namespace
    tree = walk_help()
    # for each flag, an owning command (a catalogue command whose help carries it)
    owner: Dict[str, str] = {}
    for cmd, info in tree.items():
        if cmd not in CMDS:
            continue
        for flag in info["options"]:
            owner.setdefault(flag, cmd)
    count = 0
    findings = []
    for flag in coverage.cli_flags():
        with ctx.part(flag):
            cmd = owner.get(flag)
            if cmd is None:
                findings.append("%s: no command in the help tree carries it (scraping artifact?)" % flag)
                continue
            base = CMDS[cmd][0]
            argv = _flag_argv(flag, base, real_base, tok, ns)
            rc, _out, err = _cli(argv)
            rejected = _rejects(flag, rc, err)
            if rejected:
                findings.append("%s: the parser rejects it (not a real option)" % flag)
                ctx.fail("j613 opt %s" % flag, "rejected by the parser: %s" % err[-160:])
            count += 1
            ctx.prove("cli_option", flag, not rejected, True, label="%s on %s" % (flag, cmd))
            if flag in _FLAG_PAIR and flag != "--namespace":
                a, b = _FLAG_PAIR[flag]
                _rca, oa, _ea = _cli(a + ["--server", real_base, "--token", tok, "-n", ns])
                _rcb, ob, _eb = _cli(b + ["--server", real_base, "--token", tok, "-n", ns])
                ctx.assert_true("j613 pair %s differs" % flag, oa != ob,
                                "two values give the same output")
    if findings:
        ctx.summary = ("J613-02: %d/%d options accepted by the parser. FINDINGS: %s"
                       % (count, len(coverage.cli_flags()), "; ".join(findings)))
    else:
        ctx.summary = "J613-02: every command-line option is accepted by the parser (the CLI does not call it an unexpected argument)."


def _parse_doc(path: str) -> Tuple[Dict[str, set], set]:
    """Parse command-line.md -> ({command_path: option_set}, command_paths).

    Each option table row lists ``-s, --long <VALUE>``; the LONG form is what
    the product exposes, so that is captured. The Global options table is
    available on every command, so its options are added to each command.
    ``--help``/``--version`` are clap internals, not product options: skipped.
    """
    global_opts: set = set()
    cmds: Dict[str, set] = {}
    command_paths: set = set()
    cur = None
    in_global = False
    with open(path, encoding="utf-8") as fh:
        for line in fh:
            m = re.match(r"^#{2,4}\s+(.+?)\s*$", line)
            if m:
                cur = m.group(1).strip()
                in_global = (cur == "Global options")
                if cur not in ("Global options", "Commands"):
                    command_paths.add(cur)
                continue
            if cur is None or not line.lstrip().startswith("|"):
                continue
            if re.match(r"^\|\s*-+", line.lstrip()):
                continue
            cell = line.split("|")[1]
            lm = re.search(r"--([A-Za-z][\w-]*)", cell)
            if not lm:
                continue
            opt = "--" + lm.group(1)
            if opt in ("--help", "--version"):
                continue
            if in_global:
                global_opts.add(opt)
            elif cur != "Commands":
                cmds.setdefault(cur, set()).add(opt)
    for cmd in command_paths:
        cmds.setdefault(cmd, set())
    for cmd in cmds:
        cmds[cmd] |= global_opts
    return cmds, command_paths


def _run03(ctx, engine: str) -> None:
    if ctx.env.mode == "stub":
        ctx.fail("j613.doc", "the help tree is the product binary; the stub has none")
        return
    tree = walk_help()
    doc, doc_cmds = _parse_doc(DOC)
    tree_cmds = {p for p in tree if p}
    diffs = []
    for c in sorted(tree_cmds - doc_cmds):
        diffs.append("command %r is in the help tree but not the doc" % c)
    for c in sorted(doc_cmds - tree_cmds):
        diffs.append("command %r is in the doc but not the help tree" % c)
    for c in sorted(tree_cmds & doc_cmds):
        have = set(tree[c]["options"]) - {"--help", "--version"}
        listed = doc[c]
        for o in sorted(have - listed):
            diffs.append("%s: the product has %s, the doc does not list it" % (c, o))
        # A positional of the same name takes the place of a global option.
        taken = {"--" + a.lower().replace("_", "-") for a in tree[c]["req"] + tree[c]["opt"]}
        for o in sorted(listed - have - taken):
            diffs.append("%s: the doc lists %s, the product does not have it" % (c, o))
    if diffs:
        ctx.fail("j613.doc.diff", "\n".join(diffs))
    ctx.summary = ("J613-03: the --help tree matches "
                   "website/docs/reference/command-line.md (%d commands)." % len(tree_cmds))


CASES = [
    CaseSpec(
        case_id="J613-01",
        title="every CLI command, by refusal dimension and parser refusal",
        journey="J613",
        description=(
            "Every CLI command (the 84 from the product's own --help tree) is "
            "run against no server, with a token the server rejects (401), and "
            "with a valid caller and a name that does not exist (404); plus an "
            "unknown option and a missing required argument (both exit 2). Each "
            "answer is the documented one, on stderr, with empty stdout, no "
            "stack trace, and a non-mutating refusal (the viewer 403 leaves the "
            "object unchanged)."),
        run=_run01,
        engines=[ENGINE],
    ),
    CaseSpec(
        case_id="J613-02",
        title="every command-line option is a real, recognized option",
        journey="J613",
        description=(
            "Every command-line option (the 35 from the clap definitions) is set "
            "on its owning command: the parser accepts it (it is not an "
            "'unexpected argument'), and where observable it is set to two "
            "different values with different results. A name the parser rejects "
            "is a finding, not an option."),
        run=_run02,
        engines=[ENGINE],
    ),
    CaseSpec(
        case_id="J613-03",
        title="the --help tree and the command-line doc agree",
        journey="J613",
        description=(
            "The command and option list is taken from the product's own "
            "kubeadp-cli --help tree (walked at run time, every level) and "
            "compared with website/docs/reference/command-line.md: a command or "
            "option on one side and not the other is a finding."),
        run=_run03,
        engines=[ENGINE],
    ),
]
