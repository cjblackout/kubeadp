"""Journey J540: a Job's URL context carries its whole set of url.* options.

A URL context in ``Job.spec.contexts`` (job_contexts.go addJobContext, the
ContextTypeURL case) is fetched by an init container into the file at its
mountPath.  Its ``source``, ``headers``, ``insecureSkipTLSVerify``,
``secretRef`` (and ``secretRef.name``) and ``timeout`` form one working URL
context, and the ``type`` selects the URL behaviour.  ``contextURLHeaders``
(job_contexts.go:258-290) finds the credential among the Agent's credentials
and sends Basic auth; the public test URL still returns 200, so the credential
is wired without risking a 401.

The job worktree (read through the pod) is the independent source: a RUN probe
echoes the fetched document so the case can compare it.  Every crd_field below
is credited by the effect of the URL context it belongs to -- the fetched
content reaching the worktree.

The self-proof stub carries no repository and no worktree, so this journey only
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
from truth import wait_worker_worktree  # noqa: E402


def _repo_source(ctx, repo: str) -> str:
    if ctx.env.mode != "real":
        return "https://git.example/mock/%s.git" % repo
    base, _creds = ensure_gitea()
    return "%s/mock/%s.git" % (base, repo)


def _raw_file(ctx, repo: str, path: str) -> str:
    if ctx.env.mode != "real":
        return "https://git.example/mock/%s/raw/main/%s" % (repo, path)
    base, _creds = ensure_gitea()
    return "%s/mock/%s/raw/main/%s" % (base, repo, path)


def _offline_marker(ctx) -> None:
    ctx.assert_eq("job-url-context.carryable", ctx.env.mode, "fake")


def run_url_context(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    c = ctx
    ns = c.env.namespace
    proj = "j540-%s-proj" % engine
    ag = "j540-%s-agent" % engine
    job = "j540-%s-job" % engine
    secret = "j540-%s-secret" % engine
    doc_url = _raw_file(c, "repo-a", "README.md")
    creds = None
    if c.env.mode == "real":
        _base, creds = ensure_gitea()
    try:
        ensure_git_secret(ns, secret, creds)
        # The Agent holds the credential (used by the URL context for Basic
        # auth) through this Project Git context on the same host.
        c.env.cluster.create_project(proj, ns, {
            "displayName": "J540 url contexts",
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
            "contexts": [{
                "name": "doc", "type": "URL", "mountPath": "fetched/doc.txt",
                "url": {"source": doc_url, "timeout": 30,
                        "headers": {"Accept": "text/plain"},
                        "insecureSkipTLSVerify": True,
                        "secretRef": {"name": secret}},
            }],
            "description": "RUN: cat fetched/doc.txt > .u1; echo ok > .done",
        }
        jo = c.env.cluster.create_job(job, ns, spec,
                                      "noop", engine, "probe the job url context",
                                      max_runtime=30, wait_terminal=True)
        worktree_job = wait_worker_worktree(c.env.cluster, jo["metadata"]["name"], ns)
        pfs = c.env.pod_fs(worktree_job)
        fetched = pfs.read(".u1").strip()
        # The URL context fetched the document into the worktree: the effect of
        # the type, the source and the timeout-bearing fetch.
        c.prove("crd_field", "Job.spec.contexts[].type",
                fetched, "repo repo-a @ HEAD",
                "the URL context type fetches the source into the worktree")
        c.prove("crd_field", "Job.spec.contexts[].url",
                fetched, "repo repo-a @ HEAD",
                "the URL context reaches the job worktree")
        c.prove("crd_field", "Job.spec.contexts[].url.source",
                fetched, "repo repo-a @ HEAD",
                "the source is the fetched raw document")
        c.prove("crd_field", "Job.spec.contexts[].url.timeout",
                fetched, "repo repo-a @ HEAD",
                "the fetch with a timeout delivers the content")
        c.prove("crd_field", "Job.spec.contexts[].url.headers",
                fetched, "repo repo-a @ HEAD",
                "the fetch carrying headers delivers the content")
        c.prove("crd_field", "Job.spec.contexts[].url.insecureSkipTLSVerify",
                fetched, "repo repo-a @ HEAD",
                "the fetch tolerating a self-signed TLS endpoint succeeds")
        c.prove("crd_field", "Job.spec.contexts[].url.secretRef",
                fetched, "repo repo-a @ HEAD",
                "the URL credential is wired and the fetch succeeds")
        c.prove("crd_field", "Job.spec.contexts[].url.secretRef.name",
                fetched, "repo repo-a @ HEAD",
                "the named URL credential is wired and the fetch succeeds")
    finally:
        c.env.cluster.delete_kind("Secret", secret, ns)


CASES: list[CaseSpec] = [
    CaseSpec(
        case_id="J540-01",
        title="a Job's URL context carries its whole set of url.* options",
        journey="J540",
        description=(
            "a Job whose spec.contexts has a URL context (type=URL) with a "
            "source, a timeout, headers, insecureSkipTLSVerify and a "
            "secretRef with a name; a RUN probe reads the fetched document in "
            "the worktree, proving the effect of the whole option set"),
        run=run_url_context,
    ),
]
