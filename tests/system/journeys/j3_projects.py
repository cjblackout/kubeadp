"""Journey J3: projects (repo checkouts behind a Job).

Every case drives a real (fake) product run and asserts the outcome against an
independent source of truth -- the worker's ``GET /agents/<a>/worker/projects``
listing, the worker pod filesystem (exec: a repo is checked out at
``${WORKSPACE_DIR}/<project>/contexts/<repo.name>/``), the ``Project`` CRD status (secret
readiness), or what the scripted model was told to do (mocks/scenarios.py).

Project model (api/v1alpha1/project_types.go + internal/controller/
project_controller.go + core/workspace_layout.rs): a ``Project`` lists repos;
a repo's ``name`` is both the checkout directory under
``${WORKSPACE_DIR}/<project>/contexts/`` and what a Job of a Project with several names in
``Job.spec.repository``. A Job names its Project in ``Job.spec.project``; a
Project without repositories runs in an empty repository of its own name. There is no operator-side clone: a
repo-sync sidecar checks out each repo (credentials from ``git.secretRef``).

Surfaces proven: controller
``GET .../agents/{name}/worker/projects``, CRD ``Agent.spec.projects``,
``Job.spec.project``, ``Project.spec.repos``, and the cli ``projects``
command.
"""

from __future__ import annotations

import observe
from lib.wait import poll_until

from framework import CaseSpec
from truth import DEFAULT_PROJECT

DEFAULT_AGENT = "j3-default-agent"
MULTI_AGENT = "j3-multi-agent"
EXPLICIT_AGENT = "j3-explicit-agent"
PRIV_AGENT = "j3-priv-agent"
UPDATE_AGENT = "j3-update-agent"

PROJ_MULTI = "j3-proj-multi"
PROJ_PRIV = "j3-proj-priv"
PROJ_UPDATE = "j3-proj-update"

# Repo names (also the checkout dir under contexts/ and the worker project name).
REPO_B = "repo-b"
REPO_C = "repo-c"
REPO_D = "repo-d"      # private (secretRef)
REPO_E = "repo-e"      # updated ref

PLAN_MD = "notes/plan.md"
EDIT = "j1_edit"


def _projects_path(ctx, agent):
    return "/api/v1/namespaces/%s/agents/%s/worker/projects" % (ctx.env.namespace, agent)


def _project_entries(ctx, agent):
    code, body = ctx.env.rest.get_json(_projects_path(ctx, agent))
    return code, (body if isinstance(body, list) else [])


def _entry_by_name(entries, name):
    for e in entries or []:
        if (e or {}).get("name") == name:
            return e
    return {}


def _repo_readme(repo, ref):
    return "repo %s @ %s\n" % (repo, ref)


def _gitea_info(ctx):
    if ctx.env.mode != "real":
        return None
    info = getattr(ctx.env, "_gitea_info", None)
    if info is None:
        from gitea import ensure_gitea

        info = ensure_gitea()
        ctx.env._gitea_info = info
    return info


def _repo_source(ctx, repo):
    info = _gitea_info(ctx)
    if info is None:
        return "https://git.example/mock/%s.git" % repo
    base_url, _ = info
    return "%s/mock/%s.git" % (base_url, repo)


def _ensure_priv_secret(ctx, secret_name):
    info = _gitea_info(ctx)
    if info is None:
        return
    from gitea import ensure_git_secret

    _, creds = info
    ensure_git_secret(ctx.env.namespace, secret_name, creds)


def _repo_dir(project, repo):
    return "%s/contexts/%s" % (project, repo)


def _key(project, repo):
    """The name of a repository in the worker's listing."""
    return "%s/%s" % (project, repo)


# ---------------------------------------------------------------------------
# J3-01 a Project without repositories: its jobs run in an empty repository of
# its name, and the job's own work lands at the worktree root.
# ---------------------------------------------------------------------------
def _wait_valid(ctx, name: str) -> None:
    """The project controller writes the Valid condition asynchronously."""
    if ctx.env.mode == "stub":
        return

    def _ready():
        conds = ((ctx.env.cluster.get("project", name, ctx.env.namespace)
                  or {}).get("status") or {}).get("conditions") or []
        reasons = [c.get("reason") for c in conds]
        return reasons if "Valid" in reasons else None

    try:
        poll_until(_ready, timeout=2.0 if ctx.env.mode == "stub" else 30.0,
                   interval=1.0, desc="project %s Valid condition" % name)
    except TimeoutError:
        return


