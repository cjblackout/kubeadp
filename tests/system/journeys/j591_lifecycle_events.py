"""Journey J591: the lifecycle edge-case event reasons.

Entries (event reasons; none was proven before — the deletion/resilience
journeys prove the effects but never read the events the controller records
for them):

  DeleteSessionTimeout  a session delete cannot reach the worker in time (agentsession_apply.go:97)
  WorkerJobNotCleaned   the worker job of a deleted job could not be cleaned (job_lifecycle.go:258)

Proof: each case drives the real controller into the state that emits the
reason and reads the event back with kubectl (cluster.events_for is the
independent record of what the controller emitted; the stub records nothing,
so every case fails against the stub).  Effects are asserted on top of the
event: the session that is deleted anyway after the timeout, and the job that
is deleted anyway after the failed clean.  Controllers work after the request,
so every state is polled with a bounded wait that reports the last state seen.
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

BUSY = "j4_busy"  # stays running, holding its capacity slot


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


def _wait_gone(ctx, kind, name, timeout_s, label):
    ns = _ns(ctx)

    def _ok():
        obj = ctx.env.cluster.get(kind, name, ns)
        return True if not obj else None

    try:
        poll_until(_ok, timeout=timeout_s, interval=5.0, desc=label + " deleted")
    except Exception:
        obj = ctx.env.cluster.get(kind, name, ns)
        ctx.assert_true(
            label + " gone", False,
            "timed out after %ds waiting for %s/%s to be deleted; last object: %r"
            % (timeout_s, kind, name, (obj or {}).get("metadata")))


def _case_session_delete_timeout(ctx, engine):
    if ctx.env.mode != "real":
        ctx.assert_eq("j591.1.offline.skipped", ctx.env.mode, "fake")
        return
    """A session delete that cannot reach a suspended agent's worker times out."""
    ns = _ns(ctx)
    agent = "j591-sess-%s" % engine
    sess = "j591-sess-%s" % engine
    with CleanupStack() as cleanup:
        ctx.env.cluster.create_agent(agent, ns, {"engine": engine})
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "agent " + agent)
        code, body = ctx.env.rest.post_json(
            "/api/v1/namespaces/%s/agentsessions" % ns,
            {"name": sess, "agentName": agent, "project": "mock-project",
             "model": "mock-model-a", "spec": {"acceptTerms": True}})
        ctx.assert_eq("j591-01 session created", code, 201,
                      "POST agentsessions: %r" % (body,))
        last = [None]

        def _created():
            obj = ctx.env.cluster.get("agentsession", sess, ns)
            last[0] = obj
            return obj

        try:
            poll_until(_created, timeout=120, interval=5.0,
                       desc="j591-01 session object stored")
        except Exception:
            ctx.assert_true(
                "j591-01 session stored", False,
                "timed out waiting for the session object; last: %r" % (last[0],))
        # A suspended agent has no worker pod: the delete path can only
        # requeue until the session delete timeout.
        obj = ctx.env.cluster.get("agent", agent, ns)
        obj.setdefault("spec", {})["suspend"] = True
        ctx.env.cluster.put(obj)
        last = [None]

        def _no_pods():
            pods = ctx.env.cluster.list_labeled("pod", ns, "kubeadp.io/agent", agent)
            last[0] = [p.get("metadata", {}).get("name") for p in pods]
            return True if not pods else None

        try:
            poll_until(_no_pods, timeout=120, interval=5.0,
                       desc="j591-01 agent pods gone (suspended)")
        except Exception:
            ctx.assert_true(
                "j591-01 agent suspended", False,
                "timed out waiting for the agent's pods to go away; last pods: %r"
                % (last[0],))
        # rest.delete returns the raw tuple (status, headers, body-bytes).
        code, _headers, body = ctx.env.rest.delete(
            "/api/v1/namespaces/%s/agentsessions/%s" % (ns, sess))
        ctx.assert_eq("j591-01 session delete", code, 204,
                      body.decode("utf-8", "replace") if isinstance(body, (bytes, bytearray)) else str(body))
        # The deletion cannot reach the worker and gives up after its timeout,
        # recording why before the session is deleted anyway.
        _wait_event(ctx, "agentsession", sess, "DeleteSessionTimeout", 300,
                    "j591-01 session delete timed out")
        _wait_gone(ctx, "agentsession", sess, 120, "j591-01 session")
        ctx.prove("agentsession", "J591-01 session deleted after timeout",
                  ctx.env.cluster.get("agentsession", sess, ns), None,
                  "the session is deleted anyway after the worker was unreachable")


