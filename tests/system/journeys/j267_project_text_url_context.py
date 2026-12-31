"""Journey J267: the Text and URL contexts of a Project's contexts list reach
a job's worktree.

A Text context (type=Text, text=...) becomes a file at its mountPath. A URL
context (type=URL, url.source=...) is fetched by an init container into the
file at its mountPath. A Job whose description is a RUN probe reads both
files in the worktree; the case proves each by the job's effect. The other
URL settings (headers, insecureSkipTLSVerify, timeout) are accepted as input;
url.secretRef is auth for the fetch and is not exercised against the public
test URL (a bogus token risks a 401).

This journey only runs on the real test cluster: a case carries the proof by
the job worktree, which the offline run has no product for.
"""
from __future__ import annotations

import os
import sys

_SYSTEM_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402


def _offline_marker(ctx) -> None:
    ctx.assert_eq("project-text-url.carryable", ctx.env.mode, "fake")


def _repo_source(ctx, repo: str) -> str:
    if ctx.env.mode != "real":
        return "https://git.example/mock/%s.git" % repo
    from gitea import ensure_gitea

    base, _creds = ensure_gitea()
    return "%s/mock/%s.git" % (base, repo)


def _raw_file(ctx, repo: str, path: str) -> str:
    """The gitea raw-file URL of a file in a seeded repo (the test URL)."""
    if ctx.env.mode != "real":
        return "https://git.example/mock/%s/raw/main/%s" % (repo, path)
    from gitea import ensure_gitea

    base, _creds = ensure_gitea()
    return "%s/mock/%s/raw/main/%s" % (base, repo, path)


def run_text_and_url(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    c = ctx
    ns = ctx.env.namespace
    proj = "j267-proj-%s" % engine
    ag = "j267-agent-%s" % engine
    job = "j267-job-%s" % engine
    doc_url = _raw_file(c, "repo-a", "README.md")
    # A project with a Text context (a note) and a URL context (a fetched
    # document) - several context settings that belong together.
    c.env.cluster.create_project(proj, ns, {
        "displayName": "J267",
        "contexts": [
            {"name": "note", "type": "Text", "text": "j267-text-note",
             "mountPath": "note.txt"},
            {"name": "doc", "type": "URL", "mountPath": "fetched/doc.txt",
             "url": {"source": doc_url, "timeout": 30,
                     "headers": {"Accept": "text/plain"},
                     "insecureSkipTLSVerify": True}},
        ],
    })
    try:
        c.env.cluster.create_agent(ag, ns,
                                   {"engine": engine, "workspaceDir": "/workspace",
                                    "projects": [{"name": proj}]})
        spec = {
            "agentRef": {"name": ag},
            "project": proj,
            "model": "mock-model-a",
            "description": "RUN: cat note.txt > .t1; cat fetched/doc.txt > .u1; echo ok > .done",
        }
        j = c.env.cluster.create_job(job, ns, spec,
                                     "noop", engine, "j267 text and url context",
                                     max_runtime=30, wait_terminal=True)
        pfs = c.env.pod_fs(j)
        c.prove("podfs", "text note.txt", pfs.read(".t1").strip(),
                "j267-text-note", "the Text context is a file at its mountPath")
        c.prove("podfs", "url fetched doc.txt", pfs.read(".u1").strip(),
                "repo repo-a @ HEAD",
                "the URL context is fetched into the file at its mountPath")
    finally:
        pass


CASES = [
    CaseSpec(case_id="J267-01",
             title="A Project Text and URL context each reach the job worktree",
             journey="J267",
             description="A project with a Text context (a note) and a URL "
                         "context (a fetched document) is attached to an agent; "
                         "a job's RUN probe reads both files in the worktree - "
                         "the Text note and the URL-fetched README.",
             run=run_text_and_url),
]
