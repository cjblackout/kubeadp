"""Journey J273: a Project's skills are fetched into the run.

A ``skills`` entry in Project.spec.skills names a repository of skills. For a
Job the Project's skills are resolved per-run (run_creds.go buildRunPayload ->
projectSkills, project_controller.go:286; populateRunSettingsPayload,
run_creds.go:879-905) and the worker fetches each skill repository into the
run's skills directory under the run-credentials directory
(src/kubeadp-agent/src/core/run_settings.rs) where the engine discovers it.
Project skills are NOT materialised as files under ``/skills/`` in the agent
pod for a Job -- they travel per-run, so a Job's "RUN:" shell locates a skill
directory by its name under /etc/kubeadp-run (the same surface the accepted
siblings J176 and J556 read) and reads the repository's README.

The case runs a Job whose "RUN:" probe reads a skill repository's README from
the run's skills dir (found by name) and proves the content the seeded gitea
repository carries -- the repository's content for a plain skill and the named
ref's content for a skill at a non-default ref.

The per-run skill fetch does NOT carry a skill's ``secretRef``: populateRunSettingsPayload
drops it (the RunGitSource at internal/kubeadp/run_creds.go:37-44 has no auth
field), so a private skill repository cannot be attributed to
``.skills[].git.secretRef`` for a run -- that is documented, not left silent.

Real-only: the per-run fetch happens in the worker against a real gitea
repository; the offline run and the fault-injecting self-proof stub carry no
run-credentials directory.

Covers: Project.spec.skills, .skills[] (the list), .skills[].name,
.skills[].git, .skills[].git.repository, .skills[].git.ref. See the KA-181#32
report for the entries left to the seeded repositories (git.path, git.names,
git.names[], git.depth, git.recurseSubmodules, and the run-dropped
git.secretRef and git.secretRef.name).
"""
from __future__ import annotations

import sys

sys.path.insert(0, "/tests/system/runner")

from framework import CaseSpec  # noqa: E402
from gitea import ensure_gitea  # noqa: E402


def _offline_marker(ctx) -> None:
    # The self-proof stub runs with mode "stub", not "real", so this case
    # fails there (required); the offline run runs with mode "fake".
    ctx.assert_eq("project-skills.real-only", ctx.env.mode, "fake")


def _skill_repo(ctx, repo):
    if ctx.env.mode != "real":
        return "https://git.example/mock/%s.git" % repo
    base, _creds = ensure_gitea()
    return "%s/mock/%s.git" % (base, repo)


# The RUN probe locates a fetched skill directory under the run's skills
# directory in the access root (${KUBEADP_ACCESS_ROOT:-/run/kubeadp-agent},
# src/kubeadp-agent/src/core/access_token.rs:110-114) by its name and copies
# its README to a worktree file for pod_fs proof.
def _skill_probe(name):
    return (
        "RUN: P=$(find \"${KUBEADP_ACCESS_ROOT:-/run/kubeadp-agent}\" -type d -name %s "
        "-path '*/skills/*' 2>/dev/null | head -1); "
        "if [ -n \"$P\" ]; then cat \"$P/README.md\" > .sk; fi; "
        "echo ok > .done" % name
    )


def run_skill_plain(ctx, engine) -> None:
    """A plain skill: the repository's file is fetched into the run's skills
    dir (found by name) and a run reads the repository's file from there."""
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
                "description": _skill_probe("sk"),
            },
            "noop", engine, "probe the skill", max_runtime=30,
            wait_terminal=True)
        pfs = c.env.pod_fs(jo)
        c.prove("podfs", "j273.01 skill fetched into the run",
                pfs.read(".sk").strip(), "repo repo-a @ HEAD",
                "the project skill is fetched into the run's skills dir by "
                "name (repo-sync/worker per-run fetch) and a run reads the "
                "repository's file from there")
    finally:
        pass


