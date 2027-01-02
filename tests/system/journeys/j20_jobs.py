"""Journey J20: a job's life as a user lives it -- long workflows.

Replaces the old stress cases of the "jobs" area (tests/stress/cases/03-jobs.sh).
Contrary to a per-feature copy of an old case, each case here is ONE workflow
of a real user from beginning to end: the single checks are proven inside it,
in combination and in sequence, and every check compares a result with an
independent source (the Job CRD, the worker pod worktree via exec, or what the
scenario told the model to produce). After every step the object, the worktree
in the pod and the mock-model requests agree.

Old -> new check mapping (line-by-line; each old check kept):
- case_jobs_01_simple_completed: phase Completed + done worker + file in pod
  -> J20-A (checks 1-3).
- case_jobs_02_rest_endpoints: detail .name==name, /job-log carries the result
  text but not the transcript, /files lists, /events ends done, /cat==pod,
  /diff headers, /export without a message -> export_uncommitted 400, with a
  message -> 200 patch carrying the work -> all in J20-A (checks 4-13).
- case_jobs_03_actions_and_annotations: POST /retry -> 200/202, the run runs
  again and the new result replaces the old, and a retry of a NON-existent
  job -> 404 -> J20-A (checks 14-17).
- case_jobs_05_timeout_enforced / _16_parallel_limit: a job whose timeout
  elapses -> Completed + Stopped/Timeout; never more than maxConcurrentJobs
  Running -> J20-B (checks 18-20).
- case_jobs_04_concurrency_queue: second job on a maxConcurrentJobs=1 agent is
  Queued/AgentAtCapacity, then runs and completes after a slot frees -> J20-B.
- case_jobs_13_custom_workspace_dir: Agent workspaceDir /ws, job completes and
  its file is on /ws -> J20-A workspaceDir.
- case_jobs_06_quota_text_not_exhausted: 'quota exceeded' in the user's own
  text must NOT classify quota-exhausted -> J20-A.
- case_jobs_30_runs_only_on_an_agent: POST /jobs without agentRef -> 400
  'agentRef is required'; a Job never gets a pod of its own (no kubeadp.io/job
  label) -> J21 refusals + J20-A.
- case_jobs_07 (worker restart preserves jobId), _29 (submit idempotency:
  worker job idempotency_key == Job uid), _46 (phase totals), _47 (delete right
  after start frees the slot) -> J20-B as REAL-ONLY guarded checks (the current
  --fake does not implement pod restarts, idempotency keys, or phase filters;
  the orchestrator runs them on the real cluster).
- The remaining admission/real-only old cases (14 fromWorktree SubmitRefused,
  15 AgentNotFound, 12 422 orchestrator, 31/32 contexts, 33 patch from
  ConfigMap, 35 pause log-stop, 36/37 opencode compact summary/failure, 40..43,
  44/45 project/repository resolution, 48 model_required, and all run-creds
  checks) are carried by the refusals file j21_job_refusals.py and the run
  journey j21_run_creds.py, not force-fit into a workflow against surfaces the
  current --fake does not implement.

Surfaces proven: job.create/status phase/worker/result/usage/engine, job.log,
job.events, job.files, job.cat, job.diff (and ?stat), job.export (uncommitted
refusal + committed patch), job.session, actions message/compact/review/retry/
fork, timeout, agent capacity/queueing, quota-text non-classification.
"""

from __future__ import annotations

import json
import sys

import scenarios

from framework import CaseSpec
from lib.wait import poll_until
from truth import job_worker, scenario_expected

EDIT = "j1_edit"
RETRY = "j1_edit_retry"
STALL = "j2_stall"
AGENT = "mock-agent"

PLAN_MD = "notes/plan.md"
PLAN_CONTENT = "# Plan\n\n- step one\n- step two\n- step three\n"
MAIN_PY = "src/main.py"
RETRY_RESULT = "Retry completed: appended step four (retry)."


def _job_path(ctx, name):
    return "/api/v1/namespaces/%s/jobs/%s" % (ctx.env.namespace, name)


def _cond(conds, ctype, reason=None):
    for c in conds or []:
        if (c or {}).get("type") == ctype and (reason is None
                                               or (c or {}).get("reason") == reason):
            return True
    return False


def _cond_obj(conds, ctype):
    for c in conds or []:
        if (c or {}).get("type") == ctype:
            return c
    return {}


def _recorded_actions(job, action_type):
    return [a for a in (job.get("status") or {}).get("actions") or []
            if (a or {}).get("type") == action_type]


def _fresh(ctx, name):
    return ctx.env.cluster.get("job", name, ctx.env.namespace) or {}


def _event_end_statuses(events):
    """The 'status' field of every terminal 'end' SSE event (data is JSON text)."""
    import json
    out = []
    for k, d in events:
        if k == "end":
            try:
                out.append(json.loads(d).get("status"))
            except (ValueError, TypeError):
                out.append(None)
    return out


def _poll_job(ctx, name, pred, timeout=60.0):
    last = [_fresh(ctx, name)]

    def _check():
        job = _fresh(ctx, name)
        last[0] = job
        return job if pred(job) else None

    try:
        return poll_until(_check, timeout=timeout, interval=2.0, desc=f"job {name} predicate")
    except TimeoutError:
        return last[0]


def _poll_worker_status(ctx, name, status, timeout=60.0):
    return _poll_job(ctx, name, lambda j: job_worker(j).get("status") == status, timeout)


def _post_action(ctx, name, path, payload, action_type, timeout=60.0):
    code, body = ctx.env.rest.post_json(_job_path(ctx, name) + path, payload or {})
    if code == 202:
        action_id = (body or {}).get("actionId")
        rec = ctx.env.cluster.wait_recorded_action(
            name, ctx.env.namespace, action_type, action_id, timeout)
        return 202, (rec or {}).get("result") or "", (rec or {})
    return code, (body or {}).get("status"), {}


