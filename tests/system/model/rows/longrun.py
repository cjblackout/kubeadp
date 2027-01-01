# Copyright Contributors to the kubeadp project
"""The `long run` area: eleven signals of one shared day-long installation.

The lines are not eleven programs.  For one engine there is ONE installation
-- the agent and its jobs, its sessions, its schedule, its repository -- and
each line watches one signal of that day.  A TABLE maps each line to the
signal it watches and the rule that judges it; a generator registers one thin
scenario per line (a generator, not one function per case), and they all run
the same shared body: start the installation, collect the per-minute table,
and run the single evaluation.

What only a running cluster can prove -- the real collection of a day -- is
written in ``runner/longrun.py`` and marked there.  Offline there is no day
to sample, so the table comes back empty and the evaluation says "not enough
samples", which is what makes each case fail against a product that stands
still.
"""

import contract as c
import longrun as lr

# line -> (signal, rule, tolerance, note).  The note says what the real
# collection watches -- the measurement only a live installation can give.
_TABLE = {
    "an agent works a day without a restart and its memory returns to the first level after every quiet time":
        ("agent_memory_mb", "flat", 128,
         "the working-set size of the agent server pod, and its restart "
         "count which must stay zero"),
    "a thousand jobs one after another on one agent leave no process, folder, database row or open file behind":
        ("agent_resource_count", "no-leak", 4,
         "the agent's processes, worktree folders, session rows and open "
         "files, before and after a thousand jobs"),
    "a job that runs all day keeps its conversation, log and files":
        ("job_intact", "intact", 0,
         "the all-day job still has its conversation, its log and its "
         "files at the end"),
    "a session with a message every quarter of an hour answers as fast at the end of the day as at its start":
        ("session_latency_ms", "flat", 50,
         "the round-trip time of a message on the long-lived session, "
         "sampled all day"),
    "a conversation that was compacted 20 times still knows its first task":
        ("first_task_recall", "recall", 0,
         "a question about the first task of a session compacted 20 "
         "times, answered correctly"),
    "tokens, certificates and sign-ins are renewed again and again without a failed request":
        ("renewal_failed_requests", "zero", 0,
         "the requests that failed while tokens, certificates and sign-ins "
         "renewed"),
    "a schedule of every five minutes misses no run in a day and starts none twice":
        ("cron_runs", "cadence", 0,
         "the runs of a cronjob with a five-minute schedule, as a count"),
    "a viewer that stays connected all day gets every line once":
        ("viewer_lines", "no-dupes", 0,
         "the lines a live log viewer receives, as a count (each once)"),
    "a repository that changes every five minutes stays in sync and its store stays small":
        ("repo_store_bytes", "no-leak", 64 * 1024 * 1024,
         "the size of the repo-sync object store while the repository "
         "changes every five minutes"),
    "logs, history and database stay within their limits and the oldest entries go first":
        ("log_db_size", "within", 0,
         "the size of the logs, history and database against their "
         "retention limit"),
    "pods that are replaced every hour lose no run":
        ("runs_completed", "flat", 0,
         "the number of completed runs, which must never drop when pods "
         "are replaced hourly"),
}

# The "within" rule needs a limit.  These are the retention ceilings the day
# must stay under (the session-data PVC default, 1 Gi): starting values to
# calibrate on the first real run (RULE 8: written values win over generated).
_LIMITS = {
    "log_db_size": 1 * 1024 ** 3,
}


def _run(world, line, signal, rule, tol, note, engine=None):
    ctx = world.ctx
    env = ctx.env
    eng = engine or world.settings.get("engine") or "opencode"
    name = lr.start(env, eng)
    try:
        samples = lr.collect(env, signal, name, minutes=lr.SHORT_MINUTES)
        ok, detail = lr.evaluate(rule, samples, tolerance=tol,
                                 limit=_LIMITS.get(signal))
    finally:
        lr.stop(env, name)
    ctx.assert_true("longrun." + signal, ok,
                    "%s: %s (watched: %s)" % (rule, detail, note))
    ctx.prove("scenario", line, "ok" if ok else detail, "ok")


def _make(line):
    signal, rule, tol, note = _TABLE[line]

    def _case(world, engine=None, **_):
        _run(world, line, signal, rule, tol, note, engine)

    _case.__name__ = "longrun_case"
    return _case


for _line in _TABLE:
    c.scenario("long run: " + _line)(_make(_line))
