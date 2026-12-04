#!/usr/bin/env python3
"""Generate tests/system/matrix.yaml from the real product and gate on it.

Sources (all read-only, stdlib only):
  charts/kubeadp/crds/*.yaml              CRD kinds + top-level spec fields
  internal/server/authz.go                controller REST routes
  src/kubeadp-agent/docs/routes.json      worker REST routes
  src/kubeadp-agent/docs/cli-reference.md CLI commands
  ui/src/App.tsx                          dashboard pages

The emitted matrix has exactly one row per product surface. Phase 1 proves
journey J1 (a job that changes files) through the cases in
journeys/j1_job_files.py; every surface the J1 cases exercise carries those
case ids, everything else is deferred with the Vikunja id KA-106.

Usage:
  python3 tests/system/matrix_gen.py            # regenerate + check
  python3 tests/system/matrix_gen.py --check    # check only (no rewrite)
  python3 tests/system/matrix_gen.py --no-deferred   # release gate: no deferred rows
"""

from __future__ import annotations

import argparse
import os
import sys
from typing import Dict, List

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(os.path.dirname(HERE))
sys.path.insert(0, os.path.join(HERE, "runner"))
sys.path.insert(0, os.path.join(HERE, "mocks"))

import matrix_check as mc  # noqa: E402

MATRIX_PATH = os.path.join(HERE, "matrix.yaml")

# ---------------------------------------------------------------------------
# Surfaces proven by journey J1, keyed by (kind, surface) -> case ids.
# The J1 cases assert each of these against independent truth (CRD via
# kubectl, worker pod filesystem via exec, or the scripted scenario).
# ---------------------------------------------------------------------------

J1 = {
    # job creation + status (case J1-01)
    ("controller", "Post /api/v1/namespaces/{namespace}/jobs/"): ["J1-01"],
    ("controller", "Get /api/v1/namespaces/{namespace}/jobs/{name}"): ["J1-01"],
    ("worker", "GET /api/v1/jobs/{job_id}"): ["J1-01"],
    ("cli", "status"): ["J1-01"],
    ("crd", "Job.spec.agentRef"): ["J1-01"],
    ("crd", "Job.spec.description"): ["J1-01"],
    # result text + usage (J1-02)
    ("worker", "GET /api/v1/jobs/{job_id}/result"): ["J1-02"],
    ("cli", "result"): ["J1-02"],
    # log (J1-03)
    ("controller", "Get /api/v1/namespaces/{namespace}/jobs/{name}/job-log"): ["J1-03"],
    ("controller", "Get /api/v1/namespaces/{namespace}/jobs/{name}/logs"): ["J1-03"],
    ("worker", "GET /api/v1/jobs/{job_id}/log"): ["J1-03"],
    ("cli", "log"): ["J1-03"],
    ("cli", "tail"): ["J1-03"],
    # events (J1-04)
    ("controller", "Get /api/v1/namespaces/{namespace}/jobs/{name}/events"): ["J1-04"],
    ("worker", "GET /api/v1/jobs/{job_id}/events"): ["J1-04"],
    # files (J1-05)
    ("controller", "Get /api/v1/namespaces/{namespace}/jobs/{name}/files"): ["J1-05"],
    ("worker", "GET /api/v1/jobs/{job_id}/files"): ["J1-05"],
    ("cli", "files"): ["J1-05"],
    # cat (J1-06)
    ("controller", "Get /api/v1/namespaces/{namespace}/jobs/{name}/cat"): ["J1-06"],
    ("worker", "GET /api/v1/jobs/{job_id}/cat"): ["J1-06"],
    ("cli", "cat"): ["J1-06"],
    # diff + diff stat (J1-07, J1-08)
    ("controller", "Get /api/v1/namespaces/{namespace}/jobs/{name}/diff"): ["J1-07", "J1-08"],
    ("worker", "GET /api/v1/jobs/{job_id}/diff"): ["J1-07", "J1-08"],
    ("cli", "diff"): ["J1-07", "J1-08"],
    # export (J1-09)
    ("controller", "Get /api/v1/namespaces/{namespace}/jobs/{name}/export"): ["J1-09"],
    ("worker", "GET /api/v1/jobs/{job_id}/export"): ["J1-09"],
    ("cli", "export"): ["J1-09"],
    # commit (J1-10)
    ("controller", "Post /api/v1/namespaces/{namespace}/jobs/{name}/commit"): ["J1-10"],
    ("worker", "POST /api/v1/jobs/{job_id}/commit"): ["J1-10"],
    ("cli", "commit"): ["J1-10"],
    ("crd", "Job.spec.actionRequests"): ["J1-10"],
    # discard (J1-11)
    ("controller", "Post /api/v1/namespaces/{namespace}/jobs/{name}/discard"): ["J1-11"],
    ("worker", "POST /api/v1/jobs/{job_id}/discard"): ["J1-11"],
    ("cli", "discard"): ["J1-11"],
    # review (J1-12)
    ("controller", "Post /api/v1/namespaces/{namespace}/jobs/{name}/review"): ["J1-12"],
    ("worker", "POST /api/v1/jobs/{job_id}/review"): ["J1-12"],
    ("cli", "review"): ["J1-12"],
}

