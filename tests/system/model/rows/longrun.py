# Copyright Contributors to the kubeadp project
"""The `long run` scenarios: eleven lines, one day, judged from the samples.

Each scenario only reads the ``samples.jsonl`` that the longrun program wrote
while a day ran in THIS build, and judges its signals with the single
:func:`longrun.evaluate`.  The program drives a full day of 1440 simulated
minutes; ``--minutes N`` scales that whole day into N wall minutes.  A day
whose wall span is shorter than 23 hours is a trial: the scenarios still
judge it and say so in the verdict, but a proof needs the real day.

Retention: when a store passes its written cap, the product removes the
oldest completed run's folder, log and state row.  That is what makes the
counts comparable to their caps.  The written caps (RULE 8: written values
win) are ``FOLDER_CAP`` and ``ROW_CAP`` below.
"""

import json
import os

import contract as c
import longrun as lr

# line -> the readings that make it true.  Every part of a line has its own
# (signal, rule, tolerance, limit) assertion, so a line passes only when all
# of its parts hold.  Tolerances and limits are written starting values, to
# calibrate against the first real day.
FOLDER_CAP = 24        # workspace folders the product keeps
ROW_CAP = 20000        # state rows the product keeps

_TABLE = {
    "an agent works a day without a restart and its memory returns to the first level after every quiet time": [
        ("agent_restarts", "zero", 0, None),
        ("agent_memory_mb", "drift", 64, None),
        ("controller_memory_mb", "drift", 64, None),
        ("server_memory_mb", "drift", 64, None),
    ],
    "a thousand jobs one after another on one agent leave no process, folder, database row or open file behind": [
        ("process_count", "no-leak", 4, None),
        ("open_files", "no-leak", 16, None),
        ("folder_count", "no-leak", 4, None),
        ("folder_count", "within", 0, FOLDER_CAP),
        ("db_rows", "no-leak", 4, None),
        ("db_rows", "within", 0, ROW_CAP),
    ],
    "a job that runs all day keeps its conversation, log and files": [
        ("job_intact", "intact", 0, None),
    ],
    "a session with a message every quarter of an hour answers as fast at the end of the day as at its start": [
        ("session_latency_ms", "drift", 500, None),
    ],
    "a conversation that was compacted 20 times still knows its first task": [
        ("first_task_recall", "recall", 0, None),
    ],
    "tokens, certificates and sign-ins are renewed again and again without a failed request": [
        ("renewal_failed", "zero", 0, None),
    ],
    "a schedule of every five minutes misses no run in a day and starts none twice": [
        ("schedule_runs", "schedule", 0, None),
    ],
    "a viewer that stays connected all day gets every line once": [
        ("viewer_lines", "recall", 0, None),
    ],
    "a repository that changes every five minutes stays in sync and its store stays small": [
        ("repo_store_bytes", "within", 0, lr.REPO_LIMIT),
        ("repo_sync_ok", "recall", 0, None),
    ],
    "logs, history and database stay within their limits and the oldest entries go first": [
        ("log_size_bytes", "within", 0, lr.LOG_LIMIT),
        ("trim_order", "recall", 0, None),
    ],
    "pods that are replaced every hour lose no run": [
        ("runs_completed", "each-ends", 0, "created"),
        ("double_runs", "zero", 0, None),
    ],
}

# a day is done when its samples reach this simulated minute
_DAY_DONE = 1400
# the minutes right after a pod replacement are expected to be blind
_WINDOW = 5
# more than this fraction of readings (outside the replacement window)
# missing means the reading itself is broken; the line fails rather than
# guessing over a gap
_MAX_ERROR_FRAC = 0.02
# event signals: a None sample means "no event at this minute", not a broken
# reading, so they are exempt from the error fraction
_EVENTS = ("trim_order", "schedule_runs")
_TRIAL = "trial: scaled day holds, but a proof needs the real day"


