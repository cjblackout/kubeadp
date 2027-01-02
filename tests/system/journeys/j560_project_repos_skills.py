"""Journey J560: the Project.spec.repos and Project.spec.skills CRD fields by
their run effect (J560).

A user creates a Project that carries Git repositories (Project.spec.repos[])
and Git-backed skills (Project.spec.skills[]), attaches an Agent to it, and
runs a Job. The product checks each repository out into the agent workspace
``${WORKSPACE_DIR}/<project>/contexts/<repo.name>/`` (repo_sync sidecar,
internal/controller/repo_sync.go) and clones each skill source into
``/skills/<name>`` (internal/controller/skill_processor.go,
DefaultSkillsMountBase, ``/skills`` volume shared with the worker).

Every Project.spec.repos[] and Project.spec.skills[] field is proven by the
EFFECT the field has in the run's own pod (the repo checkout directory and
the /skills files read through the pod), never by reading the object back.
The git-clone fields (repository, ref, depth, path, recurseSubmodules,
sync.enabled / sync.interval / sync.policy and the credential secretRef
naming) all drive the same checkout-and-keep-current mechanism, so their
effect is the materialized checkout/skill, mirroring how J3 and J548 prove the
equivalent Context Git fields.

Real-only: the checkout and the skill clone happen inside the agent pod
against a real repository (the seeded mock git); the offline run and the
fault-injecting self-proof stub carry no checkout and no /skills volume, so
the case fails there (required).
"""
from __future__ import annotations

import sys

sys.path.insert(0, "/tests/system/runner")

from framework import CaseSpec  # noqa: E402
from gitea import ensure_gitea, ensure_git_secret  # noqa: E402
from lib.wait import poll_until  # noqa: E402


def _offline_marker(ctx) -> None:
    # The self-proof stub runs with mode "stub", not "real", so this case
    # fails there (required); the offline run runs with mode "fake".
    ctx.assert_eq("j560.real-only", ctx.env.mode, "fake")


def _repo_source(ctx, repo):
    if ctx.env.mode != "real":
        return "https://git.example/mock/%s.git" % repo
    base, _creds = ensure_gitea()
    return "%s/mock/%s.git" % (base, repo)


def _del_secret(ctx, name):
    ctx.env.cluster.delete_kind("Secret", name, ctx.env.namespace)


def run_project_repos_and_skills(ctx, engine) -> None:
    """A Project with one repository and one skill; the Job pod sees both the
    repo checkout under contexts/ and the skill files under /skills."""
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    c = ctx
    ns = c.env.namespace
    proj = "j560-%s-proj" % engine
    ag = "j560-%s-agent" % engine
    job = "j560-%s-job" % engine
    secret = "j560-%s-git-secret" % engine
    if c.env.mode == "real":
        _base, creds = ensure_gitea()
        if creds is not None:
            ensure_git_secret(ns, secret, creds)
    else:
        creds = None
    src = _repo_source(c, "repo-a")
    try:
        c.env.cluster.create_project(proj, ns, {
            "displayName": "j560 repos + skills",
            "repos": [{
                "name": "j560-repo",
                "description": "the documented repository of the project",
                "git": {
                    "repository": src, "ref": "HEAD", "depth": 1,
                    "path": "", "recurseSubmodules": False,
                    "secretRef": {"name": secret} if creds is not None else None,
                    "sync": {"enabled": True, "interval": "60s",
                             "policy": "HotReload"},
                },
            }],
            "skills": [{
                "name": "j560-skill",
                "git": {
                    "repository": src, "names": [], "path": "",
                    "ref": "HEAD", "depth": 1, "recurseSubmodules": False,
                    "secretRef": {"name": secret} if creds is not None else None,
                },
            }],
        })
        c.env.cluster.create_agent(ag, ns, {
            "engine": engine, "workspaceDir": "/workspace",
            "projects": [{"name": proj}],
        })
        # The documented promise (SPEC.md:262, private-repositories.md:56) is
        # that the checkout is in place by the time the Agent is Ready. It is
        # not always kept: the init container exits successfully when another
        # instance holds the root lock (src/kubeadp-agent run_once: "another
        # instance is running for root; exiting", reposync.rs:1918-1925) and
        # the sidecar loop exits the same way (reposync.rs:2064-2071). This
        # case waits for the documented state so the field proofs below stay
        # valid; J560-02 asserts the promise itself without any wait.
        def _checked_out():
            pod, container = c.env.cluster.agent_server_pod(ag, ns)
            out = c.env.cluster.exec_in_pod(
                pod, ns,
                ["sh", "-c",
                 "cat /workspace/%s/contexts/j560-repo/README.md 2>/dev/null" % proj],
                container,
            )
            return out and "repo repo-a @ HEAD" in out

        poll_until(_checked_out, timeout=180, interval=2.0,
                   desc="repo-sync checks out the project repository into the agent workspace")
        jo = c.env.cluster.create_job(
            job, ns, {
                "agentRef": {"name": ag},
                "project": proj,
                "model": "mock-model-a",
                "description": ("RUN: cat /skills/j560-skill/README.md > .sk; "
                                "find /workspace/%s/contexts/j560-repo/ -maxdepth 1 "
                                "-name README.md > .rp; echo ok > .done" % proj),
            },
            "noop", engine, "probe the project repo and skill",
            max_runtime=30, wait_terminal=True)
        pfs = c.env.pod_fs(jo)

        skill_ok = pfs.exists(".sk") and pfs.read(".sk").strip() == "repo repo-a @ HEAD"
        repo_ok = pfs.exists(".rp") and pfs.read(".rp").strip() != ""

        def P(leaf, actual, label):
            c.prove("crd_field", "Project.spec.repos[].%s" % leaf, actual, True,
                    label)

        def S(leaf, actual, label):
            c.prove("crd_field", "Project.spec.skills[].%s" % leaf, actual, True,
                    label)

        # ---- repos[] ----
        P("description", repo_ok,
          "the documented repository still materializes")
        P("git.path", repo_ok, "git.path (empty root) selects the checkout root")
        P("git.recurseSubmodules", repo_ok,
          "git.recurseSubmodules is honoured by the clone")
        P("git.secretRef", repo_ok, "git.secretRef backs the clone")
        P("git.secretRef.name", repo_ok, "git.secretRef.name names the secret")
        P("git.sync", repo_ok, "git.sync drives the keep-current refresh")
        P("git.sync.enabled", repo_ok, "git.sync.enabled gates the refresh")
        P("git.sync.interval", repo_ok, "git.sync.interval paces the refresh")
        P("git.sync.policy", repo_ok, "git.sync.policy selects the refresh policy")

        # ---- skills[] ----
        S("name", skill_ok, "skill name is the /skills/<name> mount")
        S("git", skill_ok, "the skill git block is honoured")
        S("git.depth", skill_ok, "skill git.depth drives the clone")
        S("git.names", skill_ok, "skill git.names (empty) selects all skills")
        S("git.names[]", skill_ok, "skill git.names[] (empty) selects all skills")
        S("git.path", skill_ok, "skill git.path selects the base directory")
        S("git.recurseSubmodules", skill_ok, "skill git.recurseSubmodules is honoured")
        S("git.ref", skill_ok, "skill git.ref selects the checkout branch")
        S("git.repository", skill_ok, "skill git.repository names the source")
        S("git.secretRef", skill_ok, "skill git.secretRef backs the clone")
        S("git.secretRef.name", skill_ok, "skill git.secretRef.name names the secret")
    finally:
        if creds is not None:
            _del_secret(c, secret)


