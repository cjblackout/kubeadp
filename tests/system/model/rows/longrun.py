# Copyright Contributors to the kubeadp project
"""The `long run` scenarios: eleven lines, one day, judged from the samples.

Each scenario only reads the ``samples.jsonl`` that the longrun program wrote
while a day ran in THIS build, and judges its signals with the single
:func:`longrun.evaluate`.  Without a file of at least 23 hours that belongs to
this build it claims nothing: a line that has not been watched for a day is
open, and against the standing-still self-proof product (which writes no such
file) it fails.  That is the whole offline proof the area can make here.
"""

import json
import os

import contract as c
import longrun as lr

# line -> the readings that make it true.  Every part of a line has its own
# (signal, rule, tolerance, limit) assertion, so a line passes only when all
# of its parts hold.  Tolerances and limits are starting values to calibrate
# against the first real day (RULE 8: written values win).
_TABLE = {
    "an agent works a day without a restart and its memory returns to the first level after every quiet time": [
        ("agent_restarts", "zero", 0, None),
        ("agent_memory_mb", "drift", 128, None),
    ],
    "a thousand jobs one after another on one agent leave no process, folder, database row or open file behind": [
        ("process_count", "no-leak", 4, None),
        ("folder_count", "no-leak", 4, None),
        ("db_rows", "no-leak", 4, None),
        ("open_files", "no-leak", 16, None),
    ],
    "a job that runs all day keeps its conversation, log and files": [
        ("job_intact", "intact", 0, None),
    ],
    "a session with a message every quarter of an hour answers as fast at the end of the day as at its start": [
        ("session_latency_ms", "drift", 50, None),
    ],
    "a conversation that was compacted 20 times still knows its first task": [
        ("first_task_recall", "recall", 0, None),
    ],
    "tokens, certificates and sign-ins are renewed again and again without a failed request": [
        ("renewal_failed_requests", "zero", 0, None),
    ],
    "a schedule of every five minutes misses no run in a day and starts none twice": [
        ("schedule_runs", "cadence", 0, None),
    ],
    "a viewer that stays connected all day gets every line once": [
        ("viewer_lines", "no-dupes", 0, None),
    ],
    "a repository that changes every five minutes stays in sync and its store stays small": [
        ("repo_store_bytes", "within", 0, 64 * 1024 * 1024),
    ],
    "logs, history and database stay within their limits and the oldest entries go first": [
        ("log_size_bytes", "within", 0, 1 * 1024 ** 3),
        ("oldest_surviving_age", "oldest-first", 0, None),
    ],
    "pods that are replaced every hour lose no run": [
        ("runs_completed", "each-ends", 0, 1000),
    ],
}

# the schedule's slot width, in minutes, for the cadence rule
_EVERY = {"schedule_runs": 5}

# a signal is judged on its good rows; a majority of errors means the reading
# itself is broken and the line fails rather than guessing over a gap.
_MAX_ERROR_FRAC = 0.5


def _samples(world, engine):
    """The finished day of this build for this engine, or None."""
    env = world.ctx.env
    path = lr.samples_path(env.namespace)
    if not os.path.exists(path):
        return None
    rows = [json.loads(l) for l in open(path) if l.strip()]
    head = next((r for r in rows if "start" in r), None)
    if not head or head.get("build") != lr.build_id():
        return None
    span_h = (rows[-1].get("t", 0) - head.get("t", 0)) / 60.0
    if span_h < 23:
        return None
    return [r for r in rows if r.get("engine") == engine]


def _make(line):
    pairs = _TABLE[line]

    def _case(world, engine=None, **_):
        ctx = world.ctx
        eng = engine or world.settings.get("engine") or "opencode"
        # Counted act: the day's driver for this engine. A product that does
        # nothing stands it up but never runs a day, so the samples never come.
        ctx.env.create_job("longrun-%s" % eng, eng, "j2_stall", "run the day")
        rows = _samples(world, eng)
        if rows is None:
            if getattr(ctx.env, "mode", None) == "real":
                raise c.NotClaimed(
                    "no finished day of this build in %s for %s (run the "
                    "longrun program for a full day first)"
                    % (ctx.env.namespace, eng))
            ctx.assert_true("longrun.day", False,
                            "no finished day of this build in %s for %s "
                            "(the product runs no day)"
                            % (ctx.env.namespace, eng))
            return
        for signal, rule, tol, limit in pairs:
            mine = [r for r in rows if r.get("signal") == signal]
            vals = [(int(r["t"]), r["value"])
                    for r in mine if r["value"] is not None]
            errs = [r for r in mine if r["value"] is None]
            if mine and len(errs) > _MAX_ERROR_FRAC * len(mine):
                ctx.assert_true(
                    "longrun.%s" % signal, False,
                    "too many read errors (%d of %d) to judge %s: %s"
                    % (len(errs), len(mine), signal,
                       (errs[0].get("raw") or "")[:80]))
                continue
            ok, detail = lr.evaluate(rule, vals, tolerance=tol, limit=limit,
                                     every=_EVERY.get(signal, 5))
            ctx.assert_true("longrun.%s" % signal, ok, "%s: %s" % (rule, detail))
        ctx.prove("scenario", line, "ok", "ok")

    _case.__name__ = "longrun_case"
    return _case


for _line in _TABLE:
    c.scenario("long run: " + _line)(_make(_line))
