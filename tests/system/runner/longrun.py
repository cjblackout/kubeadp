# Copyright Contributors to the kubeadp project
"""The long run: one day-long installation, sampled every minute, judged by line.

The eleven lines of the area are eleven readings of ONE day, not eleven
programs.  This is a program of its own:

    python3 tests/system/runner/longrun.py start --hours 24 --namespace NS
    python3 tests/system/runner/longrun.py status --namespace NS
    python3 tests/system/runner/longrun.py stop --namespace NS

or, imported (the long-run suite drives it this way):

    import longrun
    longrun.start(ns, hours=24); longrun.status(ns); longrun.stop(ns)

``start`` installs, per engine, one agent that carries the day's workloads -- a
five-minute schedule, a session messaged every fifteen minutes and compacted
twenty times over, a job that runs all day, a stream of short jobs created one
at a time, and an hourly pod replacement in turn -- and runs a sampler DETACHED
for the whole window.  Every minute it appends one row per signal to
``samples.jsonl``: the time, the engine, the signal, the value, and the raw
text the value was read from.  A reading that fails is written as an error
(value null), never as a number (RULE 13): a measurement is read from the
product, and what cannot be read is an error, not a constant.

The signals are read from the REAL product, the way the product exposes them:
kubeadp Jobs (``jobs.kubeadp.io``, not the batch Job), the agent's sqlite store
under ``/data/sessions``, the agent pod's own cgroup and /proc, and the server
REST routes of ``RouteAuthzTable`` (agentsessions, not sessions).  A container
is named for every exec (the agent pod's ``kubeadp-agent``).  The session
latency is measured until an ANSWER is present, not until the request is
accepted.  The number a line compares against (the created total of the short
jobs) is the count this program made, not a constant.

``status`` prints the table while it runs, so an error is seen in the first
hour.  ``stop`` releases the all-day job and kills the sampler.

The scenario of a line only READS the file of a finished day and judges it with
:func:`evaluate`; without a file of at least 23 hours that belongs to this
build it claims nothing.  What only a running cluster can prove is the real
installation and the real series -- this program is what produces it.
"""

from __future__ import annotations

import argparse
import hashlib
import json
import os
import re
import subprocess
import sys
import time
import urllib.error
import urllib.request
from datetime import datetime, timezone
from pathlib import Path

_HERE = Path(__file__).resolve()
RUNNER_DIR = _HERE.parent
DAY_MINUTES = 24 * 60
ENGINES = ("opencode", "claude-code", "antigravity")
_SAMPLE_DIR_ENV = "KUBEADP_LONGRUN_DIR"
_MIN = 60
_CONTAINER = "kubeadp-agent"  # the agent pod's container (every exec names it)
_AGENT = "longrun"            # the per-engine agent name prefix
_TEAM = "longrun"
_PROJECT = "longrun"
_MODEL = "mock-model-a"       # the mock model the delivered agent answers with

# Every REST route this program calls, as the server exposes it under
# /api/v1/namespaces/{namespace}/... . The unit test checks each against the
# RouteAuthzTable in internal/server/authz.go, so a route that is not granted
# (or that the server does not mount) is caught before the day starts.
ROUTES = (
    "agentsessions",                          # POST: create the session
    "agentsessions/{name}",                   # GET: the session + its conversation
    "agentsessions/{name}/message",           # POST: a turn of the session
    "jobs/{name}/compact",                    # POST: compact the job's conversation
    "jobs/{name}/job-log",                    # GET: the all-day job's transcript
)


def build_id():
    """The identity of the code that produced a series: the longrun program
    and the scenario that judges it.  A file that belongs to another build
    does not count as this day."""
    h = hashlib.sha256()
    for p in (_HERE, _HERE.parent.parent / "model" / "rows" / "longrun.py"):
        if p.is_file():
            h.update(p.read_bytes())
    return "lr-" + h.hexdigest()[:16]


def samples_dir(ns):
    return Path(os.environ.get(_SAMPLE_DIR_ENV, "/tmp/kubeadp-longrun")) / ns


def samples_path(ns):
    return samples_dir(ns) / "samples.jsonl"


# -- the single evaluation (kept; the rules corrected) -----------------------

