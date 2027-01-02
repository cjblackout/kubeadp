"""Journey J556: a Project's skills (spec.skills[]) are fetched into the run.

A SkillSource in Project.spec.skills is added to every attached Agent (before
the Agent's own skills) and resolved to a skill context by the Project
controller (project_controller.go projectSkills). For every run the worker
fetches each skill repository into the run's skills directory
(run_settings.rs), where the engine discovers them.

This case proves the fetch by its content: a Project carries one skill
(source ``skills``) pointing at a public seeded gitea repository on a named
ref; a Job whose description is a RUN probe locates the fetched skill
directory under the run-credentials directory (/etc/kubeadp-run) by the skill
name and reads the repository's README -- the content the seed writes -- to
prove the skill repository was fetched with the name the case specifies.

Only ``skills[].name``, ``skills[].git``, ``skills[].git.repository`` and
``skills[].git.ref`` are exercised here by content: the fetch of a run's skill
does not carry the skill's ``secretRef`` (it is dropped for run skills, so a
private skill repository cannot be attributed to that field), and the seeded
repositories carry no subdirectory or second skill to attribute ``git.path``
and ``git.names`` to. See the KA-181#38 report for the file:line of the
entries left to the report.

Real-only: the offline product has no worker to fetch a skill repository, so
the offline path records one honest marker.
"""
from __future__ import annotations

import os
import sys

_SYSTEM_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from truth import wait_worker_worktree  # noqa: E402


def _offline_marker(ctx) -> None:
    ctx.assert_eq("project-skills.carryable", ctx.env.mode, "fake")


def _skill_repo(ctx, repo: str) -> str:
    if ctx.env.mode != "real":
        return "https://git.example/mock/%s.git" % repo
    from gitea import ensure_gitea

    base, _creds = ensure_gitea()
    return "%s/mock/%s.git" % (base, repo)


def run_skills(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    c = ctx
    ns = ctx.env.namespace
    proj = "j556-proj-%s" % engine
    ag = "j556-agent-%s" % engine
    job = "j556-job-%s" % engine
    # A public seeded repository used as the skill source: its main README
    # carries the deterministic content "repo repo-a @ HEAD".
    repo = _skill_repo(c, "repo-a")
    skill_name = "pubskill"  # the skills directory name (/skills/<name>/)
    c.env.cluster.create_project(proj, ns, {
        "displayName": "J556 skills",
        "skills": [
            {"name": skill_name,
             "git": {"repository": repo, "ref": "main"}},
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
            # The worker fetches the skill repository into the run's skills
            # directory under the access root (access_token.rs:110-114); locate
            # it by the skill name and read the repository's README.
            "description": (
                "RUN: P=$(find \"${KUBEADP_ACCESS_ROOT:-/run/kubeadp-agent}\" -type d -name %s "
                "-path '*/skills/*' 2>/dev/null | head -1); "
                "cat \"$P/README.md\" > .sk 2>/dev/null; "
                "echo ok > .done" % skill_name
            ),
        }
        j = c.env.cluster.create_job(job, ns, spec, "noop", engine,
                                     "j556 skill repository fetch",
                                     max_runtime=30, wait_terminal=True)
        worktree_job = wait_worker_worktree(c.env.cluster, j["metadata"]["name"], ns)
        pfs = c.env.pod_fs(worktree_job)
        c.prove("podfs", "skills[].git.repository fetched into the run",
                pfs.read(".sk").strip(), "repo repo-a @ HEAD",
                "the skill repository is fetched into the run's skills dir "
                "named by skills[].name")
    finally:
        pass


CASES = [
    CaseSpec(case_id="J556-01",
             title="A Project's skills are fetched into the run",
             journey="J556",
             description="A project carries one skill (spec.skills[]) naming a "
                         "public git repository on a named ref; a job's RUN probe "
                         "locates the fetched skill directory by the skill name "
                         "and reads the repository README to prove the skill "
                         "repository was fetched.",
             run=run_skills),
]
