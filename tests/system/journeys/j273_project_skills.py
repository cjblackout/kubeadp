"""Journey J273: a Project's skills are cloned to /skills and reach a run.

A ``skills`` entry in Project.spec.skills names a repository of skills that the
controller turns into a git mount at ``/skills/<name>`` (skill_processor.go
processSkills, DefaultSkillsMountBase); repo-sync clones it (a skill is a
gitMount, like a repository) and a run of an attached Agent reads it. The /skills
volume is mounted in the agent pod (shared between repo-sync and the worker),
so a Job's "RUN:" shell reads a skill file by its absolute path.

The case runs a Job whose "RUN:" probe reads a skill repository's README from
/skills/<name> and proves the content the seeded gitea repository carries --
the repository's content for a plain skill, the named ref's content for a skill
at a non-default ref, and the private skill's content for one fetched through
the Secret named by its git.secretRef.

Real-only: the clone happens in the agent pod against a real gitea repository;
the offline run and the fault-injecting self-proof stub carry no /skills volume.

Covers: Project.spec.skills, .skills[] (the list), .skills[].name, .skills[].git,
.skills[].git.repository, .skills[].git.ref, .skills[].git.secretRef, .skills[].
git.secretRef.name. See the KA-181#32 report for the entries left to the seeded
repositories (git.path, git.names, git.names[], git.depth, git.recurseSubmodules).
"""
from __future__ import annotations

import sys

sys.path.insert(0, "/tests/system/runner")

from framework import CaseSpec  # noqa: E402
from gitea import ensure_gitea, ensure_git_secret  # noqa: E402


def _offline_marker(ctx) -> None:
    # The self-proof stub runs with mode "stub", not "real", so this case
    # fails there (required); the offline run runs with mode "fake".
    ctx.assert_eq("project-skills.real-only", ctx.env.mode, "fake")


def _skill_repo(ctx, repo):
    if ctx.env.mode != "real":
        return "https://git.example/mock/%s.git" % repo
    base, _creds = ensure_gitea()
    return "%s/mock/%s.git" % (base, repo)


def _del_secret(ctx, name):
    ctx.env.cluster.delete_kind("Secret", name, ctx.env.namespace)


def run_skill_plain(ctx, engine) -> None:
    """A plain skill: the repository's file appears at /skills/<name>."""
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    c = ctx
    ns = c.env.namespace
    proj = "j273-%s-proj" % engine
    ag = "j273-%s-agent" % engine
    job = "j273-%s-job" % engine
    try:
        c.env.cluster.create_project(proj, ns, {
            "displayName": "j273 skill",
            "skills": [{"name": "sk",
                        "git": {"repository": _skill_repo(c, "repo-a")}}],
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
                "description": "RUN: cat /skills/sk/README.md > .sk; echo ok > .done",
            },
            "noop", engine, "probe the skill", max_runtime=30,
            wait_terminal=True)
        pfs = c.env.pod_fs(jo)
        c.prove("podfs", "j273.01 skill at /skills/<name>",
                pfs.read(".sk").strip(), "repo repo-a @ HEAD",
                "the project skill is cloned to /skills/<name> by repo-sync and "
                "a run reads the repository's file from there")
    finally:
        pass


def run_skill_ref_and_private(ctx, engine) -> None:
    """A skill at a non-default ref carries that ref's content, and a private
    skill is cloned through the Secret named by git.secretRef."""
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    c = ctx
    ns = c.env.namespace
    proj = "j273-%s-proj2" % engine
    ag = "j273-%s-agent2" % engine
    job = "j273-%s-job2" % engine
    secret = "j273-%s-git-secret" % engine
    base, creds = ("", None)
    if c.env.mode == "real":
        base, creds = ensure_gitea()
    try:
        if creds is not None:
            ensure_git_secret(ns, secret, creds)
        c.env.cluster.create_project(proj, ns, {
            "displayName": "j273 skill ref + private",
            "skills": [
                {"name": "rel",
                 "git": {"repository": "%s/mock/repo-e.git" % base,
                         "ref": "release"}},
                {"name": "priv",
                 "git": {"repository": "%s/mock/repo-d.git" % base,
                         "secretRef": {"name": secret}}},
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
                "description": ("RUN: cat /skills/rel/README.md > .rel; "
                                "cat /skills/priv/README.md > .priv; "
                                "echo ok > .done"),
            },
            "noop", engine, "probe the skill ref and the private skill",
            max_runtime=30, wait_terminal=True)
        pfs = c.env.pod_fs(jo)
        c.prove("podfs", "j273.02 skill ref content",
                pfs.read(".rel").strip(), "repo repo-e @ release",
                "the skill carries the named ref's content (release, not main)")
        c.prove("podfs", "j273.02 private skill via secretRef",
                pfs.read(".priv").strip(), "repo repo-d @ HEAD",
                "the private skill repository is cloned through the Secret "
                "named by git.secretRef, so its content reaches /skills")
    finally:
        _del_secret(c, secret)


CASES: list[CaseSpec] = [
    CaseSpec(
        case_id="J273-01",
        title="a project skill is cloned to /skills and reaches a run",
        journey="J273",
        description=(
            "a Project with one skill (a repository) attached to an Agent; a Job "
            "whose RUN probe reads the skill repository's README from "
            "/skills/<name>; the repository's file is present there"),
        run=run_skill_plain,
    ),
    CaseSpec(
        case_id="J273-02",
        title="a skill at a ref and a private skill reach /skills",
        journey="J273",
        description=(
            "a Project with a skill at a non-default ref (release) and a private "
            "skill (secretRef); a Job reads both from /skills/<name>; the ref's "
            "distinct content and the private skill via the Secret are proven"),
        run=run_skill_ref_and_private,
    ),
]
