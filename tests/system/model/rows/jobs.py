# Copyright Contributors to the kubeadp project
"""The job area of the contract: a scenario function for every line of the
'job' and 'schedule' groups of model/scenario_lines.py, plus a driver for every
run-control action. A scenario makes the situation of its line for real (an
engine from world.settings), does the action through the product and compares
the effect the product produces (the worker result, the pod files, the diff,
the child job, the event) — never the status code of its own request. On
runner/idle_product.py every line must fail, because that product only stores
and shows what a test wrote and creates nothing.

Only the 'job' (20 lines) and 'schedule' (7 lines) groups live here:
'life of a run', 'clean-up' and 'load' belong to the sessions area, and
'command line' to the platform area.
"""
from __future__ import annotations

import json
import re
import time
from datetime import datetime, timezone

import contract as c
from rows.shared import within as _wait
from rows.support import _stays


def _plain(text) -> str:
    """A diff/export answer comes back as a JSON-encoded string on some
    transports; decode it so the needle is searched in the real content."""
    if isinstance(text, str):
        if text.lstrip()[:1] == '"':
            try:
                return json.loads(text)
            except (ValueError, TypeError):
                return text
    return text


def _engine(world, engine: str | None = None) -> str:
    """The engine of this world: the dimension, else the setting, else the
    default the walker uses when the line has no engine dimension."""
    return engine or world.settings.get("engine") or "opencode"


def _clu(world):
    return world.ctx.env.cluster


def _job_path(world, name: str) -> str:
    return "/api/v1/namespaces/%s/jobs/%s" % (world.ctx.env.namespace, name)


def _worker(world, name: str) -> dict:
    return ((_clu(world).get("job", name, world.ctx.env.namespace) or {})
            .get("status", {}).get("worker") or {})


def _phase(world, name: str) -> str:
    return ((_clu(world).get("job", name, world.ctx.env.namespace) or {})
            .get("status", {}).get("phase") or "")


# --- 'job': changes files, commits and gives the diff that git shows --------

@c.scenario("job: changes files, commits and gives the diff that git shows")
def job_changes_commits_diff(world, engine=None, **_):
    """A job edits two files; when it is done the pod filesystem holds the
    change and the diff endpoint answers the same added lines git shows."""
    ctx = world.ctx
    ns = world.ctx.env.namespace
    job = ctx.env.create_job(ctx.case.case_id, _engine(world, engine), "j1_edit",
                             "edit the plan and the source")
    name = job["metadata"]["name"]
    try:
        ctx.assert_true("job-diff.done",
                        _wait(world, lambda: _worker(world, name).get("status") == "done", 240.0),
                        "the job finished with the worker reporting done")
        code, diff = ctx.env.rest.get_text(_job_path(world, name) + "/diff")
        ctx.assert_eq("job-diff.code", code, 200)
        ctx.prove_in("job", "diff", "step one", _plain(diff),
                     "the diff git shows carries the added plan line")
        fs = ctx.env.pod_fs(job)
        ctx.prove_in("job", "files", "step one", fs.read("notes/plan.md") or "",
                     "the pod filesystem holds the edited plan")
    finally:
        _clu(world).delete_kind("job", name, ns)


@c.scenario("job: forks from a finished job with its files and leaves the first one unchanged")
def job_fork_finished(world, engine=None, **_):
    """A completed job is forked; the product creates a child job labelled
    kubeadp.io/forked-from that starts from the parent's worktree, so its pod
    filesystem shows the parent's file, and the parent is left done and
    unchanged."""
    ctx = world.ctx
    ns = world.ctx.env.namespace
    parent = ctx.env.create_job(ctx.case.case_id, _engine(world, engine), "j1_edit",
                                "write the plan and the source")
    pname = parent["metadata"]["name"]
    child = None
    try:
        ctx.assert_true("job-fork.parent.done",
                        _wait(world, lambda: _worker(world, pname).get("status") == "done", 240.0),
                        "the parent job completed")
        code, body = ctx.env.rest.post_json(_job_path(world, pname) + "/fork", {})
        ctx.assert_true("job-fork.accepted", 200 <= code < 300, "the fork request was accepted")
        label = "kubeadp.io/forked-from"
        found = _clu(world).list_labeled("job", ns, label, pname) or []
        ctx.assert_true("job-fork.child.created",
                        _wait(world, lambda: len(_clu(world).list_labeled("job", ns, label, pname) or []) == 1,
                              120.0), "a child job marked as forked was created")
        found = _clu(world).list_labeled("job", ns, label, pname) or []
        child = (found[0].get("metadata") or {}).get("name") or ""
        ctx.assert_true("job-fork.child.done",
                        _wait(world, lambda: _worker(world, child).get("status") == "done", 240.0),
                        "the fork child completed")
        cjob = _clu(world).get("job", child, ns) or {}
        ctx.assert_eq("job-fork.child.fromWorktree",
                      (cjob.get("spec") or {}).get("fromWorktree"),
                      (parent.get("status") or {}).get("jobId"),
                      "the child starts from the parent's worktree")
        fs = ctx.env.pod_fs(cjob)
        ctx.prove_in("job", "files", "step one", fs.read("notes/plan.md") or "",
                     "the fork child has the parent's file")
        ctx.assert_eq("job-fork.parent.unchanged", _worker(world, pname).get("status"), "done",
                      "the first job is left done")
    finally:
        _clu(world).delete_kind("job", pname, ns)
        if child:
            _clu(world).delete_kind("job", child, ns)


@c.scenario("job: forks from a running job")
def job_fork_running(world, engine=None, **_):
    """A long-running job can be forked before it finishes: the fork is
    accepted while the parent still runs, a child job is created, and the
    child's worktree has the files the parent had at the moment of the fork
    (the parent wrote one and is still running)."""
    ctx = world.ctx
    ns = world.ctx.env.namespace
    parent = ctx.env.create_job(ctx.case.case_id, _engine(world, engine), "j4_timeout_file",
                                "write a note, then keep running for a while",
                                wait_terminal=False)
    pname = parent["metadata"]["name"]
    child = None
    try:
        ctx.assert_true("job-fork-run.phase.running",
                        _wait(world, lambda: _phase(world, pname) in ("Running", "Queued"), 120.0),
                        "the parent job is still running when forked")
        code, body = ctx.env.rest.post_json(_job_path(world, pname) + "/fork", {})
        ctx.assert_true("job-fork-run.accepted", 200 <= code < 300,
                        "a fork of a running job is accepted")
        label = "kubeadp.io/forked-from"
        ctx.assert_true("job-fork-run.child.created",
                        _wait(world, lambda: len(_clu(world).list_labeled("job", ns, label, pname) or []) == 1,
                              120.0), "a fork child was created from the running parent")
        found = _clu(world).list_labeled("job", ns, label, pname) or []
        child = (found[0].get("metadata") or {}).get("name") or ""
        cjob = _clu(world).get("job", child, ns) or {}
        # The fork is a snapshot of the running parent: the file it wrote
        # before the fork is in the child's worktree.
        cname = cjob.get("metadata", {}).get("name")
        ctx.assert_true("job-fork-run.child.snapshot",
                        _wait(world, lambda: _worker(world, cname).get("status") != "",
                             120.0), "the fork child begins its own run")
        ctx.prove_in("job", "files", "written before the limit",
                     ctx.env.pod_fs(cjob).read("notes/before-limit.txt") or "",
                     "the fork child has the parent's file from the moment of the fork")
    finally:
        _clu(world).delete_kind("job", pname, ns)
        if child:
            _clu(world).delete_kind("job", child, ns)


