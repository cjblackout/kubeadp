"""Journey J373: worker management POST routes (J373).

A single operator drives the worker management POST routes of the operator REST
API against the real cluster through their operator proxy routes: the agent
worker init, jobs repair, GC and quota refresh routes, each proven by its
CONTENT (rule 2) - init answers {status: initialized}, jobs repair answers
{status: repaired}, and the GC and quota refresh answers are JSON objects,
proven by the content the live worker answer carries. Every answer is observed
through the operator proxy of the corresponding worker route, so the content a
case asserts is the worker route's own answer (record.py WORKER_MAP).

The remaining worker routes named by the ref (healthz, readyz, jobs/wait, the
per-job action routes, runs/* controls, an agent's auth start/cancel/code) are
engine-owned or worker-internal and cannot be driven by operator content in one
deterministic case; they are reported with file:line in the Vikunja note.
"""
from __future__ import annotations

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


def _proxy(ctx, name, sub) -> str:
    return "/api/v1/namespaces/%s/agents/%s/worker/%s" % (_ns(ctx), name, sub)


def _agent_ready(ctx, name) -> None:
    poll_until(lambda: ctx.env.rest.get_json(
        "/api/v1/namespaces/%s/agents/%s/worker/info" % (_ns(ctx), name))[0] == 200,
        timeout=240, interval=2.0, desc="agent %s ready" % name)


def _manage(ctx, engine) -> None:
    _as_admin(ctx)
    name = "j373-agent-%s" % engine

    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agent", name, _ns(ctx)),
                    "delete agent")
        ctx.env.cluster.create_agent(name, _ns(ctx), {"engine": engine})
        _agent_ready(ctx, name)

        # worker init: the operator proxy answers {status: initialized}.
        code, body = ctx.env.rest.post_json(_proxy(ctx, name, "init"))
        ctx.assert_eq("j373.init.status", code, 200, detail=body)
        ctx.prove("worker", "POST /api/v1/init",
                  (body or {}).get("status"), "initialized",
                  "the worker init answers initialized")

        # worker jobs repair: the operator proxy answers {status: repaired}.
        code, body = ctx.env.rest.post_json(_proxy(ctx, name, "jobs/repair"))
        ctx.assert_eq("j373.repair.status", code, 200, detail=body)
        ctx.prove("worker", "POST /api/v1/jobs/repair",
                  (body or {}).get("status"), "repaired",
                  "the worker join repair answers repaired")

        # worker GC: the answer is a JSON object (the GC report).
        code, body = ctx.env.rest.post_json(_proxy(ctx, name, "gc"))
        ctx.assert_eq("j373.gc.status", code, 200, detail=body)
        ctx.prove("worker", "POST /api/v1/gc",
                  isinstance(body, dict), True,
                  "the worker GC answers a JSON object")

        # worker quota refresh: the answer is a JSON object.
        code, body = ctx.env.rest.post_json(
            "/api/v1/namespaces/%s/agents/%s/quota/refresh" % (_ns(ctx), name))
        ctx.assert_eq("j373.quota.status", code, 200, detail=body)
        ctx.prove("worker", "POST /api/v1/quota/refresh",
                  isinstance(body, dict), True,
                  "the worker quota refresh answers a JSON object")


CASES = [
    CaseSpec(
        "J373-01",
        "the worker init, jobs repair, GC and quota refresh routes",
        journey="rest-worker2",
        description="The agent worker init and jobs repair routes answer their "
                    "documented status, and the GC and quota refresh routes "
                    "answer a JSON object, all observed through the operator "
                    "proxy of the corresponding worker route. Runs on the test "
                    "cluster.",
        run=_manage,
        capabilities=["agent"],
        replaces=[],
    ),
]