# Surfaces proven by journeys J2 (run-control actions), J3 (projects) and
# J4 (capacity / queueing), keyed (kind, surface) -> case ids, same shape as J1.
J2J4 = {
    # J2: to-dos
    ("controller", "Get /api/v1/namespaces/{namespace}/jobs/{name}/todo"): ["J2-01"],
    ("worker", "GET /api/v1/jobs/{job_id}/todo"): ["J2-01"],
    # J2: messages
    ("controller", "Post /api/v1/namespaces/{namespace}/jobs/{name}/message"): ["J2-02"],
    ("worker", "POST /api/v1/jobs/{job_id}/message"): ["J2-02"],
    # J2: compact
    ("controller", "Post /api/v1/namespaces/{namespace}/jobs/{name}/compact"): ["J2-03"],
    ("worker", "POST /api/v1/jobs/{job_id}/compact"): ["J2-03"],
    # J2: fork
    ("controller", "Post /api/v1/namespaces/{namespace}/jobs/{name}/fork"): ["J2-04"],
    ("worker", "POST /api/v1/jobs/{job_id}/fork"): ["J2-04"],
    # J2: revert / unrevert
    ("controller", "Post /api/v1/namespaces/{namespace}/jobs/{name}/revert"): ["J2-05"],
    ("controller", "Post /api/v1/namespaces/{namespace}/jobs/{name}/unrevert"): ["J2-05"],
    ("worker", "POST /api/v1/jobs/{job_id}/revert"): ["J2-05"],
    # J2: interrupt
    ("controller", "Post /api/v1/namespaces/{namespace}/jobs/{name}/interrupt"): ["J2-06"],
    ("worker", "POST /api/v1/jobs/{job_id}/interrupt"): ["J2-06"],
    # J2: pause / resume
    ("controller", "Post /api/v1/namespaces/{namespace}/jobs/{name}/pause"): ["J2-07"],
    ("controller", "Post /api/v1/namespaces/{namespace}/jobs/{name}/resume"): ["J2-07"],
    ("worker", "POST /api/v1/jobs/{job_id}/pause"): ["J2-07"],
    # J2: stop
    ("controller", "Post /api/v1/namespaces/{namespace}/jobs/{name}/stop"): ["J2-08"],
    # J2: kill
    ("controller", "Post /api/v1/namespaces/{namespace}/jobs/{name}/kill"): ["J2-09"],
    ("worker", "POST /api/v1/jobs/{job_id}/kill"): ["J2-09"],
    ("cli", "kill"): ["J2-09"],
    # J2: retry with a new prompt
    ("controller", "Post /api/v1/namespaces/{namespace}/jobs/{name}/retry"): ["J2-10"],
    ("worker", "POST /api/v1/jobs/{job_id}/retry"): ["J2-10"],
    ("cli", "retry"): ["J2-10"],
    # J2: session + session messages
    ("controller", "Get /api/v1/namespaces/{namespace}/jobs/{name}/session"): ["J2-11"],
    ("controller", "Get /api/v1/namespaces/{namespace}/jobs/{name}/session/messages"): ["J2-12"],
    # J3: worker project listing (all project cases exercise the wire)
    ("controller", "Get /api/v1/namespaces/{namespace}/agents/{name}/worker/projects"):
        ["J3-01", "J3-02", "J3-04", "J3-05"],
    ("cli", "projects"): ["J3-01", "J3-02", "J3-04", "J3-05"],
    # J3: Agent -> Project attachment + repo checkout
    ("crd", "Agent.spec.projects"): ["J3-01", "J3-02", "J3-04"],
    ("crd", "Project.spec.repos"): ["J3-02", "J3-04", "J3-05"],
    # J3: a job runs in the named repo
    ("crd", "Job.spec.project"): ["J3-03"],
    # J4: capacity + queueing
    ("crd", "Agent.spec.maxConcurrentJobs"): ["J4-01"],
    # J4: cancel a queued retry
    ("cli", "cancel"): ["J4-03"],
    # J4: timeout / max runtime
    ("crd", "Job.spec.timeout"): ["J4-04"],
}