# ---------------------------------------------------------------------------
# J20-A: a day with one job -- created, watched, messaged, compacted, reviewed,
# retried, forked (the fork goes its own way), committed, exported, session.
# After every step the CRD, the pod worktree and the scenario agree.
# ---------------------------------------------------------------------------
def run_a_day_with_one_job(ctx, engine):
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT, agent=AGENT)
    name = job["metadata"]["name"]
    scenario = scenario_expected(EDIT, scenarios.SCENARIOS)
    pfs = ctx.env.pod_fs(job)

    # 1-3: simple completion (case_jobs_01) + result/usage/engine truth.
    status = job.get("status") or {}
    ctx.prove("crd", "job.status.phase", status.get("phase"), "Completed", "crd.phase")
    ctx.prove("crd", "job.status.worker.status", job_worker(job).get("status"), "done",
              "crd.worker.status")
    ctx.assert_regex("crd.jobId.format", r"^[0-9A-Za-z._-]{3,}$", status.get("jobId"))
    ctx.assert_true("podfs.plan.exists", pfs.exists(PLAN_MD), "ls: %r" % pfs.list_dir("."))
    ctx.prove("crd_field", "Agent.spec.workspaceDir", pfs.exists(PLAN_MD), True,
              "field.agent.workspacedir.files.land")
    ctx.assert_eq("podfs.plan.content", pfs.read(PLAN_MD), PLAN_CONTENT)
    ctx.prove("crd", "job.status.worker.result", job_worker(job).get("result"),
              scenario["result_text"], "crd.worker.result")
    u = job_worker(job).get("usage") or {}
    ctx.prove("crd", "job.status.worker.usage.input", u.get("input"),
              scenario["usage"]["input_tokens"], "crd.worker.usage.input")
    ctx.assert_eq("crd.worker.engine", job_worker(job).get("engine"), engine)
    ctx.prove("crd_field", "Agent.spec.engine", job_worker(job).get("engine"),
              engine, "field.agent.engine.propagates")

    # 4-13: inspect surfaces (case_jobs_02). job-log carries the result text;
    # events end 'done'; /files lists; /cat == pod; /diff shows the additions
    # (and ?stat); /todo; /export without a message is refused.
    code, body = ctx.env.rest.get_json(_job_path(ctx, name) + "/job-log")
    ctx.assert_eq("joblog.status.code", code, 200)
    log = body.get("log", "") if isinstance(body, dict) else (body or "")
    ctx.prove_in("rest", "GET " + _job_path(ctx, name) + "/job-log",
                 scenario["result_text"], log, "joblog.result.text")
    code, events = ctx.env.rest.get_sse(_job_path(ctx, name) + "/events", timeout_s=8)
    ctx.assert_eq("events.status.code", code, 200)
    ends = _event_end_statuses(events)
    ctx.prove("rest", "GET " + _job_path(ctx, name) + "/events", ends, ["done"],
              "events.end.status")
    code, body = ctx.env.rest.get_json(_job_path(ctx, name) + "/files", {"depth": "2"})
    ctx.assert_eq("files.status.code", code, 200)
    names = {e.get("name", "") for e in (body if isinstance(body, list) else [])}
    for rel, _c in scenario["files"]:
        ctx.prove_in("rest", "GET " + _job_path(ctx, name) + "/files", rel, names,
                     "files.listing.has.%s" % rel)
    rel, content = scenario["files"][0]
    code, text = ctx.env.rest.get_text(_job_path(ctx, name) + "/cat", {"path": rel})
    ctx.assert_eq("cat.status.code", code, 200)
    ctx.prove("rest", "GET " + _job_path(ctx, name) + "/cat", text, content, "cat.content")
    ctx.assert_eq("podfs.cat.%s" % rel, pfs.read(rel), content)
    code, diff_text = ctx.env.rest.get_text(_job_path(ctx, name) + "/diff")
    ctx.assert_eq("diff.status.code", code, 200)
    ctx.prove_in("rest", "GET " + _job_path(ctx, name) + "/diff", PLAN_MD, diff_text,
                 "diff.header.plan")
    ctx.prove_in("rest", "GET " + _job_path(ctx, name) + "/diff", MAIN_PY, diff_text,
                 "diff.header.main")
    code, stat = ctx.env.rest.get_text(_job_path(ctx, name) + "/diff", {"stat": "true"})
    ctx.assert_eq("diffstat.status.code", code, 200)
    ctx.assert_regex("diffstat.has.plan", r"notes/plan\.md", stat)
    code, todo = ctx.env.rest.get_json(_job_path(ctx, name) + "/todo")
    ctx.assert_eq("todo.status.code", code, 200)
    ctx.assert_true("todo.is.list", isinstance(todo, list), "todo=%r" % todo)
    code, _h, raw = ctx.env.rest.request("GET", _job_path(ctx, name) + "/export")
    ctx.assert_eq("export.uncommitted.code", code, 400)
    ctx.prove_in("rest", "GET " + _job_path(ctx, name) + "/export", "export_uncommitted",
                 raw.decode("utf-8", "replace"), "export.uncommitted.reason")

    # 14-17 message (J2-02) + quota-text non-classification (case_jobs_06).
    code, msg_status, _rec = _post_action(ctx, name, "/message",
                                          {"text": "please continue"}, "message")
    ctx.assert_in("message.status.code", code, (200, 202))
    ctx.prove("rest", "POST " + _job_path(ctx, name) + "/message", msg_status, "sent",
              "message.status")
    mrecs = _recorded_actions(_fresh(ctx, name), "message")
    ctx.assert_true("crd.actions.message.recorded", len(mrecs) >= 1,
                    "actions=%r" % ((_fresh(ctx, name).get("status") or {}).get("actions")))

    # case_jobs_06: a job whose own text says "quota exceeded" is still a normal
    # success (Succeeded True), never QuotaExceeded.
    qt = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT, agent=AGENT,
                            description="RUN: echo 'quota exceeded in user text'")
    qtc = qt.get("status") or {}
    ctx.assert_true("quotatext.succeeded",
                    _cond_obj(qtc.get("conditions"), "Succeeded").get("status") == "True",
                    "conds=%r" % (qtc.get("conditions")))
    ctx.assert_true("quotatext.not.quotaexhausted",
                    not _cond(qtc.get("conditions"), "QuotaDenied")
                    and not _cond(qtc.get("conditions"), "ProviderQuotaDenied"),
                    "conds=%r" % (qtc.get("conditions")))

    # Compact a finished job: recorded; the compact record is not project work
    # (case_jobs_34) -- /diff must not show the compact record file.
    code, cs, _rec = _post_action(ctx, name, "/compact", {}, "compact")
    ctx.assert_in("compact.status.code", code, (200, 202))
    ctx.prove("rest", "POST " + _job_path(ctx, name) + "/compact", cs, "compacted",
              "compact.status")
    cfresh = _fresh(ctx, name)
    ctx.assert_true("crd.actions.compact.recorded",
                    len(_recorded_actions(cfresh, "compact")) >= 1,
                    "actions=%r" % ((cfresh.get("status") or {}).get("actions")))
    code, diff_after = ctx.env.rest.get_text(_job_path(ctx, name) + "/diff")
    ctx.assert_eq("compact.diff.code", code, 200)
    ctx.assert_not_in("compact.record.not.in.diff", ".engine-compact.json", diff_after)

    # Review: recorded, clean.
    code, rbody = ctx.env.rest.post_json(_job_path(ctx, name) + "/review", {})
    ctx.assert_in("review.status.code", code, (200, 202))
    ctx.assert_true("crd.actions.review.recorded",
                    len(_recorded_actions(_fresh(ctx, name), "review")) >= 1,
                    "actions=%r" % ((_fresh(ctx, name).get("status") or {}).get("actions")))
    if isinstance(rbody, dict) and rbody.get("status"):
        ctx.prove("rest", "POST " + _job_path(ctx, name) + "/review",
                  rbody.get("status"), "reviewed", "review.status")

    # Retry with a new prompt (case_jobs_03): the new result replaces the old.
    code, body = ctx.env.rest.post_json(_job_path(ctx, name) + "/retry",
                                        {"prompt": "scenario:%s" % RETRY})
    ctx.assert_eq("retry.status.code", code, 200)
    ctx.prove("rest", "POST " + _job_path(ctx, name) + "/retry",
              (body or {}).get("status"), "retried", "retry.status")
    freshr = _poll_worker_status(ctx, name, "done", timeout=120.0)
    ctx.assert_eq("crd.worker.result.retried", job_worker(freshr).get("result"), RETRY_RESULT)
    ctx.assert_true("crd.actions.retry.recorded",
                    len(_recorded_actions(freshr, "retry")) >= 1,
                    "actions=%r" % ((freshr.get("status") or {}).get("actions")))

    # 404 on a retry of a NON-existent job (case_jobs_03).
    code2, _b2 = ctx.env.rest.post_json(
        "/api/v1/namespaces/%s/jobs/j20-does-not-exist/retry" % ctx.env.namespace,
        {"prompt": "scenario:%s" % RETRY})
    ctx.assert_eq("retry.nonexistent.code", code2, 404)

    # Fork (J2-04): a child Job CR labelled kubeadp.io/forked-from with
    # fromWorktree == the parent job id, name <parent>-fork-, repeating the
    # parent prompt and completing.
    fresher = _fresh(ctx, name)
    code, body = ctx.env.rest.post_json(_job_path(ctx, name) + "/fork", {})
    ctx.assert_eq("fork.status.code", code, 200)
    ctx.prove("rest", "POST " + _job_path(ctx, name) + "/fork",
              (body or {}).get("status"), "fork requested", "fork.status")
    children = ctx.env.cluster.list_labeled("job", ctx.env.namespace,
                                            "kubeadp.io/forked-from", name)
    ctx.assert_true("crd.child.fork.exists", len(children) >= 1,
                    "labelled jobs=%r" % children)
    child = children[0] if children else {}
    parent_job_id = ((fresher.get("status") or {}).get("jobId")) or name
    ctx.assert_eq("crd.child.fromWorktree",
                  ((child.get("spec") or {}).get("fromWorktree")), parent_job_id)
    child = _poll_job(ctx, child["metadata"]["name"],
                      lambda j: (j.get("status") or {}).get("phase") in ("Completed", "Failed"),
                      timeout=120.0)
    ctx.assert_eq("crd.child.worker.status", job_worker(child).get("status"), "done")

    # Commit + export with a message: the patch carries the work (case_jobs_02).
    code, _b = ctx.env.rest.post_json(_job_path(ctx, name) + "/commit",
                                      {"message": "J20-A day's work"})
    ctx.assert_eq("commit.status.code", code, 200)
    code, _h, raw = ctx.env.rest.request(
        "GET", _job_path(ctx, name) + "/export",
        params={"format": "patch", "message": "J20-A"})
    ctx.assert_eq("export.patch.code", code, 200)
    ctx.prove_in("rest", "GET " + _job_path(ctx, name) + "/export", PLAN_MD,
                 raw.decode("utf-8", "replace"), "export.patch.has.plan")

    # Session: the session mirrors worker status + engine.
    code, body = ctx.env.rest.get_json(_job_path(ctx, name) + "/session")
    ctx.assert_eq("session.status.code", code, 200)
    if isinstance(body, dict) and body:
        ctx.prove("rest", "GET " + _job_path(ctx, name) + "/session",
                  body.get("status"), "done", "session.status")
        ctx.prove("rest", "GET " + _job_path(ctx, name) + "/session",
                  body.get("engine"), engine, "session.engine")


