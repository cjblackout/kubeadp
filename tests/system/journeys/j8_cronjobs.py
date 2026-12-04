"""Journey J8: CronJobs.

A CronJob schedules child Jobs from its ``jobTemplate``. The REST handler
(``internal/server/handlers/cronjob_handler.go``) validates the schedule, the
concurrency policy and the agentRef/templateRef; the controller
(``internal/controller/cronjob_controller.go``) creates a labeled child Job on
trigger, honors ``concurrencyPolicy`` (Forbid skips while active, Replace stops
actives first) and ``maxRetainedJobs`` (skip when the retained limit is hit),
and toggles scheduling via ``suspend``. A manual trigger stamps the
``kubeadp.io/trigger`` annotation which the controller consumes.

Every case drives the REST surface and asserts the outcome against the
independent source of truth: the child Job CRs (labelled ``kubeadp.io/cronjob``
and read back through cluster.get / list_labeled) and the CronJob CRD status.
"""

from __future__ import annotations

from framework import CaseSpec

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


def _mk(ctx, name: str, **over) -> None:
    body = {"name": name, "schedule": "*/5 * * * *",
            "agentRef": {"name": AGENT}, "description": DESCRIPTION}
    body.update(over)
    ctx.env.cluster.create_agent(AGENT, ctx.env.namespace, {"engine": "opencode"})
    code, _ = ctx.env.rest.post_json(_base(ctx), body)
    ctx.assert_true("%s.create.code" % name, code == 201, "code=%r" % code)


# ---------------------------------------------------------------------------
# J8-01 create a valid cron schedule: the CRD records schedule + jobTemplate
# ---------------------------------------------------------------------------
def run_create_valid(ctx, engine):
    name = "j8-basic"
    _mk(ctx, name)
    code, body = ctx.env.rest.get_json(_base(ctx) + "/" + name)
    ctx.assert_eq("get.code", code, 200)
    ctx.assert_eq("get.schedule", (body or {}).get("schedule"), "*/5 * * * *")
    ctx.assert_eq("get.description", (body or {}).get("jobTemplate", {}).get("description"), DESCRIPTION)
    ctx.assert_eq("get.agentRef", (body or {}).get("jobTemplate", {}).get("agentRef", {}).get("name"), AGENT)
    crd = _cron(ctx, name)
    ctx.assert_eq("crd.spec.schedule", (crd.get("spec") or {}).get("schedule"), "*/5 * * * *")
    ctx.assert_eq("crd.spec.jobTemplate.agentRef",
                  (crd.get("spec", {}).get("jobTemplate", {}).get("spec", {})).get("agentRef", {}).get("name"),
                  AGENT)


# ---------------------------------------------------------------------------
# J8-02 reject invalid schedule / policy / missing ref: no CRD is created
# ---------------------------------------------------------------------------
def run_reject_invalid(ctx, engine):
    ctx.env.cluster.create_agent(AGENT, ctx.env.namespace, {"engine": "opencode"})
    code, _ = ctx.env.rest.post_json(_base(ctx),
                                     {"name": "j8-bad-sched", "schedule": "99 * * * *",
                                      "agentRef": {"name": AGENT}})
    ctx.assert_eq("badsched.code", code, 400)
    code, _ = ctx.env.rest.post_json(_base(ctx),
                                     {"name": "j8-bad-policy", "schedule": "* * * * *",
                                      "concurrencyPolicy": "Never",
                                      "agentRef": {"name": AGENT}})
    ctx.assert_eq("badpolicy.code", code, 400)
    code, _ = ctx.env.rest.post_json(_base(ctx),
                                     {"name": "j8-no-ref", "schedule": "* * * * *"})
    ctx.assert_eq("noreference.code", code, 400)
    ctx.assert_eq("no-ref.crd", _cron(ctx, "j8-no-ref"), None)
    ctx.assert_eq("bad-sched.crd", _cron(ctx, "j8-bad-sched"), None)


