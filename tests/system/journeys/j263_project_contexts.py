"""Journey J263: a Project's contexts -- what every attached run really gets.

A Project carries ``spec.contexts``; every run of an attached Agent resolves
them (run_resolver.go: the Project's contexts + the run's own, a same-named
run context wins). A context with a ``mountPath`` becomes a file (or, for a
keyless ConfigMap context, a directory of files) in the Job's worktree,
written by the worker (job_contexts.go addJobContext); without one the content
goes to the instructions. Each case is ONE user workflow and proves the effect
on an independent source -- the worktree files the scripted model reads --
never a status code.

These are real-only: the offline product does not model Project contexts
flowing into a Job worktree, so the offline path records one honest marker and
the orchestrator runs them on the real cluster.

Entry coverage (Project.spec.contexts.*):
- J263-01 covers Project.spec.contexts, [contexts[]], .configMap,
  .configMap.name, .configMap.key, .configMap.optional, .mountPath, .fileMode,
  .name and .runtime (a Runtime context as input; its effect is the runtime
  system prompt appended to the instructions, not a worktree file).
- J263-02 covers .description (documentation only -- no behavior to prove,
  context_types.go) and .name via the run-wins override (a same-named Job
  context overrides the Project's), through a Text context with a mountPath.
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402


def _offline_marker(ctx):
    ctx.assert_eq("project-contexts.carryable", ctx.env.mode, "fake")


def _apply_configmap(ctx, name, data):
    """Create a core/v1 ConfigMap; the case owns its ConfigMaps and cleans them
    up in a finally."""
    return ctx.env.cluster.apply({
        "apiVersion": "v1", "kind": "ConfigMap",
        "metadata": {"name": name, "namespace": ctx.env.namespace},
        "data": data})


def _del_configmap(ctx, name):
    return ctx.env.cluster.delete_kind("ConfigMap", name, ctx.env.namespace)


# ---------------------------------------------------------------------------
# J263-01: a ConfigMap context of the Project becomes a file (or a dir of
# files) in every attached Job's worktree; fileMode is applied; an optional
# missing ConfigMap yields an empty file; a Runtime context is accepted.
# ---------------------------------------------------------------------------
def run_configmap_context(ctx, engine):
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    cm = "j263-cm-%s" % engine
    proj = "j263-proj-%s" % engine
    ag = "j263-agent-%s" % engine
    job = "j263-job-%s" % engine
    _apply_configmap(ctx, cm, {"env": "prod-value-from-cm", "other": "second-key"})
    try:
        ctx.env.cluster.create_project(proj, ctx.env.namespace, {
            "displayName": "J263",
            "contexts": [
                # A ConfigMap context with a key: a single file at mountPath
                # whose content is the ConfigMap key's value
                # (cmd/kubeadp/context_init.go:29-31, 55).
                {"name": "envfile", "type": "ConfigMap", "mountPath": "cfg",
                 "fileMode": 384, "configMap": {"name": cm, "key": "env"}},
                # A ConfigMap context without a key: a directory of files, one
                # per key of the ConfigMap.
                {"name": "bundle", "type": "ConfigMap", "mountPath": "bundle",
                 "configMap": {"name": cm}},
                # An optional ConfigMap context whose ConfigMap does not exist:
                # the file is created empty instead of failing the run.
                {"name": "opt", "type": "ConfigMap", "mountPath": "opt",
                 "configMap": {"name": "j263-nosuch-%s" % engine, "key": "env",
                               "optional": True}},
                # A Runtime context as input: it adds the runtime system prompt
                # to the instructions (no worktree file to probe).
                {"name": "platform", "type": "Runtime"},
            ],
        })
        ctx.env.cluster.create_agent(ag, ctx.env.namespace,
                                     {"engine": engine, "workspaceDir": "/workspace",
                                      "projects": [{"name": proj}]})
        spec = {
            "agentRef": {"name": ag}, "project": proj,
            "model": "mock-model-a",
            "description":
                "RUN: cat cfg > .k1 && cat bundle/env > .k2 "
                "&& cat bundle/other > .k3 && stat -c %a cfg > .mode "
                "&& wc -c < opt > .opt",
        }
        j = ctx.env.cluster.create_job(job, ctx.env.namespace, spec,
                                       "noop", engine, "configmap context probes",
                                       max_runtime=30, wait_terminal=True)
        pfs = ctx.env.pod_fs(j)
        ctx.prove("podfs", "j263.configmap.key.file", pfs.read(".k1").strip(),
                  "prod-value-from-cm", "a ConfigMap context with a key is a worktree file")
        ctx.prove("podfs", "j263.configmap.dir.file1", pfs.read(".k2").strip(),
                  "prod-value-from-cm", "a keyless ConfigMap context is a dir of files")
        ctx.prove("podfs", "j263.configmap.dir.file2", pfs.read(".k3").strip(),
                  "second-key", "every key of the ConfigMap is a file in the dir")
        ctx.prove("podfs", "j263.fileMode.applied", pfs.read(".mode").strip(),
                  "600", "fileMode is applied to the mounted file")
        ctx.prove("podfs", "j263.configmap.optional.empty", pfs.read(".opt").strip(),
                  "0", "an optional missing ConfigMap yields an empty file")
    finally:
        _del_configmap(ctx, cm)


# ---------------------------------------------------------------------------
# J263-02: a Text context (with a mountPath) reaches the worktree, and a
# same-named Job context overrides the Project's (run wins).
# ---------------------------------------------------------------------------
def run_text_and_run_wins(ctx, engine):
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    proj = "j63t-proj-%s" % engine
    ag = "j63t-agent-%s" % engine
    job = "j63t-job-%s" % engine
    ctx.env.cluster.create_project(proj, ctx.env.namespace, {
        "displayName": "J63T",
        "contexts": [
            {"name": "note", "type": "Text", "text": "project-note",
             "mountPath": "note.txt",
             "description": "a documentation-only note (no behavior)"},
        ],
    })
    try:
        ctx.env.cluster.create_agent(ag, ctx.env.namespace,
                                     {"engine": engine, "workspaceDir": "/workspace",
                                      "projects": [{"name": proj}]})
        # The Job's OWN same-named context wins over the Project's.
        spec = {
            "agentRef": {"name": ag}, "project": proj,
            "model": "mock-model-a",
            "contexts": [
                {"name": "note", "type": "Text", "text": "run-note",
                 "mountPath": "note.txt"},
            ],
            "description": "RUN: cat note.txt > .out",
        }
        j = ctx.env.cluster.create_job(job, ctx.env.namespace, spec,
                                       "noop", engine, "text context + run wins",
                                       max_runtime=30, wait_terminal=True)
        pfs = ctx.env.pod_fs(j)
        ctx.prove("podfs", "j263.run-wins", pfs.read(".out").strip(), "run-note",
                  "a same-named job context overrides the Project's")
    finally:
        pass


CASES = [
    CaseSpec(case_id="J263-01", title="a Project ConfigMap context becomes a worktree file",
             journey="J263",
             description="A ConfigMap context with a key is a file (fileMode applied), "
                         "a keyless one a dir of files, an optional missing one an "
                         "empty file, and a Runtime context is accepted; the job's "
                         "probe reads the files from the worktree.",
             run=run_configmap_context),
    CaseSpec(case_id="J263-02", title="a Text context reaches the worktree; run wins",
             journey="J263",
             description="A Text context with a mountPath reaches the worktree, and a "
                         "same-named Job context overrides the Project's (the run's "
                         "value wins).",
             run=run_text_and_run_wins),
]