def _case_worker_job_not_cleaned(ctx, engine):
    if ctx.env.mode != "real":
        ctx.assert_eq("j591.2.offline.skipped", ctx.env.mode, "fake")
        return
    """A deleted job whose worker worktree cannot be removed is reported as not cleaned."""
    ns = _ns(ctx)
    agent = "j591-clean-%s" % engine
    with CleanupStack() as cleanup:
        ctx.env.cluster.create_agent(agent, ns, {"engine": engine})
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "agent " + agent)
        job = ctx.env.create_job(ctx.case.case_id, engine, BUSY,
                                 "scenario:%s" % BUSY, agent=agent,
                                 wait_terminal=False)
        name = job["metadata"]["name"]
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", name, ns), "job " + name)
        _wait_phase(ctx, "job", name, "Running", 180, "j591-02 held job running")
        fresh = ctx.env.cluster.get("job", name, ns)
        worker_id = (fresh.get("status") or {}).get("jobId")
        ctx.assert_regex("j591-02 worker job id", r"^[0-9a-f]{12}$", worker_id or "")
        agent_obj = ctx.env.cluster.get("agent", agent, ns)
        workspace = (agent_obj.get("spec") or {}).get("workspaceDir") or "/workspace"
        project = (fresh.get("spec") or {}).get("project") or "mock-project"
        # Make the worker's worktree unremovable: the finalizer's clean step
        # can kill the run but cannot delete the directory.
        pod, container = ctx.env.cluster.agent_server_pod(agent, ns)
        tree = "%s/%s/jobs/%s" % (workspace, project, worker_id)
        ctx.env.cluster.exec_in_pod(
            pod, ns, ["bash", "-c", "chmod 000 " + tree], container)
        # Confirm the injection took: the worker is non-root (uid 1000), so it
        # must not be able to remove the chmod 000 directory. If it can (the
        # clean runs as root or the volume ignores the mode), the case would
        # wait in vain for WorkerJobNotCleaned: fail fast instead.
        ref = ctx.env.cluster.exec_in_pod(
            pod, ns,
            ["bash", "-c",
             "rm -rf %s 2>/dev/null; if [ -d %s ]; then echo REFUSED; else echo REMOVED; fi"
             % (tree, tree)],
            container)
        ctx.prove("job", "J591-02 the unremovable worktree is refused by the worker user",
                  (ref or "").strip(), "REFUSED",
                  "a non-root worker cannot remove a chmod 000 run directory")
        code, _headers, body = ctx.env.rest.delete(
            "/api/v1/namespaces/%s/jobs/%s" % (ns, name))
        ctx.assert_eq("j591-02 job delete", code, 204,
                      body.decode("utf-8", "replace") if isinstance(body, (bytes, bytearray)) else str(body))
        # The kill succeeds, the clean fails, and the controller records it
        # before deleting the job anyway (a worker that is down does not
        # block the deletion).
        _wait_event(ctx, "job", name, "WorkerJobNotCleaned", 120,
                    "j591-02 worker job not cleaned")
        _wait_gone(ctx, "job", name, 120, "j591-02 job")
        ctx.prove("job", "J591-02 job deleted despite the failed clean",
                  ctx.env.cluster.get("job", name, ns), None,
                  "the job is deleted anyway after the failed clean")


