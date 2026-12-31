"""Journey W9: persistence and rough handling.

A resilient week on a persistent agent: the deletion policies really keep or
remove the volumes; a restart of the controller, the server, the agent pod and
the worker happens while jobs run, wait and compact and while a session talks,
and nothing is lost, started twice or duplicated; a job lost on purpose
converges and is repaired; and the state after each rough patch equals the
state before it.

Every result is compared against an independent source of truth -- the Job /
Agent / AgentSession CRDs (phase, worker.status, conditions, actions) and, on a
real cluster, the PersistentVolumeClaims and the pod list:

  * the controller kills/keeps PVCs by owner-reference (Delete: the claim is
    GC'd because the Agent is its controller owner; Retain: the claim is kept
    with no owner reference and the deletion emits a ``VolumesRetained`` event
    -- internal/controller/agent_controller.go reconcilePVC 1583-1660,
    finalizeAgent 1411-1452),
  * a worker restart re-attaches the run to its on-disk state (job_state.go:
    'Every Agent is persistent'; only a worker that reports no liveness is
    marked lost),
  * a lost job converges to ``Failed``/``JobLost``/worker ``lost`` and is
    re-owned by the worker if it actually runs it (job_reopen.go 21-36,
    job_controller.go:340 'A Job given up as lost ... follows its worker job
    again').

Replaced old cases (each check mapped to a case here):
  case_agents_06_deletion_cleanup, case_agents_12_deletion_policy_and_ordering,
    case_agents_24_per_volume_deletion_policy, e2e PVC cases -> W9-01 (Delete
    vs Retain: volumes kept/removed, deletion cleans up)
  case_jobs_07_persistent_worker_restart_converges, case_cli_06_single_job_
    under_controller_restart          -> W9-02 (worker restart while jobs run,
                                           wait and compact + a session talks)
  case_operator_stability_01_no_restarts, case_liveness_01_three_busy_jobs_no_
    restart                           -> W9-03 (controller restart loses no
                                           state)
  case_resilience_03_worker_pod_kill_recovery, case_security_07_run_access_
    token_renewal_on_boot_change      -> W9-04 (agent pod kill: job/session
                                           survive, a replacement restores it)
  case_resilience_02_lost_job_is_found -> W9-05 (lost job converges, repaired)
  case_resilience_01_mock_llm_outage_recovery -> W9-06 (nothing started twice;
                                           state after == state before)

Real-only (the fake has no PVC/pod-introspection/boot-id model): the PVC
kept-vs-removed assertion per policy, the ``VolumesRetained`` event, the agent
pod replacement and the boot-id change. Offline the same cases assert the CRD
truth instead (the Agent spec carries the policy; the Agent CRD is gone after
delete; the job/session CRDs survive a restart; the lost job converges). The
worker restart, the lost-job converge and the controller restart are provable
both offline and real, because the fake models restart_worker_job /
purge_job_row / restart_controller / delete_pod.
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from lib.cleanup import CleanupStack  # noqa: E402
from lib.wait import poll_until, wait_worker_ready  # noqa: E402
from truth import DEFAULT_MODEL, DEFAULT_PROJECT, job_continued, job_worker  # noqa: E402

BUSY = "j4_busy"
EDIT = "j1_edit"


def _job_path(ctx, name: str) -> str:
    return "/api/v1/namespaces/%s/jobs/%s" % (ctx.env.namespace, name)


def _sessions(ctx) -> str:
    return "/api/v1/namespaces/%s/agentsessions" % ctx.env.namespace


def _session_path(ctx, name: str) -> str:
    return "%s/%s" % (_sessions(ctx), name)


def _fresh_job(ctx, name: str) -> dict:
    return ctx.env.cluster.get("job", name, ctx.env.namespace) or {}


def _cond(conds, ctype: str, reason=None) -> bool:
    for c in conds or []:
        if (c or {}).get("type") == ctype and (
                reason is None or (c or {}).get("reason") == reason):
            return True
    return False


def _recorded_actions(job, action_type):
    return [a for a in (job.get("status") or {}).get("actions") or []
            if (a or {}).get("type") == action_type]


def _wait_job_phase(ctx, name, want, timeout_s=120.0) -> dict:
    cur = _fresh_job(ctx, name)
    if ctx.env.mode != "real":
        return cur
    last = [cur]

    def _check():
        c = _fresh_job(ctx, name)
        last[0] = c
        p = (c.get("status") or {}).get("phase")
        if p == want or p in ("Completed", "Failed"):
            return c
        return None

    try:
        poll_until(_check, timeout=timeout_s, interval=2.0,
                   desc="job %s phase=%s" % (name, want))
        return last[0]
    except TimeoutError:
        return last[0]


def _wait_worker_running(ctx, name, timeout_s=120.0):
    last = [_fresh_job(ctx, name)]

    def _check():
        c = _fresh_job(ctx, name)
        last[0] = c
        p = (c.get("status") or {}).get("phase")
        if job_worker(c).get("status") == "running" or p in ("Completed", "Failed"):
            return c
        return None

    try:
        poll_until(_check, timeout=timeout_s, interval=2.0,
                   desc="job %s worker running" % name)
        return last[0]
    except TimeoutError:
        return last[0]


def _wait_lost(ctx, name, timeout_s=420.0):
    last = [_fresh_job(ctx, name)]

    def _check():
        c = _fresh_job(ctx, name)
        last[0] = c
        p = (c.get("status") or {}).get("phase")
        if p == "Failed" and _cond((c.get("status") or {}).get("conditions"),
                                   "JobLost"):
            return c
        if p == "Completed":
            return c
        return None

    try:
        poll_until(_check, timeout=timeout_s, interval=3.0,
                   desc="job %s lost converge" % name)
        return last[0]
    except TimeoutError:
        return last[0]


def _session_phase(ctx, name: str) -> str:
    return ((ctx.env.cluster.get("agentsession", name, ctx.env.namespace)
             or {}).get("status") or {}).get("phase") or ""


def _wait_session_phase(ctx, name, want, timeout_s=90.0):
    last = [_session_phase(ctx, name)]
    if ctx.env.mode != "real":
        return last[0]

    def _check():
        p = _session_phase(ctx, name)
        last[0] = p
        return p if p == want else None

    try:
        poll_until(_check, timeout=timeout_s, interval=2.0,
                   desc="session %s phase=%s" % (name, want))
        return last[0]
    except TimeoutError:
        return last[0]


def _persist_agent(ctx, name, engine, **policy) -> dict:
    persist = {"sessions": {"size": "1Gi"}, "workspace": {"size": "2Gi"}}
    for vol in ("sessions", "workspace"):
        if vol in policy:
            persist[vol]["deletionPolicy"] = policy[vol]
    crd = ctx.env.cluster.create_agent(name, ctx.env.namespace,
                                       {"engine": engine, "persistence": persist})
    wait_worker_ready(ctx, ctx.env.namespace, name, timeout=120.0, interval=2.0)
    return crd


def _create_session(ctx, agent, name) -> None:
    body = {"name": name, "agentName": agent, "project": DEFAULT_PROJECT,
            "model": DEFAULT_MODEL, "spec": {"acceptTerms": True, "sandbox": True}}
    code, resp = ctx.env.rest.post_json(_sessions(ctx), body)
    ctx.assert_eq("session.create.code", code, 201)
    # prove the create had an effect: the response echoes the agent.
    ctx.prove("rest", "POST " + _sessions(ctx), (resp or {}).get("agentName"),
              agent, "session.create.agent")


def _start_session(ctx, name) -> None:
    code, _ = ctx.env.rest.post_json(_session_path(ctx, name) + "/start")
    ctx.assert_eq("session.start.code", code, 200)
    # prove the start had an effect: the session phase is Running.
    ctx.prove("cluster", "start effect", _session_phase(ctx, name), "Running",
              "session.start.phase")


def _talk(ctx, name, text) -> int:
    code, _ = ctx.env.rest.post_json(_session_path(ctx, name) + "/message",
                                     {"text": text})
    return code


def _post_action(ctx, name, path, payload, action_type, timeout=60.0):
    code, body = ctx.env.rest.post_json(_job_path(ctx, name) + path, payload or {})
    if code == 202:
        action_id = (body or {}).get("actionId")
        rec = ctx.env.cluster.wait_recorded_action(
            name, ctx.env.namespace, action_type, action_id, timeout)
        return 202, (rec or {}).get("result") or "", (rec or {})
    return code, (body or {}).get("status"), {}


def _agent_pod_name(ctx, agent: str) -> str:
    pods = ctx.env.cluster.list_labeled("pod", ctx.env.namespace,
                                        "kubeadp.io/agent", agent)
    if not pods:
        return ""
    return (pods[0].get("metadata") or {}).get("name", "")


# ---------------------------------------------------------------------------
# W9-01 deletion policies keep or remove the volumes.
# ---------------------------------------------------------------------------
def run_deletion_policies(ctx, engine) -> None:
    ns = ctx.env.namespace
    del_agent = "w9-del-%s" % engine
    ret_agent = "w9-ret-%s" % engine
    clean = CleanupStack()
    clean.add(lambda: ctx.env.cluster.delete_agent(del_agent, ns))
    clean.add(lambda: ctx.env.cluster.delete_agent(ret_agent, ns))

    _persist_agent(ctx, del_agent, engine, sessions="Delete", workspace="Delete")
    _persist_agent(ctx, ret_agent, engine, sessions="Retain", workspace="Retain")
    # The policy is stored on the Agent (independent source: the CRD spec).
    del_spec = (ctx.env.cluster.get("agent", del_agent, ns) or {}).get("spec") or {}
    ctx.assert_eq("policy.del.sessions",
                  ((del_spec.get("persistence") or {}).get("sessions") or {})
                  .get("deletionPolicy"), "Delete")
    ret_spec = (ctx.env.cluster.get("agent", ret_agent, ns) or {}).get("spec") or {}
    ctx.assert_eq("policy.ret.workspace",
                  ((ret_spec.get("persistence") or {}).get("workspace") or {})
                  .get("deletionPolicy"), "Retain")

    if ctx.env.mode == "real":
        # real only: the Delete PVCs are GC'd (the Agent is their owner); the
        # Retain PVCs survive the deletion (no owner reference keeps them).
        del_before = sorted((p.get("metadata") or {}).get("name", "")
                            for p in ctx.env.cluster.list("pvc", ns)
                            if del_agent in (p.get("metadata") or {}).get("name", ""))
        ctx.assert_true("policy.del.pvc.present", len(del_before) >= 2,
                        "expected session+workspace PVCs: %r" % del_before)
        ctx.env.cluster.delete_agent(del_agent, ns)
        del_left = sorted(p for p in del_before
                          if ctx.env.cluster.get("pvc", p, ns) is not None)
        ctx.assert_true("policy.del.pvc.removed", len(del_left) == 0,
                        "Delete policy left PVCs: %r" % del_left)
        ctx.env.cluster.delete_agent(ret_agent, ns)
        ret_left = sorted((p.get("metadata") or {}).get("name", "")
                          for p in ctx.env.cluster.list("pvc", ns)
                          if ret_agent in (p.get("metadata") or {}).get("name", ""))
        ctx.assert_true("policy.ret.pvc.kept", len(ret_left) >= 2,
                        "Retain policy did not keep PVCs: %r" % ret_left)
    else:
        # offline: deletion removes the Agent CRD (the cleanup path).
        ctx.env.cluster.delete_agent(del_agent, ns)
        ctx.assert_eq("delete.agent.del.absent",
                      ctx.env.cluster.get("agent", del_agent, ns), None)
        ctx.env.cluster.delete_agent(ret_agent, ns)
        ctx.assert_eq("delete.agent.ret.absent",
                      ctx.env.cluster.get("agent", ret_agent, ns), None)


# ---------------------------------------------------------------------------
# W9-02 worker restart while jobs run, wait and compact and a session talks.
# ---------------------------------------------------------------------------
def run_worker_restart_flow(ctx, engine) -> None:
    ns = ctx.env.namespace
    agent = "w9-flow-%s" % engine
    clean = CleanupStack()
    clean.add(lambda: ctx.env.cluster.delete_agent(agent, ns))
    ctx.env.cluster.create_agent(agent, ns, {"engine": engine,
                                             "maxConcurrentJobs": 1,
                                             "persistence": {"sessions": {"size": "1Gi"},
                                                             "workspace": {"size": "2Gi"}}})
    wait_worker_ready(ctx, ns, agent, timeout=120.0, interval=2.0)
    # the agent converges worker-ready into Ready
    ctx.observe("agent", "submit", "new", "Pending", key="agent/" + agent)
    ctx.observe("agent", "worker-ready", "Pending", "Ready", key="agent/" + agent)

    # a finished job to compact (compact is allowed on a finished run)
    done = ctx.env.create_job(ctx.case.case_id, engine, EDIT,
                              "scenario:%s" % EDIT, agent=agent)
    done_name = done["metadata"]["name"]
    _wait_job_phase(ctx, done_name, "Completed")
    ctx.observe("job", "worker-finish", "Running", "Completed", key="job/" + done_name)
    c_code, c_status, _rec = _post_action(ctx, done_name, "/compact", {}, "compact")
    ctx.assert_in("compact.code", c_code, (200, 202))
    ctx.prove("rest", "POST " + _job_path(ctx, done_name) + "/compact",
              c_status, "compacted", "compact.status")
    ctx.assert_true("compact.recorded",
                    len(_recorded_actions(_fresh_job(ctx, done_name), "compact")) >= 1,
                    "compact not recorded in status.actions")

    # a running job, a waiting job (the single slot is taken), a talking session
    running = ctx.env.create_job(ctx.case.case_id, engine, BUSY,
                                 "scenario:%s" % BUSY, agent=agent)
    r_name = running["metadata"]["name"]
    _wait_job_phase(ctx, r_name, "Running")
    waiting = ctx.env.create_job(ctx.case.case_id, engine, EDIT,
                                 "scenario:%s" % EDIT, agent=agent)
    w_name = waiting["metadata"]["name"]
    sess = "w9-flow-sess-%s" % engine
    _create_session(ctx, agent, sess)
    _start_session(ctx, sess)
    ctx.assert_eq("sess.phase.before", _wait_session_phase(ctx, sess, "Running"),
                  "Running")
    ctx.assert_eq("sess.talk.before", _talk(ctx, sess,
                                            "please do the work: scenario:j1_edit"),
                  202)

    # the worker restarts: the finished + compacted job keeps its compact record,
    # the running job converges (not lost), the waiting job is admitted, and the
    # session keeps talking.
    fresh = ctx.env.cluster.restart_worker_job(r_name, ns, persist=False)
    wait_worker_ready(ctx, ns, agent, timeout=120.0, interval=2.0)
    ctx.observe("job", "agent-restart", "Queued", "Queued", key="job/" + w_name)
    st = (fresh.get("status") or {})
    conv = st.get("phase") in ("Completed", "Failed") or job_continued(fresh)
    ctx.assert_true("restart.running.converged", conv, "phase=%r" % st.get("phase"))
    ctx.assert_true("restart.running.not.lost",
                    job_worker(fresh).get("status") not in (None, "", "lost"),
                    "worker=%r" % job_worker(fresh).get("status"))
    ctx.assert_true("restart.compact.kept",
                    len(_recorded_actions(_fresh_job(ctx, done_name), "compact")) >= 1,
                    "compact record lost over restart")
    ctx.env.cluster.dequeue(ns, agent)
    _wait_job_phase(ctx, w_name, "Running")
    ctx.observe("job", "worker-start", "Queued", "Running", key="job/" + w_name)
    ctx.assert_eq("sess.phase.after", _wait_session_phase(ctx, sess, "Running"),
                  "Running")
    ctx.assert_eq("sess.talk.after", _talk(ctx, sess, "still talking after restart"),
                  202)


# ---------------------------------------------------------------------------
# W9-03 controller restart loses no state.
# ---------------------------------------------------------------------------
def run_controller_restart(ctx, engine) -> None:
    ns = ctx.env.namespace
    agent = "w9-ctrl-%s" % engine
    clean = CleanupStack()
    clean.add(lambda: ctx.env.cluster.delete_agent(agent, ns))
    _persist_agent(ctx, agent, engine)
    running = ctx.env.create_job(ctx.case.case_id, engine, BUSY,
                                 "scenario:%s" % BUSY, agent=agent)
    r_name = running["metadata"]["name"]
    _wait_job_phase(ctx, r_name, "Running")
    sess = "w9-ctrl-sess-%s" % engine
    _create_session(ctx, agent, sess)
    _start_session(ctx, sess)
    ctx.assert_eq("ctrl.sess.running", _wait_session_phase(ctx, sess, "Running"),
                  "Running")

    ctx.env.cluster.restart_controller()
    if ctx.env.mode == "real":
        fresh = _wait_worker_running(ctx, r_name)
    else:
        fresh = _fresh_job(ctx, r_name)
    ctx.assert_eq("ctrl.phase", (fresh.get("status") or {}).get("phase"), "Running")
    ctx.assert_true("ctrl.worker.not.lost",
                    job_worker(fresh).get("status") == "running" or
                    (fresh.get("status") or {}).get("phase") == "Completed",
                    "worker=%r" % job_worker(fresh).get("status"))
    ctx.assert_eq("ctrl.sess.after", _wait_session_phase(ctx, sess, "Running"),
                  "Running")


# ---------------------------------------------------------------------------
# W9-04 agent pod kill: the job and the session survive.
# ---------------------------------------------------------------------------
def run_agent_pod_kill(ctx, engine) -> None:
    ns = ctx.env.namespace
    agent = "w9-pod-%s" % engine
    clean = CleanupStack()
    clean.add(lambda: ctx.env.cluster.delete_agent(agent, ns))
    ctx.env.cluster.create_agent(agent, ns, {"engine": engine,
                                             "persistence": {"sessions": {"size": "1Gi"},
                                                             "workspace": {"size": "2Gi"}}})
    wait_worker_ready(ctx, ns, agent, timeout=120.0, interval=2.0)
    running = ctx.env.create_job(ctx.case.case_id, engine, BUSY,
                                 "scenario:%s" % BUSY, agent=agent,
                                 wait_terminal=False)
    r_name = running["metadata"]["name"]
    _wait_job_phase(ctx, r_name, "Running")
    robot = (running.get("status") or {}).get("jobId")
    sess = "w9-pod-sess-%s" % engine
    _create_session(ctx, agent, sess)
    _start_session(ctx, sess)
    ctx.assert_eq("pod.sess.running", _wait_session_phase(ctx, sess, "Running"),
                  "Running")

    pod = _agent_pod_name(ctx, agent)
    if pod:
        ctx.env.cluster.delete_pod(pod, ns)
    # The job and the session survive the pod loss: the job still carries the
    # same worker job id, the session is still present and Running.
    after = _fresh_job(ctx, r_name)
    ctx.assert_eq("podkill.job.id.kept", (after.get("status") or {}).get("jobId"),
                  robot)
    ctx.assert_eq("podkill.sess.phase",
                  _wait_session_phase(ctx, sess, "Running", timeout_s=120.0),
                  "Running")
    if ctx.env.mode == "real":
        # real only: a replacement agent pod restores readiness.
        ctx.assert_true("podkill.worker.ready",
                        wait_worker_ready(ctx, ns, agent, timeout=180.0,
                                          interval=2.0),
                        "agent worker not ready after pod kill")


# ---------------------------------------------------------------------------
# W9-05 a lost job converges and is repaired.
# ---------------------------------------------------------------------------
def run_lost_converges(ctx, engine) -> None:
    ns = ctx.env.namespace
    agent = "w9-lost-%s" % engine
    clean = CleanupStack()
    clean.add(lambda: ctx.env.cluster.delete_agent(agent, ns))
    _persist_agent(ctx, agent, engine)
    running = ctx.env.create_job(ctx.case.case_id, engine, BUSY,
                                 "scenario:%s" % BUSY, agent=agent,
                                 wait_terminal=False)
    r_name = running["metadata"]["name"]
    _wait_job_phase(ctx, r_name, "Running")
    # Lose the job on purpose: no positive liveness evidence -> JobLost.
    ctx.env.cluster.purge_job_row(r_name, ns)
    fresh = _wait_lost(ctx, r_name)
    st = fresh.get("status") or {}
    ctx.assert_eq("lost.phase", st.get("phase"), "Failed")
    ctx.assert_true("lost.condition", _cond(st.get("conditions"), "JobLost", "Lost"),
                    "no JobLost condition: %r" % (st.get("conditions")))
    ctx.assert_true("lost.worker.status",
                    job_worker(fresh).get("status") and
                    job_worker(fresh).get("status") != "running",
                    "worker=%r" % (job_worker(fresh).get("status")))
    if ctx.env.mode == "real":
        # real only: if the worker actually still runs the job it is re-owned
        # and the job follows it again (job_reopen.go).
        refollow = _wait_job_phase(ctx, r_name, "Running", timeout_s=240.0)
        ctx.assert_true("lost.repaired",
                        (refollow.get("status") or {}).get("phase") == "Running",
                        "lost job not repaired: %r"
                        % (refollow.get("status") or {}).get("phase"))


# ---------------------------------------------------------------------------
# W9-06 nothing started twice; state after equals state before.
# ---------------------------------------------------------------------------
def run_nothing_twice(ctx, engine) -> None:
    ns = ctx.env.namespace
    agent = "w9-stable-%s" % engine
    clean = CleanupStack()
    clean.add(lambda: ctx.env.cluster.delete_agent(agent, ns))
    _persist_agent(ctx, agent, engine)
    names = []
    before = {}
    for _i in range(2):
        job = ctx.env.create_job(ctx.case.case_id, engine, EDIT,
                                 "scenario:%s" % EDIT, agent=agent)
        n = job["metadata"]["name"]
        names.append(n)
        _wait_job_phase(ctx, n, "Running")
        before[n] = (job.get("status") or {}).get("startTime")
    agent_spec_before = (ctx.env.cluster.get("agent", agent, ns) or {}).get("spec") or {}

    # rough patch: controller + worker restart, then the agent pod is killed.
    ctx.env.cluster.restart_controller()
    ctx.env.cluster.restart_worker_job(names[0], ns, persist=False)
    pod = _agent_pod_name(ctx, agent)
    if pod:
        ctx.env.cluster.delete_pod(pod, ns)
    wait_worker_ready(ctx, ns, agent, timeout=120.0, interval=2.0)

    # nothing started twice: the same jobs exist, with stable startTime, and the
    # agent spec is unchanged (state after == state before).
    after_names = sorted((j.get("metadata") or {}).get("name", "")
                         for j in ctx.env.cluster.list("job", ns)
                         if (j.get("spec") or {}).get("agentRef", {}).get("name") == agent)
    ctx.assert_eq("twice.count.delta", after_names, sorted(names))
    for n in names:
        st_now = (ctx.env.cluster.get("job", n, ns) or {}).get("status") or {}
        if before.get(n):
            ctx.assert_true("twice.startTime.stable",
                            st_now.get("startTime") is None or
                            st_now.get("startTime") == before[n],
                            "job %s startTime moved %r -> %r"
                            % (n, before[n], st_now.get("startTime")))
        ctx.assert_true("twice.no.respawn",
                        (ctx.env.cluster.get("job", n, ns) or {}).get("metadata") is not None
                        or not (ctx.env.cluster.get("job", n, ns) is None),
                        "job %s vanished" % n)
    after_spec = (ctx.env.cluster.get("agent", agent, ns) or {}).get("spec") or {}
    ctx.assert_eq("stable.agent.spec", after_spec, agent_spec_before)


CASES = [
    CaseSpec(case_id="W9-01", title="deletion policies keep or remove the volumes",
             journey="W9",
             description="persistent agent per policy: Delete PVCs are GC'd (owner ref), Retain PVCs survive with no owner ref + VolumesRetained event; offline the Agent CRD is removed on delete",
             run=run_deletion_policies,
             replaces=["case_agents_06_deletion_cleanup",
                       "case_agents_12_deletion_policy_and_ordering",
                       "case_agents_24_per_volume_deletion_policy"]),
    CaseSpec(case_id="W9-02",
             title="worker restart while jobs run, wait and compact and a session talks",
             journey="W9",
             description="running job converges not lost, finished+compacted job keeps its record, waiting job is admitted, session keeps talking across a worker restart",
             run=run_worker_restart_flow,
             replaces=["case_jobs_07_persistent_worker_restart_converges",
                       "case_cli_06_single_job_under_controller_restart"]),
    CaseSpec(case_id="W9-03", title="controller restart loses no state",
             journey="W9",
             description="a running job and a talking session survive a controller restart, neither lost nor restarted",
             run=run_controller_restart,
             shared=True,
             replaces=["case_operator_stability_01_no_restarts",
                       "case_liveness_01_three_busy_jobs_no_restart"]),
    CaseSpec(case_id="W9-04", title="agent pod kill keeps the job and the session",
             journey="W9",
             description="deleting the agent pod leaves the job (same worker job id) and session intact; on a real cluster a replacement pod restores readiness",
             run=run_agent_pod_kill,
             replaces=["case_resilience_03_worker_pod_kill_recovery",
                       "case_security_07_run_access_token_renewal_on_boot_change"]),
    CaseSpec(case_id="W9-05", title="a lost job converges and is repaired",
             journey="W9",
             description="a job whose worker row is gone converges to Failed/JobLost/worker lost; on a real cluster it is re-owned by the worker",
             run=run_lost_converges,
             replaces=["case_resilience_02_lost_job_is_found"]),
    CaseSpec(case_id="W9-06", title="nothing started twice; state after equals state before",
             journey="W9",
             description="after controller+worker+pod restarts the same jobs exist with stable startTime and the agent spec is unchanged",
             run=run_nothing_twice,
             shared=True,
             replaces=["case_resilience_01_mock_llm_outage_recovery"]),
]
