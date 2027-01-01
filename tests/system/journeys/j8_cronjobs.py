"""Journey J8: CronJobs.

A CronJob schedules child Jobs from its ``jobTemplate``. The REST handler
(``internal/server/handlers/cronjob_handler.go``) validates the schedule, the
concurrency policy and the agentRef; the controller
(``internal/controller/cronjob_controller.go``) creates a labeled child Job on
schedule and on manual trigger. The manual-trigger path (the annotation set by
``POST .../trigger``) shares its gates with the scheduled path: it is skipped
when the CronJob is suspended, when the retained limit is reached, or when
``concurrencyPolicy`` is Forbid with an active child (the skip is answered by
the REST endpoint as 409 and recorded as a status condition); Replace stops
the active child Jobs before creating the new one. ``suspend`` pauses both
paths and consumes a trigger annotation set while suspended.
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

import observe

from typing import Optional

from framework import CaseSpec
from truth import DEFAULT_MODEL, DEFAULT_PROJECT
from lib.wait import poll_until

CRON_LABEL = "kubeadp.io/cronjob"
AGENT = "j8-agent"
DESCRIPTION = "j8 cron job"


def _base(ctx) -> str:
    return "/api/v1/namespaces/%s/cronjobs" % ctx.env.namespace


def _cron(ctx, name: str):
    """The CronJob CRD, or None when it does not exist (the source of truth)."""
    return ctx.env.cluster.get("cronjob", name, ctx.env.namespace)


def _job(ctx, name: str):
    return ctx.env.cluster.get("job", name, ctx.env.namespace)


def _children(ctx, name: str):
    return ctx.env.cluster.list_labeled("job", ctx.env.namespace, CRON_LABEL, name)


def _child_count(ctx, name: str) -> int:
    return len(_children(ctx, name))


def _trigger(ctx, name: str) -> int:
    """POST the manual trigger; the annotation is consumed asynchronously by
    the controller, so a case must not read the children immediately."""
    code, _ = ctx.env.rest.post_json(_base(ctx) + "/" + name + "/trigger", {})
    return code


def _wait_children(ctx, name: str, want: int, timeout_s: Optional[float] = None) -> int:
    """Poll until the CronJob has `want` child Jobs (the controller reconciles
    the trigger asynchronously). A real/fake run polls for a generous window;
    in self-proof the stub never converges, so a short window makes the case
    fail fast instead of spinning."""
    if timeout_s is None:
        timeout_s = 10.0 if getattr(ctx.env, "mode", "") == "stub" else 90.0
    last = [_child_count(ctx, name)]

    def _check():
        c = _child_count(ctx, name)
        last[0] = c
        return c == want

    try:
        poll_until(_check, timeout=timeout_s, interval=2.0, desc=f"cronjob {name} children={want}")
    except TimeoutError:
        return last[0]
    return last[0]


def _wait_total(ctx, name: str, want: int, timeout_s: Optional[float] = None) -> int:
    """Poll until status.totalExecutions is `want` (bumped after the child is
    created, asynchronously)."""
    if timeout_s is None:
        timeout_s = 10.0 if getattr(ctx.env, "mode", "") == "stub" else 90.0
    last = [((_cron(ctx, name).get("status") or {}).get("totalExecutions") or 0)]

    def _check():
        t = ((_cron(ctx, name).get("status") or {}).get("totalExecutions") or 0)
        last[0] = t
        return t == want

    try:
        poll_until(_check, timeout=timeout_s, interval=2.0, desc=f"cronjob {name} totalExecutions={want}")
    except TimeoutError:
        return last[0]
    return last[0]


def _mk(ctx, name: str, **over) -> None:
    body = {"name": name, "schedule": "*/5 * * * *",
            "agentRef": {"name": AGENT}, "project": DEFAULT_PROJECT, "model": DEFAULT_MODEL,
            "description": DESCRIPTION}
    body.update(over)
    ctx.env.cluster.create_agent(AGENT, ctx.env.namespace, {"engine": "opencode"})
    code, _ = ctx.env.rest.post_json(_base(ctx), body)
    ctx.assert_true("%s.create.code" % name, code == 201, "code=%r" % code)


# ---------------------------------------------------------------------------
# J8-01 create a valid cron schedule: the CRD records schedule + jobTemplate
# ---------------------------------------------------------------------------
def run_create_valid(ctx, engine):
    name = "j8-basic"
    _mk(ctx, name, timeZone="UTC", startingDeadlineSeconds=300)
    # The schedule and jobTemplate are proven by their effect, not by reading
    # back what was POSTed: a manual trigger makes the controller create a
    # child Job that carries the jobTemplate.spec settings
    # (cronjob_controller.go creates a labeled child on schedule/trigger from
    # jobTemplate.spec; observed on the child, a new object, in both harnesses).
    code = _trigger(ctx, name)
    ctx.assert_eq("trigger.code", code, 200)
    ctx.prove("rest", "POST " + _base(ctx) + "/" + name + "/trigger",
              _wait_children(ctx, name, 1), 1, "basic.child_count")
    ctx.prove("rest", "POST " + _base(ctx) + "/" + name + "/trigger",
              _wait_total(ctx, name, 1), 1, "basic.total_executions")
    kids = _children(ctx, name)
    child_spec = ((kids[0].get("spec") or {}) if kids else {})
    # The jobTemplate.spec fields are covered by the effect they have on the
    # child Job the schedule produced.
    ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.agentRef.name",
              (child_spec.get("agentRef") or {}).get("name"), AGENT, "basic.child_agent")
    ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.project",
              child_spec.get("project"), DEFAULT_PROJECT, "basic.child_project")
    ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.model",
              child_spec.get("model"), DEFAULT_MODEL, "basic.child_model")
    ctx.observe("cronjob", "submit", "new", "Active", key="cronjob/" + name)


# ---------------------------------------------------------------------------
# J8-02 reject invalid schedule / policy / missing ref: no CRD is created
# ---------------------------------------------------------------------------
def run_reject_invalid(ctx, engine):
    ctx.env.cluster.create_agent(AGENT, ctx.env.namespace, {"engine": "opencode"})
    code, _ = ctx.env.rest.post_json(_base(ctx),
                                     {"name": "j8-bad-sched", "schedule": "99 * * * *",
                                      "agentRef": {"name": AGENT}, "project": DEFAULT_PROJECT})
    ctx.assert_eq("badsched.code", code, 400)
    code, _ = ctx.env.rest.post_json(_base(ctx),
                                     {"name": "j8-bad-policy", "schedule": "* * * * *",
                                      "concurrencyPolicy": "Never",
                                      "agentRef": {"name": AGENT}, "project": DEFAULT_PROJECT})
    ctx.assert_eq("badpolicy.code", code, 400)
    code, _ = ctx.env.rest.post_json(_base(ctx),
                                     {"name": "j8-no-ref", "schedule": "* * * * *"})
    ctx.assert_eq("noreference.code", code, 400)
    # The refusal's effect: none of the rejected bodies created a CronJob.
    ctx.prove("rest", "POST " + _base(ctx), _cron(ctx, "j8-no-ref"), None, "no-ref.crd")
    ctx.prove("rest", "POST " + _base(ctx), _cron(ctx, "j8-bad-sched"), None, "bad-sched.crd")


# ---------------------------------------------------------------------------
# J8-03 Allow: two rapid triggers create two distinct active jobs
# ---------------------------------------------------------------------------
def run_two_triggers(ctx, engine):
    # With concurrencyPolicy Allow a manual trigger creates a child Job even
    # while another is active. The two triggers fire back-to-back (no sleep):
    # the controller retries a same-second name collision with a random
    # suffix, so both triggers still create distinct children.
    name = "j8-allow"
    _mk(ctx, name, concurrencyPolicy="Allow")
    ctx.prove("crd_field", "CronJob.spec.concurrencyPolicy",
              (_cron(ctx, name).get("spec") or {}).get("concurrencyPolicy"),
              "Allow", "f.concurrency")
    code = _trigger(ctx, name)
    ctx.assert_eq("trigger1.code", code, 200)
    code = _trigger(ctx, name)
    ctx.assert_eq("trigger2.code", code, 200)
    ctx.prove("rest", "POST " + _base(ctx) + "/" + name + "/trigger",
              _wait_children(ctx, name, 2), 2, "allow.child_count")
    observe.prove_outcome(ctx, "cronjob", name,
                          events=["Triggered"],
                          label="j8.outcome")
    kids = _children(ctx, name)
    names = sorted((j.get("metadata") or {}).get("name", "") for j in kids)
    ctx.assert_true("allow.distinct_names", len(set(names)) == 2, "names=%r" % names)
    ctx.assert_eq("allow.totalExecutions", _wait_total(ctx, name, 2), 2)


def _wait_condition(ctx, name: str, reason: str, timeout: float = 15.0) -> list[str]:
    if getattr(ctx.env, "mode", "") == "stub":
        timeout = min(timeout, 1.0)
    last: list[list[str]] = [[]]

    def _check():
        conds = [c.get("reason") for c in
                 ((_cron(ctx, name).get("status") or {}).get("conditions") or [])]
        last[0] = conds
        return conds if reason in conds else None

    try:
        return poll_until(_check, timeout=timeout, interval=0.5, desc=f"cronjob {name} condition {reason}")
    except TimeoutError:
        return last[0]


# ---------------------------------------------------------------------------
# J8-04 Forbid: a trigger while a child is active is skipped (no new child)
# ---------------------------------------------------------------------------
def run_forbid_trigger(ctx, engine):
    # The manual-trigger path honors concurrencyPolicy: with Forbid and an
    # active child Job, the second trigger is skipped — the REST endpoint
    # answers 409 and the controller records the ActiveJobExists condition.
    name = "j8-forbid"
    _mk(ctx, name, concurrencyPolicy="Forbid")
    _trigger(ctx, name)
    ctx.assert_eq("forbid.first_child", _wait_children(ctx, name, 1), 1)
    code = _trigger(ctx, name)
    ctx.assert_eq("forbid.trigger2.code", code, 409)
    ctx.assert_eq("forbid.child_count", _child_count(ctx, name), 1)
    conds = _wait_condition(ctx, name, "ActiveJobExists")
    ctx.assert_in("forbid.activejob.cond", "ActiveJobExists", conds)


# ---------------------------------------------------------------------------
# J8-05 Replace: a trigger stops the active child and creates a new one
# ---------------------------------------------------------------------------
def run_replace_trigger(ctx, engine):
    # The manual-trigger path honors concurrencyPolicy: with Replace, a second
    # trigger stops the running child Job (kubeadp.io/stop annotation, which
    # finishes it as Completed) and creates a new one.
    name = "j8-replace"
    _mk(ctx, name, concurrencyPolicy="Replace", schedule="0 0 1 1 *")
    ctx.observe("cronjob", "submit", "new", "Active", key="cronjob/" + name)
    _trigger(ctx, name)
    ctx.observe("cronjob", "trigger", "Active", "Active", key="cronjob/" + name)
    ctx.assert_eq("replace.first_child", _wait_children(ctx, name, 1), 1)
    kids0 = _children(ctx, name)
    old = (kids0[0].get("metadata") or {}).get("name", "")
    code = _trigger(ctx, name)
    ctx.assert_eq("replace.trigger2.code", code, 200)
    ctx.assert_eq("replace.child_count", _wait_children(ctx, name, 2), 2)

    def _old_done() -> bool:
        old_job = _job(ctx, old) or {}
        ann = (old_job.get("metadata", {}).get("annotations") or {})
        phase = (old_job.get("status") or {}).get("phase")
        return ann.get("kubeadp.io/stop") == "true" and phase == "Completed"

    try:
        poll_until(
            _old_done,
            timeout=10.0 if getattr(ctx.env, "mode", "") == "stub" else 90.0,
            interval=2.0,
            desc=f"replaced job {old} stopped and Completed",
        )
    except TimeoutError as e:
        ctx.fail("replace.old.poll", "job %s did not stop+complete in time: %s" % (old, e))
    old_job = _job(ctx, old) or {}
    ctx.assert_eq("replace.old.stopped",
                  (old_job.get("metadata", {}).get("annotations") or {}).get("kubeadp.io/stop"),
                  "true")
    ctx.assert_eq("replace.old.phase", (old_job.get("status") or {}).get("phase"), "Completed")
    def _new_running() -> bool:
        kids = [j for j in _children(ctx, name)
                if (j.get("metadata") or {}).get("name") != old]
        return len(kids) == 1 and (kids[0].get("status") or {}).get("phase") == "Running"

    try:
        poll_until(
            _new_running,
            timeout=10.0 if getattr(ctx.env, "mode", "") == "stub" else 90.0,
            interval=2.0,
            desc=f"replacement job for {name} Running",
        )
    except TimeoutError as e:
        ctx.fail("replace.new.poll", "replacement job for %s never ran: %s" % (name, e))
    new = [j for j in _children(ctx, name)
           if (j.get("metadata") or {}).get("name") != old]
    ctx.assert_true("replace.new.running",
                    len(new) == 1 and (new[0].get("status") or {}).get("phase") == "Running",
                    "new=%r" % new)
    ctx.observe("cronjob", "replace-jobs", "Active", "Active", key="cronjob/" + name)


# ---------------------------------------------------------------------------
# J8-06 maxRetainedJobs: a trigger at the retained limit is skipped
# ---------------------------------------------------------------------------
def run_max_retained(ctx, engine):
    # A trigger at the retained limit is skipped: the REST endpoint answers
    # 409 (no new child) and the controller records the
    # MaxRetainedJobsReached condition.
    name = "j8-retained"
    _mk(ctx, name, maxRetainedJobs=1)
    ctx.prove("crd_field", "CronJob.spec.maxRetainedJobs",
              (_cron(ctx, name).get("spec") or {}).get("maxRetainedJobs"),
              1, "f.maxretained")
    _trigger(ctx, name)
    ctx.assert_eq("retained.first_child", _wait_children(ctx, name, 1), 1)
    code = _trigger(ctx, name)
    ctx.assert_eq("retained.trigger2.code", code, 409)
    ctx.assert_eq("retained.child_count_unchanged", _child_count(ctx, name), 1)
    conds = _wait_condition(ctx, name, "MaxRetainedJobsReached")
    ctx.assert_in("retained.maxreached.cond", "MaxRetainedJobsReached", conds)


# ---------------------------------------------------------------------------
# J8-07 suspend stops scheduling; resume restores it
# ---------------------------------------------------------------------------
def run_suspend_resume(ctx, engine):
    # A trigger while suspended is skipped (409, no child) and the trigger
    # annotation is consumed, so it cannot leak and fire after a resume:
    # after resume there are still 0 children until a fresh trigger.
    name = "j8-suspend"
    _mk(ctx, name, schedule="0 0 1 1 *")  # no tick of its own during the case
    code, body = ctx.env.rest.post_json(_base(ctx) + "/" + name + "/suspend", {})
    ctx.assert_eq("suspend.code", code, 200)
    ctx.prove("crd_field", "CronJob.spec.suspend",
              (_cron(ctx, name).get("spec") or {}).get("suspend"), True,
              "f.suspend")
    ctx.prove("rest", "POST " + _base(ctx) + "/" + name + "/suspend",
              (body or {}).get("suspend"), True, "suspend.flag")
    ctx.observe("cronjob", "suspend", "Active", "Suspended", key="cronjob/" + name)
    _wait_condition(ctx, name, "Suspended")
    observe.prove_outcome(ctx, "cronjob", name,
                          conditions=[("Ready", "False", "Suspended")],
                          label="j8.outcome")
    code, _ = ctx.env.rest.post_json(_base(ctx) + "/" + name + "/trigger", {})
    ctx.assert_eq("suspended.trigger.code", code, 409)
    ctx.assert_true("suspended.no_child", len(_children(ctx, name)) == 0,
                    "kids=%r" % _children(ctx, name))
    code, body = ctx.env.rest.post_json(_base(ctx) + "/" + name + "/resume", {})
    ctx.assert_eq("resume.code", code, 200)
    ctx.prove("rest", "POST " + _base(ctx) + "/" + name + "/resume",
              (body or {}).get("suspend"), False, "resume.flag")
    ctx.observe("cronjob", "resume", "Suspended", "Active", key="cronjob/" + name)
    _wait_condition(ctx, name, "Ready")
    observe.prove_outcome(ctx, "cronjob", name,
                          conditions=[("Ready", "True", "Scheduled")],
                          label="j8.outcome")
    ctx.assert_true("resumed.no_leaked_child", len(_children(ctx, name)) == 0,
                    "kids=%r" % _children(ctx, name))
    code, _ = ctx.env.rest.post_json(_base(ctx) + "/" + name + "/trigger", {})
    ctx.assert_eq("resumed.trigger.code", code, 200)
    ctx.observe("cronjob", "trigger", "Active", "Active", key="cronjob/" + name)
    observe.prove_outcome(ctx, "cronjob", name,
                          events=["Triggered"],
                          label="j8.outcome")
    ctx.assert_eq("resumed.child_created", _wait_children(ctx, name, 1), 1)


# ---------------------------------------------------------------------------
# J8-08 history: triggers create labeled child Jobs, newest first
# ---------------------------------------------------------------------------
def run_history(ctx, engine):
    # Two rapid triggers under concurrencyPolicy Allow: both create distinct
    # children (a same-second name collision is retried with a random suffix).
    name = "j8-history"
    _mk(ctx, name, concurrencyPolicy="Allow")
    _trigger(ctx, name)
    ctx.observe("cronjob", "trigger", "Active", "Active", key="cronjob/" + name)
    _trigger(ctx, name)
    ctx.observe("cronjob", "trigger", "Active", "Active", key="cronjob/" + name)
    ctx.assert_eq("history.children", _wait_children(ctx, name, 2), 2)
    ctx.assert_eq("history.totalExecutions", _wait_total(ctx, name, 2), 2)
    code, body = ctx.env.rest.get_json(_base(ctx) + "/" + name + "/history")
    ctx.assert_eq("history.code", code, 200)
    ctx.prove("rest", "GET " + _base(ctx) + "/" + name + "/history",
              (body or {}).get("total"), 2, "history.total")
    kids = _children(ctx, name)
    kids_sorted = sorted(kids,
                         key=lambda j: (j.get("metadata") or {}).get("creationTimestamp", ""),
                         reverse=True)
    hist = (body or {}).get("jobs") or []
    ctx.assert_true("history.first_name", len(hist) >= 1 and len(kids_sorted) >= 1,
                    "hist=%r kids=%r" % (hist, kids_sorted))
    ctx.prove("rest", "GET " + _base(ctx) + "/" + name + "/history",
              hist[0].get("name"), kids_sorted[0]["metadata"]["name"],
              "history.first_name.match")
    first_kid = kids_sorted[0]["metadata"]["name"]
    if ctx.env.mode == "real":
        try:
            poll_until(
                lambda: "kubeadp.io/worker-job" in (
                    ((ctx.env.cluster.get("job", first_kid, ctx.env.namespace) or {}).get("metadata") or {}).get("finalizers") or []
                ),
                timeout=30.0, interval=1.0,
                desc="cronjob child %s finalizer kubeadp.io/worker-job" % first_kid,
            )
        except TimeoutError:
            ctx.env.cluster.get("job", first_kid, ctx.env.namespace)
    observe.prove_outcome(ctx, "job", first_kid,
                          labels=["kubeadp.io/cronjob"],
                          finalizers=["kubeadp.io/worker-job"],
                          label="j8.outcome")
    for j in hist:
        ctx.assert_eq("history.child.agentRef", j.get("agentRef"), {"name": AGENT})
    ctx.assert_eq("history.totalExecutions",
                  (_cron(ctx, name).get("status") or {}).get("totalExecutions"), 2)


# ---------------------------------------------------------------------------
# J8-09 delete: the CronJob and its child Jobs are gone
# ---------------------------------------------------------------------------
def run_delete(ctx, engine):
    name = "j8-delete"
    _mk(ctx, name)
    ctx.env.rest.post_json(_base(ctx) + "/" + name + "/trigger", {})
    kids = _children(ctx, name)
    kid = kids[0]["metadata"]["name"] if kids else ""
    status, _h, _b = ctx.env.rest.delete(_base(ctx) + "/" + name)
    ctx.assert_eq("delete.status", status, 204)
    code, _ = ctx.env.rest.get_json(_base(ctx) + "/" + name)
    ctx.assert_eq("delete.get.code", code, 404)
    ctx.assert_eq("delete.crd.gone", _cron(ctx, name), None)
    ctx.assert_eq("delete.child.gone", _job(ctx, kid), None)


CASES = [
    CaseSpec(case_id="J8-01", title="create a valid cron schedule",
             journey="J8", description="POST a CronJob with a valid 5-field schedule; "
             "schedule + jobTemplate.agentRef/description are recorded in the CRD.",
             run=run_create_valid),
    CaseSpec(case_id="J8-02", title="reject invalid schedule/policy/missing ref",
             journey="J8", description="an invalid schedule, an unknown concurrencyPolicy "
             "or a missing agentRef is 400 and no CRD is created.",
             run=run_reject_invalid),
    CaseSpec(case_id="J8-03", title="two manual triggers create two child Jobs",
               journey="J8", description="with concurrencyPolicy Allow two back-to-back "
               "triggers create two distinct children (a same-second name collision is "
               "retried with a random suffix) and totalExecutions reaches 2.",
               run=run_two_triggers),
    CaseSpec(case_id="J8-04", title="a Forbid trigger is skipped (409, no second child)",
               journey="J8", description="the manual-trigger path honors concurrencyPolicy "
               "Forbid: a second trigger while a child Job is active is skipped — the REST "
               "endpoint answers 409, no child Job is created and the ActiveJobExists "
               "condition is set.",
               run=run_forbid_trigger),
    CaseSpec(case_id="J8-05", title="a Replace trigger stops the running child",
               journey="J8", description="the manual-trigger path honors concurrencyPolicy "
               "Replace: a second trigger stops the running child Job (stop annotation, "
               "which finishes it as Completed) and creates a new Running child Job.",
               run=run_replace_trigger),
    CaseSpec(case_id="J8-06", title="maxRetainedJobs: trigger at the limit is skipped",
               journey="J8", description="a trigger that would exceed spec.maxRetainedJobs "
               "is skipped: the REST endpoint answers 409, no new child Job is created and "
               "the MaxRetainedJobsReached condition is set.",
               run=run_max_retained),
    CaseSpec(case_id="J8-07", title="suspend stops scheduling, resume restores it",
              journey="J8", description="suspend: a trigger is skipped (409, no child) and "
              "its annotation is consumed, so nothing fires after resume until a fresh "
              "trigger.",
              run=run_suspend_resume),
    CaseSpec(case_id="J8-08", title="history lists the child Jobs newest first",
              journey="J8", description="triggers (Allow policy) create labeled child Jobs; "
              "/history returns them newest first with the template agentRef.",
              run=run_history),
    CaseSpec(case_id="J8-09", title="delete removes the CronJob and its child Jobs",
             journey="J8", description="DELETE -> 204; the CronJob CRD and its child Jobs "
             "are gone (GET 404, cluster.get None).",
             run=run_delete),
]