# Surfaces proven by journey J5 (job failures) and J6 (hand-found defect
# regressions), keyed (kind, surface) -> case ids, same shape as J1/J2J4. The
# J6 cases drive the worker's own surfaces (models / auth / quota / info /
# remote-control / projects / todo / files) through the controller's
# agent-worker proxy, so a case lands on the proxy surface the product exposes.
J5J6 = {
    # J5: job status after failure / stall / restart / lost
    ("controller", "Get /api/v1/namespaces/{namespace}/jobs/{name}"):
        ["J5-03", "J5-04", "J5-05", "J5-06", "J5-07"],
    # J5: /result error text (model 500 + quota 429)
    ("worker", "GET /api/v1/jobs/{job_id}/result"): ["J5-01", "J5-02"],
    # J5: a retry held while the Agent is full is waited, not expired
    ("controller", "Post /api/v1/namespaces/{namespace}/jobs/{name}/retry"): ["J6-09"],
    # J6: session runs the Agent's engine
    ("controller", "Get /api/v1/namespaces/{namespace}/jobs/{name}/session"): ["J6-02"],
    # J6: a job's files are scoped to its own worktree
    ("controller", "Get /api/v1/namespaces/{namespace}/jobs/{name}/files"): ["J6-05"],
    # J6: an empty job checklist reports []
    ("controller", "Get /api/v1/namespaces/{namespace}/jobs/{name}/todo"): ["J6-07"],
    # J6: the worker's per-engine surfaces (via the agent-worker proxy)
    ("controller", "Get /api/v1/namespaces/{namespace}/agents/{name}/worker/models"): ["J6-01"],
    ("controller", "Post /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/start"):
        ["J6-03"],
    ("controller", "Get /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/status"):
        ["J6-03"],
    ("controller", "Post /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/code"):
        ["J6-03"],
    ("controller", "Post /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/cancel"):
        ["J6-03"],
    ("controller", "Get /api/v1/namespaces/{namespace}/agents/{name}/worker/projects"):
        ["J6-04"],
    ("controller", "Get /api/v1/namespaces/{namespace}/agents/{name}/worker/info"):
        ["J6-06", "J6-13", "J6-14"],
    ("controller", "Get /api/v1/namespaces/{namespace}/agents/{name}/worker/capabilities"):
        ["J6-11"],
    ("controller", "Post /api/v1/namespaces/{namespace}/agents/{name}/worker/remote-control/enable"):
        ["J6-11"],
    ("controller", "Post /api/v1/namespaces/{namespace}/agents/{name}/worker/remote-control/disable"):
        ["J6-11"],
    ("controller", "Post /api/v1/namespaces/{namespace}/agents/{name}/quota/refresh"):
        ["J6-08"],
    # J6: CRD spec fields the defect cases exercise
    ("crd", "Agent.spec.engine"): ["J6-02", "J6-11"],
    ("crd", "Agent.spec.persistence"): ["J5-04", "J5-05", "J6-10"],
    ("crd", "Job.spec.stallPolicy"): ["J5-03"],
    ("crd", "Job.spec.agentRef"): ["J6-12"],
    ("crd", "Job.spec.project"): ["J6-05"],
    ("crd", "Agent.spec.projects"): ["J6-05"],
}

