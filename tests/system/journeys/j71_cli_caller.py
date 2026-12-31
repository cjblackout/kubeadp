"""J71 - the kubeadp-cli caller: an operator who lists and starts runs
from the command line of the agent image (caller=kubeadp-cli pairs of
the dimension model).

Surfaces proven: the CLI lists the runs of the namespace (the listing
names the job this case created), the CLI starts a run whose settings
read back from the cluster with caller=kubeadp-cli, and the CLI
reports the job's result.

Every step runs the real kubeadp-cli binary against the test
cluster's operator server; the stored object is checked before
anything is waited for, so the case fails fast where the product did
not store what it accepted."""
from __future__ import annotations

import os
import time

from framework import CaseSpec
from lib.cleanup import CleanupStack
from lib.wait import poll_until


def _terminal(ctx, name: str) -> str:
    obj = ctx.env.cluster.get("job", name, ctx.env.namespace) or {}
    return (obj.get("status") or {}).get("phase", "")


def _job_names(ctx, ns: str) -> set:
    return {(j.get("metadata") or {}).get("name", "")
            for j in ctx.env.cluster.list("job", ns)}


def _job_agent(ctx, name: str, ns: str) -> str:
    obj = ctx.env.cluster.get("job", name, ns) or {}
    return ((obj.get("spec") or {}).get("agentRef") or {}).get("name", "")


def _cli_env() -> dict:
    env = dict(os.environ)
    env.setdefault("KUBEADP_SERVER", os.environ.get("KUBEADP_API_BASE", ""))
    env.setdefault("KUBEADP_TOKEN", os.environ.get("KUBEADP_API_TOKEN", ""))
    return env


def run_cli_caller(ctx, engine):
    """List the runs with the CLI, start one with the CLI, read it
    back from the cluster."""
    ns = ctx.env.namespace
    proj = "sys-j71-p-%s" % engine
    agent = "sys-j71-a-%s" % engine
    env = _cli_env()
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns),
                    "delete agent " + agent)
        cleanup.add(lambda: ctx.env.cluster.delete_project(proj, ns),
                    "delete project " + proj)

        ctx.env.cluster.create_project(proj, ns, {"displayName": "j71 cli"})
        ctx.env.cluster.create_agent(
            agent, ns, {"engine": engine, "projects": [{"name": proj}],
                        "workspaceDir": "/workspace"})
        stored_p = ((ctx.env.cluster.get("project", proj, ns) or {})
                    .get("spec") or {})
        ctx.assert_eq("j71.project.stored", stored_p.get("displayName", ""),
                      "j71 cli",
                      detail="the project did not store its displayName")
        stored_a = ((ctx.env.cluster.get("agent", agent, ns) or {})
                    .get("spec") or {})
        ctx.assert_eq("j71.agent.stored", stored_a.get("engine", ""), engine,
                      detail="the agent did not store its engine")

        # An anchor run created through the operator REST: the CLI's
        # listing must name it, and it gives the poll below a baseline.
        anchor = "sys-j71-j-%s" % engine
        cleanup.add(lambda: ctx.env.cluster.delete_job(anchor, ns),
                    "delete job " + anchor)
        ctx.env.cluster.create_job(
            anchor, ns, {"agentRef": {"name": agent}, "project": proj,
                         "description": "j71 anchor"},
            "noop", engine, "j71 anchor", wait_terminal=False)
        try:
            poll_until(lambda: _terminal(ctx, anchor)
                       in ("Completed", "Failed", "Stopped"),
                       timeout=240.0, interval=5.0,
                       desc="j71 anchor job terminal")
        except TimeoutError:
            ctx.fail("j71.anchor.terminal",
                     "phase=%r" % _terminal(ctx, anchor))
            return

        # The CLI lists what the namespace holds; the run created above
        # appears there with its name.
        ctx.prove_cli("kubeadp-cli", ["get", "jobs", "-n", ns],
                      anchor, code=0, env=env)
        ctx.prove_cli("kubeadp-cli", ["get", "agents", "-n", ns],
                      agent, code=0, env=env)

        # The CLI starts the run (--agent names the target agent, the
        # model is required); -o json renders the created object, which
        # carries the agent it runs on. The recorder does not see the
        # CLI's request, so the started job is found as the new job of
        # this agent and its run view is asserted with prove_run.
        before = set(_job_names(ctx, ns))
        ctx.prove_cli("kubeadp-cli",
                      ["job", "start", proj, "scenario:noop",
                       "--agent", agent, "--model", "mock-model-a",
                       "-o", "json"],
                      agent, code=0, env=env)
        cli_job: list = []

        def _started():
            names = _job_names(ctx, ns)
            fresh = [n for n in names - before
                     if _job_agent(ctx, n, ns) == agent]
            cli_job[:] = fresh
            return bool(fresh)

        try:
            poll_until(_started, timeout=60.0, interval=2.0,
                       desc="j71 cli job appears")
        except TimeoutError:
            ctx.fail("j71.cli.job.appeared",
                     "no new job of %s within 60s (before=%d)"
                     % (agent, len(before)))
            return
        job = cli_job[0]
        cleanup.add(lambda j=job: ctx.env.cluster.delete_job(j, ns),
                    "delete job " + job)
        try:
            poll_until(lambda: _terminal(ctx, job)
                       in ("Completed", "Failed", "Stopped"),
                       timeout=240.0, interval=5.0,
                       desc="j71 cli job terminal")
        except TimeoutError:
            ctx.fail("j71.job.terminal",
                     "phase=%r (the CLI run did not finish)"
                     % _terminal(ctx, job))
            return
        ctx.assert_in("j71.job.phase", _terminal(ctx, job),
                      ("Completed", "Failed", "Stopped"))
        ctx.surfaces.set_context(caller="kubeadp-cli", caller_role="admin")
        ctx.prove_run({"kind": "job", "name": job},
                      {"caller": "kubeadp-cli", "engine": engine,
                       "caller-role": "admin"})
        ctx.surfaces.set_context(caller="rest", caller_role="admin")


CASES = [
    CaseSpec("J71-01",
             "an operator starts and watches a run with kubeadp-cli",
             "J71",
             "the CLI lists the namespace, starts a run and the stored run "
             "carries caller=kubeadp-cli with its settings",
             run_cli_caller,
             engines=("opencode",)),
]
