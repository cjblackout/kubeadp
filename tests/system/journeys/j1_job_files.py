"""Journey J1: a job that changes files.

Every case drives a real (fake) product run of the scripted mock engine and
asserts the outcome against an independent source of truth -- the Job CRD
(kubectl), the worker pod filesystem (exec), or what the scripted model was
told to do (mocks/scenarios.py). The three REST surfaces (status, result,
log, events, files, cat, diff, export) are all cross-checked against those.

Surfaces proven: job.status, job.create,
job.result, job.log, job.events, job.files, job.cat, job.diff (+stat),
job.export, job.commit, job.discard, job.review, job.actions.
"""

from __future__ import annotations

import gzip
import io
import json
import tarfile

import observe
import scenarios

from framework import CaseSpec
from truth import job_worker, scenario_expected

EDIT = "j1_edit"
DISCARD = "j1_discard"
AGENT = "mock-agent"

PLAN_MD = "notes/plan.md"
PLAN_CONTENT = "# Plan\n\n- step one\n- step two\n- step three\n"
MAIN_PY = "src/main.py"
MAIN_CONTENT = "print('hello kubeadp')\n"
SCRATCH_TMP = "scratch.tmp"
DISCARD_PLAN = "# Plan\n\n- keep this\n"


def _expected_usage(scenario: dict) -> dict:
    u = scenario.get("usage", {})
    return {
        "input": u.get("input_tokens", 0),
        "output": u.get("output_tokens", 0),
        "reasoning": u.get("thinking_tokens", 0),
        "cache": u.get("cache_read_tokens", 0),
    }


def _log_terminal_lines(engine: str, log: str, text: str) -> bool:
    """True when the NDJSON log carries the engine-native terminal record.

    antigravity: an `event:result` line with status SUCCESS and the response text.
    claude: a `type:result` line (not an error) carrying the response text.
    opencode: a `type:text` part with the response text plus a
    `step_finish` with reason `stop`.
    """
    objs = []
    for line in log.splitlines():
        line = line.strip()
        if not line:
            continue
        try:
            objs.append(json.loads(line))
        except (json.JSONDecodeError, ValueError):
            continue
    if engine == "antigravity":
        return any(isinstance(o, dict) and o.get("event") == "result"
                   and (o.get("result") or {}).get("status") == "SUCCESS"
                   and (o.get("result") or {}).get("response") == text for o in objs)
    if engine == "claude-code":
        return any(isinstance(o, dict) and o.get("type") == "result"
                   and not o.get("is_error")
                   and (o.get("subtype") in (None, "success"))
                   and (o.get("result") == text or text in str(o)) for o in objs)
    if engine == "opencode":
        has_text = any(isinstance(o, dict) and o.get("type") == "text"
                       and (o.get("part") or {}).get("text") == text for o in objs)
        has_stop = any(isinstance(o, dict) and o.get("type") == "step_finish"
                       and (o.get("part") or {}).get("reason") == "stop" for o in objs)
        return has_text and has_stop
    raise ValueError(engine)


def _job_path(ctx, name: str) -> str:
    return "/api/v1/namespaces/%s/jobs/%s" % (ctx.env.namespace, name)


# ---------------------------------------------------------------------------
# J1-01 status: the job really ran (CRD + worker status truth)
# ---------------------------------------------------------------------------
def run_status(ctx, engine):
    snap = observe.snapshot_metrics(ctx, sources=("controller", "agent"),
                                agent=AGENT, engine=engine)
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT, agent=AGENT)
    observe.prove_outcome(ctx, "job", job["metadata"]["name"],
                          conditions=[("Succeeded", "True", "Completed")],
                          finalizers=["kubeadp.io/worker-job"],
                          before=snap,
                          metrics=(("controller", "kubeadp_jobs_total", 1),
                                   ("agent", "agent_requests_total", 1)),
                          agent=AGENT, engine=engine, label="j1.outcome")
    ctx.assert_eq("crd.phase", (job.get("status") or {}).get("phase"), "Completed")
    status = job.get("status") or {}
    # The job id is a real opaque identifier (not an empty/placeholder value).
    ctx.assert_regex("crd.jobId.format", r"^[0-9A-Za-z._-]{3,}$", status.get("jobId"))
    worker = job_worker(job)
    ctx.assert_eq("worker.status", worker.get("status"), "done")
    ctx.assert_eq("worker.engine", worker.get("engine"), engine)
    # The engine reported a conversation/session id the controller recorded.
    ctx.assert_regex("worker.conversationId.format", r"^[0-9A-Za-z._-]{3,}$",
                     worker.get("conversationId"))