CAPABILITY = {
    ("controller", "Post /api/v1/namespaces/{namespace}/jobs/"): "job.create",
    ("controller", "Get /api/v1/namespaces/{namespace}/jobs/{name}"): "job.status",
    ("worker", "GET /api/v1/jobs/{job_id}"): "job.status",
    ("cli", "status"): "job.status",
    ("crd", "Job.spec.agentRef"): "job.status",
    ("crd", "Job.spec.description"): "job.status",
    ("worker", "GET /api/v1/jobs/{job_id}/result"): "job.result",
    ("cli", "result"): "job.result",
    ("controller", "Get /api/v1/namespaces/{namespace}/jobs/{name}/job-log"): "job.log",
    ("controller", "Get /api/v1/namespaces/{namespace}/jobs/{name}/logs"): "job.log",
    ("worker", "GET /api/v1/jobs/{job_id}/log"): "job.log",
    ("cli", "log"): "job.log",
    ("cli", "tail"): "job.log",
    ("controller", "Get /api/v1/namespaces/{namespace}/jobs/{name}/events"): "job.events",
    ("worker", "GET /api/v1/jobs/{job_id}/events"): "job.events",
    ("controller", "Get /api/v1/namespaces/{namespace}/jobs/{name}/files"): "job.files",
    ("worker", "GET /api/v1/jobs/{job_id}/files"): "job.files",
    ("cli", "files"): "job.files",
    ("controller", "Get /api/v1/namespaces/{namespace}/jobs/{name}/cat"): "job.cat",
    ("worker", "GET /api/v1/jobs/{job_id}/cat"): "job.cat",
    ("cli", "cat"): "job.cat",
    ("controller", "Get /api/v1/namespaces/{namespace}/jobs/{name}/diff"): "job.diff",
    ("worker", "GET /api/v1/jobs/{job_id}/diff"): "job.diff",
    ("cli", "diff"): "job.diff",
    ("controller", "Get /api/v1/namespaces/{namespace}/jobs/{name}/export"): "job.export",
    ("worker", "GET /api/v1/jobs/{job_id}/export"): "job.export",
    ("cli", "export"): "job.export",
    ("controller", "Post /api/v1/namespaces/{namespace}/jobs/{name}/commit"): "job.commit",
    ("worker", "POST /api/v1/jobs/{job_id}/commit"): "job.commit",
    ("cli", "commit"): "job.commit",
    ("crd", "Job.spec.actionRequests"): "job.actions",
    ("controller", "Post /api/v1/namespaces/{namespace}/jobs/{name}/discard"): "job.discard",
    ("worker", "POST /api/v1/jobs/{job_id}/discard"): "job.discard",
    ("cli", "discard"): "job.discard",
    ("controller", "Post /api/v1/namespaces/{namespace}/jobs/{name}/review"): "job.review",
    ("worker", "POST /api/v1/jobs/{job_id}/review"): "job.review",
    ("cli", "review"): "job.review",
    # J2: to-dos / messages / compact / fork / revert / interrupt / pause /
    # stop / kill / retry / session
    ("controller", "Get /api/v1/namespaces/{namespace}/jobs/{name}/todo"): "job.todo",
    ("worker", "GET /api/v1/jobs/{job_id}/todo"): "job.todo",
    ("controller", "Post /api/v1/namespaces/{namespace}/jobs/{name}/message"): "job.message",
    ("worker", "POST /api/v1/jobs/{job_id}/message"): "job.message",
    ("controller", "Post /api/v1/namespaces/{namespace}/jobs/{name}/compact"): "job.compact",
    ("worker", "POST /api/v1/jobs/{job_id}/compact"): "job.compact",
    ("controller", "Post /api/v1/namespaces/{namespace}/jobs/{name}/fork"): "job.fork",
    ("worker", "POST /api/v1/jobs/{job_id}/fork"): "job.fork",
    ("controller", "Post /api/v1/namespaces/{namespace}/jobs/{name}/revert"): "job.revert",
    ("controller", "Post /api/v1/namespaces/{namespace}/jobs/{name}/unrevert"): "job.unrevert",
    ("worker", "POST /api/v1/jobs/{job_id}/revert"): "job.revert",
    ("controller", "Post /api/v1/namespaces/{namespace}/jobs/{name}/interrupt"): "job.interrupt",
    ("worker", "POST /api/v1/jobs/{job_id}/interrupt"): "job.interrupt",
    ("controller", "Post /api/v1/namespaces/{namespace}/jobs/{name}/pause"): "job.pause",
    ("controller", "Post /api/v1/namespaces/{namespace}/jobs/{name}/resume"): "job.resume",
    ("worker", "POST /api/v1/jobs/{job_id}/pause"): "job.pause",
    ("controller", "Post /api/v1/namespaces/{namespace}/jobs/{name}/stop"): "job.stop",
    ("controller", "Post /api/v1/namespaces/{namespace}/jobs/{name}/kill"): "job.kill",
    ("worker", "POST /api/v1/jobs/{job_id}/kill"): "job.kill",
    ("cli", "kill"): "job.kill",
    ("controller", "Post /api/v1/namespaces/{namespace}/jobs/{name}/retry"): "job.retry",
    ("worker", "POST /api/v1/jobs/{job_id}/retry"): "job.retry",
    ("cli", "retry"): "job.retry",
    ("controller", "Get /api/v1/namespaces/{namespace}/jobs/{name}/session"): "job.session",
    ("controller", "Get /api/v1/namespaces/{namespace}/jobs/{name}/session/messages"): "job.session.messages",
    # J3: projects
    ("controller", "Get /api/v1/namespaces/{namespace}/agents/{name}/worker/projects"): "job.projects",
    ("cli", "projects"): "job.projects",
    ("crd", "Agent.spec.projects"): "Agent.projects",
    ("crd", "Project.spec.repos"): "Project.repos",
    ("crd", "Job.spec.project"): "Job.project",
    # J4: capacity + queueing + timeout
    ("crd", "Agent.spec.maxConcurrentJobs"): "Agent.maxConcurrentJobs",
    ("cli", "cancel"): "job.cancel",
    ("crd", "Job.spec.timeout"): "Job.timeout",
    # J5/J6: the worker's own surfaces, proxied by the controller
    ("controller", "Get /api/v1/namespaces/{namespace}/agents/{name}/worker/models"):
        "worker.models",
    ("controller", "Post /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/start"):
        "worker.auth",
    ("controller", "Get /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/status"):
        "worker.auth",
    ("controller", "Post /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/code"):
        "worker.auth",
    ("controller", "Post /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/cancel"):
        "worker.auth",
    ("controller", "Get /api/v1/namespaces/{namespace}/agents/{name}/worker/info"): "worker.info",
    ("controller", "Get /api/v1/namespaces/{namespace}/agents/{name}/worker/capabilities"):
        "worker.capabilities",
    ("controller", "Post /api/v1/namespaces/{namespace}/agents/{name}/worker/remote-control/enable"):
        "worker.remote-control",
    ("controller", "Post /api/v1/namespaces/{namespace}/agents/{name}/worker/remote-control/disable"):
        "worker.remote-control",
    ("controller", "Post /api/v1/namespaces/{namespace}/agents/{name}/quota/refresh"):
        "worker.quota",
    # J5/J6: CRD spec fields
    ("crd", "Agent.spec.engine"): "Agent.engine",
    ("crd", "Agent.spec.persistence"): "Agent.persistence",
    ("crd", "Job.spec.stallPolicy"): "Job.stallPolicy",
}

