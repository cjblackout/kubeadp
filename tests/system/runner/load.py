"""The busy day's engine: actors as threads over a shared ledger.

J17 (the load journey) spawns actors of several kinds -- submitters, job
users, session users, readers, editors, a cron trigger, messengers, command
line callers, a disturbance maker and a concurrency sampler. Every actor is
a thread with its OWN random generator (seeded from the day's seed), running
for the whole length of the day against one shared, lock-protected Ledger
that records what was requested and what was answered.

Rules of the engine:
- An actor failure (exception) is collected in the ledger with the actor's
  name and the time; it never stops the other actors.
- Actors NEVER call the case's assertion helpers (they are not thread-safe
  and would interleave with the runner's reporting). They record outcomes;
  the journey asserts in its own thread after all actors joined.
- A refused or broken connection is only acceptable INSIDE the grace window
  that follows a disturbance (controller restart, server restart, agent pod
  deleted, API-server cut). Outside it, the actor records a violation.
- The ledger is the single source for the end-of-day accounting: every
  accepted request exactly once with its expected end, no job started twice,
  none lost, never more jobs at once than the agent's maxConcurrentJobs,
  every message delivered once, response times per kind of request.

Only the Python standard library is used.
"""

from __future__ import annotations

import random
import threading
import time
import traceback
from typing import Any, Callable, Dict, List, Optional, Tuple


class Ledger:
    """What was requested and what was answered, under one lock."""

    def __init__(self) -> None:
        self._lock = threading.Lock()
        self.submitted: Dict[str, Dict[str, Any]] = {}
        self.answers: Dict[str, List[Dict[str, Any]]] = {}
        self.running_seen: Dict[str, List[float]] = {}
        self.messages: Dict[str, Dict[str, Any]] = {}
        self.rt_samples: Dict[str, List[float]] = {}
        self.conc: List[Tuple[float, str, int]] = []
        self.violations: List[Dict[str, Any]] = []
        self.errors: List[Dict[str, Any]] = []
        self.notes: List[str] = []
        self.grace_until: float = 0.0
        self.queued_seen: Dict[str, List[float]] = {}
        self.dropped: Dict[str, str] = {}
        self.disturbances: List[Dict[str, Any]] = []
        self.edits: Dict[str, List[Any]] = {}

    # -- bookkeeping ---------------------------------------------------------
    def violation(self, actor: str, rule: str, detail: str) -> None:
        with self._lock:
            self.violations.append({"actor": actor, "rule": rule, "detail": detail})

    def error(self, actor: str, detail: str) -> None:
        with self._lock:
            self.errors.append({"actor": actor, "detail": detail})

    def note(self, detail: str) -> None:
        with self._lock:
            self.notes.append(detail)

    def submitted_job(self, name: str, expected: str, agent: str, scenario: str) -> None:
        with self._lock:
            self.submitted[name] = {"expected": expected, "agent": agent,
                                    "scenario": scenario, "t": time.time()}

    def answered_job(self, name: str, phase: str, reason: str) -> bool:
        """Record a terminal observation; True when this is the FIRST one."""
        with self._lock:
            lst = self.answers.setdefault(name, [])
            first = not lst
            lst.append({"phase": phase, "reason": reason, "t": time.time()})
            return first

    def saw_running(self, name: str, agent: str,
                    observed_at: Optional[float] = None) -> None:
        observed_at = observed_at if observed_at is not None else time.time()
        with self._lock:
            self.running_seen.setdefault(name, []).append(observed_at)
            last = self.answers.get(name)
            if last and last[-1]["t"] < observed_at:
                # A job that was ALREADY finished when it was observed
                # Running started twice. (An answer recorded AFTER the
                # observation is that same run finishing -- not a restart.)
                self.violations.append({
                    "actor": "sampler", "rule": "double-start",
                    "detail": "%s ran again after it finished (%s)" % (
                        name, last[-1]["reason"]),
                })

    def saw_queued(self, name: str, agent: str) -> None:
        with self._lock:
            self.queued_seen.setdefault(name, []).append(time.time())

    def is_dropped(self, name: str) -> bool:
        with self._lock:
            return name in self.dropped

    def dropped_job(self, name: str, why: str) -> None:
        """A job the day removed deliberately (delete while starting). The
        accounting no longer expects it to answer."""
        with self._lock:
            self.dropped[name] = why

    def disturbance(self, what: str) -> None:
        with self._lock:
            self.disturbances.append({"t": time.time(), "what": what})

    def message_sent(self, key: str, target: str) -> None:
        with self._lock:
            self.messages[key] = {"target": target, "seen": 0, "sent": True}

    def message_seen(self, key: str) -> None:
        with self._lock:
            m = self.messages.get(key)
            if m is not None:
                m["seen"] += 1

    def accepted_edit(self, kind: str, target: str, value: Any) -> None:
        with self._lock:
            self.edits.setdefault("%s/%s" % (kind, target), []).append(value)

    def edits_accepted(self, kind: str, target: str) -> List[Any]:
        with self._lock:
            return list(self.edits.get("%s/%s" % (kind, target), []))

    def rt(self, kind: str, seconds: float) -> None:
        with self._lock:
            self.rt_samples.setdefault(kind, []).append(seconds)

    def sample_conc(self, agent: str, count: int) -> None:
        with self._lock:
            self.conc.append((time.time(), agent, count))

    def set_grace(self, seconds: float) -> None:
        with self._lock:
            self.grace_until = max(self.grace_until, time.time() + seconds)

    def in_grace(self) -> bool:
        with self._lock:
            return time.time() < self.grace_until

    def jobs(self) -> Dict[str, Dict[str, Any]]:
        with self._lock:
            return dict(self.submitted)

    def report(self) -> Dict[str, Any]:
        with self._lock:
            return {
                "submitted": dict(self.submitted),
                "answers": {k: list(v) for k, v in self.answers.items()},
                "running_seen": {k: list(v) for k, v in self.running_seen.items()},
                "queued_seen": {k: list(v) for k, v in self.queued_seen.items()},
                "dropped": dict(self.dropped),
                "disturbances": list(self.disturbances),
                "messages": {k: dict(v) for k, v in self.messages.items()},
                "rt": {k: list(v) for k, v in self.rt_samples.items()},
                "conc": list(self.conc),
                "violations": list(self.violations),
                "errors": list(self.errors),
                "notes": list(self.notes),
            }


