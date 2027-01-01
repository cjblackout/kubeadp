# Copyright Contributors to the kubeadp project
"""The long-run driver: one day of work on three engines, sampled as it goes.

Form: a table of workloads, a table of readings, one loop, start/status/stop.
A "day" is 1440 simulated minutes. `--minutes N` runs that whole day in N wall
minutes, so every real period (an hour, a five-minute) becomes a fraction of
the trial. The reads come from the product: the agent pod is read through exec
(the pod has no python3, sqlite3 or base64 but has node, so the state database
is copied out as base64 and counted on this side), the jobs through the API,
the product pods through their logs. The pod name is asked for on every read,
because it is replaced.
"""
import base64
import json
import os
import re
import shutil
import sqlite3
import sys
import tempfile
import time
from pathlib import Path

ENGINES = ("opencode", "claude-code", "antigravity")
DAY = 1440                 # simulated minutes in a day
HOUR, QUARTER, FIVE = 60, 15, 5
TEAM = PROJECT = "longrun"
MODEL = "mock-model-a"
CONTAINER = "kubeadp-agent"
AGENT_LABEL = "kubeadp.io/agent"
PROD = "app.kubernetes.io/name=kubeadp"
COMPONENT = "app.kubernetes.io/component"
STATE_DB = "/data/sessions/state.sqlite"
JOB_LOGS = "/data/sessions/logs"     # the job log files, trimmed oldest-first
MOCKDIR = ".kubeadp-mock"            # the mock engine log + conversation store
RECALL_MARK = "lr-first-task-9d2f"
REPO_LIMIT = 64 * 1024 * 1024        # the repo store stays small
LOG_LIMIT = 1024 ** 3

ROUTES = ("agentsessions", "agentsessions/{name}", "agentsessions/{name}/message",
          "agentsessions/{name}/log", "jobs/{name}/compact", "jobs/{name}/job-log", "info")


def samples_dir(ns):
    d = Path(os.environ.get("KUBEADP_LONGRUN_DIR") or Path(tempfile.gettempdir()) / "kubeadp-longrun") / ns
    d.mkdir(parents=True, exist_ok=True)
    return d


def samples_path(ns):
    return samples_dir(ns) / "samples.jsonl"


def _restcall(rest, method, path, body=None):
    # a rest object may supply a dispatch(method, path, body) hook; the real
    # one does not, so it falls through to urllib. This is what lets the
    # sampler be driven offline against a stubbed product.
    disp = getattr(rest, "dispatch", None)
    if disp is not None:
        return disp(method, path, body)
    import urllib.error, urllib.request
    data = json.dumps(body).encode() if body is not None else None
    req = urllib.request.Request(rest.base + path, data=data, method=method)
    if body is not None:
        req.add_header("Content-Type", "application/json")
    req.add_header("Authorization", "Bearer " + rest.token)
    try:
        with urllib.request.urlopen(req, timeout=120) as r:
            raw = r.read().decode("utf-8", "replace")
    except urllib.error.HTTPError as e:
        return e.code, e.read().decode("utf-8", "replace")
    except Exception as e:
        return 0, str(e)
    try:
        return r.status if hasattr(r, "status") else 200, (json.loads(raw) if raw.strip().startswith("{") else raw)
    except ValueError:
        return 200, raw


def build_id(rest):
    code, body = _restcall(rest, "GET", "/api/v1/info")
    return body.get("version", "") if code == 200 and isinstance(body, dict) else ""


def _pod(cluster, ns, agent):
    out = cluster._run("kubectl", "get", "pods", "-n", ns,
                       "-l", "%s=%s" % (AGENT_LABEL, agent),
                       "-o", "jsonpath={.items[?(@.status.phase=='Running')].metadata.name}",
                       allow_fail=True)
    names = (out or "").split()
    return names[0] if names else None


def _exec(cluster, ns, agent, sh):
    # the pod's shell commands (any with a redirection) go through sh -c; the
    # command must be a list for exec_in_pod, and it returns text.
    pod = _pod(cluster, ns, agent)
    if not pod:
        return None, "no running agent pod"
    try:
        return cluster.exec_in_pod(pod, ns, ["sh", "-c", sh], container=CONTAINER), None
    except Exception as e:
        return None, str(e)


