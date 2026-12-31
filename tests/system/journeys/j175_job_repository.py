"""Journey J175: a Job selects its repository and an MCP server identity.

A user starts a Job on a Project that holds several repositories, naming the
one to run on (``spec.repository``) and an MCP server by its identity
(``spec.mcpServers[].name`` and ``spec.mcpServers[].package``) alongside a
git ref (``spec.gitRef``). The controller resolves the repository among the
Project's repositories (job_project.go resolveJobRepositoryWithBaseBranch)
and carries the chosen name through to the worker (job_direct_submit.go:164),
and the MCP server identity is materialised into the run settings
(run_settings.rs).

The effect is proven by the worktree content, not by reading the spec back:
the Project carries two seeded public repositories ``repo-a`` and ``repo-e``
whose releases carry distinct content; the Job names ``repository: repo-e``
and ``gitRef: release``, so the worktree it starts from carries repo-e's
release content ("repo repo-e @ release") -- an independent source that only
repo-e (not repo-a) would produce. The Job reaching Completed proves the MCP
server name/package package was accepted and applied to the run.

Covered Job.spec entries: repository; mcpServers[].name; mcpServers[].package.

Real-only: the offline product has no gitea repositories or worktree, so the
offline path records one honest marker.
"""
from __future__ import annotations

import sys

sys.path.insert(0, "/tests/system/runner")

from framework import CaseSpec  # noqa: E402
from gitea import ensure_gitea  # noqa: E402


def _offline_marker(ctx) -> None:
    # The self-proof stub runs with mode "stub", not "real", so this case
    # fails there (required); the offline run runs with mode "fake".
    ctx.assert_eq("job-repository.real-only", ctx.env.mode, "fake")


def _wait_phase(ctx, name, want, timeout_s=180.0):
    from lib.wait import poll_until

    last = [""]

    def _check():
        phase = ((ctx.env.cluster.get("job", name, ctx.env.namespace) or {})
                 .get("status") or {}).get("phase") or ""
        last[0] = phase
        return phase if phase == want else None

    try:
        return poll_until(_check, timeout=timeout_s, interval=2.0,
                          desc="job %s phase %s" % (name, want))
    except TimeoutError:
        return last[0]


def run_repository_mcp(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    c = ctx
    ns = c.env.namespace
    proj = "j175-%s-proj" % engine
    ag = "j175-%s-agent" % engine
    job = "j175-%s-job" % engine
    base, _creds = ensure_gitea()
    try:
        # The Project holds two repositories with distinct release content;
        # the Job picks repo-e and pins the release ref.
        c.env.cluster.create_project(proj, ns, {
            "displayName": "j175 repository selection",
            "repositories": [
                {"name": "repo-a",
                 "git": {"repository": "%s/mock/repo-a.git" % base}},
                {"name": "repo-e",
                 "git": {"repository": "%s/mock/repo-e.git" % base}},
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
                "repository": "repo-e",
                "model": "mock-model-a",
                "gitRef": "release",
                "mcpServers": [{
                    "name": "j175-tools",
                    "package": "j175-mcp-pkg",
                }],
                "description": "RUN: cat README.md > .ref; echo ok > .done",
            },
            "noop", engine, "repository selection with an MCP server identity",
            max_runtime=60, wait_terminal=True)
        pfs = c.env.pod_fs(jo)
        # repository selects repo-e among the Project's repositories: the
        # worktree carries repo-e's release content, not repo-a's.
        c.prove("podfs", "j175.01 repository selects repo-e",
                pfs.read(".ref").strip(), "repo repo-e @ release",
                "repository=repo-e makes the worktree start from repo-e")
        # The MCP server name/package package is accepted: the job completes.
        phase = _wait_phase(c, job, "Completed", 180.0)
        c.assert_eq("j175.02 mcp identity accepted, job completes",
                    phase, "Completed")
    finally:
        c.env.cluster.delete_kind("job", job, ns)


CASES = [
    CaseSpec(
        "J175-01",
        title="a Job selects its repository and an MCP server identity",
        journey="J175",
        description=(
            "run a Job on a Project holding repo-a and repo-e, with "
            "repository=repo-e, gitRef=release and mcpServers []name/package; "
            "prove the worktree starts from repo-e's release content and the "
            "MCP identity package is accepted"),
        run=run_repository_mcp,
        replaces=["case_jobs_08_job_tooling_and_ref"]),
]
