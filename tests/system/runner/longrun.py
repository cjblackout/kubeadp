# Copyright Contributors to the kubeadp project
"""The long run: one day-long installation, sampled every minute, judged by line.

The eleven lines of the area are eleven readings of ONE day, not eleven
programs.  This is a program of its own:

    python3 tests/system/runner/longrun.py start --hours 24 --namespace NS
    python3 tests/system/runner/longrun.py status --namespace NS
    python3 tests/system/runner/longrun.py stop --namespace NS

``start`` installs, per engine, one agent that carries the day's workloads -- a
five-minute schedule, a session messaged every fifteen minutes, a job that runs
all day, a stream of one thousand short jobs, a repository committed every five
minutes, a viewer on the log stream, an hourly pod replacement in turn, and a
conversation compacted twenty times -- and runs a sampler DETACHED for the whole
window.  Every minute it appends one row per signal to ``samples.jsonl``: the
time, the engine, the signal, the value, and the raw text the value was read
from.  A reading that fails is written as an error (value null), never as a
number (RULE 13): a measurement is read from the product, and what cannot be
read is an error, not a constant.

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
from pathlib import Path

_HERE = Path(__file__).resolve()
DAY_MINUTES = 24 * 60
ENGINES = ("opencode", "claude-code", "antigravity")
_SAMPLE_DIR_ENV = "KUBEADP_LONGRUN_DIR"
_MIN = 60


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
        # the age of the oldest surviving entry never decreases: entries are
        # dropped oldest-first, so the survivor at the head of the store only
        # gets newer over the day.
        bad = [i for i in range(1, len(vals)) if vals[i] < vals[i - 1]]
        return not bad, "steps where the oldest survivor got older: %r" % bad[:5]

    if rule == "each-ends":
        # a count of finished runs: it only rises (a run never un-finishes)
        # and ends exactly at the number created, so no run is lost.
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
    """The oldest surviving entry only gets newer (FIFO eviction)."""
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

def _k(ns, *args, timeout=60):
    """One kubectl call -> (ok, text).  ok is False when it did not happen."""
    try:
        proc = subprocess.run(["kubectl", "-n", ns, *args],
                              capture_output=True, text=True, timeout=timeout)
    except (OSError, subprocess.SubprocessError) as e:
        return False, "kubectl: %s" % e
    if proc.returncode != 0:
        return False, (proc.stderr or proc.stdout or "rc=%d" % proc.returncode).strip()
    return True, proc.stdout.strip()


def _kexec(ns, pod, *cmd, timeout=60):
    """Run a command in the agent pod -> (out, err); out is None on failure."""
    try:
        proc = subprocess.run(["kubectl", "-n", ns, "exec", pod, "--", *cmd],
                              capture_output=True, text=True, timeout=timeout)
    except (OSError, subprocess.SubprocessError) as e:
        return None, "exec: %s" % e
    if proc.returncode != 0:
        return None, (proc.stderr or "rc=%d" % proc.returncode).strip()
    return proc.stdout.strip(), None


def _http(server, token, path, method="GET", body=None, timeout=120):
    """One REST call -> (code, text); code is 0 when it did not happen."""
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(server + path, data=data, method=method,
                                 headers={"Authorization": "Bearer " + token,
                                          "Content-Type": "application/json"})
    try:
        with urllib.request.urlopen(req, timeout=timeout) as r:
            return r.status, r.read().decode("utf-8", "replace")
    except urllib.error.HTTPError as e:
        return e.code, (e.read().decode("utf-8", "replace") if e.fp else "")
    except (OSError, ValueError) as e:
        return 0, str(e)


def read_memory(ctx):
    out, err = _kexec(ctx["ns"], ctx["pod"], "cat", "/sys/fs/cgroup/memory.current")
    if out is None:
        out, err = _kexec(ctx["ns"], ctx["pod"], "cat",
                          "/sys/fs/cgroup/memory/memory.usage_in_bytes")
    if out is None:
        ok, txt = _k(ctx["ns"], "top", "pod", ctx["pod"], "--no-headers")
        if not ok:
            return None, "memory unreadable (cgroup and kubectl top): %s" % err
        try:
            return int(txt.split()[1].rstrip("Mi")), "kubectl top: %s" % txt
        except (IndexError, ValueError):
            return None, "kubectl top unparseable: %s" % txt
    try:
        return int(out) // (1024 * 1024), out
    except ValueError:
        return None, "memory.current unparseable: %s" % out


def read_restarts(ctx):
    ok, txt = _k(ctx["ns"], "get", "pod", ctx["pod"], "-o",
                 "jsonpath={.status.containerStatuses[*].restartCount}")
    if not ok:
        return None, "restarts: %s" % txt
    try:
        return sum(int(x) for x in txt.replace(",", " ").split()), txt
    except ValueError:
        return None, "restarts unparseable: %s" % txt


def read_processes(ctx):
    out, err = _kexec(ctx["ns"], ctx["pod"], "sh", "-c", "ls /proc | grep -c '^[0-9]'")
    if out is None:
        return None, "processes: %s" % err
    try:
        return int(out), out
    except ValueError:
        return None, "processes unparseable: %s" % out


def read_folders(ctx):
    out, err = _kexec(ctx["ns"], ctx["pod"], "sh", "-c",
                      "ls -1d %s/*/ 2>/dev/null | wc -l" % ctx["workspace"])
    if out is None:
        return None, "folders: %s" % err
    try:
        return int(out), out
    except ValueError:
        return None, "folders unparseable: %s" % out


def read_db_rows(ctx):
    # kubeadp keeps no external database: its state is the Job objects in
    # etcd, so "a database row left behind" is a Job object that stays.
    ok, txt = _k(ctx["ns"], "get", "jobs", "--no-headers")
    if not ok:
        return None, "db_rows: %s" % txt
    n = len([l for l in txt.splitlines() if l.strip()])
    return n, "%d Job objects" % n


def read_open_files(ctx):
    out, err = _kexec(ctx["ns"], ctx["pod"], "sh", "-c",
                      "ls -d /proc/[0-9]*/fd/* 2>/dev/null | wc -l")
    if out is None:
        return None, "open_files: %s" % err
    try:
        return int(out), out
    except ValueError:
        return None, "open_files unparseable: %s" % out


def read_repo_store(ctx):
    out, err = _kexec(ctx["ns"], ctx["pod"], "sh", "-c",
                      "du -sb %s 2>/dev/null | cut -f1" % ctx["store"])
    if out is None or not out:
        return None, "repo_store: %s" % (err or "empty")
    try:
        return int(out), out
    except ValueError:
        return None, "repo_store unparseable: %s" % out


def read_log_size(ctx):
    out, err = _kexec(ctx["ns"], ctx["pod"], "sh", "-c",
                      "du -sb %s 2>/dev/null | cut -f1" % ctx["logdir"])
    if out is None or not out:
        return None, "log_size: %s" % (err or "empty")
    try:
        return int(out), out
    except ValueError:
        return None, "log_size unparseable: %s" % out


def read_oldest_age(ctx):
    # the age in seconds of the oldest surviving entry of the log history
    out, err = _kexec(ctx["ns"], ctx["pod"], "sh", "-c",
                      "f=$(ls -1t %s 2>/dev/null | tail -1); "
                      "[ -n \"$f\" ] && echo $(( $(date +%s) - $(stat -c %%Y \"$f\") ))"
                      % ctx["logdir"])
    if out is None or not out:
        return None, "oldest_age: %s" % (err or "no entries")
    try:
        return int(out), "oldest entry is %ss old" % out
    except ValueError:
        return None, "oldest_age unparseable: %s" % out


def read_session_latency(ctx):
    t0 = time.monotonic()
    code, body = _http(ctx["server"], ctx["token"],
                       "/api/v1/namespaces/%s/sessions/%s/prompt_async"
                       % (ctx["ns"], ctx["session"]),
                       method="POST", body={"prompt": "ping"})
    lat = int((time.monotonic() - t0) * 1000)
    if code == 0 or code >= 400:
        return None, "session message failed: HTTP %s %s" % (code, body[:80])
    return lat, "HTTP %d in %dms" % (code, lat)


def read_schedule_runs(ctx):
    ok, txt = _k(ctx["ns"], "get", "jobs", "-l", "kubeadp.io/longrun=schedule",
                 "--no-headers")
    if not ok:
        return None, "schedule_runs: %s" % txt
    n = len([l for l in txt.splitlines() if l.strip()])
    return n, "%d schedule runs" % n


def read_viewer_lines(ctx):
    try:
        with open(ctx["viewer"]) as fh:
            n = sum(1 for _ in fh)
    except OSError as e:
        return None, "viewer_lines: %s" % e
    return n, "viewer file has %d lines" % n


def read_renewals(ctx):
    ok, txt = _k(ctx["ns"], "logs", ctx["pod"], "--since=15m")
    if not ok:
        return None, "renewals: %s" % txt
    lines = txt.splitlines()
    fails = sum(1 for l in lines
                if re.search(r"renew|refresh|rotate|sign.in|token|certificate",
                             l, re.I)
                and re.search(r"fail|error|denied|expired|invalid", l, re.I))
    return fails, "agent log: %d renewal-failure lines of %d" % (fails, len(lines))


def read_runs_completed(ctx):
    ok, txt = _k(ctx["ns"], "get", "jobs", "-l", "kubeadp.io/longrun=short",
                 "-o", "jsonpath={range .items[*]}{.status.phase}{'\n'}{end}")
    if not ok:
        return None, "runs_completed: %s" % txt
    phases = [l for l in txt.splitlines() if l.strip()]
    done = sum(1 for p in phases if p in ("Completed", "Failed", "Stopped"))
    return done, "%d/%d short runs terminal" % (done, len(phases))


def read_first_task(ctx):
    code, body = _http(ctx["server"], ctx["token"],
                       "/api/v1/namespaces/%s/sessions/%s/messages"
                       % (ctx["ns"], ctx["session"]))
    if code == 0 or code >= 400:
        return None, "first_task: HTTP %s" % code
    present = ctx["first_task"].lower() in body.lower()
    return (1 if present else 0), "first task present=%s" % present


def read_job_intact(ctx):
    code, body = _http(ctx["server"], ctx["token"],
                       "/api/v1/namespaces/%s/jobs/%s/job-log"
                       % (ctx["ns"], ctx["job"]))
    if code == 0 or code >= 400:
        return None, "job_intact: log HTTP %s" % code
    try:
        log = json.loads(body).get("log", "") if body else ""
    except ValueError:
        return 0, "job log not json: %r" % body[:80]
    return (1 if log.strip() else 0), "job log %d chars" % len(log)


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
# install(ctx) creates the workload once at start; tick(ctx, minute) does its
# periodic part on the sampler's minute.  Every act is a real kubectl or REST
# call, so a workload that did not appear is visible in samples.jsonl as the
# reads that then fail.

def _agent_manifest(engine, ns):
    return {
        "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent",
        "metadata": {"name": "longrun-%s" % engine, "namespace": ns},
        "spec": {"engine": engine, "teamRef": {"name": "longrun"},
                 "projects": [{"name": "longrun"}], "hosts": ["jobs", "sessions"]},
    }


def _apply_json(obj):
    try:
        proc = subprocess.run(["kubectl", "apply", "-f", "-"],
                              input=json.dumps(obj), capture_output=True,
                              text=True, timeout=60)
    except (OSError, subprocess.SubprocessError) as e:
        return False, "apply: %s" % e
    if proc.returncode != 0:
        return False, (proc.stderr or "rc=%d" % proc.returncode).strip()
    return True, proc.stdout.strip()


def install_agent(ctx):
    ns, engine = ctx["ns"], ctx["engine"]
    for obj in ({"apiVersion": "kubeadp.io/v1alpha1", "kind": "Team",
                  "metadata": {"name": "longrun", "namespace": ns},
                  "spec": {"a2a": {"enabled": True}}},
                {"apiVersion": "kubeadp.io/v1alpha1", "kind": "Project",
                  "metadata": {"name": "longrun", "namespace": ns},
                  "spec": {"repos": []}},
                _agent_manifest(engine, ns)):
        ok, txt = _apply_json(obj)
        if not ok:
            return None, "agent %s: %s" % (engine, txt)
    # the all-day job: a mock run that holds its slot (j2_stall) for the day
    code, body = _http(ctx["server"], ctx["token"],
                       "/api/v1/namespaces/%s/jobs" % ns, method="POST",
                       body={"name": "longrun-allday", "agent": "longrun-%s" % engine,
                             "scenario": "j2_stall", "prompt": "hold the day",
                             "timeout": "24h",
                             "metadata": {"labels": {"kubeadp.io/longrun": "allday"}}})
    if code == 0 or code >= 300:
        return None, "all-day job: HTTP %s %s" % (code, body[:80])
    # the session the line-4 and line-5 work runs in
    code, body = _http(ctx["server"], ctx["token"],
                       "/api/v1/namespaces/%s/sessions" % ns, method="POST",
                       body={"name": "longrun-session", "agent": "longrun-%s" % engine})
    if code == 0 or code >= 300:
        return None, "session: HTTP %s %s" % (code, body[:80])
    # the five-minute schedule (a kubeadp CronJob)
    ok, txt = _apply_json({
        "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob",
        "metadata": {"name": "longrun-schedule", "namespace": ns,
                     "labels": {"kubeadp.io/longrun": "schedule"}},
        "spec": {"schedule": "*/5 * * * *", "agent": "longrun-%s" % engine,
                 "scenario": "j1_discard", "prompt": "scheduled tick"}})
    if not ok:
        return None, "schedule: %s" % txt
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
            ["kubectl", "-n", ctx["ns"], "logs", "-f", ctx["pod"]],
            stdout=open(ctx["viewer"], "ab"), stderr=subprocess.DEVNULL)
    except (OSError, subprocess.SubprocessError) as e:
        return None, "viewer: %s" % e
    return "viewer on %s -> %s" % (ctx["pod"], ctx["viewer"]), None


def _short_job(ctx, minute):
    code, body = _http(ctx["server"], ctx["token"],
                       "/api/v1/namespaces/%s/jobs" % ctx["ns"], method="POST",
                       body={"name": "lr-short-%d" % minute,
                             "agent": "longrun-%s" % ctx["engine"],
                             "scenario": "j1_discard", "prompt": "short run %d" % minute,
                             "metadata": {"labels": {"kubeadp.io/longrun": "short"}}})
    if code == 0 or code >= 300:
        return "short job %d: HTTP %s" % (minute, code)
    return None


def tick_workloads(ctx, minute):
    """The periodic part of the workloads, on the sampler's minute."""
    errors = []
    # one thousand short jobs, one after another (one per minute until the
    # thousand is reached)
    if minute and ctx.get("short_created", 0) < 1000:
        e = _short_job(ctx, minute)
        if e:
            errors.append(e)
        else:
            ctx["short_created"] = ctx.get("short_created", 0) + 1
    # a message to the session every quarter of an hour
    if minute and minute % 15 == 0:
        code, body = _http(ctx["server"], ctx["token"],
                           "/api/v1/namespaces/%s/sessions/%s/prompt_async"
                           % (ctx["ns"], ctx["session"]),
                           method="POST", body={"prompt": "tick %d" % minute})
        if code == 0 or code >= 400:
            errors.append("session message %d: HTTP %s" % (minute, code))
    # compact the conversation twenty times over the day
    if minute and minute % (DAY_MINUTES // 20) == 0:
        code, body = _http(ctx["server"], ctx["token"],
                           "/api/v1/namespaces/%s/sessions/%s/compact"
                           % (ctx["ns"], ctx["session"]), method="POST", body={})
        if code == 0 or code >= 400:
            errors.append("compact %d: HTTP %s" % (minute, code))
    # once per hour one pod is deleted in turn: the agent, then the control
    # plane -- a run that is in flight must survive each replacement
    if minute and minute % 60 == 0:
        turn = (minute // 60) % 3
        if turn == 0:
            ns2, sel = ctx["ns"], "kubeadp.io/agent=longrun-%s" % ctx["engine"]
        else:
            ns2, sel = ("kubeadp-system",
                        "app.kubernetes.io/component="
                        + ("controller" if turn == 1 else "server"))
        ok, txt = _k(ns2, "delete", "pod", "-l", sel, "--wait=false")
        if not ok:
            errors.append("pod replacement %d: %s" % (minute, txt))
    return errors


# -- the sampler -------------------------------------------------------------

def _record(fh, row):
    fh.write(json.dumps(row) + "\n")
    fh.flush()


def _sampler(ns, engines, minutes):
    """The detached loop: install, then one row per signal per minute."""
    d = samples_dir(ns)
    d.mkdir(parents=True, exist_ok=True)
    server = os.environ.get("KUBEADP_SERVER", "")
    token = ""
    tf = os.environ.get("KUBEADP_TOKEN_FILE")
    if tf and os.path.exists(tf):
        with open(tf) as fh:
            token = fh.read().strip()
    fh = open(samples_path(ns), "ab")
    _record(fh, {"t": 0, "build": build_id(), "ns": ns,
                 "engines": list(engines), "start": int(time.time())})
    ctxs = {}
    for engine in engines:
        c = {"ns": ns, "engine": engine, "server": server, "token": token,
             "pod": "", "session": "longrun-session", "job": "longrun-allday",
             "workspace": "/workspace", "store": "/workspace/.roots",
             "logdir": "/workspace/.logs", "first_task": "the first task",
             "viewer": ""}
        ok, err = install_agent(c)
        if ok is None:
            _record(fh, {"t": 0, "engine": engine, "signal": "install",
                         "value": None, "raw": "install error: " + err})
            continue
        pod, _cont = _pod_of(ns, "longrun-%s" % engine)
        c["pod"] = pod or "longrun-%s" % engine
        install_viewer(c)
        ctxs[engine] = c
    try:
        for minute in range(minutes + 1):
            for engine, c in ctxs.items():
                for signal, fn in SIGNALS.items():
                    value, raw = fn(c)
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


def _pod_of(ns, agent):
    ok, txt = _k(ns, "get", "pod", "-l", "kubeadp.io/agent=%s" % agent,
                 "-o", "jsonpath={.items[0].metadata.name}")
    if not ok:
        return None, ""
    return txt, ""


def _write_pid(ns, pid):
    (samples_dir(ns) / "sampler.pid").write_text(str(pid))


def cmd_start(args):
    ns = args.namespace
    minutes = int(args.hours * 60)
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


def _alive(pid):
    try:
        os.kill(pid, 0)
    except ProcessLookupError:
        return False
    except PermissionError:
        return True
    return True


def cmd_status(args):
    path = samples_path(args.namespace)
    if not path.exists():
        print("no samples yet in %s" % path)
        return 1
    rows = [json.loads(l) for l in path.read_text().splitlines() if l.strip()]
    head = next((r for r in rows if "start" in r), None)
    tail = rows[-1]
    build = (head or {}).get("build", "?")
    errs = [r for r in rows if r.get("value") is None]
    good = len(rows) - len(errs)
    print("build %s (current %s)  good=%d errors=%d  last t=%s"
          % (build, build_id(), good, len(errs), tail.get("t")))
    print("%-4s %-12s %-22s %12s  %s" % ("t", "engine", "signal", "value", "raw"))
    for r in rows[-args.rows:]:
        if "start" in r or "end" in r:
            continue
        print("%-4s %-12s %-22s %12s  %s"
              % (r.get("t"), r.get("engine"), r.get("signal"),
                 "ERR" if r.get("value") is None else r.get("value"),
                 str(r.get("raw"))[:60]))
    return 0


def cmd_stop(args):
    d = samples_dir(args.namespace)
    pidfile = d / "sampler.pid"
    if pidfile.exists():
        try:
            os.kill(int(pidfile.read_text().strip()), 15)
        except (ValueError, ProcessLookupError, PermissionError):
            pass
        pidfile.unlink()
    # release the all-day job so it can end (stop annotation)
    for engine in ENGINES:
        _k(args.namespace, "annotate", "job", "longrun-allday",
           "kubeadp.io/stop=true", "--overwrite")
    print("stopped the sampler in %s" % args.namespace)
    return 0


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