def _b64file(cluster, ns, agent, path):
    # the pod has no base64/python3/sqlite3, but node: print a file as base64.
    out, err = _exec(cluster, ns, agent,
                     "node -e \"try{process.stdout.write("
                     "require('fs').readFileSync('%s').toString('base64'))}catch(e){}\"" % path)
    if err:
        return None, err
    try:
        return base64.b64decode(out), None
    except Exception as e:
        return None, "bad base64 from %s: %s" % (path, e)


def _int(out):
    m = re.search(r"\d+", out or "")
    return int(m.group()) if m else None


# -- readings: each returns (value, error); value None means not readable ----
def _mb(out):
    n = _int(out)
    return n // (1024 * 1024) if n is not None else None


def r_memory(ctx):
    # the quiet agent's memory, in MiB; a steady growth is the leak to catch.
    out, err = _exec(ctx["cluster"], ctx["ns"], ctx["agent"],
                     "cat /sys/fs/cgroup/memory.current")
    return (_mb(out), err or "no memory number")


def r_prod_memory(component):
    # the controller and the server are product pods; a steady growth in
    # either of their memories is the leak this reading is out to catch.
    def _read(ctx):
        c = ctx["cluster"]
        out = c._run("kubectl", "get", "pods", "-n", "kubeadp-system",
                     "-l", "%s,%s=%s" % (PROD, COMPONENT, component),
                     "-o", "jsonpath={.items[?(@.status.phase=='Running')].metadata.name}",
                     allow_fail=True) or ""
        pods = out.split()
        if not pods:
            return None, "no running %s pod" % component
        mem = c._run("kubectl", "exec", pods[0], "-n", "kubeadp-system",
                     "--", "cat", "/sys/fs/cgroup/memory.current",
                     allow_fail=True) or ""
        n = _mb(mem)
        return (n, None) if n is not None else (None, "no memory number for %s" % component)
    return _read
def r_processes(ctx):
    out, err = _exec(ctx["cluster"], ctx["ns"], ctx["agent"],
                     "ls /proc | grep -c '^[0-9]'")
    return (_int(out), err or "no process count")
def r_folders(ctx):
    out, err = _exec(ctx["cluster"], ctx["ns"], ctx["agent"],
                     "ls -1d /workspace/*/ 2>/dev/null | wc -l")
    return (_int(out), err or "no folder count")
def r_open_files(ctx):
    out, err = _exec(ctx["cluster"], ctx["ns"], ctx["agent"],
                     "ls -d /proc/[0-9]*/fd/* 2>/dev/null | wc -l")
    return (_int(out), err or "no open-file count")
def r_db_rows(ctx):
    # the state db (with its -wal/-shm) is copied out as base64 and counted
    # here: the runner has python3 + sqlite3, the agent pod does not.
    c, ns, agent = ctx["cluster"], ctx["ns"], ctx["agent"]
    d = tempfile.mkdtemp()
    try:
        for name in ("", "-wal", "-shm"):
            data, err = _b64file(c, ns, agent, STATE_DB + name)
            if err:
                return None, err
            if data:
                with open(os.path.join(d, "state.sqlite" + name), "wb") as f:
                    f.write(data)
        con = sqlite3.connect(os.path.join(d, "state.sqlite"))
        try:
            total = 0
            for (t,) in con.execute("select name from sqlite_master where type='table'"):
                total += con.execute("select count(*) from %s" % t).fetchone()[0]
            return total, None
        except Exception as e:
            return None, "cannot read the state db: %s" % e
        finally:
            con.close()
    finally:
        shutil.rmtree(d, ignore_errors=True)
def r_repo_store(ctx):
    out, err = _exec(ctx["cluster"], ctx["ns"], ctx["agent"],
                     "du -sb /workspace/.roots 2>/dev/null | cut -f1")
    return (_int(out), err or "no store size")
def r_log_size(ctx):
    out, err = _exec(ctx["cluster"], ctx["ns"], ctx["agent"],
                     "du -sb /workspace/.logs 2>/dev/null | cut -f1")
    return (_int(out), err or "no log size")
