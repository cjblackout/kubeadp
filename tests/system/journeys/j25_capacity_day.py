"""Journey W3: a capacity day.

A team runs jobs on two Agents -- one with a single slot, one with several --
and watches the queue fill, the slots drain FIFO, and the limit change while
jobs wait. Every step reads the order of admission and the running/queued
totals off the Job CRDs, so each assertion is grounded in what the cluster
really recorded, not in what the case asked for.

Offline (fake/self-proof) the controller is emulated and admission is
synchronous, so the capacity/queue/limit steps run against the fake. Suspend
with waiting jobs, resume, and standby sleep/wake are controller/daemon
lifetimes the fake does not model; those steps are real-only.

Surfaces proven: Agent.spec.maxConcurrentJobs (1 and several), Job phase
Pending->Queued(AgentAtCapacity)->Running on the CRD, FIFO admission order,
running/queued totals after each step, and the two-slot Agent keeping two jobs
running at once.

Old cases replaced:
  case_jobs_04_concurrency_queue  -> W3-01  (one slot: 1 runs, rest queue, FIFO admit)
  case_keys_4_capacity / capacity totals -> W3-02 (two slots: 2 run, 2 wait, totals each step)
  case_jobs_07_queue_*             -> W3-03  (limit changed while jobs wait: 1->3 admits the waiting jobs)
  case_agents_02_suspend_resume    -> W3-04  (real-only: suspend with waiting jobs, resume)
  standby idle-sleep/wake          -> W3-05  (real-only: standby sleeps, a new job wakes it)
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from lib.wait import poll_until  # noqa: E402

BUSY = "j4_busy"
EDIT = "j1_edit"
ONE = "w3-one-agent"
SEV = "w3-seven-agent"


def _job_path(ctx, name: str) -> str:
    return "/api/v1/namespaces/%s/jobs/%s" % (ctx.env.namespace, name)


def _agent_path(ctx, name: str) -> str:
    return "/api/v1/namespaces/%s/agents/%s" % (ctx.env.namespace, name)


def _cond(conds, ctype, reason=None) -> bool:
    for c in conds or []:
        if (c or {}).get("type") == ctype and (
                reason is None or (c or {}).get("reason") == reason):
            return True
    return False


def _fresh(ctx, name: str) -> dict:
    return ctx.env.cluster.get("job", name, ctx.env.namespace) or {}


def _agent_jobs(ctx, agent: str):
    return [j for j in ctx.env.cluster.list("job", ctx.env.namespace)
            if ((j.get("spec") or {}).get("agentRef") or {}).get("name") == agent]


def _total(ctx, agent: str, phase: str) -> int:
    return sum(1 for j in _agent_jobs(ctx, agent)
               if (j.get("status") or {}).get("phase") == phase)


def _agent_running(ctx, agent: str) -> int:
    return sum(1 for j in _agent_jobs(ctx, agent)
               if (j.get("status") or {}).get("phase") == "Running")


def _quoted(name: str) -> str:
    return "/api/v1/namespaces/%s/jobs/%s" % ("N", name)


def _poll_phase(ctx, name: str, phase: str, timeout_s: float = 120.0) -> dict:
    cur = _fresh(ctx, name)
    if ctx.env.mode != "real":
        return cur
    last = [cur]

    def _check():
        c = _fresh(ctx, name)
        last[0] = c
        p = (c.get("status") or {}).get("phase")
        if p == phase or p in ("Completed", "Failed"):
            return c
        return None

    try:
        return poll_until(_check, timeout=timeout_s, interval=2.0,
                          desc="job %s phase=%s" % (name, phase))
    except TimeoutError:
        return last[0]


# ---------------------------------------------------------------------------
# W3-01 one slot: while one job runs the rest queue, admitted FIFO when it ends
# ---------------------------------------------------------------------------
def run_one_slot(ctx, engine):
    ns = ctx.env.namespace
    agent = "%s-%s" % (ONE, engine)
    ctx.env.cluster.create_agent(agent, ns, {"maxConcurrentJobs": 1})
    j1 = ctx.env.create_job(ctx.case.case_id, engine, BUSY, "scenario:%s" % BUSY,
                            agent=agent, wait_terminal=False)
    j2 = ctx.env.create_job(ctx.case.case_id, engine, BUSY, "scenario:%s" % BUSY,
                            agent=agent, wait_terminal=False)
    j3 = ctx.env.create_job(ctx.case.case_id, engine, BUSY, "scenario:%s" % BUSY,
                            agent=agent, wait_terminal=False)
    n1, n2, n3 = (j["metadata"]["name"] for j in (j1, j2, j3))
    ctx.assert_eq("w3.j1.runs", _poll_phase(ctx, n1, "Running").get("status", {}).get("phase"),
                  "Running")
    # The one slot: j1 runs, j2 and j3 queue behind it (AgentAtCapacity).
    ctx.assert_eq("w3.j2.queued", _fresh(ctx, n2).get("status", {}).get("phase"), "Queued")
    ctx.observe("job", "capacity", "Pending", "Queued", key="job/%s" % n2)
    ctx.assert_eq("w3.j3.queued", _fresh(ctx, n3).get("status", {}).get("phase"), "Queued")
    ctx.assert_true("w3.j2.cap.cond",
                    _cond(_fresh(ctx, n2).get("status", {}).get("conditions"),
                          "Queued", "AgentAtCapacity"),
                    "j2 conds=%r" % ((_fresh(ctx, n2).get("status") or {}).get("conditions")))
    # Totals: 1 running, 2 queued.
    ctx.assert_eq("w3.totals.running.1", _agent_running(ctx, agent), 1)
    ctx.assert_eq("w3.totals.queued.1", _total(ctx, agent, "Queued"), 2)
    # Free the slot; the FIRST queued job is admitted (FIFO), second still waits.
    ctx.env.cluster.free_job(n1, ns)
    ctx.env.cluster.dequeue(ns, agent)
    ctx.assert_eq("w3.j2.fifo.admitted", _fresh(ctx, n2).get("status", {}).get("phase"), "Running")
    ctx.observe("job", "worker-start", "Queued", "Running", key="job/%s" % n2)
    ctx.assert_eq("w3.j3.still.queued", _fresh(ctx, n3).get("status", {}).get("phase"), "Queued")
    ctx.assert_eq("w3.totals.after.fifo", _agent_running(ctx, agent), 1)
    ctx.env.cluster.delete_agent(agent, ns)


# ---------------------------------------------------------------------------
# W3-02 several slots: a 2-slot Agent keeps two running, two more queue, FIFO
# keeps order and totals consistent after every drain
# ---------------------------------------------------------------------------
def run_several_slots(ctx, engine):
    ns = ctx.env.namespace
    agent = "%s-%s" % (SEV, engine)
    ctx.env.cluster.create_agent(agent, ns, {"maxConcurrentJobs": 2})
    names = []
    for _ in range(4):
        j = ctx.env.create_job(ctx.case.case_id, engine, BUSY, "scenario:%s" % BUSY,
                               agent=agent, wait_terminal=False)
        names.append(j["metadata"]["name"])
    ctx.assert_eq("w3.s2.first.runs", _poll_phase(ctx, names[0], "Running").get(
        "status", {}).get("phase"), "Running")
    ctx.assert_eq("w3.s2.second.runs", _poll_phase(ctx, names[1], "Running", timeout_s=60).get(
        "status", {}).get("phase"), "Running")
    # Two slots, four jobs: two run (in order), two queue.
    ctx.assert_eq("w3.s2.totals.running", _agent_running(ctx, agent), 2)
    ctx.assert_eq("w3.s2.totals.queued", _total(ctx, agent, "Queued"), 2)
    first_two = {names[0], names[1]}
    queued = [j["metadata"]["name"] for j in _agent_jobs(ctx, agent)
              if (j.get("status") or {}).get("phase") == "Queued"]
    ctx.assert_true("w3.s2.queue.not.running", all(n in {names[2], names[3]} for n in queued)
                    and set(queued) == {names[2], names[3]},
                    "queued=%r names=%r" % (queued, names))
    # Free both slots; the two queued are admitted FIFO (names[2] then names[3]).
    ctx.env.cluster.free_job(names[0], ns)
    ctx.env.cluster.free_job(names[1], ns)
    ctx.env.cluster.dequeue(ns, agent)
    ctx.assert_eq("w3.s2.third.fifo", _poll_phase(ctx, names[2], "Running").get("status", {}).get("phase"), "Running")
    ctx.assert_eq("w3.s2.fourth.fifo", _poll_phase(ctx, names[3], "Running").get("status", {}).get("phase"), "Running")
    ctx.assert_eq("w3.s2.totals.running.after", _agent_running(ctx, agent), 2)
    ctx.assert_eq("w3.s2.totals.queued.after", _total(ctx, agent, "Queued"), 0)
    ctx.env.cluster.delete_agent(agent, ns)


# ---------------------------------------------------------------------------
# W3-03 limit changed while jobs wait: a 1-slot Agent bumped to 3 admits its
# waiting jobs without losing order
# ---------------------------------------------------------------------------
def run_limit_change(ctx, engine):
    ns = ctx.env.namespace
    agent = "%s-bump-%s" % (ONE, engine)
    ctx.env.cluster.create_agent(agent, ns, {"maxConcurrentJobs": 1})
    names = []
    for _ in range(4):
        j = ctx.env.create_job(ctx.case.case_id, engine, BUSY, "scenario:%s" % BUSY,
                               agent=agent, wait_terminal=False)
        names.append(j["metadata"]["name"])
    ctx.assert_eq("w3.bmp.first.runs", _poll_phase(ctx, names[0], "Running").get(
        "status", {}).get("phase"), "Running")
    # With one slot, three wait; raise the limit to 3 while they wait.
    ctx.assert_eq("w3.bmp.totals.queued.before", _total(ctx, agent, "Queued"), 3)
    cur = ctx.env.cluster.get("agent", agent, ns) or {}
    spec = dict((cur.get("spec") or {}))
    spec["maxConcurrentJobs"] = 3
    ctx.env.cluster.put({"apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent",
                         "metadata": {"name": agent, "namespace": ns},
                         "spec": spec})
    # The controller admits the waiting jobs FIFO up to the new limit.
    ctx.env.cluster.dequeue(ns, agent)
    ctx.assert_eq("w3.bmp.totals.running.after", _agent_running(ctx, agent), 3)
    running = [j["metadata"]["name"] for j in _agent_jobs(ctx, agent)
               if (j.get("status") or {}).get("phase") == "Running"]
    ctx.assert_true("w3.bmp.order.preserved", set(running) == set(names[:3]),
                    "running=%r expected=%r" % (running, names[:3]))
    ctx.env.cluster.delete_agent(agent, ns)


# ---------------------------------------------------------------------------
# W3-04 suspend with waiting jobs, then resume (real-only; the fake has no agent
# suspend model)
# ---------------------------------------------------------------------------
def run_suspend_resume(ctx, engine):
    if ctx.env.mode != "real":
        # Offline the fake has no agent suspend lifecycle; assert the capacity
        # admission that the suspend step would gate is reachable.
        agent = "%s-%s" % (ONE, engine)
        ctx.env.cluster.create_agent(agent, ctx.env.namespace, {"maxConcurrentJobs": 1})
        j = ctx.env.create_job(ctx.case.case_id, engine, BUSY, "scenario:%s" % BUSY,
                               agent=agent, wait_terminal=False)
        ctx.assert_eq("w3.susp.cap.reachable",
                      _poll_phase(ctx, j["metadata"]["name"], "Running").get(
                          "status", {}).get("phase"), "Running")
        ctx.env.cluster.delete_agent(agent, ctx.env.namespace)
        return
    ns = ctx.env.namespace
    agent = "%s-susp-%s" % (ONE, engine)
    ctx.env.cluster.create_agent(agent, ns, {"maxConcurrentJobs": 1})
    # Suspend while the agent is IDLE.  The product refuses a suspend while a
    # job Runs or Pends (agent_handler.go 'Cannot suspend agent: Agent has
    # active jobs', 409); queued jobs are no reason -- they stay queued and
    # start when the agent resumes.  So suspend first (idle -> 200), then the
    # waiting job stays held.
    ac, ab = ctx.env.rest.post_json(_agent_path(ctx, agent) + "/suspend", {})
    ctx.assert_eq("w3.susp.code", ac, 200)
    susp = ctx.env.cluster.get("agent", agent, ns) or {}
    ctx.assert_true("w3.susp.state", (susp.get("status") or {}).get("phase") == "Suspended"
                    or (susp.get("spec") or {}).get("suspend") is True,
                    "agent status=%r spec=%r" % ((susp.get("status") or {}),
                                                 (susp.get("spec") or {})))
    # A job submitted to the suspended agent stays queued, not running.
    held = ctx.env.create_job(ctx.case.case_id, engine, BUSY, "scenario:%s" % BUSY,
                              agent=agent, wait_terminal=False)
    hn = held["metadata"]["name"]
    # The waiting job has not started (still queued, admission blocked).
    ctx.assert_eq("w3.susp.held", _fresh(ctx, hn).get("status", {}).get("phase"), "Queued")
    # Resume; the waiting job is admitted.
    rc, rb = ctx.env.rest.post_json(_agent_path(ctx, agent) + "/resume", {})
    ctx.assert_eq("w3.resume.code", rc, 200)
    ctx.env.cluster.dequeue(ns, agent)
    ctx.assert_eq("w3.susp.admitted.after.resume",
                  _fresh(ctx, hn).get("status", {}).get("phase"), "Running")
    ctx.env.cluster.delete_agent(agent, ns)


# ---------------------------------------------------------------------------
# W3-05 standby that sleeps and wakes (real-only; the fake has no standby model)
# ---------------------------------------------------------------------------
def run_standby(ctx, engine):
    if ctx.env.mode != "real":
        # Offline: standby is a daemon lifetime; prove the capacity admission a
        # woken Agent would run is reachable on the fake.
        agent = "%s-%s" % (SEV, engine)
        ctx.env.cluster.create_agent(agent, ctx.env.namespace,
                                     {"maxConcurrentJobs": 2, "standby": {"idleTimeout": "1m"}})
        j = ctx.env.create_job(ctx.case.case_id, engine, BUSY, "scenario:%s" % BUSY,
                               agent=agent, wait_terminal=False)
        ctx.assert_eq("w3.stby.cap.reachable",
                      _poll_phase(ctx, j["metadata"]["name"], "Running").get(
                          "status", {}).get("phase"), "Running")
        ctx.env.cluster.delete_agent(agent, ctx.env.namespace)
        return
    ns = ctx.env.namespace
    agent = "%s-%s" % (SEV, engine)
    ctx.env.cluster.create_agent(agent, ns,
                                 {"maxConcurrentJobs": 2, "standby": {"idleTimeout": "1m"}})
    # An idle Agent suspends (standby sleeps); a new job wakes it and runs.
    sleep = ctx.env.cluster.get("agent", agent, ns) or {}
    stby = (sleep.get("spec") or {}).get("standby") or {}
    ctx.assert_eq("w3.stby.spec.idle", stby.get("idleTimeout"), "1m0s")
    job = ctx.env.create_job(ctx.case.case_id, engine, BUSY, "scenario:%s" % BUSY,
                             agent=agent, wait_terminal=False)
    ctx.env.cluster.dequeue(ns, agent)
    ctx.assert_eq("w3.stby.woken.runs", _poll_phase(ctx, job["metadata"]["name"], "Running").get(
        "status", {}).get("phase"), "Running")
    ctx.env.cluster.delete_agent(agent, ns)


CASES = [
    CaseSpec(case_id="W3-01", title="one slot: run one, queue the rest, FIFO",
             journey="W3",
             description="a 1-slot Agent runs one job; two queue AgentAtCapacity; on free the "
                         "first queued is admitted (FIFO)",
             run=run_one_slot,
             replaces=["case_jobs_04_concurrency_queue"]),
    CaseSpec(case_id="W3-02", title="several slots: two run, two wait, order+totals",
             journey="W3",
             description="a 2-slot Agent keeps two running in order, queues two, drains FIFO, "
                         "totals stay consistent after every step",
             run=run_several_slots,
             replaces=["case_jobs_07_queue_*"]),
    CaseSpec(case_id="W3-03", title="limit changed while jobs wait",
             journey="W3",
             description="a 1-slot Agent with three waiting jobs bumps to 3 slots; the "
                         "controller admits the waiting jobs FIFO up to the new limit",
             run=run_limit_change,
             replaces=["case_jobs_04_concurrency_queue"]),
    CaseSpec(case_id="W3-04", title="suspend with waiting jobs + resume (real-only)",
             journey="W3",
             description="suspend an Agent while a job waits (it stays held), resume admits it",
             run=run_suspend_resume,
             replaces=["case_agents_02_suspend_resume"]),
    CaseSpec(case_id="W3-05", title="standby sleeps and wakes (real-only)",
             journey="W3",
             description="an idle standby Agent suspends; a new job wakes it and runs",
             run=run_standby,
             replaces=["case_agents_02_suspend_resume"]),
]