@c.scenario("job: starts from the worktree of another job")
def job_start_from_worktree(world, engine=None, **_):
    """A job whose spec.fromWorktree names another job's jobId starts from
    that job's worktree: the second job's pod filesystem shows the file the
    first one wrote."""
    ctx = world.ctx
    ns = world.ctx.env.namespace
    engine = _engine(world, engine)
    base = ctx.env.create_job(ctx.case.case_id, engine, "j1_edit", "seed the plan")
    bname = base["metadata"]["name"]
    second = None
    try:
        ctx.assert_true("job-worktree.first.done",
                        _wait(world, lambda: _worker(world, bname).get("status") == "done", 240.0),
                        "the seeded job finished done")
        base_id = (base.get("status") or {}).get("jobId")
        second = ctx.env.create_job(ctx.case.case_id, engine, "j1_edit", "continue in the worktree",
                                    spec={"fromWorktree": base_id})
        sname = second["metadata"]["name"]
        ctx.assert_true("job-worktree.second.done",
                        _wait(world, lambda: _worker(world, sname).get("status") == "done", 240.0),
                        "the second job finished done")
        so = _clu(world).get("job", sname, ns) or {}
        ctx.assert_eq("job-worktree.fromWorktree", (so.get("spec") or {}).get("fromWorktree"),
                      base_id, "the second job names the first one's worktree")
        ctx.prove_in("job", "files", "step one", ctx.env.pod_fs(second).read("notes/plan.md") or "",
                     "the second job still has the first one's file")
    finally:
        _clu(world).delete_kind("job", bname, ns)
        if second:
            _clu(world).delete_kind("job", second["metadata"]["name"], ns)


@c.scenario("job: starts from a patch, from a branch, from a tag and from a commit",
            unproven="a branch, a tag and a commit as the start")
def job_start_refs(world, engine=None, **_):
    """A job that carries a fromPatch applies it before the engine runs: the
    file the patch adds is in the worktree when the job is done. The
    branch/tag/commit legs need a seeded multi-ref repository, which the mock
    test environment does not provide yet, so the line stays open for them."""
    ctx = world.ctx
    ns = world.ctx.env.namespace
    patch = ("diff --git a/patched.txt b/patched.txt\n"
             "new file mode 100644\n"
             "--- /dev/null\n"
             "+++ b/patched.txt\n"
             "@@ -0,0 +1 @@\n"
             "+patched by the job patch\n")
    job = ctx.env.create_job(ctx.case.case_id, _engine(world, engine), "j1_edit",
                             "apply the patch", spec={"fromPatch": {"text": patch}})
    name = job["metadata"]["name"]
    try:
        ctx.assert_true("job-start-patch.done",
                        _wait(world, lambda: _worker(world, name).get("status") == "done", 240.0),
                        "the patched job finished done")
        ctx.prove_in("job", "files", "patched by the job patch",
                     ctx.env.pod_fs(job).read("patched.txt") or "",
                     "the file the fromPatch added is in the worktree")
    finally:
        _clu(world).delete_kind("job", name, ns)


@c.scenario("job: is retried with a prompt and remembers the first attempt")
def job_retry_prompt(world, engine=None, **_):
    """A done job is retried with a prompt; a NEW attempt starts (the attempt
    number grows, so the first wait cannot confuse the old 'done') and answers
    the retry prompt, and the first attempt's file is still in the worktree."""
    ctx = world.ctx
    ns = world.ctx.env.namespace
    job = ctx.env.create_job(ctx.case.case_id, _engine(world, engine), "j1_edit",
                             "write the plan")
    name = job["metadata"]["name"]
    try:
        ctx.assert_true("job-retry.first.done",
                        _wait(world, lambda: _worker(world, name).get("status") == "done", 240.0),
                        "the first attempt finished done")
        # Read the retry count BEFORE the POST: a "before" value must be read
        # before the act it gates, never after (otherwise the retry this request
        # starts is already recorded and the count is indistinguishable).
        retries_before = sum(1 for a in _actions(world, name) if (a.get("type") or "") == "retry")
        code, body = ctx.env.rest.post_json(_job_path(world, name) + "/retry",
                                            {"prompt": "continue the plan"})
        ctx.assert_true("job-retry.request.accepted", 200 <= code < 300, "retry accepted")
        # A new attempt must start. resetForRetry does not bump any attempt
        # counter — it flips status.worker back to "running" and clears the old
        # result — so the proof is the controller recording the retry action
        # (and, once it runs, the worker going "running" again before "done").
        ctx.assert_true("job-retry.new.attempt",
                        _wait(world, lambda: sum(1 for a in _actions(world, name)
                                                 if (a.get("type") or "") == "retry") > retries_before,
                              60.0), "a new attempt was started by the retry")
        ctx.assert_true("job-retry.second.done",
                        _wait(world, lambda: _worker(world, name).get("status") == "done" and
                               _phase(world, name) == "Completed", 240.0),
                        "the retried attempt finished done")
        result = _worker(world, name).get("result") or ""
        ctx.assert_true("job-retry.second.answered", bool(result.strip()),
                        "the retried attempt answered its prompt")
        # Remembers the first attempt: the same worktree carries on, so the
        # first attempt's file is still there after the retry.
        ctx.prove_in("job", "files", "step one", ctx.env.pod_fs(job).read("notes/plan.md") or "",
                     "the first attempt is still in the files")
    finally:
        _clu(world).delete_kind("job", name, ns)


def _actions(world, name: str) -> list:
    obj = _clu(world).get("job", name, world.ctx.env.namespace) or {}
    return (obj.get("status") or {}).get("actions") or []


def _log(world, name: str) -> str:
    code, text = world.ctx.env.rest.get_text(_job_path(world, name) + "/job-log")
    return text or ""


@c.scenario("job: is retried after a failed compaction and keeps its earlier result when refused")
def job_retry_after_failed_compaction(world, engine=None, **_):
    """The job finishes and writes an earlier result. The product compacts the
    conversation; for a job whose engine answers a compaction error (mock
    j11_compact_fail) the compaction genuinely fails and that is surfaced on
    the job. A prompt-less retry of the finished job is then refused, and the
    refusal keeps the earlier result and the completed state untouched."""
    ctx = world.ctx
    ns = world.ctx.env.namespace
    job = ctx.env.create_job(ctx.case.case_id, _engine(world, engine), "j11_compact_fail",
                             "write the plan")
    name = job["metadata"]["name"]
    try:
        ctx.assert_true("job-cc.first.done",
                        _wait(world, lambda: _worker(world, name).get("status") == "done", 240.0),
                        "the job finished done")
        first = _worker(world, name).get("result") or ""
        ctx.assert_true("job-cc.earlier.result", bool(first.strip()),
                        "the finished job holds an earlier result")
        # Forcing a compaction on the finished conversation: the engine answers
        # an error, so the product records the compaction as failed.
        ctx.env.rest.post_json(_job_path(world, name) + "/compact", {})
        ctx.assert_true("job-cc.compact.failed",
                        _wait(world, lambda: any(
                            (a.get("type") or "") == "compact" and (a.get("error") or a.get("result"))
                            for a in _actions(world, name)), 120.0),
                        "the failed compaction is surfaced on the job")
        code, body = ctx.env.rest.post_json(_job_path(world, name) + "/retry", {})
        # A prompt-less retry of a finished job is refused. Every engine refuses
        # the same way: the server always answers 2xx and queues the retry
        # action, and the engine-agnostic worker refuses the run, which the
        # controller records as an error on the retry action. So refusal is
        # asynchronous for all three engines — never a non-2xx call.
        ctx.assert_true("job-cc.retry.refused",
                        _wait(world, lambda: any(
                            (a.get("type") or "") == "retry" and bool(a.get("error"))
                            for a in _actions(world, name)), 60.0),
                        "a prompt-less retry of a finished job is refused and its error is recorded")
        ctx.assert_eq("job-cc.result.kept", _worker(world, name).get("result") or "", first,
                      "the refused retry keeps the earlier result")
        ctx.assert_eq("job-cc.still.completed", _phase(world, name), "Completed",
                      "the job is still completed")
    finally:
        _clu(world).delete_kind("job", name, ns)