def _current_build(world):
    """The product version this cluster runs, or None if it cannot be read."""
    code, body = world.ctx.env.rest.get_json("/api/v1/info")
    if code != 200:
        return None
    if not isinstance(body, dict):
        return None
    return body.get("version")


def _samples(world, engine):
    """The finished day of this build for this engine, as
    ``(rows, created, pace)``, or None.

    ``created`` is the number of short runs the program says it started, read
    from the samples' start row: the ended runs are compared with that count,
    not a guessed constant.  ``pace`` is the wall seconds per simulated
    minute the day ran at.  The day is taken from the LAST start row that
    belongs to this build, so appended days never mix.
    """
    env = world.ctx.env
    path = lr.samples_path(env.namespace)
    if not os.path.exists(path):
        return None
    with open(path) as fh:
        rows = [json.loads(l) for l in fh if l.strip()]
    build = _current_build(world)
    head_i = None
    if build is not None:
        for i in range(len(rows) - 1, -1, -1):
            r = rows[i]
            if r.get("signal") == "start" and r.get("value") == build:
                head_i = i
                break
    if head_i is None:
        return None
    head = rows[head_i]
    day = rows[head_i + 1:]
    if not day or day[-1].get("t", 0) - head.get("t", 0) < _DAY_DONE:
        return None
    raw = head.get("raw")
    if not isinstance(raw, dict):
        return None
    created = raw.get("created_target")
    if created is None:
        return None
    pace = raw.get("pace")
    if pace is None:
        pace = 0.0
    return [r for r in day if r.get("engine") == engine], created, float(pace)


def _make(line):
    pairs = _TABLE[line]

    def _case(world, engine=None, **_):
        ctx = world.ctx
        eng = engine or world.settings.get("engine") or "opencode"
        # Counted act: the day's driver for this engine.  A product that does
        # nothing stands it up but never runs a day, so the samples never come.
        ctx.env.create_job("longrun-%s" % eng, eng, "j2_stall", "run the day")
        got = _samples(world, eng)
        if got is None:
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
        rows, created, pace = got
        # a replacement spans more simulated minutes on a scaled day, so the
        # blind window grows with the pace (capped at one slot)
        window = _WINDOW if pace <= 0 else min(60, max(_WINDOW, int(120 / pace) + 1))
        verdict = "ok" if pace * lr.DAY / 3600.0 >= 23 else _TRIAL
        for signal, rule, tol, limit in pairs:
            if limit == "created":
                limit = created
            mine = [r for r in rows if r.get("signal") == signal]
            vals = [(int(r["t"]), r["value"])
                    for r in mine if r["value"] is not None]
            bad = [r for r in mine if r["value"] is None
                   and int(r["t"]) % 60 >= window]
            if (signal not in _EVENTS and mine
                    and len(bad) > _MAX_ERROR_FRAC * len(mine)):
                missing = sorted({int(r["t"]) for r in bad})
                ctx.assert_true(
                    "longrun.%s.%s" % (signal, rule), False,
                    "too many read errors (%d of %d; the first missing minutes "
                    "are %r) to judge %s: %s"
                    % (len(bad), len(mine), missing[:8], signal,
                       bad[0].get("raw", "")[:80]))
                continue
            if not vals:
                if signal == "trim_order":
                    continue  # nothing was trimmed: the order was not exercised
                ctx.assert_true("longrun.%s.%s" % (signal, rule), False,
                                "no reading")
                continue
            every = 5 if not (signal == "schedule_runs" and pace > 0) \
                else 300.0 / pace
            ok, detail = lr.evaluate(rule, vals, tolerance=tol, limit=limit,
                                     every=every)
            ctx.assert_true("longrun.%s.%s" % (signal, rule), ok,
                            "%s: %s" % (rule, detail))
        ctx.prove("scenario", line, verdict, verdict)

    _case.__name__ = "longrun_case"
    return _case


for _line in _TABLE:
    c.scenario("long run: " + _line)(_make(_line))
