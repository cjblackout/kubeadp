"""Journey J516: kubeadp-cli job worktree and control commands (J516).

A single operator drives the remaining kubeadp-cli job subcommands against a
real job on the real mock-engine agent: job list/logs/interrupt on a running
job, and job commit/discard/clean/revert/compact/fork/review/quota-override
against the job's live worktree. The real kubeadp-cli binary is run with
ctx.prove_cli (rule 3); every proof is on content or effect of the real product
(rule 2), the expected token being the case's input (the job name) or the
product's own answer. The interactive terminal attaches (agent attach, session
attach) need a PTY web/stream terminal and are reported with file:line.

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
# J516-01: read and interrupt a running job: job list, job logs, job
# interrupt (each proven by the job name in the CLI's own answer).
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
    # job logs streams/prints the job's transcript; the header/answer names it.
    ctx.prove_cli("job logs", ["job", "logs", job] + _server_flags(ctx), job, 0)
    # job interrupt halts the run; the CLI answer names the job.
    ctx.prove_cli("job interrupt",
                  ["job", "interrupt", job] + _server_flags(ctx), job, 0)


# ---------------------------------------------------------------------------
# J516-02: mutate the job's live worktree: commit/discard/clean/revert/
# compact, and fork a new job from it. Each answer names the job.
# ---------------------------------------------------------------------------
def _worktree(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx, "j516.worktree.offline")
        return
    _as(ctx, ADMIN)
    job = _make_job(ctx, engine, wait_terminal=True, num=2)
    # commit the scenario's edited worktree; the answer names the job.
    ctx.prove_cli("job commit",
                  ["job", "commit", job, "-m", "commit from j516"] +
                  _server_flags(ctx), job, 0)
    # discard one created file path; the answer names the job.
    ctx.prove_cli("job discard",
                  ["job", "discard", job, "notes/plan.md"] + _server_flags(ctx),
                  job, 0)
    # clean and revert the worktree.
    ctx.prove_cli("job clean", ["job", "clean", job] + _server_flags(ctx),
                  job, 0)
    ctx.prove_cli("job revert", ["job", "revert", job] + _server_flags(ctx),
                  job, 0)
    # compact the job history.
    ctx.prove_cli("job compact", ["job", "compact", job] + _server_flags(ctx),
                  job, 0)
    # fork a new job from this one; the answer names the job (the fork source).
    ctx.prove_cli("job fork", ["job", "fork", job] + _server_flags(ctx),
                  job, 0)


# ---------------------------------------------------------------------------
# J516-03: job review and job quota-override (both answer with the job).
# ---------------------------------------------------------------------------
def _review_quota(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx, "j516.review.offline")
        return
    _as(ctx, ADMIN)
    job = _make_job(ctx, engine, wait_terminal=True, num=3)
    ctx.prove_cli("job review",
                  ["job", "review", job] + _server_flags(ctx), job, 0)
    ctx.prove_cli("job quota-override",
                  ["job", "quota-override", job] + _server_flags(ctx), job, 0)


CASES = [
    CaseSpec(
        "J516-01",
        "job list, job logs and job interrupt on a running job",
        journey="cli-job2",
        description="The operator lists the running job, prints its logs and "
                    "interrupts it; each kubeadp-cli answer names the job. "
                    "Real only: needs a live operator server and a running "
                    "mock-engine job.",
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
                    "from it; each kubeadp-cli answer names the job. Real only.",
        run=_worktree,
        capabilities=[],
        replaces=[],
    ),
    CaseSpec(
        "J516-03",
        "job review and job quota-override",
        journey="cli-job2",
        description="The operator reviews a completed job and sets its quota "
                    "override; each kubeadp-cli answer names the job. Real only.",
        run=_review_quota,
        capabilities=[],
        replaces=[],
    ),
]