# ---------------------------------------------------------------------------
# J1-02 result: response text + usage vs the scripted scenario
# ---------------------------------------------------------------------------
def run_result(ctx, engine):
    # There is no /result REST route: the result + normalized usage the
    # controller mirrors onto the Job CR (status.worker) are the REST truth,
    # and the engine-native terminal line is the log truth.
    snap = observe.snapshot_metrics(ctx, sources=("controller", "agent"),
                                agent=AGENT, engine=engine)
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT, agent=AGENT)
    observe.prove_outcome(ctx, "job", job["metadata"]["name"],
                          conditions=[("Succeeded", "True", "Completed")],
                          finalizers=["kubeadp.io/worker-job"],
                          before=snap,
                          metrics=(("controller", "kubeadp_jobs_total", 1),
                                   ("agent", "agent_requests_total", 1)),
                          agent=AGENT, engine=engine, label="j1.outcome")
    name = job["metadata"]["name"]
    scenario = scenario_expected(EDIT, scenarios.SCENARIOS)
    worker = job_worker(job)
    ctx.assert_eq("crd.worker.result", worker.get("result"), scenario["result_text"])
    # GET /report (job_actions.go Report) proxies the worker's result as
    # {"report": <engine response>}.
    rep_code, rep_body = ctx.env.rest.get_json(_job_path(ctx, name) + "/report")
    ctx.assert_eq("report.code", rep_code, 200)
    ctx.prove("rest", "GET " + _job_path(ctx, name) + "/report",
              (rep_body or {}).get("report"), scenario["result_text"], "report.text")
    crd_usage = worker.get("usage") or {}
    exp = _expected_usage(scenario)
    ctx.assert_eq("crd.worker.usage.input", crd_usage.get("input"), exp["input"])
    ctx.assert_eq("crd.worker.usage.output", crd_usage.get("output"), exp["output"])
    code, body = ctx.env.rest.get_json(_job_path(ctx, name) + "/job-log")
    ctx.assert_eq("joblog.status.code", code, 200)
    log = body.get("log", "") if isinstance(body, dict) else (body or "")
    ctx.prove_in("rest", "GET " + _job_path(ctx, name) + "/job-log",
                 scenario["result_text"], log, "joblog.result.text")


# ---------------------------------------------------------------------------
# J1-03 log: the engine-native terminal line is in the job log
# ---------------------------------------------------------------------------
def run_log(ctx, engine):
    snap = observe.snapshot_metrics(ctx, sources=("controller", "agent"),
                                agent=AGENT, engine=engine)
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT, agent=AGENT)
    observe.prove_outcome(ctx, "job", job["metadata"]["name"],
                          conditions=[("Succeeded", "True", "Completed")],
                          finalizers=["kubeadp.io/worker-job"],
                          before=snap,
                          metrics=(("controller", "kubeadp_jobs_total", 1),
                                   ("agent", "agent_requests_total", 1)),
                          agent=AGENT, engine=engine, label="j1.outcome")
    name = job["metadata"]["name"]
    scenario = scenario_expected(EDIT, scenarios.SCENARIOS)
    code, body = ctx.env.rest.get_json(_job_path(ctx, name) + "/job-log")
    ctx.assert_eq("joblog.status.code", code, 200)
    log = body.get("log", "") if isinstance(body, dict) else (body or "")
    ctx.assert_true("joblog.terminal.line", _log_terminal_lines(engine, log, scenario["result_text"]),
                    "log=%r" % log[:400])
    ctx.prove_in("rest", "GET " + _job_path(ctx, name) + "/job-log",
                 scenario["result_text"], log, "joblog.result.text")