DEFER_NOTE = "KA-106 phase 2 (journeys J2-J11 / dashboard suite)"
J1_NOTE = {
    "job.status": "status vs Job CRD + worker status; conversation id vs mock invocation log",
    "job.create": "creation via POST; the job reaches the proven status",
    "job.result": "response text and usage vs the scripted scenario",
    "job.log": "log contains the engine-native result line",
    "job.events": "SSE carries one event per written file + Result",
    "job.files": "listing vs pod filesystem truth (kubectl exec ls)",
    "job.cat": "content vs scripted file + pod exec cat",
    "job.diff": "diff text and stat vs scripted file contents",
    "job.export": "tar.gz entries and bytes vs scripted files",
    "job.commit": "commit recorded in CRD status.worker.commit + actions[]",
    "job.actions": "actionRequests appended; status.actions[] recorded",
    "job.discard": "discarded file gone, kept file remains (pod fs truth)",
    "job.review": "review recorded in status.actions[] without error",
}

J2J4_NOTE = {
    "job.todo": "the /todo endpoint returns the scripted to-do list (read from the "
                "job log) + the to-do file",
    "job.message": "a message is 200, recorded in status.actions[] and carried on the worker",
    "job.compact": "compact records the compaction on the worker and in status.actions[]",
    "job.fork": "fork creates a child Job CR labelled kubeadp.io/forked-from with attach.jobId",
    "job.revert": "revert clears the worktree back to the base; unrevert restores it",
    "job.unrevert": "unrevert restores exactly the files the job wrote",
    "job.interrupt": "interrupt a running job records a Stopped/UserStopped condition",
    "job.pause": "pause a running job sets the worker status to paused; resume restores running",
    "job.resume": "resume a paused job sets the worker status back to running",
    "job.stop": "stop a running job: Completed + Stopped/UserStopped; a second stop is 400",
    "job.kill": "kill sets the worker status to killed and the job to Completed",
    "job.retry": "retry with a new prompt re-runs the job and replaces the result",
    "job.session": "session mirrors the worker status, engine and exit code",
    "job.session.messages": "the plain-text transcript carries the scripted result",
    "job.cancel": "cancel a queued retry -> recorded cancelled while waiting, not run",
    "job.projects": "worker project listing of the <workspace>/projects repos (wire keys: name/source/branch/head/checked_out_at); the default project (projects/workspace) and stray repos are not listed",
    "Agent.projects": "Agent -> Project attachment (spec.projects) drives which repos are checked out",
    "Project.repos": "Project repos[] each check out to ${WORKSPACE_DIR}/projects/<name> with the given git ref; the default project (projects/workspace) is not listed",
    "Job.project": "Job runs in the named repo (Job.spec.project) -> that repo checkout dir",
    "Agent.maxConcurrentJobs": "Agent concurrency limit -> Jobs beyond it wait Queued/AgentAtCapacity, admitted FIFO",
    "Job.timeout": "Job.spec.timeout -> worker max_runtime; an outlived run is stopped (Stopped/Timeout)",
}