def r_oldest(ctx):
    out, err = _exec(ctx["cluster"], ctx["ns"], ctx["agent"],
                     "ls -1 %s 2>/dev/null" % JOB_LOGS)
    if err:
        return None, err
    ids = sorted(set((out or "").split()))
    prev = ctx.get("_prev_logids")
    ctx["_prev_logids"] = ids
    if not prev:
        return 1, "first observation"
    gone, kept = set(prev) - set(ids), set(ids)
    if not gone:
        return None, "not proven: nothing was trimmed"
    pos = {n: i for i, n in enumerate(prev)}
    gone_pos = [pos[g] for g in gone if g in pos]
    kept_pos = [pos[k] for k in kept if k in pos]
    # every entry that went must be older than every entry that stayed
    ok = kept_pos and max(gone_pos) < min(kept_pos)
    return (1 if ok else 0), "gone=%r kept=%d" % (sorted(gone)[:3], len(kept))
def r_restarts(ctx):
    pod = _pod(ctx["cluster"], ctx["ns"], ctx["agent"])
    if not pod:
        return None, "no pod"
    obj = ctx["cluster"].get("pod", pod, ctx["ns"]) or {}
    rc = ((obj.get("status") or {}).get("containerStatuses") or [{}])[0].get("restartCount")
    return (int(rc) if rc is not None else 0), None
def r_runs(ctx, prefix):
    jobs = ctx["cluster"].list("job", ctx["ns"]) or []
    mine = [j for j in jobs if (j.get("metadata", {}).get("name") or "").startswith(prefix)]
    done = [j for j in mine if (j.get("status") or {}).get("phase") in ("Completed", "Failed", "Stopped")]
    return len(done), None
def r_double(ctx, prefix):
    # attempts per job: the mock logs one line per invocation; a job whose
    # worktree was invoked more than once is a double run.
    out, err = _exec(ctx["cluster"], ctx["ns"], ctx["agent"],
                     "cat $HOME/%s/invocations.jsonl 2>/dev/null" % MOCKDIR)
    if err:
        return None, err
    per = {}
    for line in (out or "").splitlines():
        try:
            rec = json.loads(line)
        except ValueError:
            continue
        argv = rec.get("argv") or []
        job = ""
        for i, a in enumerate(argv):
            if a == "--dir" and i + 1 < len(argv):
                job = os.path.basename(argv[i + 1])
        if job.startswith(prefix):
            per[job] = per.get(job, 0) + 1
    doubled = [j for j, n in per.items() if n > 1]
    return len(doubled), "doubled=%r" % sorted(doubled)[:5]
def r_latency(ctx):
    # the latency is the wall time from sending the message to the NEW turn
    # line appearing in the session's event log (not any old turn).
    base = "/api/v1/namespaces/%s/agentsessions/%s" % (ctx["ns"], ctx["session"])
    code, before = _restcall(ctx["rest"], "GET", base + "/log?tail=400")
    before_lines = set((before if code == 200 else "").splitlines())
    code, _b = _restcall(ctx["rest"], "POST", base + "/message", {"text": "lr-turn"})
    if code not in (200, 202):
        return None, "message send returned %s" % code
    t0 = time.time()
    for _ in range(120):
        code, log = _restcall(ctx["rest"], "GET", base + "/log?tail=400")
        new = [l for l in (log if code == 200 else "").splitlines() if l not in before_lines]
        if any("turn" in l.lower() for l in new):
            return int((time.time() - t0) * 1000), None
        time.sleep(1)
    return None, "no new turn in the session log"
def r_recall(ctx):
    # recall goes to the job's hindsight query: the session's conversation
    # (named by its id) must still carry the first task after the compactions.
    code, body = _restcall(ctx["rest"], "GET",
                           "/api/v1/namespaces/%s/agentsessions/%s" % (ctx["ns"], ctx["session"]))
    cid = body.get("id") if isinstance(body, dict) else None
    if not cid:
        return None, "the session has no conversation id"
    out, err = _exec(ctx["cluster"], ctx["ns"], ctx["agent"],
                     "grep -c %s $HOME/%s/sessions/%s.json 2>/dev/null" % (RECALL_MARK, MOCKDIR, cid))
    if err:
        return None, err
    return (1 if _int(out) else 0), "conversation %s" % cid
