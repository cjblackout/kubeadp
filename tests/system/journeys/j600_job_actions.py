"""Journey J600: job actions carried out end-to-end -- round-trips and edge timing.

The per-action basics (stop / interrupt / pause / resume / kill / retry / fork /
compact / message / revert / review / session / todo) are already proven in
j2_actions.py (J2) and j20_jobs.py (J20). J600 (re)drives them beyond the happy
path, in the directions J2/J20 leave open. Each effect is asserted against the
Job CRD (status.worker / status.actions) and the worker-pod worktree (pod_fs),
with the scripted mock scenario (mocks/scenarios.py) as the independent third
source -- so a case is only GREEN when the action really changed something.

  J600-01  revert to a SPECIFIC commit, then unrevert: the worktree round-trips
           (the committed tree is restored, then the prior divergence is
           restored). J2-05 only covered the empty-commit no-op.
  J600-02  retry WITHOUT a prompt, twice in a row: the job re-runs from its own
           description each time and every request lands in status.actions.
           Every earlier retry case supplied a prompt.
  J600-03  two message actions fired back-to-back at a running job: both are
           recorded clean and the running job survives them.
  J600-04  actions aimed at the very moment a job ends: a finished job answers
           every run-control action with a documented success or refusal --
           never a 5xx.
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
STALL = "j2_stall"
AGENT = "mock-agent"

PLAN_MD = "notes/plan.md"


def _job_path(ctx, name):
    return "/api/v1/namespaces/%s/jobs/%s" % (ctx.env.namespace, name)


def _recorded_actions(job, action_type):
    return [a for a in (job.get("status") or {}).get("actions") or []
            if (a or {}).get("type") == action_type]


def _post_action(ctx, name, path, payload, action_type, timeout=60.0):
    """POST a run-control action and return (code, status, rec).

    The operator answers 200 with the controller's result when the action is
    executed within its short wait window, and 202 {status: \"queued\"} when the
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
# The committed tree is restored by revert{commit}; the pre-revert divergence
# is restored by unrevert. The worker-pod worktree is the truth for both.
# ---------------------------------------------------------------------------
def run_revert_commit_unrevert(ctx, engine):
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT, agent=AGENT)
    name = job["metadata"]["name"]
    scenario = scenario_expected(EDIT, scenarios.SCENARIOS)
    pfs = ctx.env.pod_fs(job)
    ctx.assert_eq("j600.01.plan.before", pfs.read(PLAN_MD), scenario["files"][0][1])
    # Commit the current tree; its snapshot becomes the revert target.
    code, status, _rec = _post_action(ctx, name, "/commit", {}, "commit")
    ctx.assert_in("j600.01.commit.code", code, (200, 202))
    ctx.prove("rest", "POST " + _job_path(ctx, name) + "/commit",
              status, "committed", "j600.01.commit.status")
    fresh = ctx.env.cluster.get("job", name, ctx.env.namespace)
    sha = job_worker(fresh).get("commit") or ""
    ctx.assert_true("j600.01.commit.sha", len(sha) >= 4, "worker.commit sha=%r" % sha)
    # Create a divergence: discard the plan.
    code, status, _rec = _post_action(ctx, name, "/discard", {"files": [PLAN_MD]}, "discard")
    ctx.assert_in("j600.01.discard.code", code, (200, 202))
    ctx.assert_true("j600.01.diverged", not pfs.exists(PLAN_MD),
                    "plan should be gone after discard")
    # Revert to the commit: the committed tree is restored.
    code, status, _rec = _post_action(ctx, name, "/revert", {"commit": sha}, "revert")
    ctx.assert_in("j600.01.revert.code", code, (200, 202))
    ctx.prove("rest", "POST " + _job_path(ctx, name) + "/revert",
              status, "reverted", "j600.01.revert.status")
    ctx.assert_true("j600.01.reverted.plan.exists", pfs.exists(PLAN_MD),
                    "plan should be restored by revert{commit}")
    ctx.assert_eq("j600.01.reverted.plan.content", pfs.read(PLAN_MD),
                  scenario["files"][0][1])
    # Unrevert: the pre-revert divergence is restored (the plan is gone again).
    code, status, _rec = _post_action(ctx, name, "/unrevert", {}, "unrevert")
    ctx.assert_in("j600.01.unrevert.code", code, (200, 202))
    ctx.assert_true("j600.01.unreverted.plan.gone", not pfs.exists(PLAN_MD),
                    "plan should be diverged away after unrevert")
    ctx.assert_true("j600.01.actions.revert",
                    len(_recorded_actions(ctx.env.cluster.get("job", name, ctx.env.namespace), "revert")) >= 1,
                    "actions=%r" % ((ctx.env.cluster.get("job", name, ctx.env.namespace).get("status") or {}).get("actions")))
    ctx.assert_true("j600.01.actions.unrevert",
                    len(_recorded_actions(ctx.env.cluster.get("job", name, ctx.env.namespace), "unrevert")) >= 1,
                    "actions=%r" % ((ctx.env.cluster.get("job", name, ctx.env.namespace).get("status") or {}).get("actions")))