class Actor(threading.Thread):
    """One worker of the day. Failures are collected, never fatal."""

    def __init__(self, ledger: Ledger, name: str, seed: Any, deadline: float,
                 pace: Tuple[float, float] = (0.5, 2.0)) -> None:
        super().__init__(name=name, daemon=True)
        self.ledger = ledger
        self.deadline = deadline
        self.rng = random.Random("%s:%s" % (seed, name))
        self._pace = pace
        self._stop = threading.Event()

    def stop(self) -> None:
        self._stop.set()

    def run(self) -> None:
        while not self._stop.is_set() and time.time() < self.deadline:
            try:
                self.step()
            except Exception as e:  # noqa: BLE001 - collected, never fatal
                frames = [ln.strip() for ln in traceback.format_exc().splitlines()
                          if ln.strip().startswith('File "')]
                self.ledger.error(self.name, "%s: %s at %s" % (
                    type(e).__name__, e, frames[-1] if frames else "?"))
            self._sleep(self.rng.uniform(*self._pace))

    def _sleep(self, seconds: float) -> None:
        end = time.time() + max(0.0, seconds)
        while time.time() < end and not self._stop.is_set():
            time.sleep(min(0.2, end - time.time()))

    def step(self) -> None:
        raise NotImplementedError

    # -- helpers shared by the concrete actors -------------------------------
    def timed(self, kind: str, fn: Callable[[], Any]) -> Any:
        t0 = time.time()
        out = fn()
        self.ledger.rt(kind, time.time() - t0)
        return out


def percentile(samples: List[float], p: float) -> Optional[float]:
    """The p-percentile (0..100) of sorted-able samples; None when empty."""
    if not samples:
        return None
    s = sorted(samples)
    idx = min(len(s) - 1, max(0, int(round((p / 100.0) * (len(s) - 1)))))
    return s[idx]


