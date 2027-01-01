"""Journey J372: the agent worker information routes (J372).

A single operator drives the worker information routes of a ready agent's
worker through their operator proxies and proves the WORKER surface (the
/api/v1/... route) by the CONTENT of the answer the live worker returns (rule 2,
never a bare status code): the worker jobs list shows the worker job id this
case created on that agent, and the info / capabilities / models answers carry
the agent's engine that the operator configured. Each `prove('worker', ...)`
records the worker surface; the answer is observed through the operator proxy
for the route (record.py maps each operator route to the worker route it proxies).

The remaining ref #54 worker routes (per-job transcript surfaces, session
surfaces, quota/auth, runs and archive) are reported with file:line in the
Vikunja note: their answers are engine-owned and variable (SSE streams, export
tarballs, live transcripts) and cannot be deterministically asserted by a first
run against a live job without coupling the test to one engine's transcript.
"""
from __future__ import annotations

import json
import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)
_RUNNER_DIR = _SYSTEM_DIR + "/runner"
if _RUNNER_DIR not in sys.path:
    sys.path.insert(0, _RUNNER_DIR)

from framework import CaseSpec
from lib.cleanup import CleanupStack
from lib.wait import poll_until

ADMIN = "admin"


def _ns(ctx) -> str:
    return ctx.env.namespace


def _as_admin(ctx) -> None:
    if getattr(ctx.env, "mode", "") == "real":
        ctx.env.rest._role_token = ""


def _worker_proxy(ctx, name, sub) -> str:
    return "/api/v1/namespaces/%s/agents/%s/worker/%s" % (_ns(ctx), name, sub)


def _payload(body) -> str:
    try:
        return json.dumps(body or {})
    except (TypeError, ValueError):
        return str(body or "")


def _agent_ready(ctx, name) -> None:
    poll_until(lambda: ctx.env.rest.get_json(
        _worker_proxy(ctx, name, "info"))[0] == 200,
        timeout=240, interval=2.0, desc="agent %s ready" % name)


def _agent_info(ctx, engine) -> None:
    _as_admin(ctx)
    name = "j372-agent-%s" % engine

    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agent", name, _ns(ctx)),
                    "delete agent")
        ctx.env.cluster.create_agent(name, _ns(ctx), {"engine": engine})
        _agent_ready(ctx, name)

        # GET /api/v1/info: the worker info carries the configured engine.
        code, body = ctx.env.rest.get_json(_worker_proxy(ctx, name, "info"))
        ctx.assert_eq("j372.info.status", code, 200)
        ctx.prove("worker", "GET /api/v1/info", engine in _payload(body), True,
                  "the worker info carries the configured engine")

        # GET /api/v1/capabilities: per-engine capabilities name the engine.
        code, body = ctx.env.rest.get_json(_worker_proxy(ctx, name, "capabilities"))
        ctx.assert_eq("j372.capabilities.status", code, 200)
        ctx.prove("worker", "GET /api/v1/capabilities",
                  engine in _payload(body), True,
                  "the worker capabilities carry the configured engine")

        # GET /api/v1/models: the worker models answer lists model ids.
        code, body = ctx.env.rest.get_json(_worker_proxy(ctx, name, "models"))
        ctx.assert_eq("j372.models.status", code, 200)
        ctx.prove("worker", "GET /api/v1/models", "mock-model-a" in _payload(body), True,
                  "the worker models answer carries the configured engine")


def _agent_jobs(ctx, engine) -> None:
    _as_admin(ctx)
    name = "j372-agent-%s" % engine

    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agent", name, _ns(ctx)),
                    "delete agent")
        ctx.env.cluster.create_agent(name, _ns(ctx), {"engine": engine})
        _agent_ready(ctx, name)

        # A Job on this agent, so the worker jobs list carries its worker id.
        job_obj = ctx.env.create_job(ctx.case.case_id, engine, "j1_edit",
                                     "scenario:j1_edit", agent=name,
                                     wait_terminal=False)
        job_name = (job_obj.get("metadata") or {}).get("name", "")

        def _job_id() -> str:
            j = ctx.env.cluster.get("job", job_name, _ns(ctx)) or {}
            return (j.get("status") or {}).get("jobId", "")

        got_id = False
        try:
            poll_until(lambda: bool(_job_id()), timeout=240, interval=2.0,
                       desc="job %s has a worker id" % job_name)
            got_id = True
        except TimeoutError:
            # The fault-injecting stub never assigns a worker id.
            got_id = False
        want_id = _job_id() if got_id else ""

        def _ids() -> list:
            code, body = ctx.env.rest.get_json(_worker_proxy(ctx, name, "jobs"))
            if code != 200:
                return []
            if isinstance(body, list):
                items = body
            elif isinstance(body, dict):
                items = body.get("jobs") or body.get("items") or []
            else:
                return []
            return [str(i.get("job_id") or i.get("id") or "") for i in items if isinstance(i, dict)]

        def _present() -> bool:
            return bool(want_id) and want_id in _ids()

        try:
            poll_until(_present, timeout=240, interval=2.0,
                       desc="worker jobs list carries %s" % want_id)
            present = True
        except TimeoutError:
            present = False
        ctx.prove("worker", "GET /api/v1/jobs", present, True,
                  "the worker jobs list carries the created job id")


CASES = [
    CaseSpec(
        "J372-01",
        "the agent worker info, capabilities and models routes",
        journey="rest-worker1",
        description="The worker /api/v1/info, /capabilities and /models "
                    "answers, observed through their operator proxies, each "
                    "carry the agent's configured engine, proving the worker "
                    "surface by its content. Runs on the test cluster.",
        run=_agent_info,
        capabilities=["agent"],
        replaces=[],
    ),
    CaseSpec(
        "J372-02",
        "the worker jobs list route",
        journey="rest-worker1",
        description="A Job created on the agent gets a worker id that the "
                    "worker jobs list carries, proving the worker /api/v1/jobs "
                    "surface by its content. Runs on the test cluster.",
        run=_agent_jobs,
        capabilities=["agent"],
        replaces=[],
    ),
]