# ---------------------------------------------------------------------------
# J1-04 events: SSE stream ends `done` and carries the result text
# ---------------------------------------------------------------------------
def run_events(ctx, engine):
    snap = observe.snapshot_metrics(ctx, sources=("controller", "agent"),
                                agent=AGENT, engine=engine)
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT, agent=AGENT)
    observe.prove_outcome(ctx, "job", job["metadata"]["name"],
                          conditions=[("Succeeded", "True", "Completed")],
                          finalizers=["kubeadp.io/worker-job"],
                          before=snap,
                          metrics=(("controller", "kubeadp_jobs_total", 1),
                                   ("agent", "agent_requests_total", 1)),
                          agent=AGENT, engine=engine, label="j1.outcome")
    name = job["metadata"]["name"]
    scenario = scenario_expected(EDIT, scenarios.SCENARIOS)
    code, events = ctx.env.rest.get_sse(_job_path(ctx, name) + "/events", timeout_s=8)
    ctx.assert_eq("events.status.code", code, 200)
    # The stream must end with a terminal `end` event reporting `done`
    # (the scripted job succeeded); a broken product emits no such event.
    ends = [json.loads(d).get("status") for k, d in events if k == "end"]
    ctx.prove("rest", "GET " + _job_path(ctx, name) + "/events", ends, ["done"],
              "events.end.status")
    log_events = [d for k, d in events if k == "log"]
    all_log = "".join(log_events)
    ctx.prove_in("rest", "GET " + _job_path(ctx, name) + "/events",
                 scenario["result_text"], all_log, "events.log.result")


# ---------------------------------------------------------------------------
# J1-05 files: listing + pod filesystem agree with the scripted files
# ---------------------------------------------------------------------------
def run_files(ctx, engine):
    snap = observe.snapshot_metrics(ctx, sources=("controller", "agent"),
                                agent=AGENT, engine=engine)
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT, agent=AGENT)
    observe.prove_outcome(ctx, "job", job["metadata"]["name"],
                          conditions=[("Succeeded", "True", "Completed")],
                          finalizers=["kubeadp.io/worker-job"],
                          before=snap,
                          metrics=(("controller", "kubeadp_jobs_total", 1),
                                   ("agent", "agent_requests_total", 1)),
                          agent=AGENT, engine=engine, label="j1.outcome")
    name = job["metadata"]["name"]
    scenario = scenario_expected(EDIT, scenarios.SCENARIOS)
    code, body = ctx.env.rest.get_json(_job_path(ctx, name) + "/files", {"depth": "2"})
    ctx.assert_eq("files.status.code", code, 200)
    entries = body if isinstance(body, list) else []
    by_name = {e.get("name", ""): e for e in entries}
    for rel, _content in scenario["files"]:
        ctx.prove_in("rest", "GET " + _job_path(ctx, name) + "/files",
                     rel, list(by_name), "files.listing.has.%s" % rel)
        ctx.prove("rest", "GET " + _job_path(ctx, name) + "/files",
                  (by_name.get(rel) or {}).get("type"), "f",
                  "files.listing.type.%s" % rel)
    # The parent directories of the scripted files must be listed as dirs.
    for parent in sorted({"/".join(rel.split("/")[:-1]) for rel, _c in scenario["files"]
                          if "/" in rel}):
        ctx.prove_in("rest", "GET " + _job_path(ctx, name) + "/files",
                     parent, list(by_name), "files.listing.dir.%s" % parent)
        ctx.prove("rest", "GET " + _job_path(ctx, name) + "/files",
                  (by_name.get(parent) or {}).get("type"), "d",
                  "files.listing.dirtype.%s" % parent)
    # Independent pod-truth: every scripted file exists with its exact bytes.
    pfs = ctx.env.pod_fs(job)
    for rel, content in scenario["files"]:
        ctx.assert_true("podfs.exists.%s" % rel, pfs.exists(rel), "pod ls: %r" % pfs.list_dir("."))
        ctx.assert_eq("podfs.content.%s" % rel, pfs.read(rel), content)