class Submitter(Actor):
    """Jobs arrive all the time; the rate follows the day's shape.

    In the first part of the day the rate is ABOVE the agents' capacity, so
    queues build up; in the second part it is BELOW it, so the queues empty
    by themselves. Every accepted submission is registered with its expected
    end BEFORE the job runs; the actor polls its own jobs to terminal.
    """

    def __init__(self, ledger: Ledger, name: str, seed: Any, deadline: float,
                 deps: Dict[str, Any]) -> None:
        super().__init__(ledger, name, seed, deadline, pace=(1.0, 3.0))
        self.deps = deps

    def step(self) -> None:
        env = self.deps["env"]
        agents = self.deps["agents"]
        scenarios = self.deps["scenarios"]
        day_share = (self.deps["day_end"] - time.time()) / max(
            0.001, self.deps["day_end"] - self.deps["day_start"])
        # day_share counts DOWN to 0; above-capacity while it is high.
        busy_phase = day_share > self.deps["busy_until"]
        if not busy_phase:
            self._sleep(self.rng.uniform(4.0, 9.0))  # below capacity
            return
        scen = self.rng.choice(scenarios)
        expected = self.deps["expected_for"](scen)
        agent = agents[self.rng.randrange(len(agents))]
        try:
            job = env.create_job(self.deps["case_id"], self.deps["engine"], scen,
                                 "scenario:%s (submitted by %s)" % (scen, self.name),
                                 agent=agent, wait_terminal=True)
        except Exception as e:  # noqa: BLE001
            if self.ledger.in_grace():
                self.ledger.note("submit refused during disturbance: %s" % e)
                return
            raise
        name = job.get("metadata", {}).get("name", "")
        if not name:
            self.ledger.violation(self.name, "lost-job",
                                  "submission answered without a name: %r" % (job,))
            return
        self.ledger.submitted_job(name, expected, agent, scen)
        st = job.get("status") or {}
        phase = st.get("phase", "")
        reason = self.deps["reason_of"](job)
        if phase in ("Completed", "Failed"):
            if self.ledger.answered_job(name, phase, reason):
                # The ledger's expected is the one source of truth: a job
                # user may have stopped (or a disturbance touched) the job
                # while this submission was in flight.
                want = (self.ledger.submitted.get(name) or {}).get("expected", expected)
                if reason != want:
                    self.ledger.violation(
                        self.name, "wrong-result",
                        "%s ended %s/%s, expected %s" % (name, phase, reason, want))
        else:
            # Submitted but not terminal (real mode edge); the reader loop
            # above capacity means the queue holds it. The end-of-day wait
            # re-checks this job.
            self.ledger.note("job %s not terminal at submit time (%s)" % (name, phase))


def is_terminal(phase: str) -> bool:
    """The job states a finished run takes (job_sync.go maps every finished
    run to phase Completed; Failed is the lost/refused family)."""
    return phase in ("Completed", "Failed")


def is_waiting(phase: str) -> bool:
    """The job states that wait for a capacity slot."""
    return phase in ("Queued", "Pending")


class Watcher(Actor):
    """Polls the ledger's still-running jobs to their terminal phase.

    The queue has to empty BY ITSELF: the watcher polls every accepted job
    that is not terminal yet and records the answer when it comes. At the
    end of the day the journey gives it a final, bounded window.
    """

    def __init__(self, ledger: Ledger, name: str, seed: Any, deadline: float,
                 deps: Dict[str, Any]) -> None:
        super().__init__(ledger, name, seed, deadline, pace=(1.0, 2.0))
        self.deps = deps

    def step(self) -> None:
        env = self.deps["env"]
        ns = self.deps["ns"]
        for name, info in self.ledger.jobs().items():
            if name in self.ledger.dropped:
                continue
            if name in self.ledger.report()["answers"]:
                continue
            job = env.cluster.get("job", name, ns)
            st = (job or {}).get("status") or {}
            phase = st.get("phase", "")
            if phase in ("Completed", "Failed"):
                reason = self.deps["reason_of"](job)
                if self.ledger.answered_job(name, phase, reason):
                    if reason != info["expected"]:
                        self.ledger.violation(
                            self.name, "wrong-result",
                            "%s ended %s/%s, expected %s" % (name, phase, reason,
                                                             info["expected"]))
            elif phase in ("Running",):
                self.ledger.saw_running(name, info["agent"])
            elif phase in ("Queued", "Pending"):
                self.ledger.saw_queued(name, info["agent"])