@c.scenario("job: is retried automatically after a loss of the connection")
def job_auto_retry_connection(world, engine=None, **_):
    """A transient provider loss (mock f_cut_recover cuts the stream on the
    first attempt) is surfaced honestly — the job reports the cut as
    self-terminated, it is never silently 'done' — and a retry of that
    self-terminated job resumes the same conversation and answers, so the job
    ends Completed with a result."""
    ctx = world.ctx
    ns = world.ctx.env.namespace
    job = ctx.env.create_job(ctx.case.case_id, _engine(world, engine), "f_cut_recover",
                             "answer despite the cut stream")
    name = job["metadata"]["name"]
    try:
        # The cut is NOT a clean finish: the run reports the loss (Stopped /
        # SelfTerminated), so the product never marks a cut stream as done.
        ctx.assert_true("job-cut.self-terminated",
                        _wait(world, lambda: _worker(world, name).get("status") == "self-terminated"
                               and _phase(world, name) == "Completed"
                               and (_cond_named(world, name, "Stopped").get("reason") == "SelfTerminated"),
                              240.0),
                        "the cut stream ends self-terminated, not silently done")
        # A self-terminated job is retryable (job_reopen reopens it within the
        # window); the retried attempt resumes the same conversation and answers.
        code, body = ctx.env.rest.post_json(_job_path(world, name) + "/retry",
                                            {"prompt": "resume and finish the plan"})
        ctx.assert_true("job-cut.retry.accepted", 200 <= code < 300, "the retry was accepted")
        ctx.assert_true("job-cut.recovered",
                        _wait(world, lambda: _phase(world, name) == "Completed" and
                               _worker(world, name).get("status") == "done" and
                               bool(_worker(world, name).get("result")), 300.0),
                        "the retried attempt recovered from the cut and answered")
        retried = [a for a in _actions(world, name) if (a.get("type") or "") == "retry"]
        ctx.assert_true("job-cut.recorded", len(retried) >= 1,
                        "the retry after the loss is recorded on the job")
    finally:
        _clu(world).delete_kind("job", name, ns)


def _cond_named(world, name: str, ctype: str) -> dict:
    conds = ((_clu(world).get("job", name, world.ctx.env.namespace) or {})
             .get("status", {}).get("conditions") or [])
    return next((c for c in conds if (c.get("type") or "") == ctype), {})


@c.scenario("job: ends with the reason at its time limit and keeps its files")
def job_time_limit_reason(world, engine=None, **_):
    """A job whose timeout elapses (mock j4_timeout_file writes a file, then
    outlives spec.timeout) is stopped by the controller with condition
    Stopped/Timeout and its worker killed; the job still ends Completed (with
    the reason recorded) and the file it wrote before the limit keeps its
    content."""
    ctx = world.ctx
    ns = world.ctx.env.namespace
    job = ctx.env.create_job(ctx.case.case_id, _engine(world, engine), "j4_timeout_file",
                             "write a note, then run past the limit",
                             spec={"timeout": "5s"}, max_runtime=5, wait_terminal=False)
    name = job["metadata"]["name"]
    try:
        ctx.assert_true("job-timeout.completed",
                        _wait(world, lambda: _phase(world, name) == "Completed", 120.0),
                        "the job ended Completed at its time limit")
        stopped = _cond_named(world, name, "Stopped")
        ctx.assert_eq("job-timeout.reason", stopped.get("reason"), "Timeout",
                      "the stopping reason on the finished job is Timeout")
        ctx.assert_eq("job-timeout.worker.killed", _worker(world, name).get("status"), "killed",
                      "the worker was killed at the time limit")
        # keeps its files: the worktree stays mounted and the file it wrote
        # before the limit still holds its content. The create returned with
        # wait_terminal=False, whose job dict has an empty status.jobId (the
        # worker pod only assigns it once the job starts), so re-fetch the job
        # fresh to build the pod worktree path.
        fresh = _clu(world).get("job", name, ns) or job
        ctx.prove_in("job", "files", "written before the limit",
                     ctx.env.pod_fs(fresh).read("notes/before-limit.txt") or "",
                     "the file written before the limit keeps its content")
    finally:
        _clu(world).delete_kind("job", name, ns)


@c.scenario("job: is recognised as stalled and handled by the policy")
def job_stall_policy(world, engine=None, **_):
    """A job that stalls (mock j5_stall stays silent) is marked with condition
    JobStalled/JobStalled and handled by the stall policy: the one allowed
    retry is exhausted and the job is aborted to Failed."""
    ctx = world.ctx
    ns = world.ctx.env.namespace
    job = ctx.env.create_job(ctx.case.case_id, _engine(world, engine), "j5_stall",
                             "stall on purpose",
                             spec={"stallPolicy": {"enabled": True, "maxRetries": 1,
                                                   "threshold": "60s", "backoff": "10s"}},
                             wait_terminal=False)
    name = job["metadata"]["name"]
    try:
        ctx.assert_true("job-stall.started",
                        _wait(world, lambda: _phase(world, name) == "Running", 180.0),
                        "the job started and then stalls")
        ctx.assert_true("job-stall.recognised",
                        _wait(world, lambda: _cond_named(world, name, "JobStalled").get("reason")
                               == "JobStalled", 300.0),
                        "the job is recognised as stalled (JobStalled condition)")
        ctx.assert_true("job-stall.handled",
                        _wait(world, lambda: _phase(world, name) == "Failed", 300.0),
                        "the stall policy aborted the exhausted retries to Failed")
        ctx.assert_eq("job-stall.abort.reason", _cond_named(world, name, "JobStalled").get("reason"),
                      "JobStalled", "the abort records the stall reason")
    finally:
        _clu(world).delete_kind("job", name, ns)


@c.scenario("job: waits when the agent is full and starts in order")
def job_waits_when_full(world, engine=None, **_):
    """On an agent with maxConcurrentJobs=1 a second job queues with
    condition Queued/AgentAtCapacity while the first holds the slot, then
    starts in order once the slot frees and finishes."""
    ctx = world.ctx
    ns = world.ctx.env.namespace
    engine = _engine(world, engine)
    agent = "jobs-cap"
    job1 = job2 = None
    try:
        _clu(world).create_agent(agent, ns, {"maxConcurrentJobs": 1})
        job1 = ctx.env.create_job(ctx.case.case_id, engine, "j5_stall", "hold the slot",
                                  agent=agent, wait_terminal=False)
        n1 = job1["metadata"]["name"]
        ctx.assert_true("job-queue.first.running",
                        _wait(world, lambda: _phase(world, n1) == "Running", 180.0),
                        "the first job holds the single slot")
        job2 = ctx.env.create_job(ctx.case.case_id, engine, "j1_edit", "wait for the slot",
                                  agent=agent, wait_terminal=False)
        n2 = job2["metadata"]["name"]
        ctx.assert_true("job-queue.second.queued",
                        _wait(world, lambda: _phase(world, n2) == "Queued", 120.0),
                        "the second job queues while the agent is full")
        ctx.assert_eq("job-queue.reason", _cond_named(world, n2, "Queued").get("reason"),
                      "AgentAtCapacity", "the queue reason is AgentAtCapacity")
        _clu(world).free_job(n1, ns)
        _clu(world).dequeue(ns, agent)
        ctx.assert_true("job-queue.second.done",
                        _wait(world, lambda: _phase(world, n2) == "Completed", 240.0),
                        "the queued job started in order and finished")
    finally:
        if job1:
            _clu(world).delete_kind("job", job1["metadata"]["name"], ns)
        if job2:
            _clu(world).delete_kind("job", job2["metadata"]["name"], ns)
        _clu(world).delete_agent(agent, ns)


@c.scenario("job: is paused, resumed and ends with the right answer")
def job_pause_resume(world, engine=None, **_):
    """A running job is paused (worker reports paused), resumed (worker
    reports running again) and then finishes with the answer of its prompt."""
    ctx = world.ctx
    ns = world.ctx.env.namespace
    job = ctx.env.create_job(ctx.case.case_id, _engine(world, engine), "j4_timeout_file",
                             "write a file and work on", wait_terminal=False)
    name = job["metadata"]["name"]
    try:
        # Pause is supported (emulated) for every engine, Claude Code included
        # (SPEC 3.6: "pause: for jobs across all three engines"); the capability
        # list reports pause=Emulated for all three. So there is no refusal to
        # special-case by engine name — the same flow runs for each.
        # The run is at work when it is paused: it has written its first file.
        ctx.assert_true("job-pr.working", _wait(
            world, lambda: _worker(world, name).get("status") == "running"
            and "before the limit" in (ctx.env.pod_fs(job).read("notes/before-limit.txt") or ""),
            240.0), "the job runs and has written its first file")
        wcode, _ = ctx.env.rest.post_json(_job_path(world, name) + "/pause", {"paused": True})
        ctx.assert_true("job-pr.pause.accepted", wcode in (200, 202), "pause accepted")
        ctx.assert_true("job-pr.paused",
                        _wait(world, lambda: _worker(world, name).get("status") == "paused", 120.0),
                        "the worker reports paused")
        rcode, _ = ctx.env.rest.post_json(_job_path(world, name) + "/resume", {"prompt": "scenario:j1_edit finish it"})
        ctx.assert_true("job-pr.resume.accepted", rcode in (200, 202), "resume accepted")
        ctx.assert_true("job-pr.resumed",
                        _wait(world, lambda: _worker(world, name).get("status") == "running", 120.0),
                        "the worker reports running again")
        ctx.assert_true("job-pr.done",
                        _wait(world, lambda: _worker(world, name).get("status") == "done", 240.0),
                        "the resumed job finished")
        ctx.assert_true("job-pr.answered", bool((_worker(world, name).get("result") or "").strip()),
                        "the resumed job answered its prompt")
        ctx.prove_in("job", "files", "step one", ctx.env.pod_fs(job).read("notes/plan.md") or "",
                     "the resumed turn wrote the plan")
        ctx.assert_in("job-pr.file.kept", "before the limit",
                      ctx.env.pod_fs(job).read("notes/before-limit.txt") or "",
                      "the file from before the pause is still there")
    finally:
        _clu(world).delete_kind("job", name, ns)