# ---------------------------------------------------------------------------
# J8-03 default concurrencyPolicy is Allow: two triggers create two active jobs
# ---------------------------------------------------------------------------
def run_default_allow(ctx, engine):
    name = "j8-allow"
    _mk(ctx, name)
    code, _ = ctx.env.rest.post_json(_base(ctx) + "/" + name + "/trigger", {})
    ctx.assert_eq("trigger1.code", code, 200)
    code, _ = ctx.env.rest.post_json(_base(ctx) + "/" + name + "/trigger", {})
    ctx.assert_eq("trigger2.code", code, 200)
    kids = _children(ctx, name)
    ctx.assert_true("allow.child_count", len(kids) == 2, "kids=%r" % kids)
    for j in kids:
        ctx.assert_eq("allow.child.phase", (j.get("status") or {}).get("phase"), "Running")
    ctx.assert_eq("allow.totalExecutions",
                  (_cron(ctx, name).get("status") or {}).get("totalExecutions"), 2)


# ---------------------------------------------------------------------------
# J8-04 Forbid: a trigger while a child is active is skipped (no new child)
# ---------------------------------------------------------------------------
def run_forbid_skip(ctx, engine):
    name = "j8-forbid"
    _mk(ctx, name, concurrencyPolicy="Forbid")
    ctx.env.rest.post_json(_base(ctx) + "/" + name + "/trigger", {})
    ctx.assert_true("forbid.first_child", len(_children(ctx, name)) == 1,
                    "kids=%r" % _children(ctx, name))
    code, _ = ctx.env.rest.post_json(_base(ctx) + "/" + name + "/trigger", {})
    ctx.assert_eq("forbid.trigger2.code", code, 200)
    ctx.assert_true("forbid.child_count_unchanged", len(_children(ctx, name)) == 1,
                    "kids=%r" % _children(ctx, name))
    conds = (_cron(ctx, name).get("status") or {}).get("conditions") or []
    ctx.assert_true("forbid.activejob.cond",
                    any((c or {}).get("reason") == "ActiveJobExists" for c in conds),
                    "conds=%r" % conds)


# ---------------------------------------------------------------------------
# J8-05 Replace: a trigger stops the active child and creates a new one
# ---------------------------------------------------------------------------
def run_replace(ctx, engine):
    name = "j8-replace"
    _mk(ctx, name, concurrencyPolicy="Replace")
    ctx.env.rest.post_json(_base(ctx) + "/" + name + "/trigger", {})
    kids0 = _children(ctx, name)
    old = kids0[0]["metadata"]["name"] if kids0 else ""
    ctx.env.rest.post_json(_base(ctx) + "/" + name + "/trigger", {})
    kids = _children(ctx, name)
    ctx.assert_true("replace.child_count", len(kids) == 2, "kids=%r" % kids)
    old_job = _job(ctx, old) or {}
    ctx.assert_eq("replace.old.stopped",
                  (old_job.get("metadata", {}).get("annotations") or {}).get("kubeadp.io/stop"),
                  "true")
    ctx.assert_eq("replace.old.phase", (old_job.get("status") or {}).get("phase"), "Completed")
    new = [j for j in kids if j["metadata"]["name"] != old]
    ctx.assert_true("replace.new.present", len(new) == 1, "kids=%r" % kids)
    ctx.assert_eq("replace.new.phase", (new[0].get("status") or {}).get("phase"), "Running")


# ---------------------------------------------------------------------------
# J8-06 maxRetainedJobs: a trigger at the retained limit is skipped
# ---------------------------------------------------------------------------
def run_max_retained(ctx, engine):
    name = "j8-retained"
    _mk(ctx, name, maxRetainedJobs=1)
    ctx.env.rest.post_json(_base(ctx) + "/" + name + "/trigger", {})
    ctx.assert_true("retained.first_child", len(_children(ctx, name)) == 1,
                    "kids=%r" % _children(ctx, name))
    code, _ = ctx.env.rest.post_json(_base(ctx) + "/" + name + "/trigger", {})
    ctx.assert_eq("retained.trigger2.code", code, 200)
    ctx.assert_true("retained.child_count_unchanged", len(_children(ctx, name)) == 1,
                    "kids=%r" % _children(ctx, name))
    conds = (_cron(ctx, name).get("status") or {}).get("conditions") or []
    ctx.assert_true("retained.maxreached.cond",
                    any((c or {}).get("reason") == "MaxRetainedJobsReached" for c in conds),
                    "conds=%r" % conds)