# Notes for the J5/J6 capabilities (failure outcomes + worker-surface truth).
J5J6_NOTE = {
    "worker.models": "the worker's per-engine model list is non-empty on the first request "
                     "and never falls back across engines (server/mod.rs models_cmd); a job "
                     "error/quota 429 is classified distinctly (J5-01/J5-02) via /result",
    "worker.auth": "auth start returns an oauth link for a supporting engine (agy) or a 501 "
                   "naming the engine for the others -- never a start with neither link nor "
                   "code; expected to fail on the real product until native per-engine login "
                   "lands (KA-123)",
    "worker.info": "the worker's /info reports disk numbers that match the pod filesystem "
                   "(df), the global-instructions state (loaded/missing/not_configured), and "
                   "its mounts -- none of them empty or hidden",
    "worker.capabilities": "the per-engine capability table drives which surfaces the worker "
                           "supports; remote control is enabled for its own engine (agy) and "
                           "a 501 for the others (KA-123)",
    "worker.remote-control": "remote control enable/disable uses the Agent's OWN engine and is "
                             "explicitly unsupported (501) for the others -- never another "
                             "engine's binary; expected to fail on the real product until the "
                             "per-engine native endpoint lands (KA-123)",
    "worker.quota": "a quota refresh returns snapshots + a decision (data present), not an "
                    "empty response",
    "Agent.engine": "the session/worker runs the engine of its Agent (spec.engine), never "
                    "another engine's",
    "Agent.persistence": "with persistence a worker restart re-attaches the job (Running); "
                         "without it the job is marked lost (Failed/JobLost), never left Running",
    "Job.stallPolicy": "a stalled job is retried (backoff) and then ABORTED (Failed/JobStalled) "
                       "after spec.stallPolicy.maxRetries stalled attempts",
}