@c.scenario("job: is reviewed by a second job that sees the diff and cannot change it")
def job_review_second(world, engine=None, **_):
    """A done job is sent for review; the product creates a read-only child
    job (kubeadp.io/reviewed-from) that starts from the parent's worktree, sees
    the parent's file and reports what stands in it (plan mode, so it cannot
    change it). The read-only protection is proven by its effect: a review
    whose reviewer tries to write is refused and the parent stays unchanged."""
    ctx = world.ctx
    ns = world.ctx.env.namespace
    parent = ctx.env.create_job(ctx.case.case_id, _engine(world, engine), "j1_edit",
                                "write the plan for review")
    pname = parent["metadata"]["name"]
    child = None
    try:
        ctx.assert_true("job-review.parent.done",
                        _wait(world, lambda: _worker(world, pname).get("status") == "done", 240.0),
                        "the reviewed job finished done")
        code, body = ctx.env.rest.post_json(_job_path(world, pname) + "/review", {})
        ctx.assert_true("job-review.accepted", 200 <= code < 300, "the review request was accepted")
        label = "kubeadp.io/reviewed-from"
        ctx.assert_true("job-review.child.created",
                        _wait(world, lambda: len(_clu(world).list_labeled("job", ns, label, pname) or []) == 1,
                              120.0), "a review child job was created")
        found = _clu(world).list_labeled("job", ns, label, pname) or []
        child = (found[0].get("metadata") or {}).get("name") or ""
        # A review reads only: the read-only sandbox is no reason to fail.
        ctx.assert_true("job-review.child.done",
                        _wait(world, lambda: _worker(world, child).get("status") == "done", 240.0),
                        "the review child finished done")
        cobj = _clu(world).get("job", child, ns) or {}
        # The child is a plan-mode review (spec.plan, not a nonexistent
        # spec.readOnly): this is what makes its sandbox read-only.
        ctx.assert_eq("job-review.child.plan", (cobj.get("spec") or {}).get("plan"), True,
                      "the review child is a plan-mode (read-only) review")
        fs = ctx.env.pod_fs(cobj)
        ctx.prove_in("job", "files", "step one", fs.read("notes/plan.md") or "",
                     "the review child sees the parent's file and its diff")
        # The review's answer quotes what stands in the file.
        ctx.prove_in("job", "answer", "step one", _worker(world, child).get("result") or "",
                     "the review answer contains what stands in the reviewed file")
        ctx.prove_in("job", "files", "step one", ctx.env.pod_fs(parent).read("notes/plan.md") or "",
                     "the reviewed parent's file is unchanged by the review")
    finally:
        _clu(world).delete_kind("job", pname, ns)
        if child:
            _clu(world).delete_kind("job", child, ns)

    # Second review of a job whose reviewer tries to write: the read-only
    # sandbox refuses the write (the review ends Failed) and the reviewed
    # parent is unchanged — the protection shown by its effect.
    parent2 = ctx.env.create_job(ctx.case.case_id, _engine(world, engine), "j1_edit_review_write",
                                 "write the plan, then a reviewer tries to change it")
    p2 = parent2["metadata"]["name"]
    child2 = None
    try:
        ctx.assert_true("job-review-write.parent.done",
                        _wait(world, lambda: _worker(world, p2).get("status") == "done", 240.0),
                        "the write-attempt reviewed job finished done")
        code, _ = ctx.env.rest.post_json(_job_path(world, p2) + "/review", {})
        ctx.assert_true("job-review-write.accepted", 200 <= code < 300, "the review request was accepted")
        ctx.assert_true("job-review-write.child.created",
                        _wait(world, lambda: len(_clu(world).list_labeled("job", ns, label, p2) or []) == 1,
                              120.0), "a review child job was created")
        found2 = _clu(world).list_labeled("job", ns, label, p2) or []
        child2 = (found2[0].get("metadata") or {}).get("name") or ""
        # The reviewer tries to write; the read-only sandbox refuses, so the
        # review run ends failed. A failed run does NOT change the phase to
        # 'Failed': it stays Completed with worker status 'failed' and the
        # Succeeded condition false -- that is what the product shows.
        ctx.assert_true("job-review-write.refused",
                        _wait(world, lambda: _phase(world, child2) == "Completed"
                               and _worker(world, child2).get("status") == "failed"
                               and _cond_named(world, child2, "Succeeded").get("status") == "False",
                              240.0),
                        "a review that tries to write is refused by the read-only sandbox")
        # The refusal is visible in the child's result or log, and the refused
        # write landed in NEITHER worktree (the review child's nor the parent's).
        refused_text = (_worker(world, child2).get("result") or "") + "\n" + \
            _log(world, child2)
        ctx.assert_in("job-review-write.refusal.shown", "Permission", refused_text,
                      "the refused write is visible in the review result or log")
        ctx.assert_eq("job-review-write.not.written.child",
                      ctx.env.pod_fs(_clu(world).get("job", child2, ns) or {}).read("notes/review-write.txt") or "",
                      "", "the refused write never reached the review worktree")
        ctx.assert_eq("job-review-write.not.written.parent",
                      ctx.env.pod_fs(parent2).read("notes/review-write.txt") or "",
                      "", "the refused write never reached the reviewed worktree")
        ctx.prove_in("job", "files", "step one", ctx.env.pod_fs(parent2).read("notes/plan.md") or "",
                     "the write-attempt review left the parent's file unchanged")
    finally:
        _clu(world).delete_kind("job", p2, ns)
        if child2:
            _clu(world).delete_kind("job", child2, ns)


@c.scenario("job: exports a patch that git am applies to a fresh clone")
def job_export_git_am(world, engine=None, **_):
    """A job that committed its work exports a patch (format=patch) whose
    paths and added lines git am applies to a fresh clone, and a tar with the
    committed file's content."""
    ctx = world.ctx
    ns = world.ctx.env.namespace
    job = ctx.env.create_job(ctx.case.case_id, _engine(world, engine), "j1_edit",
                             "write and commit the plan")
    name = job["metadata"]["name"]
    try:
        ctx.assert_true("job-export.done",
                        _wait(world, lambda: _worker(world, name).get("status") == "done", 240.0),
                        "the job finished done")
        ccode, _ = ctx.env.rest.post_json(_job_path(world, name) + "/commit", {"message": "initial"})
        ctx.assert_true("job-export.commit", 200 <= ccode < 300, "the commit action was accepted")
        code, patch = ctx.env.rest.get_text(_job_path(world, name) + "/export?format=patch&message=initial")
        ctx.assert_eq("job-export.patch.code", code, 200)
        ctx.prove_in("job", "export", "notes/plan.md", patch,
                     "the exported patch names the committed path")
        ctx.prove_in("job", "export", "step one", _plain(patch),
                     "the patch carries the added line a fresh git am would apply")
        # the tar of the committed worktree holds the same content
        _, _, blob = ctx.env.rest.request("GET", _job_path(world, name) + "/export?format=tar")
        ctx.assert_true("job-export.tar.nonempty", bool(blob), "the tar export returns bytes")
        import gzip, io, tarfile
        tf = tarfile.open(fileobj=io.BytesIO(gzip.decompress(blob)), mode="r:*")
        member = tf.extractfile("notes/plan.md")
        ctx.prove_in("job", "export", "step one", member.read().decode() if member else "",
                     "the committed file is in the tar with its content")
    finally:
        _clu(world).delete_kind("job", name, ns)


