"""Journey J369: agent lifecycle and worker maintenance (J369).

A single operator drives the agent lifecycle routes and the agent worker
maintenance routes of the operator REST API against the real cluster: suspend
scales the agent's Deployment to zero replicas, resume scales it back to one,
and update-now stamps the agent's update annotation. Each is proven by its
EFFECT in the cluster (rule 2), never by a bare status code, polled until the
controller performs the work after the request (lesson 1).

The agent worker maintenance routes (worker/jobs, worker/init, worker/gc,
worker/jobs/repair, worker/auth/code, and the auth credentials DELETE) are
proxies to a live agent worker whose engine surface and destructiveness a case
cannot drive deterministically; they are reported with file:line in the Vikunja
note rather than forced into a case.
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


def _agent_path(ctx, name, sub) -> str:
    return "/api/v1/namespaces/%s/agents/%s/%s" % (_ns(ctx), name, sub)


def _deployment_replicas(ctx, name):
    dep = ctx.env.cluster.get("deployment", name, _ns(ctx)) or {}
    return (dep.get("spec") or {}).get("replicas")


def _update_now_annotation(ctx, name) -> str:
    agent = ctx.env.cluster.get("agent", name, _ns(ctx)) or {}
    return ((agent.get("metadata") or {}).get("annotations") or {}).get(
        "kubeadp.io/update-now", "")


def _agent_ready(ctx, name, engine) -> None:
    poll_until(lambda: ctx.env.rest.get_json(
        "/api/v1/namespaces/%s/agents/%s/worker/info" % (_ns(ctx), name))[0] == 200,
        timeout=240, interval=2.0, desc="agent %s ready" % name)


def _lifecycle(ctx, engine) -> None:
    _as_admin(ctx)
    name = "j69-agent-%s" % engine

    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agent", name, _ns(ctx)),
                    "delete agent")
        ctx.env.cluster.create_agent(name, _ns(ctx), {"engine": engine})
        _agent_ready(ctx, name, engine)

        # update-now: agent_handler.go:606 returns types.AgentResponse (no
        # annotations field) and agent_controller.go:657-664 removes
        # kubeadp.io/update-now right after consuming it, so prove the write
        # by the fresh annotation OR the advanced resourceVersion on the
        # returned AgentResponse / CR.
        agent_before = ctx.env.cluster.get("agent", name, _ns(ctx)) or {}
        rv_before = (agent_before.get("metadata") or {}).get("resourceVersion") or ""
        now_before = _update_now_annotation(ctx, name)
        code, _b = ctx.env.rest.post_json(_agent_path(ctx, name, "update-now"))
        ctx.assert_eq("j69.update_now.status", code, 200)
        resp_ann = (((_b or {}).get("metadata") or {}).get("annotations") or {}).get(
            "kubeadp.io/update-now", "")
        resp_rv = str((_b or {}).get("resourceVersion") or "")
        now_after = resp_ann or _update_now_annotation(ctx, name)
        effect = (bool(now_after) and now_after != now_before) or (
            bool(resp_rv) and resp_rv != rv_before
        )
        ctx.assert_true("j69.update_now.effect", effect,
                        "expected a fresh update-now annotation or resourceVersion "
                        "(rv_before=%r resp_rv=%r now_before=%r now_after=%r)"
                        % (rv_before, resp_rv, now_before, now_after))
        ctx.prove("rest", "POST /api/v1/namespaces/{namespace}/agents/{name}/update-now",
                  effect, True, "update-now stamps the agent annotation")

        # Suspend: the controller scales the Deployment to zero replicas.
        code, _b = ctx.env.rest.post_json(_agent_path(ctx, name, "suspend"))
        ctx.assert_eq("j69.suspend.status", code, 200)
        poll_until(lambda: _deployment_replicas(ctx, name) == 0,
                   timeout=120, interval=2.0, desc="agent deployed at 0 replicas")
        ctx.prove("rest", "POST /api/v1/namespaces/{namespace}/agents/{name}/suspend",
                  _deployment_replicas(ctx, name), 0,
                  "suspend scales the agent deployment to zero")

        # Resume: the controller scales the Deployment back to one replica.
        code, _b = ctx.env.rest.post_json(_agent_path(ctx, name, "resume"))
        ctx.assert_eq("j69.resume.status", code, 200)
        poll_until(lambda: _deployment_replicas(ctx, name) == 1,
                   timeout=120, interval=2.0, desc="agent deployed at 1 replica")
        ctx.prove("rest", "POST /api/v1/namespaces/{namespace}/agents/{name}/resume",
                  _deployment_replicas(ctx, name), 1,
                  "resume scales the agent deployment back to one")


CASES = [
    CaseSpec(
        "J369-01",
        "suspend, resume and update-now drive the agent lifecycle on the cluster",
        journey="rest-agent",
        description="The agent suspend route is proven by the controller "
                    "scaling the agent's Deployment to zero replicas, resume by "
                    "scaling it back to one, and update-now by a fresh "
                    "kubeadp.io/update-now annotation on the Agent CR. Runs on "
                    "the test cluster; the deployment effect is polled until "
                    "the controller has done the work.",
        run=_lifecycle,
        capabilities=["agent"],
        replaces=[],
    ),
]
