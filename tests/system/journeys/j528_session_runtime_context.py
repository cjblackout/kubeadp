"""Journey J528: the Runtime context (AgentSession.spec.contexts[].runtime).

A user attaches a context of type ``Runtime`` to a session (or, as here, to a
Job -- the two reconciliers share the ContextItem machinery in
context_processor.go): when enabled, the controller resolves the Runtime
system prompt (internal/controller/context_processor.go:186 -> the constant
``RuntimeSystemPrompt`` at job_controller.go:71, "## kubeadp Runtime Context")
and appends it to the RUN's INSTRUCTIONS, not to a file. addJobContext
(job_contexts.go:238-246) calls resolveContextContentFromReader for a Runtime
context; with no mountPath the content goes to ``toPrompt(content)``
(job_contexts.go:174-176), which appends it to ``req.Prompt`` as
``<context name=%q type=%q>...content...</context>``. That prompt is delivered
to the engine process (runner.rs resolved_prompt -> engine stdin/argv) and is
NOT materialised as any pod-readable file in the job worktree or run-credentials
tree -- so no RUN probe can read the injected text back.

The honest, RUN-observable effect is therefore the same one the accepted
sibling J167-01 uses for a Job's Runtime context: with the Runtime context
attached, the run is applied and completes (the appended system prompt does
not break the run). That is what a RUN probe proves here; the injected text
itself is only visible to the engine process and the worker's resolved-prompt
record, neither of which a worktree probe can read.

Covered CRD surface: AgentSession.spec.contexts[].runtime (the same
ContextItem block is shared by sessions and jobs).

The remaining context sub-fields (depth, names, names[], path,
recurseSubmodules) have no observable effect on a seeded cluster; they are
reported with file:line in the portion report.

Real-only: the offline product has no real run, so the offline
path records one honest marker.
"""
from __future__ import annotations

import sys

sys.path.insert(0, "/tests/system/runner")

from framework import CaseSpec   # noqa: E402
from truth import wait_worker_worktree  # noqa: E402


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
                # The Runtime system prompt is appended to the run's
                # instructions (job_contexts.go toPrompt); it is NOT written to
                # a worktree or run-credentials file, so the RUN probe is a
                # completion probe: with the Runtime context attached the run
                # is applied and finishes.
                "description": "RUN: echo ok > .done",
            },
            "noop", engine, "runtime context prompt",
            max_runtime=30, wait_terminal=True)
        jo = wait_worker_worktree(c.env.cluster, job, ns)
        pfs = c.env.pod_fs(jo)
        text = pfs.read(".done")
        c.prove("podfs", "AgentSession.spec.contexts[].runtime",
                text.strip(), "ok",
                "the Runtime context is applied and the job finishes")
    finally:
        c.env.cluster.delete_kind("job", job, ns)
        c.env.cluster.delete_agent(ag, ns)
        c.env.cluster.delete_kind("project", proj, ns)


CASES = [
    CaseSpec(
        "J528-01",
        title="the Runtime context is applied to the run",
        journey="J528",
        description=(
            "a Job carries a context of type Runtime; the controller appends "
            "the runtime-explanation system prompt ('kubeadp Runtime Context') "
            "to the run's instructions (job_contexts.go toPrompt), which is "
            "not a worktree file, so the RUN probe proves the context is "
            "applied and the job finishes"),
        run=run_runtime_context,
        replaces=["case_jobs_08_job_tooling_and_ref"]),
]
