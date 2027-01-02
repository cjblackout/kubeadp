"""Journey J176: a Job's git skills (spec.skills) are fetched into the run.

A user attaches external skills to a Job: ``spec.skills`` is a list
(``skills``, ``skills[]``) where each entry carries an identifier
(``skills[].name``) and a Git source (``skills[].git``) naming the repository
(``skills[].git.repository``) and the ref to check out
(``skills[].git.ref``). The controller resolves them for the run
(run_creds.go resolveRunCreds -> processSkills -> RunSkillEntry{Name,
Git: RunGitSource{Repository, Ref, ...}}) and the worker fetches each skill
repository into the run's skills directory under the run-credentials
directory (run_settings.rs) where the engine discovers it.

This case proves the fetch by its content: the Job carries one skill pointing
at the public seeded gitea repository ``repo-e`` with ``ref: release``; a RUN
probe in the job description locates the fetched skill directory under
/etc/kubeadp-run and reads the repository's README -- the content the seed
writes -- to prove the skill repository was fetched. The skill directory is
found by its name (``skills[].name``), and the README it carries is the
release content (``skills[].git.repository`` + ``skills[].git.ref``).

Covered Job.spec entries: skills; skills[]; skills[].name;
skills[].git.repository; skills[].git.ref.

The remaining ``skills[].git`` sub-fields (depth, names, names[], path,
recurseSubmodules, secretRef, secretRef.name) have no observable effect for
a Job run; they are reported with file:line in the portion report, not left
open without a reason.

Real-only: the offline product has no worker to fetch a skill repository, so
the offline path records one honest marker.
"""
from __future__ import annotations

import sys

sys.path.insert(0, "/tests/system/runner")

from framework import CaseSpec  # noqa: E402
from gitea import ensure_gitea  # noqa: E402


def _offline_marker(ctx) -> None:
    # The self-proof stub runs with mode "stub", not "real", so this case
    # fails there (required); the offline run runs with mode "fake".
    ctx.assert_eq("job-git-skills.real-only", ctx.env.mode, "fake")


def _skill_name(engine: str) -> str:
    # A safe run-credential name unique per engine (locate by directory name).
    return "j176skill%s" % engine


def run_git_skills(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    c = ctx
    ns = c.env.namespace
    proj = "j176-%s-proj" % engine
    ag = "j176-%s-agent" % engine
    job = "j176-%s-job" % engine
    skill = _skill_name(engine)
    base, _creds = ensure_gitea()
    try:
        c.env.cluster.create_project(proj, ns, {"displayName": "j176 git skills"})
        c.env.cluster.create_agent(ag, ns, {
            "engine": engine, "workspaceDir": "/workspace",
            "projects": [{"name": proj}],
        })
        jo = c.env.cluster.create_job(
            job, ns, {
                "agentRef": {"name": ag},
                "project": proj,
                "model": "mock-model-a",
                "skills": [{
                    "name": skill,
                    "git": {
                        "repository": "%s/mock/repo-e.git" % base,
                        "ref": "release",
                    },
                }],
                # The worker fetches git skills into creds_dir/settings/
                # (run_settings.rs:312-316) and exposes them to opencode via
                # OPENCODE_CONFIG_CONTENT skills.paths[]. Locate the skill dir
                # from OPENCODE_CONFIG_CONTENT first, then fall back to finding
                # it under */settings/*/skills/* or */.gemini/skills/*.
                "description": (
                    "RUN: P=$(python3 -c 'import json,os; "
                    "c=json.loads(os.environ.get(\"OPENCODE_CONFIG_CONTENT\",\"{}\")); "
                    "ps=(c.get(\"skills\") or {}).get(\"paths\") or []; "
                    "print(next((p for p in ps if p.endswith(\"/%s\")), \"\"))' "
                    "2>/dev/null); "
                    "if [ -z \"$P\" ]; then "
                    "P=$(find / \"$HOME\" /tmp /var -type d -name %s "
                    "-path '*/skills/*' 2>/dev/null | head -1); fi; "
                    "cat \"$P/README.md\" > .sk 2>/dev/null; "
                    "echo ok > .done" % (skill, skill)
                ),
            },
            "noop", engine, "git skills repository fetch",
            max_runtime=30, wait_terminal=True)
        pfs = c.env.pod_fs(jo)
        # skills[].git.repository + skills[].git.ref fetched into the run's
        # skills dir, located by skills[].name -- the README carries the
        # release content the seed writes.
        c.prove("podfs", "j176.01 git skill fetched into the run",
                pfs.read(".sk").strip(), "repo repo-e @ release",
                "the git skill is fetched into the run's skills dir by name and ref")
    finally:
        pass


CASES = [
    CaseSpec(
        "J176-01",
        title="a Job's git skills are fetched into the run",
        journey="J176",
        description=(
            "run a Job with spec.skills [] name+git (repository=repo-e, "
            "ref=release); a RUN probe locates the fetched skill directory "
            "by its name and reads the repository README to prove the git "
            "skill was fetched by repository and ref"),
        run=run_git_skills,
        replaces=["case_jobs_08_job_tooling_and_ref"]),
]
