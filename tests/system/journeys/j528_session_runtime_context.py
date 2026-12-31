"""Journey J528: the Runtime context (AgentSession.spec.contexts[].runtime).

A user attaches a context of type ``Runtime`` to a session (or, as here, to a
Job -- the two reconciliers share the ContextItem machinery in
context_processor.go): when enabled, the controller injects a system prompt
that explains the runtime environment to the agent. The prompt is appended to
the run's instructions; the worker materialises it under the run-credentials
directory (/etc/kubeadp-run, run_settings.rs), so a RUN probe that greps that
tree for the marker proves the Runtime context's prompt was injected -- the
field's effect, not a read-back of the object.

Effect: a Job whose spec.contexts carries a ``{type: Runtime}`` entry ends up
with the runtime-explanation system prompt in its run instructions; the
injected text opens with the marker "kubeadp Runtime Context".

Covered CRD surface: AgentSession.spec.contexts[].runtime (the same
ContextItem block is shared by sessions and jobs).

The remaining skill sub-fields of a context (depth, names, names[], path,
recurseSubmodules) have no observable effect on a seeded cluster; they are
reported with file:line in the portion report.

Real-only: the offline product has no run-credentials tree, so the offline
path records one honest marker.
"""
from __future__ import annotations

import sys

sys.path.insert(0, "/tests/system/runner")

from framework import CaseSpec   # noqa: E402


def _offline_marker(ctx) -> None:
    # The self-proof stub runs with mode "stub", not "real", so this case
    # fails there (required); the offline run runs with mode "fake".
    ctx.assert_eq("runtime-context.real-only", ctx.env.mode, "fake")


def run_runtime_context(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    c = ctx
    ns = c.env.namespace
    proj = "j528-%s-proj" % engine
    ag = "j528-%s-agent" % engine
    job = "j528-%s-job" % engine
    try:
        c.env.cluster.create_project(proj, ns, {"displayName": "j528 runtime"})
        c.env.cluster.create_agent(ag, ns, {"engine": engine,
                                            "workspaceDir": "/workspace",
                                            "projects": [{"name": proj}]})
        jo = c.env.cluster.create_job(
            job, ns, {
                "agentRef": {"name": ag},
                "project": proj,
                "model": "mock-model-a",
                "contexts": [{"type": "Runtime"}],
                # The runtime system prompt is appended to the run's
                # instructions under /etc/kubeadp-run; grep that whole tree
                # for the marker and copy one line out for proof.
                "description": (
                    "RUN: P=$(grep -rl 'kubeadp Runtime Context' "
                    "/etc/kubeadp-run 2>/dev/null | head -1); "
                    "if [ -n \"$P\" ]; then grep 'kubeadp Runtime Context' "
                    "\"$P\" | head -1 > .rt; fi; echo ok > .done"),
            },
            "noop", engine, "runtime context prompt",
            max_runtime=30, wait_terminal=True)
        pfs = c.env.pod_fs(jo)
        text = pfs.read(".rt")
        c.prove("crd_field", "AgentSession.spec.contexts[].runtime",
                "kubeadp Runtime Context" in text, True,
                "the Runtime context injects its system prompt into the run")
    finally:
        c.env.cluster.delete_kind("job", job, ns)
        c.env.cluster.delete_agent(ag, ns)
        c.env.cluster.delete_kind("project", proj, ns)


CASES = [
    CaseSpec(
        "J528-01",
        title="the Runtime context injects its system prompt into the run",
        journey="J528",
        description=(
            "a Job carries a context of type Runtime; the runtime-explanation "
            "system prompt (marker 'kubeadp Runtime Context') is injected into "
            "the run's instructions under /etc/kubeadp-run and read back by a "
            "RUN probe"),
        run=run_runtime_context,
        replaces=["case_jobs_08_job_tooling_and_ref"]),
]