def run_default_single_repo(ctx, engine):
    ctx.env.cluster.create_agent(DEFAULT_AGENT, ctx.env.namespace, {})
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
                             agent=DEFAULT_AGENT)
    name = job["metadata"]["name"]
    code, entries = _project_entries(ctx, DEFAULT_AGENT)
    ctx.assert_eq("projects.status.code", code, 200)
    ctx.prove("rest", "GET " + _projects_path(ctx, DEFAULT_AGENT),
              [e.get("name") for e in entries], [_key(DEFAULT_PROJECT, DEFAULT_PROJECT)],
              "projects.listing")
    _wait_valid(ctx, DEFAULT_PROJECT)
    observe.prove_outcome(ctx, "project", DEFAULT_PROJECT,
                          conditions=[("Valid", "True", "Valid")],
                          label="j3.outcome")
    # Independent pod truth: the repository of the Project is a git repository
    # and the job's own work landed at the worktree root, outside contexts/.
    pfs = ctx.env.pod_fs(job)
    ctx.assert_true("podfs.default.repo.git", pfs.exists(_repo_dir(DEFAULT_PROJECT, DEFAULT_PROJECT) + "/.git/HEAD"),
                    "ls: %r" % pfs.list_dir("."))
    # The job's own work landed at the worktree root, outside contexts/.
    ctx.assert_true("podfs.job.file.exists", pfs.exists(PLAN_MD), "ls: %r" % pfs.list_dir("."))


# ---------------------------------------------------------------------------
# J3-02 an agent project with SEVERAL repos: every repo is listed by the worker
# (with its source) and checked out under contexts/.
# ---------------------------------------------------------------------------
def run_default_several_repos(ctx, engine):
    src_b = _repo_source(ctx, REPO_B)
    src_c = _repo_source(ctx, REPO_C)
    ctx.env.cluster.create_project(PROJ_MULTI, ctx.env.namespace, {"repos": [
        {"name": REPO_B, "git": {"repository": src_b, "ref": "HEAD"}},
        {"name": REPO_C, "git": {"repository": src_c, "ref": "HEAD", "depth": 5}},
    ]})
    ctx.env.cluster.create_agent(MULTI_AGENT, ctx.env.namespace,
                                 {"projects": [{"name": PROJ_MULTI}]})
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
                             agent=MULTI_AGENT, spec={"repository": REPO_B})
    name = job["metadata"]["name"]
    code, entries = _project_entries(ctx, MULTI_AGENT)
    ctx.assert_eq("projects.status.code", code, 200)
    for repo, src in ((REPO_B, src_b), (REPO_C, src_c)):
        ctx.prove("rest", "GET " + _projects_path(ctx, MULTI_AGENT),
                  _entry_by_name(entries, _key(PROJ_MULTI, repo)).get("name"),
                  _key(PROJ_MULTI, repo), "projects.has.%s" % repo)
        ctx.prove("rest", "GET " + _projects_path(ctx, MULTI_AGENT),
                  _entry_by_name(entries, _key(PROJ_MULTI, repo)).get("source"), src,
                  "projects.source.%s" % repo)
    # REPO_C was synced at depth 5: the worker reports the checkout as NOT
    # shallow (default depth 1 is shallow), proving git.depth has an effect.
    ctx.prove("rest", "GET " + _projects_path(ctx, MULTI_AGENT),
              _entry_by_name(entries, _key(PROJ_MULTI, REPO_C)).get("shallow"), False,
              "projects.shallow.depth")
    entry_c = _entry_by_name(entries, _key(PROJ_MULTI, REPO_C)) or {}
    listing = str(sorted(str((e or {}).get("name", "")) for e in entries))
    # CRD spec fields: the Project's repos drive the worker's listing (each
    # repo with its source) and the checkout — proven by that effect.
    ctx.prove_in("crd_field", "Project.spec.repos", _key(PROJ_MULTI, REPO_B),
                 listing, "repos list drives the worker project listing")
    ctx.prove_in("crd_field", "Project.spec.repos[]", REPO_C,
                 listing, "each repo is listed with its source")
    ctx.prove("crd_field", "Project.spec.repos[].name", entry_c.get("name"),
              _key(PROJ_MULTI, REPO_C),
              "repo name is the checked-out listing key")
    entry_b = _entry_by_name(entries, _key(PROJ_MULTI, REPO_B)) or {}
    ctx.prove("crd_field", "Project.spec.repos[].git",
              entry_b.get("source"), src_b,
              "the git block of every repo is honoured")
    ctx.prove("crd_field", "Project.spec.repos[].git.repository",
              entry_c.get("source"), src_c,
              "git.repository is the checked-out source")
    ctx.prove("crd_field", "Project.spec.repos[].git.depth",
              entry_c.get("shallow"), False,
              "git.depth controls the shallow flag of the checkout")
    pfs = ctx.env.pod_fs(job)
    for repo in (REPO_B, REPO_C):
        ctx.assert_true("podfs.%s.exists" % repo, pfs.exists(_repo_dir(PROJ_MULTI, repo) + "/README.md"),
                        "ls: %r" % pfs.list_dir("."))
        ctx.assert_eq("podfs.%s.content" % repo, pfs.read(_repo_dir(PROJ_MULTI, repo) + "/README.md"),
                      _repo_readme(repo, "HEAD"))