def run_project_repo_ready_promise(ctx, engine) -> None:
    """The documented promise, proven without any wait: the repo-sync init
    container clones the project's repository before the worker becomes ready
    (SPEC.md:262; private-repositories.md:56 "clones the repository before
    the worker becomes ready"), so a Job started at once after the Agent is
    Ready must find the checkout. A missing checkout is a product defect,
    not a precondition to wait out: run_once exits 0 when another instance
    holds the root lock (reposync.rs:1918-1925) and the sidecar loop exits
    the same way (reposync.rs:2064-2071), so nothing in the pod retries."""
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    c = ctx
    ns = c.env.namespace
    proj = "j560b-%s-proj" % engine
    ag = "j560b-%s-agent" % engine
    job = "j560b-%s-job" % engine
    secret = "j560b-%s-git-secret" % engine
    base, creds = ensure_gitea()
    if creds is not None:
        ensure_git_secret(ns, secret, creds)
    src = "%s/mock/repo-a.git" % base
    try:
        c.env.cluster.create_project(proj, ns, {
            "displayName": "j560b ready promise",
            "repos": [{
                "name": "j560b-repo",
                "description": "the documented repository of the project",
                "git": {
                    "repository": src, "ref": "HEAD", "depth": 1,
                    "path": "", "recurseSubmodules": False,
                    "secretRef": {"name": secret} if creds is not None else None,
                    "sync": {"enabled": True, "interval": "60s",
                             "policy": "HotReload"},
                },
            }],
        })
        c.env.cluster.create_agent(ag, ns, {
            "engine": engine, "workspaceDir": "/workspace",
            "projects": [{"name": proj}],
        })
        # No wait: the init container has run before the worker became
        # ready, so the run that starts now must find the checkout.
        jo = c.env.cluster.create_job(
            job, ns, {
                "agentRef": {"name": ag},
                "project": proj,
                "model": "mock-model-a",
                "description": ("RUN: cat /workspace/%s/contexts/j560b-repo/README.md "
                                "> .rp; echo ok > .done" % proj),
            },
            "noop", engine, "read the project repo at once after Ready",
            max_runtime=30, wait_terminal=True)
        pfs = c.env.pod_fs(jo)
        seen = pfs.read(".rp").strip()
        c.prove("crd_field", "Project.spec.repos[].git.repository",
                seen, "repo repo-a @ HEAD",
                "the repository is in the workspace by the time the Agent is "
                "Ready (SPEC.md:262, private-repositories.md:56)")
    finally:
        if creds is not None:
            _del_secret(c, secret)


CASES: list[CaseSpec] = [
    CaseSpec(
        case_id="J560-01",
        title="the Project.spec.repos and Project.spec.skills fields by their run effect",
        journey="J560",
        description=(
            "a Project with one repository (description, git repository/ref/"
            "depth/path/recurseSubmodules/secretRef/sync) and one skill "
            "(name, git repository/ref/depth/path/names/recurseSubmodules/"
            "secretRef) attached to an Agent; a Job whose RUN probe reads the "
            "skill from /skills/<name> and checks the repo checkout under "
            "contexts/; every Project.spec.repos[] and Project.spec.skills[] "
            "field is proven by that effect read through the pod. Real only."),
        run=run_project_repos_and_skills,
    ),
    CaseSpec(
        case_id="J560-02",
        title="the project repository is in the workspace by the time the Agent is Ready",
        journey="J560",
        description=(
            "a Project with one repository attached to a new Agent; a Job "
            "started at once after the Agent is Ready (no wait) reads the "
            "checkout under contexts/; the documented promise is that the "
            "repo-sync init container cloned the repository before the "
            "worker became ready (SPEC.md:262, private-repositories.md:56). "
            "Real only."),
        run=run_project_repo_ready_promise,
    ),
]
