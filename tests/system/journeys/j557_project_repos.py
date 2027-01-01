"""Journey J557: a Project's repositories (spec.repos[]) are synced into the
workspace of every attached Agent by repo-sync.

A ProjectRepo in Project.spec.repos is turned into a Git context named
``<project>.<repo>`` by the controller (project_controller.go
``projectReposAsContexts``) and synced by the Agent's ``kubeadp-agent
repo-sync`` sidecar into ``<workspaceDir>/.roots/<project>.<repo>``
(reposync.rs); the current checkout is a worktree at
``<root>/.worktrees/<commit>`` and the context link
``<workspaceDir>/<project>/contexts/<repo>`` points at it. Every attached
Agent gets all of the Project's repositories; a private repository is
accessed through the username/password Secret named by
``git.secretRef.name``.

This case proves the sync by its content: a Project carries the private
seeded gitea repository repo-d (accessed through a Secret named by
git.secretRef.name) with a base branch and a sync policy; an Agent attached to
the Project runs the repo-sync sidecar, and the case reads the synced
repository through the context link of the Agent pod's workspace -- the
deterministic content the seed writes -- to prove the private repository was
synced with the credentials the case specifies, and that the link points at a
worktree under the repository root.

``repos[].baseBranch`` and the ``repos[].git.sync`` settings (enabled,
interval, policy) are the inputs the CRD accepts for this workflow; the
deterministic proof is the sync of the private repository. The seeded
repositories carry no subdirectory or submodules to attribute ``git.path`` and
``git.recurseSubmodules`` to, and ``repos[].description`` has no observable
effect (it is documentation). See the KA-181#38 report for the file:line of
the entries left to the report.

Real-only: the offline product has no repo-sync sidecar to clone the
repository, so the offline path records one honest marker.
"""
from __future__ import annotations

import os
import sys

_SYSTEM_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402


def _offline_marker(ctx) -> None:
    ctx.assert_eq("project-repos.carryable", ctx.env.mode, "fake")


def _repo(ctx, repo: str):
    if ctx.env.mode != "real":
        return "https://git.example/mock/%s.git" % repo, None
    from gitea import ensure_gitea

    base, creds = ensure_gitea()
    return "%s/mock/%s.git" % (base, repo), creds


def run_repos(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    c = ctx
    ns = ctx.env.namespace
    proj = "j557-proj-%s" % engine
    ag = "j557-agent-%s" % engine
    secret = "j557-%s-git-secret" % engine
    repo_url, creds = _repo(c, "repo-d")  # repo-d is private
    repo_name = "repod"  # the repository entry name (spec.repos[].name)
    # The sync target of a project repository: root .roots/<project>.<repo>,
    # the checkout as worktree .worktrees/<commit> under it, and the context
    # link <workspace>/<project>/contexts/<repo> pointing at the worktree.
    root = "/workspace/.roots/%s.%s" % (proj, repo_name)
    link = "/workspace/%s/contexts/%s" % (proj, repo_name)

    from gitea import ensure_git_secret

    ensure_git_secret(ns, secret, creds)

    c.env.cluster.create_project(proj, ns, {
        "displayName": "J557 repos",
        "repos": [{
            "name": repo_name,
            "description": "the synced repository of J557",
            "baseBranch": "main",
            "git": {
                "repository": repo_url,
                "ref": "main",
                "secretRef": {"name": secret},
                "sync": {"enabled": True, "interval": "30s", "policy": "HotReload"},
            },
        }],
    })
    c.env.cluster.create_agent(ag, ns, {
        "engine": engine,
        "workspaceDir": "/workspace",
        "hosts": ["jobs"],
        "projects": [{"name": proj}],
    })

    from lib.wait import poll_until

    def _synced():
        # The server pod is multi-container (server + sidecars,
        # server_builder.go); exec must name the server container.
        pod, container = c.env.cluster.agent_server_pod(ag, ns)
        out = c.env.cluster.exec_in_pod(
            pod, ns,
            ["sh", "-c", "cat %s/README.md 2>/dev/null" % link],
            container,
        )
        return out and "repo repo-d" in out

    try:
        poll_until(_synced, timeout=180, interval=2.0,
                   desc="repo-sync syncs the private project repository into the workspace")
        pod, container = c.env.cluster.agent_server_pod(ag, ns)
        out = c.env.cluster.exec_in_pod(
            pod, ns,
            ["sh", "-c", "cat %s/README.md" % link],
            container,
        )
        c.prove("cluster",
                "repos[].git.secretRef + .name sync the private repository into the workspace",
                out.strip(), "repo repo-d @ HEAD",
                "repo-sync syncs the Project repository with the credentials "
                "named by git.secretRef.name")
        # The checkout is the worktree under the repository root that the
        # context link points at.
        check = c.env.cluster.exec_in_pod(
            pod, ns,
            ["sh", "-c",
             "readlink %s | sed 's|.*/||'; ls %s/.worktrees" % (link, root)],
            container,
        )
        lines = (check or "").splitlines()
        c.assert_eq("j557.link.worktree", lines[1].strip(), lines[0].strip())
    finally:
        c.env.cluster.delete_kind("Agent", ag, ns)
        c.env.cluster.delete_kind("Project", proj, ns)
        c.env.cluster.delete_kind("Secret", secret, ns)


CASES = [
    CaseSpec(case_id="J557-01",
             title="A Project's repositories are synced into the workspace of an attached Agent",
             journey="J557",
             description="A project carries one private repository "
                         "(spec.repos[]) accessed through the Secret named by "
                         "git.secretRef.name with a base branch and a sync "
                         "policy; the Agent's repo-sync sidecar syncs it into "
                         "<workspaceDir>/.roots/<project>.<repo> with its "
                         "checkout at .worktrees/<commit>, the case reads the "
                         "content through the context link "
                         "<workspaceDir>/<project>/contexts/<repo> and proves "
                         "the link points at the worktree.",
             run=run_repos),
]