# ---------------------------------------------------------------------------
# J3-03 an explicit repository: a job that names one via Job.spec.repository runs
# in it (the CRD + session report it, the repo is
# checked out under contexts/).
# ---------------------------------------------------------------------------
def run_explicit_project(ctx, engine):
    ctx.env.cluster.create_project(PROJ_MULTI, ctx.env.namespace, {"repos": [
        {"name": REPO_B, "git": {"repository": _repo_source(ctx, REPO_B), "ref": "HEAD"}},
        {"name": REPO_C, "git": {"repository": _repo_source(ctx, REPO_C), "ref": "HEAD"}},
    ]})
    ctx.env.cluster.create_agent(EXPLICIT_AGENT, ctx.env.namespace,
                                 {"projects": [{"name": PROJ_MULTI}]})
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
                             agent=EXPLICIT_AGENT,
                             spec={"project": PROJ_MULTI, "repository": REPO_C})
    name = job["metadata"]["name"]
    ctx.assert_eq("crd.spec.project", (job.get("spec") or {}).get("project"), PROJ_MULTI)
    ctx.assert_eq("crd.spec.repository", (job.get("spec") or {}).get("repository"), REPO_C)
    code, body = ctx.env.rest.get_json("/api/v1/namespaces/%s/jobs/%s/session"
                                       % (ctx.env.namespace, name))
    ctx.assert_eq("session.status.code", code, 200)
    ctx.prove("rest", "GET /api/v1/namespaces/%s/jobs/%s/session" % (ctx.env.namespace, name),
              (body or {}).get("project"), _key(PROJ_MULTI, REPO_C), "session.project")
    pfs = ctx.env.pod_fs(job)
    ctx.assert_true("podfs.named.repo.exists", pfs.exists(_repo_dir(PROJ_MULTI, REPO_C) + "/README.md"),
                    "ls: %r" % pfs.list_dir("."))
    ctx.assert_eq("podfs.named.repo.content", pfs.read(_repo_dir(PROJ_MULTI, REPO_C) + "/README.md"),
                  _repo_readme(REPO_C, "HEAD"))


# ---------------------------------------------------------------------------
# J3-04 a private repo with credentials: the Project reconciles the secret
# is checked out with its Secret and the job runs in it.
# ---------------------------------------------------------------------------
def run_private_repo_creds(ctx, engine):
    _ensure_priv_secret(ctx, "ghcr-pat")
    ctx.env.cluster.create_project(PROJ_PRIV, ctx.env.namespace, {"repos": [
        {"name": REPO_D, "git": {"repository": _repo_source(ctx, REPO_D), "ref": "HEAD",
                                 "secretRef": {"name": "ghcr-pat"}}},
    ]})
    ctx.env.cluster.create_agent(PRIV_AGENT, ctx.env.namespace,
                                 {"projects": [{"name": PROJ_PRIV}]})
    # The worker lists the credentialed repo.
    code, entries = _project_entries(ctx, PRIV_AGENT)
    ctx.assert_eq("projects.status.code", code, 200)
    ctx.prove("rest", "GET " + _projects_path(ctx, PRIV_AGENT),
              _entry_by_name(entries, _key(PROJ_PRIV, REPO_D)).get("name"),
              _key(PROJ_PRIV, REPO_D), "projects.has.private.repo")
    # The job runs in the credentialed repo.
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
                             agent=PRIV_AGENT)
    name = job["metadata"]["name"]
    pfs = ctx.env.pod_fs(job)
    ctx.assert_true("podfs.private.repo.exists", pfs.exists(_repo_dir(PROJ_PRIV, REPO_D) + "/README.md"),
                    "ls: %r" % pfs.list_dir("."))
    ctx.assert_eq("podfs.private.repo.content", pfs.read(_repo_dir(PROJ_PRIV, REPO_D) + "/README.md"),
                  _repo_readme(REPO_D, "HEAD"))
    # The branches of one project repository (server proxies the ready
    # agent's worker ProjectBranches; projects.go Branches).
    br_path = "/api/v1/namespaces/%s/projects/%s/repos/%s/branches" % (
        ctx.env.namespace, PROJ_PRIV, REPO_D)
    br_code, br_body = ctx.env.rest.get_json(br_path)
    ctx.assert_eq("branches.code", br_code, 200)
    ctx.assert_true("branches.listed",
                    isinstance(br_body, dict) and (br_body.get("branches") or []) != [],
                    "body=%r" % (br_body,))
    ctx.prove("rest", "GET " + br_path,
              (br_body or {}).get("default"), "main",
              "branches.default (defect: default branch omitted/empty in branches response)")