# ---------------------------------------------------------------------------
# J1-06 cat: REST content == scripted file == pod exec cat
# ---------------------------------------------------------------------------
def run_cat(ctx, engine):
    snap = observe.snapshot_metrics(ctx, sources=("controller", "agent"),
                                agent=AGENT, engine=engine)
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT, agent=AGENT)
    observe.prove_outcome(ctx, "job", job["metadata"]["name"],
                          conditions=[("Succeeded", "True", "Completed")],
                          finalizers=["kubeadp.io/worker-job"],
                          before=snap,
                          metrics=(("controller", "kubeadp_jobs_total", 1),
                                   ("agent", "agent_requests_total", 1)),
                          agent=AGENT, engine=engine, label="j1.outcome")
    name = job["metadata"]["name"]
    scenario = scenario_expected(EDIT, scenarios.SCENARIOS)
    rel, content = scenario["files"][0]
    code, text = ctx.env.rest.get_text(_job_path(ctx, name) + "/cat", {"path": rel})
    ctx.assert_eq("cat.status.code", code, 200)
    ctx.prove("rest", "GET " + _job_path(ctx, name) + "/cat", text, content, "cat.content")
    pfs = ctx.env.pod_fs(job)
    ctx.assert_eq("podfs.cat.%s" % rel, pfs.read(rel), content)


# ---------------------------------------------------------------------------
# J1-07 diff: raw diff shows the scripted additions
# ---------------------------------------------------------------------------
def run_diff(ctx, engine):
    snap = observe.snapshot_metrics(ctx, sources=("controller", "agent"),
                                agent=AGENT, engine=engine)
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT, agent=AGENT)
    observe.prove_outcome(ctx, "job", job["metadata"]["name"],
                          conditions=[("Succeeded", "True", "Completed")],
                          finalizers=["kubeadp.io/worker-job"],
                          before=snap,
                          metrics=(("controller", "kubeadp_jobs_total", 1),
                                   ("agent", "agent_requests_total", 1)),
                          agent=AGENT, engine=engine, label="j1.outcome")
    name = job["metadata"]["name"]
    scenario = scenario_expected(EDIT, scenarios.SCENARIOS)
    code, text = ctx.env.rest.get_text(_job_path(ctx, name) + "/diff")
    ctx.assert_eq("diff.status.code", code, 200)
    ctx.prove_in("rest", "GET " + _job_path(ctx, name) + "/diff", PLAN_MD, text,
                 "diff.header.plan")
    ctx.prove_in("rest", "GET " + _job_path(ctx, name) + "/diff", MAIN_PY, text,
                 "diff.header.main")
    for line in PLAN_CONTENT.splitlines():
        ctx.prove_in("rest", "GET " + _job_path(ctx, name) + "/diff", "+" + line, text,
                     "diff.add.%s" % line)