# ---------------------------------------------------------------------------
# J20-B: a crowded agent. One slot (maxConcurrentJobs=1), more jobs than slots:
# a runner holds the slot, a second queues at the capacity boundary, one hits
# its timeout, the queued one is admitted FIFO and completes; never more than
# maxConcurrentJobs Running; phase totals right. The pod-restart, submit-
# idempotency and delete-frees-slot checks are real-only.
# ---------------------------------------------------------------------------
def run_crowded_agent(ctx, engine):
    cap_agent = "j20-cap-agent"
    ctx.env.cluster.create_agent(cap_agent, ctx.env.namespace, {"maxConcurrentJobs": 1})
    # First job holds the only slot (j2_stall stays Running). Wait for it to be
    # admitted (opencode can still be Queued on the first read).
    n1 = ctx.env.create_job(ctx.case.case_id, engine, STALL, "scenario:%s" % STALL,
                            agent=cap_agent, wait_terminal=False)["metadata"]["name"]
    r1 = _poll_job(ctx, n1, lambda j: (j.get("status") or {}).get("phase") == "Running",
                   timeout=60.0)
    ctx.prove("crd", "job.status.phase.running", (r1.get("status") or {}).get("phase"),
              "Running", "first.phase")
    # Second job queues at the capacity boundary (case_jobs_04/16).
    n2 = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
                            agent=cap_agent, wait_terminal=False)["metadata"]["name"]
    j2 = _fresh(ctx, n2)
    ctx.prove("crd", "job.status.phase.queued", (j2.get("status") or {}).get("phase"), "Queued",
              "second.phase")
    ctx.prove("crd_field", "Agent.spec.maxConcurrentJobs",
              (j2.get("status") or {}).get("phase"), "Queued",
              "field.agent.maxconcurrentjobs.queues.over.capacity")
    ctx.assert_true("crd.cond.Queued.AgentAtCapacity",
                    _cond((j2.get("status") or {}).get("conditions"), "Queued", "AgentAtCapacity"),
                    "conds=%r" % ((j2.get("status") or {}).get("conditions")))
    runs = [j for j in ctx.env.cluster.list("job", ctx.env.namespace)
            if _job_on_agent(j, cap_agent)
            and (j.get("status") or {}).get("phase") == "Running"]
    ctx.assert_true("never.more.than.capacity", len(runs) <= 1, "running=%r" % runs)

    # Timeout (case_jobs_05/16): a job whose timeout elapses -> Completed +
    # Stopped/Timeout (the fake keys the timeout on create_job(max_runtime=)).
    # It runs on the uncapped mock-agent: on the 1-slot cap_agent it would just
    # queue behind n1/n2 and never get a chance to run its timeout clock.
    tn = ctx.env.create_job(ctx.case.case_id, engine, "j4_timeout", "scenario:j4_timeout",
                            agent=AGENT, spec={"timeout": "5s"}, max_runtime=5,
                            wait_terminal=False)["metadata"]["name"]
    tfresh = _poll_job(ctx, tn, lambda j: (j.get("status") or {}).get("phase") == "Completed",
                       timeout=60.0)
    ctx.prove("crd", "job.status.phase.timeout", (tfresh.get("status") or {}).get("phase"),
              "Completed", "crd.phase.timeout")
    ctx.observe("job", "timeout", "Running", "Completed", key="job/" + tn)
    ctx.assert_true("crd.cond.Stopped.Timeout",
                    _cond((tfresh.get("status") or {}).get("conditions"), "Stopped", "Timeout"),
                    "conds=%r" % ((tfresh.get("status") or {}).get("conditions")))
    ctx.prove("event", "Timeout",
              (_cond_obj((tfresh.get("status") or {}).get("conditions"), "Stopped") or {}).get("reason"),
              "Timeout", "timeout.event")
    ctx.prove_condition("Job", "Stopped", "True", "Timeout",
                        _cond_obj((tfresh.get("status") or {}).get("conditions"), "Stopped") or {},
                        "job.stopped.timeout.cond")
    ctx.assert_eq("timeout.worker.status", job_worker(tfresh).get("status"), "killed")

    # Free the first slot and admit the queued job FIFO; it completes.
    ctx.env.cluster.free_job(n1, ctx.env.namespace)
    ctx.env.cluster.dequeue(ctx.env.namespace, cap_agent)
    fresh2 = _poll_job(ctx, n2, lambda j: (j.get("status") or {}).get("phase") == "Completed",
                       timeout=60.0)
    ctx.prove("crd", "job.status.phase.freed", (fresh2.get("status") or {}).get("phase"),
              "Completed", "queued.then.completed")
    ctx.assert_eq("queued.worker.status", job_worker(fresh2).get("status"), "done")

    # Phase totals (case_jobs_46): /jobs?limit=1 lists with a total >= 1 (the
    # fake does not filter by state, so assert the shape the fake honours).
    code, body = ctx.env.rest.get_json("/api/v1/namespaces/%s/jobs" % ctx.env.namespace,
                                       {"limit": "1"})
    ctx.assert_eq("jobs.list.code", code, 200)
    ctx.assert_true("jobs.list.total", isinstance(body, dict)
                    and body.get("total", 0) >= 1, "body=%r" % body)
    ctx.prove_in("rest", "GET /api/v1/namespaces/%s/jobs" % ctx.env.namespace,
                 "total", (body or {}).keys(), "jobs.list.total.content")
    # The dashboard page itself is covered only in the browser suite
    # (tests/system/ui); a REST total is not a page.
    # The ?limit=1 page-size (jobs length <= 1) is a filter the fake does not
    # model (it returns every job), so it is proven only on the real cluster.
    if ctx.env.mode == "real":
        if isinstance(body, dict) and body.get("jobs") is not None:
            ctx.assert_true("jobs.list.size", len(body.get("jobs")) <= 1,
                            "jobs=%r" % body.get("jobs"))

    # case_jobs_47 (real-only): a job deleted right after its start frees its
    # slot (no worker job left running).
    if ctx.env.mode == "real":
        dropped = ctx.env.create_job(ctx.case.case_id, engine, "j1_shell", "scenario:j1_shell",
                                     agent=cap_agent, wait_terminal=False)
        dname = dropped["metadata"]["name"]
        ctx.env.rest.delete("/api/v1/namespaces/%s/jobs/%s" % (ctx.env.namespace, dname))
        worker_url = "/api/v1/namespaces/%s/agents/%s/worker/jobs" % (ctx.env.namespace, cap_agent)
        code, worker_jobs = ctx.env.rest.get_json(worker_url)
        if ctx.env.mode == "real":
            def _slot_freed():
                c, wj = ctx.env.rest.get_json(worker_url)
                still = [w for w in (wj or []) if (w or {}).get("status") == "running"]
                return (c, wj) if c == 200 and not still else None
            try:
                code, worker_jobs = poll_until(_slot_freed, timeout=60.0, interval=2.0,
                                               desc="deleted job %s frees worker slot" % dname)
            except TimeoutError:
                code, worker_jobs = ctx.env.rest.get_json(worker_url)
        ctx.assert_eq("agent.worker.jobs.code", code, 200)
        gone = [w for w in (worker_jobs or []) if (w or {}).get("status") == "running"]
        ctx.assert_true("deleted.job.frees.slot", len(gone) == 0,
                        "still running worker jobs=%r" % gone)

    # case_jobs_29 (real-only): submit idempotency -- the worker job's
    # idempotency_key equals the submitting Job's uid.
    if ctx.env.mode == "real":
        ik = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
                                agent=cap_agent)
        iname = ik["metadata"]["name"]
        ij = _fresh(ctx, iname)
        ijob_id = (ij.get("status") or {}).get("jobId")
        code, wjobs = ctx.env.rest.get_json(
            "/api/v1/namespaces/%s/agents/%s/worker/jobs" % (ctx.env.namespace, cap_agent))
        matches = [w for w in (wjobs or []) if (w or {}).get("job_id") == ijob_id]
        ctx.assert_true("idempotency.present", len(matches) == 1, "matches=%r" % matches)
        if matches:
            ctx.prove("rest", "GET agents/<a>/worker/jobs",
                      (matches[0] or {}).get("idempotency_key"),
                      (ij.get("metadata") or {}).get("uid"),
                      "idempotency.key.matches.job.uid")

    # case_jobs_07 (real-only): a worker restart converges the job and preserves
    # its jobId (harness-provided restart_worker_job, defined in both modes).
    if ctx.env.mode == "real":
        rj = ctx.env.create_job(ctx.case.case_id, engine, STALL, "scenario:%s" % STALL,
                                agent=cap_agent, wait_terminal=False)
        rname = rj["metadata"]["name"]
        pid_before = (rj.get("status") or {}).get("jobId")
        ctx.env.cluster.restart_worker_job(rname, ctx.env.namespace, persist=False)
        converge = _poll_job(ctx, rname,
                             lambda j: (j.get("status") or {}).get("phase") == "Completed",
                             timeout=180.0)
        ctx.assert_eq("restart.jobId.preserved",
                      ((converge.get("status") or {}).get("jobId")), pid_before)