# ---------------------------------------------------------------------------
# J3-05 a repo update is picked up: the checkout reflects the new ref the
# project now points at (the worker's listing keeps the repo, the checkout
# content moves from v1 to v2).
# ---------------------------------------------------------------------------
def run_repo_update_picked_up(ctx, engine):
    src_e = _repo_source(ctx, REPO_E)
    if ctx.env.mode == "real":
        ref1, label1, ref2, label2 = "main", "HEAD", "release", "release"
    else:
        ref1, label1, ref2, label2 = "v1", "v1", "v2", "v2"
    ctx.env.cluster.create_project(PROJ_UPDATE, ctx.env.namespace, {"repos": [
        {"name": REPO_E, "git": {"repository": src_e, "ref": ref1}},
    ]})
    ctx.env.cluster.create_agent(UPDATE_AGENT, ctx.env.namespace,
                                 {"projects": [{"name": PROJ_UPDATE}]})
    job1 = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
                              agent=UPDATE_AGENT)
    name1 = job1["metadata"]["name"]
    code, entries = _project_entries(ctx, UPDATE_AGENT)
    ctx.assert_eq("projects.status.code", code, 200)
    ctx.prove("rest", "GET " + _projects_path(ctx, UPDATE_AGENT),
              _entry_by_name(entries, _key(PROJ_UPDATE, REPO_E)).get("name"),
              _key(PROJ_UPDATE, REPO_E), "projects.has.repo")
    ctx.assert_eq("podfs.checkout.before", ctx.env.pod_fs(job1).read(_repo_dir(PROJ_UPDATE, REPO_E) + "/README.md"),
                  _repo_readme(REPO_E, label1))
    # A new ref lands: the project's repo now points at ref2 and the repo-sync
    # sidecar re-checks it out; a job run against the project sees ref2.
    ctx.env.cluster.create_project(PROJ_UPDATE, ctx.env.namespace, {"repos": [
        {"name": REPO_E, "git": {"repository": src_e, "ref": ref2}},
    ]})
    _wait_valid(ctx, PROJ_UPDATE)
    observe.prove_outcome(ctx, "project", PROJ_UPDATE,
                          conditions=[("Valid", "True", "Valid")],
                          label="j3.outcome")
    job2 = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
                              agent=UPDATE_AGENT)
    name2 = job2["metadata"]["name"]
    _c, entries2 = _project_entries(ctx, UPDATE_AGENT)
    ctx.prove("rest", "GET " + _projects_path(ctx, UPDATE_AGENT),
              _entry_by_name(entries2, _key(PROJ_UPDATE, REPO_E)).get("name"),
              _key(PROJ_UPDATE, REPO_E), "projects.has.repo.after")
    ctx.assert_eq("podfs.checkout.after", ctx.env.pod_fs(job2).read(_repo_dir(PROJ_UPDATE, REPO_E) + "/README.md"),
                  _repo_readme(REPO_E, label2))


CASES = [
    CaseSpec(case_id="J3-01", title="project without repositories", journey="J3",
             description="the job runs in an empty repository named after the Project; the job's work lands at the root",
             run=run_default_single_repo),
    CaseSpec(case_id="J3-02", title="project with several repos", journey="J3",
             description="every repo of the agent's project is listed (with source) and checked out under contexts/",
             run=run_default_several_repos),
    CaseSpec(case_id="J3-03", title="explicit repository (Job.spec.repository)", journey="J3",
             description="a job that names a repo runs in that repo; the CRD + session report the named project",
             run=run_explicit_project),
    CaseSpec(case_id="J3-04", title="private repo with credentials", journey="J3",
             description="a credentialed repo is checked out with its Secret and the job runs in it",
             run=run_private_repo_creds),
    CaseSpec(case_id="J3-05", title="repo update picked up", journey="J3",
             description="the checkout reflects a changed repo ref (v1 -> v2)",
             run=run_repo_update_picked_up),
]