# ---------------------------------------------------------------------------
# J8-07 suspend stops scheduling; resume restores it
# ---------------------------------------------------------------------------
def run_suspend_resume(ctx, engine):
    name = "j8-suspend"
    _mk(ctx, name)
    code, body = ctx.env.rest.post_json(_base(ctx) + "/" + name + "/suspend", {})
    ctx.assert_eq("suspend.code", code, 200)
    ctx.assert_eq("suspend.flag", (body or {}).get("suspend"), True)
    ctx.env.rest.post_json(_base(ctx) + "/" + name + "/trigger", {})
    ctx.assert_true("suspended.no_child", len(_children(ctx, name)) == 0,
                    "kids=%r" % _children(ctx, name))
    code, body = ctx.env.rest.post_json(_base(ctx) + "/" + name + "/resume", {})
    ctx.assert_eq("resume.code", code, 200)
    ctx.assert_eq("resume.flag", (body or {}).get("suspend"), False)
    ctx.env.rest.post_json(_base(ctx) + "/" + name + "/trigger", {})
    ctx.assert_true("resumed.child_created", len(_children(ctx, name)) == 1,
                    "kids=%r" % _children(ctx, name))


# ---------------------------------------------------------------------------
# J8-08 history: triggers create labeled child Jobs, newest first
# ---------------------------------------------------------------------------
def run_history(ctx, engine):
    name = "j8-history"
    _mk(ctx, name)
    ctx.env.rest.post_json(_base(ctx) + "/" + name + "/trigger", {})
    ctx.env.rest.post_json(_base(ctx) + "/" + name + "/trigger", {})
    code, body = ctx.env.rest.get_json(_base(ctx) + "/" + name + "/history")
    ctx.assert_eq("history.code", code, 200)
    ctx.assert_eq("history.total", (body or {}).get("total"), 2)
    kids = _children(ctx, name)
    kids_sorted = sorted(kids,
                         key=lambda j: (j.get("metadata") or {}).get("creationTimestamp", ""),
                         reverse=True)
    hist = (body or {}).get("jobs") or []
    ctx.assert_true("history.first_name", len(hist) >= 1 and len(kids_sorted) >= 1,
                    "hist=%r kids=%r" % (hist, kids_sorted))
    ctx.assert_eq("history.first_name.match", hist[0].get("name"), kids_sorted[0]["metadata"]["name"])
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
             "or a missing agentRef/templateRef is 400 and no CRD is created.",
             run=run_reject_invalid),
    CaseSpec(case_id="J8-03", title="default concurrencyPolicy is Allow",
             journey="J8", description="two triggers with the default policy create two "
             "active child Jobs; totalExecutions increments.",
             run=run_default_allow),
    CaseSpec(case_id="J8-04", title="Forbid skips a trigger while a child is active",
             journey="J8", description="concurrencyPolicy Forbid: a second trigger while a "
             "child is active is skipped (ActiveJobExists, no new child).",
             run=run_forbid_skip),
    CaseSpec(case_id="J8-05", title="Replace stops the active child and creates a new one",
             journey="J8", description="concurrencyPolicy Replace: a trigger stops the "
             "running child (stop annotation) and creates a new one.",
             run=run_replace),
    CaseSpec(case_id="J8-06", title="maxRetainedJobs: trigger at the limit is skipped",
             journey="J8", description="a trigger that would exceed spec.maxRetainedJobs "
             "is skipped (MaxRetainedJobsReached, no new child).",
             run=run_max_retained),
    CaseSpec(case_id="J8-07", title="suspend stops scheduling, resume restores it",
             journey="J8", description="suspend: a trigger creates no child; resume: the "
             "next trigger creates one.",
             run=run_suspend_resume),
    CaseSpec(case_id="J8-08", title="history lists the child Jobs newest first",
             journey="J8", description="triggers create labeled child Jobs; /history "
             "returns them newest first with the template agentRef.",
             run=run_history),
    CaseSpec(case_id="J8-09", title="delete removes the CronJob and its child Jobs",
             journey="J8", description="DELETE -> 204; the CronJob CRD and its child Jobs "
             "are gone (GET 404, cluster.get None).",
             run=run_delete),
]