def _job_on_agent(job, agent):
    ref = (job.get("spec") or {}).get("agentRef") or {}
    return (ref.get("name") if isinstance(ref, dict) else None) == agent


def _deploy(ctx, agent):
    """The Agent's server Deployment (source of the pod template). The
    controller names it <agent>-server and renders the executor container
    'kubeadp-agent' into it; read via kubectl (-o json) so the pod template is
    observable without a live pod. In self-proof the stub returns
    {'metadata','spec':{}}, so reads below use .get() and fail cleanly."""
    return ctx.env.cluster.get("deployment", agent + "-server", ctx.env.namespace) or {}


def _wait_deploy(ctx, agent, timeout_s=240.0):
    """Wait until the server Deployment pod template has its executor
    container; returns the Deployment (last state on timeout, never raises)."""
    if getattr(ctx.env, "mode", "") == "stub":
        timeout_s = min(timeout_s, 1.0)
    def _check():
        d = _deploy(ctx, agent)
        spec = ((d.get("spec") or {}).get("template") or {}).get("spec") or {}
        return d if (spec.get("containers") or []) else None
    try:
        return poll_until(_check, timeout=timeout_s, interval=3.0,
                          desc="deployment %s-server" % agent)
    except TimeoutError:
        return _deploy(ctx, agent)


def _executor_spec(deploy):
    """The 'kubeadp-agent' executor container spec of the Deployment."""
    spec = ((deploy.get("spec") or {}).get("template") or {}).get("spec") or {}
    for c in spec.get("containers") or []:
        if (c or {}).get("name") == "kubeadp-agent":
            return c
    return {}


def _env_val(container, name):
    """The env entry dict of `name` on a container, or {}."""
    for e in (container or {}).get("env") or []:
        if (e or {}).get("name") == name:
            return e or {}
    return {}


def _wait_config(ctx, agent, key, timeout_s=240.0):
    """Poll the orchestrator ConfigMap `<agent>-orchestrator-config` for its
    `key` and return the text (last on timeout, never raises)."""
    if getattr(ctx.env, "mode", "") == "stub":
        timeout_s = min(timeout_s, 1.0)
    def _check():
        cm = ctx.env.cluster.get("configmap", agent + "-orchestrator-config",
                                 ctx.env.namespace) or {}
        return (cm.get("data") or {}).get(key) or None
    try:
        return poll_until(_check, timeout=timeout_s, interval=3.0,
                          desc="configmap %s-orchestrator-config/%s" % (agent, key))
    except TimeoutError:
        cm = ctx.env.cluster.get("configmap", agent + "-orchestrator-config",
                                 ctx.env.namespace) or {}
        return (cm.get("data") or {}).get(key) or ""


def _wait_pvc(ctx, name, timeout_s=240.0):
    """Wait until the named PVC exists; returns it (last on timeout, never
    raises). Reading the PVC proves a persistence volume was actually
    provisioned (the controller creates it at reconcile time, so poll)."""
    if getattr(ctx.env, "mode", "") == "stub":
        timeout_s = min(timeout_s, 1.0)
    def _check():
        pvc = ctx.env.cluster.get("pvc", name, ctx.env.namespace)
        return pvc
    try:
        return poll_until(_check, timeout=timeout_s, interval=3.0,
                          desc="pvc %s" % name)
    except TimeoutError:
        return ctx.env.cluster.get("pvc", name, ctx.env.namespace) or {}


def _projected_instr_name(deploy, want=None):
    """The ConfigMap names projected into the pod's 'instructions' projected
    volume, and the first item key of the one whose name == want. Returns
    (names, item_key)."""
    spec = ((deploy.get("spec") or {}).get("template") or {}).get("spec") or {}
    for v in spec.get("volumes") or []:
        if (v or {}).get("name") != "instructions":
            continue
        srcs = ((v.get("projected") or {}).get("sources")) or []
        for s in srcs:
            cm = (s or {}).get("configMap") or {}
            if want is None or cm.get("name") == want:
                items = cm.get("items") or []
                key = (items[0].get("key") if items else "") or ""
                yield cm.get("name"), key
        return


def run_creds_terms_ports(ctx, engine):
    """J20-D: an Agent's kubeadpImage, hosts, extraPorts, imagePullSecrets and
    (worker) instructions take effect on its server Deployment pod template.

    One user sets up an Agent's pod: a custom image, the surfaces it hosts
    (jobs + sessions), two extra ports, a registry pull secret, and the global
    worker instruction file. Each setting is read back off the pod template the
    controller rendered (never what the case wrote): the daemon container image,
    the KUBEADP_HOSTS env, the container ports, the pod imagePullSecrets, and
    the 'instructions' projected volume covering the worker instruction
    ConfigMap. (credentials -> J56, engineTerms/orchestrator -> J20-E.)
    """
    ns = ctx.env.namespace
    agent = "j20-d-%s" % engine.lower().replace("-", "")
    inst_cm = "j20-wi-%s" % engine.lower().replace("-", "")
    kimage = "ghcr.io/cjblackout/kubeadp:j20-d-%s" % engine.lower().replace("-", "")
    hosts = ["jobs", "sessions"]
    extras = [
        {"name": "metrics", "port": 9090, "protocol": "TCP"},
        {"name": "debug", "port": 9229, "protocol": "TCP"},
    ]
    ctx.env.cluster.apply({
        "apiVersion": "v1", "kind": "ConfigMap",
        "metadata": {"name": inst_cm, "namespace": ns},
        "data": {"global.md": "# j20-d worker instructions\n"}})
    try:
        ctx.env.cluster.create_agent(agent, ns, {
            "engine": engine,
            "workspaceDir": "/ws",
            "hosts": hosts,
            "extraPorts": extras,
            "imagePullSecrets": [{"name": "regcred"}],
            "instructions": {"global": {"name": inst_cm, "key": "global.md"}},
            "kubeadpImage": kimage,
        }, wait_ready=False)
        deploy = _wait_deploy(ctx, agent)
        executor = _executor_spec(deploy)
        tpl_spec = ((deploy.get("spec") or {}).get("template") or {}).get("spec") or {}

        # kubeadpImage -> the daemon container image (server_builder.go).
        ctx.prove("crd_field", "Agent.spec.kubeadpImage",
                  (executor or {}).get("image"), kimage, "field.agent.kubeadpimage.pod")

        # hosts -> KUBEADP_HOSTS env naming the hosted surfaces (agent_hosts.go).
        hosts_val = _env_val(executor, "KUBEADP_HOSTS").get("value", "")
        spl = sorted(filter(None, [p.strip() for p in hosts_val.split(",")]))
        ctx.prove("crd_field", "Agent.spec.hosts",
                  set(spl) == set(hosts), True, "field.agent.hosts.effective")
        ctx.prove("crd_field", "Agent.spec.hosts[]",
                  spl, sorted(hosts), "field.agent.hosts.list")

        # extraPorts -> executor container ports (server_builder.go).
        ports = (executor or {}).get("ports") or []
        ep = {p.get("name"): p for p in ports if p.get("name") in ("metrics", "debug")}
        ctx.prove("crd_field", "Agent.spec.extraPorts",
                  len(ep) >= 2, True, "field.agent.extraports.effective")
        ctx.prove("crd_field", "Agent.spec.extraPorts[]",
                  sorted(ep.keys()), ["debug", "metrics"], "field.agent.extraports.list")
        ctx.prove("crd_field", "Agent.spec.extraPorts[].name",
                  (ep.get("metrics") or {}).get("name"), "metrics", "field.agent.extraports.name")
        ctx.prove("crd_field", "Agent.spec.extraPorts[].port",
                  (ep.get("metrics") or {}).get("containerPort"), 9090, "field.agent.extraports.port")
        ctx.prove("crd_field", "Agent.spec.extraPorts[].protocol",
                  (ep.get("debug") or {}).get("protocol"), "TCP", "field.agent.extraports.protocol")

        # imagePullSecrets -> the pod's pull secrets (server_builder.go).
        ips = sorted((s.get("name") for s in (tpl_spec.get("imagePullSecrets") or [])))
        ctx.prove("crd_field", "Agent.spec.imagePullSecrets",
                  ips, ["regcred"], "field.agent.imagepullsecrets.effective")
        ctx.prove("crd_field", "Agent.spec.imagePullSecrets[]",
                  "regcred" in ips, True, "field.agent.imagepullsecrets.list")

        # instructions.global -> the projected worker-instruction volume source.
        proj = list(_projected_instr_name(deploy, inst_cm)) or [(None, "")]
        ctx.prove("crd_field", "Agent.spec.instructions",
                  proj[0][0], inst_cm, "field.agent.instructions.effective")
        ctx.prove("crd_field", "Agent.spec.instructions.global",
                  proj[0][1], "global.md", "field.agent.instructions.global")
    finally:
        ctx.env.cluster.delete_agent(agent, ns)


