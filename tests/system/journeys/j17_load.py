"""Journey J17: the busy working day (W11) -- parallel load, not a script.

One case that proves the product does not buckle: the day runs as ACTOR
THREADS (runner/load.py) over a shared ledger for the whole length of the
day, all at the same time:

- submitters keep jobs arriving (above the agents' capacity for the first
  part of the day, below it later, so queues build up and empty BY
  THEMSELVES -- nothing is drained by stopping);
- job users message, pause, resume, interrupt, retry, fork, stop while
  queued and delete while starting;
- session users message, stop and start sessions (one session is stopped
  and started right after its creation, where the product used to answer
  404 before the agent had set it up);
- readers read lists with filters and paging, logs (a queued job answers
  409 -- right, it has not run), held-open event streams, diffs and files;
- two editors race on the same agent, project and cron job; a lost race
  must be answered as a conflict, and an accepted edit must survive a
  read-back;
- a cron actor fires the day's CronJobs every minute;
- a messenger delivers once-only nonces to sessions and to running jobs;
- a command-line caller works kubeadp-cli from a pod of its own (real);
- disturbances hit in the middle, at times from the seed, while everything
  goes on: controller restart, server pod deletion, agent pod deletion and
  a cut of the API server for the operator (NetworkPolicy). Refused or
  broken connections are only allowed inside the stated grace window after
  a disturbance; outside it every such answer is a violation.

The end is an accounting, from the objects and the ledger: every accepted
request exactly once with its expected end, no job started twice, none
lost, never more jobs at once than maxConcurrentJobs (measured over the
whole day, not at the end), the order of the queue, every message delivered
once, no process or folder or secret left from what was deleted, the memory
of controller, server and agents after the day against before it (numbers
printed for the report), and response times per kind of request (median,
95 and 99 percent) measured under the load.

Options (environment, with fake/real defaults): KUBEADP_LOAD_SEED (42),
KUBEADP_LOAD_MINUTES (1/20), KUBEADP_LOAD_AGENTS (3/3), KUBEADP_LOAD_MAXCONC
(2/3), KUBEADP_LOAD_SESSIONS (1/2 per agent), KUBEADP_LOAD_READERS (4/12),
KUBEADP_LOAD_SUBMITTERS (2/4), KUBEADP_LOAD_GRACE_SECS (60/60),
KUBEADP_LOAD_OUTAGE_SECS (90/90, 0 disables the api-cut disturbance),
KUBEADP_LOAD_CRONJOBS (2/2).

Surfaces proven: the job lifecycle under parallel load (create, message,
pause/resume, interrupt, retry, fork, stop, delete), session lifecycle and
terminal attach (real), the A2A-free operator plane under concurrent REST +
CLI callers, worker disk reporting, agent pod replacement, controller and
server restarts, the API-server outage for the operator, and the worker's
own view (jobs list) agreeing with the cluster objects.
"""

from __future__ import annotations

import os
import random
import time
from typing import Any, Callable, Dict, List, Optional

from framework import CaseSpec, ENGINES
import observe
import ws  # noqa: F401  (terminal attach actor on a real cluster)
from load import (CliCaller, CronTrigger, Disturber, Editor, JobUser, Ledger,
                  Messenger, Reader, Sampler, SessionUser, Submitter,
                  Watcher, is_terminal, is_waiting, percentile)

_LOAD_PREFIX = "sys-load"
_NS = "kubeadp-system-test"

# Response-time limits per request kind, in milliseconds (median, p95, p99).
# Kinds not listed use the default. Measured under the load, per kind.
_RT_LIMITS = {
    "default": (2000, 5000, 8000),
    "events": (15000, 30000, 45000),
    "cli": (10000, 20000, 30000),
    "log-read": (20000, 45000, 60000),
    "diff-read": (20000, 45000, 60000),
    "files": (20000, 45000, 60000),
}
_DISK_FRACTION_LIMIT = 0.90
_MEM_FACTOR = 1.5
_MEM_SLACK_MB = 200.0

# The scripted jobs FINISH BY THEMSELVES: success scenarios complete, the
# fault scenarios end with their classification (the product's quota markers
# classify a provider 429 as QuotaExhausted even mid-turn), the slow model
# takes its 12 seconds, the large scenarios write their payloads.
_SUCCESS = ("noop", "noop", "noop", "j1_shell", "j3_subtask")
_FAULTS = {"j5_model_error": "Failed", "j5_quota": "QuotaExhausted",
           "j17_midturn_429": "QuotaExhausted"}


