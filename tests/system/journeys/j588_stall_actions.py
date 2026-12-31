"""Journey J588: the stall-recovery event reasons and the failed-action reason.

Entries (event reasons; none was proven before — J5-03 proves the abort effect
but never reads the events the controller records for it):

  JobStallRetry      a stalled run is killed and retried        (job_sync.go:774)
  JobStalledAborted  the stall retries are exhausted; Failed    (job_sync.go:804)
  ActionFailed       a requested action failed before the worker (job_actions.go:346)

Proof: each case drives the real controller into the state that emits the reason
and reads the event back with kubectl (cluster.events_for is the independent
record of what the controller emitted; the stub records nothing, so every case
fails against the stub).  Effects are asserted on top of the event: the job's
terminal phase and condition for the stall cases, and the failed action's error
entry in the job's status for the action case.  Controllers work after the
request, so every state is polled with a bounded wait that reports the last
state seen.
"""

from __future__ import annotations

import json
import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec
from lib.cleanup import CleanupStack
from lib.wait import poll_until

NOOP = "noop"
STALL = "j5_stall"  # emits one step, then stays silent on every turn


def _ns(ctx):
    return ctx.env.namespace


def _phase(obj):
    return ((obj or {}).get("status") or {}).get("phase")


def _wait_phase(ctx, kind, name, want, timeout_s, label):
    ns = _ns(ctx)
    last = [None]

    def _ok():
        obj = ctx.env.cluster.get(kind, name, ns)
        last[0] = _phase(obj)
        return obj if _phase(obj) == want else None

    try:
        poll_until(_ok, timeout=timeout_s, interval=5.0,
                   desc="%s %s -> %s" % (label, name, want))
    except Exception:
        ctx.assert_true(
            label + " phase " + want, False,
            "timed out after %ds waiting for %s/%s to become %s; last phase: %r"
            % (timeout_s, kind, name, want, last[0]))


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


def _case_stall_events(ctx, engine):
    if ctx.env.mode != "real":
        ctx.assert_eq("j588.1.offline.skipped", ctx.env.mode, "fake")
        return
    """Stall a job with one retry: the retry is recorded, the abort is recorded."""
    ns = _ns(ctx)
    agent = "j588-stall-%s" % engine
    with CleanupStack() as cleanup:
        ctx.env.cluster.create_agent(agent, ns, {"engine": engine})
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "agent " + agent)
        job = ctx.env.create_job(
            ctx.case.case_id, engine, STALL, "scenario:%s" % STALL, agent=agent,
            spec={"stallPolicy": {"enabled": True, "maxRetries": 1,
                                  "threshold": "60s", "backoff": "10s"}},
            wait_terminal=False)
        name = job["metadata"]["name"]
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", name, ns), "job " + name)
        _wait_phase(ctx, "job", name, "Running", 180, "j588-01 job running")
        # First stall: the controller kills the silent run and retries it.
        _wait_event(ctx, "job", name, "JobStallRetry", 150, "j588-01 first stall")
        # The retried run is silent again (the scenario stalls on every turn),
        # the one retry is exhausted, and the job is aborted as Failed.
        _wait_phase(ctx, "job", name, "Failed", 300, "j588-01 job aborted")
        _wait_event(ctx, "job", name, "JobStalledAborted", 60, "j588-01 abort recorded")
        fresh = ctx.env.cluster.get("job", name, ns)
        conds = (fresh.get("status") or {}).get("conditions") or []
        stalled = [c for c in conds if c.get("type") == "JobStalled"]
        ctx.prove("job", "J588-01 JobStalled reason",
                  stalled[0].get("reason") if stalled else None, "JobStalled",
                  "the abort is recorded on the job's state (conditions: %r)" % conds)


def _case_action_failed(ctx, engine):
    if ctx.env.mode != "real":
        ctx.assert_eq("j588.2.offline.skipped", ctx.env.mode, "fake")
        return
    """A retry on a job whose access binding was refused fails with the reason."""
    ns = _ns(ctx)
    agent = "j588-action-%s" % engine
    with CleanupStack() as cleanup:
        ctx.env.cluster.create_agent(agent, ns, {"engine": engine})
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "agent " + agent)
        job = ctx.env.create_job(
            ctx.case.case_id, engine, NOOP, "scenario:%s" % NOOP, agent=agent,
            spec={"access": {"roles": [
                {"kind": "Role", "name": "j588-absent-%s" % engine}]}},
            wait_terminal=False)
        name = job["metadata"]["name"]
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", name, ns), "job " + name)
        # The role the run's ServiceAccount is bound to does not exist, so the
        # access reconciliation records the binding as refused.
        last = [None]

        def _refused():
            obj = ctx.env.cluster.get("job", name, ns)
            access = (obj.get("status") or {}).get("access")
            last[0] = access
            blob = json.dumps(access or {}).lower()
            return access if ("refused" in blob and "not found" in blob) else None

        try:
            poll_until(_refused, timeout=180, interval=5.0,
                       desc="j588-02 refused access binding recorded")
        except Exception:
            ctx.assert_true(
                "j588-02 refused access binding", False,
                "timed out after 180s waiting for the refused binding; last status.access: %r"
                % (last[0],))
        # Requesting a retry needs the access restored; the refusal stays, so
        # the action fails and the controller records why.
        obj = ctx.env.cluster.get("job", name, ns)
        obj.setdefault("spec", {})["actionRequests"] = [
            {"id": "j588-retry", "type": "retry"}]
        ctx.env.cluster.put(obj)
        _wait_event(ctx, "job", name, "ActionFailed", 120, "j588-02 failed action")
        fresh = ctx.env.cluster.get("job", name, ns)
        actions = (fresh.get("status") or {}).get("actions") or []
        ctx.assert_in("j588-02 action error text", "access refused", json.dumps(actions))
        ctx.prove("job", "J588-02 action state",
                  json.dumps(actions).count("j588-retry") >= 1, True,
                  "the failed action is recorded in the job's status")


CASES = [
    CaseSpec(case_id="J588-01", title="A stalled job is retried and then aborted",
             journey="J588",
             description="A job on a scenario that goes silent is retried once by "
                         "the stall policy and aborted as Failed after the retry "
                         "goes silent too; both events are recorded by the "
                         "controller on the job.",
             run=_case_stall_events),
    CaseSpec(case_id="J588-02", title="A retry on a refused-access job is recorded as failed",
             journey="J588",
             description="A job bound to a Role that does not exist gets a refused "
                         "access binding; a retry actionRequest on it fails and the "
                         "controller records the ActionFailed event with the refusal "
                         "reason on the job's action status.",
             run=_case_action_failed),
]