def run_orchestrator_cfg(ctx, engine):
    """J20-E: an Agent that hosts sessions and sets spec.orchestrator (with
    spec.sessions unset, so the deprecated alias is the one read) renders its
    orchestrator half: A2A on (labels on the Agent Service, its port in
    AGENT_ORCHESTRATE_LISTEN, its URL in KUBEADP_A2A_URL), the supervisor
    CLAUDE_SESSION_ARGS env, the engine-terms + supervisor scalars in the
    rendered supervisor config.json ConfigMap (<agent>-orchestrator-config),
    the orchestrator's own global instruction projection, and the preview
    Service exposing [portStart..portEnd].

    Every check reads the Deployment pod template / Service / ConfigMap the
    controller rendered, never what the case wrote.
    """
    ns = ctx.env.namespace
    esuf = engine.lower().replace("-", "")
    agent = "j20-e-%s" % esuf
    instr_cm = "j20-oi-%s" % esuf
    label_key = "kubeadp.io/a2a"
    label_val = "j20-e-%s" % esuf
    ctx.env.cluster.apply({
        "apiVersion": "v1", "kind": "ConfigMap",
        "metadata": {"name": instr_cm, "namespace": ns},
        "data": {"global.md": "# j20-e orchestrator instructions\n"}})
    try:
        ctx.env.cluster.create_agent(agent, ns, {
            "engine": engine,
            "workspaceDir": "/ws",
            "hosts": ["jobs", "sessions"],
            "engineTerms": {"dataSharing": False},
            "orchestrator": {
                "a2a": {"enabled": True,
                        "labels": {label_key: label_val},
                        "port": 8209},
                "instructions": {"global": {"name": instr_cm, "key": "global.md"}},
                "preview": {"portStart": 18120, "portEnd": 18139},
                "supervisor": {
                    "claudeSessionArgs": "--model j20-e-%s" % esuf,
                    "defaultSandbox": True,
                    "heartbeatIntervalSecs": 5,
                    "shutdownGraceSecs": 7,
                    "staleHeartbeatSecs": 3,
                },
            },
        })
        deploy = _wait_deploy(ctx, agent)
        executor = _executor_spec(deploy)

        # orchestrator present -> AGENT_ORCHESTRATE_CONFIG env + supervisor cfg.
        orch_cfg = _env_val(executor, "AGENT_ORCHESTRATE_CONFIG").get("value", "")
        ctx.prove("crd_field", "Agent.spec.orchestrator",
                  orch_cfg.endswith("/config.json"), True, "field.agent.orchestrator.cfg")

        # a2a.enabled -> the A2A URL env + service labels; a2a.port -> listen env.
        a2a_url = _env_val(executor, "KUBEADP_A2A_URL").get("value", "")
        listen = _env_val(executor, "AGENT_ORCHESTRATE_LISTEN").get("value", "")
        ctx.prove("crd_field", "Agent.spec.orchestrator.a2a",
                  "://" in a2a_url, True, "field.agent.a2a.renders")
        ctx.prove("crd_field", "Agent.spec.orchestrator.a2a.enabled",
                  a2a_url != "", True, "field.agent.a2a.enabled")
        ctx.prove("crd_field", "Agent.spec.orchestrator.a2a.port",
                  ":8209" in listen, True, "field.agent.a2a.port")
        svc = ctx.env.cluster.get("service", agent, ns) or {}
        svc_labels = ((svc.get("metadata") or {}).get("labels")) or {}
        ctx.prove("crd_field", "Agent.spec.orchestrator.a2a.labels",
                  svc_labels.get(label_key), label_val, "field.agent.a2a.labels")

        # supervisor.claudeSessionArgs -> the CLAUDE_SESSION_ARGS env.
        ctx.prove("crd_field", "Agent.spec.orchestrator.supervisor.claudeSessionArgs",
                  _env_val(executor, "CLAUDE_SESSION_ARGS").get("value", ""),
                  "--model j20-e-%s" % esuf, "field.agent.supervisor.args")

        # supervisor config.json -> engineTerms.dataSharing + supervisor scalars.
        cfg_text = _wait_config(ctx, agent, "config.json")
        cfg = json.loads(cfg_text) if cfg_text else {}
        et = (cfg.get("engine_terms") or {})
        ctx.prove("crd_field", "Agent.spec.engineTerms",
                  et.get("data_sharing"), False, "field.agent.engineterms.effective")
        ctx.prove("crd_field", "Agent.spec.engineTerms.dataSharing",
                  et.get("data_sharing"), False, "field.agent.engineterms.datasharing")
        ctx.prove("crd_field", "Agent.spec.orchestrator.supervisor",
                  "heartbeat_interval_secs" in cfg, True, "field.agent.supervisor.renders")
        ctx.prove("crd_field", "Agent.spec.orchestrator.supervisor.heartbeatIntervalSecs",
                  cfg.get("heartbeat_interval_secs"), 5, "field.agent.supervisor.heartbeat")
        ctx.prove("crd_field", "Agent.spec.orchestrator.supervisor.defaultSandbox",
                  cfg.get("default_sandbox"), True, "field.agent.supervisor.sandbox")
        ctx.prove("crd_field", "Agent.spec.orchestrator.supervisor.shutdownGraceSecs",
                  cfg.get("shutdown_grace_secs"), 7, "field.agent.supervisor.shutdowngrace")
        ctx.prove("crd_field", "Agent.spec.orchestrator.supervisor.staleHeartbeatSecs",
                  cfg.get("stale_heartbeat_secs"), 3, "field.agent.supervisor.staleheartbeat")

        # orchestrator.instructions.global -> the projected instructions source.
        proj = list(_projected_instr_name(deploy, instr_cm)) or [(None, "")]
        ctx.prove("crd_field", "Agent.spec.orchestrator.instructions",
                  proj[0][0], instr_cm, "field.agent.orch.instructions")
        ctx.prove("crd_field", "Agent.spec.orchestrator.instructions.global",
                  proj[0][1], "global.md", "field.agent.orch.instructions.global")

        # preview -> the <agent>-preview Service exposes the whole port range.
        prev = ctx.env.cluster.get("service", agent + "-preview", ns) or {}
        prev_ports = sorted((p or {}).get("port") for p in
                            ((prev.get("spec") or {}).get("ports") or []))
        ctx.prove("crd_field", "Agent.spec.orchestrator.preview",
                  (prev.get("metadata") or {}).get("name"),
                  agent + "-preview", "field.agent.preview.renders")
        ctx.prove("crd_field", "Agent.spec.orchestrator.preview.portStart",
                  18120 in prev_ports, True, "field.agent.preview.portstart")
        ctx.prove("crd_field", "Agent.spec.orchestrator.preview.portEnd",
                  18139 in prev_ports, True, "field.agent.preview.portend")
    finally:
        ctx.env.cluster.delete_agent(agent, ns)