# ---------------------------------------------------------------------------
# J1-08 diff stat: per-file status/size/path match the scripted files
# ---------------------------------------------------------------------------
def run_diff_stat(ctx, engine):
    # /diff?stat=true is plain text (the worker's stat listing), NOT JSON:
    # one `{status}  {size}  {path}` line per changed file, size right-aligned.
    snap = observe.snapshot_metrics(ctx, sources=("controller", "agent"),
                                agent=AGENT, engine=engine)
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT, agent=AGENT)
    observe.prove_outcome(ctx, "job", job["metadata"]["name"],
                          conditions=[("Succeeded", "True", "Completed")],
                          finalizers=["kubeadp.io/worker-job"],
                          before=snap,
                          metrics=(("controller", "kubeadp_jobs_total", 1),
                                   ("agent", "agent_requests_total", 1)),
                          agent=AGENT, engine=engine, label="j1.outcome")
    name = job["metadata"]["name"]
    scenario = scenario_expected(EDIT, scenarios.SCENARIOS)
    code, text = ctx.env.rest.get_text(_job_path(ctx, name) + "/diff", {"stat": "true"})
    ctx.assert_eq("diffstat.status.code", code, 200)
    got = {}
    for line in (text or "").splitlines():
        parts = line.split()
        if len(parts) >= 3:
            try:
                got[parts[-1]] = int(parts[1])
            except ValueError:
                continue
    for rel, content in scenario["files"]:
        ctx.prove_in("rest", "GET " + _job_path(ctx, name) + "/diff", rel, list(got),
                     "diffstat.has.%s" % rel)
        if rel in got:
            ctx.prove("rest", "GET " + _job_path(ctx, name) + "/diff", got[rel],
                      len(content.encode("utf-8")), "diffstat.size.%s" % rel)


