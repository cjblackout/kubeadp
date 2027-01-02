"""Journey J457: the job sequences a broken or long-running day produces.

A run whose model fails ends Failed and a retry of it goes back to Queued
(internal/controller/job_actions.go retry resets the run), a long-running
run can be forked while it is Running - the child starts from the parent's
worktree and runs on its own (internal/controller/job_actions.go fork,
label kubeadp.io/forked-from). The transitions are read back from the Job
CRD after each step.
"""

from __future__ import annotations

from framework import CaseSpec
from lib.cleanup import CleanupStack
from lib.wait import poll_until
from truth import job_state

ENGINES = ["opencode", "claude-code", "antigravity"]
AGENT = "mock-agent"
_FORKED = "kubeadp.io/forked-from"


def _job(ctx, name):
    return ctx.env.cluster.get("job", name, ctx.env.namespace) or {}


def _phase(ctx, name):
    return job_state(_job(ctx, name))


def _poll_phase(ctx, name, want, timeout=240.0):
    last = [""]
    try:
        def _hit():
            last[0] = _phase(ctx, name)
            return last[0] if last[0] == want else None
        return poll_until(_hit, timeout=timeout, interval=3.0,
                          desc="job %s %s" % (name, want))
    except TimeoutError:
        return last[0]


def run_job_sequences(ctx, engine):
    """The model fails and the run is retried; a long run is forked."""
    ns = ctx.env.namespace
    base = "/api/v1/namespaces/%s/jobs" % ns
    cap = "sys-j457-cap-%s" % engine

    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_agent(cap, ns),
                    "delete agent " + cap)
        ctx.env.cluster.create_agent(cap, ns, {"maxConcurrentJobs": 1})
        # --- The model fails: Running --worker-fail--> Failed, then the
        # retry of the failed run goes back to Queued behind a j5_stall holder.
        failed = ctx.env.create_job(ctx.case.case_id, engine, "j5_model_error",
                                    "scenario:j5_model_error", agent=cap,
                                    wait_terminal=False)
        fname = failed["metadata"]["name"]
        cleanup.add(lambda n=fname: ctx.env.cluster.delete_job(n, ns),
                    "delete job " + fname)
        phase = _poll_phase(ctx, fname, "Failed")
        ctx.assert_eq("j457.fail.phase", phase, "Failed",
                      detail="the broken-model run ended %r" % phase)
        ctx.observe("job", "worker-fail", "Running", "Failed", key=fname,
                    observed=phase)

        # Hold the single slot so the retried job stays Queued until observed.
        holder = ctx.env.create_job(ctx.case.case_id, engine, "j5_stall",
                                    "scenario:j5_stall", agent=cap,
                                    wait_terminal=False)
        hold_name = holder["metadata"]["name"]
        cleanup.add(lambda n=hold_name: ctx.env.cluster.delete_job(n, ns),
                    "delete job " + hold_name)
        _poll_phase(ctx, hold_name, "Running", timeout=180.0)

        code, body = ctx.env.rest.post_json(
            base + "/" + fname + "/retry",
            {"prompt": "scenario:noop j457 retry of the failed run"})
        ctx.assert_eq("j457.retry.post", code, 200,
                      detail="the retry was refused: %s" % str(body)[-200:])
        ctx.prove("rest", "POST " + base + "/" + fname + "/retry",
                  (body or {}).get("status"), "retried", "j457.retry.status")
        phase = _poll_phase(ctx, fname, "Queued", timeout=120.0)
        ctx.assert_eq("j457.retry.queued", phase, "Queued",
                      detail="the retried run went to %r" % phase)
        ctx.observe("job", "retry", "Failed", "Queued", key=fname,
                    observed=phase)
        ctx.env.cluster.free_job(hold_name, ns)
        _poll_phase(ctx, hold_name, "Completed", timeout=180.0)
        ctx.env.cluster.dequeue(ns, cap)
        phase = _poll_phase(ctx, fname, "Completed")
        ctx.assert_eq("j457.retry.done", phase, "Completed",
                      detail="the retried run ended %r" % phase)

        # --- The long run: a fork while it is Running produces a child
        # that runs on its own.
        held = ctx.env.create_job(ctx.case.case_id, engine, "j5_stall",
                                  "scenario:j5_stall", agent=AGENT,
                                  wait_terminal=False)
        hname = held["metadata"]["name"]
        cleanup.add(lambda n=hname: ctx.env.cluster.delete_job(n, ns),
                    "delete job " + hname)
        phase = _poll_phase(ctx, hname, "Running", timeout=180.0)
        ctx.assert_eq("j457.hold.running", phase, "Running",
                      detail="the long run never started (phase=%r)" % phase)

        code, body = ctx.env.rest.post_json(base + "/" + hname + "/fork", {})
        ctx.assert_eq("j457.fork.post", code, 200,
                      detail="the fork was refused: %s" % str(body)[-200:])
        ctx.prove("rest", "POST " + base + "/" + hname + "/fork",
                  (body or {}).get("status"), "fork requested",
                  "j457.fork.status")

        children = []
        try:
            def _child():
                nonlocal children
                children = ctx.env.cluster.list_labeled("job", ns, _FORKED,
                                                        hname)
                return children if children else None
            poll_until(_child, timeout=60.0, interval=2.0,
                       desc="forked child job")
        except TimeoutError:
            children = ctx.env.cluster.list_labeled("job", ns, _FORKED, hname)
        child = (children[0] if children else {})
        cname = (child.get("metadata") or {}).get("name", "")
        ctx.assert_eq("j457.fork.child", cname != "", True,
                      detail="no child labelled %s appeared under %s"
                             % (_FORKED, hname))
        if cname:
            cleanup.add(lambda n=cname: ctx.env.cluster.delete_job(n, ns),
                        "delete child " + cname)
            cphase = _poll_phase(ctx, cname, "Running", timeout=180.0)
            ctx.assert_eq("j457.fork.child-running", cphase != "", True,
                          detail="the child never ran (phase=%r)" % cphase)
            ctx.observe("job", "fork", "Running", "Running", key=hname,
                        observed=cphase)

        # The long run is stopped by its user; the child finishes alone.
        ctx.env.cluster.free_job(hname, ns)


CASES = [
    CaseSpec("J457-01", "a failed run is retried and a long run is forked",
             "sequences",
             "worker-fail, retry to Queued, fork while Running",
             run=run_job_sequences),
]
