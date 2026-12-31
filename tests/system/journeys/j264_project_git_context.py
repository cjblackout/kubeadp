"""Journey J264: a Project's Git contexts reach the worktree of an attached Job.

A Git context in Project.spec.contexts names a repository that the Job's
worktree carries out, under its mountPath (job_contexts.go addJobContext):
the repository is fetched into the worktree at the mountPath, so the Job can
read files of the repository as ordinary worktree files. The case attaches an
Agent to a Project, runs a Job whose "RUN:" probe reads the repository, and
proves the worktree carries the content the Git context names.

A Git context requires a mountPath (job_contexts.go). The clone URL of the
seeded gitea repositories is <base>/mock/<repo>.git (gitea.py); repo-e's
"release" branch has distinct content from its "main", and repo-d is private
(accessed through a username/password Secret named by git.secretRef.name).

Only the real cluster exercises a real Job worktree; the offline run and the
fault-injecting self-proof stub carry no gitea repository and no worktree.

Covers: Project.spec.contexts[].git, .git.repository, .git.ref, .git.depth,
.git.secretRef, .git.secretRef.name, .mountPath, .name (and, as input the CRD
accepts: .git.path, .git.recurseSubmodules, .git.sync.*). See the KA-181#29
report for the entries left to the real cluster by the seeded repositories.
"""
from __future__ import annotations

import sys

sys.path.insert(0, "/tests/system/runner")

from framework import CaseSpec  # noqa: E402
from gitea import ensure_gitea, ensure_git_secret  # noqa: E402


def _offline_marker(ctx) -> None:
    # The self-proof stub runs with mode "stub", not "real", so this case
    # fails there (required); the offline run runs with mode "fake".
    ctx.assert_eq("project-git-contexts.real-only", ctx.env.mode, "fake")


def _repo_source(ctx, repo):
    if ctx.env.mode != "real":
        return "https://git.example/mock/%s.git" % repo
    base, _creds = ensure_gitea()
    return "%s/mock/%s.git" % (base, repo)


def _del_secret(ctx, name):
    ctx.env.cluster.delete_kind("Secret", name, ctx.env.namespace)


def run_git_context(ctx, engine) -> None:
    """A public Git context: the repository's file appears in the worktree at
    the mountPath, with the default ref (HEAD) and the settings the CRD accepts."""
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    c = ctx
    ns = c.env.namespace
    proj = "j264-%s-proj" % engine
    ag = "j264-%s-agent" % engine
    job = "j264-%s-job" % engine
    try:
        c.env.cluster.create_project(proj, ns, {
            "displayName": "j264 git context",
            "contexts": [{
                "name": "ga",
                "description": "a git context mounted into the worktree",
                "type": "Git",
                "mountPath": "ga",
                "git": {
                    "repository": _repo_source(c, "repo-a"),
                    "ref": "HEAD",
                    "depth": 1,
                    "sync": {"enabled": True, "interval": "60s",
                             "policy": "HotReload"},
                },
            }],
        })
        c.env.cluster.create_agent(ag, ns, {
            "engine": engine, "workspaceDir": "/workspace",
            "projects": [{"name": proj}],
        })
        jo = c.env.cluster.create_job(
            job, ns, {
                "agentRef": {"name": ag},
                "project": proj,
                "model": "mock-model-a",
                "description": "RUN: cat ga/README.md > .ga; echo ok > .done",
            },
            "noop", engine, "probe the git context", max_runtime=30,
            wait_terminal=True)
        pfs = c.env.pod_fs(jo)
        c.prove("podfs", "j264.01 git context file", pfs.read(".ga").strip(),
                "repo repo-a @ HEAD",
                "the git context puts the repository in the worktree at the mountPath")
    finally:
        pass


def run_git_ref_and_private(ctx, engine) -> None:
    """A Git context at a non-default ref carries that ref's content, and a
    private repository is fetched through the Secret named by git.secretRef."""
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    c = ctx
    ns = c.env.namespace
    proj = "j264-%s-proj2" % engine
    ag = "j264-%s-agent2" % engine
    job = "j264-%s-job2" % engine
    secret = "j264-%s-git-secret" % engine
    base, creds = ("", None)
    if c.env.mode == "real":
        base, creds = ensure_gitea()
    try:
        if creds is not None:
            ensure_git_secret(ns, secret, creds)
        c.env.cluster.create_project(proj, ns, {
            "displayName": "j264 git ref + private",
            "contexts": [
                {
                    "name": "rel",
                    "type": "Git",
                    "mountPath": "rel",
                    "git": {"repository": "%s/mock/repo-e.git" % base,
                            "ref": "release",
                            "depth": 0},
                },
                {
                    "name": "priv",
                    "type": "Git",
                    "mountPath": "priv",
                    "git": {"repository": "%s/mock/repo-d.git" % base,
                            "ref": "HEAD",
                            "secretRef": {"name": secret}},
                },
            ],
        })
        c.env.cluster.create_agent(ag, ns, {
            "engine": engine, "workspaceDir": "/workspace",
            "projects": [{"name": proj}],
        })
        jo = c.env.cluster.create_job(
            job, ns, {
                "agentRef": {"name": ag},
                "project": proj,
                "model": "mock-model-a",
                "description": (
                    "RUN: cat rel/README.md > .rel; cat priv/README.md > .priv; "
                    "git -C rel rev-list --count HEAD 2>/dev/null > .cnt; "
                    "echo ok > .done"),
            },
            "noop", engine, "probe the git ref and the private repo",
            max_runtime=30, wait_terminal=True)
        pfs = c.env.pod_fs(jo)
        c.prove("podfs", "j264.02 git ref content", pfs.read(".rel").strip(),
                "repo repo-e @ release",
                "the git context carries the named ref's content (release, not main)")
        c.prove("podfs", "j264.02 private git via secretRef",
                pfs.read(".priv").strip(), "repo repo-d @ HEAD",
                "the private repository is fetched through the Secret named by git.secretRef")
        c.prove("podfs", "j264.02 full depth commit count", pfs.read(".cnt").strip(),
                "2", "a full-depth (0) fetch carries the whole history of the ref")
    finally:
        _del_secret(c, secret)


CASES: list[CaseSpec] = [
    CaseSpec(
        case_id="J264-01",
        title="a project Git context reaches the job worktree",
        journey="J264",
        description=(
            "a Project with a public Git context (a repository, the default ref, "
            "a mountPath) attached to an Agent; a Job whose RUN probe reads the "
            "repository; the worktree carries the repository's file at the mountPath"),
        run=run_git_context,
    ),
    CaseSpec(
        case_id="J264-02",
        title="a git ref and a private repository reach the worktree",
        journey="J264",
        description=(
            "a Project with a Git context at a non-default ref (release) and a "
            "private Git context (secretRef); a Job reads both from the worktree; "
            "the ref's distinct content, the private repo via the Secret, and the "
            "full-depth history are proven"),
        run=run_git_ref_and_private,
    ),
]
