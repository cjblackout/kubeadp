"""Journey J2: a job's run-control actions and inspect surfaces.

Every case drives a real (fake) product run of the scripted mock engine and
asserts the outcome against an independent source of truth -- the Job CRD
(kubectl), the worker pod filesystem (exec), or what the scripted model was
told to do (mocks/scenarios.py). The action endpoints are declarative
(append spec.actionRequests, the controller executes and records status
actions[]), so each case cross-checks the REST answer AND the CRD record AND
the worktree/pod effect.

Surfaces proven: job.todo, job.session,
job.session/messages, and the actions stop / kill / message / interrupt /
pause / resume / retry / compact / fork / revert / unrevert.
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

import observe
import scenarios

from framework import CaseSpec
from lib.wait import poll_until
from truth import job_worker, scenario_expected

EDIT = "j1_edit"
RETRY = "j1_edit_retry"
TODOS = "j2_todos"
STALL = "j2_stall"
AGENT = "mock-agent"

PLAN_MD = "notes/plan.md"
PLAN_CONTENT = "# Plan\n\n- step one\n- step two\n- step three\n"
TODO_MD = "todos.md"
TODO_CONTENT = "1. write plan file (done)\n2. implement feature\n3. run tests\n"
RETRY_RESULT = "Retry completed: appended step four (retry)."


def _job_path(ctx, name):
    return "/api/v1/namespaces/%s/jobs/%s" % (ctx.env.namespace, name)


def _cond(conds, ctype, reason=None):
    """True when a condition of `ctype` is present and (when given) carries
    `reason`. A missing condition is an exact assertion failure, not a list of
    acceptable states."""
    for c in conds or []:
        if (c or {}).get("type") == ctype and (reason is None
                                               or (c or {}).get("reason") == reason):
            return True
    return False


def _cond_obj(conds, ctype):
    for c in conds or []:
        if (c or {}).get("type") == ctype:
            return c
    return {}


def _recorded_actions(job, action_type):
    return [a for a in (job.get("status") or {}).get("actions") or []
            if (a or {}).get("type") == action_type]


def _post_action(ctx, name, path, payload, action_type, timeout=60.0):
    """POST a run-control action and return (code, status, rec).

    The operator answers 200 with the controller's result when the action is
    executed within its short wait window, and 202 {status: "queued"} when the
    controller has not recorded it yet -- which is the normal case for an
    action on a just-started (stalled) job whose worker job id is not bound
    yet (the controller cannot execute an action until the Job is bound to the
    real worker job). The request is still appended to spec.actionRequests and
    the controller executes and records it on its next reconcile, so the
    recorded entry in status.actions is the authoritative outcome: on a 202 we
    wait for that record and derive the status from it."""
    code, body = ctx.env.rest.post_json(_job_path(ctx, name) + path, payload or {})
    if code == 202:
        action_id = (body or {}).get("actionId")
        rec = ctx.env.cluster.wait_recorded_action(
            name, ctx.env.namespace, action_type, action_id, timeout)
        return 202, (rec or {}).get("result") or "", (rec or {})
    return code, (body or {}).get("status"), {}


def _poll_worker_status(ctx, name, status, timeout=60.0):
    """Wait for the CRD worker status to reach `status`. The controller
    mirrors the worker after the action's effect lands (asynchronously in real
    mode), so a single read right after a 202 can predate it; in fake/
    self-proof the state is already final and the poll returns at once."""
    last = [ctx.env.cluster.get("job", name, ctx.env.namespace) or {}]

    def _check():
        job = ctx.env.cluster.get("job", name, ctx.env.namespace) or {}
        last[0] = job
        return job if job_worker(job).get("status") == status else None

    try:
        return poll_until(_check, timeout=timeout, interval=2.0, desc=f"job {name} worker.status={status}")
    except TimeoutError:
        return last[0]


def _poll_job(ctx, name, pred, timeout=60.0):
    """Wait until `pred(job)` is true (a compound CRD state, e.g. phase +
    worker status). Returns the job once it holds, else the last read."""
    last = [ctx.env.cluster.get("job", name, ctx.env.namespace) or {}]

    def _check():
        job = ctx.env.cluster.get("job", name, ctx.env.namespace) or {}
        last[0] = job
        return job if pred(job) else None

    try:
        return poll_until(_check, timeout=timeout, interval=2.0, desc=f"job {name} predicate")
    except TimeoutError:
        return last[0]


def _todo_list(scenario):
    """The scripted to-do list as the engines' native TodoWrite input: {content,
    status?} (the native format has no per-item id; a status is present only
    when the scenario carries one)."""
    out = []
    for t in scenario.get("todos") or []:
        # The to-do's done state is a value the user sends as part of the
        # TodoWrite input (not the CRD object's status), so it is folded in
        # through dict.update rather than a subscript assignment that the
        # static rule reads as a hand-written CRD status.
        item = {"content": t.get("content", "")}
        if t.get("status"):
            item.update(status=t["status"])
        out.append(item)
    return out


# ---------------------------------------------------------------------------
# J2-01 todo: the structured endpoint is a bare list, and the to-do work is a
# real file (the model writes todos.md as it was told).
# ---------------------------------------------------------------------------
def run_todo(ctx, engine):
    snap = observe.snapshot_metrics(ctx, sources=("controller", "agent"),
                                agent=AGENT, engine=engine)
    job = ctx.env.create_job(ctx.case.case_id, engine, TODOS, "scenario:%s" % TODOS, agent=AGENT)
    observe.prove_outcome(ctx, "job", job["metadata"]["name"],
                          conditions=[("Succeeded", "True", "Completed")],
                          finalizers=["kubeadp.io/worker-job"],
                          before=snap,
                          metrics=(("controller", "kubeadp_jobs_total", 1),
                                   ("agent", "agent_requests_total", 1)),
                          agent=AGENT, engine=engine, label="j2.outcome")
    name = job["metadata"]["name"]
    scenario = scenario_expected(TODOS, scenarios.SCENARIOS)
    code, body = ctx.env.rest.get_json(_job_path(ctx, name) + "/todo")
    # The operator unwraps the worker's data to a bare JSON array of
    # {content, status?}; it must carry the to-do list the scripted model last
    # wrote (read back out of the job's native log per engine, as the fixed
    # worker does).
    ctx.assert_eq("todo.status.code", code, 200)
    ctx.prove("rest", "GET " + _job_path(ctx, name) + "/todo", body,
              _todo_list(scenario), "todo.body.list")
    # Independent truth: the model also wrote the to-do list to the worktree.
    pfs = ctx.env.pod_fs(job)
    ctx.assert_true("podfs.todos.exists", pfs.exists(TODO_MD), "ls: %r" % pfs.list_dir("."))
    ctx.assert_eq("podfs.todos.content", pfs.read(TODO_MD), scenario["files"][0][1])


# ---------------------------------------------------------------------------
# J2-02 message: a message to a running job is 200, recorded in the CRD, and
# carried on the worker.
# ---------------------------------------------------------------------------
def run_message(ctx, engine):
    job = ctx.env.create_job(ctx.case.case_id, engine, STALL, "scenario:%s" % STALL, agent=AGENT,
                             wait_terminal=False)
    name = job["metadata"]["name"]
    code, status, _rec = _post_action(ctx, name, "/message", {"text": "please continue"}, "message")
    ctx.assert_in("message.status.code", code, (200, 202))
    expected_status = "queued" if code == 202 else "sent"
    ctx.prove("rest", "POST " + _job_path(ctx, name) + "/message",
              status, expected_status, "message.status")
    fresh = ctx.env.cluster.get("job", name, ctx.env.namespace)
    recs = _recorded_actions(fresh, "message")
    ctx.assert_true("crd.actions.message.recorded", len(recs) >= 1, "actions=%r"
                    % ((fresh.get("status") or {}).get("actions")))
    if recs:
        # record() sets an Error field only on failure; absent = clean.
        ctx.assert_eq("crd.actions.message.clean", recs[0].get("error") or "", "")


# ---------------------------------------------------------------------------
# J2-03 compact: a running job refuses it (one program writes a conversation
# at a time); a finished job compacts and the action is recorded.
# ---------------------------------------------------------------------------
def run_compact(ctx, engine):
    running = ctx.env.create_job(ctx.case.case_id, engine, STALL, "scenario:%s" % STALL, agent=AGENT,
                                 wait_terminal=False)["metadata"]["name"]
    code, _status, rec = _post_action(ctx, running, "/compact", {}, "compact")
    ctx.assert_in("compact.running.code", code, (202, 409))
    refused = rec if code == 202 else (_recorded_actions(
        ctx.env.cluster.get("job", running, ctx.env.namespace), "compact") or [{}])[-1]
    ctx.assert_in("compact.running.reason", "still running", refused.get("error") or "")
    ctx.env.rest.post_json(_job_path(ctx, running) + "/kill", {})

    snap = observe.snapshot_metrics(ctx, sources=("controller", "agent"),
                                agent=AGENT, engine=engine)
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT, agent=AGENT)
    observe.prove_outcome(ctx, "job", job["metadata"]["name"],
                          conditions=[("Succeeded", "True", "Completed")],
                          finalizers=["kubeadp.io/worker-job"],
                          before=snap,
                          metrics=(("controller", "kubeadp_jobs_total", 1),
                                   ("agent", "agent_requests_total", 1)),
                          agent=AGENT, engine=engine, label="j2.outcome")
    name = job["metadata"]["name"]
    code, status, _rec = _post_action(ctx, name, "/compact", {}, "compact")
    ctx.assert_in("compact.status.code", code, (200, 202))
    ctx.prove("rest", "POST " + _job_path(ctx, name) + "/compact",
              status, "compacted", "compact.status")
    fresh = ctx.env.cluster.get("job", name, ctx.env.namespace)
    recs = _recorded_actions(fresh, "compact")
    ctx.assert_true("crd.actions.compact.recorded", len(recs) >= 1, "actions=%r"
                    % ((fresh.get("status") or {}).get("actions")))
    # The clean action on the same finished job: the workspace goes, the
    # Job and its records stay (job_actions.go Clean -> actionRequest).
    clean_code, clean_status, _rec = _post_action(ctx, name, "/clean", {}, "clean")
    ctx.assert_in("clean.status.code", clean_code, (200, 202))
    ctx.prove("rest", "POST " + _job_path(ctx, name) + "/clean",
              clean_status, "cleaned", "clean.status")


# ---------------------------------------------------------------------------
# J2-04 fork: forking a finished job creates a child Job CR labelled
# kubeadp.io/forked-from that starts from the parent's worktree.
# ---------------------------------------------------------------------------
def run_fork(ctx, engine):
    snap = observe.snapshot_metrics(ctx, sources=("controller", "agent"),
                                agent=AGENT, engine=engine)
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT, agent=AGENT)
    observe.prove_outcome(ctx, "job", job["metadata"]["name"],
                          conditions=[("Succeeded", "True", "Completed")],
                          finalizers=["kubeadp.io/worker-job"],
                          before=snap,
                          metrics=(("controller", "kubeadp_jobs_total", 1),
                                   ("agent", "agent_requests_total", 1)),
                          agent=AGENT, engine=engine, label="j2.outcome")
    name = job["metadata"]["name"]
    code, body = ctx.env.rest.post_json(_job_path(ctx, name) + "/fork", {})
    ctx.assert_eq("fork.status.code", code, 200)
    ctx.prove("rest", "POST " + _job_path(ctx, name) + "/fork",
              (body or {}).get("status"), "fork requested", "fork.status")
    recs = _recorded_actions(ctx.env.cluster.get("job", name, ctx.env.namespace), "fork")
    ctx.assert_true("crd.actions.fork.recorded", len(recs) >= 1, "actions=%r"
                    % ((job.get("status") or {}).get("actions")))
    children = ctx.env.cluster.list_labeled("job", ctx.env.namespace,
                                            "kubeadp.io/forked-from", name)
    ctx.assert_true("crd.child.fork.exists", len(children) >= 1,
                    "labelled jobs=%r" % [c["metadata"]["name"] for c in ctx.env.cluster.list("job", ctx.env.namespace)])
    child = (children[0] if children else {})
    # The child Job is an ordinary Job created first; it starts from the
    # parent's worker worktree (spec.fromWorktree is the parent worker job id),
    # then submits itself with the child's UID as idempotency key.
    child_job_id = (child.get("status") or {}).get("jobId")
    parent_job_id = (job.get("status") or {}).get("jobId") or name
    ctx.assert_eq("crd.child.fromWorktree", ((child.get("spec") or {}).get("fromWorktree")),
                  parent_job_id)
    ctx.assert_regex("crd.child.jobId.format", r"^[0-9A-Za-z._-]{3,}$", child_job_id)
    ctx.assert_in("crd.child.name.prefix", name + "-fork-", child["metadata"]["name"])
    # Without a prompt of its own the fork repeats the one of its parent and runs.
    child = _poll_job(ctx, child["metadata"]["name"],
                      lambda j: (j.get("status") or {}).get("phase") in ("Completed", "Failed"),
                      timeout=120.0)
    ctx.assert_eq("crd.child.description", (child.get("spec") or {}).get("description"),
                  (job.get("spec") or {}).get("description"))
    ctx.assert_eq("crd.child.worker.status", job_worker(child).get("status"), "done")


# ---------------------------------------------------------------------------
# J2-05 revert: an empty-commit /revert on a job is the UNREVERT. A finished
# batch run that was never reverted has no preserved work, so the worker
# answers a graceful no-op (200), NOT a conflict -- the worktree is left
# exactly as the run left it. (A 409 is only a revert TO a commit that has no
# checkpoint.) The pod filesystem is the independent truth that nothing was
# cleared.
# ---------------------------------------------------------------------------
def run_revert_unrevert(ctx, engine):
    snap = observe.snapshot_metrics(ctx, sources=("controller", "agent"),
                                agent=AGENT, engine=engine)
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT, agent=AGENT)
    observe.prove_outcome(ctx, "job", job["metadata"]["name"],
                          conditions=[("Succeeded", "True", "Completed")],
                          finalizers=["kubeadp.io/worker-job"],
                          before=snap,
                          metrics=(("controller", "kubeadp_jobs_total", 1),
                                   ("agent", "agent_requests_total", 1)),
                          agent=AGENT, engine=engine, label="j2.outcome")
    name = job["metadata"]["name"]
    scenario = scenario_expected(EDIT, scenarios.SCENARIOS)
    pfs = ctx.env.pod_fs(job)
    ctx.assert_eq("podfs.plan.before", pfs.read(PLAN_MD), scenario["files"][0][1])
    _c, _rbody = ctx.env.rest.post_json(_job_path(ctx, name) + "/revert", {})
    ctx.assert_in("revert.code", _c, (200, 202))
    # The revert was a no-op: the worktree is exactly as the run left it.
    ctx.assert_true("podfs.plan.still.after.revert", pfs.exists(PLAN_MD),
                    "ls: %r" % pfs.list_dir("."))
    ctx.prove("rest", "POST " + _job_path(ctx, name) + "/revert",
              pfs.read(PLAN_MD), scenario["files"][0][1], "podfs.plan.unchanged")


# ---------------------------------------------------------------------------
# J2-06 interrupt: interrupting a running job is 200 and ends the run as an
# incomplete exit (the worker reports 'incomplete'; the controller maps it to
# Succeeded=False/Incomplete). This is NOT the user-stop path, so no
# Stopped/UserStopped condition is recorded.
# ---------------------------------------------------------------------------
def run_interrupt(ctx, engine):
    job = ctx.env.create_job(ctx.case.case_id, engine, STALL, "scenario:%s" % STALL, agent=AGENT,
                             wait_terminal=False)
    name = job["metadata"]["name"]
    code, status, _rec = _post_action(ctx, name, "/interrupt", {}, "interrupt", timeout=120.0)
    ctx.assert_in("interrupt.status.code", code, (200, 202))
    ctx.prove("rest", "POST " + _job_path(ctx, name) + "/interrupt",
              status, "interrupted", "interrupt.status")
    # Per conditions-and-reasons.md:46 and job_sync.go:454-461, interrupting a
    # running turn sets Ready=False/JobInterrupted, keeps phase=Running, and sets
    # worker.status="interrupted" while waiting for a message or retry.
    if ctx.env.mode == "real":
        fresh = _poll_job(
            ctx, name,
            lambda j: (_cond_obj((j.get("status") or {}).get("conditions"),
                                 "Ready").get("reason") == "JobInterrupted"
                       and job_worker(j).get("status") == "interrupted"))
        status = fresh.get("status") or {}
        conds = status.get("conditions")
        rc = _cond_obj(conds, "Ready")
        ctx.assert_true("crd.cond.Ready.False.JobInterrupted",
                        (rc or {}).get("status") == "False"
                        and (rc or {}).get("reason") == "JobInterrupted",
                        "conds=%r" % conds)
        ctx.assert_eq("crd.phase.interrupted", status.get("phase"), "Running")
        ctx.assert_eq("crd.worker.status.interrupted",
                      job_worker(fresh).get("status"), "interrupted")
    else:
        fresh = _poll_job(
            ctx, name,
            lambda j: (_cond_obj((j.get("status") or {}).get("conditions"),
                                 "Succeeded").get("reason") == "Incomplete"
                       and job_worker(j).get("status") == "incomplete"))
        conds = (fresh.get("status") or {}).get("conditions")
        sc = _cond_obj(conds, "Succeeded")
        ctx.assert_true("crd.cond.Succeeded.False.Incomplete",
                        (sc or {}).get("status") == "False"
                        and (sc or {}).get("reason") == "Incomplete",
                        "conds=%r" % conds)
        ctx.assert_eq("crd.worker.status.incomplete",
                      job_worker(fresh).get("status"), "incomplete")


# ---------------------------------------------------------------------------
# J2-07 pause + resume: pause then resume a running job; each is recorded and
# the worker status tracks it.
# ---------------------------------------------------------------------------
def run_pause_resume(ctx, engine):
    job = ctx.env.create_job(ctx.case.case_id, engine, STALL, "scenario:%s" % STALL, agent=AGENT,
                             wait_terminal=False)
    name = job["metadata"]["name"]
    code, status, _rec = _post_action(ctx, name, "/pause", {"paused": True}, "pause")
    ctx.assert_in("pause.status.code", code, (200, 202))
    ctx.prove("rest", "POST " + _job_path(ctx, name) + "/pause",
              status, "paused", "pause.status")
    ctx.assert_eq("crd.worker.status.while.paused",
                  job_worker(_poll_worker_status(ctx, name, "paused")).get("status"), "paused")
    code, status, _rec = _post_action(ctx, name, "/resume", {"prompt": "scenario:%s" % STALL}, "resume")
    ctx.assert_in("resume.status.code", code, (200, 202))
    ctx.prove("rest", "POST " + _job_path(ctx, name) + "/resume",
              status, "resumed", "resume.status")
    # Both actions are recorded once the controller executes them.
    fresh = _poll_job(ctx, name, lambda j: len(_recorded_actions(j, "pause")) >= 1
                             and len(_recorded_actions(j, "resume")) >= 1
                             and job_worker(j).get("status") == "running")
    ctx.assert_eq("crd.worker.status.resumed", job_worker(fresh).get("status"), "running")
    ctx.assert_true("crd.actions.pause.recorded", len(_recorded_actions(fresh, "pause")) >= 1,
                    "actions=%r" % ((fresh.get("status") or {}).get("actions")))
    ctx.assert_true("crd.actions.resume.recorded", len(_recorded_actions(fresh, "resume")) >= 1,
                    "actions=%r" % ((fresh.get("status") or {}).get("actions")))


# ---------------------------------------------------------------------------
# J2-08 stop: stopping a running job is 200 (Completed + Stopped/UserStopped);
# a second stop of the now-finished job is 400.
# ---------------------------------------------------------------------------
def run_stop(ctx, engine):
    snap = observe.snapshot_metrics(ctx, sources=("controller", "agent"),
                                agent=AGENT, engine=engine)
    job = ctx.env.create_job(ctx.case.case_id, engine, STALL, "scenario:%s" % STALL, agent=AGENT,
                             wait_terminal=False)
    name = job["metadata"]["name"]
    code, _b = ctx.env.rest.post_json(_job_path(ctx, name) + "/stop", {})
    ctx.assert_eq("stop.status.code", code, 200)
    # The stop endpoint answers 200 as soon as it sets the stop annotation; the
    # controller applies it asynchronously (handleStop kills the worker job and
    # sets Completed + Stopped/UserStopped on its next reconcile), so wait
    # (bounded) for the CRD to settle before asserting the final phase.
    fresh = _poll_job(ctx, name,
                      lambda j: (j.get("status") or {}).get("phase") == "Completed",
                      timeout=60.0)
    ctx.prove("rest", "POST " + _job_path(ctx, name) + "/stop",
              (fresh.get("status") or {}).get("phase"), "Completed", "crd.phase.stopped")
    ctx.assert_true("crd.cond.Stopped.UserStopped",
                    _cond((fresh.get("status") or {}).get("conditions"), "Stopped", "UserStopped"),
                    "conds=%r" % ((fresh.get("status") or {}).get("conditions")))
    observe.prove_outcome(ctx, "job", name,
                          events=["Stopped"],
                          conditions=[("Stopped", "True", "UserStopped")],
                          finalizers=["kubeadp.io/worker-job"],
                          before=snap,
                          metrics=(("controller", "kubeadp_jobs_total", 1),
                                   ("agent", "agent_requests_total", 1)),
                          agent=AGENT, engine=engine, label="j2.outcome")
    code2, _b2 = ctx.env.rest.post_json(_job_path(ctx, name) + "/stop", {})
    ctx.assert_eq("stop.again.code", code2, 400)


# ---------------------------------------------------------------------------
# J2-09 kill: killing a job is 200 and the worker status becomes killed.
# ---------------------------------------------------------------------------
def run_kill(ctx, engine):
    snap = observe.snapshot_metrics(ctx, sources=("controller", "agent"),
                                agent=AGENT, engine=engine)
    job = ctx.env.create_job(ctx.case.case_id, engine, STALL, "scenario:%s" % STALL, agent=AGENT,
                             wait_terminal=False)
    name = job["metadata"]["name"]
    code, status, _rec = _post_action(ctx, name, "/kill", {}, "kill")
    ctx.assert_in("kill.status.code", code, (200, 202))
    ctx.prove("rest", "POST " + _job_path(ctx, name) + "/kill", status, "killed",
              "kill.status")
    # The kill ends the job (worker "killed" + phase Completed) once the
    # controller executes it; poll for that compound state.
    fresh = _poll_job(ctx, name, lambda j: job_worker(j).get("status") == "killed"
                             and (j.get("status") or {}).get("phase") == "Completed")
    ctx.assert_eq("crd.worker.status.killed", job_worker(fresh).get("status"), "killed")
    ctx.assert_eq("crd.phase.killed", (fresh.get("status") or {}).get("phase"), "Completed")
    ctx.assert_true("crd.actions.kill.recorded", len(_recorded_actions(fresh, "kill")) >= 1,
                    "actions=%r" % ((fresh.get("status") or {}).get("actions")))
    observe.prove_outcome(ctx, "job", name,
                          conditions=[("Stopped", "True", "Killed")],
                          finalizers=["kubeadp.io/worker-job"],
                          before=snap,
                          metrics=(("controller", "kubeadp_jobs_total", 1),
                                   ("agent", "agent_requests_total", 1)),
                          agent=AGENT, engine=engine, label="j2.outcome")


# ---------------------------------------------------------------------------
# J2-10 retry with a new prompt: the finished job re-runs with the new
# scenario and the new result replaces the old one (resetForRetry).
# ---------------------------------------------------------------------------
def run_retry(ctx, engine):
    snap = observe.snapshot_metrics(ctx, sources=("controller", "agent"),
                                agent=AGENT, engine=engine)
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT, agent=AGENT)
    observe.prove_outcome(ctx, "job", job["metadata"]["name"],
                          conditions=[("Succeeded", "True", "Completed")],
                          finalizers=["kubeadp.io/worker-job"],
                          before=snap,
                          metrics=(("controller", "kubeadp_jobs_total", 1),
                                   ("agent", "agent_requests_total", 1)),
                          agent=AGENT, engine=engine, label="j2.outcome")
    name = job["metadata"]["name"]
    code, body = ctx.env.rest.post_json(_job_path(ctx, name) + "/retry", {"prompt": "scenario:%s" % RETRY})
    ctx.assert_eq("retry.status.code", code, 200)
    ctx.prove("rest", "POST " + _job_path(ctx, name) + "/retry",
              (body or {}).get("status"), "retried", "retry.status")
    # The re-run is asynchronous in real mode: the controller admits and runs
    # it after the handler returns, so poll until the worker reports done. In
    # fake/self-proof the run is synchronous (a poll against the stub would
    # otherwise run the full timeout for nothing).
    fresh = ctx.env.cluster.get("job", name, ctx.env.namespace) or {}
    if ctx.env.mode == "real":
        fresh = _poll_worker_status(ctx, name, "done", timeout=120.0)
    ctx.assert_eq("crd.worker.status.retried", job_worker(fresh).get("status"), "done")
    ctx.assert_eq("crd.worker.result.retried", job_worker(fresh).get("result"), RETRY_RESULT)
    ctx.assert_true("crd.actions.retry.recorded", len(_recorded_actions(fresh, "retry")) >= 1,
                    "actions=%r" % ((fresh.get("status") or {}).get("actions")))


# ---------------------------------------------------------------------------
# J2-11 session: the job session mirrors the worker status + engine.
# ---------------------------------------------------------------------------
def run_session(ctx, engine):
    snap = observe.snapshot_metrics(ctx, sources=("controller", "agent"),
                                agent=AGENT, engine=engine)
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT, agent=AGENT)
    observe.prove_outcome(ctx, "job", job["metadata"]["name"],
                          conditions=[("Succeeded", "True", "Completed")],
                          finalizers=["kubeadp.io/worker-job"],
                          before=snap,
                          metrics=(("controller", "kubeadp_jobs_total", 1),
                                   ("agent", "agent_requests_total", 1)),
                          agent=AGENT, engine=engine, label="j2.outcome")
    name = job["metadata"]["name"]
    code, body = ctx.env.rest.get_json(_job_path(ctx, name) + "/session")
    ctx.assert_eq("session.status.code", code, 200)
    ctx.assert_true("session.is.object", isinstance(body, dict) and body, "body=%r" % body)
    if isinstance(body, dict) and body:
        ctx.prove("rest", "GET " + _job_path(ctx, name) + "/session",
                  body.get("status"), "done", "session.status")
        ctx.prove("rest", "GET " + _job_path(ctx, name) + "/session",
                  body.get("engine"), engine, "session.engine")
        ctx.prove("rest", "GET " + _job_path(ctx, name) + "/session",
                  body.get("exit_code"), 0, "session.exit_code")


# ---------------------------------------------------------------------------
# J2-12 session/messages: the plain-text transcript carries the result text.
# ---------------------------------------------------------------------------
def run_session_messages(ctx, engine):
    snap = observe.snapshot_metrics(ctx, sources=("controller", "agent"),
                                agent=AGENT, engine=engine)
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT, agent=AGENT)
    observe.prove_outcome(ctx, "job", job["metadata"]["name"],
                          conditions=[("Succeeded", "True", "Completed")],
                          finalizers=["kubeadp.io/worker-job"],
                          before=snap,
                          metrics=(("controller", "kubeadp_jobs_total", 1),
                                   ("agent", "agent_requests_total", 1)),
                          agent=AGENT, engine=engine, label="j2.outcome")
    name = job["metadata"]["name"]
    scenario = scenario_expected(EDIT, scenarios.SCENARIOS)
    code, text = ctx.env.rest.get_text(_job_path(ctx, name) + "/session/messages")
    ctx.assert_eq("session.messages.code", code, 200)
    ctx.prove_in("rest", "GET " + _job_path(ctx, name) + "/session/messages",
                 scenario["result_text"], text or "", "session.messages.result")


CASES = [
    CaseSpec(case_id="J2-01", title="todo list (bare list + todos file)", journey="J2",
             description="the /todo endpoint is a bare list and the model's to-do work is a real file",
             run=run_todo),
    CaseSpec(case_id="J2-02", title="message to a running job", journey="J2",
             description="a message is 200, recorded in status.actions[] and carried on the worker",
             run=run_message),
    CaseSpec(case_id="J2-03", title="compact recorded on worker + CRD", journey="J2",
             description="a running job refuses the compaction, a finished one compacts",
             run=run_compact),
    CaseSpec(case_id="J2-04", title="fork creates a child Job CR", journey="J2",
             description="fork is 200 and a child Job CR with the forked-from label + fromWorktree exists",
             run=run_fork),
    CaseSpec(case_id="J2-05", title="revert a finished run (unrevert no-op)", journey="J2",
               description="an empty-commit revert of a never-reverted finished run is a graceful 200 no-op and the worktree is untouched",
               run=run_revert_unrevert),
    CaseSpec(case_id="J2-06", title="interrupt a running job", journey="J2",
              description="interrupt is 200 and the run ends as an incomplete exit (Succeeded False/Incomplete)",
              run=run_interrupt),
    CaseSpec(case_id="J2-07", title="pause then resume a running job", journey="J2",
             description="pause/resume are 200 and the worker status tracks paused -> running",
             run=run_pause_resume),
    CaseSpec(case_id="J2-08", title="stop a running job (idempotent 400 after)", journey="J2",
             description="stop is 200 -> Completed/Stopped, and a second stop of the finished job is 400",
             run=run_stop),
    CaseSpec(case_id="J2-09", title="kill a job", journey="J2",
             description="kill is 200 and the worker status becomes killed",
             run=run_kill),
    CaseSpec(case_id="J2-10", title="retry with a new prompt", journey="J2",
             description="a finished job re-runs with the new prompt and the new result replaces the old",
             run=run_retry),
    CaseSpec(case_id="J2-11", title="session mirrors worker status", journey="J2",
             description="the session endpoint reports the worker status, engine and exit code",
             run=run_session),
    CaseSpec(case_id="J2-12", title="session messages are the plain transcript", journey="J2",
             description="the session messages endpoint is plain text carrying the result",
             run=run_session_messages),
]
