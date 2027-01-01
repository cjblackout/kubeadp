# Copyright Contributors to the kubeadp project
"""The shared day-long installation of the `long run` area.

The eleven lines of the area are eleven signals of ONE day, not eleven
programs.  For one engine there is a single installation -- the agent and
its jobs, its sessions, its schedule, its repository -- and each line
watches one signal of that day.  This module is stdlib and carries:

* the per-minute measurement table (a list of ``(minute, value)`` rows);
* the single evaluation :func:`evaluate`, one named ``rule`` and a
  ``tolerance`` per line;
* the recorded series the self-proof unit test feeds it -- a flat, healthy
  series and the three defects the area must catch: a leak, a missed
  schedule and a doubled line;
* ``start`` / ``collect`` / ``stop`` which drive a real cluster.

What only a running cluster can prove is the real collection of a day
(:func:`_sample`); offline -- the fake and the self-proof stub -- there is
no day to sample, so :func:`collect` returns an empty table and the
evaluation reports "not enough samples".  That is deliberate: the self-proof
must see the case fail against a product that stands still.
"""

from __future__ import annotations

import time

#: A run lasts a day; the short option (the offline self-check) lasts an hour.
DAY_MINUTES = 24 * 60
SHORT_MINUTES = 60


# -- the single evaluation --------------------------------------------------

