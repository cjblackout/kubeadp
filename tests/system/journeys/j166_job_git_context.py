"""Journey J166: a Job's own Git contexts reach its worktree.

A Git context in ``Job.spec.contexts`` (job_contexts.go addJobContext) is
fetched into the Job's worktree at the context's ``mountPath``, so the Job can
read the repository as ordinary worktree files. Its settings that reach the
worker are the repository URL, the ref, ``recurseSubmodules``, the optional
secretRef (name), the mountPath and the context name/type.

This journey covers the Job.spec.contexts[].git.* open entries
(repository, ref, recurseSubmodules, secretRef, secretRef.name, mountPath,
name, type). To satisfy addJobContext's ``agentUsesGitSecret`` precondition
(a job uses only credentials of its Agent, job_contexts.go:172-173), the Agent
is attached to a Project whose own Git context uses the same Secret on the
same gitea host, so the worker holds that credential; the private repository
context in the Job spec then authenticates with it.

The self-proof stub carries no repository or worktree, so this journey only
runs on the real test cluster.
"""
from __future__ import annotations

import os
import sys

_SYSTEM_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from gitea import ensure_gitea, ensure_git_secret  # noqa: E402


def _repo_source(ctx, repo: str) -> str:
    if ctx.env.mode != "real":
        return "https://git.example/mock/%s.git" % repo
    base, _creds = ensure_gitea()
    return "%s/mock/%s.git" % (base, repo)


def _del_secret(ctx, name: str) -> None:
    ctx.env.cluster.delete_kind("Secret", name, ctx.env.namespace)


def _offline_marker(ctx) -> None:
    ctx.assert_eq("job-git-context.carryable", ctx.env.mode, "fake")


def run_git_ref_and_private(ctx, engine) -> None:
    """A Job Git context at a non-default ref carries that ref's content, and a
    private Job Git context is fetched through the Secret named by secretRef."""
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    c = ctx
    ns = c.env.namespace
    proj = "j166-%s-proj" % engine
    ag = "j166-%s-agent" % engine
    job = "j166-%s-job" % engine
    secret = "j166-%s-git-secret" % engine
    base, creds = ("", None)
    if c.env.mode == "real":
        base, creds = ensure_gitea()
    try:
        if creds is not None:
            ensure_git_secret(ns, secret, creds)
        # The Agent holds the git credential through this Project Git context
        # (same Secret, same host) so a Job Git context may use it.
        c.env.cluster.create_project(proj, ns, {
            "displayName": "J166 git contexts",
            "contexts": [{
                "name": "seed",
                "type": "Git",
                "mountPath": "seed",
                "git": {"repository": _repo_source(c, "repo-a"),
                        "ref": "HEAD",
                        "secretRef": {"name": secret}},
            }],
        })
        c.env.cluster.create_agent(ag, ns, {
            "engine": engine, "workspaceDir": "/workspace",
            "projects": [{"name": proj}],
        })
        spec = {
            "agentRef": {"name": ag},
            "project": proj,
            "model": "mock-model-a",
            "contexts": [
                {"name": "rel", "type": "Git", "mountPath": "rel",
                 "git": {"repository": _repo_source(c, "repo-e"),
                         "ref": "release", "depth": 0,
                         "recurseSubmodules": True}},
                {"name": "priv", "type": "Git", "mountPath": "priv",
                 "git": {"repository": _repo_source(c, "repo-d"),
                         "ref": "HEAD",
                         "secretRef": {"name": secret}}},
            ],
            "description": (
                "RUN: cat rel/README.md > .rel; cat priv/README.md > .priv; "
                "git -C rel rev-list --count HEAD 2>/dev/null > .cnt; "
                "echo ok > .done"),
        }
        jo = c.env.cluster.create_job(job, ns, spec,
                                      "noop", engine, "probe the job git contexts",
                                      max_runtime=30, wait_terminal=True)
        pfs = c.env.pod_fs(jo)
        c.prove("podfs", "job git ref content reached the worktree",
                pfs.read(".rel").strip(), "repo repo-e @ release",
                "the job Git context carries the named ref's content (release, not main)")
        c.prove("podfs", "job private git via secretRef",
                pfs.read(".priv").strip(), "repo repo-d @ HEAD",
                "the private job Git context is fetched through the Secret named by secretRef")
        c.prove("podfs", "job git full-depth commit count",
                pfs.read(".cnt").strip(), "2",
                "a full-depth (0) job Git context fetch carries the whole history")
    finally:
        _del_secret(c, secret)


CASES: list[CaseSpec] = [
    CaseSpec(
        case_id="J166-01",
        title="a Job's own Git contexts reach the worktree",
        journey="J166",
        description=(
            "a Job whose spec.contexts carries two Git contexts - one at a "
            "non-default ref (release) with recurseSubmodules and a full clone, "
            "one private (secretRef) - plus the mountPath, name and type; the "
            "RUN probe reads both from the worktree; the ref's distinct content "
            "and the private repo via the Secret are proven"),
        run=run_git_ref_and_private,
    ),
]
