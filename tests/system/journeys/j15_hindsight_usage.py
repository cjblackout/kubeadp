"""Journey J15: memory of a session, and token usage per engine.

Covers:
- A Project that turns memory off turns it off for its sessions
- The token usage of a job, as the model of each engine reported it
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec
from lib.cleanup import CleanupStack
from lib.wait import poll_until
from truth import job_worker

PROJECT = "j15-proj"
AGENT = "j15-agent"
SESSION = "j15-sess"
USAGE = "j9_usage"
USAGE_IN, USAGE_OUT = 2048, 256


def run_memory_off(ctx, engine) -> None:
    ns = ctx.env.namespace
    # A deleted project goes only after its last agent: every engine has its own.
    project, agent, session = ("%s-%s" % (n, engine) for n in (PROJECT, AGENT, SESSION))
    base = f"/api/v1/namespaces/{ns}"
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.rest.delete(f"{base}/projects/{project}"), "delete project")
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "delete agent")
        cleanup.add(lambda: ctx.env.rest.delete(f"{base}/agentsessions/{session}"), "delete session")
        code, _ = ctx.env.rest.post_json(f"{base}/projects", {"name": project, "hindsight": {"enabled": False}})
        ctx.assert_eq("project.create.code", code, 201)
        # The create's effect: the Project exists with hindsight disabled.
        proj = ctx.env.cluster.get("project", project, ns) or {}
        ctx.prove("rest", "POST " + base + "/projects",
                  ((proj.get("spec") or {}).get("hindsight") or {}).get("enabled"), False,
                  "project.crd.hindsight-off")
        ctx.env.cluster.create_agent(agent, ns, {"engine": engine, "hosts": ["sessions"],
                                                 "projects": [{"name": project}]})
        code, _ = ctx.env.rest.post_json(f"{base}/agentsessions", {
            "name": session, "agentName": agent, "project": project, "model": "mock-model-a", "spec": {"acceptTerms": True}})
        ctx.assert_eq("session.create.code", code, 201)

        def _status():
            return (ctx.env.cluster.get("agentsession", session, ns) or {}).get("status") or {}

        try:
            poll_until(lambda: _status().get("effective") is not None, timeout=2.0 if ctx.env.mode == "stub" else 90.0,
                       interval=2.0, desc=f"effective settings of session {session}")
        except TimeoutError:
            ctx.assert_true("session.effective.present", False, "status=%r" % _status())
        ctx.assert_eq("session.bank", _status().get("hindsightBank") or "", "")


def run_token_usage_per_engine(ctx, engine) -> None:
    job = ctx.env.create_job(ctx.case.case_id, engine, USAGE, "scenario:%s" % USAGE)
    crd = ctx.env.cluster.get("job", job["metadata"]["name"], ctx.env.namespace) or {}
    ctx.assert_eq("job.phase", (crd.get("status") or {}).get("phase"), "Completed")
    usage = job_worker(crd).get("usage") or {}
    ctx.assert_eq("usage.input", usage.get("input"), USAGE_IN)
    ctx.assert_eq("usage.output", usage.get("output"), USAGE_OUT)


CASES = [
    CaseSpec(
        case_id="J15-01",
        title="A project turns the memory of its sessions off",
        journey="J15",
        description="Create a project with memory off and a session in it; the session has no memory bank",
        run=run_memory_off,
    ),
    CaseSpec(
        case_id="J15-02",
        title="Token usage per engine",
        journey="J15",
        description="The usage of a finished job equals what the model of the engine reported",
        run=run_token_usage_per_engine,
    ),
]