# ---------------------------------------------------------------------------
# J600-02 retry without a prompt, twice in a row. The job re-runs from its own
# description each time; every request is recorded.
# ---------------------------------------------------------------------------
def run_retry_no_prompt(ctx, engine):
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT, agent=AGENT)
    name = job["metadata"]["name"]
    for i, label in ((1, "j600.02.retry1"), (2, "j600.02.retry2")):
        code, status, _rec = _post_action(ctx, name, "/retry", {}, "retry")
        ctx.assert_in("%s.code" % label, code, (200, 202))
        ctx.prove("rest", "POST " + _job_path(ctx, name) + "/retry",
                  status, "retried", "%s.status" % label)
        fresh = _poll_worker_status(ctx, name, "done", timeout=120.0)
        ctx.assert_eq("%s.done" % label, job_worker(fresh).get("status"), "done")
        ctx.assert_eq("%s.phase" % label, (fresh.get("status") or {}).get("phase"), "Completed")
    # both retries are recorded, in order, with no recorded error.
    fresh = _wait_recorded(ctx, name, "retry", 2, timeout=60.0)
    recs = _recorded_actions(fresh, "retry")
    ctx.assert_true("j600.02.retry.recorded.twice", len(recs) >= 2,
                    "actions=%r" % ((fresh.get("status") or {}).get("actions")))
    for r in recs:
        ctx.assert_eq("j600.02.retry.no.error", r.get("error") or "", "")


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
# J600-04 actions aimed at the very moment a job ends. A finished job answers
# every run-control action with a documented success or refusal, never a 5xx.
# ---------------------------------------------------------------------------
def run_actions_at_end(ctx, engine):
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT, agent=AGENT)
    name = job["metadata"]["name"]
    # Actions that must refuse a finished job (the controller's documented
    # refusal codes) and actions that stay allowed on a finished job.
    refusals = {
        "/stop": (400,),
        "/interrupt": (400, 409),
        "/pause": (400, 409),
        "/resume": (400, 409),
        "/unrevert": (400, 409),
    }
    allowed = {
        "/compact": (200, 202),
        "/commit": (200, 202),
        "/review": (200, 202),
    }
    # clean and kill are scenario-dependent on a terminal job: assert only that
    # they answer with a documented code (never a 5xx).
    open_ended = ("/clean", "/kill")
    codes = {}
    for path, body in (list(refusals.items()) + list(allowed.items()) +
                       [(p, {}) for p in open_ended]):
        code, _body = ctx.env.rest.post_json(_job_path(ctx, name) + path, body)
        codes[path] = code
        tag = path.strip("/").replace("/", ".")
        ctx.assert_true("j600.04.no5xx." + tag, code < 500, "%s code=%r" % (path, code))
        if path in refusals:
            ctx.assert_in("j600.04.refusal." + tag, code, refusals[path])
        elif path in allowed:
            ctx.assert_in("j600.04.answer." + tag, code, allowed[path])
    # The refusal set really refused (not silently accepted) and nothing 5xx.
    ctx.assert_eq("j600.04.stop.refused", codes["/stop"], 400)
    ctx.assert_true("j600.04.none.internal", all(c < 500 for c in codes.values()),
                    "codes=%r" % codes)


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
             description="commit the tree, discard a file, revert{commit} restores "
                         "the committed tree, unrevert restores the pre-revert "
                         "divergence; the worktree (pod_fs) is the truth",
             run=run_revert_commit_unrevert),
    CaseSpec(case_id="J600-02", title="retry without a prompt, twice",
             journey="J600",
             description="a finished job re-runs from its own description when a "
                         "retry carries no prompt, twice in a row; both requests "
                         "are recorded with no error",
             run=run_retry_no_prompt),
    CaseSpec(case_id="J600-03", title="two messages at once on a running job",
             journey="J600",
             description="two message actions fired back-to-back are both "
                         "recorded clean and the running job stays running",
             run=run_two_messages),
    CaseSpec(case_id="J600-04", title="actions at the moment a job ends",
             journey="J600",
             description="a finished job answers a battery of run-control actions "
                         "with documented success or refusal codes, never a 5xx",
             run=run_actions_at_end),
    CaseSpec(case_id="J600-05", title="the same action twice in a row",
             journey="J600",
             description="review twice on a finished job: both requests are "
                         "recorded in status.actions and neither is an error",
             run=run_review_twice),
]
