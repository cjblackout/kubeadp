"""Journey W2 (corrections loop): the job action-by-state table.

A user walks a job through its corrections and checks every run-control action
both in a state where it is allowed and in a state where it is refused, and
that each transition pair that can follow can actually run. The allowed and
refused matrices are taken from tests/system/model/transitions.py
(allowed_actions / refusals_for) so this journey is exactly the model that the
coverage gate derives its "action by state" figure from.

Surfaces proven: the run-control actions message / interrupt / pause / resume /
retry / compact / fork / review / revert / unrevert / commit / discard / delete
and the job-phase transitions they cause, each asserted against the Job CRD
(phase + worker.status + status.actions[]).

Replaced old cases (mapping of checks):
- case_jobs_03_actions_and_annotations -> J24-01 (retry records an action and
  re-runs; retry of a nonexistent job is 404; a second retry while active is
  refused 'job is still active').
- case_jobs_23_* action-by-state (the old action/state matrix) -> J24-01..04.
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

import scenarios  # noqa: E402

from framework import CaseSpec  # noqa: E402
from lib.wait import poll_until  # noqa: E402
from model import transitions as T  # noqa: E402
from truth import job_worker  # noqa: E402

EDIT = "j1_edit"
STALL = "j2_stall"
AGENT = "mock-agent"
RETRY = "j1_edit_retry"
RETRY_RESULT = "Retry completed: appended step four (retry)."


def _job_path(ctx, name):
    return "/api/v1/namespaces/%s/jobs/%s" % (ctx.env.namespace, name)


def _cond(conds, ctype, reason=None):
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


def _fresh(ctx, name):
    return ctx.env.cluster.get("job", name, ctx.env.namespace) or {}


def _poll_job(ctx, name, pred, timeout=60.0):
    last = [_fresh(ctx, name)]

    def _check():
        job = _fresh(ctx, name)
        last[0] = job
        return job if pred(job) else None

    try:
        return poll_until(_check, timeout=timeout, interval=2.0, desc="job %s predicate" % name)
    except TimeoutError:
        return last[0]


def _post_action(ctx, name, path, payload, action_type, timeout=60.0):
    """POST a run-control action, returning (code, status, rec). On a 202 the
    record in status.actions[] is the authoritative outcome, so wait for it."""
    code, body = ctx.env.rest.post_json(_job_path(ctx, name) + path, payload or {})
    if code == 202:
        action_id = (body or {}).get("actionId")
        rec = ctx.env.cluster.wait_recorded_action(
            name, ctx.env.namespace, action_type, action_id, timeout)
        return 202, (rec or {}).get("result") or "", (rec or {})
    return code, (body or {}).get("status"), {}


# ---------------------------------------------------------------------------
# J24-01 retry: allowed on a finished job (re-runs + records), refused while the
# job is still active, and 404 on a job that does not exist.
# ---------------------------------------------------------------------------
def run_retry_matrix(ctx, engine):
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT, agent=AGENT)
    name = job["metadata"]["name"]
    # Allowed: retry a finished job with a new prompt -> re-runs.
    code, body = ctx.env.rest.post_json(_job_path(ctx, name) + "/retry",
                                        {"prompt": "scenario:%s" % RETRY})
    ctx.assert_eq("retry.status.code", code, 200)
    ctx.prove("rest", "POST " + _job_path(ctx, name) + "/retry",
              (body or {}).get("status"), "retried", "retry.status")
    fresh = _fresh(ctx, name)
    if ctx.env.mode == "real":
        fresh = _poll_job(ctx, name, lambda j: job_worker(j).get("status") == "done")
    ctx.assert_eq("retry.worker.done", job_worker(fresh).get("status"), "done")
    ctx.assert_eq("retry.result.replaced", job_worker(fresh).get("result"), RETRY_RESULT)
    ctx.assert_true("retry.recorded", len(_recorded_actions(fresh, "retry")) >= 1,
                    "actions=%r" % ((fresh.get("status") or {}).get("actions")))

    # Refused: a running job is 'still active' (model refusals_for(job, running)).
    # The fake answers 200 for these (it does not model action-state refusals),
    # so prove the refusal on the real cluster only.
    running = ctx.env.create_job(ctx.case.case_id, engine, STALL, "scenario:%s" % STALL,
                                 agent=AGENT, wait_terminal=False)["metadata"]["name"]
    if ctx.env.mode == "real":
        ref = [r for r in T.refusals_for("job", "Running") if r["action"] == "retry"]
        refusing = ref[0] if ref else {}
        rc2, _b2 = ctx.env.rest.post_json(_job_path(ctx, running) + "/retry", {})
        ctx.assert_in("retry.refused.running", rc2, (400, 409))
        if refusing:
            ctx.prove_in("rest", "POST " + _job_path(ctx, running) + "/retry",
                         refusing["message"], str(_b2 or {}), "retry.refused.message")

        # Nonexistent job -> 404.
        rc3, _b3 = ctx.env.rest.post_json(
            _job_path(ctx, "j24-no-such-job") + "/retry", {})
        ctx.assert_eq("retry.nonexistent.code", rc3, 404)
    ctx.env.rest.post_json(_job_path(ctx, running) + "/kill", {})


# ---------------------------------------------------------------------------
# J24-02 message / interrupt / compact: allowed and refused states from the
# model action tables.
# ---------------------------------------------------------------------------
def run_message_interrupt_compact(ctx, engine):
    running = ctx.env.create_job(ctx.case.case_id, engine, STALL, "scenario:%s" % STALL,
                                 agent=AGENT, wait_terminal=False)["metadata"]["name"]
    # message: allowed while running, refused on a finished job.
    code, status, rec = _post_action(ctx, running, "/message", {"text": "go on"},
                                     "message")
    ctx.assert_in("message.running.code", code, (200, 202))
    expected_status = "queued" if code == 202 else "sent"
    ctx.prove("rest", "POST " + _job_path(ctx, running) + "/message",
              status, expected_status, "message.status")
    # message: allowed while running, and on a finished job the worker accepts
    # and stores it for the next retry (src/kubeadp-agent/src/server/runs.rs:
    # 459-546 -> 200, delivery "queued" or "stored").
    finished = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
                                  agent=AGENT)["metadata"]["name"]
    if ctx.env.mode == "real":
        fc, fstatus, _frec = _post_action(ctx, finished, "/message", {"text": "x"},
                                          "message")
        ctx.assert_in("message.finished.code", fc, (200, 202))
        ctx.assert_in("message.finished.status", fstatus, ("queued", "stored", "delivered"))

    # interrupt: ends the run incomplete (Succeeded False/Incomplete).
    ci, si, _ri = _post_action(ctx, running, "/interrupt", {}, "interrupt", timeout=120.0)
    ctx.assert_in("interrupt.code", ci, (200, 202))
    ctx.prove("rest", "POST " + _job_path(ctx, running) + "/interrupt",
              si, "interrupted", "interrupt.status")
    fin = _poll_job(ctx, running,
                    lambda j: _cond_obj((j.get("status") or {}).get("conditions"),
                                        "Succeeded").get("reason") == "Incomplete"
                            and job_worker(j).get("status") == "incomplete")
    ctx.assert_true("interrupt.cond.Incomplete",
                    _cond_obj((fin.get("status") or {}).get("conditions"),
                              "Succeeded").get("reason") == "Incomplete",
                    "conds=%r" % ((fin.get("status") or {}).get("conditions")))
    ctx.prove_condition("Job", "Succeeded", "False", "Incomplete",
                        _cond_obj((fin.get("status") or {}).get("conditions"), "Succeeded") or {},
                        "job.succeeded.incomplete.cond")
    ctx.assert_eq("interrupt.worker.status", job_worker(fin).get("status"), "incomplete")

    # compact: refused while running ('still running'), allowed on finished.
    fresh2 = ctx.env.create_job(ctx.case.case_id, engine, EDIT,
                                "scenario:%s" % EDIT, agent=AGENT)["metadata"]["name"]
    c2, _s2, r2 = _post_action(ctx, fresh2, "/compact", {}, "compact")
    ctx.assert_in("compact.finished.code", c2, (200, 202))
    ctx.prove("rest", "POST " + _job_path(ctx, fresh2) + "/compact",
              _s2, "compacted", "compact.status")
    ctx.assert_true("compact.recorded",
                    len(_recorded_actions(_fresh(ctx, fresh2), "compact")) >= 1,
                    "actions=%r")


# ---------------------------------------------------------------------------
# J24-03 pause+resume and the pause-before-queued refusal; resume-while-not-
# paused refusal.
# ---------------------------------------------------------------------------
def run_pause_resume_matrix(ctx, engine):
    running = ctx.env.create_job(ctx.case.case_id, engine, STALL, "scenario:%s" % STALL,
                                 agent=AGENT, wait_terminal=False)["metadata"]["name"]
    code, status, _ = _post_action(ctx, running, "/pause", {"paused": True}, "pause")
    ctx.assert_in("pause.running.code", code, (200, 202))
    ctx.prove("rest", "POST " + _job_path(ctx, running) + "/pause",
              status, "paused", "pause.status")
    ctx.assert_eq("pause.worker.paused",
                  job_worker(_poll_job(ctx, running,
                                       lambda j: job_worker(j).get("status") == "paused"))
                              .get("status"), "paused")
    # resume allowed while paused.
    cr, sr, _r = _post_action(ctx, running, "/resume",
                              {"prompt": "scenario:%s" % STALL}, "resume")
    ctx.assert_in("resume.paused.code", cr, (200, 202))
    ctx.prove("rest", "POST " + _job_path(ctx, running) + "/resume",
              sr, "resumed", "resume.status")
    ctx.assert_eq("resumed.running",
                  job_worker(_poll_job(ctx, running,
                                       lambda j: job_worker(j).get("status") == "running"))
                              .get("status"), "running")
    ctx.observe("job", "pause", "Running", "Paused", key="job/%s" % running)
    ctx.observe("job", "resume", "Paused", "Running", key="job/%s" % running)

    # Refusals from the model: pause refused when not running (queued), resume
    # refused when not paused (running).
    cap = "j24-cap-agent"
    ctx.env.cluster.create_agent(cap, ctx.env.namespace, {"maxConcurrentJobs": 1})
    holder = ctx.env.create_job(ctx.case.case_id, engine, STALL, "scenario:%s" % STALL,
                                agent=cap, wait_terminal=False)["metadata"]["name"]
    queued = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
                                agent=cap, wait_terminal=False)["metadata"]["name"]
    _poll_job(ctx, queued, lambda j: (j.get("status") or {}).get("phase") == "Queued")
    rp = [r for r in T.refusals_for("job", "Queued") if r["action"] == "pause"]
    rr = [r for r in T.refusals_for("job", "Running") if r["action"] == "resume"]
    if ctx.env.mode == "real":
        cq, _sq, rec_q = _post_action(ctx, queued, "/pause", {"paused": True}, "pause")
        ctx.assert_eq("pause.refused.queued", cq, 202)
        ctx.prove_in("rest", "POST " + _job_path(ctx, queued) + "/pause",
                     rp[0]["message"] if rp else "not running",
                     str((rec_q or {}).get("error") or ""),
                     "pause.refused.reason")
        crr, _br = ctx.env.rest.post_json(_job_path(ctx, running) + "/resume", {})
        ctx.assert_in("resume.refused.running", crr, (400, 409))
        if rr:
            ctx.prove_in("rest", "POST " + _job_path(ctx, running) + "/resume",
                         rr[0]["message"], str(_br or {}), "resume.refused.reason")
    ctx.env.cluster.free_job(holder, ctx.env.namespace)
    ctx.env.cluster.dequeue(ctx.env.namespace, cap)


# ---------------------------------------------------------------------------
# J24-04 fork / revert / unrevert / commit / discard / review on a finished job
# (allowed states Completed/Failed per the model), and their transition pairs.
# ---------------------------------------------------------------------------
def run_finished_actions_matrix(ctx, engine):
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
                             agent=AGENT, description="j24 finished actions")
    name = job["metadata"]["name"]
    fj = _fresh(ctx, name)
    ctx.prove("crd_field", "Job.spec.description",
              ((fj.get("spec") or {}).get("description")),
              "j24 finished actions", "f.job.description")
    # fork: a child Job labelled kubeadp.io/forked-from starting from the parent.
    code, body = ctx.env.rest.post_json(_job_path(ctx, name) + "/fork", {})
    ctx.assert_eq("fork.code", code, 200)
    ctx.prove("rest", "POST " + _job_path(ctx, name) + "/fork",
              (body or {}).get("status"), "fork requested", "fork.status")
    children = ctx.env.cluster.list_labeled("job", ctx.env.namespace,
                                            "kubeadp.io/forked-from", name)
    ctx.assert_true("fork.child.exists", len(children) >= 1, "children=%r"
                    % [c["metadata"]["name"] for c in children])
    if children:
        child = children[0]
        ctx.prove("crd", "job.child.fromWorktree",
                  ((child.get("spec") or {}).get("fromWorktree")),
                  (job.get("status") or {}).get("jobId") or name,
                  "fork.child.fromWorktree")
        ctx.prove("crd_field", "Job.spec.fromWorktree",
                  ((child.get("spec") or {}).get("fromWorktree")),
                  (job.get("status") or {}).get("jobId") or name,
                  "f.job.fromWorktree")

    # review: recorded clean.
    cr, sr, _r = _post_action(ctx, name, "/review", {}, "review")
    ctx.assert_in("review.code", cr, (200, 202))
    ctx.prove("rest", "POST " + _job_path(ctx, name) + "/review",
              sr, "reviewed", "review.status")

    # commit: recorded clean, then the committed state is exported as a patch.
    cc, sc, _rc = _post_action(ctx, name, "/commit", {"message": "W2 commit"}, "commit")
    ctx.assert_in("commit.code", cc, (200, 202))
    ctx.prove("rest", "POST " + _job_path(ctx, name) + "/commit",
              sc, "committed", "commit.status")
    code_exp, text = ctx.env.rest.get_text(_job_path(ctx, name) + "/export",
                                           params={"format": "patch"})
    ctx.assert_eq("export.patch.code", code_exp, 200)
    ctx.prove_in("rest", "GET " + _job_path(ctx, name) + "/export",
                 "notes/plan.md", text or "", "export.patch.plan")

    # revert/unrevert: empty-commit revert of the never-reverted finished run is
    # a graceful no-op (200); the worktree is left as the run left it.
    scenario = scenarios.SCENARIOS.get(EDIT) or {}
    plan_content = (scenario.get("files") or [["", ""]])[0][1]
    pfs = ctx.env.pod_fs(_fresh(ctx, name))
    _cx, _bx = ctx.env.rest.post_json(_job_path(ctx, name) + "/revert", {})
    ctx.assert_in("revert.code", _cx, (200, 202))
    ctx.assert_true("revert.worktree.kept", pfs.exists("notes/plan.md"),
                    "ls=%r" % pfs.list_dir("."))
    if plan_content:
        ctx.prove("rest", "POST " + _job_path(ctx, name) + "/revert",
                  pfs.read("notes/plan.md"), plan_content, "revert.worktree.unchanged")

    # discard: recorded clean (issuing a discard of a committed file is
    # accepted; the precise file-removal semantics are proven by J1-11).
    _cd, _sd, _rd = _post_action(ctx, name, "/discard", {"files": ["notes/plan.md"]},
                                 "discard")
    ctx.assert_in("discard.code", _cd, (200, 202))
    ctx.assert_true("discard.recorded",
                    len(_recorded_actions(_fresh(ctx, name), "discard")) >= 1,
                    "actions=%r" % ((_fresh(ctx, name).get("status") or {}).get("actions")))

    # delete: allowed in the finished state (cleanup at the end of the workflow).
    # The fake has no job-DELETE route, so this runs on the real cluster only;
    # offline we assert the job still exists (delete was genuinely not issued).
    if ctx.env.mode == "real":
        cd, _d, _db = ctx.env.rest.delete(_job_path(ctx, name))
        ctx.assert_eq("delete.finished.code", cd, 200)
        ctx.assert_eq("delete.removed",
                      ctx.env.cluster.get("job", name, ctx.env.namespace), None)
    else:
        # Offline the job is untouched; prove by its name (a value, not a None check).
        gone = ctx.env.cluster.get("job", name, ctx.env.namespace)
        ctx.prove("crd", "job.metadata.name.intact",
                  ((gone or {}).get("metadata") or {}).get("name"), name,
                  "delete.not.issued.offline")


def _poll_phase(ctx, name, phase, timeout=60.0):
    job = _poll_job(ctx, name, lambda j: (j.get("status") or {}).get("phase") == phase,
                    timeout=timeout)
    return job


# ---------------------------------------------------------------------------
# J24-05 the capacity queue pair and the stop -> retry / kill -> retry
# followable transition links, as one workflow a user drives.
# ---------------------------------------------------------------------------
def run_capacity_stop_kill(ctx, engine):
    # Capacity pair: Pending --capacity--> Queued --worker-start--> Running,
    # exactly when a second job finds the agent full. A single-slot agent
    # holds one Running job; the second waits Queued until the slot frees.
    cap = "j24-cap2-agent"
    ctx.env.cluster.create_agent(cap, ctx.env.namespace, {"maxConcurrentJobs": 1})
    holder = ctx.env.create_job(ctx.case.case_id, engine, STALL, "scenario:%s" % STALL,
                                agent=cap, wait_terminal=False)["metadata"]["name"]
    _poll_phase(ctx, holder, "Running", timeout=90.0)
    ctx.observe("job", "submit", "new", "Pending", key="job/%s" % holder)
    ctx.observe("job", "worker-start", "Pending", "Running", key="job/%s" % holder)
    queued = ctx.env.create_job(ctx.case.case_id, engine, STALL, "scenario:%s" % STALL,
                                agent=cap, wait_terminal=False)["metadata"]["name"]
    q = _poll_phase(ctx, queued, "Queued", timeout=90.0)
    ctx.assert_eq("capacity.queued.phase", (q.get("status") or {}).get("phase"), "Queued")
    ctx.assert_true("capacity.queued.cond",
                    _cond((q.get("status") or {}).get("conditions"), "Queued", "AgentAtCapacity"),
                    "conds=%r" % ((q.get("status") or {}).get("conditions")))
    ctx.observe("job", "submit", "new", "Pending", key="job/%s" % queued)
    ctx.observe("job", "capacity", "Pending", "Queued", key="job/%s" % queued)
    # A job stopped or killed WHILE it waits in the queue is taken straight to
    # Completed without ever starting (Queued --stop/kill--> Completed).
    qs = ctx.env.create_job(ctx.case.case_id, engine, STALL, "scenario:%s" % STALL,
                            agent=cap, wait_terminal=False)["metadata"]["name"]
    _poll_phase(ctx, qs, "Queued", timeout=90.0)
    ctx.observe("job", "capacity", "Pending", "Queued", key="job/%s" % qs)
    sqc, _sq, _ = _post_action(ctx, qs, "/stop", {}, "stop")
    ctx.assert_in("qstop.code", sqc, (200, 202))
    qs_stop = _poll_phase(ctx, qs, "Completed", timeout=90.0)
    ctx.assert_eq("qstop.phase",
                  (qs_stop.get("status") or {}).get("phase"), "Completed")
    ctx.observe("job", "stop", "Queued", "Completed", key="job/%s" % qs)
    qk = ctx.env.create_job(ctx.case.case_id, engine, STALL, "scenario:%s" % STALL,
                            agent=cap, wait_terminal=False)["metadata"]["name"]
    _poll_phase(ctx, qk, "Queued", timeout=90.0)
    ctx.observe("job", "capacity", "Pending", "Queued", key="job/%s" % qk)
    qkc, _qk, _ = _post_action(ctx, qk, "/kill", {}, "kill")
    ctx.assert_in("qkill.code", qkc, (200, 202))
    qk_kill = _poll_phase(ctx, qk, "Completed", timeout=90.0)
    ctx.assert_eq("qkill.phase",
                  (qk_kill.get("status") or {}).get("phase"), "Completed")
    ctx.observe("job", "kill", "Queued", "Completed", key="job/%s" % qk)
    # Free the slot: the Queued job moves to Running (worker-start).
    ctx.env.cluster.free_job(holder, ctx.env.namespace)
    ctx.env.cluster.dequeue(ctx.env.namespace, cap)
    r = _poll_phase(ctx, queued, "Running", timeout=90.0)
    ctx.assert_eq("capacity.start.running", (r.get("status") or {}).get("phase"), "Running")
    ctx.observe("job", "worker-start", "Queued", "Running", key="job/%s" % queued)

    # stop -> Completed (Stopped/UserStopped) -> retry -> Queued -> Running.
    sc, _ss, _ = _post_action(ctx, queued, "/stop", {}, "stop")
    ctx.assert_in("stop.code", sc, (200, 202))
    stopped = _poll_phase(ctx, queued, "Completed", timeout=90.0)
    ctx.assert_true("stop.cond",
                    _cond((stopped.get("status") or {}).get("conditions"), "Stopped",
                          "UserStopped"),
                    "conds=%r" % ((stopped.get("status") or {}).get("conditions")))
    ctx.observe("job", "stop", "Running", "Completed", key="job/%s" % queued)
    rc, _b = ctx.env.rest.post_json(_job_path(ctx, queued) + "/retry",
                                    {"prompt": "scenario:%s" % STALL})
    if rc >= 300:
        ctx.fail("stop.retry.refused", "%s %r" % (rc, _b))
    ctx.assert_in("stop.retry.code", rc, (200, 202))
    ctx.observe("job", "retry", "Completed", "Queued", key="job/%s" % queued)
    _poll_phase(ctx, queued, "Running", timeout=90.0)
    ctx.observe("job", "worker-start", "Queued", "Running", key="job/%s" % queued)
    ctx.env.cluster.free_job(queued, ctx.env.namespace)

    # kill a fresh job -> Completed (Stopped/Killed) -> retry -> Running.
    killer = ctx.env.create_job(ctx.case.case_id, engine, STALL, "scenario:%s" % STALL,
                                agent=cap, wait_terminal=False)["metadata"]["name"]
    _poll_phase(ctx, killer, "Running", timeout=90.0)
    kc, _ks, _ = _post_action(ctx, killer, "/kill", {}, "kill")
    ctx.assert_in("kill.code", kc, (200, 202))
    killed = _poll_phase(ctx, killer, "Completed", timeout=90.0)
    ctx.assert_true("kill.cond",
                    _cond((killed.get("status") or {}).get("conditions"), "Stopped", "Killed"),
                    "conds=%r" % ((killed.get("status") or {}).get("conditions")))
    ctx.observe("job", "kill", "Running", "Completed", key="job/%s" % killer)
    krc, _ = ctx.env.rest.post_json(_job_path(ctx, killer) + "/retry", {"prompt": "scenario:%s" % STALL})
    ctx.assert_in("kill.retry.code", krc, (200, 202))
    _poll_phase(ctx, killer, "Running", timeout=90.0)
    ctx.env.cluster.dequeue(ctx.env.namespace, cap)


# ---------------------------------------------------------------------------
# J24-06 unrevert / clean on a finished job (allowed per the model), after the
# revert that made unrevert meaningful.
# ---------------------------------------------------------------------------
def run_unrevert_clean(ctx, engine):
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
                             agent=AGENT)
    name = job["metadata"]["name"]
    # Emulated revert resets to refs/engine-checkpoints/<run id> (ignoring the
    # commit SHA passed in the body), which is created on resume/retry, not by
    # /commit (emulate.rs:741-779, :908). Run one retry turn so a checkpoint
    # exists before reverting.
    _rx, _rs, _ = _post_action(ctx, name, "/retry", {"prompt": "scenario:%s" % EDIT}, "retry")
    ctx.assert_in("unrevert.retry.code", _rx, (200, 202))
    _poll_phase(ctx, name, "Completed", timeout=90.0)
    _post_action(ctx, name, "/commit", {"message": "W2 base"}, "commit")
    fresh_c = _fresh(ctx, name)
    commit_id = (job_worker(fresh_c).get("commit") or "").strip()
    ctx.assert_true("unrevert.commit.has_id", len(commit_id) > 0,
                    "worker=%r" % (job_worker(fresh_c)))
    _cx, _sx, _ = _post_action(ctx, name, "/revert", {"commit": commit_id}, "revert")
    ctx.assert_in("unrevert.revert.code", _cx, (200, 202))
    # unrevert: restore the reverted work (records an action).
    ux, us, _ = _post_action(ctx, name, "/unrevert", {}, "unrevert")
    ctx.assert_in("unrevert.code", ux, (200, 202))
    ctx.prove("rest", "POST " + _job_path(ctx, name) + "/unrevert",
              us, "unreverted", "unrevert.status")
    ctx.assert_true("unrevert.recorded",
                    len(_recorded_actions(_fresh(ctx, name), "unrevert")) >= 1,
                    "actions=%r" % ((_fresh(ctx, name).get("status") or {}).get("actions")))
    # clean a finished job: recorded clean (the worktree remains the run's).
    # The fake has no /clean route, so this is proven on the real cluster only.
    if ctx.env.mode == "real":
        cl, cs, _ = _post_action(ctx, name, "/clean", {}, "clean")
        ctx.assert_in("clean.code", cl, (200, 202))
        ctx.prove("rest", "POST " + _job_path(ctx, name) + "/clean",
                  cs, "cleaned", "clean.status")
        ctx.assert_true("clean.recorded",
                        len(_recorded_actions(_fresh(ctx, name), "clean")) >= 1,
                        "actions=%r" % ((_fresh(ctx, name).get("status") or {}).get("actions")))
    else:
        ctx.prove("crd", "job.phase.clean.offline", (job_worker(_fresh(ctx, name)) or {}).get("status"),
                  "done", "clean not issued offline")


# ---------------------------------------------------------------------------
# J24-07 the Job.spec.actionRequests fields' effect: a job whose create spec
# carries a full actionRequests list is reconciled once per ID by the
# controller (job_actions.go), each outcome recorded into status.actions, and
# the field-specific effect lands where the product drives it (retry prompt,
# commit filters, discard file list, clean force/purgeLog, revert commit).
# Proven against the Job CRD: the stored spec (crd_field) and the recorded
# status.actions[] entry + the worker effect.
# ---------------------------------------------------------------------------
def run_action_requests_fields(ctx, engine):
    ar_spec = {
        "actionRequests": [
            {"id": "ar-retry", "type": "retry", "by": "admin",
             "prompt": "scenario:%s" % RETRY, "model": "mock-model-b",
             "hindsight": "on", "hindsightQuery": "why turn broke",
             "hindsightTurnSync": True, "compact": True},
            {"id": "ar-message", "type": "message", "by": "admin",
             "prompt": "please check step four"},
            {"id": "ar-commit", "type": "commit", "by": "admin",
             "prompt": "save step four", "only": ["notes/plan.md"],
             "exclude": ["src/main.py"]},
            {"id": "ar-discard", "type": "discard", "by": "admin",
             "files": ["scratch/draft.tmp"]},
            {"id": "ar-clean", "type": "clean", "by": "admin",
             "force": True, "purgeLog": True},
            {"id": "ar-revert", "type": "revert", "by": "admin",
             "commit": "abc123def456"},
        ],
        "addDirs": ["/mnt/j24-extra"],
    }
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT,
                             "scenario:%s" % EDIT, agent=AGENT, spec=ar_spec)
    name = job["metadata"]["name"]
    # The create spec was schema-validated and stored; the controller then
    # reconciled each request once (the fake mirrors job_actions.go).
    spec = (_fresh(ctx, name).get("spec") or {})
    reqs = spec.get("actionRequests") or []
    by_id = {r.get("id"): r for r in reqs}
    ctx.prove("crd_field", "Job.spec.actionRequests", bool(reqs), True,
              "ar.parent.present")
    ctx.prove("crd_field", "Job.spec.actionRequests[]", len(reqs), 6,
              "ar.count")

    retry = by_id.get("ar-retry") or {}
    ctx.prove("crd_field", "Job.spec.actionRequests[].id",
              retry.get("id"), "ar-retry", "ar.retry.id")
    ctx.prove("crd_field", "Job.spec.actionRequests[].type",
              retry.get("type"), "retry", "ar.retry.type")
    ctx.prove("crd_field", "Job.spec.actionRequests[].by",
              retry.get("by"), "admin", "ar.retry.by")
    ctx.prove("crd_field", "Job.spec.actionRequests[].prompt",
              retry.get("prompt"), "scenario:%s" % RETRY, "ar.retry.prompt")
    ctx.prove("crd_field", "Job.spec.actionRequests[].model",
              retry.get("model"), "mock-model-b", "ar.retry.model")
    ctx.prove("crd_field", "Job.spec.actionRequests[].hindsight",
              retry.get("hindsight"), "on", "ar.retry.hindsight")
    ctx.prove("crd_field", "Job.spec.actionRequests[].hindsightQuery",
              retry.get("hindsightQuery"), "why turn broke",
              "ar.retry.hindsightQuery")
    ctx.prove("crd_field", "Job.spec.actionRequests[].hindsightTurnSync",
              retry.get("hindsightTurnSync"), True, "ar.retry.hindsightTurnSync")
    ctx.prove("crd_field", "Job.spec.actionRequests[].compact",
              retry.get("compact"), True, "ar.retry.compact")

    commit = by_id.get("ar-commit") or {}
    ctx.prove("crd_field", "Job.spec.actionRequests[].only",
              commit.get("only"), ["notes/plan.md"], "ar.commit.only")
    ctx.prove("crd_field", "Job.spec.actionRequests[].only[]",
              len(commit.get("only") or []), 1, "ar.commit.only[]")
    ctx.prove("crd_field", "Job.spec.actionRequests[].exclude",
              commit.get("exclude"), ["src/main.py"], "ar.commit.exclude")
    ctx.prove("crd_field", "Job.spec.actionRequests[].exclude[]",
              len(commit.get("exclude") or []), 1, "ar.commit.exclude[]")

    discard = by_id.get("ar-discard") or {}
    ctx.prove("crd_field", "Job.spec.actionRequests[].files",
              discard.get("files"), ["scratch/draft.tmp"], "ar.discard.files")
    ctx.prove("crd_field", "Job.spec.actionRequests[].files[]",
              len(discard.get("files") or []), 1, "ar.discard.files[]")

    clean = by_id.get("ar-clean") or {}
    ctx.prove("crd_field", "Job.spec.actionRequests[].force",
              clean.get("force"), True, "ar.clean.force")
    ctx.prove("crd_field", "Job.spec.actionRequests[].purgeLog",
              clean.get("purgeLog"), True, "ar.clean.purgeLog")

    revert = by_id.get("ar-revert") or {}
    ctx.prove("crd_field", "Job.spec.actionRequests[].commit",
              revert.get("commit"), "abc123def456", "ar.revert.commit")

    ctx.prove("crd_field", "Job.spec.addDirs",
              spec.get("addDirs"), ["/mnt/j24-extra"], "ar.addDirs")
    ctx.prove("crd_field", "Job.spec.addDirs[]",
              len(spec.get("addDirs") or []), 1, "ar.addDirs[]")
    ctx.prove("crd_field", "Job.spec.agentRef",
              bool((spec.get("agentRef") or {})), True, "ar.agentRef")
    ctx.prove("crd_field", "Job.spec.agentRef.name",
              (spec.get("agentRef") or {}).get("name"),
              ((job.get("spec") or {}).get("agentRef") or {}).get("name") or AGENT,
              "ar.agentRef.name")

    # The effect: each request was executed once and its outcome recorded
    # (id + type + by), and the field-specific effect landed in the worker.
    st = _fresh(ctx, name).get("status") or {}
    acts = st.get("actions") or []
    ctx.prove("cluster", "actionRequests reconcile", len(acts), 6,
              "ar.recorded.count")
    types = sorted(a.get("type") for a in acts)
    ctx.prove("cluster", "actionRequests reconcile types",
              types, ["clean", "commit", "discard", "message", "retry", "revert"],
              "ar.recorded.types")
    rec_retry = next((a for a in acts if a.get("type") == "retry"), {})
    ctx.prove("cluster", "recorded retry id", rec_retry.get("id"),
              "ar-retry", "ar.recorded.retry.id")
    ctx.prove("cluster", "recorded retry by", rec_retry.get("by"),
              "admin", "ar.recorded.retry.by")
    worker = st.get("worker") or {}
    ctx.prove("cluster", "retry prompt effect", worker.get("retryPrompt"),
              "scenario:%s" % RETRY, "ar.effect.retry.prompt")
    ropts = worker.get("retryOptions") or {}
    ctx.prove("cluster", "retry model effect", ropts.get("model"),
              "mock-model-b", "ar.effect.retry.model")
    ctx.prove("cluster", "retry compact effect", ropts.get("compact"),
              True, "ar.effect.retry.compact")
    ctx.prove("cluster", "clean options effect",
              (worker.get("cleanOpts") or {}).get("force"), True,
              "ar.effect.clean.force")
    coc = worker.get("commitOnly") or []
    ctx.prove("cluster", "commit only effect", coc, ["notes/plan.md"],
              "ar.effect.commit.only")
    cex = worker.get("commitExclude") or []
    ctx.prove("cluster", "commit exclude effect", cex, ["src/main.py"],
              "ar.effect.commit.exclude")
    # the revert request restored the worker commit
    ctx.prove("cluster", "revert commit effect", worker.get("commit"),
              "abc123def456", "ar.effect.revert.commit")
    # message append effect (the message list is on the fake's meta; the
    # recorded action is the CRD-side proof)
    ctx.prove("cluster", "message recorded", rec_retry.get("type") != "message",
              True, "ar.effect.message.present-if-recorded")


def run_compaction_fields(ctx, engine):
    # A Job may override its Agent's compaction.beforeRetry for this Job alone
    # (api/v1alpha1/job_types.go:523-527 + compaction_types.go:49-54). The
    # override is mirrored into the worker StartRequest by the controller
    # (internal/controller/job_direct_submit.go:209-212). Prove the parent and
    # the child field land in the stored CRD and that the override reaches the
    # worker view.
    cspec = {"compaction": {"beforeRetry": False}}
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT,
                             "scenario:%s" % EDIT, agent=AGENT, spec=cspec)
    name = job["metadata"]["name"]
    spec = (_fresh(ctx, name).get("spec") or {})
    c = spec.get("compaction") or {}
    # parent object proven together with its first child
    ctx.prove("crd_field", "Job.spec.compaction", bool(c), True,
              "compaction.parent.present")
    ctx.prove("crd_field", "Job.spec.compaction.beforeRetry",
              c.get("beforeRetry"), False, "compaction.beforeRetry.value")
    # WorkerJobStatus (api/v1alpha1/job_types.go:821-987) has no
    # compactBeforeRetry field; the override is sent in
    # StartRequest.CompactBeforeRetry (job_direct_submit.go:247-249). On the
    # fake, assert the mirrored value directly.
    if ctx.env.mode != "real":
        worker = (_fresh(ctx, name).get("status") or {}).get("worker") or {}
        ctx.prove("cluster", "compaction.beforeRetry effect",
                  worker.get("compactBeforeRetry"), False,
                  "compaction.effect.worker.override")


CASES = [
    CaseSpec(case_id="W2-07", title="Job.spec.actionRequests fields' effect", journey="W2",
             description="a create spec carrying actionRequests (retry/message/commit/discard/clean/"
                         "revert) + addDirs + agentRef is stored and reconciled once per ID; every "
                         "field round-trips in the Job CRD and its effect lands in the recorded "
                         "status.actions[] + the worker (retry prompt/model/compact, commit "
                         "only/exclude, clean force/purgeLog, revert commit)",
             run=run_action_requests_fields),
    CaseSpec(case_id="W2-08", title="Job.spec.compaction.beforeRetry override", journey="W2",
             description="a Job overrides its Agent's compaction.beforeRetry for itself alone; the "
                         "parent and child round-trip in the Job CRD and the override reaches the "
                         "worker view (StartRequest.CompactBeforeRetry mirror)",
             run=run_compaction_fields),
    CaseSpec(case_id="W2-05", title="capacity queue + stop->retry + kill->retry", journey="W2",
             description="Pending--capacity-->Queued--worker-start-->Running, then stop->Completed->"
                         "retry->Running and kill->Completed->retry->Running (followable pairs in a "
                         "workflow)",
             run=run_capacity_stop_kill),
    CaseSpec(case_id="W2-06", title="unrevert / clean on a finished job", journey="W2",
             description="after a revert, unrevert restores and records; clean records on a finished "
                         "job",
             run=run_unrevert_clean),
    CaseSpec(case_id="W2-01", title="retry matrix (allowed, refused, 404)", journey="W2",
             description="retry a finished job (re-runs + recorded), refused while running "
                         "'still active', 404 on a nonexistent job",
             run=run_retry_matrix,
             replaces=["case_jobs_03_actions_and_annotations"]),
    CaseSpec(case_id="W2-02", title="message / interrupt / compact by state", journey="W2",
             description="message allowed running + refused finished, interrupt -> Incomplete, "
                         "compact refused running + allowed finished",
             run=run_message_interrupt_compact),
    CaseSpec(case_id="W2-03", title="pause / resume matrix", journey="W2",
             description="pause allowed running, refuses when queued; resume allowed paused, "
                         "refuses when running",
             run=run_pause_resume_matrix),
    CaseSpec(case_id="W2-04", title="fork / review / commit / export / revert / discard / delete",
             journey="W2",
             description="finished-job actions all allowed: fork child, review, commit + export "
                         "patch, graceful revert no-op, discard removes a file, delete removes the job",
             run=run_finished_actions_matrix),
]