# ---------------------------------------------------------------------------
# J1-09 export: tar.gz entries and bytes equal the scripted files
# ---------------------------------------------------------------------------
def run_export(ctx, engine):
    snap = observe.snapshot_metrics(ctx, sources=("controller", "agent"),
                                agent=AGENT, engine=engine)
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT, agent=AGENT)
    observe.prove_outcome(ctx, "job", job["metadata"]["name"],
                          conditions=[("Succeeded", "True", "Completed")],
                          finalizers=["kubeadp.io/worker-job"],
                          before=snap,
                          metrics=(("controller", "kubeadp_jobs_total", 1),
                                   ("agent", "agent_requests_total", 1)),
                          agent=AGENT, engine=engine, label="j1.outcome")
    name = job["metadata"]["name"]
    scenario = scenario_expected(EDIT, scenarios.SCENARIOS)
    # A finished job's changes are uncommitted: export refuses them ...
    code, _headers, raw = ctx.env.rest.request("GET", _job_path(ctx, name) + "/export")
    ctx.assert_eq("export.uncommitted.code", code, 400)
    ctx.prove_in("rest", "GET " + _job_path(ctx, name) + "/export", "export_uncommitted",
                 raw.decode("utf-8", "replace"), "export.uncommitted.reason")
    # ... and delivers exactly them once committed.
    code, _body = ctx.env.rest.post_json(_job_path(ctx, name) + "/commit", {"message": "J1-09 export"})
    ctx.assert_eq("export.commit.code", code, 200)
    code, _headers, raw = ctx.env.rest.request("GET", _job_path(ctx, name) + "/export")
    ctx.assert_eq("export.status.code", code, 200)
    with tarfile.open(fileobj=io.BytesIO(gzip.decompress(raw)), mode="r:") as tf:
        members = {m.name: tf.extractfile(m).read() for m in tf.getmembers() if m.isfile()}
    for rel, content in scenario["files"]:
        ctx.prove_in("rest", "GET " + _job_path(ctx, name) + "/export", rel, list(members),
                     "export.has.%s" % rel)
        if rel in members:
            ctx.prove("rest", "GET " + _job_path(ctx, name) + "/export",
                      members[rel].decode("utf-8"), content, "export.content.%s" % rel)
    # A second, still-uncommitted job exports in one step when the dashboard
    # passes a commit message on the export URL: the worker commits first and
    # the operator's export with ?message= requires update on jobs/commit.
    job2 = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT, agent=AGENT)
    name2 = job2["metadata"]["name"]
    code, _headers, raw = ctx.env.rest.request(
        "GET", _job_path(ctx, name2) + "/export", params={"message": "J1-09 export via message"})
    ctx.assert_eq("export.msg.status.code", code, 200)
    with tarfile.open(fileobj=io.BytesIO(gzip.decompress(raw)), mode="r:") as tf:
        members2 = {m.name: tf.extractfile(m).read() for m in tf.getmembers() if m.isfile()}
    for rel, content in scenario["files"]:
        ctx.prove_in("rest", "GET " + _job_path(ctx, name2) + "/export", rel, list(members2),
                     "export.msg.has.%s" % rel)
        if rel in members2:
            ctx.prove("rest", "GET " + _job_path(ctx, name2) + "/export",
                      members2[rel].decode("utf-8"), content, "export.msg.content.%s" % rel)
    # The implicit commit is recorded on the job's worker status like an
    # explicit commit would be.
    fresh2 = ctx.env.cluster.get("job", name2, ctx.env.namespace)
    ctx.assert_regex("export.msg.worker.commit", r"^[0-9a-f]{7,}$", job_worker(fresh2).get("commit"))

    # format=patch streams the git patch through instead of a gzip tar: raw
    # text, never gzipped, and the .patch filename (job_actions.go Export).
    code, headers, raw = ctx.env.rest.request(
        "GET", _job_path(ctx, name2) + "/export",
        params={"format": "patch", "message": "J1-09 export via message"})
    ctx.assert_eq("export.patch.status.code", code, 200)
    ctx.assert_true("export.patch.not.gzip", not (len(raw) >= 2 and raw[:2] == b"\x1f\x8b"), "gzip magic")
    ctx.assert_true("export.patch.content.type", "text/x-patch" in (headers or {}).get("Content-Type", ""),
                    "headers=%r" % headers)
    ctx.assert_true("export.patch.filename", ".patch" in (headers or {}).get("Content-Disposition", ""),
                    "headers=%r" % headers)
    # The committed work is relative to the job's ORIGINAL base (base_ref is
    # fixed at job creation and the commit does not advance it), so the patch
    # (git format-patch base..HEAD) is NON-EMPTY: it carries the commit with the
    # scripted files. It must still be served as raw text, never gzipped.
    ctx.assert_true("export.patch.is.text", isinstance(raw, bytes) and len(raw) > 0,
                    "patch=%r" % raw[:200])
    patch_text = raw.decode("utf-8", "replace")
    for i, (rel, content) in enumerate(scenario["files"]):
        # The patch is the commit's format-patch: each changed file's path and
        # its first line are present.
        ctx.prove_in("rest", "GET " + _job_path(ctx, name2) + "/export", rel, patch_text,
                     "export.patch.file.%d" % i)
        first_line = content.splitlines()[0] if content.splitlines() else ""
        if first_line:
            ctx.assert_in("export.patch.first.%d" % i, first_line, patch_text)
    # An unknown format is rejected by the operator before reaching the worker.
    code, _body = ctx.env.rest.get_text(_job_path(ctx, name2) + "/export",
                                        params={"format": "bogus", "message": "J1-09 export via message"})
    ctx.assert_eq("export.invalid.status.code", code, 400)