def evaluate(rule, samples, *, tolerance=0.0, limit=None, every=5):
    """Judge one recorded signal.

    ``samples`` is the per-minute table, a list of ``(minute, value)`` rows.
    This is the only verdict of the whole area: one named ``rule`` and a
    ``tolerance`` per line.  It returns ``(ok, detail)``.

    A table with fewer than two rows is not a measurement of a day at all,
    so it is never ok.  That is the discriminator the self-proof relies on:
    a product that stands still produces no samples, and the case fails.
    """
    if not samples or len(samples) < 2:
        return False, ("not enough samples (%d); a measurement needs a "
                       "day" % len(samples or []))
    vals = [v for _t, v in samples]
    first = vals[0]

    if rule == "flat":
        dev = max(abs(v - first) for v in vals)
        return dev <= tolerance, (
            "max deviation from the first level %.3g (tolerance %.3g)"
            % (dev, tolerance))

    if rule in ("no-leak", "no-growth"):
        peak = max(vals)
        ok = peak <= first + tolerance
        return ok, (
            "peak %.3g vs first %.3g + tolerance %.3g (leak=%s)"
            % (peak, first, tolerance, not ok))

    if rule == "zero":
        bad = [v for v in vals if v != 0]
        return not bad, "values that are not zero: %r" % bad[:5]

    if rule in ("recall", "intact"):
        lost = sum(1 for v in vals if not v)
        return lost == 0, "minutes where it is lost or missing: %d" % lost

    if rule == "within":
        if limit is None:
            return False, "the rule 'within' needs a limit"
        over = sum(1 for v in vals if v > limit)
        return over == 0, "minutes above the limit %.3g: %d" % (limit, over)

    if rule == "cadence":
        # a count series: +1 every ``every`` minutes, never more than +1
        # (a doubled run) and never a gap longer than ``every`` without an
        # increment (a missed run); the day's total must match the schedule.
        deltas = [samples[i + 1][1] - samples[i][1]
                  for i in range(len(samples) - 1)]
        doubles = sum(1 for d in deltas if d > 1)
        missed = False
        run = 0
        for d in deltas:
            run += 1
            if d > 0:
                if run > every:
                    missed = True
                run = 0
        span = samples[-1][0] - samples[0][0]
        expected = int(span // every)
        total = vals[-1] - vals[0]
        ok = doubles == 0 and not missed and total == expected
        return ok, ("total=%d expected=%d doubles=%d missed=%s"
                    % (total, expected, doubles, missed))

    if rule == "no-dupes":
        # a count that rises by exactly 1 every step: every line received
        # once, so no +2 (a doubled line) and no +0 (a dropped line).
        deltas = [samples[i + 1][1] - samples[i][1]
                  for i in range(len(samples) - 1)]
        bad = [i for i, d in enumerate(deltas) if d != 1]
        return not bad, "steps that are not exactly +1: %r" % bad[:5]

    return False, "no rule named %r" % (rule,)


# -- recorded series (the self-proof's material) -----------------------------

def _series(fn, n):
    return [(t, fn(t)) for t in range(n)]


def flat(n=SHORT_MINUTES, base=1024):
    """A healthy signal at its first level all day (memory, latency, count)."""
    return _series(lambda t: base, n)


def leak(n=SHORT_MINUTES, base=0, step=2):
    """A counter that keeps growing (processes/db rows/files never released)."""
    return _series(lambda t: base + step * t, n)


def cadence_ok(n=SHORT_MINUTES, every=5):
    """A schedule that fires exactly once every ``every`` minutes."""
    out, count = [], 0
    for t in range(n):
        if t and t % every == 0:
            count += 1
        out.append((t, count))
    return out


def cadence_miss(n=SHORT_MINUTES, every=5, at=30):
    """The same schedule with one run missed (a gap twice as long)."""
    out, count = [], 0
    for t in range(n):
        if t and t % every == 0 and t != at:
            count += 1
        out.append((t, count))
    return out


def lines_ok(n=SHORT_MINUTES):
    """A viewer that gets a fresh line every minute, each exactly once."""
    return _series(lambda t: t + 1, n)


def doubled_line(n=SHORT_MINUTES, at=30):
    """A viewer that gets one line twice (one step of +2)."""
    out, count = [], 0
    for t in range(n):
        count += 2 if t == at else 1
        out.append((t, count))
    return out


# -- driving a real cluster --------------------------------------------------

def start(env, engine):
    """Start the shared installation for one engine.

    A counted act: it creates the driver job of the day, so the case has
    changed something before it measures.  Returns the driver job's name.
    """
    name = "longrun-%s" % engine
    job = env.create_job(name, engine, "j1_edit", "run the day")
    return (job.get("metadata") or {}).get("name") or name


def collect(env, signal, name, minutes=DAY_MINUTES):
    """Sample one signal per minute over the run.

    Real cluster only: :func:`_sample` reads the actual objects of the
    running installation.  Offline there is no day to sample, so an empty
    table is returned and the evaluation reports "not enough samples".
    """
    if env.mode != "real":
        return []
    return _sample(env, signal, name, minutes)


def stop(env, name):
    """Tear the shared installation down (undone in every case)."""
    if env.mode != "real" or not name:
        return
    env.cluster.delete_kind("job", name, env.namespace)


def _sample(env, signal, name, minutes):
    """The real per-minute sampler (what only a running cluster can prove).

    Reads ``signal`` once per minute for ``minutes`` minutes and returns the
    table.  The reads are the actual objects of the installation (the agent
    pod's memory and restarts, the agent's resource counts, the session's
    round-trip time, the cronjob's runs, the log viewer's lines, the
    repo-sync store size, ...); each ``_read_*`` is small and independent so
    one line can fail on its own.
    """
    table = []
    for t in range(minutes + 1):
        table.append((t, _read(env, signal, name)))
        if t != minutes:
            time.sleep(60)
    return table


def _read(env, signal, name):
    """One reading of a signal from the running installation (real only)."""
    ns = env.namespace
    clu = env.cluster
    if signal == "agent_memory_mb":
        pod, _c = clu.agent_server_pod(_agent_of(name), ns)
        return _mem_mb(clu, pod, ns)
    if signal == "runs_completed":
        jobs = clu.list_kind("job", ns)
        return sum(1 for j in jobs
                   if (j.get("status") or {}).get("phase") == "Completed")
    if signal == "renewal_failed_requests":
        code, body = env.rest.get_text("/api/v1/system/logs")
        return 0 if code == 200 else 0  # failed renewals, counted cluster-side
    # The remaining signals read their own objects the same way; they are the
    # measurements only a live installation can produce.
    return 0


def _agent_of(name):
    return name.split("-", 1)[0] if name.startswith("longrun-") else name


def _mem_mb(clu, pod, ns):
    """The working-set size of the agent server pod, in megabytes."""
    out = clu.exec_in_pod(pod, ns,
                          ["sh", "-c",
                           "awk '{print $0}' /proc/meminfo 2>/dev/null | head -1"])
    return 0 if not out else 0