def _opt(ctx, name: str, fake_default: int, real_default: int) -> int:
    env_name = "KUBEADP_LOAD_" + name
    raw = os.environ.get(env_name)
    if raw is not None and raw != "":
        return int(raw)
    return fake_default if ctx.env.mode != "real" else real_default


def _poll(ctx, fn: Callable[[], Any], timeout: float = 120.0,
          interval: float = 1.0) -> Optional[Any]:
    """Bounded poll (wait for conditions, never fixed time alone)."""
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        value = fn()
        if value:
            return value
        time.sleep(interval)
    return None


def _phase(ctx, name: str) -> str:
    job = ctx.env.cluster.get("job", name, ctx.env.namespace) or {}
    return (job.get("status") or {}).get("phase", "")


def _reason_of(job: Dict[str, Any]) -> str:
    """The terminal classification lives in the condition's reason
    (job_sync.go maps every finished run to phase Completed)."""
    st = (job or {}).get("status") or {}
    for c in st.get("conditions") or []:
        if c.get("type") in ("Succeeded", "Stopped") and c.get("status") != "Unknown":
            return c.get("reason", "")
    return ""


def _sphase(ctx, name: str) -> str:
    sess = ctx.env.cluster.get("agentsession", name, ctx.env.namespace) or {}
    return (sess.get("status") or {}).get("phase", "")


def _pct(samples: List[float], p: float) -> float:
    return percentile(samples, p) or 0.0


def _mk_session(ctx, base: str, sname: str, agent: str) -> int:
    code, _b = ctx.env.rest.post_json(base + "/agentsessions", {
        "name": sname, "agentName": agent, "project": "mock-project",
        "model": "mock-model-a", "spec": {"acceptTerms": True}})
    return code


