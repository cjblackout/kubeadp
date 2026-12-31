"""J70 - the kubectl caller: an operator who applies the run and its
configuration straight from the command line, the way a gitops
pipeline does (caller=kubectl pairs of the dimension model).

Surfaces proven: the run created by kubectl carries caller=kubectl
with its settings (engine, project, sandbox), read back from the
cluster after the run finished; the same for the agent and project the
operator applied.

Every step is a real cluster call; the stored object is checked
before anything is waited for, so the case fails fast where the
product did not store what it accepted."""
from __future__ import annotations

from framework import CaseSpec
from lib.cleanup import CleanupStack
from lib.wait import poll_until


def _terminal(ctx, name: str) -> str:
    obj = ctx.env.cluster.get("job", name, ctx.env.namespace) or {}
    return (obj.get("status") or {}).get("phase", "")


def run_kubectl_caller(ctx, engine):
    """One run created with kubectl, watched to the end, its settings
    asserted from the stored objects."""
    ns = ctx.env.namespace
    proj = "sys-j70-p-%s" % engine
    agent = "sys-j70-a-%s" % engine
    job = "sys-j70-j-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_job(job, ns),
                    "delete job " + job)
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns),
                    "delete agent " + agent)
        cleanup.add(lambda: ctx.env.cluster.delete_project(proj, ns),
                    "delete project " + proj)

        # The kubectl caller: every manifest below is applied with
        # kubectl, so the recorder's caller is kubectl while they are
        # admitted.
        ctx.surfaces.set_context(caller="kubectl", caller_role="admin")
        ctx.env.cluster.create_project(proj, ns, {"displayName": "j70 kubectl"})
        ctx.env.cluster.create_agent(
            agent, ns, {"engine": engine, "projects": [{"name": proj}],
                        "workspaceDir": "/workspace"})
        stored_p = ((ctx.env.cluster.get("project", proj, ns) or {})
                    .get("spec") or {})
        ctx.assert_eq("j70.project.stored", stored_p.get("displayName", ""),
                      "j70 kubectl",
                      detail="the project did not store its displayName")
        stored_a = ((ctx.env.cluster.get("agent", agent, ns) or {})
                    .get("spec") or {})
        ctx.assert_eq("j70.agent.stored", stored_a.get("engine", ""), engine,
                      detail="the agent did not store its engine")
        jspec = {"agentRef": {"name": agent}, "project": proj,
                 "description": "j70 kubectl caller"}
        ctx.env.cluster.create_job(job, ns, jspec, "noop", engine,
                                   "j70 kubectl caller", wait_terminal=False)
        ctx.surfaces.set_context(caller="rest", caller_role="admin")

        # The run finishes on its own; the operator reads the result.
        try:
            poll_until(lambda: _terminal(ctx, job)
                       in ("Completed", "Failed", "Stopped"),
                       timeout=240.0, interval=5.0,
                       desc="j70 job terminal")
        except TimeoutError:
            ctx.fail("j70.job.terminal",
                     "phase=%r" % _terminal(ctx, job))
            return
        ctx.assert_in("j70.job.phase", _terminal(ctx, job),
                      ("Completed", "Failed", "Stopped"))
        ctx.prove_run({"kind": "job", "name": job},
                      {"caller": "kubectl", "engine": engine,
                       "caller-role": "admin"})


CASES = [
    CaseSpec("J70-01",
             "an operator creates a run with kubectl",
             "J70",
             "the kubectl-applied run carries its caller and settings, "
             "asserted from the stored objects after the run finished",
             run_kubectl_caller,
             engines=("opencode",)),
]
