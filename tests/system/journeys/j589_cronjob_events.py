"""Journey J589: the CronJob scheduling event reasons.

Entries (event reasons; none was proven before — the cron journeys prove the
scheduling effects but never read the events the controller records for them):

  MissedDeadline  a schedule fired past its starting deadline   (cronjob_controller.go:221)
  RunSkipped      a scheduled run was refused at admission       (cronjob_controller.go:281)

Proof: each case drives the real CronJob controller into the state that emits
the reason and reads the event back with kubectl (cluster.events_for is the
independent record of what the controller emitted; the stub records nothing, so
every case fails against the stub).  Effects are asserted on top of the event
(the condition the controller sets for the same reason).  Controllers work
after the request, so every state is polled with a bounded wait that reports
the last state seen.
"""

from __future__ import annotations

import pathlib
import sys
import time

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec
from lib.cleanup import CleanupStack
from lib.wait import poll_until

USAGE = "j9_usage"  # reports 2304 tokens when it finishes (2048 in + 256 out)


def _ns(ctx):
    return ctx.env.namespace


def _cronjob(ns, name, agent, scenario, max_retained,
             starting_deadline=None, suspend=False, concurrency=None):
    spec = {
        "schedule": "* * * * *",
        "maxRetainedJobs": max_retained,
        "suspend": suspend,
        "jobTemplate": {"spec": {
            "agentRef": {"name": agent},
            "project": "mock-project",
            "model": "mock-model-a",
            "description": "scenario:%s" % scenario,
        }},
    }
    if starting_deadline is not None:
        spec["startingDeadlineSeconds"] = starting_deadline
    if concurrency is not None:
        spec["concurrencyPolicy"] = concurrency
    return {"apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob",
            "metadata": {"name": name, "namespace": ns}, "spec": spec}


def _condition(cobj, ctype):
    for c in (cobj.get("status") or {}).get("conditions") or []:
        if c.get("type") == ctype:
            return c
    return None


def _wait_event(ctx, kind, name, reason, timeout_s, label):
    ns = _ns(ctx)
    last = [None]

    def _ok():
        reasons = ctx.env.cluster.events_for(kind, name, ns)
        last[0] = reasons
        return reasons if reason in reasons else None

    try:
        found = poll_until(_ok, timeout=timeout_s, interval=5.0,
                           desc="%s event %s" % (label, reason))
    except Exception:
        ctx.assert_true(
            label + " event " + reason, False,
            "timed out after %ds waiting for the %s event on %s/%s; last reasons: %r"
            % (timeout_s, reason, kind, name, last[0]))
        return
    ctx.prove_in("event", reason, reason, found, label + ".event." + reason)


def _case_missed_deadline(ctx, engine):
    if ctx.env.mode != "real":
        ctx.assert_eq("j589.1.offline.skipped", ctx.env.mode, "fake")
        return
    """A suspended CronJob resumes with the last boundary past its start deadline."""
    ns = _ns(ctx)
    agent = "j589-missed-%s" % engine
    cron = "j589-missed-%s" % engine
    with CleanupStack() as cleanup:
        ctx.env.cluster.create_agent(agent, ns, {"engine": engine})
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "agent " + agent)
        ctx.env.cluster.apply(_cronjob(ns, cron, agent, "noop", 1,
                                       starting_deadline=1, suspend=True))
        cleanup.add(lambda: ctx.env.cluster.delete_kind("cronjob", cron, ns),
                    "cronjob " + cron)
        # Resume only after a minute boundary that is already past the 1s
        # starting deadline: the first reconcile then has a missed boundary.
        while 60 - (int(time.time()) % 60) < 4:
            time.sleep(1)
        time.sleep(61 - (int(time.time()) % 60) + 2)
        obj = ctx.env.cluster.get("cronjob", cron, ns)
        obj["spec"]["suspend"] = False
        ctx.env.cluster.put(obj)
        _wait_event(ctx, "cronjob", cron, "MissedDeadline", 120,
                    "j589-01 missed deadline")
        last = [None]

        def _cond():
            cobj = ctx.env.cluster.get("cronjob", cron, ns)
            cond = _condition(cobj, "Ready")
            last[0] = (cobj.get("status") or {}).get("conditions")
            return cond if cond and cond.get("reason") == "MissedDeadline" else None

        try:
            poll_until(_cond, timeout=60, interval=5.0,
                       desc="j589-01 Ready condition reason MissedDeadline")
        except Exception:
            ctx.assert_true(
                "j589-01 Ready condition", False,
                "timed out waiting for the Ready condition to carry reason "
                "MissedDeadline; last conditions: %r" % (last[0],))
        ctx.prove_condition(
            "CronJob", "Ready", "True", "MissedDeadline",
            _condition(ctx.env.cluster.get("cronjob", cron, ns), "Ready"),
            label="j589-01.ready.missed")