def build_rows(repo: str) -> list:
    rows = []

    # Merge all journeys' case mappings: a surface may be proven by more than
    # one journey (e.g. /result by J1 + J5, job status by J1 + J5).
    CASES: Dict[tuple, List[str]] = {}
    for _tbl in (J1, J2J4, J5J6):
        for _k, _v in _tbl.items():
            CASES.setdefault(_k, []).extend(_v)
    NOTE = {}
    NOTE.update(J1_NOTE)
    NOTE.update(J2J4_NOTE)
    NOTE.update(J5J6_NOTE)

    for method, pattern in mc.controller_routes(repo):
        surface = "%s %s" % (method, pattern)
        cases = CASES.get(("controller", surface))
        if cases:
            cap = CAPABILITY[("controller", surface)]
            rows.append({"kind": "controller", "surface": surface, "capability": cap,
                         "cases": list(cases), "note": NOTE[cap]})
        else:
            rows.append({"kind": "controller", "surface": surface,
                         "capability": "unproven.%s" % pattern.strip("/").split("/")[-1],
                         "status": "deferred", "note": DEFER_NOTE})

    for method, path in mc.worker_routes(repo):
        surface = "%s %s" % (method, path)
        cases = CASES.get(("worker", surface))
        if cases:
            cap = CAPABILITY[("worker", surface)]
            rows.append({"kind": "worker", "surface": surface, "capability": cap,
                         "cases": list(cases), "note": NOTE[cap]})
        else:
            rows.append({"kind": "worker", "surface": surface,
                         "capability": "unproven.%s" % path.strip("/").split("/")[-1],
                         "status": "deferred", "note": DEFER_NOTE})

    for kind, fields in mc.crd_spec_fields(repo).items():
        for field in fields:
            surface = "%s.spec.%s" % (kind, field)
            cases = CASES.get(("crd", surface))
            if cases:
                cap = CAPABILITY[("crd", surface)]
                rows.append({"kind": "crd", "surface": surface, "capability": cap,
                             "cases": list(cases), "note": NOTE[cap]})
            else:
                rows.append({"kind": "crd", "surface": surface,
                             "capability": "unproven.%s" % field,
                             "status": "deferred", "note": DEFER_NOTE})

    for cmd in mc.cli_commands(repo):
        cases = CASES.get(("cli", cmd))
        if cases:
            cap = CAPABILITY[("cli", cmd)]
            rows.append({"kind": "cli", "surface": cmd, "capability": cap,
                         "cases": list(cases), "note": NOTE[cap]})
        else:
            rows.append({"kind": "cli", "surface": cmd,
                         "capability": "unproven.%s" % cmd,
                         "status": "deferred", "note": DEFER_NOTE})

    for page in mc.dashboard_pages(repo):
        rows.append({"kind": "dashboard", "surface": page,
                     "capability": "unproven.dashboard.%s" % page.strip("/").split("/")[-1],
                     "status": "deferred",
                     "note": "KA-106 phase 2 (Playwright dashboard suite runs in-cluster)"})

    return rows