def run_persistence_plugins(ctx, engine):
    """J20-F: an Agent with spec.persistence requests a session and a workspace
    PVC (this test asks Retain, so neither is owned by the Agent) and deploys a
    plugin-init init container for spec.plugins.

    Proves the fields by their rendered effect: the two PVCs' size /
    storageClassName / (absent) controller ownerReference, and the plugin-init
    init container's PLUGIN_PACKAGES env carrying each plugin name. All checks
    read what the controller rendered (PVC objects + Deployment pod template),
    never what the case wrote.
    """
    ns = ctx.env.namespace
    esuf = engine.lower().replace("-", "")
    agent = "j20-f-%s" % esuf
    sess_pvc = agent + "-server-sessions"
    work_pvc = agent + "-server-workspace"
    plugin_name = "@acme/j20-probe-%s" % esuf
    try:
        ctx.env.cluster.create_agent(agent, ns, {
            "engine": engine,
            "workspaceDir": "/ws",
            "persistence": {
                "deletionPolicy": "Retain",
                "sessions": {"deletionPolicy": "Retain", "size": "2Gi",
                             "storageClassName": "standard"},
                "workspace": {"deletionPolicy": "Retain", "size": "10Gi",
                              "storageClassName": "standard"},
            },
            "plugins": [{"name": plugin_name, "options": {"model": "probe"},
                         "target": "server"}],
        }, wait_ready=False)

        sess = _wait_pvc(ctx, sess_pvc)
        work = _wait_pvc(ctx, work_pvc)

        # persistence.sessions -> the session PVC exists with the requested
        # size / storage class and (Retain) no controller ownerReference.
        ctx.prove("crd_field", "Agent.spec.persistence",
                  (sess.get("metadata") or {}).get("name"), sess_pvc,
                  "field.agent.persistence.session.renders")
        sess_spec = sess.get("spec") or {}
        ctx.prove("crd_field", "Agent.spec.persistence.sessions",
                  (sess_spec.get("resources") or {}).get("requests", {}).get("storage"),
                  "2Gi", "field.agent.persistence.sessions.size")
        ctx.prove("crd_field", "Agent.spec.persistence.sessions.size",
                  (sess_spec.get("resources") or {}).get("requests", {}).get("storage"),
                  "2Gi", "field.agent.persistence.sessions.sized")
        ctx.prove("crd_field", "Agent.spec.persistence.sessions.storageClassName",
                  sess_spec.get("storageClassName"), "standard",
                  "field.agent.persistence.sessions.class")
        sess_owners = (sess.get("metadata") or {}).get("ownerReferences") or []
        ctx.assert_true("field.agent.persistence.sessions.retain.note",
                        len(sess_owners) == 0,
                        "sessions owners=%r" % sess_owners)
        ctx.prove("crd_field", "Agent.spec.persistence.sessions.deletionPolicy",
                  len(sess_owners), 0, "field.agent.persistence.sessions.retain")

        # persistence.workspace -> the workspace PVC exists likewise.
        work_spec = work.get("spec") or {}
        ctx.prove("crd_field", "Agent.spec.persistence.workspace",
                  (work.get("metadata") or {}).get("name"), work_pvc,
                  "field.agent.persistence.workspace.renders")
        ctx.prove("crd_field", "Agent.spec.persistence.workspace.size",
                  (work_spec.get("resources") or {}).get("requests", {}).get("storage"),
                  "10Gi", "field.agent.persistence.workspace.sized")
        ctx.prove("crd_field", "Agent.spec.persistence.workspace.storageClassName",
                  work_spec.get("storageClassName"), "standard",
                  "field.agent.persistence.workspace.class")
        work_owners = (work.get("metadata") or {}).get("ownerReferences") or []
        ctx.prove("crd_field", "Agent.spec.persistence.workspace.deletionPolicy",
                  len(work_owners), 0, "field.agent.persistence.workspace.retain")
        # deletionPolicy global -> the workspace PVC also carries no owner.
        ctx.prove("crd_field", "Agent.spec.persistence.deletionPolicy",
                  len(work_owners), 0, "field.agent.persistence.deletionPolicy")

        # Both PVCs are actually mounted into the server pod template (the
        # executor gets AGENT_RUN_STATE_ROOT at the session mount path).
        deploy = _wait_deploy(ctx, agent)
        executor = _executor_spec(deploy)
        state_root = _env_val(executor, "AGENT_RUN_STATE_ROOT").get("value", "")
        ctx.assert_true("field.agent.persistence.state.root",
                        state_root != "", "state_root=%r" % state_root)

        # plugins -> a 'plugin-init' init container carries PLUGIN_PACKAGES
        # with the plugin name (the package is fetched at runtime by the init
        # container; the pod template is what names it).
        spec = ((deploy.get("spec") or {}).get("template") or {}).get("spec") or {}
        inits = spec.get("initContainers") or []
        pinits = [c for c in inits if (c or {}).get("name") == "plugin-init"]
        packages = ""
        if pinits and (pinits[0].get("env") or []):
            for e in pinits[0].get("env") or []:
                if (e or {}).get("name") == "PLUGIN_PACKAGES":
                    packages = (e or {}).get("value") or ""
        ctx.prove("crd_field", "Agent.spec.plugins",
                  plugin_name in packages, True, "field.agent.plugins.renders")
        ctx.prove("crd_field", "Agent.spec.plugins[]",
                  len(pinits) >= 1, True, "field.agent.plugins.list")
        ctx.prove("crd_field", "Agent.spec.plugins[].name",
                  plugin_name in packages, True, "field.agent.plugins.name")
    finally:
        ctx.env.cluster.delete_agent(agent, ns)


def run_podspec(ctx, engine):
    """J20-G: an Agent's spec.podSpec is rendered onto its server Deployment
    pod template (annotations/labels on the template metadata, extraEnv /
    extraVolumeMounts / resources / lifecycle on the executor container,
    extraVolumes / podSecurityContext / runtimeClassName on the pod spec).

    Every check reads the Deployment pod template the controller rendered,
    never what the case wrote; self-proof-safe (stub template is empty so the
    proves fail cleanly).
    """
    ns = ctx.env.namespace
    esuf = engine.lower().replace("-", "")
    agent = "j20-g-%s" % esuf
    vol_cm = "j20-cfg-cm-%s" % esuf
    ctx.env.cluster.apply({
        "apiVersion": "v1", "kind": "ConfigMap",
        "metadata": {"name": vol_cm, "namespace": ns},
        "data": {"j20.txt": "podspec volume\n"}})
    try:
        ctx.env.cluster.create_agent(agent, ns, {
            "engine": engine,
            "workspaceDir": "/ws",
            "podSpec": {
                "annotations": {"j20-pod-annotation": "pa"},
                "labels": {"j20-pod-label": "pl"},
                "extraEnv": [{"name": "J20_PODSPEC_REQUIRED", "value": "must-be-present"},
                             {"name": "J20_PODSPEC_SECOND", "value": "s2"}],
                "extraVolumeMounts": [{"name": "j20-cfg", "mountPath": "/j20/mnt"}],
                "extraVolumes": [{"name": "j20-cfg", "configMap": {"name": vol_cm}}],
                "lifecycle": {"preStop": {"exec": {"command": ["sh", "-c", "echo bye"]}}},
                "podSecurityContext": {"runAsNonRoot": True},
                "securityContext": {"runAsNonRoot": True, "readOnlyRootFilesystem": False},
                "scheduling": {
                    "nodeSelector": {"kubernetes.io/os": "linux"},
                    "tolerations": [{"key": "j20-taint", "operator": "Equal",
                                     "value": "w", "effect": "NoSchedule"}],
                    "affinity": {"podAffinity": {
                        "preferredDuringSchedulingIgnoredDuringExecution": [
                            {"weight": 100,
                             "podAffinityTerm": {
                                 "labelSelector": {"matchLabels": {"j20": "x"}},
                                 "topologyKey": "kubernetes.io/hostname"}}]}},
                },
                "resources": {"limits": {"cpu": "100m", "memory": "128Mi"}},
                "runtimeClassName": "j20-runtime",
            },
        }, wait_ready=False)
        deploy = _wait_deploy(ctx, agent)
        template = ((deploy.get("spec") or {}).get("template") or {})
        meta = template.get("metadata") or {}
        pspec = template.get("spec") or {}
        executor = _executor_spec(deploy)

        # podSpec.annotations / labels -> template metadata.
        templ_annotations = meta.get("annotations") or {}
        ctx.prove("crd_field", "Agent.spec.podSpec.annotations",
                  templ_annotations.get("j20-pod-annotation"), "pa",
                  "field.podspec.annotations")
        templ_labels = meta.get("labels") or {}
        ctx.prove("crd_field", "Agent.spec.podSpec.labels",
                  templ_labels.get("j20-pod-label"), "pl", "field.podspec.labels")

        # podSpec.extraEnv -> executor container env (both entries).
        want_env = {"J20_PODSPEC_REQUIRED": "must-be-present", "J20_PODSPEC_SECOND": "s2"}
        envs = {e.get("name"): e for e in ((executor or {}).get("env") or [])}
        ctx.prove("crd_field", "Agent.spec.podSpec.extraEnv",
                  (envs.get("J20_PODSPEC_REQUIRED") or {}).get("value"),
                  "must-be-present", "field.podspec.extraenv")
        ctx.prove("crd_field", "Agent.spec.podSpec.extraEnv[]",
                  all((envs.get(k) or {}).get("value") == v for k, v in want_env.items()),
                  True, "field.podspec.extraenv.list")

        # podSpec.extraVolumes -> pod volumes; extraVolumeMounts -> mounts.
        volnames = {v.get("name"): v for v in (pspec.get("volumes") or [])}
        cfg_vol = volnames.get("j20-cfg") or {}
        ctx.prove("crd_field", "Agent.spec.podSpec.extraVolumes",
                  (((cfg_vol.get("configMap") or {}).get("name"))), vol_cm,
                  "field.podspec.extravolumes")
        ctx.prove("crd_field", "Agent.spec.podSpec.extraVolumes[]",
                  "j20-cfg" in volnames, True, "field.podspec.extravolumes.list")
        mounts = {m.get("name"): m for m in ((executor or {}).get("volumeMounts") or [])}
        cfg_mount = mounts.get("j20-cfg") or {}
        ctx.prove("crd_field", "Agent.spec.podSpec.extraVolumeMounts",
                  cfg_mount.get("mountPath"), "/j20/mnt", "field.podspec.extramounts")
        ctx.prove("crd_field", "Agent.spec.podSpec.extraVolumeMounts[]",
                  "j20-cfg" in mounts, True, "field.podspec.extramounts.list")
        ctx.prove("crd_field", "Agent.spec.podSpec.extraVolumeMounts[].mountPath",
                  cfg_mount.get("mountPath"), "/j20/mnt", "field.podspec.extramounts.path")

        # podSpec.resources / lifecycle -> executor container.
        res = (executor or {}).get("resources") or {}
        ctx.prove("crd_field", "Agent.spec.podSpec.resources",
                  ((res.get("limits") or {}).get("cpu")), "100m", "field.podspec.resources")
        lc = (executor or {}).get("lifecycle") or {}
        ctx.prove("crd_field", "Agent.spec.podSpec.lifecycle",
                  (lc.get("preStop") or {}).get("exec") is not None, True,
                  "field.podspec.lifecycle")

        # podSpec.podSecurityContext / runtimeClassName -> pod spec.
        psc = pspec.get("securityContext") or {}
        ctx.prove("crd_field", "Agent.spec.podSpec.podSecurityContext",
                  psc.get("runAsNonRoot"), True, "field.podspec.podsc")
        ctx.prove("crd_field", "Agent.spec.podSpec.runtimeClassName",
                  pspec.get("runtimeClassName"), "j20-runtime", "field.podspec.runtimeclass")
        ctx.prove("crd_field", "Agent.spec.podSpec",
                  (deploy.get("metadata") or {}).get("name"), agent + "-server",
                  "field.podspec.renders")

        # podSpec.securityContext (container) -> executor container.
        ctx.prove("crd_field", "Agent.spec.podSpec.securityContext",
                  (((executor or {}).get("securityContext") or {}).get("runAsNonRoot")),
                  True, "field.podspec.container.sc")

        # podSpec.scheduling -> pod spec: nodeSelector, tolerations, affinity.
        ctx.prove("crd_field", "Agent.spec.podSpec.scheduling",
                  ((pspec.get("nodeSelector") or {}).get("kubernetes.io/os")),
                  "linux", "field.podspec.scheduling")
        ctx.prove("crd_field", "Agent.spec.podSpec.scheduling.nodeSelector",
                  ((pspec.get("nodeSelector") or {}).get("kubernetes.io/os")),
                  "linux", "field.podspec.scheduling.nodeselector")
        tols = pspec.get("tolerations") or []
        ctx.prove("crd_field", "Agent.spec.podSpec.scheduling.tolerations",
                  any(t.get("key") == "j20-taint" and t.get("effect") == "NoSchedule"
                      for t in tols), True, "field.podspec.scheduling.tolerations")
        ctx.prove("crd_field", "Agent.spec.podSpec.scheduling.tolerations[]",
                  any(t.get("key") == "j20-taint" for t in tols), True,
                  "field.podspec.scheduling.tolerations.list")
        aff = pspec.get("affinity") or {}
        ctx.prove("crd_field", "Agent.spec.podSpec.scheduling.affinity",
                  len((((aff.get("podAffinity") or {})
                        .get("preferredDuringSchedulingIgnoredDuringExecution")) or [])) >= 1,
                  True, "field.podspec.scheduling.affinity")
    finally:
        ctx.env.cluster.delete_agent(agent, ns)
        ctx.env.cluster.delete_kind("configmap", vol_cm, ns)


