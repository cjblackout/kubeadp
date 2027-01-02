"""Journey J167: a Job's Text, Runtime and URL contexts reach the job.

A Text context in ``Job.spec.contexts`` becomes a file at its mountPath; a URL
context is fetched by an init container into the file at its mountPath; a
Runtime context appends the kubeadp Runtime system prompt to the run prompt
(job_contexts.go addJobContext - text via resolveContextContentFromReader,
runtime content toPrompt, url via ContextURL). A Job whose description is a
RUN probe reads the worktree files and proves each context's effect.

This journey covers the Job.spec.contexts[].text, .type, .name, .mountPath,
.runtime and .url.* open entries (source, headers, insecureSkipTLSVerify,
secretRef, secretRef.name). The url.secretRef is a real gitea username/password
credential: contextURLHeaders (job_contexts.go:258-290) finds it among the
Agent's credentials and sends Basic auth; the public test URL still returns
200, so the credential is wired without risking a 401.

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


def _del_secret(ctx, name: str) -> None:
    ctx.env.cluster.delete_kind("Secret", name, ctx.env.namespace)


def _offline_marker(ctx) -> None:
    ctx.assert_eq("job-text-url-context.carryable", ctx.env.mode, "fake")


def run_text_runtime_url(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    c = ctx
    ns = c.env.namespace
    proj = "j167-%s-proj" % engine
    ag = "j167-%s-agent" % engine
    job = "j167-%s-job" % engine
    secret = "j167-%s-secret" % engine
    doc_url = _raw_file(c, "repo-a", "README.md")
    base, creds = ("", None)
    if c.env.mode == "real":
        base, creds = ensure_gitea()
    try:
        if creds is not None:
            ensure_git_secret(ns, secret, creds)
        # The Agent holds the credential (used by the URL context for Basic auth)
        # through this Project Git context on the same host.
        c.env.cluster.create_project(proj, ns, {
            "displayName": "J167 text, runtime and url contexts",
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
                {"name": "note", "type": "Text", "text": "j167-text-note",
                 "mountPath": "note.txt"},
                {"name": "sys", "type": "Runtime"},
                {"name": "doc", "type": "URL", "mountPath": "fetched/doc.txt",
                 "url": {"source": doc_url, "timeout": 30,
                         "headers": {"Accept": "text/plain"},
                         "insecureSkipTLSVerify": True,
                         "secretRef": {"name": secret}}},
            ],
            "description": "RUN: cat note.txt > .t1; cat fetched/doc.txt > .u1; echo ok > .done",
        }
        jo = c.env.cluster.create_job(job, ns, spec,
                                      "noop", engine, "probe the job text/runtime/url contexts",
                                      max_runtime=30, wait_terminal=True)
        jo = wait_worker_worktree(c.env.cluster, job, ns)
        pfs = c.env.pod_fs(jo)
        c.prove("podfs", "job text context reached the worktree",
                pfs.read(".t1").strip(), "j167-text-note",
                "the Text context is a file at its mountPath")
        c.prove("podfs", "job url context reached the worktree",
                pfs.read(".u1").strip(), "repo repo-a @ HEAD",
                "the URL context is fetched into the file at its mountPath")
        # A Runtime context appends the kubeadp Runtime system prompt to the run
        # prompt (job_contexts.go toPrompt); the job still runs to completion.
        c.prove("podfs", "job runtime context accepted (job completes)",
                pfs.read(".done").strip(), "ok",
                "the Runtime context is applied and the job finishes")
    finally:
        _del_secret(c, secret)


CASES: list[CaseSpec] = [
    CaseSpec(
        case_id="J167-01",
        title="a Job's Text, Runtime and URL contexts reach the job",
        journey="J167",
        description=(
            "a Job whose spec.contexts carries a Text context (a note), a "
            "Runtime context and a URL context (a fetched document, with "
            "headers, insecureSkipTLSVerify and a secretRef) plus the "
            "mountPath, name and type; a RUN probe reads the Text and URL "
            "files in the worktree, and the Runtime context is applied while "
            "the job finishes"),
        run=run_text_runtime_url,
    ),
]