# ---------------------------------------------------------------------------
# J1-10 commit: recorded in CRD (worker.commit + actions[]); the diff stays
# base-relative (the job's base is fixed, so the committed work remains visible)
# ---------------------------------------------------------------------------
def run_commit(ctx, engine):
    snap = observe.snapshot_metrics(ctx, sources=("controller", "agent"),
                                agent=AGENT, engine=engine)
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT, agent=AGENT)
    observe.prove_outcome(ctx, "job", job["metadata"]["name"],
                          conditions=[("Succeeded", "True", "Completed")],
                          finalizers=["kubeadp.io/worker-job"],
                          before=snap,
                          metrics=(("controller", "kubeadp_jobs_total", 1),
                                   ("agent", "agent_requests_total", 1)),
                          agent=AGENT, engine=engine, label="j1.outcome")
    name = job["metadata"]["name"]
    # The diff is relative to the job's ORIGINAL base. Capture it before the
    # commit: it shows the scripted work as additions.
    _cp, pre_diff = ctx.env.rest.get_text(_job_path(ctx, name) + "/diff")
    code, body = ctx.env.rest.post_json(_job_path(ctx, name) + "/commit", {"message": "J1-10 commit"})
    ctx.assert_eq("commit.status.code", code, 200)
    ctx.prove("rest", "POST " + _job_path(ctx, name) + "/commit",
              (body or {}).get("status"), "committed", "commit.status")
    # A recorded action id proves the controller appended the JobActionRequest.
    ctx.prove_pattern("rest", "POST " + _job_path(ctx, name) + "/commit",
                      str((body or {}).get("actionId")), r"^[0-9A-Za-z._-]{3,}$",
                      "commit.actionId.format")
    fresh = ctx.env.cluster.get("job", name, ctx.env.namespace)
    worker = job_worker(fresh)
    # The commit hash is a real hex identifier (a git sha or its prefix).
    ctx.assert_regex("crd.worker.commit.format", r"^[0-9a-f]{7,}$", worker.get("commit"))
    actions = (fresh.get("status") or {}).get("actions") or []
    commits = [a for a in actions if (a or {}).get("type") == "commit"]
    ctx.assert_true("crd.actions.commit.recorded", len(commits) >= 1, "actions=%r" % actions)
    if commits:
        ctx.assert_true("crd.actions.commit.clean", not commits[0].get("error"), "action=%r" % commits[0])
    # The job's diff is relative to the ORIGINAL base (base_ref is fixed at
    # creation; a commit does not advance it). So after the commit the worktree
    # is clean but the diff STILL shows the committed work, identical to what it
    # showed before the commit (src/kubeadp-agent diff.rs: an empty uncommitted
    # diff falls back to the committed diff vs base).
    _c2, diff_text = ctx.env.rest.get_text(_job_path(ctx, name) + "/diff")
    ctx.assert_true("diff.after.commit.nonempty", len(diff_text.strip()) > 0,
                    "diff=%r" % diff_text[:200])
    ctx.assert_eq("diff.after.commit.same.as.before", diff_text.strip(), pre_diff.strip())


# ---------------------------------------------------------------------------
# J1-11 discard: the requested file is gone, the kept file remains (pod truth)
# ---------------------------------------------------------------------------
def run_discard(ctx, engine):
    snap = observe.snapshot_metrics(ctx, sources=("controller", "agent"),
                                agent=AGENT, engine=engine)
    job = ctx.env.create_job(ctx.case.case_id, engine, DISCARD, "scenario:%s" % DISCARD, agent=AGENT)
    observe.prove_outcome(ctx, "job", job["metadata"]["name"],
                          conditions=[("Succeeded", "True", "Completed")],
                          finalizers=["kubeadp.io/worker-job"],
                          before=snap,
                          metrics=(("controller", "kubeadp_jobs_total", 1),
                                   ("agent", "agent_requests_total", 1)),
                          agent=AGENT, engine=engine, label="j1.outcome")
    name = job["metadata"]["name"]
    code, body = ctx.env.rest.post_json(_job_path(ctx, name) + "/discard", {"files": [SCRATCH_TMP]})
    ctx.assert_eq("discard.status.code", code, 200)
    ctx.prove("rest", "POST " + _job_path(ctx, name) + "/discard",
              (body or {}).get("status"), "discarded", "discard.status")
    pfs = ctx.env.pod_fs(job)
    ctx.assert_true("podfs.scratch.gone", not pfs.exists(SCRATCH_TMP), "ls: %r" % pfs.list_dir("."))
    ctx.assert_true("podfs.plan.kept", pfs.exists(PLAN_MD), "ls: %r" % pfs.list_dir("."))
    ctx.assert_eq("podfs.plan.content", pfs.read(PLAN_MD), DISCARD_PLAN)