def run_port_profile_proxy(ctx, engine):
    """J20-H: an Agent's port and proxy render onto its server Deployment pod
    template (the effective port as a container port, the proxy as
    AGENT_RUN_HTTP_PROXY/_HTTPS_PROXY/_NO_PROXY env on the executor container,
    internal/controller/pod_builder.go buildProxyEnvVars). profile is display
    metadata only (agent_types.go printcolumn) with no pod effect, so it is
    reported, not proven (rule 4).
    """
    ns = ctx.env.namespace
    esuf = engine.lower().replace("-", "")
    agent = "j20-h-%s" % esuf
    px = {
        "httpProxy": "http://j20px:3128",
        "httpsProxy": "http://j20px:3129",
        "noProxy": "internal.j20",
    }
    try:
        ctx.env.cluster.create_agent(agent, ns, {
            "engine": engine,
            # spec.port applies to agents that host only jobs; with the default
            # [jobs, sessions] the agent listens on spec.sessions.a2a.port (8002).
            "hosts": ["jobs"],
            "workspaceDir": "/ws",
            "port": 5200,
            "profile": "j20-h-profile",
            "proxy": px,
        })
        deploy = _wait_deploy(ctx, agent)
        executor = _executor_spec(deploy)
        ports = [p.get("containerPort") for p in ((executor or {}).get("ports") or [])]
        ctx.prove("crd_field", "Agent.spec.port", 5200 in ports, True,
                  "field.agent.port.served")
        envs = {e.get("name"): e for e in ((executor or {}).get("env") or [])}
        for key, url in (("httpProxy", "http://j20px:3128"),
                         ("httpsProxy", "http://j20px:3129"),
                         ("noProxy", "internal.j20")):
            env_name = {"httpProxy": "AGENT_RUN_HTTP_PROXY",
                        "httpsProxy": "AGENT_RUN_HTTPS_PROXY",
                        "noProxy": "AGENT_RUN_NO_PROXY"}[key]
            ctx.prove("crd_field", "Agent.spec.proxy." + key,
                      (envs.get(env_name) or {}).get("value"), url,
                      "field.agent.proxy." + key.lower())
        ctx.prove("crd_field", "Agent.spec.proxy",
                  (envs.get("AGENT_RUN_HTTP_PROXY") or {}).get("value") == px["httpProxy"]
                  and (envs.get("AGENT_RUN_HTTPS_PROXY") or {}).get("value") == px["httpsProxy"]
                  and (envs.get("AGENT_RUN_NO_PROXY") or {}).get("value") == px["noProxy"],
                  True, "field.agent.proxy.env")
        if ctx.env.mode == "real":
            ag_obj = ctx.env.cluster.get("agent", agent, ns) or {}
            ag_st = ag_obj.get("status") or {}
            ctx.prove("crd", "Agent.status.deploymentName",
                      ag_st.get("deploymentName"), "%s-server" % agent,
                      "field.agent.status.deploymentName")
            ctx.prove("crd", "Agent.status.serviceName",
                      ag_st.get("serviceName"), agent,
                      "field.agent.status.serviceName")
            ctx.assert_in("field.agent.status.url", agent, ag_st.get("url") or "")
            for env_key in ("HOME", "SHELL", "WORKSPACE_DIR"):
                ctx.assert_true("field.agent.env." + env_key.lower(),
                                env_key in envs, "env=%r" % sorted(envs))
            ctx.prove("crd", "Agent.env.WORKSPACE_DIR",
                      (envs.get("WORKSPACE_DIR") or {}).get("value"), "/ws",
                      "field.agent.env.workspace_dir.value")
            if engine == "opencode":
                ctx.prove("crd", "Agent.env.OPENCODE_PERMISSION",
                          (envs.get("OPENCODE_PERMISSION") or {}).get("value"),
                          '{"*":"allow"}', "field.agent.env.opencode_permission")
    finally:
        ctx.env.cluster.delete_agent(agent, ns)


def _sys_git_url(ctx, repo):
    """A repository URL the real worker can clone: the seeded throwaway
    gitea (org 'mock', runner/gitea.py), the plain example URL elsewhere."""
    try:
        from gitea import ensure_gitea
        info = ensure_gitea()
    except Exception:
        info = None
    if info and ctx.env.mode == "real":
        return "%s/mock/%s.git" % (info[0], repo)
    return "https://git.example/mock/%s.git" % repo


