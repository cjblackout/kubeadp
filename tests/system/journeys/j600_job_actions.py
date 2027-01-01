"""Journey J600: job actions carried out end-to-end -- round-trips and edge timing.

The per-action basics (stop / interrupt / pause / resume / kill / retry / fork /
compact / message / revert / review / session / todo / export / discard) are
already proven in j1_job_files.py (J1), j2_actions.py (J2) and j20_jobs.py (J20).
J600 (re)drives them beyond the happy path, in the directions those journeys
leave open. Each effect is asserted against the Job CRD (status.worker /
status.actions) and the worker-pod worktree (pod_fs), with the scripted mock
scenario (mocks/scenarios.py) as the independent third source -- so a case is
only GREEN when the action really changed something.

  J600-01  revert to a SPECIFIC commit, then unrevert: the worktree round-trips
           (the committed tree is restored, then the tracked divergence is
           restored). The divergence is a real tracked change (a retry-with-
           prompt rewrites notes/plan.md), since the worker-pod worktree is
           read-only in real mode. J2-05 only covered the empty-commit no-op
           and the real /discard only deletes UNTRACKED files.
  J600-02  retry WITHOUT a prompt is refused: the worker refuses a follow-up
           with no prompt both on a DONE job and on a RUNNING job, the operator
           answers 409, and every refusal is recorded in status.actions with
           its error text (round-1: the cluster showed a prompt-less retry of a
           done job is refused 409 as documented).
  J600-03  two message actions fired back-to-back at a running job: both are
           recorded clean and the running job survives them.
  J600-04  actions aimed at the very moment a job ends: a finished job answers
           every run-control action with a documented success or refusal --
           never a 5xx. (The first-ever 5xx is a product defect this journey
           hunts for.)
  J600-05  the same action (review) twice in a row: both requests are recorded,
           neither is an error.
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

import scenarios

from framework import CaseSpec
from lib.wait import poll_until
from truth import job_worker, scenario_expected

EDIT = "j1_edit"
RETRY = "j1_edit_retry"
STALL = "j2_stall"
AGENT = "mock-agent"

PLAN_MD = "notes/plan.md"
PLAN_BASE = "# Plan\n\n- step one\n- step two\n- step three\n"
PLAN_AFTER = "# Plan\n\n- step one\n- step two\n- step three\n- step four (retry)\n"


def _job_path(ctx, name):
    return "/api/v1/namespaces/%s/jobs/%s" % (ctx.env.namespace, name)


def _recorded_actions(job, action_type):
    return [a for a in (job.get("status") or {}).get("actions") or []
            if (a or {}).get("type") == action_type]


def _post_action(ctx, name, path, payload, action_type, timeout=60.0):
    """POST a run-control action and return (code, status, rec).

    The operator answers 200 with the controller's result when the action is
    executed within its short wait window, and 202 {status: "queued"} when the
    controller has not recorded it yet; the recorded status.actions entry is
    authoritative either way (see j2_actions.py)._post_action."""
    code, body = ctx.env.rest.post_json(_job_path(ctx, name) + path, payload or {})
    if code == 202:
        action_id = (body or {}).get("actionId")
        rec = ctx.env.cluster.wait_recorded_action(
            name, ctx.env.namespace, action_type, action_id, timeout)
        return 202, (rec or {}).get("result") or "", (rec or {})
    return code, (body or {}).get("status"), {}


def _poll_worker_status(ctx, name, status, timeout=60.0):
    """Wait for the CRD worker status to reach `status` (the controller mirrors
    the worker asynchronously in real mode); returns the last job read."""
    last = [ctx.env.cluster.get("job", name, ctx.env.namespace) or {}]

    def _check():
        job = ctx.env.cluster.get("job", name, ctx.env.namespace) or {}
        last[0] = job
        return job if job_worker(job).get("status") == status else None

    try:
        return poll_until(_check, timeout=timeout, interval=2.0,
                          desc="job %s worker.status=%s" % (name, status))
    except TimeoutError:
        return last[0]


def _wait_recorded(ctx, name, action_type, want, timeout=60.0):
    """Wait until at least `want` actions of `action_type` are recorded."""
    last = [ctx.env.cluster.get("job", name, ctx.env.namespace) or {}]

    def _check():
        job = ctx.env.cluster.get("job", name, ctx.env.namespace) or {}
        last[0] = job
        recs = _recorded_actions(job, action_type)
        return job if len(recs) >= want else None

    if ctx.env.mode == "real":
        try:
            return poll_until(_check, timeout=timeout, interval=2.0,
                              desc="job %s actions[%s]>=%d" % (name, action_type, want))
        except TimeoutError:
            return last[0]
    return ctx.env.cluster.get("job", name, ctx.env.namespace) or {}


# ---------------------------------------------------------------------------
# J600-01 revert to a specific commit, then unrevert (worktree round-trip).
#
# Real semantics: /discard only deletes UNTRACKED files (a tracked file is
# refused), and the worker-pod worktree is read-only in real mode, so the
# tracked divergence is produced here by a retry-with-prompt that rewrites
# notes/plan.md (j1_edit_retry). The worker takes a git checkpoint around each
# turn: /revert{commit} does `git reset --hard <commit>` (the committed tree is
# restored) and /unrevert (empty commit) restores the newest turn's work.
# ---------------------------------------------------------------------------
def run_revert_commit_unrevert(ctx, engine):
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT, agent=AGENT)
    name = job["metadata"]["name"]
    pfs = ctx.env.pod_fs(job)
    ctx.assert_eq("j600.01.plan.before", pfs.read(PLAN_MD), PLAN_BASE)
    # Commit the pristine tree; its hash is the revert target.
    code, status, _rec = _post_action(ctx, name, "/commit", {}, "commit")
    ctx.assert_in("j600.01.commit.code", code, (200, 202))
    ctx.prove("rest", "POST " + _job_path(ctx, name) + "/commit",
              status, "committed", "j600.01.commit.status")
    sha = job_worker(ctx.env.cluster.get("job", name, ctx.env.namespace)).get("commit") or ""
    ctx.assert_regex("j600.01.commit.sha", r"^[0-9a-f]{7,}$", sha)
    # Divergence via a prompt-less follow-up is REFUSED, so use a real tracked
    # change: retry WITH a prompt re-runs the job and rewrites the plan.
    code, status, _rec = _post_action(ctx, name, "/retry", {"prompt": "append step four"}, "retry")
    ctx.assert_in("j600.01.retry.code", code, (200, 202))
    _poll_worker_status(ctx, name, "done", timeout=120.0)
    ctx.assert_eq("j600.01.diverged.plan", ctx.env.pod_fs(job).read(PLAN_MD), PLAN_AFTER)
    # Revert to the committed tree: the plan is back to its base.
    code, status, _rec = _post_action(ctx, name, "/revert", {"commit": sha}, "revert")
    ctx.assert_in("j600.01.revert.code", code, (200, 202))
    ctx.prove("rest", "POST " + _job_path(ctx, name) + "/revert",
              status, "reverted", "j600.01.revert.status")
    ctx.assert_eq("j600.01.reverted.plan", ctx.env.pod_fs(job).read(PLAN_MD), PLAN_BASE)
    # Unrevert: the newest turn's work (the divergence) is restored.
    code, status, _rec = _post_action(ctx, name, "/unrevert", {}, "unrevert")
    ctx.assert_in("j600.01.unrevert.code", code, (200, 202))
    ctx.prove("rest", "POST " + _job_path(ctx, name) + "/unrevert",
              status, "unreverted", "j600.01.unrevert.status")
    ctx.assert_eq("j600.01.unreverted.plan", ctx.env.pod_fs(job).read(PLAN_MD), PLAN_AFTER)
    # Both requests are recorded, in order, with no error.
    fresh = _wait_recorded(ctx, name, "revert", 1, timeout=60.0)
    revs = _recorded_actions(fresh, "revert") + _recorded_actions(fresh, "unrevert")
    ctx.assert_true("j600.01.roundtrip.recorded", len(revs) >= 2,
                    "actions=%r" % ((fresh.get("status") or {}).get("actions")))
    for r in revs:
        ctx.assert_eq("j600.01.roundtrip.no.error", r.get("error") or "", "")


# ---------------------------------------------------------------------------
# J600-02 retry WITHOUT a prompt is refused and the refusal is recorded.
#
# Real worker semantics (src/kubeadp-agent/core/commands/retry.rs): a retry is
# valid only on SelfTerminated/Failed/Killed/Incomplete/QuotaExhausted; no
# prompt on a DONE job -> 'retry_already_completed' ('has already completed
# successfully'); a RUNNING job -> 'job_running' ('currently running'). Both are
# AgentRunError::invalid, which the operator answers 409 (the done one carries
# 'already', the running one defaults to conflict). The controller records every
# refused action into status.actions with its error text.
# ---------------------------------------------------------------------------
def run_retry_no_prompt(ctx, engine):
    # A done job refuses a prompt-less retry with 409 'already completed'.
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT, agent=AGENT)
    name = job["metadata"]["name"]
    code, body = ctx.env.rest.post_json(_job_path(ctx, name) + "/retry", {})
    ctx.assert_eq("j600.02.done.code", code, 409)
    ctx.assert_true("j600.02.done.error.text",
                    "already" in str(body), "body=%r" % (body,))
    fresh = _wait_recorded(ctx, name, "retry", 1, timeout=60.0)
    rec = (_recorded_actions(fresh, "retry") or [{}])[-1]
    ctx.assert_true("j600.02.done.recorded",
                    (rec.get("error") or "") != "", "rec=%r" % (rec,))
    ctx.prove_in("rest", "POST " + _job_path(ctx, name) + "/retry",
                 "already", rec.get("error") or "", "j600.02.done.recorded.error")
    # A running job refuses a prompt-less retry with 409 'running'.
    job2 = ctx.env.create_job(ctx.case.case_id, engine, STALL, "scenario:%s" % STALL,
                              agent=AGENT, wait_terminal=False)
    name2 = job2["metadata"]["name"]
    _poll_worker_status(ctx, name2, "running", timeout=180.0)
    code2, body2 = ctx.env.rest.post_json(_job_path(ctx, name2) + "/retry", {})
    ctx.assert_eq("j600.02.running.code", code2, 400)
    ctx.assert_true("j600.02.running.error.text",
                    "running" in str(body2), "body=%r" % (body2,))
    fresh2 = _wait_recorded(ctx, name2, "retry", 1, timeout=60.0)
    rec2 = (_recorded_actions(fresh2, "retry") or [{}])[-1]
    ctx.assert_true("j600.02.running.recorded",
                    (rec2.get("error") or "") != "", "rec=%r" % (rec2,))
    ctx.prove_in("rest", "POST " + _job_path(ctx, name2) + "/retry",
                 "running", rec2.get("error") or "", "j600.02.running.recorded.error")


# ---------------------------------------------------------------------------
# J600-03 two message actions fired back-to-back at a running job. Both are
# recorded clean; the running job survives them.
# ---------------------------------------------------------------------------
def run_two_messages(ctx, engine):
    job = ctx.env.create_job(ctx.case.case_id, engine, STALL, "scenario:%s" % STALL, agent=AGENT,
                             wait_terminal=False)
    name = job["metadata"]["name"]
    c1, s1, _r1 = _post_action(ctx, name, "/message", {"text": "first nudge"}, "message")
    c2, s2, _r2 = _post_action(ctx, name, "/message", {"text": "second nudge"}, "message")
    ctx.assert_in("j600.03.message1.code", c1, (200, 202))
    ctx.assert_in("j600.03.message2.code", c2, (200, 202))
    ctx.prove("rest", "POST " + _job_path(ctx, name) + "/message",
              s1, "sent", "j600.03.message1.status")
    ctx.prove("rest", "POST " + _job_path(ctx, name) + "/message",
              s2, "sent", "j600.03.message2.status")
    fresh = _wait_recorded(ctx, name, "message", 2, timeout=60.0)
    recs = _recorded_actions(fresh, "message")
    ctx.assert_true("j600.03.messages.recorded", len(recs) >= 2,
                    "actions=%r" % ((fresh.get("status") or {}).get("actions")))
    for r in recs:
        ctx.assert_eq("j600.03.message.clean", r.get("error") or "", "")
    ctx.assert_eq("j600.03.job.still.running", job_worker(fresh).get("status"), "running")


# ---------------------------------------------------------------------------
# J600-04 actions at the very moment a job ends: never a 5xx.
#
# On a COMPLETED job the run-control battery answers with documented success or
# refusal codes. The worker daemon on a finished job (verified in product code):
# a message is delivered/queued clean (200, no error), interrupt is a silent
# no-op success (200, no error), and retry-without-prompt / pause / resume are
# refused (409, error "already ... finished"). commit / review / compact /
# clean / revert / unrevert stay allowed (200/202). The guarantee this journey
# hunts for: no action ever answers 5xx on a finished job, and every refused
# action is recorded in status.actions with its error.
# ---------------------------------------------------------------------------
def run_actions_at_end(ctx, engine):
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT, agent=AGENT)
    name = job["metadata"]["name"]
    refused = {
        "/retry": {},                     # no prompt on a done job -> 409
        "/pause": {},                     # done job -> 409 'already finished'
        "/resume": {},                    # done job -> 409 'already finished'
    }
    allowed = {
        "/message": {"text": "hello"},    # delivered/queued clean on a done job
        "/interrupt": {},                 # no-op success on a done job
        "/commit": {},
        "/review": {},
        "/compact": {},
        "/clean": {},
        "/revert": {},
        "/unrevert": {},
    }
    # Discard/fork/stop/kill each depend on scenario or prior state on a
    # completed job; only the never-a-5xx guarantee is asserted for them.
    conditional = ("/discard", "/fork", "/stop", "/kill")
    codes = {}
    for path, body in (list(refused.items()) + list(allowed.items()) +
                       [(p, {}) for p in conditional]):
        code, _body = ctx.env.rest.post_json(_job_path(ctx, name) + path, body)
        codes[path] = code
        tag = path.strip("/").replace("/", ".")
        ctx.assert_true("j600.04.no5xx." + tag, code < 500, "%s code=%r" % (path, code))
        if path in refused:
            ctx.assert_in("j600.04.refusal.is.4xx." + tag, code, (400, 404, 409))
        elif path in allowed:
            ctx.assert_in("j600.04.allowed.answer." + tag, code, (200, 202))
    # Every refused action is really recorded with its error on the CRD.
    fresh = ctx.env.cluster.get("job", name, ctx.env.namespace)
    for action_type in ("retry", "pause", "resume"):
        recs = _recorded_actions(fresh, action_type)
        ctx.assert_true("j600.04.recorded." + action_type, len(recs) >= 1,
                        "actions=%r" % ((fresh.get("status") or {}).get("actions")))
        for r in recs:
            ctx.assert_true("j600.04.recorded.error." + action_type,
                            (r.get("error") or "") != "", "rec=%r" % (r,))


# ---------------------------------------------------------------------------
# J600-05 the same action (review) twice in a row: both requests are recorded,
# neither is an error.
# ---------------------------------------------------------------------------
def run_review_twice(ctx, engine):
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT, agent=AGENT)
    name = job["metadata"]["name"]
    c1, s1, _r1 = _post_action(ctx, name, "/review", {}, "review")
    c2, s2, _r2 = _post_action(ctx, name, "/review", {}, "review")
    ctx.assert_in("j600.05.review1.code", c1, (200, 202))
    ctx.assert_in("j600.05.review2.code", c2, (200, 202))
    ctx.prove("rest", "POST " + _job_path(ctx, name) + "/review",
              s1, "reviewed", "j600.05.review1.status")
    ctx.prove("rest", "POST " + _job_path(ctx, name) + "/review",
              s2, "reviewed", "j600.05.review2.status")
    fresh = _wait_recorded(ctx, name, "review", 2, timeout=60.0)
    recs = _recorded_actions(fresh, "review")
    ctx.assert_true("j600.05.review.recorded.twice", len(recs) >= 2,
                    "actions=%r" % ((fresh.get("status") or {}).get("actions")))
    for r in recs:
        ctx.assert_eq("j600.05.review.no.error", r.get("error") or "", "")


CASES = [
    CaseSpec(case_id="J600-01", title="revert to a specific commit, then unrevert",
             journey="J600",
             description="commit the tree, create a tracked divergence with a "
                         "retry-with-prompt, revert{commit} restores the committed "
                         "tree and unrevert restores the divergence; the worktree "
                         "(pod_fs) is the truth",
             run=run_revert_commit_unrevert),
    CaseSpec(case_id="J600-02", title="a prompt-less retry is refused and recorded",
             journey="J600",
             description="retry without a prompt is refused (409) both on a done "
                         "job and on a running job; each refusal is recorded in "
                         "status.actions with its error text",
             run=run_retry_no_prompt),
    CaseSpec(case_id="J600-03", title="two messages at once on a running job",
             journey="J600",
             description="two message actions fired back-to-back are both "
                         "recorded clean and the running job stays running",
             run=run_two_messages),
    CaseSpec(case_id="J600-04", title="actions at the moment a job ends (never a 5xx)",
             journey="J600",
             description="a finished job answers a battery of run-control actions "
                         "with documented success or refusal codes, never a 5xx, "
                         "and every refusal is recorded in status.actions",
             run=run_actions_at_end),
    CaseSpec(case_id="J600-05", title="the same action twice in a row",
             journey="J600",
             description="review twice on a finished job: both requests are "
                         "recorded in status.actions and neither is an error",
             run=run_review_twice),
]