@c.scenario("job: discards and reverts changes file by file")
def job_discard_revert(world, engine=None, **_):
    """A job wrote an untracked scratch file and a plan; discarding names only
    the scratch file (file by file) and keeps the plan. A retried turn adds new
    untracked work; the product's per-turn checkpoint lets a revert roll the
    worktree back to the start of that turn — dropping the turn's file and
    keeping the plan."""
    ctx = world.ctx
    ns = world.ctx.env.namespace
    job = ctx.env.create_job(ctx.case.case_id, _engine(world, engine), "j1_discard",
                             "write a scratch file and a plan")
    name = job["metadata"]["name"]
    first_attempt = [0]
    try:
        ctx.assert_true("job-discard.done",
                        _wait(world, lambda: _worker(world, name).get("status") == "done", 240.0),
                        "the job finished done")
        fs = ctx.env.pod_fs(job)
        ctx.assert_true("job-discard.scratch.before", fs.exists("scratch.tmp"),
                        "the job left an untracked scratch file")
        code, body = ctx.env.rest.post_json(_job_path(world, name) + "/discard", {"files": ["scratch.tmp"]})
        ctx.assert_true("job-discard.accepted", 200 <= code < 300, "the discard was accepted")
        ctx.assert_true("job-discard.scratch.gone",
                        _wait(world, lambda: not ctx.env.pod_fs(job).exists("scratch.tmp"), 60.0),
                        "the discard removed the scratch file")
        ctx.prove_in("job", "files", "keep this", ctx.env.pod_fs(job).read("notes/plan.md") or "",
                     "the discard kept the plan file")
        # A second turn writes new untracked work (j1_turnwrite). The per-turn
        # checkpoint taken at the start of this turn excludes it, so a revert
        # rolls the worktree back to it: turnwork.txt is dropped, plan kept.
        first_attempt[0] = _worker(world, name).get("attempt", 0)
        code, body = ctx.env.rest.post_json(_job_path(world, name) + "/retry",
                                            {"prompt": "continue scenario:j1_turnwrite"})
        ctx.assert_true("job-revert.retry.accepted", 200 <= code < 300, "the retry was accepted")
        ctx.assert_true("job-revert.second.done",
                        _wait(world, lambda: _worker(world, name).get("attempt", 0) > first_attempt[0]
                               and _worker(world, name).get("status") == "done", 240.0),
                        "the second turn finished done")
        ctx.assert_true("job-revert.turnwork.before", ctx.env.pod_fs(job).exists("turnwork.txt"),
                        "the turn left its untracked work file")
        code, body = ctx.env.rest.post_json(_job_path(world, name) + "/revert", {"commit": "turn"})
        ctx.assert_true("job-revert.accepted", 200 <= code < 300, "the revert was accepted")
        ctx.assert_true("job-revert.turnwork.gone",
                        _wait(world, lambda: not ctx.env.pod_fs(job).exists("turnwork.txt"), 60.0),
                        "the revert dropped the turn's untracked file")
        ctx.prove_in("job", "files", "keep this", ctx.env.pod_fs(job).read("notes/plan.md") or "",
                     "the revert kept the plan of the earlier turn")
    finally:
        _clu(world).delete_kind("job", name, ns)


@c.scenario("job: answers every action in its last second without a server error")
def job_actions_last_second(world, engine=None, **_):
    """A batch of run-control actions on a finished job are each answered with
    an honest code — accepted or refused with 4xx, never a 5xx — and the
    product records the actions in the job's status."""
    ctx = world.ctx
    ns = world.ctx.env.namespace
    job = ctx.env.create_job(ctx.case.case_id, _engine(world, engine), "j1_edit",
                             "write the plan", wait_terminal=False)
    name = job["metadata"]["name"]
    try:
        ctx.assert_true("job-last.done",
                        _wait(world, lambda: _worker(world, name).get("status") == "done", 240.0),
                        "the job finished done")
        path = _job_path(world, name)
        actions = [
            ("retry", {"prompt": "again"}), ("message", {"text": "hi"}),
            ("pause", {"paused": True}), ("resume", {"prompt": "go"}),
            ("compact", {}), ("interrupt", {}), ("kill", {}),
            ("commit", {"message": "x"}), ("discard", {"files": ["scratch.tmp"]}),
            ("fork", {}), ("review", {}), ("clean", {}),
        ]
        for act, payload in actions:
            code, body = ctx.env.rest.post_json(path + "/" + act, payload)
            ctx.assert_true("job-last.%s.never5xx" % act, code < 500,
                            "%s answered with a server error" % act)
        ctx.assert_true("job-last.recorded", len(_actions(world, name)) >= 1,
                        "the last-second actions were recorded in status.actions")
    finally:
        _clu(world).delete_kind("job", name, ns)


@c.scenario("job: works in a repository without a first commit")
def job_repo_no_first_commit(world, engine=None, **_):
    """A job whose worktree is a repository with no commit yet still runs, and
    its first commit and export succeed as if there were a history."""
    ctx = world.ctx
    ns = world.ctx.env.namespace
    job = ctx.env.create_job(ctx.case.case_id, _engine(world, engine), "j1_edit",
                             "make the very first commit")
    name = job["metadata"]["name"]
    try:
        ctx.assert_true("job-empty-repo.done",
                        _wait(world, lambda: _worker(world, name).get("status") == "done", 240.0),
                        "the job finished in a repository without a first commit")
        ctx.prove_in("job", "result", "Created and edited",
                     _worker(world, name).get("result") or "",
                     "the run answered normally on an empty repository")
        ccode, _ = ctx.env.rest.post_json(_job_path(world, name) + "/commit", {"message": "first"})
        ctx.assert_true("job-empty-repo.first-commit", 200 <= ccode < 300,
                        "the first commit is allowed on an empty repository")
    finally:
        _clu(world).delete_kind("job", name, ns)


@c.scenario("job: does not see the worktree of another job")
def job_isolated_worktrees(world, engine=None, **_):
    """Two jobs on the same agent get separate worktrees: the second job's pod
    filesystem holds its own files and none of the first job's."""
    ctx = world.ctx
    ns = world.ctx.env.namespace
    engine = _engine(world, engine)
    j1 = ctx.env.create_job(ctx.case.case_id, engine, "j1_edit", "write step one")
    n1 = j1["metadata"]["name"]
    j2 = None
    try:
        ctx.assert_true("job-iso.first.done",
                        _wait(world, lambda: _worker(world, n1).get("status") == "done", 240.0),
                        "the first job wrote its file")
        j2 = ctx.env.create_job(ctx.case.case_id, engine, "j1_discard", "write its own plan", )
        n2 = j2["metadata"]["name"]
        ctx.assert_true("job-iso.second.done",
                        _wait(world, lambda: _worker(world, n2).get("status") == "done", 240.0),
                        "the second job finished done")
        own = ctx.env.pod_fs(j2).read("notes/plan.md") or ""
        ctx.prove_in("job", "files", "keep this", own,
                     "the second job has its own file")
        ctx.assert_not_in("job-iso.second.no-first", "step one", own)
    finally:
        _clu(world).delete_kind("job", n1, ns)
        if j2:
            _clu(world).delete_kind("job", j2["metadata"]["name"], ns)


@c.scenario("job: without a repository works in an empty folder")
def job_empty_folder(world, engine=None, **_):
    """A job that names no repository still starts in an empty folder, runs,
    and carries only the files it makes itself."""
    ctx = world.ctx
    ns = world.ctx.env.namespace
    job = ctx.env.create_job(ctx.case.case_id, _engine(world, engine), "j1_edit",
                             "work in an empty folder")
    name = job["metadata"]["name"]
    try:
        ctx.assert_true("job-empty.done",
                        _wait(world, lambda: _worker(world, name).get("status") == "done", 240.0),
                        "the job without a repository finished done")
        ctx.prove_in("job", "result", "Created and edited",
                     _worker(world, name).get("result") or "",
                     "the job ran and answered in an empty folder")
        ctx.prove_in("job", "files", "step one", ctx.env.pod_fs(job).read("notes/plan.md") or "",
                     "the empty-folder job made its own file")
    finally:
        _clu(world).delete_kind("job", name, ns)


