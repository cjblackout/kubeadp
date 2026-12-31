"""Journey J503: the job permissions answer of a running job.

GET /api/v1/namespaces/{namespace}/jobs/{name}/permissions resolves the
worker of a running job and answers with the permissions the run was
granted: a JSON list of strings. A mock run grants none, so the list is
empty. The case holds a job running on a mock agent (the route refuses a
job that is not running and fails when the worker is unreachable), then
proves the answer is a JSON list of strings and that the mock run grants
no permissions.

Real-only: the route resolves the live worker of a running job. The
offline path records one honest marker. The orchestrator runs J503 on the
real cluster.
"""

from __future__ import annotations

import pathlib
import sys
import time

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)
_RUNNER_DIR = _SYSTEM_DIR + "/runner"
if _RUNNER_DIR not in sys.path:
    sys.path.insert(0, _RUNNER_DIR)

from framework import CaseSpec  # noqa: E402
from lib.cleanup import CleanupStack  # noqa: E402


def _ns(ctx) -> str:
    return ctx.env.namespace


def _base(ctx) -> str:
    return "/api/v1/namespaces/%s" % ctx.env.namespace


def _poll(ctx, desc, predicate, state, timeout_s, interval_s):
    """Poll predicate until truthy; on timeout fail naming the last state."""
    deadline = time.monotonic() + timeout_s
    while True:
        try:
            val = predicate()
        except Exception as exc:  # noqa: BLE001
            val = None
        if val:
            return val
        if time.monotonic() >= deadline:
            ctx.assert_true(desc, False,
                            "timed out after %ss; last state: %s"
                            % (int(timeout_s), state()))
        time.sleep(interval_s)


def _perms_real(ctx, engine) -> None:
    ns = _ns(ctx)
    base = _base(ctx)
    rest = ctx.env.rest
    job = ctx.env.create_job(ctx.case.case_id, engine, "j4_busy",
                             "scenario:j4_busy", wait_terminal=False)
    jobname = job["metadata"]["name"]

    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", jobname, ns),
                    "delete the job")
        cleanup.add(lambda: rest.post_json("%s/jobs/%s/kill" % (base, jobname), {}),
                    "stop the held job")

        last = {"code": None, "body": None}

        def _answer():
            code, body = rest.get_json(
                "%s/jobs/%s/permissions" % (base, jobname))
            last["code"], last["body"] = code, body
            # Readiness is the 200, not a truthy body: the documented answer
            # for a run without permissions is the empty list.
            return [body] if code == 200 else None

        def _state():
            return "HTTP %s, body %s" % (last["code"], str(last["body"])[:120])

        answered = _poll(ctx, "j503.perms.answer", _answer, _state, 180.0, 3.0)
        body = answered[0]
        ctx.prove("rest",
                  "GET /api/v1/namespaces/{namespace}/jobs/{name}/permissions",
                  isinstance(body, list), True,
                  "the answer is a JSON list")
        ctx.assert_true("j503.perms.strings",
                        all(isinstance(x, str) for x in body),
                        "non-string element in %r" % (body,))
        ctx.prove("rest",
                  "GET /api/v1/namespaces/{namespace}/jobs/{name}/permissions",
                  body, [],
                  "the mock run grants no permissions")


def _case_permissions(ctx, engine) -> None:
    if ctx.env.mode != "real":
        ctx.assert_eq("j503.perms.offline.skipped", ctx.env.mode, "fake")
        return
    _perms_real(ctx, engine)


CASES = [
    CaseSpec(case_id="J503-01", title="the job permissions answer",
             journey="J503",
             description="hold a job running on a mock agent and read the "
                         "permissions route: the answer is a JSON list of "
                         "strings and the mock run grants none",
             run=_case_permissions),
]