def run_skill_ref(ctx, engine) -> None:
    """A skill at a non-default ref carries that ref's content. A per-run
    skill fetch does not carry a skill's secretRef (it is dropped in
    populateRunSettingsPayload, internal/kubeadp/run_creds.go:37-44), so a
    private skill cannot be attributed to it; instead the second skill proves
    the Project carries several named skills, each fetched per-run on its own
    ref/content under its own name."""
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    c = ctx
    ns = c.env.namespace
    proj = "j273-%s-proj2" % engine
    ag = "j273-%s-agent2" % engine
    job = "j273-%s-job2" % engine
    try:
        c.env.cluster.create_project(proj, ns, {
            "displayName": "j273 skill ref + list",
            "skills": [
                {"name": "rel",
                 "git": {"repository": _skill_repo(c, "repo-e"),
                         "ref": "release"}},
                {"name": "plain",
                 "git": {"repository": _skill_repo(c, "repo-a")}},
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
                # Two named skills fetched per-run into creds_dir/settings/
                # (run_settings.rs:312-316): prove each by name.
                "description": (
                    "RUN: "
                    "P=$(python3 -c 'import json,os; "
                    "c=json.loads(os.environ.get(\"OPENCODE_CONFIG_CONTENT\",\"{}\")); "
                    "ps=(c.get(\"skills\") or {}).get(\"paths\") or []; "
                    "print(next((p for p in ps if p.endswith(\"/rel\")), \"\"))' "
                    "2>/dev/null); "
                    "if [ -z \"$P\" ]; then "
                    "P=$(find / \"$HOME\" /tmp /var -type d -name rel "
                    "-path '*/skills/*' 2>/dev/null | head -1); fi; "
                    "[ -n \"$P\" ] && cat \"$P/README.md\" > .rel; "
                    "Q=$(python3 -c 'import json,os; "
                    "c=json.loads(os.environ.get(\"OPENCODE_CONFIG_CONTENT\",\"{}\")); "
                    "ps=(c.get(\"skills\") or {}).get(\"paths\") or []; "
                    "print(next((p for p in ps if p.endswith(\"/plain\")), \"\"))' "
                    "2>/dev/null); "
                    "if [ -z \"$Q\" ]; then "
                    "Q=$(find / \"$HOME\" /tmp /var -type d -name plain "
                    "-path '*/skills/*' 2>/dev/null | head -1); fi; "
                    "[ -n \"$Q\" ] && cat \"$Q/README.md\" > .plain; "
                    "echo ok > .done"
                ),
            },
            "noop", engine, "probe the skill ref and the skill list",
            max_runtime=30, wait_terminal=True)
        pfs = c.env.pod_fs(jo)
        c.prove("podfs", "j273.02 skill ref content",
                pfs.read(".rel").strip(), "repo repo-e @ release",
                "the skill carries the named ref's content (release, not main)")
        c.prove("podfs", "j273.02 second named skill reaches the run",
                pfs.read(".plain").strip(), "repo repo-a @ HEAD",
                "a Project may carry several skills; each named skill is "
                "fetched into the run's skills dir on its own content")
    finally:
        pass


CASES: list[CaseSpec] = [
    CaseSpec(
        case_id="J273-01",
        title="a project skill is fetched into the run and reaches a run",
        journey="J273",
        description=(
            "a Project with one skill (a repository) attached to an Agent; a Job "
            "whose RUN probe locates the fetched skill directory by name in the "
            "run's skills dir and reads the repository's README; the repository's "
            "file is present there"),
        run=run_skill_plain,
    ),
    CaseSpec(
        case_id="J273-02",
        title="a skill at a ref and a multi-skill list reach the run",
        journey="J273",
        description=(
            "a Project with a skill at a non-default ref (release) plus a second "
            "named skill (a per-run skill fetch carries no secretRef, so a "
            "private skill is not attributable to it); a Job reads both from the "
            "run's skills dir by name; the ref's distinct content and the "
            "multiple named skills are proven"),
        run=run_skill_ref,
    ),
]