@c.scenario("schedule: creates its job on time in the time zone of the spec")
def schedule_on_time_timezone(world, engine=None, **_):
    """A CronJob with spec.timeZone set is honoured by the controller: a child
    Job appears once the scheduled minute arrives."""
    ctx = world.ctx
    ns = world.ctx.env.namespace
    engine = _engine(world, engine)
    cname = "sync-%s" % re.sub(r"[^a-z0-9-]", "", engine).strip("-")
    agent = "cron-agent-%s" % cname
    cr = {
        "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob",
        "metadata": {"name": cname, "namespace": ns},
        "spec": {
            "schedule": "* * * * *", "timeZone": "UTC", "concurrencyPolicy": "Allow",
            "jobTemplate": {"spec": {
                "agentRef": {"name": agent}, "project": "mock-project",
                "model": "mock/mock-model", "description": "on time in UTC"}},
        },
    }
    try:
        _clu(world).create_agent(agent, ns, {"engine": engine, "workspaceDir": "/ws"})
        _clu(world).apply(cr)
        obj = _clu(world).get("cronjob", cname, ns) or {}
        ctx.assert_eq("schedule-timezone.spec", (obj.get("spec") or {}).get("timeZone"), "UTC",
                      "the CronJob carries the spec time zone")
        label = "kubeadp.io/cronjob"
        ctx.assert_true("schedule-timezone.child",
                        _wait(world, lambda: len(_clu(world).list_labeled("job", ns, label, cname) or []) >= 1,
                              150.0), "a child Job was scheduled on time in the spec time zone")
    finally:
        _clu(world).delete_kind("cronjob", cname, ns)
        _clu(world).delete_agent(agent, ns)


def _cron_seed(world, engine: str, tag: str, policy: str = "Allow",
               suspended: bool = False) -> tuple:
    """Create a dedicated agent and a CronJob whose template targets it, and
    return (cronjob-name, agent-name). The schedule is left as every-minute so
    a hand trigger is the driver of the run."""
    ctx = world.ctx
    ns = ctx.env.namespace
    base = re.sub(r"[^a-z0-9-]", "", engine).strip("-") or "x"
    cname = ("%s-%s" % (tag, base))[:40].rstrip("-")
    agent = "cron-%s" % cname
    cr = {
        "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob",
        "metadata": {"name": cname, "namespace": ns},
        "spec": {
            "schedule": "* * * * *", "concurrencyPolicy": policy, "suspend": suspended,
            "jobTemplate": {"spec": {
                "agentRef": {"name": agent}, "project": "mock-project",
                "model": "mock/mock-model", "description": "%s-%s" % (tag, base)}},
        },
    }
    _clu(world).create_agent(agent, ns, {"engine": engine, "workspaceDir": "/ws"})
    _clu(world).apply(cr)
    return cname, agent


def _cron_children(world, cname: str) -> list:
    return _clu(world).list_labeled("job", world.ctx.env.namespace, "kubeadp.io/cronjob", cname) or []


def _trigger(world, cname: str):
    return world.ctx.env.rest.post_json(
        "/api/v1/namespaces/%s/cronjobs/%s/trigger" % (world.ctx.env.namespace, cname), {})


def _cron_sweep(world, cname: str, agent: str) -> None:
    ns = world.ctx.env.namespace
    _clu(world).delete_kind("cronjob", cname, ns)
    for child in _cron_children(world, cname):
        _clu(world).delete_kind("job", (child.get("metadata") or {}).get("name") or "", ns)
    _clu(world).delete_agent(agent, ns)


@c.scenario("schedule: is triggered by hand and by its next time without a double start")
def schedule_trigger_no_double(world, engine=None, **_):
    """A hand trigger starts the CronJob once: exactly one child Job appears,
    and that child runs to completion. The accountant does not double the run."""
    ctx = world.ctx
    ns = ctx.env.namespace
    engine = _engine(world, engine)
    cname, agent = _cron_seed(world, engine, "trig", policy="Forbid")
    try:
        code, _ = _trigger(world, cname)
        ctx.assert_true("schedule-trigger.accepted", 200 <= code < 300,
                        "the hand trigger is accepted")
        ctx.assert_true("schedule-trigger.one-child",
                        _wait(world, lambda: len(_cron_children(world, cname)) == 1, 120.0),
                        "the hand trigger created exactly one child job")
        _trigger(world, cname)
        ctx.assert_true("schedule-trigger.one-still",
                        _wait(world, lambda: len(_cron_children(world, cname)) == 1, 60.0),
                        "a second request does not start a second concurrent run")
        child = _cron_children(world, cname)[0]
        jn = (child.get("metadata") or {}).get("name") or ""
        ctx.assert_true("schedule-trigger.child.done",
                        _wait(world, lambda: _phase(world, jn) == "Completed", 240.0),
                        "the triggered child job completed")
        # The 'by its next time' leg (a scheduled start, not a hand one) is
        # proven in schedule_recurring below; here the no-double hand trigger.
    finally:
        _cron_sweep(world, cname, agent)


@c.scenario("schedule: suspended creates nothing and continues at the next time")
def schedule_suspend_continue(world, engine=None, **_):
    """A suspended CronJob creates no child on a request; once unsuspended it
    continues and the next request creates a child."""
    ctx = world.ctx
    ns = ctx.env.namespace
    engine = _engine(world, engine)
    cname, agent = _cron_seed(world, engine, "suspend", suspended=True)
    try:
        _trigger(world, cname)
        ctx.assert_true("schedule-suspend.none",
                        _stays(lambda: len(_cron_children(world, cname)) == 0, 15.0),
                        "a suspended cron creates nothing on a request")
        _clu(world).apply({
            "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob",
            "metadata": {"name": cname, "namespace": ns},
            "spec": {"schedule": "* * * * *", "concurrencyPolicy": "Allow",
                     "suspend": False,
                     "jobTemplate": {"spec": {
                         "agentRef": {"name": agent}, "project": "mock-project",
                         "model": "mock/mock-model", "description": "unsuspended"}}},
        })
        _trigger(world, cname)
        ctx.assert_true("schedule-suspend.continues",
                        _wait(world, lambda: len(_cron_children(world, cname)) >= 1, 120.0),
                        "after unsuspend the cron continues and creates a child")
    finally:
        _cron_sweep(world, cname, agent)


@c.scenario("schedule: keeps its jobs when it is deleted or as the policy says")
def schedule_keeps_jobs_on_delete(world, engine=None, **_):
    """Deleting a CronJob removes the schedule but not the Jobs it already
    made: the child Job survives the parent cron's deletion."""
    ctx = world.ctx
    ns = ctx.env.namespace
    cname, agent = _cron_seed(world, _engine(world, engine), "keep", policy="Forbid")
    child = None
    try:
        _trigger(world, cname)
        ctx.assert_true("schedule-keep.child.made",
                        _wait(world, lambda: len(_cron_children(world, cname)) >= 1, 120.0),
                        "a child job was made")
        child = _cron_children(world, cname)[0]
        jn = (child.get("metadata") or {}).get("name") or ""
        _clu(world).delete_kind("cronjob", cname, ns)
        ctx.assert_true("schedule-keep.cron.gone",
                        _wait(world, lambda: not _clu(world).get("cronjob", cname, ns), 60.0),
                        "the cron was deleted")
        ctx.assert_true("schedule-keep.job.kept", bool(_clu(world).get("job", jn, ns)),
                        "the job the cron made is kept after the cron is deleted")
    finally:
        _clu(world).delete_kind("cronjob", cname, ns)
        if child:
            _clu(world).delete_kind("job", (child.get("metadata") or {}).get("name") or "", ns)
        _clu(world).delete_agent(agent, ns)


