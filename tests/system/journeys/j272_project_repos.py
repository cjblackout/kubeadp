"""Journey J272: a Project's repositories become the worktree of an attached Job.

A ``repos`` entry in Project.spec.repos names a repository that every run of an
attached Agent carries out (project_controller.go projectReposAsContexts turns
each into a Git context, synced by repo-sync, all branches kept as
refs/remotes/origin/*). A Job whose project has a single repository gets its
worktree checked out at that repository's ``baseBranch`` (job_project.go
resolveProjectRepository / resolveJobGitRef), and a repository fetched through
the Secret named by its ``git.secretRef`` (git_host_auth.go) is present in the
worktree only because of that Secret.

The case runs a Job whose "RUN:" probe reads the repository's README (the
worktree root is the repository) and proves the content the seeded gitea
repository carries -- the branch's content for baseBranch, the private
repository's content for secretRef.

Real-only: a real Job worktree and a real gitea repository are required; the
offline run and the fault-injecting self-proof stub carry no repository.

Covers: Project.spec.repos, .repos[] (the list), .repos[].git, .repos[].git.
repository, .repos[].baseBranch, .repos[].git.secretRef, .repos[].git.
secretRef.name. See the KA-181#32 report for the entries left to the seeded
repositories (description, git.path, git.recurseSubmodules, git.sync.*).
"""
from __future__ import annotations

import sys

sys.path.insert(0, "/tests/system/runner")

from framework import CaseSpec  # noqa: E402
from gitea import ensure_gitea, ensure_git_secret  # noqa: E402


def _offline_marker(ctx) -> None:
    # The self-proof stub runs with mode "stub", not "real", so this case
    # fails there (required); the offline run runs with mode "fake".
    ctx.assert_eq("project-repos.real-only", ctx.env.mode, "fake")


def _repo_source(ctx, repo):
    if ctx.env.mode != "real":
        return "https://git.example/mock/%s.git" % repo
    base, _creds = ensure_gitea()
    return "%s/mock/%s.git" % (base, repo)


def _del_secret(ctx, name):
    ctx.env.cluster.delete_kind("Secret", name, ctx.env.namespace)


def run_repo_basebranch(ctx, engine) -> None:
    """A repository's baseBranch: the job worktree is at that branch's content."""
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    c = ctx
    ns = c.env.namespace
    proj = "j272-%s-proj" % engine
    ag = "j272-%s-agent" % engine
    job = "j272-%s-job" % engine
    try:
        c.env.cluster.create_project(proj, ns, {
            "displayName": "j272 repo baseBranch",
            "repos": [{
                "name": "re",
                "baseBranch": "release",
                "git": {"repository": _repo_source(c, "repo-e")},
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
                "description": "RUN: cat README.md > .repo; echo ok > .done",
            },
            "noop", engine, "probe the repo baseBranch", max_runtime=30,
            wait_terminal=True)
        pfs = c.env.pod_fs(jo)
        c.prove("podfs", "j272.01 worktree at baseBranch",
                pfs.read(".repo").strip(), "repo repo-e @ release",
                "the job worktree is checked out at the repository's baseBranch "
                "(release), not its default branch (main)")
    finally:
        pass


def run_repo_secret(ctx, engine) -> None:
    """A private repository is present in the worktree only via git.secretRef."""
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    c = ctx
    ns = c.env.namespace
    proj = "j272-%s-proj2" % engine
    ag = "j272-%s-agent2" % engine
    job = "j272-%s-job2" % engine
    secret = "j272-%s-git-secret" % engine
    base, creds = ("", None)
    if c.env.mode == "real":
        base, creds = ensure_gitea()
    try:
        if creds is not None:
            ensure_git_secret(ns, secret, creds)
        c.env.cluster.create_project(proj, ns, {
            "displayName": "j272 repo private",
            "repos": [{
                "name": "pr",
                "git": {"repository": "%s/mock/repo-d.git" % base,
                        "secretRef": {"name": secret}},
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
                "description": "RUN: cat README.md > .repo; echo ok > .done",
            },
            "noop", engine, "probe the private repo", max_runtime=30,
            wait_terminal=True)
        pfs = c.env.pod_fs(jo)
        c.prove("podfs", "j272.02 private repo via secretRef",
                pfs.read(".repo").strip(), "repo repo-d @ HEAD",
                "the private repository is fetched through the Secret named by "
                "git.secretRef, so its content reaches the worktree")
    finally:
        _del_secret(c, secret)


CASES: list[CaseSpec] = [
    CaseSpec(
        case_id="J272-01",
        title="a project repository's baseBranch becomes the job worktree",
        journey="J272",
        description=(
            "a Project with one repository at a non-default baseBranch (release) "
            "attached to an Agent; a Job whose RUN probe reads the repository's "
            "README; the worktree carries that branch's content, not the "
            "default branch's"),
        run=run_repo_basebranch,
    ),
    CaseSpec(
        case_id="J272-02",
        title="a private project repository reaches the worktree via secretRef",
        journey="J272",
        description=(
            "a Project with one private repository fetched through the Secret "
            "named by git.secretRef; a Job whose RUN probe reads the "
            "repository's README; the private repository's content reaches the "
            "worktree only because of that Secret"),
        run=run_repo_secret,
    ),
]