def r_job_intact(ctx):
    code, log = _restcall(ctx["rest"], "GET",
                          "/api/v1/namespaces/%s/jobs/%s/job-log" % (ctx["ns"], ctx["job"]))
    return (1 if code == 200 and log else 0), "job-log %s" % code
def r_schedule(ctx):
    runs = ctx["cluster"].list_labeled("job", ctx["ns"], "kubeadp.io/longrun", "schedule") or []
    return len(runs), None
def r_viewer(ctx):
    try:
        with open(ctx["viewer"], "rb") as f:
            return sum(1 for _ in f), None
    except Exception as e:
        return None, str(e)
def r_renewal(ctx):
    # the controller and the server renew tokens and certificates: a failed
    # renewal in either of their logs is the fault this line is out to catch.
    bad = 0
    for comp in ("controller", "server"):
        out = ctx["cluster"]._run("kubectl", "logs", "-n", "kubeadp-system",
                                  "-l", "%s,%s=%s" % (PROD, COMPONENT, comp),
                                  "--since=15m", allow_fail=True) or ""
        bad += len(re.findall(r"(renew|certificate|sign-in).*(fail|error|refused)", out, re.I))
    return bad, None

READINGS = {"agent_memory_mb": r_memory, "process_count": r_processes,
            "folder_count": r_folders, "open_files": r_open_files, "db_rows": r_db_rows,
            "repo_store_bytes": r_repo_store, "log_size_bytes": r_log_size,
            "oldest_surviving": r_oldest, "agent_restarts": r_restarts,
            "runs_completed": lambda c: r_runs(c, "lr-short-"),
            "double_runs": lambda c: r_double(c, "lr-short-"),
            "session_latency_ms": r_latency, "first_task_recall": r_recall,
            "job_intact": r_job_intact, "schedule_runs": r_schedule,
            "viewer_lines": r_viewer, "renewal_failed": r_renewal,
            "controller_memory_mb": r_prod_memory("controller"),
            "server_memory_mb": r_prod_memory("server")}
# cadence: which simulated minutes read each signal (0 = every minute)
CADENCE = {"db_rows": QUARTER, "repo_store_bytes": FIVE, "log_size_bytes": QUARTER,
           "oldest_surviving": 1, "session_latency_ms": QUARTER, "first_task_recall": DAY // 20,
           "renewal_failed": HOUR, "agent_memory_mb": QUARTER, "process_count": 1,
           "folder_count": QUARTER, "open_files": QUARTER, "runs_completed": 1,
           "double_runs": HOUR, "agent_restarts": HOUR, "job_intact": HOUR,
           "schedule_runs": 1, "viewer_lines": 1,
           "controller_memory_mb": QUARTER, "server_memory_mb": QUARTER}


