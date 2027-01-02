# Copyright Contributors to the kubeadp project
"""J580 - a healthy deployment's steady-state condition surfaces.

A user provisions an Agent that hosts jobs and sessions, runs a Job on it and
creates a session on it. Four of the #62 condition states are guaranteed for
a healthy deployment and are proven here by reading the recorded status
conditions the controllers wrote:

- the Agent's configuration is valid (ConfigValid True/ValidWorkerConfig,
  agent_controller.go)
- the Agent's Deployment is reconciled and ready (DeploymentReady
  True/DeploymentReady, agent_controller.go)
- the Job was handed to the worker and started (Ready True/WorkerJobStarted,
  job_direct_submit.go)
- the session's status was mirrored from the supervisor (Supervised
  True/Synchronized, agentsession_controller.go)

Every check reads the recorded status conditions, never what the case posted.
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from runner.truth import DEFAULT_MODEL, DEFAULT_PROJECT  # noqa: E402
from lib.wait import poll_until  # noqa: E402

AGENT = "j580-orchestrator"


def _cond(obj, ctype):
    for c in (((obj or {}).get("status") or {}).get("conditions") or []):
        if c.get("type") == ctype:
            return c
    return None


def _wait_cond(ctx, obj_getter, ctype, want_status, want_reason,
               timeout_s=180.0):
    """Poll until a condition carries the wanted status+reason."""
    if getattr(ctx.env, "mode", "") == "stub":
        timeout_s = min(timeout_s, 1.0)
    last = [None]

    def _check():
        c = _cond(obj_getter(), ctype)
        last[0] = c
        if c and c.get("status") == want_status and c.get("reason") == want_reason:
            return c
        return None

    try:
        return poll_until(_check, timeout=timeout_s, interval=2.0,
                          desc="%s=%s/%s" % (ctype, want_status, want_reason))
    except TimeoutError:
        return last[0]


def _agent(ctx):
    return ctx.env.cluster.get("agent", AGENT, ctx.env.namespace) or {}


def _session(ctx, name):
    return ctx.env.cluster.get("agentsession", name, ctx.env.namespace) or {}


def _job(ctx, name):
    return ctx.env.cluster.get("job", name, ctx.env.namespace) or {}


def run_healthy(ctx, engine):
    ns = ctx.env.namespace
    esuf = engine.lower().replace("-", "")
    session = "j580-sess-%s" % esuf

    ctx.env.cluster.create_agent(AGENT, ns, {"hosts": ["jobs", "sessions"],
                                             "engine": engine})
    try:
        # 1. A valid Agent configuration and a reconciled, ready Deployment.
        cfg = _wait_cond(ctx, _agent, "ConfigValid", "True", "ValidWorkerConfig")
        ctx.prove_condition("agent", "ConfigValid",
                            (cfg or {}).get("status"),
                            (cfg or {}).get("reason"),
                            cfg, "agent.config_valid")
        deploy = _wait_cond(ctx, _agent, "DeploymentReady", "True", "DeploymentReady")
        ctx.prove_condition("agent", "DeploymentReady",
                            (deploy or {}).get("status"),
                            (deploy or {}).get("reason"),
                            deploy, "agent.deployment_ready")

        # 2. A Job that the operator starts is handed to the worker.
        job = ctx.env.create_job("J580-01", engine, "noop", "scenario:noop",
                                 agent=AGENT, wait_terminal=False)
        jname = (job.get("metadata") or {}).get("name", "")
        ctx.prove("rest", "POST /jobs",
                  ((job.get("spec") or {}).get("agentRef") or {}).get("name"),
                  AGENT, label="j580.job.created")
        started = _wait_cond(ctx, lambda: _job(ctx, jname),
                             "Ready", "True", "WorkerJobStarted")
        ctx.prove_condition("job", "Ready",
                            (started or {}).get("status"),
                            (started or {}).get("reason"),
                            started, "job.worker_job_started")

        # 3. A session created on the Agent is mirrored from its supervisor.
        body = {
            "name": session,
            "agentName": AGENT,
            "project": DEFAULT_PROJECT,
            "model": DEFAULT_MODEL,
            "spec": {"acceptTerms": True, "sandbox": True},
        }
        code, resp = ctx.env.rest.post_json(
            "/api/v1/namespaces/%s/agentsessions" % ns, body)
        ctx.assert_eq("j580.session.create.code", code, 201,
                      detail=(resp or {}).get("detail"))
        synced = _wait_cond(ctx, lambda: _session(ctx, session),
                            "Supervised", "True", "Synchronized")
        ctx.prove_condition("agentsession", "Supervised",
                            (synced or {}).get("status"),
                            (synced or {}).get("reason"),
                            synced, "session.supervised_synchronized")
    finally:
        ctx.env.cluster.delete_kind("agentsession", session, ns)


CASES = [
    CaseSpec(case_id="J580-A",
             title="a healthy deployment's steady-state condition surfaces",
             journey="J580",
             description="an Agent hosting jobs and sessions, a Job started on "
                         "it and a session mirrored from its supervisor produce "
                         "the steady-state conditions: ConfigValid "
                         "True/ValidWorkerConfig, DeploymentReady "
                         "True/DeploymentReady, Ready True/WorkerJobStarted and "
                         "Supervised True/Synchronized",
             run=run_healthy),
]