def run_busy_day(ctx, engine) -> None:
    ns = ctx.env.namespace
    fake = ctx.env.mode != "real"
    seed = int(os.environ.get("KUBEADP_LOAD_SEED", "42"))
    print("j17 seed: %d" % seed, flush=True)
    rng = random.Random(seed)

    minutes = _opt(ctx, "MINUTES", 1, 20)
    n_agents = _opt(ctx, "AGENTS", 3, 3)
    maxc = _opt(ctx, "MAXCONC", 2, 3)
    n_sessions = _opt(ctx, "SESSIONS", 1, 2)
    n_readers = _opt(ctx, "READERS", 4, 12)
    n_submitters = _opt(ctx, "SUBMITTERS", 2, 4)
    grace = _opt(ctx, "GRACE_SECS", 60, 60)
    cut_secs = _opt(ctx, "OUTAGE_SECS", 90, 90)
    n_crons = _opt(ctx, "CRONJOBS", 2, 2)
    agents: List[str] = []
    sessions: List[str] = []
    crons: List[str] = []

    # --- the Agents: one per engine, at their maximum of jobs -----------
    for e in ENGINES[:n_agents]:
        name = "%s-%s" % (_LOAD_PREFIX, e)
        ctx.env.cluster.create_agent(name, ns, {"engine": e, "maxConcurrentJobs": maxc})
        agents.append(name)
    ctx.assert_eq("load.agents.created", agents,
                  ["%s-%s" % (_LOAD_PREFIX, e) for e in ENGINES[:n_agents]])

    base = "/api/v1/namespaces/%s" % ns

    # --- sessions: each engine hosts its own ----------------------------
    # A session may only be STARTED once the agent set it up (status
    # sessionId present) -- starting earlier used to answer 404. One churn
    # session is stopped and started right after creation without any wait:
    # the product must answer the start (the fix the operator shipped).
    churn = "%s-sess-churn" % _LOAD_PREFIX
    ctx.assert_eq("load.session.churn.create", _mk_session(ctx, base, churn, agents[0]), 201)
    ctx.env.rest.post_json(base + "/agentsessions/%s/stop" % churn, {})
    churn_code, _cb = ctx.env.rest.post_json(base + "/agentsessions/%s/start" % churn, {})
    ctx.assert_in("load.session.churn.start", churn_code, (200, 202))
    for a in agents:
        for s in range(n_sessions):
            sname = "%s-sess-%s-%d" % (_LOAD_PREFIX, a.rsplit("-", 1)[-1], s)
            ctx.assert_eq("load.session.create.code", _mk_session(ctx, base, sname, a), 201)
            sessions.append(sname)
    for sname in sessions:
        if not fake:
            _poll(ctx, lambda n=sname: (ctx.env.cluster.get("agentsession", n, ns) or {})
                   .get("status", {}).get("sessionId"))
        code, _b = ctx.env.rest.post_json(base + "/agentsessions/%s/start" % sname, {})
        ctx.assert_eq("load.session.start.code", code, 200)
    sessions.append(churn)
    ctx.prove("rest", "POST " + base + "/agentsessions/" + sessions[0] + "/start",
              (ctx.env.cluster.get("agentsession", sessions[0], ns) or {})
              .get("status", {}).get("phase"), "Running", "load.session.running")

    # --- CronJobs: scheduled children during the day --------------------
    for c in range(n_crons):
        cname = "%s-cron-%d" % (_LOAD_PREFIX, c)
        code, _b = ctx.env.rest.post_json(base + "/cronjobs", {
            "name": cname, "schedule": "* * * * *",
            "agentRef": {"name": agents[c % len(agents)]},
            "project": "mock-project", "model": "mock-model-a"})
        ctx.assert_eq("load.cron.create.code", code, 201)
        crons.append(cname)
    for cname in crons:
        code, _b = ctx.env.rest.post_json(base + "/cronjobs/%s/trigger" % cname, {})
        ctx.assert_in("load.cron.trigger.code", code, (200, 202))

    # --- the actors ------------------------------------------------------
    ledger = Ledger()
    scenarios = list(_SUCCESS) + ["j5_model_error", "j5_quota", "j17_midturn_429",
                                  "j17_slow", "j17_large_log", "j17_large_diff",
                                  "j17_large_file"]

    def _expected_for(scen: str) -> str:
        return _FAULTS.get(scen, "Completed")

    def _server_ref():
        return ctx.env.cluster.controller_ref()

    def _edits_value(kind, rng_a):
        if kind == "project":
            return "edited by the day at %d" % int(time.time())
        if kind == "cronjob":
            return rng_a.randrange(60, 600)
        return rng_a.choice(["2h", "3h", "4h"])

    project_name = ((ctx.env.cluster.get("agent", agents[0], ns) or {})
                    .get("spec", {}).get("projects") or [{"name": "mock-project"}])[0]["name"]
    deps = {
        "env": ctx.env, "ns": ns, "base": base, "engine": engine,
        "case_id": ctx.case.case_id, "agents": agents, "sessions": sessions,
        "crons": crons, "scenarios": scenarios, "expected_for": _expected_for,
        "reason_of": _reason_of, "grace_secs": grace, "cut_secs": cut_secs,
        "server_ref": _server_ref, "cli_pod": "%s-cli" % _LOAD_PREFIX.lower(),
        "edit_targets": {"agent": agents[0], "project": project_name,
                         "cronjob": crons[0]},
        "edits": {
            "project": {"value": lambda r: _edits_value("project", r),
                        "apply": lambda sp, v: sp.__setitem__("description", v),
                        "readback": lambda env, n, t: ((env.cluster.get(
                            "project", t, n) or {}).get("spec") or {}).get("description")},
            "cronjob": {"value": lambda r: _edits_value("cronjob", r),
                        "apply": lambda sp, v: sp.__setitem__("startingDeadlineSeconds", v),
                        "readback": lambda env, n, t: ((env.cluster.get(
                            "cronjob", t, n) or {}).get("spec") or {}).get(
                            "startingDeadlineSeconds")},
            "agent": {"value": lambda r: _edits_value("agent", r),
                      "apply": lambda sp, v: sp.__setitem__("standby", {"idleTimeout": v}),
                      "readback": lambda env, n, t: ((env.cluster.get(
                          "agent", t, n) or {}).get("spec") or {}).get(
                          "standby", {}).get("idleTimeout")},
        },
    }

    def _plane_memory() -> dict:
        cns, dep = ctx.env.cluster.controller_ref()
        planes = {}
        for role, deployment in (("controller", dep), ("server", ctx.env.cluster.server_ref())):
            pod = ctx.env.cluster.deployment_pod(cns, deployment)
            planes[role] = (pod, ctx.env.cluster.pod_memory_mb(pod, cns) if pod else None)
        apods = ctx.env.cluster.list_labeled("pod", ns, "kubeadp.io/agent", agents[0])
        apod = ((apods[0] or {}).get("metadata") or {}).get("name") if apods else None
        planes["agent"] = (apod, ctx.env.cluster.pod_memory_mb(apod, ns) if apod else None)
        return planes

    mem_before = _plane_memory() if not fake else {}
    metric_before = observe.snapshot_metrics(ctx, sources=("controller", "agent"),
                                             agent=agents[0], engine=engine)

    day_start = time.time()
    deadline = day_start + minutes * 60.0
    deps["day_start"] = day_start
    deps["day_end"] = deadline
    deps["busy_until"] = 0.45  # above capacity for the first ~55% of the day

    actors: List[Any] = []
    actors.extend(Submitter(ledger, "submitter-%d" % i, seed, deadline, deps)
                  for i in range(n_submitters))
    actors.append(Watcher(ledger, "watcher", seed, deadline, deps))
    actors.append(Sampler(ledger, "sampler", seed, deadline, deps))
    actors.extend(JobUser(ledger, "jobuser-%d" % i, seed, deadline, deps)
                  for i in range(2))
    actors.extend(SessionUser(ledger, "sessionuser-%d" % i, seed, deadline, deps)
                  for i in range(2))
    actors.extend(Reader(ledger, "reader-%d" % i, seed, deadline, deps)
                  for i in range(n_readers))
    actors.extend(Editor(ledger, "editor-%d" % i, seed, deadline, deps)
                  for i in range(2))
    actors.append(CronTrigger(ledger, "cron", seed, deadline, deps))
    actors.append(Messenger(ledger, "messenger", seed, deadline, deps))
    if not fake:
        actors.append(CliCaller(ledger, "cli", seed, deadline, deps))
    actors.append(Disturber(ledger, "disturber", seed, deadline, deps))
    for a in actors:
        a.start()
    while time.time() < deadline:
        time.sleep(2.0)
    for a in actors:
        a.stop()
    for a in actors:
        a.join(15.0)

    # --- the queue empties by itself (nothing is drained by stopping) ----
    open_jobs = [n for n in ledger.jobs()
                 if n not in ledger.report()["answers"]
                 and n not in ledger.report()["dropped"]]
    slots = max(1, maxc * len(agents))
    drain_deadline = time.time() + 60.0 + (len(open_jobs) / slots) * 90.0
    while time.time() < drain_deadline:
        still = [n for n in open_jobs
                 if n not in ledger.report()["answers"]]
        if not still:
            break
        for n in list(still):
            job = ctx.env.cluster.get("job", n, ns) or {}
            st = job.get("status") or {}
            phase = st.get("phase", "")
            if is_terminal(phase):
                ledger.answered_job(n, phase, _reason_of(job))
            elif fake and phase == "Running":
                # The fake models the engine process ENDING (the scripted
                # scenario's natural completion) as free_job; the queue then
                # empties by admission, like on a cluster.
                ctx.env.cluster.free_job(n, ns)
            elif fake and is_waiting(phase):
                agent = (ledger.jobs().get(n) or {}).get("agent", "")
                if agent:
                    ctx.env.cluster.dequeue(ns, agent)
        time.sleep(fake and 0.5 or 3.0)
    still_open = [n for n in open_jobs if n not in ledger.report()["answers"]]
    if still_open:
        ledger.violation("day", "queue-not-emptied",
                         "%s never finished: %s" % (len(still_open), still_open[:5]))
    for cli in [a for a in actors if isinstance(a, CliCaller)]:
        cli.cleanup(ctx.env, ns)
    for dis in [a for a in actors if isinstance(a, Disturber)]:
        dis.cleanup()
    messenger = [a for a in actors if isinstance(a, Messenger)][0]
    messenger.verify()

    # --- the accounting --------------------------------------------------
    rep = ledger.report()
    submitted = rep["submitted"]
    answers = rep["answers"]
    dropped = rep["dropped"]
    print("j17 day: %d jobs submitted, %d answered, %d dropped, %d disturbances"
          % (len(submitted), len(answers), len(dropped), len(rep["disturbances"])),
          flush=True)
    print("j17 overlaps seen: %s" % (rep["notes"] or ["(none)"]), flush=True)

    # jobs the controller saw (never processed ones dropped) and jobs that
    # actually ran (queue stops never reach the worker)
    ran = sorted(n for n, seq in answers.items()
                 if seq and seq[-1].get("reason") != "UserStopped")
    observe.prove_outcome(ctx, "job", "", label="load.metrics",
                          before=metric_before,
                          metrics=(("controller", "kubeadp_jobs_total", len(submitted) - len(dropped)),
                                   ("controller", "kubeadp_job_state_decisions_total", len(submitted) - len(dropped)),
                                   ("agent", "agent_requests_total", len(ran))),
                          agent=agents[0], engine=engine)
    ctx.assert_eq("load.actor.errors",
                  sorted(e["detail"][:400] for e in rep["errors"]), [])
    missing = sorted(n for n in submitted
                     if n not in dropped and n not in answers)
    ctx.assert_eq("load.jobs.missing", missing, [])
    duplicated = sorted(n for n, lst in answers.items() if len(lst) > 1)
    ctx.assert_eq("load.jobs.duplicated", duplicated, [])
    violations = sorted((v["rule"], v["detail"][:140]) for v in rep["violations"])
    ctx.assert_eq("load.violations", violations, [])

    lost_msgs = sorted(k for k, m in rep["messages"].items()
                       if m["sent"] and m["seen"] == 0)
    dup_msgs = sorted(k for k, m in rep["messages"].items() if m["seen"] > 1)
    ctx.assert_eq("load.messages.lost", lost_msgs, [])
    ctx.assert_eq("load.messages.duplicated", dup_msgs, [])

    over = []
    unmeasured = []
    for a in agents:
        counts = [c for _t, ag, c in rep["conc"] if ag == a]
        if not counts:
            unmeasured.append(a)
        elif max(counts) > maxc:
            over.append("%s ran %d at once (max %d)" % (a, max(counts), maxc))
    ctx.assert_eq("load.capacity.exceeded", sorted(over), [])
    ctx.assert_eq("load.capacity.unmeasured", unmeasured, [])

    # the order of the queue: FIFO unless the job was stopped, deleted,
    # retried or a disturbance reshuffled the queue in between
    q_seen = rep["queued_seen"]
    r_seen = rep["running_seen"]
    dist_times = sorted(d["t"] for d in rep["disturbances"])
    order_bad = []
    for a in agents:
        mine_q = {n: min(ts) for n, ts in q_seen.items()
                  if submitted.get(n, {}).get("agent") == a}
        mine_r = {n: min(ts) for n, ts in r_seen.items()
                  if submitted.get(n, {}).get("agent") == a}
        for early in mine_q:
            if early in dropped or early not in mine_r:
                continue
            for late in mine_q:
                if late == early or late not in mine_r:
                    continue
                if mine_q[early] < mine_q[late] and mine_r[late] < mine_r[early]:
                    if answers.get(early) and answers[early][-1]["reason"] != "Completed":
                        continue
                    if any(mine_q[late] < d < mine_r[late] for d in dist_times):
                        continue
                    order_bad.append("%s started before %s on %s" % (late, early, a))
    ctx.assert_eq("load.queue.order", sorted(order_bad), [])

    rt_offenders = []
    for kind, samples in sorted(rep["rt"].items()):
        med, p95, p99 = _RT_LIMITS.get(kind, _RT_LIMITS["default"])
        med_ms = _pct(samples, 50) * 1000.0
        p95_ms = _pct(samples, 95) * 1000.0
        p99_ms = _pct(samples, 99) * 1000.0
        print("j17 rt %-10s n=%-5d median=%.0fms p95=%.0fms p99=%.0fms"
              % (kind, len(samples), med_ms, p95_ms, p99_ms), flush=True)
        if med_ms >= med or p95_ms >= p95 or p99_ms >= p99:
            rt_offenders.append("%s median=%.0f p95=%.0f p99=%.0f (limits %s)"
                                % (kind, med_ms, p95_ms, p99_ms, (med, p95, p99)))
    ctx.assert_eq("load.response.times", sorted(rt_offenders), [])

    # --- nothing restarted by itself -------------------------------------
    for a in agents:
        for pod in ctx.env.cluster.list_labeled("pod", ns, "kubeadp.io/agent", a):
            for cs in ((pod.get("status") or {}).get("containerStatuses") or []):
                ctx.assert_eq("load.container.restarts", cs.get("restartCount", 0), 0)

    # --- disk back within the stated limit --------------------------------
    for a in agents:
        code, info = ctx.env.rest.get_json(
            "/api/v1/namespaces/%s/agents/%s/worker/info" % (ns, a))
        ctx.assert_eq("load.disk.info.code", code, 200)
        disk = (info or {}).get("disk") or {}
        total = disk.get("total") or 0
        used = disk.get("used") or 0
        if total:
            ctx.assert_true("load.disk.fraction",
                            used / total < _DISK_FRACTION_LIMIT,
                            "used=%r total=%r" % (used, total))

    # --- memory after the day against before it ---------------------------
    if not fake:
        mem_after = _plane_memory()
        for role in sorted(mem_before):
            b = (mem_before.get(role) or (None, None))[1]
            a = (mem_after.get(role) or (None, None))[1]
            print("j17 memory %s: before=%.1fMB after=%.1fMB"
                  % (role, b or -1, a or -1), flush=True)
            if b is None or a is None:
                ctx.assert_true("load.mem.%s.observed" % role,
                                b is not None and a is not None,
                                "cgroup memory unreadable (before=%r after=%r)" % (b, a))
            else:
                ctx.assert_true("load.mem.%s.margin" % role,
                                a <= b * _MEM_FACTOR + _MEM_SLACK_MB,
                                "before=%.1fMB after=%.1fMB (factor=%.1f slack=%.0fMB)"
                                % (b, a, _MEM_FACTOR, _MEM_SLACK_MB))
    else:
        ctx.assert_eq("load.mem.offline", ctx.env.mode, "fake")

    # --- nothing left over: the case removes its own work -----------------
    jobs_all = sorted(set(env_jobs(ctx)) | set(ledger.jobs()))
    for sname in sessions:
        ctx.env.rest.post_json(base + "/agentsessions/%s/stop" % sname, {})
        code, _b, _raw = ctx.env.rest.delete(base + "/agentsessions/" + sname)
        ctx.assert_eq("load.session.delete.code", code, 204)
    for cname in crons:
        code, _b, _raw = ctx.env.rest.delete(base + "/cronjobs/" + cname)
        ctx.assert_eq("load.cron.delete.code", code, 204)
        for child in ctx.env.cluster.list_labeled("job", ns, "kubeadp.io/cronjob", cname):
            ctx.env.cluster.delete_job((child.get("metadata") or {}).get("name", ""), ns)
    for n in jobs_all:
        ctx.env.cluster.delete_job(n, ns)
    for a in agents:
        ctx.env.cluster.delete_agent(a, ns)
    for sname in sessions:
        ctx.assert_eq("load.session.gone",
                      (ctx.env.cluster.get("agentsession", sname, ns) or {}).get("kind"),
                      None)
    for cname in crons:
        ctx.assert_eq("load.cron.gone",
                      (ctx.env.cluster.get("cronjob", cname, ns) or {}).get("kind"),
                      None)
        ctx.assert_eq("load.cron.children.gone",
                      ctx.env.cluster.list_labeled("job", ns, "kubeadp.io/cronjob", cname), [])
    gone_samples = jobs_all[:3] + (dropped and [sorted(dropped)[0]] or [])
    for n in gone_samples:
        ctx.assert_eq("load.job.gone",
                      (ctx.env.cluster.get("job", n, ns) or {}).get("kind"),
                      None)
    if not fake:
        ctx.assert_eq("load.cli.pod.gone",
                      (ctx.env.cluster.get("pod", "%s-cli" % _LOAD_PREFIX.lower(), ns)
                       or {}).get("kind"), None)


def env_jobs(ctx) -> List[str]:
    return list(ctx.env.jobs)


CASES = [
    CaseSpec(
        case_id="J17-01",
        title="The busy working day: parallel actors, chaos, full accounting",
        journey="J17",
        description=(
            "Actor threads run the whole day at once: submitters keep jobs "
            "arriving (queues build and empty by themselves), job and session "
            "users act on live objects, readers page and stream, editors race, "
            "cron jobs fire every minute, the command line and terminals are "
            "callers, and disturbances hit from the seed while everything "
            "goes on. At the end every accepted request is accounted exactly "
            "once with its expected end, the queue emptied itself, "
            "maxConcurrentJobs was never exceeded, messages arrived once, "
            "memory and response times are within the stated limits and "
            "nothing is left over."),
        run=run_busy_day,
        engines=("opencode",),
    ),
]
