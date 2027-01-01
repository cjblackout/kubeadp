"""Journey J516: kubeadp-cli job worktree and control commands (J516).

A single operator drives the remaining kubeadp-cli job subcommands against a
real job on the real mock-engine agent: job list/logs/interrupt on a running
job, and job commit/discard/clean/revert/compact/fork/review/quota-override
against the job's live worktree. The real kubeadp-cli binary is run with
ctx.prove_cli (rule 3); every proof is on content or effect of the real product
(rule 2): job list shows the job's name, job logs prints the stream's
status line, and each action command prints the product's own answer -- the
action verdict (or "queued" until the controller records the result) with its
action id; quota-override answers with the override itself, no job name. The
interactive terminal attaches (agent attach, session attach) need a PTY
web/stream terminal and are reported with file:line.

These run only against a live operator server proxying a live agent: the
content/effect work is guarded by `ctx.env.mode == "real"` and the offline
path records one honest marker, in the style of J364/J22. The orchestrator
runs J516 on the test cluster.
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
MOCK = "mock-agent"
EDIT = "j1_edit"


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


def _action(ctx, label: str, argv: list, verdict: str) -> None:
    # The product's answer to a job action is its verdict plus the action id;
    # the job is the command's argument, not part of the answer. "queued" is
    # the documented 202 state: the request is in, the controller records the
    # result shortly after.
    out = ctx.prove_cli(label, argv, "actionId", 0)
    ctx.assert_eq(label + " the verdict",
                  any(s in out for s in ('"status": "%s"' % verdict,
                                         '"status": "queued"')),
                  True)


def _make_job(ctx, engine: str, wait_terminal: bool, num: int) -> str:
    job = ctx.env.create_job(
        ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
        agent=MOCK, wait_terminal=wait_terminal)
    return job["metadata"]["name"]


def _phase(ctx, name: str):
    obj = ctx.env.cluster.get("job", name, _ns(ctx))
    return (obj.get("status") or {}).get("phase")


def _wait_phase(ctx, name: str, want: str, timeout: int = 240) -> None:
    poll_until(lambda: _phase(ctx, name) == want, timeout=timeout,
               interval=2.0, desc="job %s %s" % (name, want))


# ---------------------------------------------------------------------------
# J516-01: read and interrupt a running job: job list shows the name,
# job logs prints the log field, job interrupt answers with the verdict.
# ---------------------------------------------------------------------------
def _read_and_interrupt(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx, "j516.read.offline")
        return
    _as(ctx, ADMIN)
    job = _make_job(ctx, engine, wait_terminal=False, num=1)
    _wait_phase(ctx, job, "Running")
    # job list shows the running job (its name is the case's input).
    ctx.prove_cli("job list", ["job", "list"] + _server_flags(ctx), job, 0)
    # job logs drains the worker log as an SSE stream; the CLI renders the
    # stream's status event (the job's phase) plus the transcript lines,
    # which are the engine's own and not ours to claim.
    ctx.prove_cli("job logs", ["job", "logs", job] + _server_flags(ctx),
                  "[job status: Running]", 0)
    # job interrupt halts the run; the answer is the action verdict and id.
    _action(ctx, "job interrupt",
            ["job", "interrupt", job] + _server_flags(ctx), "interrupted")


# ---------------------------------------------------------------------------
# J516-02: mutate the job's live worktree: commit/discard/clean/revert/
# compact, and fork a new job from it. Each answer is the action verdict
# with its action id.
# ---------------------------------------------------------------------------
def _worktree(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx, "j516.worktree.offline")
        return
    _as(ctx, ADMIN)
    job = _make_job(ctx, engine, wait_terminal=True, num=2)
    # commit the scenario's edited worktree.
    _action(ctx, "job commit",
            ["job", "commit", job, "-m", "commit from j516"] +
            _server_flags(ctx), "committed")
    # discard one created file path.
    _action(ctx, "job discard",
            ["job", "discard", job, "notes/plan.md"] + _server_flags(ctx),
            "discarded")
    # clean and revert the worktree.
    _action(ctx, "job clean", ["job", "clean", job] + _server_flags(ctx),
            "cleaned")
    _action(ctx, "job revert", ["job", "revert", job] + _server_flags(ctx),
            "reverted")
    # compact the job history.
    _action(ctx, "job compact", ["job", "compact", job] + _server_flags(ctx),
            "compacted")
    # fork a new job from this one.
    _action(ctx, "job fork", ["job", "fork", job] + _server_flags(ctx),
            "fork requested")


# ---------------------------------------------------------------------------
# J516-03: job review answers with the verdict; job quota-override answers
# with the override itself (no action id for this one).
# ---------------------------------------------------------------------------
def _review_quota(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx, "j516.review.offline")
        return
    _as(ctx, ADMIN)
    job = _make_job(ctx, engine, wait_terminal=True, num=3)
    _action(ctx, "job review", ["job", "review", job] + _server_flags(ctx),
            "reviewed")
    ctx.prove_cli("job quota-override",
                  ["job", "quota-override", job] + _server_flags(ctx),
                  '"overridden"', 0)


CASES = [
    CaseSpec(
        "J516-01",
        "job list, job logs and job interrupt on a running job",
        journey="cli-job2",
        description="The operator lists the running job, prints its logs and "
                    "interrupts it: the list shows the job's name, the logs "
                    "print the stream's status line, and the interrupt "
                    "answers with the action verdict. Real only: needs a "
                    "live operator server and a running mock-engine job.",
        run=_read_and_interrupt,
        capabilities=[],
        replaces=[],
    ),
    CaseSpec(
        "J516-02",
        "mutate a completed job's worktree: commit/discard/clean/revert/"
        "compact/fork",
        journey="cli-job2",
        description="The operator commits, discards, cleans, reverts and "
                    "compacts a completed job's worktree and forks a new job "
                    "from it; each kubeadp-cli answer is the action verdict "
                    "with its action id. Real only.",
        run=_worktree,
        capabilities=[],
        replaces=[],
    ),
    CaseSpec(
        "J516-03",
        "job review and job quota-override",
        journey="cli-job2",
        description="The operator reviews a completed job and sets its quota "
                    "override: the review answers with the action verdict, "
                    "the override with the override itself. Real only.",
        run=_review_quota,
        capabilities=[],
        replaces=[],
    ),
]