def render(repo: str = ROOT) -> str:
    """The full matrix document, freshly derived from the product sources."""
    return mc.dump_matrix({
        "meta": {
            "version": "1",
            "generated_by": "tests/system/matrix_gen.py",
            "sources": "charts/kubeadp/crds/*.yaml, internal/server/authz.go, "
                       "src/kubeadp-agent/docs/routes.json, "
                       "src/kubeadp-agent/docs/cli-reference.md, ui/src/App.tsx",
            "phase1_journey": "J1 (journeys/j1_job_files.py); all other rows deferred to KA-106 phase 2",
            "mock_fidelity": "unverified (no recorded real-engine samples exist under "
                             "mocks/samples/ and real engines were not run); mock wire "
                             "formats are derived from src/kubeadp-agent/src/engine "
                             "consumption code, which may drift from the real binaries",
        },
        "rows": build_rows(repo),
    })


def main(argv=None) -> int:
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--check", action="store_true", help="check the existing matrix, do not rewrite")
    ap.add_argument("--no-deferred", action="store_true", help="release gate: treat deferred rows as holes")
    args = ap.parse_args(argv)

    if not args.check:
        text = render(ROOT)
        rows = build_rows(ROOT)
        with open(MATRIX_PATH, "w") as f:
            f.write(text)
        print("wrote %s (%d rows)" % (MATRIX_PATH, len(rows)))

    # Re-parse from disk: the gate must validate the file, not the memory copy.
    # Case ids are discovered from the journey modules when they exist.
    case_ids = set()
    journeys = os.path.join(HERE, "journeys")
    if os.path.isdir(journeys):
        import importlib.util

        for fn in sorted(os.listdir(journeys)):
            if fn.endswith(".py") and not fn.startswith("_") and not fn.startswith("test"):
                spec = importlib.util.spec_from_file_location("gen_journey_" + fn[:-3],
                                                              os.path.join(journeys, fn))
                mod = importlib.util.module_from_spec(spec)
                spec.loader.exec_module(mod)
                for c in getattr(mod, "CASES", []):
                    case_ids.add(c.case_id)

    if args.no_deferred:
        with open(MATRIX_PATH) as f:
            doc = mc.parse_matrix(f.read())
        for row in doc.get("rows", []):
            if row.get("status") in ("deferred", "unsupported"):
                print("HOLE: %s %s is %s" % (row.get("kind"), row.get("surface"), row["status"]))
        deferred = [r for r in doc.get("rows", []) if r.get("status") in ("deferred", "unsupported")]
        if deferred:
            print("no-deferred gate: %d deferred/unsupported rows -> FAIL" % len(deferred))
            return 1

    holes = mc.check(MATRIX_PATH, ROOT, case_ids)
    if holes:
        for h in holes:
            print("HOLE: " + h)
        print("matrix check: %d holes -> FAIL" % len(holes))
        return 1
    print("matrix check: no holes (%d surfaces)" % sum(1 for _ in open(MATRIX_PATH)))
    return 0


if __name__ == "__main__":
    sys.exit(main())
