"""Journey J173: a Job pinned by a ref, with hindsight and tooling.

One workflow: a user starts a Job with several run settings that belong
together -- the git ref the worktree starts from (``gitRef``), a URL context
whose fetch has a timeout (``url.timeout``), hindsight memory (``hindsight``
and its ``enabled``/``query``/``turnSync``), an instructions file
(``instructions`` ConfigMapKeySelector) and an MCP server
(``mcpServers``/``.args``/``.env``). The Job runs on a Project whose repository
is the gitea ``repo-e`` (its ``main`` and ``release`` branches carry distinct
content), so ``gitRef: release`` proves itself by the worktree carrying the
release content -- not by reading the field back.

Setting in the CRD reaches the worker this way (verified product paths):
``gitRef`` selects the ref of the project repository the Job starts from
(job_project.go resolveJobGitRef: job.spec.gitRef > project baseBranch >
remote default; job_direct_submit.go:164). A URL context is fetched by an init
container with ``URL_TIMEOUT`` from ``url.timeout`` (url_context.go).
``hindsight``/``enabled``/``query``/``turnSync`` are passed to the worker
StartRequest (job_direct_submit.go:194-203). ``instructions`` and
``mcpServers`` are materialised into the worker's per-run settings directory
(runner.rs/run_settings.rs), not into the worktree -- their observable effect
here is that a Job configured with them is accepted and runs to completion
(ConfigValid, phase Completed).

Only the real cluster exercises a real Job worktree; the offline run and the
fault-injecting self-proof stub carry no gitea repository and no worktree, so
this journey is real-only (it fails the self-proof as required).

Covers: Job.spec.gitRef, Job.spec.url.timeout, Job.spec.hindsight,
hindsight.enabled, hindsight.query, hindsight.turnSync, Job.spec.instructions,
Job.spec.mcpServers, mcpServers[], mcpServers[].args, mcpServers[].args[],
mcpServers[].env.
"""
from __future__ import annotations

import sys

sys.path.insert(0, "/tests/system/runner")

from framework import CaseSpec  # noqa: E402
from gitea import ensure_gitea  # noqa: E402


def _offline_marker(ctx) -> None:
    # The self-proof stub runs with mode "stub", not "real", so this case
    # fails there (required); the offline run runs with mode "fake".
    ctx.assert_eq("job-tooling.real-only", ctx.env.mode, "fake")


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


def run_tooling(ctx, engine) -> None:
    """A Job pinned to a git ref, with hindsight, an instructions file, an MCP
    server and a URL context whose fetch carries a timeout -- the whole option
    package is accepted and the worktree starts from the pinned ref."""
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    c = ctx
    ns = c.env.namespace
    proj = "j173-%s-proj" % engine
    ag = "j173-%s-agent" % engine
    job = "j173-%s-job" % engine
    cm = "j173-%s-guide" % engine
    base, _creds = ensure_gitea()
    try:
        # The Project's repository is repo-e; the Job pins its ref to release.
        c.env.cluster.create_project(proj, ns, {
            "displayName": "j173 tooling",
            "repositories": [{
                "name": "repo-e",
                "git": {"repository": "%s/mock/repo-e.git" % base},
            }],
        })
        c.env.cluster.create_agent(ag, ns, {
            "engine": engine, "workspaceDir": "/workspace",
            "projects": [{"name": proj}],
        })
        c.env.cluster.apply({
            "apiVersion": "v1", "kind": "ConfigMap",
            "metadata": {"name": cm, "namespace": ns},
            "stringData": {"guide": "Follow the release notes."},
        })
        jo = c.env.cluster.create_job(
            job, ns, {
                "agentRef": {"name": ag},
                "project": proj,
                "repository": "repo-e",
                "model": "mock-model-a",
                "gitRef": "release",
                "instructions": {"name": cm, "key": "guide"},
                "hindsight": {"enabled": True,
                              "query": "what did the release change",
                              "turnSync": True},
                "mcpServers": [{
                    "name": "j173-tools",
                    "package": "j173-mcp-pkg",
                    "args": ["--release"],
                    "env": {"J173_MCP": "1"},
                }],
                "contexts": [{
                    "name": "doc",
                    "type": "URL",
                    "mountPath": "doc",
                    "url": {"source": "%s/mock/repo-a/raw/main/README.md"
                            % base,
                            "headers": {"Accept": "text/plain"},
                            "insecureSkipTLSVerify": True,
                            "timeout": 30},
                }],
                "description": (
                    "RUN: cat README.md > .ref; "
                    "cat doc/README.md > .url; "
                    "echo ok > .done"),
            },
            "noop", engine, "run pinned to the release ref with tooling",
            max_runtime=60, wait_terminal=True)
        pfs = c.env.pod_fs(jo)
        # gitRef pins the worktree to the release branch (its content differs
        # from main -> an independent source, not a read-back of the field).
        c.prove("podfs", "j173.01 gitRef release checkout",
                pfs.read(".ref").strip(), "repo repo-e @ release",
                "gitRef=release makes the worktree start from the release branch")
        # The URL context (with its timeout) is fetched into the mountPath.
        c.prove("podfs", "j173.02 url context fetched with a timeout",
                pfs.read(".url").strip(), "repo repo-a @ HEAD",
                "a URL context with url.timeout is fetched and mounted")
        # The whole option package (hindsight, instructions, mcpServers) is
        # accepted: the job runs its probe to completion.
        phase = _wait_phase(c, job, "Completed", 180.0)
        c.assert_eq("j173.03 tooling accepted, job completes", phase, "Completed")
    finally:
        c.env.cluster.delete_kind("ConfigMap", cm, ns)


CASES = [
    CaseSpec(
        "J173-01",
        title="a Job pinned to a git ref, with hindsight, an instructions file, an MCP server and a URL context with a timeout",
        journey="J173",
        description=(
            "run a Job on a Project whose repository is repo-e with "
            "gitRef=release, a URL context with url.timeout, hindsight "
            "{enabled,query,turnSync}, an instructions ConfigMap and an MCP "
            "server; prove the worktree starts from release, the URL context "
            "is fetched, and the whole option package is accepted"),
        run=run_tooling,
        replaces=["case_jobs_08_job_tooling_and_ref"]),
]