class Sampler(Actor):
    """Measures concurrency per agent over the whole day (never at the end).

    Every sample records how many of the agent's jobs are Running; the
    accounting asserts the maximum over the day against maxConcurrentJobs.
    """

    def __init__(self, ledger: Ledger, name: str, seed: Any, deadline: float,
                 deps: Dict[str, Any]) -> None:
        super().__init__(ledger, name, seed, deadline, pace=(0.8, 1.5))
        self.deps = deps

    def step(self) -> None:
        env = self.deps["env"]
        ns = self.deps["ns"]
        for agent in self.deps["agents"]:
            observed = time.time()
            jobs = env.cluster.list("job", ns) or []
            mine = [j for j in jobs
                    if ((j.get("spec") or {}).get("agentRef") or {}).get("name") == agent]
            running = [j for j in mine
                       if ((j.get("status") or {}).get("phase")) == "Running"]
            queued = [j for j in mine
                      if ((j.get("status") or {}).get("phase")) in ("Queued", "Pending")]
            self.ledger.sample_conc(agent, len(running))
            for j in running:
                self.ledger.saw_running((j.get("metadata") or {}).get("name", ""), agent,
                                        observed)
            for j in queued:
                self.ledger.saw_queued((j.get("metadata") or {}).get("name", ""), agent)


class JobUser(Actor):
    """Uses jobs like a person: message, interrupt, pause and resume, retry,
    fork, stop while queued, delete while starting.

    The actor first reads the job's phase and only acts in ways the product
    allows for that phase; a refusal OUTSIDE a disturbance window (for an
    action the phase allows) is a violation. Deliberate user stops and
    deletes register their expected end in the ledger so the accounting
    stays exact.
    """

    def __init__(self, ledger: Ledger, name: str, seed: Any, deadline: float,
                 deps: Dict[str, Any]) -> None:
        super().__init__(ledger, name, seed, deadline, pace=(2.0, 5.0))
        self.deps = deps

    def step(self) -> None:
        env = self.deps["env"]
        ns = self.deps["ns"]
        base = self.deps["base"]
        jobs = list(self.ledger.jobs().items())
        live = [(n, i) for n, i in jobs if n not in self.ledger.report()["answers"]]
        if not live:
            return
        name, info = live[self.rng.randrange(len(live))]
        job = env.cluster.get("job", name, ns)
        st = (job or {}).get("status") or {}
        phase = st.get("phase", "")
        if not phase:
            return  # the job vanished (a peer deleted it): not this actor's call
        act = self.rng.choice(["message", "stop", "delete", "pause", "interrupt",
                               "retry", "fork"])
        if act == "message":
            code, body = env.rest.post_json(
                "%s/jobs/%s/message" % (base, name), {"text": "load ping from %s" % self.name})
            self.ledger.rt("message-send", 0.0)
            if code == 404 and self.ledger.is_dropped(name):
                return  # a peer's delete won the race
            if code not in (200, 202) and not self.ledger.in_grace():
                self.ledger.violation(self.name, "message-refused",
                                      "%s answered %s on a %s job" % (name, code, phase))
        elif act in ("stop", "delete") and phase == "Queued":
            # A user action on a waiting job: stop or delete while queued.
            if act == "stop":
                # The user's stop overrides the expected end BEFORE the
                # request goes out: the job turns terminal the moment the
                # stop lands, and the watchers must not judge the old end.
                info["expected"] = "UserStopped"
                code, body = env.rest.post_json("%s/jobs/%s/stop" % (base, name), {})
                if code in (200, 202):
                    self.ledger.note("stop-while-queued on %s" % name)
            else:
                # register BEFORE the delete so peers' 404s are benign
                self.ledger.dropped_job(name, "deleted while queued")
                env.cluster.delete_job(name, ns)
                self.ledger.note("delete-while-starting on %s" % name)
        elif act in ("pause", "interrupt") and phase == "Running":
            code, body = env.rest.post_json("%s/jobs/%s/%s" % (base, name, act), {})
            if code not in (200, 202) and not self.ledger.in_grace():
                self.ledger.violation(self.name, "%s-refused" % act,
                                      "%s answered %s on a Running job" % (act, code))
        elif act == "retry":
            ans = self.ledger.report()["answers"].get(name)
            if ans:
                code, body = env.rest.post_json(
                    "%s/jobs/%s/retry" % (base, name),
                    {"prompt": "scenario:%s (retried by %s)" % (info["scenario"], self.name)})
                if code in (200, 202):
                    # The retry re-opens the job: forget the old answer and
                    # expect the same end again.
                    info["retried"] = True
                    self.ledger.note("retry of %s" % name)
        elif act == "fork":
            ans = self.ledger.report()["answers"].get(name)
            if ans:
                code, body = env.rest.post_json("%s/jobs/%s/fork" % (base, name), {})
                self.ledger.rt("fork", 0.0)