def _median(xs):
    xs = sorted(xs)
    return xs[len(xs) // 2] if xs else 0


def evaluate(rule, samples, *, tolerance=0.0, limit=None, every=5):
    """Judge one recorded signal.

    ``samples`` is the per-minute table, a list of ``(minute, value)`` rows
    with numeric values.  This is the only verdict of the whole area: one
    named ``rule`` and a ``tolerance`` (and a ``limit`` where a bound is
    part of the line).  It returns ``(ok, detail)``.

    A table with fewer than two rows is not a measurement of a day, so it is
    never ok.  That is the discriminator the self-proof relies on: a product
    that stands still produces no samples, and the case fails.
    """
    if not samples or len(samples) < 2:
        return False, ("not enough samples (%d); a measurement needs a day"
                       % len(samples or []))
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
        return ok, ("peak %.3g vs first %.3g + tolerance %.3g (leak=%s)"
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
        # one object per scheduled time: +1 every ``every`` minutes, never
        # more than +1 (a doubled run) and never a gap longer than ``every``
        # without an increment (a missed run); the total matches the schedule.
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
        # every line received once: the count rises by exactly 1 each step,
        # so no +2 (a doubled line) and no +0 (a dropped line).
        deltas = [samples[i + 1][1] - samples[i][1]
                  for i in range(len(samples) - 1)]
        bad = [i for i, d in enumerate(deltas) if d != 1]
        return not bad, "steps that are not exactly +1: %r" % bad[:5]

    if rule == "drift":
        # memory "returns to the first level after every quiet time" and the
        # session "answers as fast at the end as at the start": the median of
        # the last two hours against the first two.
        per = 120
        early = _median(vals[:per])
        late = _median(vals[-per:] if len(vals) > per else vals)
        d = abs(late - early)
        return d <= tolerance, (
            "median(last 2h) %.3g vs median(first 2h) %.3g (drift %.3g, "
            "tolerance %.3g)" % (late, early, d, tolerance))

    if rule == "oldest-first":
        # the store trims FIFO: the identity of the OLDEST surviving entry
        # only moves forward as older entries are dropped, AND it actually
        # trims over the span (that identity changes). A store that never
        # removes keeps the same oldest entry, so the "trimmed" half keeps it
        # from passing.
        nonfifo = [i for i in range(1, len(vals)) if vals[i] < vals[i - 1]]
        trimmed = vals[-1] != vals[0]
        ok = not nonfifo and trimmed
        return ok, ("FIFO steps where the oldest got older %r; trimmed=%s "
                    "(oldest first=%r last=%r)"
                    % (nonfifo[:5], trimmed, vals[0], vals[-1]))

    if rule == "each-ends":
        # a count of finished runs: it only rises (a run never un-finishes)
        # and ends exactly at the number created, so no run is lost.  The
        # ``limit`` is the created total the PROGRAM recorded, not a constant.
        if limit is None:
            return False, "the rule 'each-ends' needs a limit (the created total)"
        nonmono = [i for i in range(1, len(vals)) if vals[i] < vals[i - 1]]
        ok = not nonmono and vals[-1] == limit
        return ok, ("final=%d created=%d non-monotonic=%r"
                    % (vals[-1], limit, nonmono[:5]))

    return False, "no rule named %r" % (rule,)


# -- recorded series (the self-proof's material) -----------------------------

def _series(fn, n):
    return [(t, fn(t)) for t in range(n)]


def flat(n=60, base=1024):
    """A healthy signal at its first level all day (memory, latency, count)."""
    return _series(lambda t: base, n)


def leak(n=60, base=0, step=2):
    """A counter that keeps growing (processes/db rows/files never released)."""
    return _series(lambda t: base + step * t, n)


def cadence_ok(n=120, every=5):
    """A schedule that fires exactly once every ``every`` minutes."""
    out, count = [], 0
    for t in range(n):
        if t and t % every == 0:
            count += 1
        out.append((t, count))
    return out


def cadence_miss(n=120, every=5, at=30):
    """The same schedule with one run missed (a gap twice as long)."""
    out, count = [], 0
    for t in range(n):
        if t and t % every == 0 and t != at:
            count += 1
        out.append((t, count))
    return out


def lines_ok(n=60):
    """A viewer that gets a fresh line every minute, each exactly once."""
    return _series(lambda t: t + 1, n)


def doubled_line(n=60, at=30):
    """A viewer that gets one line twice (one step of +2)."""
    out, count = [], 0
    for t in range(n):
        count += 2 if t == at else 1
        out.append((t, count))
    return out


def drift_ok(n=DAY_MINUTES, base=1024):
    """Flat all day: the last two hours sit at the first two hours' level."""
    return flat(n, base)


def drift_bad(n=DAY_MINUTES, base=1024, late=256):
    """Flat, then the last two hours sit higher (a drift in the tail)."""
    return [(t, base if t < n - 120 else late) for t in range(n)]


def oldest_first_ok(n=DAY_MINUTES, base=0, step=1):
    """The oldest surviving entry's identity only moves forward (FIFO)."""
    return _series(lambda t: base + step * t, n)


def oldest_first_bad(n=DAY_MINUTES):
    """Once the oldest survivor gets older -- not oldest-first."""
    return [(t, t - 50 if t == 100 else t) for t in range(n)]


def each_ends_ok(n=DAY_MINUTES, total=1000):
    """Runs finish steadily and the count ends exactly at the created total."""
    return [(t, int(round((t / (n - 1)) * total))) for t in range(n)]


def each_ends_lost(n=DAY_MINUTES, total=1000):
    """Only total-1 runs finish: one run is lost across the pod replacements."""
    return [(t, int(round((t / (n - 1)) * (total - 1)))) for t in range(n)]


# -- reading signals from the product (RULE 13) ------------------------------
#
# Every read returns (value, raw).  A value of None is an error: the raw text
# says what failed and the sampler records it as an error row, never as a
# number.  The raw text is what the value was read from, kept next to it in
# samples.jsonl so a wrong number is traceable to its source.
#
# The reads use the real product surfaces: kubeadp Jobs (kind "job"), the
# agent's sqlite store under /data/sessions, the agent pod's cgroup and /proc
# (every exec names the container), and the server REST routes of the
# RouteAuthzTable.

def _exec(ctx, cmd, timeout=60):
    """Run a command in the agent pod (container named) -> (ok, text)."""
    try:
        out = ctx["cluster"].exec_in_pod(ctx["pod"], ctx["ns"], cmd,
                                         container=ctx["container"],
                                         timeout=timeout)
    except Exception as e:
        return False, "%s: %s" % (cmd[0] if cmd else "exec", e)
    return True, (out or "").strip()


def _klog(ctx, *extra, timeout=60):
    """kubectl logs of the agent pod (container named) -> (ok, text)."""
    try:
        proc = ctx["cluster"]._run(
            "kubectl", "-n", ctx["ns"], "logs", "-c", ctx["container"],
            ctx["pod"], *extra, timeout=timeout, allow_fail=True)
    except Exception as e:
        return False, "logs: %s" % e
    return proc.returncode == 0, (proc.stderr or proc.stdout or "").strip()


def _restcall(ctx, method, path, body=None):
    """One REST call -> (code, body); code is 0 when it did not happen."""
    r = ctx["rest"]
    try:
        if method == "GET":
            return r.get_json(path)
        if method == "POST":
            return r.post_json(path, body or {})
        if method == "PUT":
            return r.put_json(path, body or {})
        if method == "DELETE":
            return r.delete(path)
    except urllib.error.HTTPError as e:
        return e.code, ""
    except Exception as e:
        return 0, str(e)
    return 0, "no method %s" % method


def _session(ctx):
    return "/api/v1/namespaces/%s/agentsessions/%s" % (ctx["ns"], ctx["session"])


def _message_path(ctx):
    return _session(ctx) + "/message"  # the singular input subresource


def _find_msgs(obj, depth=0):
    """Recursively find the session's conversation: the first list of
    message-like dicts.  The server's exact shape is not fixed here, so the
    search is defensive: a list of dicts carrying a text/content field."""
    if depth > 6:
        return None
    if isinstance(obj, list):
        if obj and all(isinstance(m, dict) for m in obj) and any(
                any(k in m for k in ("text", "content", "prompt", "body"))
                for m in obj):
            return obj
        return None
    if isinstance(obj, dict):
        for key in ("messages", "conversation", "turns", "history", "items"):
            if isinstance(obj.get(key), list):
                found = _find_msgs(obj[key], depth + 1)
                if found is not None:
                    return found
        for v in obj.values():
            if isinstance(v, (dict, list)):
                found = _find_msgs(v, depth + 1)
                if found is not None:
                    return found
    return None


def _conversation_id(body):
    if isinstance(body, dict):
        for key in ("conversationId", "conversation", "id"):
            v = body.get(key)
            if v:
                return str(v)
        spec = body.get("spec") or {}
        for key in ("conversationId", "conversation"):
            if isinstance(spec, dict) and spec.get(key):
                return str(spec[key])
    return None


def _msg_count(body):
    msgs = _find_msgs(body)
    return len(msgs) if msgs is not None else 0


def _epoch(ts):
    if isinstance(ts, (int, float)):
        return int(ts)
    if isinstance(ts, str):
        s = ts.replace("Z", "+00:00")
        try:
            return int(datetime.fromisoformat(s).timestamp())
        except ValueError:
            pass
    return None


def read_memory(ctx):
    ok, out = _exec(ctx, ["sh", "-c",
                          "cat /sys/fs/cgroup/memory.current 2>/dev/null || "
                          "cat /sys/fs/cgroup/memory/memory.usage_in_bytes"])
    if not ok or not out:
        return None, "memory unreadable (cgroup): %s" % out
    try:
        return int(out) // (1024 * 1024), "memory.current=%s" % out
    except ValueError:
        return None, "memory unparseable: %r" % out


def read_restarts(ctx):
    try:
        pod = ctx["cluster"].get("pod", ctx["pod"], ctx["ns"]) or {}
    except Exception as e:
        return None, "restarts: %s" % e
    cs = (pod.get("status") or {}).get("containerStatuses") or []
    n = sum(int(c.get("restartCount", 0)) for c in cs)
    return n, "pod %s restartCount=%d" % (ctx["pod"], n)


def read_processes(ctx):
    ok, out = _exec(ctx, ["sh", "-c", "ls /proc | grep -c '^[0-9]'"])
    if not ok:
        return None, "processes: %s" % out
    try:
        return int(out), out
    except ValueError:
        return None, "processes unparseable: %r" % out


def read_folders(ctx):
    ok, out = _exec(ctx, ["sh", "-c", "ls -1d /workspace/*/ 2>/dev/null | wc -l"])
    if not ok:
        return None, "folders: %s" % out
    try:
        return int(out), out
    except ValueError:
        return None, "folders unparseable: %r" % out


def read_db_rows(ctx):
    # kubeadp keeps no external database; the agent keeps its own state in a
    # sqlite store under /data/sessions.  A "row left behind" is a row that
    # stays in that store, so count the rows of that store, per table.
    ok, out = _exec(ctx, ["sh", "-c",
                          "s=0; for db in /data/sessions/*.db; do "
                          "[ -f \"$db\" ] || continue; "
                          "for t in $(sqlite3 \"$db\" \".tables\" 2>/dev/null); do "
                          "s=$(( s + $(sqlite3 \"$db\" "
                          "\"select count(*) from \\\"$t\\\"\" 2>/dev/null) )); "
                          "done; done; echo $s"])
    if not ok:
        return None, "db_rows (/data/sessions sqlite): %s" % out
    try:
        return int(out), "%d rows in /data/sessions" % int(out)
    except ValueError:
        return None, "db_rows unparseable: %r" % out


def read_open_files(ctx):
    ok, out = _exec(ctx, ["sh", "-c", "ls -d /proc/[0-9]*/fd/* 2>/dev/null | wc -l"])
    if not ok:
        return None, "open_files: %s" % out
    try:
        return int(out), out
    except ValueError:
        return None, "open_files unparseable: %r" % out


def read_repo_store(ctx):
    ok, out = _exec(ctx, ["sh", "-c", "du -sb /workspace/.roots 2>/dev/null | cut -f1"])
    if not ok or not out:
        return None, "repo_store: %s" % (out or "empty")
    try:
        return int(out), out
    except ValueError:
        return None, "repo_store unparseable: %r" % out


def read_log_size(ctx):
    ok, out = _exec(ctx, ["sh", "-c",
                          "du -sb /workspace/.logs 2>/dev/null | cut -f1"])
    if not ok or not out:
        return None, "log_size: %s" % (out or "empty")
    try:
        return int(out), out
    except ValueError:
        return None, "log_size unparseable: %r" % out


def read_oldest_age(ctx):
    # the creation time of the OLDEST turn still in the session: as the
    # conversation is compacted and old turns dropped, this identity only
    # moves forward (FIFO). A store that never drops keeps it constant, so
    # the "trimmed" half of the rule catches it.
    code, body = _restcall(ctx, "GET", _session(ctx))
    if code == 0 or code >= 400:
        return None, "oldest (session): HTTP %s" % code
    m = _find_msgs(body)
    if not m:
        return None, "oldest: no conversation in the session (%r)" % str(body)[:60]
    stamps = []
    for row in m:
        if isinstance(row, dict):
            for key in ("createdAt", "timestamp", "time", "sentAt", "at"):
                e = _epoch(row.get(key))
                if e is not None:
                    stamps.append(e)
                    break
    if not stamps:
        return None, "oldest: no timestamps in the conversation (%r)" % str(m[:1])[:60]
    oldest = min(stamps)
    return oldest, "oldest surviving turn at %d" % oldest


def read_session_latency(ctx):
    # measure until an ANSWER is present: send a turn, then poll the session
    # until its conversation has advanced past the turn -- not the time the
    # request is accepted.
    code, body = _restcall(ctx, "GET", _session(ctx))
    if code == 0 or code >= 400:
        return None, "latency: read before HTTP %s" % code
    before = _msg_count(body)
    t0 = time.monotonic()
    code, body = _restcall(ctx, "POST", _message_path(ctx), body={
        "text": "ping: scenario:j10_question"})
    if code == 0 or code >= 400:
        return None, "latency: the turn was refused, HTTP %s" % code
    deadline = t0 + 120
    while time.monotonic() < deadline:
        time.sleep(2)
        code, body = _restcall(ctx, "GET", _session(ctx))
        if code and code < 400 and _msg_count(body) > before:
            return int((time.monotonic() - t0) * 1000), \
                "answered; conversation %d -> %d lines" % (before, _msg_count(body))
    return None, "latency: no answer within 120s (before=%d)" % before


def read_schedule_runs(ctx):
    # the jobs the five-minute CronJob has created: kubeadp Jobs (kind "job")
    # carrying the schedule label, not batch.v1 Jobs.
    try:
        jobs = ctx["cluster"].list_labeled("job", ctx["ns"],
                                           "kubeadp.io/longrun", "schedule")
    except Exception as e:
        return None, "schedule_runs: %s" % e
    return len(jobs or []), "%d schedule runs (kubeadp jobs)" % len(jobs or [])


def read_viewer_lines(ctx):
    try:
        with open(ctx["viewer"]) as fh:
            n = sum(1 for _ in fh)
    except OSError as e:
        return None, "viewer_lines: %s" % e
    return n, "viewer file has %d lines" % n


def read_renewals(ctx):
    ok, txt = _klog(ctx, "--since=15m")
    if not ok:
        return None, "renewals: %s" % txt
    lines = txt.splitlines()
    fails = sum(1 for l in lines
                if re.search(r"renew|refresh|rotate|sign.in|token|certificate", l, re.I)
                and re.search(r"fail|error|denied|expired|invalid", l, re.I))
    return fails, "agent log: %d renewal-failure lines of %d" % (fails, len(lines))


def read_runs_completed(ctx):
    # the short jobs this program created, counted from the kubeadp Jobs
    # (kind "job") by their lr-short- name; a doubled or lost run shows here.
    try:
        jobs = ctx["cluster"].list("job", ctx["ns"]) or []
    except Exception as e:
        return None, "runs_completed: %s" % e
    short = [j for j in jobs
             if (j.get("metadata", {}).get("name") or "").startswith("lr-short-")]
    done = sum(1 for j in short
               if (j.get("status") or {}).get("phase")
               in ("Completed", "Failed", "Stopped"))
    return done, "%d/%d short runs terminal (kubeadp jobs)" % (done, len(short))


def read_first_task(ctx):
    # a continued session recalls the first task: the conversation id is
    # unchanged from the first turn (the engine conversation was continued,
    # not restarted). The mock is scripted, so this is the product-level
    # proof -- conversation continuity -- not a free-form semantic answer.
    code, body = _restcall(ctx, "GET", _session(ctx))
    if code == 0 or code >= 400:
        return None, "recall: the session HTTP %s" % code
    conv = _conversation_id(body)
    if conv is None:
        return None, "recall: no conversation id in the session (%r)" % str(body)[:60]
    if not ctx.get("first_conv"):
        ctx["first_conv"] = conv
        return 1, "conversation %s (first turn)" % conv
    same = (conv == ctx["first_conv"])
    return (1 if same else 0), \
        "conversation same=%s (first=%s now=%s)" % (same, ctx["first_conv"], conv)


def read_job_intact(ctx):
    code, body = _restcall(ctx, "GET",
                           "/api/v1/namespaces/%s/jobs/%s/job-log"
                           % (ctx["ns"], ctx["job"]))
    if code == 0 or code >= 400:
        return None, "job_intact: the log HTTP %s" % code
    log = body.get("log", "") if isinstance(body, dict) else (body or "")
    return (1 if str(log).strip() else 0), "job log %d chars" % len(str(log))


SIGNALS = {
    "agent_memory_mb": read_memory,
    "agent_restarts": read_restarts,
    "process_count": read_processes,
    "folder_count": read_folders,
    "db_rows": read_db_rows,
    "open_files": read_open_files,
    "repo_store_bytes": read_repo_store,
    "log_size_bytes": read_log_size,
    "oldest_surviving_age": read_oldest_age,
    "session_latency_ms": read_session_latency,
    "schedule_runs": read_schedule_runs,
    "viewer_lines": read_viewer_lines,
    "renewal_failed_requests": read_renewals,
    "runs_completed": read_runs_completed,
    "first_task_recall": read_first_task,
    "job_intact": read_job_intact,
}


# -- the day's workloads (one table) -----------------------------------------
#
# install(ctx) creates the workload once at start, with the real cluster
# helpers and the server routes; tick(ctx, minute) does its periodic part on
# the sampler's minute.  Every act is a real Cluster or REST call, so a
# workload that did not appear is visible in samples.jsonl as the reads that
# then fail.

def agent_spec(engine, ns):
    """The Agent the day runs on: the engine under test on the longrun team
    and project, carrying both job and session hosts."""
    return {"engine": engine, "teamRef": {"name": _TEAM},
            "projects": [{"name": _PROJECT}],
            "hosts": ["jobs", "sessions"]}


def job_spec(agent, description):
    """A Job on the longrun agent: it runs in the longrun project on the mock
    model, and its description carries the mock scenario."""
    return {"agentRef": {"name": agent}, "project": _PROJECT,
            "model": _MODEL, "description": description}


def cronjob_manifest(agent, ns):
    """The five-minute schedule: a kubeadp CronJob whose jobTemplate is a real
    JobSpec (agentRef/project/model), labelled so its jobs are countable."""
    return {"apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob",
            "metadata": {"name": "longrun-schedule", "namespace": ns,
                         "labels": {"kubeadp.io/longrun": "schedule"}},
            "spec": {"schedule": "*/5 * * * *",
                     "jobTemplate": {
                         "metadata": {"labels": {"kubeadp.io/longrun": "schedule"}},
                         "spec": job_spec(agent, "scenario:j1_discard scheduled tick")}}}


def _install_team_project(ctx):
    c = ctx["cluster"]
    c.apply({"apiVersion": "kubeadp.io/v1alpha1", "kind": "Team",
             "metadata": {"name": _TEAM, "namespace": ctx["ns"]},
             "spec": {"a2a": {"enabled": True}}})
    c.create_project(_PROJECT, ctx["ns"], {"repos": []})


def install_agent(ctx):
    c, ns, engine = ctx["cluster"], ctx["ns"], ctx["engine"]
    agent = "%s-%s" % (_AGENT, engine)
    ctx["agent"] = agent
    _install_team_project(ctx)
    c.create_agent(agent, ns, agent_spec(engine, ns))
    c.wait_agent_ready(agent, ns, timeout=240)
    pod, cont = c.agent_server_pod(agent, ns)
    ctx["pod"] = pod or agent
    ctx["container"] = cont or _CONTAINER
    # the all-day job: a run that holds its slot for the day (j2_stall)
    c.create_job("longrun-allday", ns,
                 job_spec(agent, "scenario:j2_stall hold the day"),
                 agent=agent, wait_terminal=False)
    ctx["job"] = "longrun-allday"
    # the session the line-4 and line-5 work runs in, with its first turn
    code, body = _restcall(ctx, "POST",
                           "/api/v1/namespaces/%s/agentsessions" % ns,
                           body={"name": "longrun-session", "agent": agent})
    if code == 0 or code >= 400:
        return None, "session: HTTP %s %s" % (code, str(body)[:80])
    ctx["session"] = "longrun-session"
    _restcall(ctx, "POST", _message_path(ctx), body={
        "text": "scenario:j1_edit set up the workspace"})
    # the five-minute schedule
    c.apply(cronjob_manifest(agent, ns))
    return "installed %s agent + allday job + session + 5m schedule" % engine, None


def install_viewer(ctx):
    # a viewer on the agent's log stream: every line to a file, for the day
    d = samples_dir(ctx["ns"])
    d.mkdir(parents=True, exist_ok=True)
    ctx["viewer"] = str(d / ("viewer-%s.log" % ctx["engine"]))
    with open(ctx["viewer"], "ab"):
        pass
    try:
        ctx["viewer_proc"] = subprocess.Popen(
            ["kubectl", "-n", ctx["ns"], "logs", "-f", "-c", ctx["container"],
             ctx["pod"]],
            stdout=open(ctx["viewer"], "ab"), stderr=subprocess.DEVNULL)
    except (OSError, subprocess.SubprocessError) as e:
        return None, "viewer: %s" % e
    return "viewer on %s -> %s" % (ctx["pod"], ctx["viewer"]), None


def _short_job(ctx, minute):
    # one short job, created through the real helper; the created number is
    # counted by this program (the each-ends limit), not a constant.
    try:
        ctx["cluster"].create_job(
            "lr-short-%d" % minute, ctx["ns"],
            job_spec(ctx["agent"], "scenario:j1_discard short run %d" % minute),
            agent=ctx["agent"], wait_terminal=False)
    except Exception as e:
        return "short job %d: %s" % (minute, e)
    ctx["created_total"] = ctx.get("created_total", 0) + 1
    return None


def tick_workloads(ctx, minute):
    """The periodic part of the workloads, on the sampler's minute."""
    errors = []
    # the stream of short jobs, one after another (one per minute)
    if minute and ctx.get("created_total", 0) < ctx.get("short_target", DAY_MINUTES):
        e = _short_job(ctx, minute)
        if e:
            errors.append(e)
    # a message to the session every quarter of an hour
    if minute and minute % 15 == 0:
        code, body = _restcall(ctx, "POST", _message_path(ctx), body={
            "text": "tick %d" % minute})
        if code == 0 or code >= 400:
            errors.append("session message %d: HTTP %s" % (minute, code))
    # compact the conversation twenty times over the day (the job's
    # conversation -- the server's compact route is on jobs, not sessions)
    if minute and minute % (DAY_MINUTES // 20) == 0:
        code, body = _restcall(ctx, "POST",
                               "/api/v1/namespaces/%s/jobs/%s/compact"
                               % (ctx["ns"], ctx["job"]))
        if code == 0 or code >= 400:
            errors.append("compact %d: HTTP %s" % (minute, code))
    # once per hour one pod is deleted in turn: the agent, then the control
    # plane -- a run that is in flight must survive each replacement
    if minute and minute % 60 == 0:
        turn = (minute // 60) % 3
        try:
            if turn == 0:
                ctx["cluster"]._run("kubectl", "-n", ctx["ns"], "delete", "pod",
                                    "-l", "kubeadp.io/agent=%s" % ctx["agent"],
                                    "--wait=false", allow_fail=True)
            else:
                comp = "controller" if turn == 1 else "server"
                ctx["cluster"]._run("kubectl", "-n", "kubeadp-system", "delete",
                                    "pod", "-l",
                                    "app.kubernetes.io/component=" + comp,
                                    "--wait=false", allow_fail=True)
        except Exception as e:
            errors.append("pod replacement %d: %s" % (minute, e))
    return errors


# -- the sampler -------------------------------------------------------------

def _record(fh, row):
    fh.write(json.dumps(row) + "\n")
    fh.flush()


def _new_ctx(ns, engine):
    if str(RUNNER_DIR) not in sys.path:
        sys.path.insert(0, str(RUNNER_DIR))
    import truth
    from rest import make_real_rest
    return {"ns": ns, "engine": engine, "agent": "", "pod": "",
            "container": _CONTAINER, "session": "longrun-session",
            "job": "longrun-allday", "viewer": "", "created_total": 0,
            "short_target": DAY_MINUTES,
            "cluster": truth.Cluster(), "rest": make_real_rest()}


def _sampler(ns, engines, minutes):
    """The detached loop: install, then one row per signal per minute."""
    d = samples_dir(ns)
    d.mkdir(parents=True, exist_ok=True)
    fh = open(samples_path(ns), "ab")
    _record(fh, {"t": 0, "build": build_id(), "ns": ns,
                 "engines": list(engines), "start": int(time.time())})
    ctxs = {}
    for engine in engines:
        c = _new_ctx(ns, engine)
        ok, err = install_agent(c)
        if ok is None:
            _record(fh, {"t": 0, "engine": engine, "signal": "install",
                         "value": None, "raw": "install error: " + err})
            continue
        install_viewer(c)
        ctxs[engine] = c
    try:
        for minute in range(minutes + 1):
            for engine, c in ctxs.items():
                for signal, fn in SIGNALS.items():
                    try:
                        value, raw = fn(c)
                    except Exception as e:
                        value, raw = None, "%s: %s" % (signal, e)
                    _record(fh, {"t": minute, "engine": engine,
                                 "signal": signal, "value": value, "raw": raw})
                for err in tick_workloads(c, minute):
                    _record(fh, {"t": minute, "engine": engine,
                                 "signal": "workload", "value": None,
                                 "raw": err})
            if minute != minutes:
                time.sleep(_MIN)
    finally:
        for c in ctxs.values():
            vp = c.get("viewer_proc")
            if vp is not None:
                try:
                    vp.terminate()
                except OSError:
                    pass
        _record(fh, {"t": minutes, "build": build_id(), "end": int(time.time())})
        fh.close()


def _write_pid(ns, pid):
    (samples_dir(ns) / "sampler.pid").write_text(str(pid))


def _alive(pid):
    try:
        os.kill(pid, 0)
    except ProcessLookupError:
        return False
    except PermissionError:
        return True
    return True


def start(namespace, hours=24):
    """Install the day and detach the sampler; returns 0 on start."""
    ns = namespace
    minutes = int(hours * 60)
    d = samples_dir(ns)
    if d.exists() and (d / "sampler.pid").exists():
        cur = (d / "sampler.pid").read_text().strip()
        if cur and _alive(int(cur)):
            print("already running (pid %s) in %s; use stop first" % (cur, ns))
            return 1
    d.mkdir(parents=True, exist_ok=True)
    # detach: the sampler must live for the whole window
    log = d / "sampler.log"
    if os.fork() > 0:
        print("started; sampling %d minutes into %s" % (minutes, samples_path(ns)))
        return 0
    os.setsid()
    if os.fork() > 0:
        os._exit(0)
    with open(log, "ab") as logf:
        os.dup2(logf.fileno(), 1)
        os.dup2(logf.fileno(), 2)
        os.dup2(os.open(os.devnull, os.O_RDONLY), 0)
    _write_pid(ns, os.getpid())
    _sampler(ns, ENGINES, minutes)
    return 0


def status(namespace, rows=40):
    """Print the sampled table while the day runs."""
    path = samples_path(namespace)
    if not path.exists():
        print("no samples yet in %s" % path)
        return 1
    rows_ = [json.loads(l) for l in path.read_text().splitlines() if l.strip()]
    head = next((r for r in rows_ if "start" in r), None)
    tail = rows_[-1]
    build = (head or {}).get("build", "?")
    errs = [r for r in rows_ if r.get("value") is None]
    good = len(rows_) - len(errs)
    print("build %s (current %s)  good=%d errors=%d  last t=%s"
          % (build, build_id(), good, len(errs), tail.get("t")))
    print("%-4s %-12s %-22s %12s  %s" % ("t", "engine", "signal", "value", "raw"))
    for r in rows_[-rows:]:
        if "start" in r or "end" in r:
            continue
        print("%-4s %-12s %-22s %12s  %s"
              % (r.get("t"), r.get("engine"), r.get("signal"),
                 "ERR" if r.get("value") is None else r.get("value"),
                 str(r.get("raw"))[:60]))
    return 0


def stop(namespace):
    """Kill the sampler and release the all-day job so it can end."""
    d = samples_dir(namespace)
    pidfile = d / "sampler.pid"
    if pidfile.exists():
        try:
            os.kill(int(pidfile.read_text().strip()), 15)
        except (ValueError, ProcessLookupError, PermissionError):
            pass
        pidfile.unlink()
    # release the all-day job so it can end (the product's stop annotation)
    if str(RUNNER_DIR) not in sys.path:
        sys.path.insert(0, str(RUNNER_DIR))
    import truth
    c = truth.Cluster()
    for engine in ENGINES:
        try:
            c._run("kubectl", "-n", namespace, "annotate", "job", "longrun-allday",
                   "kubeadp.io/stop=true", "--overwrite", allow_fail=True)
        except Exception:
            pass
    print("stopped the sampler in %s" % namespace)
    return 0


def cmd_start(args):
    return start(args.namespace, args.hours)


def cmd_status(args):
    return status(args.namespace, args.rows)


def cmd_stop(args):
    return stop(args.namespace)


def main(argv=None):
    ap = argparse.ArgumentParser(prog="longrun.py")
    sub = ap.add_subparsers(dest="cmd", required=True)
    for name in ("start", "status", "stop"):
        p = sub.add_parser(name)
        p.add_argument("--namespace", required=True)
        if name == "start":
            p.add_argument("--hours", default="24")
        if name == "status":
            p.add_argument("--rows", type=int, default=40)
        p.set_defaults(fn={"start": cmd_start, "status": cmd_status,
                           "stop": cmd_stop}[name])
    args = ap.parse_args(argv)
    return args.fn(args)


if __name__ == "__main__":
    sys.exit(main())