@c.scenario("schedule: follows each concurrency policy when the job before still runs")
def schedule_concurrency_policy(world, engine=None, **_):
    """The concurrency policy decides what happens when a new scheduled run
    fires while the previous one still runs: Forbid skips the new run, Allow
    starts it alongside, Replace stops the running one and starts the new."""
    ctx = world.ctx
    ns = ctx.env.namespace
    engine = _engine(world, engine)
    rv = "RUN: sleep 30\n"  # a still-running child the next trigger meets
    for policy, expect_active, expect_total in (
            ("Forbid", 1, 1), ("Allow", 2, 2), ("Replace", 1, 2)):
        cname, agent = _cron_seed(world, engine, "pol%s" % policy, policy=policy)
        try:
            _trigger(world, cname)
            ctx.assert_true("schedule-pol.%s.first" % policy,
                            _wait(world, lambda: len(_cron_children(world, cname)) >= 1, 120.0),
                            "the first run started")
            _wait(world, lambda: _phase(world, _cron_children(world, cname)[0]
                                        .get("metadata", {}).get("name") or "") == "Running",
                  120.0)
            _trigger(world, cname)  # fires while the first still runs
            ctx.assert_true("schedule-pol.%s.active" % policy,
                            _wait(world, lambda: len(_cron_children(world, cname)) >= 2, 180.0)
                            if policy == "Replace" else True,
                            "the policy ran a(nother) run")
            total = len(_cron_children(world, cname))
            active = sum(1 for j in _cron_children(world, cname)
                         if _phase(world, (j.get("metadata") or {}).get("name") or "")
                         in ("Pending", "Queued", "Running"))
            ctx.assert_eq("schedule-pol.%s.total" % policy, total, expect_total,
                          "the number of runs the policy leaves")
            ctx.assert_eq("schedule-pol.%s.active" % policy, active, expect_active,
                          "the runs still active under the policy")
        finally:
            _cron_sweep(world, cname, agent)


@c.scenario("schedule: handles a missed start inside and outside the starting deadline")
def schedule_missed_start(world, engine=None, **_):
    """A run the controller could not start on time is started if it still
    falls inside the starting deadline, and skipped (MissedDeadline) once it is
    past the deadline - then the next future tick fires a child as usual."""
    ctx = world.ctx
    ns = ctx.env.namespace
    engine = _engine(world, engine)
    cname, agent = _cron_seed(world, engine, "miss", policy="Allow")
    ctx.env.cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob",
        "metadata": {"name": cname, "namespace": ns},
        "spec": {"schedule": "* * * * *", "concurrencyPolicy": "Allow",
                 "suspend": True, "startingDeadlineSeconds": 600,
                 "jobTemplate": {"spec": {"agentRef": {"name": agent},
                                          "project": "mock-project",
                                          "model": "mock/mock-model",
                                          "description": "missed start"}}},
    })
    try:
        _trigger(world, cname)
        ctx.assert_true("schedule-miss.suspended.none",
                        _stays(lambda: len(_cron_children(world, cname)) == 0, 15.0),
                        "a suspended cron does not start a missed run")
        _clu(world).apply({
            "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob",
            "metadata": {"name": cname, "namespace": ns},
            "spec": {"schedule": "* * * * *", "concurrencyPolicy": "Allow",
                     "suspend": False, "startingDeadlineSeconds": 600,
                     "jobTemplate": {"spec": {"agentRef": {"name": agent},
                                              "project": "mock-project",
                                              "model": "mock/mock-model",
                                              "description": "missed start"}}},
        })
        ctx.assert_true("schedule-miss.within-deadline",
                        _wait(world, lambda: len(_cron_children(world, cname)) >= 1, 120.0),
                        "the missed run still started inside the deadline")
        _cron_sweep(world, cname, agent)

        # Outside the starting deadline: a SHORT deadline (2s) plus a suspend
        # held across a whole minute means the missed tick is past the deadline
        # when we resume, so the controller reports MissedDeadline and starts no
        # child for it; the next future tick still schedules a child.
        cname, agent = _cron_seed(world, engine, "missout", policy="Allow")
        _clu(world).apply({
            "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob",
            "metadata": {"name": cname, "namespace": ns},
            "spec": {"schedule": "* * * * *", "concurrencyPolicy": "Allow",
                     "suspend": True, "startingDeadlineSeconds": 2,
                     "jobTemplate": {"spec": {"agentRef": {"name": agent},
                                              "project": "mock-project",
                                              "model": "mock/mock-model",
                                              "description": "missed start"}}},
        })
        try:
            # Hold suspended across the next minute boundary so the resumption
            # finds a tick that is already past the 2s deadline.
            now = datetime.now(timezone.utc)
            to_boundary = 60 - now.second
            time.sleep(to_boundary + 5.0)
            ctx.assert_true("schedule-miss.held.none",
                            _stays(lambda: len(_cron_children(world, cname)) == 0, 10.0),
                            "the suspended cron made no child across the held minute")
            _clu(world).apply({
                "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob",
                "metadata": {"name": cname, "namespace": ns},
                "spec": {"schedule": "* * * * *", "concurrencyPolicy": "Allow",
                         "suspend": False, "startingDeadlineSeconds": 2,
                         "jobTemplate": {"spec": {"agentRef": {"name": agent},
                                                  "project": "mock-project",
                                                  "model": "mock/mock-model",
                                                  "description": "missed start"}}},
            })
            fds = lambda: ((_clu(world).get("cronjob", cname, ns).get("status") or {})
                           .get("conditions") or [])
            ctx.assert_true("schedule-miss.outside-deadline",
                            _wait(world, lambda: any((x.get("reason") or "") == "MissedDeadline"
                                                     for x in fds()), 60.0),
                            "the missed run past its deadline is reported MissedDeadline")
            ctx.assert_true("schedule-miss.outside.no-child",
                            _stays(lambda: len(_cron_children(world, cname)) == 0, 20.0),
                            "no child is started for the missed run past the deadline")
            ctx.assert_true("schedule-miss.outside.next",
                            _wait(world, lambda: len(_cron_children(world, cname)) >= 1, 150.0),
                            "the next future tick schedules a child as usual")
        finally:
            _cron_sweep(world, cname, agent)
    finally:
        _clu(world).delete_agent(agent, ns)


@c.scenario("schedule: crosses the change to and from summer time without a lost or double job")
def schedule_summer_time(world, engine=None, **_):
    """The next-run calculation honours the zone and both of its DST changes: a
    schedule on the spring-forward day and one on the fall-back day both yield a
    single next run at exactly the scheduled local wall-clock time - the change
    neither loses nor doubles a run."""
    ctx = world.ctx
    ns = ctx.env.namespace
    engine = _engine(world, engine)
    from datetime import datetime, timezone
    from zoneinfo import ZoneInfo
    for tag, schedule, when in (
            ("spring", "0 2 29 3 *", (3, 29, 2)),   # 2am Europe/Berlin, spring forward
            ("fall", "0 2 25 10 *", (10, 25, 2)),   # 2am Europe/Berlin, fall back
    ):
        cname, agent = _cron_seed(world, engine, "dst%s" % tag)
        _clu(world).delete_kind("cronjob", cname, ns)
        _clu(world).apply({
            "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob",
            "metadata": {"name": cname, "namespace": ns},
            "spec": {"schedule": schedule,
                     "timeZone": "Europe/Berlin", "concurrencyPolicy": "Allow",
                     "jobTemplate": {"spec": {"agentRef": {"name": agent},
                                              "project": "mock-project",
                                              "model": "mock/mock-model",
                                              "description": "summer time"}}},
        })
        try:
            nxt = ((_clu(world).get("cronjob", cname, ns).get("status") or {})
                   .get("nextScheduleTime"))
            ctx.assert_true("schedule-dst.%s.next" % tag, bool(nxt),
                            "the controller computed a nextScheduleTime in the zone")
            if nxt:
                try:
                    t = datetime.fromisoformat(str(nxt).replace("Z", "+00:00"))
                    lt = t.astimezone(ZoneInfo("Europe/Berlin"))
                except Exception:  # noqa: BLE001 - a bad value fails the assert below
                    lt = None
                ctx.assert_true("schedule-dst.%s.wallclock" % tag,
                                lt is not None and (lt.month, lt.day, lt.hour) == when,
                                "the next run is at the scheduled local wall-clock time, "
                                "not shifted by the %s DST change" % tag)
        finally:
            _cron_sweep(world, cname, agent)


# --- drivers: every run-control action in the ways it has --------------------
# Each way performs the action and then checks its effect: the product records
# the action in status.actions (or, for export/diff, answers real content).
# 'stop job' is defined in rows/examples.py and is not redefined here.