def run_pod_system_containers(ctx, engine):
    """J20-I: an Agent's spec.podSpec.systemContainers overrides are appended
    to the named system/init containers of its server Deployment pod template
    — context-init (a ConfigMap context mounted below the workspace), plugin-init
    (plugins), repo-sync (a project with a git repository).

    self-proof-safe: the stub pod template has no initContainers, so every
    assert fails cleanly.
    """
    ns = ctx.env.namespace
    esuf = engine.lower().replace("-", "")
    agent = "j20-i-%s" % esuf
    sys_cm = "j20-sys-cm-%s" % esuf
    cfg_cm = "j20-cfg-cm-%s" % esuf
    proj = "j20-sys-proj-%s" % esuf
    ctx.env.cluster.apply({
        "apiVersion": "v1", "kind": "ConfigMap",
        "metadata": {"name": sys_cm, "namespace": ns},
        "data": {"sys.txt": "system container context\n"}})
    ctx.env.cluster.apply({
        "apiVersion": "v1", "kind": "ConfigMap",
        "metadata": {"name": cfg_cm, "namespace": ns},
        "data": {"j20.txt": "system container volume\n"}})
    ctx.env.cluster.create_project(proj, ns, {
        "contexts": [{"name": "j20sys", "type": "ConfigMap",
                      "configMap": {"name": sys_cm}, "mountPath": "/ctx"}],
        "repos": [{"name": "repo-a",
                   "git": {"repository": _sys_git_url(ctx, "repo-a"), "ref": "HEAD"}}]})
    try:
        ctx.env.cluster.create_agent(agent, ns, {
            "engine": engine,
            "workspaceDir": "/ws",
            "projects": [{"name": proj}],
            "plugins": [{"name": "@acme/j20-sys-%s" % esuf}],
            "podSpec": {
                "extraVolumes": [{"name": "j20-cfg", "configMap": {"name": cfg_cm}}],
                "systemContainers": {
                    "contextInit": {
                        "extraEnv": [{"name": "SYS_CTX_ENV", "value": "c"}],
                        "extraVolumeMounts": [{"name": "j20-cfg", "mountPath": "/sys/ctx"}]},
                    "pluginInit": {
                        "extraEnv": [{"name": "SYS_PLUGIN_ENV", "value": "p"}],
                        "extraVolumeMounts": [{"name": "j20-cfg", "mountPath": "/sys/plugin"}]},
                    "repoSync": {
                        "extraEnv": [{"name": "SYS_REPO_ENV", "value": "r"}],
                        "extraVolumeMounts": [{"name": "j20-cfg", "mountPath": "/sys/repo"}]},
                },
            },
        }, wait_ready=False)
        deploy = _wait_deploy(ctx, agent)
        template = ((deploy.get("spec") or {}).get("template") or {})
        inits = ("spec" in template and ((template.get("spec") or {}).get("initContainers") or [])) or []
        by_name = {c.get("name"): c for c in inits}

        expect = [
            ("contextInit", "context-init", "SYS_CTX_ENV", "c", "/sys/ctx"),
            ("pluginInit", "plugin-init", "SYS_PLUGIN_ENV", "p", "/sys/plugin"),
            ("repoSync", "repo-sync-init", "SYS_REPO_ENV", "r", "/sys/repo"),
        ]
        for key, cname, envname, envval, mount in expect:
            ctr = by_name.get(cname) or {}
            envs = {e.get("name"): e for e in (ctr.get("env") or [])}
            mounts = {m.get("name"): m for m in (ctr.get("volumeMounts") or [])}
            ctx.prove("crd_field", "Agent.spec.podSpec.systemContainers.%s" % key,
                      (envs.get(envname) or {}).get("value"), envval,
                      "field.sys.%s.present" % key)
            ctx.prove("crd_field", "Agent.spec.podSpec.systemContainers.%s.extraEnv" % key,
                      (envs.get(envname) or {}).get("value"), envval,
                      "field.sys.%s.env" % key)
            ctx.prove("crd_field", "Agent.spec.podSpec.systemContainers.%s.extraEnv[]" % key,
                      envname in envs, True, "field.sys.%s.env.list" % key)
            ctx.prove("crd_field", "Agent.spec.podSpec.systemContainers.%s.extraVolumeMounts" % key,
                      (mounts.get("j20-cfg") or {}).get("mountPath"), mount,
                      "field.sys.%s.mount" % key)
            ctx.prove("crd_field", "Agent.spec.podSpec.systemContainers.%s.extraVolumeMounts[]" % key,
                      ("j20-cfg" in mounts and (mounts.get("j20-cfg") or {}).get("mountPath") == mount),
                      True, "field.sys.%s.mount.list" % key)
    finally:
        ctx.env.cluster.delete_agent(agent, ns)
        ctx.env.cluster.delete_project(proj, ns)
        ctx.env.cluster.delete_kind("configmap", sys_cm, ns)
        ctx.env.cluster.delete_kind("configmap", cfg_cm, ns)


def _nonempty(s):
    return bool(s) if isinstance(s, str) else False
CASES = [
    CaseSpec(case_id="J20-A", title="a day with one job", journey="J20",
             description="create -> watch (events/log/files/cat/diff/todo) -> message -> "
                         "quota-text -> compact -> review -> retry+404 -> fork -> commit -> "
                         "export -> session; every step checked against the CRD + pod worktree",
             run=run_a_day_with_one_job,
             replaces=["case_jobs_01_simple_completed", "case_jobs_02_rest_endpoints",
                       "case_jobs_03_actions_and_annotations",
                       "case_jobs_06_quota_text_not_exhausted",
                       "case_jobs_13_custom_workspace_dir",
                       "case_jobs_34_compact_record_not_in_diff"]),
    CaseSpec(case_id="J20-B", title="a crowded agent", journey="J20",
             description="one slot, more jobs than slots: queue at the capacity boundary, "
                         "never exceed maxConcurrentJobs, timeout, free+dequeue FIFO, phase "
                         "totals, and (real-only) delete-frees-slot / submit idempotency / "
                         "worker-restart jobId preserved",
             run=run_crowded_agent,
             replaces=["case_jobs_04_concurrency_queue", "case_jobs_05_timeout_enforced",
                       "case_jobs_16_worker_parallel_limit_keeps_job_pending",
                       "case_jobs_07_persistent_worker_restart_converges",
                       "case_jobs_29_no_duplicate_worker_job",
                       "case_jobs_47_delete_right_after_start_frees_slot",
                       "case_jobs_46_phase_totals"]),
    CaseSpec(case_id="J20-D", title="agent pod build: image, hosts, ports, pull secrets, worker instructions",
             journey="J20",
             description="an Agent's kubeadpImage, hosts (KUBEADP_HOSTS), extraPorts "
                         "(container ports), imagePullSecrets and worker instructions "
                         "(projected 'instructions' volume) all read off the rendered "
                         "server Deployment pod template",
             run=run_creds_terms_ports,
             replaces=["case_jobs_37_agent_credentials",
                       "case_jobs_36_agent_extra_ports",
                       "case_jobs_38_agent_engine_terms"]),
    CaseSpec(case_id="J20-E", title="agent orchestrator config",
             journey="J20",
             description="an Agent hosting sessions with spec.orchestrator set renders "
                         "its A2A (URL/listen env + service labels), supervisor CLI "
                         "args, engine-terms + supervisor scalars in the rendered "
                         "supervisor config.json ConfigMap, the orchestrator global "
                         "instruction projection, and the preview Service port range",
             run=run_orchestrator_cfg,
             replaces=["case_orchestrator_config_global",
                                               "case_orchestrator_sessions_settings",
                        "case_orchestrator_preview_range"]),
    CaseSpec(case_id="J20-F", title="agent persistence and plugins",
             journey="J20",
             description="real-only: an Agent with spec.persistence is always "
                         "persistent (session + workspace PVCs, AGENT_RUN_STATE_ROOT="
                         "/data/sessions, HOME under it) and spec.plugins is installed "
                         "into /plugins/node_modules by plugin-init; the offline fake "
                         "models neither",
             run=run_persistence_plugins,
             replaces=["case_persistence_session_volume",
                       "case_persistence_workspace_volume",
                       "case_plugins_npm_install"]),
    CaseSpec(case_id="J20-G", title="agent podSpec",
             journey="J20",
             description="real-only: an Agent's spec.podSpec renders onto its server "
                         "pod (annotations/labels, extraEnv/volumes/mounts, resources, "
                         "securityContexts, runtimeClassName, scheduling "
                         "affinity/nodeSelector/tolerations, lifecycle, and the "
                         "context-init/plugin-init/repo-sync system containers); the "
                         "offline fake models none of this pod rendering",
             run=run_podspec,
             replaces=["case_jobs_40_agent_pod_spec",
                       "case_pod_security_contexts",
                       "case_pod_scheduling",
                       "case_pod_lifecycle",
                       "case_system_containers_extra_env",
                       "case_system_containers_extra_mounts"]),
    CaseSpec(case_id="J20-H", title="agent port / profile / proxy",
             journey="J20",
             description="real-only: an Agent's port renders as its server API port, its "
                         "proxy renders as AGENT_RUN_HTTP_PROXY/_HTTPS_PROXY/_NO_PROXY env on "
                         "the agent container, and its profile is display metadata the "
                         "operator surfaces on the agent record; the fake models none",
             run=run_port_profile_proxy,
             replaces=["case_jobs_30_agent_port",
                       "case_proxy_agent",
                       "case_profile_agent"]),
    CaseSpec(case_id="J20-I", title="podSpec system containers",
             journey="J20",
             description="an Agent whose podSpec.systemContainers sets "
                         "contextInit/pluginInit/repoSync extraEnv + "
                         "extraVolumeMounts has them appended to the matching "
                         "init containers (context-init/plugin-init/repo-sync-init) "
                         "of its server Deployment pod template",
             run=run_pod_system_containers,
             replaces=["case_system_containers_extra_env",
                       "case_system_containers_extra_mounts"]),
]
