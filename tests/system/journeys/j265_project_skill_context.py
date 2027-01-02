"""Journey J265: a Project's skill context (spec.contexts[].skill).

A ContextItem of type ``Skill`` names a Git repository of skills. For every
run of an attached Agent the Project's skills are resolved (run_creds.go)
and the worker fetches each skill repository into the run's skills
directory (run_settings.rs), where the engine discovers them.

This case proves the fetch by its content: a Project carries one skill
pointing at a public seeded gitea repository; a Job whose description is a
RUN probe locates the fetched skill directory under the run-credentials
directory (/etc/kubeadp-run) and reads the repository's README -- the
content the seed writes -- to prove the skill repository was fetched.

Only ``skill.repository`` is exercised here: the fetch of a run's skill does
not carry the skill's ``secretRef`` (it is dropped for run skills, so a
private skill repository cannot be attributed to that field). See the
KA-181#30 report for the file:line.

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


def _offline_marker(ctx) -> None:
    ctx.assert_eq("project-skill.carryable", ctx.env.mode, "fake")


def _skill_repo(ctx, repo: str) -> str:
    if ctx.env.mode != "real":
        return "https://git.example/mock/%s.git" % repo
    from gitea import ensure_gitea

    base, _creds = ensure_gitea()
    return "%s/mock/%s.git" % (base, repo)


def run_project_skill(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    c = ctx
    ns = ctx.env.namespace
    proj = "j265-proj-%s" % engine
    ag = "j265-agent-%s" % engine
    job = "j265-job-%s" % engine
    # A public seeded repository used as the skill source: its main README
    # carries the deterministic content "repo repo-a @ HEAD".
    repo = _skill_repo(c, "repo-a")
    c.env.cluster.create_project(proj, ns, {
        "displayName": "J265",
        "contexts": [
            {"name": "pubskill", "type": "Skill",
             "skill": {"repository": repo}},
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
            # The worker fetches the skill repository into creds_dir/settings/
            # (run_settings.rs:312-316) and passes it to opencode via
            # OPENCODE_CONFIG_CONTENT skills.paths[].
            "description": (
                "RUN: P=$(python3 -c 'import json,os; "
                "c=json.loads(os.environ.get(\"OPENCODE_CONFIG_CONTENT\",\"{}\")); "
                "ps=(c.get(\"skills\") or {}).get(\"paths\") or []; "
                "print(next((p for p in ps if p.endswith(\"/pubskill\")), \"\"))' "
                "2>/dev/null); "
                "if [ -z \"$P\" ]; then "
                "P=$(find / \"$HOME\" /tmp /var -type d -name pubskill "
                "-path '*/skills/*' 2>/dev/null | head -1); fi; "
                "cat \"$P/README.md\" > .sk 2>/dev/null; "
                "echo ok > .done"
            ),
        }
        j = c.env.cluster.create_job(job, ns, spec, "noop", engine,
                                     "j265 skill repository fetch",
                                     max_runtime=30, wait_terminal=True)
        pfs = c.env.pod_fs(j)
        c.prove("podfs", "skill.repository fetched into the run",
                pfs.read(".sk").strip(), "repo repo-a @ HEAD",
                "the skill repository is fetched into the run's skills dir")
    finally:
        pass


CASES = [
    CaseSpec(case_id="J265-01",
             title="A Project skill repository is fetched into the run",
             journey="J265",
             description="A project carries one skill context naming a public "
                         "git repository; a job's RUN probe locates the fetched "
                         "skill directory and reads the repository README to "
                         "prove the skill repository was fetched.",
             run=run_project_skill),
]