def _case_pending_job_cleanup_and_events(ctx, engine):
    if ctx.env.mode != "real":
        ctx.assert_eq("j591.3.offline.skipped", ctx.env.mode, "fake")
        return
    """Deleting a job while its agent is suspended queues cleanup until resume."""
    ns = _ns(ctx)
    agent = "j591-clean-%s" % engine
    with CleanupStack() as cleanup:
        ctx.env.cluster.create_agent(agent, ns, {"engine": engine})
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "agent " + agent)
        job = ctx.env.create_job(
            ctx.case.case_id, engine, BUSY, "scenario:%s" % BUSY, agent=agent,
            wait_terminal=False)
        name = job["metadata"]["name"]
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", name, ns), "job " + name)
        _wait_phase(ctx, "job", name, "Running", 180, "j591-03 job running")
        _wait_event(ctx, "agent", agent, "Ready", 120, "j591-03 agent ready")
        fresh_job = ctx.env.cluster.get("job", name, ns) or {}
        worker_id = ((fresh_job.get("status") or {}).get("jobId") or "")
        ctx.assert_eq("j591-03 worker jobId recorded", worker_id != "", True,
                      detail="expected status.jobId on %s" % name)

        # Suspend the agent so deleting the job cannot reach the worker and
        # must enqueue the worker job id in kubeadp.io/pending-job-cleanups
        # (job_lifecycle.go:33,357).
        ag = ctx.env.cluster.get("agent", agent, ns)
        ag.setdefault("spec", {})["suspend"] = True
        ctx.env.cluster.put(ag)

        def _no_pods():
            return not ctx.env.cluster.list_labeled("pod", ns, "kubeadp.io/agent", agent)

        poll_until(_no_pods, timeout=120, interval=5.0,
                   desc="j591-03 agent pods gone (suspended)")
        _wait_event(ctx, "agent", agent, "NotReady", 120, "j591-03 agent not ready")

        code, _headers, body = ctx.env.rest.delete(
            "/api/v1/namespaces/%s/jobs/%s" % (ns, name))
        ctx.assert_eq("j591-03 job delete", code, 204,
                      body.decode("utf-8", "replace") if isinstance(body, (bytes, bytearray)) else str(body))
        _wait_gone(ctx, "job", name, 120, "j591-03 job")

        pending_key = "kubeadp.io/pending-job-cleanups"

        def _queued():
            a = ctx.env.cluster.get("agent", agent, ns) or {}
            raw = ((a.get("metadata") or {}).get("annotations") or {}).get(pending_key, "")
            if not raw:
                return None
            ids = json.loads(raw)
            return ids if worker_id in ids else None

        queued_ids = poll_until(_queued, timeout=120, interval=5.0,
                                desc="j591-03 pending-job-cleanups annotation")
        ctx.prove_in("kubeadp_io", pending_key, worker_id, queued_ids,
                     label="j591-03.pending-job-cleanups")

        # Resume the agent: the controller drains the queued cleanup and emits
        # WorkerJobCleaned (job_lifecycle.go:439,479), then deletes the annotation.
        ag = ctx.env.cluster.get("agent", agent, ns)
        ag.setdefault("spec", {})["suspend"] = False
        ctx.env.cluster.put(ag)
        _wait_event(ctx, "agent", agent, "WorkerJobCleaned", 240,
                    "j591-03 worker job cleaned")

        def _cleared():
            a = ctx.env.cluster.get("agent", agent, ns) or {}
            return ((a.get("metadata") or {}).get("annotations") or {}).get(pending_key, "") == ""

        cleared = poll_until(_cleared, timeout=60, interval=5.0,
                             desc="j591-03 pending-job-cleanups cleared")
        ctx.assert_eq("j591-03.pending-job-cleanups.cleared", cleared, True,
                      detail="pending-job-cleanups annotation was not cleared after drain")


CASES = [
    CaseSpec(case_id="J591-01", title="A session delete that cannot reach the worker times out",
             journey="J591",
             description="Deleting a session while its agent is suspended (no worker "
                         "pod) makes the live delete requeue until its timeout; the "
                         "controller records the DeleteSessionTimeout event and the "
                         "session is deleted anyway.",
             run=_case_session_delete_timeout),
    CaseSpec(case_id="J591-02", title="A deleted job whose worktree cannot be removed is reported",
             journey="J591",
             description="Deleting a running job whose worker worktree has been made "
                         "unremovable kills the run but fails the clean; the "
                         "controller records the WorkerJobNotCleaned event and the "
                         "job is deleted anyway.",
             run=_case_worker_job_not_cleaned),
    CaseSpec(case_id="J591-03", title="A job deleted while its agent is suspended is cleaned on resume",
             journey="J591",
             description="Deleting a running job while its agent is suspended records "
                         "the worker job id in kubeadp.io/pending-job-cleanups; "
                         "resuming the agent drains the cleanup, emits "
                         "WorkerJobCleaned and clears the annotation.",
             run=_case_pending_job_cleanup_and_events),
]