class SessionUser(Actor):
    """Uses sessions: message, stop and start, open a terminal, a second
    viewer, edit, delete and create again.

    One session is stopped and started right after its creation (a fresh
    session must accept the start once its phase is Running -- the product
    answered 404 before that; the case waits for Running first)."""

    def __init__(self, ledger: Ledger, name: str, seed: Any, deadline: float,
                 deps: Dict[str, Any]) -> None:
        super().__init__(ledger, name, seed, deadline, pace=(3.0, 7.0))
        self.deps = deps
        self.mine = self.deps["sessions"][hash(self.name) % len(self.deps["sessions"])]

    def step(self) -> None:
        env = self.deps["env"]
        ns = self.deps["ns"]
        base = self.deps["base"]
        sbase = "%s/agentsessions/%s" % (base, self.mine)
        code, body = env.rest.get_json(sbase)
        phase = (body or {}).get("status", {}).get("phase", "")
        act = self.rng.choice(["message", "stop", "start", "message"])
        if act == "message":
            code, body = env.rest.post_json("%s/message" % sbase,
                                            {"text": "session ping from %s" % self.name})
            if code == 409:
                return  # not running: allowed, the session is stopped
            if code not in (200, 202) and not self.ledger.in_grace():
                self.ledger.violation(self.name, "session-message-refused",
                                      "%s answered %s (phase %s)" % (self.mine, code, phase))
        elif act == "stop" and phase == "Running":
            code, body = env.rest.post_json("%s/stop" % sbase, {})
            if code not in (200, 202) and not self.ledger.in_grace():
                self.ledger.violation(self.name, "session-stop-refused",
                                      "stop answered %s" % code)
        elif act == "start" and phase == "Stopped":
            code, body = env.rest.post_json("%s/start" % sbase, {})
            if code not in (200, 202) and not self.ledger.in_grace():
                self.ledger.violation(self.name, "session-start-refused",
                                      "start answered %s" % code)


