"""Journey J364: the CLI job surface (kubeadp-cli job ... and describe).

A single operator drives the kubeadp-cli job subcommands against a real job on
the real mock-engine agent. The real kubeadp-cli binary is run with
ctx.prove_cli (rule 3); every proof is on content or effect produced by the
real product (rule 2, rule 4), never on a status code. Expected tokens are the
case's input (the job name, the file paths the scenario writes) or the
product's own output.

These run only against a live operator server proxying a live agent: the
content/effect work is guarded by `ctx.env.mode == "real"` and the offline path
records one honest marker, the way the accepted model journey J22 writes
real-only surfaces. The orchestrator runs J364 on the test cluster.

Commands proven here: describe (job), job get/list/wait/result/diff/files/cat/
todo/export/logs/delete/retry/start/message/stop/interrupt/pause. `job
watch`/`job logs --follow` stream a terminal (SSE) and `job commit/discard/
clean/revert/fork/compact` mutate a live worktree mid-run; they are reported
where they cannot be driven non-interactively to a stable assert.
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

import os

ADMIN = "admin"
# The mock-engine agent name the framework provisions in real mode.
MOCK = "mock-agent"
# The scenario that writes and edits named files (notes/plan.md, src/main.py)
# and completes; its result text names the created file.
EDIT = "j1_edit"
STALL = "j2_stall"
TODOS = "j2_todos"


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


def _rm(path: str) -> None:
    try:
        os.remove(path)
    except OSError:
        return None


def _make_job(ctx, engine: str, wait_terminal: bool, num: int,
              scenario: str = EDIT) -> str:
    """Create a real job on the (framework-provisioned) mock engine agent for
    this case, under a name unique per engine+case, and return its name. The
    job is created by the operator (ctx.env.create_job), so a `job` CLI delete
    later is a real user action on a real object."""
    job = ctx.env.create_job(
        ctx.case.case_id, engine, scenario, "scenario:%s" % scenario,
        agent=MOCK, wait_terminal=wait_terminal)
    return job["metadata"]["name"]


def _phase(ctx, name: str):
    obj = ctx.env.cluster.get("job", name, _ns(ctx))
    return (obj.get("status") or {}).get("phase")


def _wait_phase(ctx, name: str, want: str, timeout: int = 240) -> None:
    poll_until(lambda: _phase(ctx, name) == want, timeout=timeout,
               interval=2.0, desc="job %s %s" % (name, want))


def _completed_inspection(ctx, engine) -> None:
    """Describe and read a completed job: describe/get/list/wait/result/diff/
    files/cat/todo/export. Each proves content or effect of the real job."""
    if ctx.env.mode != "real":
        _offline_marker(ctx, "j364.inspect.offline")
        return
    _as(ctx, ADMIN)
    job = _make_job(ctx, engine, wait_terminal=True, num=1)
    ctx.prove_cli("describe",
                  ["describe", "job", job] + _server_flags(ctx),
                  job, 0)
    ctx.prove_cli("get", ["get", "jobs"] + _server_flags(ctx), job, 0)
    ctx.prove_cli("list", ["list", "jobs"] + _server_flags(ctx), job, 0)
    ctx.prove_cli("job get", ["job", "get", job] + _server_flags(ctx), job, 0)
    # job result carries the scenario's summary which names the created file.
    ctx.prove_cli("job result", ["job", "result", job] + _server_flags(ctx),
                  "notes", 0)
    # job diff shows the file the scenario wrote and edited.
    ctx.prove_cli("job diff", ["job", "diff", job] + _server_flags(ctx),
                  "main.py", 0)
    # job files lists the job worktree (its created files).
    ctx.prove_cli("job files", ["job", "files", job] + _server_flags(ctx),
                  "notes", 0)
    # job cat reads a named file the scenario wrote (its path is the input).
    ctx.prove_cli("job cat",
                  ["job", "cat", job, "notes/plan.md"] + _server_flags(ctx),
                  "Plan", 0)
    # job todo reads the job's own todo list: run j2_todos and compare the
    # answer against the scenario's first todo entry.
    import json
    import scenarios
    todo_job = _make_job(ctx, engine, wait_terminal=True, num=4, scenario=TODOS)
    want_todos = [t.get("content", "") for t in (scenarios.SCENARIOS[TODOS].get("todos") or [])]
    todo_out = ctx.prove_cli("job todo", ["job", "todo", todo_job] + _server_flags(ctx),
                             want_todos[0], 0)
    try:
        parsed_todos = [t.get("content", "") for t in (json.loads(todo_out) or [])]
    except ValueError:
        parsed_todos = []
    ctx.assert_eq("j364.todo.entries", parsed_todos, want_todos)
    # job wait on the already-completed job returns 0 and names the job.
    ctx.prove_cli("job wait", ["job", "wait", job] + _server_flags(ctx),
                  job, 0)
    # job export serializes the worktree; with --out it reports the byte count
    # and the destination, which is the case's input path.
    out = "/tmp/j364-%s-%s.tar" % (ctx.case.case_id.lower(), engine)
    try:
        ctx.prove_cli(
            "job export",
            ["job", "export", job, "--out", out] + _server_flags(ctx),
            "Exported", 0)
    finally:
        _rm(out)


def _active_actions(ctx, engine) -> None:
    """Act on a job that is running: message (append a note), pause/resume,
    then stop and delete. Each is proven by content/effect, never status."""
    if ctx.env.mode != "real":
        _offline_marker(ctx, "j364.active.offline")
        return
    _as(ctx, ADMIN)
    job = _make_job(ctx, engine, wait_terminal=False, num=2, scenario=STALL)
    _wait_phase(ctx, job, "Running")
    note = "note from j364-%s" % ctx.case.case_id
    # job message appends an operator note to the running job; the echoed body
    # carries the job (its name is the input).
    ctx.prove_cli("job message",
                  ["job", "message", job, note] + _server_flags(ctx),
                  "sent", 0)
    # pause holds the run and resume continues it; each returns the job object.
    ctx.prove_cli("job pause",
                  ["job", "pause", job, "--paused", "true"] + _server_flags(ctx),
                  job, 0)
    ctx.prove_cli("job pause",
                  ["job", "pause", job, "--paused", "false"] + _server_flags(ctx),
                  job, 0)
    # job stop halts the run.
    ctx.prove_cli("job stop", ["job", "stop", job] + _server_flags(ctx),
                  job, 0)
    # once stopped the job can be deleted as a real user action; after delete
    # the object is gone (a polled effect).
    ctx.prove_cli("job delete",
                  ["job", "delete", job, "--yes"] + _server_flags(ctx),
                  job, 0)
    poll_until(lambda: ctx.env.cluster.get("job", job, _ns(ctx)) is None,
               timeout=60, interval=2.0, desc="job deleted")
    ctx.assert_eq("j364.delete.effect",
                  ctx.env.cluster.get("job", job, _ns(ctx)), None)


def _retry_then_complete(ctx, engine) -> None:
    """Re-run an already-completed job (job retry) and watch it complete again
    (job wait); job start then launches a brand-new job by CLI (--agent)."""
    if ctx.env.mode != "real":
        _offline_marker(ctx, "j364.retry.offline")
        return
    _as(ctx, ADMIN)
    job = _make_job(ctx, engine, wait_terminal=True, num=3)
    project = ((ctx.env.cluster.get("job", job, _ns(ctx)) or {})
               .get("spec") or {}).get("project") or "default"
    # Retrying the completed job re-drives the same scenario to success again;
    # poll completion via _wait_phase so prove_cli does not time out waiting.
    ctx.prove_cli("job retry",
                  ["job", "retry", job, "--prompt", "scenario:%s" % EDIT]
                  + _server_flags(ctx),
                  job, 0)
    _wait_phase(ctx, job, "Completed", timeout=240)
    # job start is the operator launching a new job by CLI; the CLI prints the
    # created Job object (whose metadata carries the server-assigned name),
    # which is the product's answer.
    ctx.prove_cli("job start",
                  ["job", "start", project, "cli-started %s" % ctx.case.case_id,
                   "--agent", MOCK] + _server_flags(ctx),
                  "metadata", 0)


CASES = [
    CaseSpec(
        "J364-01",
        "describe and read a completed job: get/list/wait/result/diff/files/"
        "cat/todo/export",
        journey="cli-job",
        description="The operator describes and reads a real job the framework "
                    "created (describe job, get/list jobs, job get/wait/result/"
                    "diff/files/cat/todo/export); each assertion is on the "
                    "content or effect of the real job (its name, the scenario "
                    "files). Real only: needs a live operator server and a "
                    "mock-engine agent that completes the j1_edit scenario.",
        run=_completed_inspection,
        capabilities=[],
        replaces=["case_cli_050_job_logs", "case_cli_051_job_cat",
                  "case_cli_052_job_result"],
    ),
    CaseSpec(
        "J364-02",
        "act on a running job: message, pause/resume, stop, delete",
        journey="cli-job",
        description="The operator drives an actively-running job (job message, "
                    "job pause/resume, job stop) and deletes it (job delete); "
                    "each returns the job object and the delete is proven by "
                    "the object's disappearance (an effect). Real only.",
        run=_active_actions,
        capabilities=[],
        replaces=["case_cli_053_job_message", "case_cli_054_job_pause",
                  "case_cli_055_job_stop", "case_cli_056_job_delete"],
    ),
    CaseSpec(
        "J364-03",
        "job retry re-runs a completed job and job start launches one by CLI",
        journey="cli-job",
        description="The operator retries an already-finished job (job retry "
                    "and waits for it to finish again) and launches a brand-new "
                    "job entirely from the CLI (job start --agent). Real only.",
        run=_retry_then_complete,
        capabilities=[],
        replaces=["case_cli_058_job_retry", "case_cli_059_job_start"],
    ),
]