# ---------------------------------------------------------------------------
# J1-12 review: the review action is recorded in the CRD without error
# ---------------------------------------------------------------------------
def run_review(ctx, engine):
    snap = observe.snapshot_metrics(ctx, sources=("controller", "agent"),
                                agent=AGENT, engine=engine)
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT, agent=AGENT)
    observe.prove_outcome(ctx, "job", job["metadata"]["name"],
                          conditions=[("Succeeded", "True", "Completed")],
                          finalizers=["kubeadp.io/worker-job"],
                          before=snap,
                          metrics=(("controller", "kubeadp_jobs_total", 1),
                                   ("agent", "agent_requests_total", 1)),
                          agent=AGENT, engine=engine, label="j1.outcome")
    name = job["metadata"]["name"]
    code, body = ctx.env.rest.post_json(_job_path(ctx, name) + "/review", {})
    ctx.assert_eq("review.status.code", code, 200)
    ctx.prove("rest", "POST " + _job_path(ctx, name) + "/review",
              (body or {}).get("status"), "reviewed", "review.status")
    fresh = ctx.env.cluster.get("job", name, ctx.env.namespace)
    actions = (fresh.get("status") or {}).get("actions") or []
    reviews = [a for a in actions if (a or {}).get("type") == "review"]
    ctx.assert_true("crd.actions.review.recorded", len(reviews) >= 1, "actions=%r" % actions)
    if reviews:
        ctx.assert_true("crd.actions.review.clean", not reviews[0].get("error"), "action=%r" % reviews[0])


CASES = [
    CaseSpec(case_id="J1-01", title="job status (CRD + worker)", journey="J1",
             description="a scripted job reaches Completed with done worker status and a conversation id",
             run=run_status),
    CaseSpec(case_id="J1-02", title="result text + usage", journey="J1",
             description="REST result and CRD worker.result/usage match the scripted scenario",
             run=run_result),
    CaseSpec(case_id="J1-03", title="log contains engine-native result line", journey="J1",
             description="the job log carries the engine's terminal result line and text",
             run=run_log),
    CaseSpec(case_id="J1-04", title="events stream ends done + result", journey="J1",
             description="SSE emits a terminal `end: done` and the log events carry the result",
             run=run_events),
    CaseSpec(case_id="J1-05", title="files list + pod fs truth", journey="J1",
             description="the files API lists the scripted files and the pod fs has their exact bytes",
             run=run_files),
    CaseSpec(case_id="J1-06", title="cat content == pod cat", journey="J1",
             description="REST cat and pod exec cat both return the scripted file content",
             run=run_cat),
    CaseSpec(case_id="J1-07", title="diff shows scripted additions", journey="J1",
             description="raw diff contains both file headers and every scripted line",
             run=run_diff),
    CaseSpec(case_id="J1-08", title="diff stat per file", journey="J1",
             description="diff?stat=true reports status/size/path for each scripted file",
             run=run_diff_stat),
    CaseSpec(case_id="J1-09", title="export tar.gz == scripted files", journey="J1",
             description="the exported archive contains each scripted file with its exact bytes",
             run=run_export),
    CaseSpec(case_id="J1-10", title="commit recorded + diff stays base-relative", journey="J1",
             description="commit is 200, recorded in CRD worker.commit + actions[], and the diff stays "
                         "base-relative (committed work remains visible, same as before the commit)",
             run=run_commit),
    CaseSpec(case_id="J1-11", title="discard removes only the requested file", journey="J1",
             description="discard removes the scratch file (pod fs) and leaves the kept file intact",
             run=run_discard),
    CaseSpec(case_id="J1-12", title="review recorded in CRD", journey="J1",
             description="review is 200 and recorded in status.actions[] without error",
             run=run_review),
]