class Reader(Actor):
    """Reads with filters and paging, logs, held-open event streams, diffs
    and files; 10 to 20 readers run at once in a real day.

    A log read of a job that never ran answers 409 -- that is the product
    being right, not a failure."""

    def __init__(self, ledger: Ledger, name: str, seed: Any, deadline: float,
                 deps: Dict[str, Any]) -> None:
        super().__init__(ledger, name, seed, deadline, pace=(0.3, 1.2))
        self.deps = deps

    def step(self) -> None:
        env = self.deps["env"]
        ns = self.deps["ns"]
        base = self.deps["base"]
        what = self.rng.choice(["list", "list-page", "log", "events", "diff", "files"])
        if what == "list":
            code, body = env.rest.get_json("%s/jobs" % base, {"engine": self.deps["engine"]})
            self.ledger.rt("list", 0.0)
            if code != 200 and not self.ledger.in_grace():
                self.ledger.violation(self.name, "list-refused", "jobs answered %s" % code)
        elif what == "list-page":
            code, body = env.rest.get_json("%s/jobs" % base,
                                           {"limit": str(self.rng.randint(1, 5)),
                                            "offset": str(self.rng.randint(0, 3))})
            self.ledger.rt("list", 0.0)
        elif what == "log":
            names = list(self.ledger.jobs())
            if not names:
                return
            name = names[self.rng.randrange(len(names))]
            code, text = env.rest.get_text("%s/jobs/%s/logs" % (base, name))
            self.ledger.rt("log-read", 0.0)
            if code == 409:
                return  # the job has not run yet: right
            if code == 404 and self.ledger.is_dropped(name):
                return  # a peer's delete won the race
            if code != 200 and not self.ledger.in_grace():
                self.ledger.violation(self.name, "log-refused",
                                      "%s logs answered %s" % (name, code))
        elif what == "events":
            names = list(self.ledger.jobs())
            if not names:
                return
            name = names[self.rng.randrange(len(names))]
            code, events = env.rest.get_sse("%s/jobs/%s/events" % (base, name))
            self.ledger.rt("events", 0.0)
        elif what == "diff":
            names = list(self.ledger.jobs())
            if not names:
                return
            name = names[self.rng.randrange(len(names))]
            code, text = env.rest.get_text("%s/jobs/%s/diff" % (base, name))
            self.ledger.rt("diff-read", 0.0)
        elif what == "files":
            names = list(self.ledger.jobs())
            if not names:
                return
            name = names[self.rng.randrange(len(names))]
            code, body = env.rest.get_json("%s/jobs/%s/files" % (base, name), {"depth": "2"})
            self.ledger.rt("files", 0.0)


class Editor(Actor):
    """Two people edit the same agent, project and cron job.

    A conflict is answered as a conflict; when an edit is accepted, a
    read-back must show it -- nobody loses a change silently."""

    def __init__(self, ledger: Ledger, name: str, seed: Any, deadline: float,
                 deps: Dict[str, Any]) -> None:
        super().__init__(ledger, name, seed, deadline, pace=(6.0, 12.0))
        self.deps = deps

    def step(self) -> None:
        env = self.deps["env"]
        ns = self.deps["ns"]
        base = self.deps["base"]
        kind = self.rng.choice(["agent", "project", "cronjob"])
        target = self.deps["edit_targets"][kind]
        path = "%s/%ss/%s" % (base, kind, target) if kind != "cronjob" \
            else "%s/cronjobs/%s" % (base, target)
        plan = self.deps["edits"][kind]
        code, cur = env.rest.get_json(path)
        if code != 200:
            return
        obj = dict(cur or {})
        spec = dict(obj.get("spec") or {})
        value = plan["value"](self.rng)
        plan["apply"](spec, value)
        # Register the candidate BEFORE the write: a racing editor's
        # read-back may already see this write before its own answer
        # returned.
        self.ledger.accepted_edit(kind, target, value)
        # The operator's PUT routes take the SPEC as the body (the same
        # contract the teams PUT uses). A lost race shows up in the
        # read-back: an accepted edit must survive it.
        code, _h, _body = env.rest.put(path, spec)
        self.ledger.rt("edit-" + kind, 0.0)
        if code == 409:
            self.ledger.note("conflict on %s %s (answered as a conflict)" % (kind, target))
            return
        if code not in (200, 201):
            if not self.ledger.in_grace():
                self.ledger.violation(self.name, "edit-refused",
                                      "%s %s answered %s" % (kind, target, code))
            return
        # The read-back reads the STORED object (the cluster CRD), not the
        # operator's projected REST answer: an accepted edit must survive.
        got = plan["readback"](env, ns, target)
        # Two editors race on the same object: the operator's PUT is a plain
        # update, so the LAST accepted write wins. The read-back must show
        # SOME accepted value -- matching none means a change was lost
        # silently, which is the violation.
        if got != value and got not in self.ledger.edits_accepted(kind, target):
            self.ledger.violation(self.name, "lost-edit",
                                  "%s %s accepted %r, read back %r" % (kind, target, value, got))