def _case_run_skipped(ctx, engine):
    if ctx.env.mode != "real":
        ctx.assert_eq("j589.2.offline.skipped", ctx.env.mode, "fake")
        return
    """A quota that a run exhausts makes the next scheduled run refused."""
    ns = _ns(ctx)
    agent = "j589-quota-%s" % engine
    cron = "j589-skipped-%s" % engine
    with CleanupStack() as cleanup:
        ctx.env.cluster.create_agent(agent, ns, {
            "engine": engine,
            "quota": {"provider": {"enforcement": "Strict",
                                   "budgets": {"fiveHour": {"tokens": 2000}}}}})
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "agent " + agent)
        ctx.env.cluster.apply(_cronjob(ns, cron, agent, USAGE, 10))
        cleanup.add(lambda: ctx.env.cluster.delete_kind("cronjob", cron, ns),
                    "cronjob " + cron)

        def _jobs():
            return ctx.env.cluster.list_labeled("job", ns,
                                                "kubeadp.io/cronjob", cron)

        # The first scheduled run is admitted (empty ledger) and reports 2304
        # tokens, more than the 2000 budget, when it finishes.
        last = [None]

        def _finished():
            jobs = _jobs()
            last[0] = [j.get("metadata", {}).get("name") for j in jobs]
            for j in jobs:
                if _phase_of(j) == "Completed":
                    return jobs
            return None

        try:
            poll_until(_finished, timeout=300, interval=5.0,
                       desc="j589-02 first scheduled job finished")
        except Exception:
            ctx.assert_true(
                "j589-02 first scheduled job", False,
                "timed out waiting for the first scheduled job to finish; "
                "jobs so far: %r" % (last[0],))
        # The next run is created with the ledger over budget. The controller
        # only refreshes held-Job quota snapshots every 10m
        # (internal/controller/quota_gate.go:32 heldQuotaRefreshInterval), so
        # trigger an explicit refresh through the product API first.
        rc, rb = ctx.env.rest.post_json(
            "/api/v1/namespaces/%s/agents/%s/quota/refresh" % (ns, agent), {})
        ctx.assert_true("j589-02 quota refresh", 200 <= rc < 300,
                        "quota refresh failed (code=%s body=%r)" % (rc, rb))
        # The next scheduled run is then refused by the admission webhook and
        # the controller records RunSkipped (cronjob_controller.go:270-285).
        _wait_event(ctx, "cronjob", cron, "RunSkipped", 300, "j589-02 run skipped")
        last = [None]

        def _cond():
            cobj = ctx.env.cluster.get("cronjob", cron, ns)
            cond = _condition(cobj, "Ready")
            last[0] = (cobj.get("status") or {}).get("conditions")
            return cond if cond and cond.get("reason") == "RunSkipped" else None

        try:
            poll_until(_cond, timeout=60, interval=5.0,
                       desc="j589-02 Ready condition reason RunSkipped")
        except Exception:
            ctx.assert_true(
                "j589-02 Ready condition", False,
                "timed out waiting for the Ready condition to carry reason "
                "RunSkipped; last conditions: %r" % (last[0],))
        ctx.prove_condition(
            "CronJob", "Ready", "False", "RunSkipped",
            _condition(ctx.env.cluster.get("cronjob", cron, ns), "Ready"),
            label="j589-02.ready.skipped")


def _case_job_still_active(ctx, engine):
    if ctx.env.mode != "real":
        ctx.assert_eq("j589.3.offline.skipped", ctx.env.mode, "fake")
        return
    """A Forbid CronJob with a running child emits JobStillActive on the next tick."""
    ns = _ns(ctx)
    agent = "j589-active-%s" % engine
    cron = "j589-active-%s" % engine
    with CleanupStack() as cleanup:
        ctx.env.cluster.create_agent(agent, ns, {"engine": engine})
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "agent " + agent)
        ctx.env.cluster.apply(_cronjob(ns, cron, agent, "j4_busy", 5,
                                       concurrency="Forbid"))
        cleanup.add(lambda: ctx.env.cluster.delete_kind("cronjob", cron, ns),
                    "cronjob " + cron)
        # First scheduled job stays running (j4_busy).
        poll_until(lambda: any(_phase_of(j) == "Running"
                               for j in ctx.env.cluster.list_labeled(
                                   "job", ns, "kubeadp.io/cronjob", cron)),
                   timeout=180, interval=5.0,
                   desc="j589-03 first scheduled job running")
        # Next minute boundary hits concurrencyPolicy=Forbid and emits
        # JobStillActive (cronjob_controller.go:262-263).
        _wait_event(ctx, "cronjob", cron, "JobStillActive", 180,
                    "j589-03 job still active")
        ctx.prove_condition(
            "CronJob", "Ready", "True", "ActiveJobExists",
            _condition(ctx.env.cluster.get("cronjob", cron, ns), "Ready"),
            label="j589-03.ready.active")


def _phase_of(obj):
    return ((obj or {}).get("status") or {}).get("phase")


CASES = [
    CaseSpec(case_id="J589-01", title="A schedule past its starting deadline is recorded as missed",
             journey="J589",
             description="A CronJob suspended over a minute boundary resumes with the "
                         "last boundary already past its 1s starting deadline; the "
                         "controller records the MissedDeadline event and the Ready "
                         "condition reason on the CronJob.",
             run=_case_missed_deadline),
    CaseSpec(case_id="J589-02", title="A scheduled run refused by the quota is recorded as skipped",
             journey="J589",
             description="A CronJob whose runs exhaust the agent's strict provider "
                         "quota on the first run gets the next scheduled run refused "
                         "at admission; the controller records the RunSkipped event "
                         "and the Ready condition reason on the CronJob.",
             run=_case_run_skipped),
    CaseSpec(case_id="J589-03", title="A Forbid CronJob with a running child emits JobStillActive",
             journey="J589",
             description="A CronJob with concurrencyPolicy Forbid whose first "
                         "scheduled job stays running emits JobStillActive and "
                         "sets Ready=True/ActiveJobExists on the next tick.",
             run=_case_job_still_active),
]
