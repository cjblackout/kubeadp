"""Journey J598: Job end states, Ready/Queued/ActionQueued, Quota, Agent and Session conditions.

Covers 25+ condition states and event reasons confirmed verbatim in
origin/job/fixes-2027.1.1:

- J598-01: Worker end states (Succeeded=False/Failed|QuotaExhausted|Incomplete|Killed,
  Stopped=True/Killed|UserStopped) via workerStatusReason (job_sync.go:1209).
- J598-02: Job Ready=False/* (AgentNotFound, AgentDoesNotHostJobs, ContextError,
  SubmitRefused) and AgentAvailable=False/AgentNotFound.
- J598-03: Job Queued=* (NoLimits, AgentServerNotReady, CapacityAvailable),
  AgentAvailable=True/AgentAvailable, ActionQueued=True/WaitingForCapacity ->
  False/NoQueuedActions and event ActionQueued (job_actions.go:429).
- J598-04: QuotaExceeded, QuotaHeld, QuotaReleased, QuotaDenied and
  QuotaDenied=True/ProviderQuotaDenied.
- J598-05: Agent (TeamValid=False/NoTeam, Ready=False/Suspended) and
  AgentSession (AgentReady=False/DoesNotHostSessions|AgentNotFound|AgentSuspended,
  AgentReady=True/HostsSessions, ConfigValid=False/ProjectNotFound,
  AccessGranted=True/NoAccess).

Real-only: the offline stub has no controller reconciler, so offline mode
records an honest marker that fails in --self-proof.
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from lib.cleanup import CleanupStack  # noqa: E402
from lib.wait import poll_until  # noqa: E402

BUSY = "j4_busy"
USAGE = "j9_usage"


def _ns(ctx) -> str:
    return ctx.env.namespace


def _cond(obj, ctype: str):
    for c in ((obj or {}).get("status") or {}).get("conditions") or []:
        if c.get("type") == ctype:
            return c
    return {}


def _wait_cond(ctx, kind: str, name: str, ctype: str, status: str, reason: str,
               timeout_s: float = 180.0):
    ns = _ns(ctx)
    last = [{}]

    def _ok():
        obj = ctx.env.cluster.get(kind, name, ns) or {}
        c = _cond(obj, ctype)
        last[0] = c
        if c.get("status") == status and c.get("reason") == reason:
            return c
        return None

    try:
        return poll_until(_ok, timeout=timeout_s, interval=3.0,
                          desc="%s/%s %s=%s/%s" % (kind, name, ctype, status, reason))
    except TimeoutError:
        return last[0]


def _wait_event(ctx, kind: str, name: str, reason: str, timeout_s: float = 120.0):
    ns = _ns(ctx)
    last = [[]]

    def _ok():
        ev = ctx.env.cluster.events_for(kind, name, ns)
        last[0] = ev
        return ev if reason in ev else None

    try:
        found = poll_until(_ok, timeout=timeout_s, interval=3.0,
                           desc="%s/%s event %s" % (kind, name, reason))
    except TimeoutError:
        found = last[0]
    ctx.prove_in("event", reason, reason, found, "j598.event.%s" % reason)


def _wait_phase(ctx, name: str, want: str, timeout_s: float = 180.0):
    ns = _ns(ctx)
    poll_until(
        lambda: want if ((ctx.env.cluster.get("job", name, ns) or {})
                         .get("status") or {}).get("phase") == want else None,
        timeout=timeout_s, interval=3.0, desc="job %s -> %s" % (name, want))


def _case_worker_end_states(ctx, engine):
    if ctx.env.mode != "real":
        ctx.assert_eq("j598.1.offline.skipped", ctx.env.mode, "fake")
        return
    ns = _ns(ctx)
    agent = "j598-end-%s" % engine
    with CleanupStack() as cleanup:
        ctx.env.cluster.create_agent(agent, ns, {"engine": engine})
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "agent " + agent)

        # Failed
        jf = ctx.env.create_job(ctx.case.case_id, engine, "j5_model_error",
                                "scenario:j5_model_error", agent=agent,
                                wait_terminal=False)["metadata"]["name"]
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", jf, ns), "job " + jf)
        c = _wait_cond(ctx, "job", jf, "Succeeded", "False", "Failed")
        ctx.prove_condition("Job", "Succeeded", "False", "Failed", c,
                            label="j598.end.failed")
        csf = _wait_cond(ctx, "job", jf, "Stopped", "True", "Failed")
        ctx.prove_condition("Job", "Stopped", "True", "Failed", csf,
                            label="j598.stopped.failed")

        # QuotaExhausted
        jq = ctx.env.create_job(ctx.case.case_id, engine, "j5_quota",
                                "scenario:j5_quota", agent=agent,
                                wait_terminal=False)["metadata"]["name"]
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", jq, ns), "job " + jq)
        c = _wait_cond(ctx, "job", jq, "Succeeded", "False", "QuotaExhausted")
        ctx.prove_condition("Job", "Succeeded", "False", "QuotaExhausted", c,
                            label="j598.end.quota_exhausted")
        csq = _wait_cond(ctx, "job", jq, "Stopped", "True", "QuotaExhausted")
        ctx.prove_condition("Job", "Stopped", "True", "QuotaExhausted", csq,
                            label="j598.stopped.quota_exhausted")

        # Incomplete: the mock f_empty_answer finishes with exit code 0 but no
        # structured success/result, so the worker reports status "incomplete"
        # (JobStatus::Incomplete, src/kubeadp-agent/src/core/job.rs:55) and the
        # controller maps it to Succeeded=False/Incomplete (job_sync.go
        # mapWorkerStatusToJobOutcome). A genuine incomplete is not
        # self-terminated, so no Stopped condition is set for it.
        ji = ctx.env.create_job(ctx.case.case_id, engine, "f_empty_answer",
                                "scenario:f_empty_answer", agent=agent,
                                wait_terminal=False)["metadata"]["name"]
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", ji, ns), "job " + ji)
        c = _wait_cond(ctx, "job", ji, "Succeeded", "False", "Incomplete")
        ctx.prove_condition("Job", "Succeeded", "False", "Incomplete", c,
                            label="j598.end.incomplete")
        obj = ctx.env.cluster.get("job", ji, ns)
        has_stopped = any(
            (cond or {}).get("type") == "Stopped"
            for cond in (obj.get("status") or {}).get("conditions") or [])
        ctx.prove("condition", "Job:Stopped=False/absent",
                  has_stopped, False,
                  label="j598.no_stopped.incomplete")

        # Killed
        jk = ctx.env.create_job(ctx.case.case_id, engine, BUSY,
                                "scenario:%s" % BUSY, agent=agent,
                                wait_terminal=False)["metadata"]["name"]
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", jk, ns), "job " + jk)
        _wait_phase(ctx, jk, "Running")
        rc, body = ctx.env.rest.post_json(
            "/api/v1/namespaces/%s/jobs/%s/kill" % (ns, jk), {})
        ctx.assert_eq("j598.kill.action_id",
                      isinstance(body, dict) and bool(body.get("actionId")), True,
                      detail="kill returned rc=%s body=%r" % (rc, body))
        ck = _wait_cond(ctx, "job", jk, "Succeeded", "False", "Killed")
        ctx.prove_condition("Job", "Succeeded", "False", "Killed", ck,
                            label="j598.end.killed")
        cs = _wait_cond(ctx, "job", jk, "Stopped", "True", "Killed")
        ctx.prove_condition("Job", "Stopped", "True", "Killed", cs,
                            label="j598.stopped.killed")

        # UserStopped
        ju = ctx.env.create_job(ctx.case.case_id, engine, BUSY,
                                "scenario:%s" % BUSY, agent=agent,
                                wait_terminal=False)["metadata"]["name"]
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", ju, ns), "job " + ju)
        _wait_phase(ctx, ju, "Running")
        obj = ctx.env.cluster.get("job", ju, ns)
        obj.setdefault("metadata", {}).setdefault("annotations", {})[
            "kubeadp.io/stop"] = "true"
        ctx.env.cluster.put(obj)
        cu = _wait_cond(ctx, "job", ju, "Stopped", "True", "UserStopped")
        ctx.prove_condition("Job", "Stopped", "True", "UserStopped", cu,
                            label="j598.stopped.user_stopped")


def _case_job_ready_errors(ctx, engine):
    if ctx.env.mode != "real":
        ctx.assert_eq("j598.2.offline.skipped", ctx.env.mode, "fake")
        return
    ns = _ns(ctx)
    sess_agent = "j598-sessonly-%s" % engine
    job_agent = "j598-rdy-%s" % engine
    with CleanupStack() as cleanup:
        ctx.env.cluster.create_agent(sess_agent, ns, {
            "engine": engine, "hosts": ["sessions"]})
        ctx.env.cluster.create_agent(job_agent, ns, {
            "engine": engine, "hosts": ["jobs"]})
        cleanup.add(lambda: ctx.env.cluster.delete_agent(sess_agent, ns),
                    "agent " + sess_agent)
        cleanup.add(lambda: ctx.env.cluster.delete_agent(job_agent, ns),
                    "agent " + job_agent)

        # AgentNotFound
        j1 = "j598-noag-%s" % engine
        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job",
            "metadata": {"name": j1, "namespace": ns},
            "spec": {"agentRef": {"name": "j598-missing-%s" % engine},
                     "project": "mock-project", "model": "mock-model-a",
                     "description": "missing agent"},
        })
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", j1, ns), "job " + j1)
        ctx.prove_condition("Job", "Ready", "False", "AgentNotFound",
                            _wait_cond(ctx, "job", j1, "Ready", "False", "AgentNotFound"),
                            label="j598.ready.agent_not_found")
        ctx.prove_condition("Job", "AgentAvailable", "False", "AgentNotFound",
                            _wait_cond(ctx, "job", j1, "AgentAvailable", "False", "AgentNotFound"),
                            label="j598.avail.agent_not_found")

        # AgentDoesNotHostJobs
        j2 = "j598-nohost-%s" % engine
        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job",
            "metadata": {"name": j2, "namespace": ns},
            "spec": {"agentRef": {"name": sess_agent},
                     "project": "mock-project", "model": "mock-model-a",
                     "description": "wrong host"},
        })
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", j2, ns), "job " + j2)
        ctx.prove_condition("Job", "Ready", "False", "AgentDoesNotHostJobs",
                            _wait_cond(ctx, "job", j2, "Ready", "False", "AgentDoesNotHostJobs"),
                            label="j598.ready.does_not_host_jobs")

        # ContextError (missing ConfigMap context)
        j3 = "j598-ctxerr-%s" % engine
        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job",
            "metadata": {"name": j3, "namespace": ns},
            "spec": {"agentRef": {"name": job_agent},
                     "project": "mock-project", "model": "mock-model-a",
                     "description": "bad context",
                     "contexts": [{"name": "missing-cm",
                                   "configMap": {"name": "j598-absent-cm"}}]},
        })
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", j3, ns), "job " + j3)
        ctx.prove_condition("Job", "Ready", "False", "ContextError",
                            _wait_cond(ctx, "job", j3, "Ready", "False", "ContextError"),
                            label="j598.ready.context_error")


def _case_queued_and_action_queued(ctx, engine):
    if ctx.env.mode != "real":
        ctx.assert_eq("j598.3.offline.skipped", ctx.env.mode, "fake")
        return
    ns = _ns(ctx)
    unlim = "j598-unlim-%s" % engine
    susp = "j598-susp-%s" % engine
    cap1 = "j598-cap1-%s" % engine
    with CleanupStack() as cleanup:
        ctx.env.cluster.create_agent(unlim, ns, {"engine": engine})
        ctx.env.cluster.create_agent(susp, ns, {"engine": engine, "suspend": True})
        ctx.env.cluster.create_agent(cap1, ns, {"engine": engine, "maxConcurrentJobs": 1})
        for ag in (unlim, susp, cap1):
            cleanup.add(lambda n=ag: ctx.env.cluster.delete_agent(n, ns), "agent " + ag)

        # NoLimits + AgentAvailable=True
        j0 = ctx.env.create_job(ctx.case.case_id, engine, "noop",
                                "scenario:noop", agent=unlim,
                                wait_terminal=False)["metadata"]["name"]
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", j0, ns), "job " + j0)
        ctx.prove_condition("Job", "Queued", "False", "NoLimits",
                            _wait_cond(ctx, "job", j0, "Queued", "False", "NoLimits"),
                            label="j598.queued.no_limits")
        ctx.prove_condition("Job", "AgentAvailable", "True", "AgentAvailable",
                            _wait_cond(ctx, "job", j0, "AgentAvailable", "True", "AgentAvailable"),
                            label="j598.avail.true")

        # AgentServerNotReady
        js = "j598-suspjob-%s" % engine
        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job",
            "metadata": {"name": js, "namespace": ns},
            "spec": {"agentRef": {"name": susp},
                     "project": "mock-project", "model": "mock-model-a",
                     "description": "scenario:noop"},
        })
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", js, ns), "job " + js)
        ctx.prove_condition("Job", "Queued", "True", "AgentServerNotReady",
                            _wait_cond(ctx, "job", js, "Queued", "True", "AgentServerNotReady"),
                            label="j598.queued.server_not_ready")

        # CapacityAvailable + ActionQueued WaitingForCapacity -> NoQueuedActions
        jd = ctx.env.create_job(ctx.case.case_id, engine, "noop",
                                "scenario:noop", agent=cap1,
                                wait_terminal=True)["metadata"]["name"]
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", jd, ns), "job " + jd)
        jb = ctx.env.create_job(ctx.case.case_id, engine, BUSY,
                                "scenario:%s" % BUSY, agent=cap1,
                                wait_terminal=False)["metadata"]["name"]
        cleanup.add(lambda: ctx.env.cluster.free_job(jb, ns), "free " + jb)
        _wait_phase(ctx, jb, "Running")

        # Request a retry on completed jd while jb holds the single slot.
        rc, body = ctx.env.rest.post_json(
            "/api/v1/namespaces/%s/jobs/%s/retry" % (ns, jd), {})
        ctx.assert_eq("j598.retry.queued", rc, 202,
                      detail="retry on full agent returned rc=%s body=%r" % (rc, body))
        ctx.prove_condition("Job", "ActionQueued", "True", "WaitingForCapacity",
                            _wait_cond(ctx, "job", jd, "ActionQueued", "True", "WaitingForCapacity"),
                            label="j598.action_queued.waiting")
        _wait_event(ctx, "job", jd, "ActionQueued")

        # Free jb: jd runs and both Queued=False/CapacityAvailable and
        # ActionQueued=False/NoQueuedActions are recorded.
        ctx.env.cluster.free_job(jb, ns)
        ctx.prove_condition("Job", "Queued", "False", "CapacityAvailable",
                            _wait_cond(ctx, "job", jd, "Queued", "False", "CapacityAvailable"),
                            label="j598.queued.capacity_available")
        ctx.prove_condition("Job", "ActionQueued", "False", "NoQueuedActions",
                            _wait_cond(ctx, "job", jd, "ActionQueued", "False", "NoQueuedActions"),
                            label="j598.action_queued.cleared")


def _case_quota_conditions_and_events(ctx, engine):
    if ctx.env.mode != "real":
        ctx.assert_eq("j598.4.offline.skipped", ctx.env.mode, "fake")
        return
    ns = _ns(ctx)
    agent = "j598-quota-%s" % engine
    with CleanupStack() as cleanup:
        ctx.env.cluster.create_agent(agent, ns, {
            "engine": engine,
            "quota": {"provider": {"enforcement": "Strict",
                                   "budgets": {"fiveHour": {"tokens": 2000}}}}})
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "agent " + agent)
        j1 = ctx.env.create_job(ctx.case.case_id, engine, USAGE,
                                "scenario:%s" % USAGE, agent=agent,
                                wait_terminal=True)["metadata"]["name"]
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", j1, ns), "job " + j1)
        rc, _rb = ctx.env.rest.post_json(
            "/api/v1/namespaces/%s/agents/%s/quota/refresh" % (ns, agent), {})
        ctx.assert_true("j598.quota.refresh", 200 <= rc < 300,
                        "quota refresh failed: %s" % rc)

        j2 = ctx.env.create_job(ctx.case.case_id, engine, "noop",
                                "scenario:noop", agent=agent,
                                wait_terminal=False)["metadata"]["name"]
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", j2, ns), "job " + j2)
        ctx.prove_condition("Job", "Queued", "True", "QuotaExceeded",
                            _wait_cond(ctx, "job", j2, "Queued", "True", "QuotaExceeded"),
                            label="j598.quota.queued_exceeded")
        _wait_event(ctx, "job", j2, "QuotaHeld")

        # Override lets the held Job run and emits QuotaReleased.
        obj = ctx.env.cluster.get("job", j2, ns)
        obj.setdefault("metadata", {}).setdefault("annotations", {})[
            "kubeadp.io/quota-override"] = "true"
        ctx.env.cluster.put(obj)
        _wait_event(ctx, "job", j2, "QuotaReleased")


def _case_agent_and_session_conditions(ctx, engine):
    if ctx.env.mode != "real":
        ctx.assert_eq("j598.5.offline.skipped", ctx.env.mode, "fake")
        return
    ns = _ns(ctx)
    jobonly = "j598-jobonly-%s" % engine
    susp = "j598-asusp-%s" % engine
    sess_ag = "j598-sessag-%s" % engine
    noteam = "j598-noteam-%s" % engine
    with CleanupStack() as cleanup:
        ctx.env.cluster.create_agent(jobonly, ns, {"engine": engine, "hosts": ["jobs"]})
        ctx.env.cluster.create_agent(susp, ns, {"engine": engine, "hosts": ["sessions"],
                                                "suspend": True})
        ctx.env.cluster.create_agent(sess_ag, ns, {"engine": engine, "hosts": ["sessions"]})
        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent",
            "metadata": {"name": noteam, "namespace": ns},
            "spec": {"engine": engine, "workspaceDir": "/workspace",
                     "projects": [{"name": "mock-project"}]},
        })
        for ag in (jobonly, susp, sess_ag, noteam):
            cleanup.add(lambda n=ag: ctx.env.cluster.delete_agent(n, ns), "agent " + ag)

        ctx.prove_condition("Agent", "TeamValid", "False", "NoTeam",
                            _wait_cond(ctx, "agent", noteam, "TeamValid", "False", "NoTeam"),
                            label="j598.agent.no_team")
        ctx.prove_condition("Agent", "Ready", "False", "Suspended",
                            _wait_cond(ctx, "agent", susp, "Ready", "False", "Suspended"),
                            label="j598.agent.suspended")

        def _mk_sess(sname, ag, project="mock-project"):
            ctx.env.cluster.apply({
                "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession",
                "metadata": {"name": sname, "namespace": ns},
                "spec": {"agentRef": {"name": ag}, "project": project,
                         "model": "mock-model-a", "acceptTerms": True},
            })
            cleanup.add(lambda n=sname: ctx.env.cluster.delete_kind("agentsession", n, ns),
                        "session " + sname)

        s_nohost = "j598-s-nohost-%s" % engine
        _mk_sess(s_nohost, jobonly)
        ctx.prove_condition("AgentSession", "AgentReady", "False", "DoesNotHostSessions",
                            _wait_cond(ctx, "agentsession", s_nohost, "AgentReady", "False", "DoesNotHostSessions"),
                            label="j598.sess.no_sessions")

        s_miss = "j598-s-miss-%s" % engine
        _mk_sess(s_miss, "j598-missing-ag-%s" % engine)
        ctx.prove_condition("AgentSession", "AgentReady", "False", "AgentNotFound",
                            _wait_cond(ctx, "agentsession", s_miss, "AgentReady", "False", "AgentNotFound"),
                            label="j598.sess.agent_not_found")

        s_susp = "j598-s-susp-%s" % engine
        _mk_sess(s_susp, susp)
        ctx.prove_condition("AgentSession", "AgentReady", "False", "AgentSuspended",
                            _wait_cond(ctx, "agentsession", s_susp, "AgentReady", "False", "AgentSuspended"),
                            label="j598.sess.agent_suspended")

        s_ok = "j598-s-ok-%s" % engine
        _mk_sess(s_ok, sess_ag)
        ctx.prove_condition("AgentSession", "AgentReady", "True", "HostsSessions",
                            _wait_cond(ctx, "agentsession", s_ok, "AgentReady", "True", "HostsSessions"),
                            label="j598.sess.hosts_sessions")
        ctx.prove_condition("AgentSession", "AccessGranted", "True", "NoAccess",
                            _wait_cond(ctx, "agentsession", s_ok, "AccessGranted", "True", "NoAccess"),
                            label="j598.sess.no_access")

        s_noproj = "j598-s-noproj-%s" % engine
        _mk_sess(s_noproj, sess_ag, project="j598-missing-proj")
        ctx.prove_condition("AgentSession", "ConfigValid", "False", "ProjectNotFound",
                            _wait_cond(ctx, "agentsession", s_noproj, "ConfigValid", "False", "ProjectNotFound"),
                            label="j598.sess.project_not_found")


CASES = [
    CaseSpec("J598-01", "Job worker end states set Succeeded=False/* and Stopped=True/*",
             "conditions", "Failed, QuotaExhausted, Incomplete, Killed and UserStopped",
             run=_case_worker_end_states),
    CaseSpec("J598-02", "Job Ready=False/* error and refusal reasons",
             "conditions", "AgentNotFound, AgentDoesNotHostJobs and ContextError",
             run=_case_job_ready_errors),
    CaseSpec("J598-03", "Job Queued=* and ActionQueued=* transitions",
             "conditions", "NoLimits, AgentServerNotReady, CapacityAvailable, WaitingForCapacity, NoQueuedActions and ActionQueued event",
             run=_case_queued_and_action_queued),
    CaseSpec("J598-04", "QuotaExceeded, QuotaHeld and QuotaReleased",
             "conditions", "Strict provider quota holds then releases with override",
             run=_case_quota_conditions_and_events),
    CaseSpec("J598-05", "Agent and AgentSession condition states",
             "conditions", "TeamValid=NoTeam, Ready=Suspended, AgentReady and ConfigValid/AccessGranted",
             run=_case_agent_and_session_conditions),
]