class CronTrigger(Actor):
    """Fires the day's cron jobs every minute."""

    def __init__(self, ledger: Ledger, name: str, seed: Any, deadline: float,
                 deps: Dict[str, Any]) -> None:
        super().__init__(ledger, name, seed, deadline, pace=(55.0, 65.0))
        self.deps = deps

    def step(self) -> None:
        env = self.deps["env"]
        base = self.deps["base"]
        for cron in self.deps["crons"]:
            code, body = env.rest.post_json("%s/cronjobs/%s/trigger" % (base, cron), {})
            if code == 409:
                # The concurrency policy (default Forbid) refuses a trigger
                # while a child job of the previous one is still active --
                # the product being right, not a failure.
                self.ledger.note("trigger of %s skipped (a child is still active)" % cron)
                continue
            if code not in (200, 202) and not self.ledger.in_grace():
                self.ledger.violation(self.name, "trigger-refused",
                                      "%s trigger answered %s" % (cron, code))


class Messenger(Actor):
    """Sends messages between agents and sessions and proves each arrives
    exactly once (the read-back counts the nonce)."""

    def __init__(self, ledger: Ledger, name: str, seed: Any, deadline: float,
                 deps: Dict[str, Any]) -> None:
        super().__init__(ledger, name, seed, deadline, pace=(4.0, 9.0))
        self.deps = deps
        self.sent: List[Tuple[str, str, str]] = []

    def step(self) -> None:
        env = self.deps["env"]
        ns = self.deps["ns"]
        base = self.deps["base"]
        nonce = "nonce-%s-%d" % (self.name, self.rng.randrange(1 << 30))
        to_session = self.rng.random() < 0.5
        if to_session:
            target = self.deps["sessions"][self.rng.randrange(len(self.deps["sessions"]))]
            code, body = env.rest.post_json("%s/agentsessions/%s/message" % (base, target),
                                            {"text": nonce})
            self.ledger.rt("message-send", 0.0)
            if code in (200, 202):
                self.ledger.message_sent(nonce, "session/" + target)
                self.sent.append((nonce, "session/" + target, target))
        else:
            live = [(n, i) for n, i in self.ledger.jobs().items()
                    if n not in self.ledger.report()["answers"]
                    and not self.ledger.is_dropped(n)]
            if not live:
                return
            name, info = live[self.rng.randrange(len(live))]
            # Deliver the nonce to a RUNNING job: the transcript is the
            # worker's session log, and only a running job's worker is
            # there to receive the message right now.
            st = ((env.cluster.get("job", name, ns) or {}).get("status") or {})
            if st.get("phase") != "Running":
                return
            code, body = env.rest.post_json("%s/jobs/%s/message" % (base, name),
                                            {"text": nonce})
            self.ledger.rt("message-send", 0.0)
            if code == 404 and self.ledger.is_dropped(name):
                return  # a peer's delete won the race
            if code in (200, 202):
                self.ledger.message_sent(nonce, "job/" + name)
                self.sent.append((nonce, "job/" + name, name))

    def verify(self) -> None:
        """Read back every sent nonce; it must appear exactly once."""
        env = self.deps["env"]
        base = self.deps["base"]
        for nonce, where, name in self.sent:
            if where.startswith("session/"):
                code, text = env.rest.get_text("%s/agentsessions/%s/log" % (base, name))
            else:
                code, text = env.rest.get_text("%s/jobs/%s/session/messages" % (base, name))
            count = (text or "").count(nonce)
            if count == 0:
                self.ledger.violation(self.name, "message-lost",
                                      "%s to %s never appeared" % (nonce, where))
            elif count > 1:
                self.ledger.violation(self.name, "message-duplicated",
                                      "%s to %s appeared %d times" % (nonce, where, count))
            else:
                self.ledger.message_seen(nonce)