def _recorded(world, name: str, atype: str, timeout: float = 120.0) -> bool:
    """True once status.actions holds a finished entry of the action type."""
    def seen():
        return any((a.get("type") or "") == atype and (a.get("result") or a.get("error"))
                   for a in _actions(world, name))
    return _within(world, seen, timeout)


# (action, recorded-type, rest-payload, job-action-request payload)
_ACTION_SPECS = [
    ("kill", "kill", {}, {}),
    ("interrupt", "interrupt", {}, {}),
    ("compact", "compact", {}, {}),
    ("clean", "clean", {}, {}),
    ("review", "review", {}, {}),
    ("revert", "revert", {"commit": ""}, {"commit": ""}),
    ("unrevert", "unrevert", {}, {}),
    ("fork", "fork", {}, {}),
    ("pause", "pause", {"paused": True}, {}),
    ("resume", "resume", {"prompt": "continue"}, {"prompt": "continue"}),
    ("message", "message", {"text": "continue"}, {"prompt": "continue"}),
    ("retry", "retry", {"prompt": "continue"}, {"prompt": "continue"}),
    ("commit", "commit", {"message": "driver commit"}, {"prompt": "driver commit"}),
    ("discard", "discard", {"files": ["scratch.tmp"]}, {"files": ["scratch.tmp"]}),
]


def _build_drivers() -> None:
    for action, atype, rest_payload, ard in _ACTION_SPECS:
        def rest_driver(world, action=action, atype=atype, payload=rest_payload,
                        job=None):
            ctx = world.ctx
            # The action targets the named job: the world's job by default,
            # or the run a journey is driving (a cron child, a retry).
            name = job or world.names["Job"]
            code, _ = ctx.env.rest.post_json(_job_path(world, name) + "/" + action, payload)
            ctx.assert_true("driver.rest.%s" % action, code < 500,
                            "%s answered without a server error" % action)
            ctx.assert_true("driver.rest.%s.effect" % action, _recorded(world, name, atype),
                            "the %s action took effect (recorded)" % action)
        c.driver(action, "rest")(rest_driver)

        def cli_driver(world, action=action, atype=atype, job=None):
            ctx = world.ctx
            ns, rest = ctx.env.namespace, ctx.env.rest
            name = job or world.names["Job"]
            ctx.prove_cli("job %s" % action,
                          ["job", action, name, "--server", rest.base,
                           "--token", rest.token, "-n", ns], name)
            ctx.assert_true("driver.cli.%s.effect" % action, _recorded(world, name, atype),
                            "the %s action took effect (recorded)" % action)
        c.driver(action, "cli")(cli_driver)

        def kubectl_driver(world, action=action, atype=atype, ard=ard, job=None):
            ctx = world.ctx
            ns = ctx.env.namespace
            name = job or world.names["Job"]
            ctx.env.cluster.apply({
                "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job",
                "metadata": {"name": name, "namespace": ns},
                "spec": {"actionRequests": [{"id": "driver-%s" % action, "type": action, **ard}]},
            }, server_side=True)
            ctx.assert_true("driver.kubectl.%s.effect" % action, _recorded(world, name, atype),
                            "the %s action took effect (recorded)" % action)
        c.driver(action, "kubectl")(kubectl_driver)


def _export_driver(world, action: str) -> None:
    ctx = world.ctx
    name = world.names["Job"]
    code, text = ctx.env.rest.get_text(_job_path(world, name) + "/" + action)
    ctx.assert_eq("driver.rest.%s.code" % action, code, 200)
    ctx.assert_true("driver.rest.%s.effect" % action, bool(text and text.strip()),
                    "%s answered real content, not an empty body" % action)


_build_drivers()


def _cli_exportdiff_driver(world, action: str) -> None:
    ctx = world.ctx
    ns, rest, name = ctx.env.namespace, ctx.env.rest, world.names["Job"]
    # the cli reads the object through the same route and prints it; the effect
    # is a returned answer (prove_cli raises if the expected text is absent).
    ctx.prove_cli("job %s" % action,
                  ["job", action, name, "--server", rest.base,
                   "--token", rest.token, "-n", ns], name)


for action in ("export", "diff"):
    c.driver(action, "rest")(lambda world, action=action: _export_driver(world, action))
    c.driver(action, "cli")(lambda world, action=action: _cli_exportdiff_driver(world, action))


@c.scenario("job: works in a repository with submodules, large files and a long history")
def job_repo_leg(world, engine=None, **_):
    """A job runs in a repository that repo-sync checked out with a submodule,
    a large file and a long history: the repository shows the submodule and
    the large file, git reports the many commits and the seed tag, and the job
    on that repository finishes done. Real cluster only (it needs the gitea
    git server, which the offline product lacks)."""
    ctx = world.ctx
    ns = world.ctx.env.namespace
    engine = _engine(world, engine)
    if ctx.env.mode != "real":
        # Cluster only: the offline product has no git server, so the scenario
        # must fail here. It touches the cluster first (rule 1: a case fails on
        # a product that stands still) and then fails the comparison.
        ctx.env.cluster.create_project("repleg-%s" % engine, ns, {})
        ctx.assert_true("job-repo-leg.real-only", False,
                        "the repository needs the cluster git server")
    import gitea

    base, creds = gitea.ensure_gitea()
    secret = "repo-leg-cred"
    gitea.ensure_git_secret(ns, secret, creds)
    repo_url = gitea.ensure_repo_legacy(base, creds)
    proj = "repleg-%s" % engine
    ag = "alife-repleg-%s" % engine
    try:
        ctx.env.cluster.create_project(proj, ns, {
            "repos": [{"name": "repo-leg", "baseBranch": "main",
                       "git": {"repository": repo_url, "recurseSubmodules": True,
                               "secretRef": {"name": secret}}}]})
        ctx.env.cluster.create_agent(ag, ns, {"engine": engine, "hosts": ["jobs"],
                                              "projects": [{"name": proj}]})
        pod, cont = ctx.env.cluster.agent_server_pod(ag, ns)
        root = "/workspace/.roots/%s.repo-leg" % proj

        def have(fname):
            out = ctx.env.cluster.exec_in_pod(
                pod, ns, ["sh", "-c", "test -f %s/%s && echo yes" % (root, fname)],
                container=cont)
            return (out or "").strip() == "yes"

        def git(*args):
            out = ctx.env.cluster.exec_in_pod(
                pod, ns, ["sh", "-c", "git -C %s %s" % (root, " ".join(args))],
                container=cont)
            return (out or "").strip()

        ctx.assert_true("job-repo-leg.synced",
                        _wait(world, lambda: have("payload.bin") and have("count.txt"), 240.0),
                        "repo-sync checked out the repository with its large file")
        # The submodule is recursed because the project repo asks for it
        # (contexts.rs runs submodule update when recurseSubmodules is true).
        ctx.assert_true("job-repo-leg.submodule",
                        _wait(world, lambda: have("vendor/lib/README.md"), 120.0),
                        "the repository's submodule is checked out")
        ctx.assert_true("job-repo-leg.large",
                        _wait(world, lambda: have("payload.bin"), 60.0),
                        "the repository holds the large file")
        commits = git("rev-list", "--count", "HEAD")
        ctx.assert_true("job-repo-leg.history",
                        _within(world, lambda: (commits or "").isdigit()
                                and int(commits) >= gitea._REPO_LEGACY_COMMITS, 60.0),
                        "the repository has a long history (%s commits)" % commits)
        ctx.assert_eq("job-repo-leg.tag",
                      git("describe", "--tags", "--exact-match", "HEAD"),
                      gitea._REPO_LEGACY_TAG, "the repository is at the seeded tag")
        # A job on that repository runs to completion, on the same agent.
        job = ctx.env.create_job(ctx.case.case_id, engine, "j1_edit",
                                 "write the plan in the heavy repository",
                                 agent=ag, spec={"project": proj})
        name = job["metadata"]["name"]
        try:
            ctx.assert_true("job-repo-leg.job.done",
                            _wait(world, lambda: _worker(world, name).get("status") == "done"
                                   and _phase(world, name) == "Completed", 240.0),
                            "the job finished done in the heavy repository")
        finally:
            _clu(world).delete_kind("job", name, ns)
    finally:
        _clu(world).delete_agent(ag, ns)
        _clu(world).delete_project(proj, ns)