def evaluate(rule, samples, tolerance=0.0, limit=None, every=1):
    v = [x for x in samples if x[1] is not None]
    if len(v) < 2:
        return False, "not enough samples"
    vals = [x[1] for x in v]
    if rule == "flat":
        return (max(abs(x - vals[0]) for x in vals) <= tolerance,
                "first %r peak %r" % (vals[0], max(vals)))
    if rule in ("no-leak", "no-growth"):
        return (max(vals) <= vals[0] + tolerance, "first %r peak %r" % (vals[0], max(vals)))
    if rule == "zero":
        return (max(vals) == 0, "peak %r" % max(vals))
    if rule in ("recall", "intact"):
        return (all(vals), "values %r" % vals[:8])
    if rule == "within":
        if limit is None:
            return False, "no limit to stay within"
        return (max(vals) <= limit, "peak %r limit %r" % (max(vals), limit))
    if rule == "cadence":
        total, prev, double = len(v), None, False
        for t, _x in v:
            if prev is not None and t - prev < every:
                double = True
            if prev is not None and t - prev > 2 * every:
                return False, "gap of %d after %d" % (t - prev, prev)
            prev = t
        return (not double and total == round((v[-1][0] // every) + 1),
                "%d runs, double=%s" % (total, double))
    if rule == "no-dupes":
        return (all(b[1] == a[1] + 1 for a, b in zip(v, v[1:])), "line count per step")
    if rule == "drift":
        n = max(1, len(vals) // 2)
        a, b = sum(sorted(vals[:n])[:n]) / n, sum(sorted(vals[-n:])[:n]) / n
        return (abs(b - a) <= tolerance, "first-half %r last-half %r" % (round(a, 1), round(b, 1)))
    if rule == "oldest-first":
        ok = all(b[1] is None or (a[1] is None or b[1] >= a[1]) for a, b in zip(v, v[1:]))
        return (ok and vals[-1] != vals[0], "oldest must only move forward and trim")
    if rule == "each-ends":
        mono = all(b[1] >= a[1] for a, b in zip(v, v[1:]))
        return (mono and vals[-1] == limit, "ended %r of %r" % (vals[-1], limit))
    return False, "unknown rule %r" % rule


def agent_spec(engine, ns):
    return {"engine": engine, "teamRef": {"name": TEAM},
            "projects": [{"name": PROJECT}], "hosts": ["jobs", "sessions"]}


def job_spec(agent, description):
    return {"agentRef": {"name": agent}, "project": PROJECT, "model": MODEL,
            "description": description}


def cronjob_manifest(agent, ns):
    return {"apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob",
            "metadata": {"name": "lr-schedule", "namespace": ns,
                         "labels": {"kubeadp.io/longrun": "schedule"}},
            "spec": {"schedule": "*/5 * * * *",
                     "jobTemplate": {"metadata": {"labels": {"kubeadp.io/longrun": "schedule"}},
                                     "spec": job_spec(agent, "scenario:j1_discard scheduled tick")}}}


def _install(ctx):
    c = ctx["cluster"]
    c.apply({"apiVersion": "kubeadp.io/v1alpha1", "kind": "Team",
             "metadata": {"name": TEAM, "namespace": ctx["ns"]},
             "spec": {"a2a": {"enabled": True}}})
    c.create_project(PROJECT, ctx["ns"], {})
    for role in ("quiet", "moved"):
        a = "lr-%s-%s" % (ctx["engine"], role)
        c.create_agent(a, ctx["ns"], agent_spec(ctx["engine"], ctx["ns"]))
        c.wait_agent_ready(a, ctx["ns"])
        ctx[role + "_agent"] = a
    aq = ctx["quiet_agent"]
    ctx["agent"] = aq                       # the pod readings target the quiet agent
    ctx["job"] = "lr-allday-%s" % ctx["engine"]
    jspec = job_spec(aq, "scenario:j1_turnwrite first turn sets %s" % RECALL_MARK)
    jspec["hindsight"] = {"enabled": True, "query": RECALL_MARK}   # recall is the job's query
    c.create_job(ctx["job"], ctx["ns"], jspec, agent=aq, wait_terminal=False)
    code, _b = _restcall(ctx["rest"], "POST",
                         "/api/v1/namespaces/%s/agentsessions" % ctx["ns"],
                         {"name": ctx["session"], "agentName": aq, "project": PROJECT,
                          "model": MODEL, "spec": {"acceptTerms": True, "access": {"roles": ["jobs"]}}})
    if not (200 <= code < 300):
        raise RuntimeError("session create returned %s" % code)
    _restcall(ctx["rest"], "POST",
              "/api/v1/namespaces/%s/agentsessions/%s/message" % (ctx["ns"], ctx["session"]),
              {"text": "first turn: the plan is %s" % RECALL_MARK})
    c.apply(cronjob_manifest(aq, ctx["ns"]))


def _tick(ctx, m):
    c, ns = ctx["cluster"], ctx["ns"]
    if m < DAY:
        c.create_job("lr-short-%d-%s" % (m, ctx["engine"]), ns,
                     job_spec(ctx["quiet_agent"], "scenario:j1_discard tick %d" % m),
                     agent=ctx["quiet_agent"], wait_terminal=False)
    if m and m % FIVE == 0:
        _exec(c, ns, ctx["quiet_agent"],
              "cd /workspace/%s && echo %d > lr.txt && git add . && git -c user.e=lr@lr -c user.n=lr commit -qm t%d" % (PROJECT, m, m))
    if m and m % QUARTER == 0:
        _restcall(ctx["rest"], "POST",
                  "/api/v1/namespaces/%s/agentsessions/%s/message" % (ns, ctx["session"]),
                  {"text": "turn %d" % m})
    if m and m % (DAY // 20) == 0:
        # compact the all-day job's conversation, idle between turns, then continue it
        _restcall(ctx["rest"], "POST", "/api/v1/namespaces/%s/jobs/%s/compact" % (ns, ctx["job"]))
        c.create_job(ctx["job"], ns,
                     job_spec(ctx["quiet_agent"], "scenario:j1_turnwrite continue with %s" % RECALL_MARK),
                     agent=ctx["quiet_agent"], wait_terminal=False)
    if m and m % HOUR == 0:
        for sel in (ctx["moved_agent"], "controller", "server"):
            if sel == ctx["moved_agent"]:
                lab, podns = "%s=%s" % (AGENT_LABEL, sel), ns
            else:
                lab, podns = "%s,%s=%s" % (PROD, COMPONENT, sel), "kubeadp-system"
            c._run("kubectl", "delete", "pod", "-n", podns, "-l", lab,
                   "--wait=false", allow_fail=True)


def _record(fh, row):
    fh.write((json.dumps(row) + "\n").encode("utf-8"))


def _sampler(ns, engines, sim_minutes, pace, cluster=None, rest=None):
    if cluster is None:
        import truth
        cluster = truth.Cluster()
    if rest is None:
        from rest import make_real_rest
        rest = make_real_rest()
    build = build_id(rest)
    fh = open(samples_path(ns), "ab")
    ctxs = []
    try:
        _record(fh, {"t": 0, "engine": "", "signal": "start", "value": build,
                     "raw": {"ns": ns, "created_target": min(sim_minutes, DAY)}})
        for engine in engines:
            ctx = {"ns": ns, "engine": engine, "session": "lr-session-%s" % engine,
                   "viewer": str(samples_dir(ns) / ("viewer-%s.jsonl" % engine)),
                   "cluster": cluster, "rest": rest, "agent": None}
            ctx["viewer_handle"] = open(ctx["viewer"], "ab")
            ctxs.append(ctx)
            _install(ctx)
        for m in range(sim_minutes + 1):
            for ctx in ctxs:
                for sig, fn in READINGS.items():
                    if m % CADENCE.get(sig, 1):
                        continue
                    try:
                        value, err = fn(ctx)
                    except Exception as e:
                        value, err = None, str(e)
                    _record(fh, {"t": m, "engine": ctx["engine"], "signal": sig,
                                 "value": value, "raw": (err or "")[:200]})
                _tick(ctx, m)
            if pace:
                time.sleep(pace)
    finally:
        for ctx in ctxs:
            ctx.get("viewer_handle").close()
        fh.close()


def start(ns, minutes=30, engines=ENGINES, cluster=None, rest=None):
    # the day is always 1440 simulated minutes; --minutes N sets the pace so
    # the whole day runs in N wall minutes. The sampler runs in the foreground.
    pace = max(0.0, minutes * 60.0 / DAY)
    pid = samples_dir(ns) / "sampler.pid"
    pid.write_text(str(os.getpid()))
    try:
        _sampler(ns, engines, DAY, pace, cluster, rest)
    finally:
        if pid.exists():
            pid.unlink()
    return pid


def status(ns, rows=40):
    path = samples_path(ns)
    lines = path.read_text().splitlines() if path.exists() else []
    for line in lines[-rows:]:
        print(line)


def stop(ns):
    import signal as _sig
    pid = samples_dir(ns) / "sampler.pid"
    if pid.exists():
        try:
            _sig.kill(int(pid.read_text()), _sig.SIGTERM)
        except Exception:
            pass


def main(argv=None):
    import argparse
    p = argparse.ArgumentParser(prog="longrun")
    p.add_argument("cmd", choices=("start", "status", "stop"))
    p.add_argument("--namespace", default=os.environ.get("KUBEADP_NAMESPACE", "default"))
    p.add_argument("--minutes", type=int, default=30)
    p.add_argument("--rows", type=int, default=40)
    a = p.parse_args(argv)
    if a.cmd == "start":
        start(a.namespace, a.minutes)
    elif a.cmd == "status":
        status(a.namespace, a.rows)
    else:
        stop(a.namespace)


if __name__ == "__main__":
    main()