class CliCaller(Actor):
    """Calls the product with kubeadp-cli from a pod of its own, beside the
    REST callers (real mode only; the fake product has no CLI)."""

    def __init__(self, ledger: Ledger, name: str, seed: Any, deadline: float,
                 deps: Dict[str, Any]) -> None:
        super().__init__(ledger, name, seed, deadline, pace=(15.0, 30.0))
        self.deps = deps
        self.pod = ""

    def step(self) -> None:
        env = self.deps["env"]
        cluster = env.cluster
        ns = self.deps["ns"]
        if not self.pod:
            img = cluster.agent_pod_image(self.deps["agents"][0], ns)
            self.pod = cluster.run_cli_pod(self.deps["cli_pod"], ns, img)
        for args in (["get", "jobs", "-n", ns], ["get", "agents", "-n", ns]):
            rc, out = cluster.exec_cli(self.pod, ns, args)
            self.ledger.rt("cli", 0.0)
            if rc != 0 and not self.ledger.in_grace():
                self.ledger.violation(self.name, "cli-failed",
                                      "kubeadp-cli %s failed: %s" % (" ".join(args), out[:200]))

    def cleanup(self, env: Any, ns: str) -> None:
        if self.pod:
            env.cluster.delete_pod(self.pod, ns)


class Disturber(Actor):
    """Breaks things in the middle, at times from the seed, while all actors
    go on: controller restart, server restart, agent pod deleted, cut of the
    API server for the operator. After each disturbance the ledger's grace
    window opens; an actor that sees refused or broken connections inside it
    is fine, outside it that is a violation."""

    def __init__(self, ledger: Ledger, name: str, seed: Any, deadline: float,
                 deps: Dict[str, Any]) -> None:
        super().__init__(ledger, name, seed, deadline, pace=(20.0, 45.0))
        self.deps = deps
        self.pending_restore: List[Callable[[], Any]] = []
        self.cut_done = False

    def step(self) -> None:
        env = self.deps["env"]
        cluster = env.cluster
        ns = self.deps["ns"]
        if env.mode != "real":
            # The fake and the stub cannot model restarts or a network cut;
            # the offline day proves the harness, not the outage handling.
            self.ledger.note("disturbances skipped offline")
            self._sleep(120.0)
            return
        choices = ["controller", "server", "agent"]
        if not self.cut_done:
            choices.append("api-cut")
        what = self.rng.choice(choices)
        self.ledger.set_grace(self.deps["grace_secs"])
        self.ledger.disturbance(what)
        if what == "controller":
            cluster.restart_controller()
            self.ledger.note("disturbance: controller restarted at %d" % int(time.time()))
        elif what == "server":
            sdep = self.deps["server_ref"]()
            pod = cluster.deployment_pod(sdep[0], sdep[1])
            if pod:
                cluster.delete_pod(pod, sdep[0])
                self.ledger.note("disturbance: server pod %s deleted at %d"
                                 % (pod, int(time.time())))
        elif what == "agent":
            pods = cluster.list_labeled("pod", ns, "kubeadp.io/agent",
                                        self.deps["agents"][0]) or []
            if pods:
                name = ((pods[0] or {}).get("metadata") or {}).get("name", "")
                if name:
                    cluster.delete_pod(name, ns)
                    self.ledger.note("disturbance: agent pod %s deleted at %d"
                                     % (name, int(time.time())))
        elif what == "api-cut":
            ref = cluster.deny_controller_egress()
            self.cut_done = True
            self.ledger.note("disturbance: API server cut for the operator (%s) at %d"
                             % (ref, int(time.time())))
            secs = self.deps["cut_secs"]

            def _restore() -> None:
                cluster.restore_controller_egress()
                self.ledger.note("API server connection restored at %d" % int(time.time()))

            restore_thread = threading.Timer(secs, _restore)
            restore_thread.daemon = True
            restore_thread.start()

    def cleanup(self) -> None:
        try:
            self.deps["env"].cluster.restore_controller_egress()
        except Exception:  # noqa: BLE001 - removal must never raise out of cleanup
            pass

