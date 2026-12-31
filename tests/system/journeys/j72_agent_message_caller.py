"""J72 - the agent-message caller: an agent that starts a run on
another agent through the mesh (caller=agent-message pairs of the
dimension model). The agent presents its projected kubeadp-mesh token
(server_builder.go:761, /var/run/secrets/kubeadp/mesh/token) to the
operator's job route; the run principal is authorized by the A2A
policy's jobs:start action (internal/server/handlers/job_handler.go
:321 authorizeRunJobStart, :1137 the refusal text).

Surfaces proven: the mesh token of a running agent authenticates as
that agent (a run principal), a policy without jobs:start refuses the
start with the product's message, a policy with jobs:start admits the
run, and the created run carries caller=agent-message with its
settings, read back from the cluster.

The stored object is checked before anything is waited for, so the
case fails fast where the product did not store what it accepted."""
from __future__ import annotations

import json

from framework import CaseSpec
from lib.cleanup import CleanupStack
from lib.wait import poll_until


def _terminal(ctx, name: str) -> str:
    obj = ctx.env.cluster.get("job", name, ctx.env.namespace) or {}
    return (obj.get("status") or {}).get("phase", "")


def _mesh_token(ctx, agent: str) -> str:
    pod = "%s-server-0" % agent
    return (ctx.env.cluster.exec_in_pod(
        pod, ctx.env.namespace,
        ["cat", "/var/run/secrets/kubeadp/mesh/token"]) or "").strip()


def _start_as(ctx, token: str, agent: str, proj: str):
    return ctx.env.rest.request(
        "POST", "/api/v1/namespaces/%s/jobs" % ctx.env.namespace,
        {"agentRef": {"name": agent}, "project": proj,
         "model": "mock-model-a", "description": "j72 agent-message run"},
        headers={"Authorization": "Bearer %s" % token})


def run_agent_message(ctx, engine):
    """One agent starts a run on another agent through the mesh."""
    ns = ctx.env.namespace
    team = "sys-j72-team-%s" % engine
    proj = "sys-j72-p-%s" % engine
    sender = "sys-j72-from-%s" % engine
    target = "sys-j72-to-%s" % engine
    with CleanupStack() as cleanup:
        # LIFO: the team goes last, after its member agents are gone.
        cleanup.add(lambda: ctx.env.cluster.delete_kind("team", team, ns),
                    "delete team " + team)
        cleanup.add(lambda: ctx.env.cluster.delete_agent(sender, ns),
                    "delete agent " + sender)
        cleanup.add(lambda: ctx.env.cluster.delete_agent(target, ns),
                    "delete agent " + target)
        cleanup.add(lambda: ctx.env.cluster.delete_project(proj, ns),
                    "delete project " + proj)
        cleanup.add(lambda: ctx.env.cluster.delete_kind(
                        "a2apolicy", "sys-j72-mesh-%s" % engine, ns),
                    "delete the mesh policy")

        ctx.env.cluster.create_project(
            proj, ns, {"displayName": "j72 agent message"})
        for name in (sender, target):
            ctx.env.cluster.create_agent(
                name, ns, {"engine": engine, "projects": [{"name": proj}],
                           "teamRef": {"name": team},
                           "workspaceDir": "/workspace"})

        stored_p = ((ctx.env.cluster.get("project", proj, ns) or {})
                    .get("spec") or {})
        ctx.assert_eq("j72.project.stored", stored_p.get("displayName", ""),
                      "j72 agent message",
                      detail="the project did not store its displayName")
        stored_a = ((ctx.env.cluster.get("agent", target, ns) or {})
                    .get("spec") or {})
        ctx.assert_eq("j72.agent.stored", stored_a.get("engine", ""), engine,
                      detail="the agent did not store its engine")

        # No policy yet: the mesh start is refused with the product's
        # message (the default-deny of the mesh). The sender publishes
        # its mesh token when its pod runs (the controller mounts it at
        # start, server_builder.go:761).
        tokens: list = []

        def _published():
            try:
                tok = _mesh_token(ctx, sender)
            except Exception:
                return ""
            tokens[:] = [tok]
            return bool(tok)

        try:
            poll_until(_published, timeout=240.0, interval=5.0,
                       desc="j72 mesh token of %s" % sender)
        except TimeoutError:
            ctx.fail("j72.mesh.token",
                     "the sender agent published no mesh token within 240s")
            return
        token = tokens[0]
        ctx.assert_regex("j72.mesh.token",
                         r"eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+",
                         token)
        code, _h, body = _start_as(ctx, token, target, proj)
        ctx.assert_eq("j72.mesh.denied.code", code, 403)
        ctx.assert_in("j72.mesh.denied.text", "jobs:start", body.decode())

        # The team's policy allows the sender the jobs:start action on
        # the target; the same start now admits the run.
        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1", "kind": "A2APolicy",
            "metadata": {"name": "sys-j72-mesh-%s" % engine,
                         "namespace": ns},
            "spec": {"rules": [{"name": "j72-jobs-start",
                                "effect": "Allow",
                                "from": {"principalKind": "agent",
                                         "agent": sender},
                                "to": {"principalKind": "agent",
                                       "agent": target},
                                "actions": ["jobs:start"]}]}})
        code, _h, body = _start_as(ctx, token, target, proj)
        ctx.assert_eq("j72.mesh.allowed.code", code, 201)
        job = ((json.loads(body.decode()) or {})
               .get("metadata", {}).get("name", ""))
        ctx.assert_regex("j72.mesh.allowed.job", r"[a-z0-9]([a-z0-9-]*[a-z0-9])?",
                         job)
        cleanup.add(lambda j=job: ctx.env.cluster.delete_job(j, ns),
                    "delete job " + job)

        try:
            poll_until(lambda: _terminal(ctx, job)
                       in ("Completed", "Failed", "Stopped"),
                       timeout=240.0, interval=5.0,
                       desc="j72 mesh job terminal")
        except TimeoutError:
            ctx.fail("j72.job.terminal", "phase=%r" % _terminal(ctx, job))
            return
        ctx.assert_in("j72.job.phase", _terminal(ctx, job),
                      ("Completed", "Failed", "Stopped"))
        ctx.surfaces.set_context(caller="agent-message", caller_role="admin")
        ctx.prove_run({"kind": "job", "name": job},
                      {"caller": "agent-message", "engine": engine,
                       "caller-role": "admin"})
        ctx.surfaces.set_context(caller="rest", caller_role="admin")


CASES = [
    CaseSpec("J72-01",
             "an agent starts a run on another agent through the mesh",
             "J72",
             "the mesh token authenticates the agent, the policy gate "
             "refuses without jobs:start and admits with it, and the run "
             "carries caller=agent-message",
             run_agent_message,
             engines=("opencode",)),
]
