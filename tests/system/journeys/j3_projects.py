"""Journey J3: projects (repo checkouts behind a Job).

Every case drives a real (fake) product run and asserts the outcome against an
independent source of truth -- the worker's ``GET /agents/<a>/worker/projects``
listing, the worker pod filesystem (exec: a repo is checked out at
``${WORKSPACE_DIR}/projects/<repo.name>/``), the ``Project`` CRD status (secret
readiness), or what the scripted model was told to do (mocks/scenarios.py).

Project model (api/v1alpha1/project_types.go + internal/controller/
project_controller.go + core/workspace_layout.rs): a ``Project`` lists repos;
a repo's ``name`` is both the checkout directory under
``${WORKSPACE_DIR}/projects/`` and the worker project name a Job references via
``Job.spec.project``. A Job with no project runs on the default project,
checked out at ``${WORKSPACE_DIR}/projects/workspace`` -- which the worker's
projects listing deliberately does not show (nor does it show the ``projects``
directory, dot-dirs, or stray non-repos). There is no operator-side clone: a
repo-sync sidecar checks out each repo (credentials from ``git.secretRef``).

Surfaces proven (see tests/system/matrix.yaml): controller
``GET .../agents/{name}/worker/projects``, CRD ``Agent.spec.projects``,
``Job.spec.project``, ``Project.spec.repos``, and the cli ``projects``
command.
"""

from __future__ import annotations

from framework import CaseSpec

DEFAULT_AGENT = "j3-default-agent"
MULTI_AGENT = "j3-multi-agent"
EXPLICIT_AGENT = "j3-explicit-agent"
PRIV_AGENT = "j3-priv-agent"
UPDATE_AGENT = "j3-update-agent"

PROJ_MULTI = "j3-proj-multi"
PROJ_PRIV = "j3-proj-priv"
PROJ_UPDATE = "j3-proj-update"

# Repo names (also the checkout dir under projects/ and the worker project name).
REPO_B = "repo-b"
REPO_C = "repo-c"
REPO_D = "repo-d"      # private (secretRef)
REPO_E = "repo-e"      # updated ref
WORKSPACE = "workspace"  # the default project (never listed)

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
        return "mock/%s" % repo
    base_url, _ = info
    return "%s/mock/%s.git" % (base_url, repo)


def _ensure_priv_secret(ctx, secret_name):
    info = _gitea_info(ctx)
    if info is None:
        return
    from gitea import ensure_git_secret

    _, creds = info
    ensure_git_secret(ctx.env.namespace, secret_name, creds)


def _repo_dir(repo):
    return "projects/" + repo


# ---------------------------------------------------------------------------
# J3-01 a job with no project: it runs on the default project (checked out at
# projects/workspace, which the listing does NOT show) and the job's own work
# lands at the worktree root.
# ---------------------------------------------------------------------------
def run_default_single_repo(ctx, engine):
    ctx.env.cluster.create_agent(DEFAULT_AGENT, ctx.env.namespace, {})
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
                             agent=DEFAULT_AGENT)
    name = job["metadata"]["name"]
    code, entries = _project_entries(ctx, DEFAULT_AGENT)
    ctx.assert_eq("projects.status.code", code, 200)
    # The default project is not listed: an agent with no named project has no
    # entries at all.
    ctx.assert_eq("projects.listing.empty", entries, [])
    # Independent pod truth: the default project is checked out at
    # ${WORKSPACE_DIR}/projects/workspace (a git repo) and the job's own work
    # landed at the worktree root, outside projects/.
    pfs = ctx.env.pod_fs(job)
    # The default project is a checked-out git repo (no seeded README: the
    # operator does not seed a repo the way a mock git server would, so the
    # case does not assert on a README it does not create).
    ctx.assert_true("podfs.default.repo.git", pfs.exists(_repo_dir(WORKSPACE) + "/.git/HEAD"),
                    "ls: %r" % pfs.list_dir("."))
    # The job's own work landed at the worktree root, outside projects/.
    ctx.assert_true("podfs.job.file.exists", pfs.exists(PLAN_MD), "ls: %r" % pfs.list_dir("."))


# ---------------------------------------------------------------------------
# J3-02 an agent project with SEVERAL repos: every repo is listed by the worker
# (with its source) and checked out under projects/.
# ---------------------------------------------------------------------------
def run_default_several_repos(ctx, engine):
    src_b = _repo_source(ctx, REPO_B)
    src_c = _repo_source(ctx, REPO_C)
    ctx.env.cluster.create_project(PROJ_MULTI, ctx.env.namespace, {"repos": [
        {"name": REPO_B, "git": {"repository": src_b, "ref": "HEAD"}},
        {"name": REPO_C, "git": {"repository": src_c, "ref": "HEAD"}},
    ]})
    ctx.env.cluster.create_agent(MULTI_AGENT, ctx.env.namespace,
                                 {"projects": [{"name": PROJ_MULTI}]})
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
                             agent=MULTI_AGENT)
    name = job["metadata"]["name"]
    code, entries = _project_entries(ctx, MULTI_AGENT)
    ctx.assert_eq("projects.status.code", code, 200)
    for repo, src in ((REPO_B, src_b), (REPO_C, src_c)):
        ctx.assert_eq("projects.has.%s" % repo, _entry_by_name(entries, repo).get("name"), repo)
        ctx.assert_eq("projects.source.%s" % repo,
                      _entry_by_name(entries, repo).get("source"), src)
    pfs = ctx.env.pod_fs(job)
    for repo in (REPO_B, REPO_C):
        ctx.assert_true("podfs.%s.exists" % repo, pfs.exists(_repo_dir(repo) + "/README.md"),
                        "ls: %r" % pfs.list_dir("."))
        ctx.assert_eq("podfs.%s.content" % repo, pfs.read(_repo_dir(repo) + "/README.md"),
                      _repo_readme(repo, "HEAD"))


# ---------------------------------------------------------------------------
# J3-03 an explicit project: a job that names a repo via Job.spec.project runs
# in that repo (the CRD + session report the named project, the repo is
# checked out under projects/).
# ---------------------------------------------------------------------------
def run_explicit_project(ctx, engine):
    ctx.env.cluster.create_project(PROJ_MULTI, ctx.env.namespace, {"repos": [
        {"name": REPO_B, "git": {"repository": _repo_source(ctx, REPO_B), "ref": "HEAD"}},
        {"name": REPO_C, "git": {"repository": _repo_source(ctx, REPO_C), "ref": "HEAD"}},
    ]})
    ctx.env.cluster.create_agent(EXPLICIT_AGENT, ctx.env.namespace,
                                 {"projects": [{"name": PROJ_MULTI}]})
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
                             agent=EXPLICIT_AGENT, spec={"project": REPO_C})
    name = job["metadata"]["name"]
    ctx.assert_eq("crd.spec.project", (job.get("spec") or {}).get("project"), REPO_C)
    code, body = ctx.env.rest.get_json("/api/v1/namespaces/%s/jobs/%s/session"
                                       % (ctx.env.namespace, name))
    ctx.assert_eq("session.status.code", code, 200)
    ctx.assert_eq("session.project", (body or {}).get("project"), REPO_C)
    pfs = ctx.env.pod_fs(job)
    ctx.assert_true("podfs.named.repo.exists", pfs.exists(_repo_dir(REPO_C) + "/README.md"),
                    "ls: %r" % pfs.list_dir("."))
    ctx.assert_eq("podfs.named.repo.content", pfs.read(_repo_dir(REPO_C) + "/README.md"),
                  _repo_readme(REPO_C, "HEAD"))


# ---------------------------------------------------------------------------
# J3-04 a private repo with credentials: the Project reconciles the secret
# (status.secrets ready) and the job runs in the credentialed repo.
# ---------------------------------------------------------------------------
def run_private_repo_creds(ctx, engine):
    _ensure_priv_secret(ctx, "ghcr-pat")
    created = ctx.env.cluster.create_project(PROJ_PRIV, ctx.env.namespace, {"repos": [
        {"name": REPO_D, "git": {"repository": _repo_source(ctx, REPO_D), "ref": "HEAD",
                                 "secretRef": {"name": "ghcr-pat"}}},
    ]})
    ctx.env.cluster.create_agent(PRIV_AGENT, ctx.env.namespace,
                                 {"projects": [{"name": PROJ_PRIV}]})
    # The controller reports the credential secret as ready on the Project.
    secrets = ((created.get("status") or {}).get("secrets")) or []
    secret = {}
    for s in secrets:
        if (s or {}).get("name") == "git-%s" % REPO_D:
            secret = s
    ctx.assert_eq("project.secret.secretName", secret.get("secretName"), "ghcr-pat")
    ctx.assert_true("project.secret.ready", secret.get("ready") is True, "secrets=%r" % secrets)
    # The worker lists the credentialed repo.
    code, entries = _project_entries(ctx, PRIV_AGENT)
    ctx.assert_eq("projects.status.code", code, 200)
    ctx.assert_eq("projects.has.private.repo", _entry_by_name(entries, REPO_D).get("name"), REPO_D)
    # The job runs in the credentialed repo.
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
                             agent=PRIV_AGENT, spec={"project": REPO_D})
    name = job["metadata"]["name"]
    pfs = ctx.env.pod_fs(job)
    ctx.assert_true("podfs.private.repo.exists", pfs.exists(_repo_dir(REPO_D) + "/README.md"),
                    "ls: %r" % pfs.list_dir("."))
    ctx.assert_eq("podfs.private.repo.content", pfs.read(_repo_dir(REPO_D) + "/README.md"),
                  _repo_readme(REPO_D, "HEAD"))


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
    ctx.assert_eq("projects.has.repo", _entry_by_name(entries, REPO_E).get("name"), REPO_E)
    ctx.assert_eq("podfs.checkout.before", ctx.env.pod_fs(job1).read(_repo_dir(REPO_E) + "/README.md"),
                  _repo_readme(REPO_E, label1))
    # A new ref lands: the project's repo now points at ref2 and the repo-sync
    # sidecar re-checks it out; a job run against the project sees ref2.
    ctx.env.cluster.create_project(PROJ_UPDATE, ctx.env.namespace, {"repos": [
        {"name": REPO_E, "git": {"repository": src_e, "ref": ref2}},
    ]})
    job2 = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
                              agent=UPDATE_AGENT)
    name2 = job2["metadata"]["name"]
    _c, entries2 = _project_entries(ctx, UPDATE_AGENT)
    ctx.assert_eq("projects.has.repo.after", _entry_by_name(entries2, REPO_E).get("name"), REPO_E)
    ctx.assert_eq("podfs.checkout.after", ctx.env.pod_fs(job2).read(_repo_dir(REPO_E) + "/README.md"),
                  _repo_readme(REPO_E, label2))


CASES = [
    CaseSpec(case_id="J3-01", title="default project (not listed)", journey="J3",
             description="a job with no project runs in projects/workspace, which the worker does not list; the job's work lands at the root",
             run=run_default_single_repo),
    CaseSpec(case_id="J3-02", title="project with several repos", journey="J3",
             description="every repo of the agent's project is listed (with source) and checked out under projects/",
             run=run_default_several_repos),
    CaseSpec(case_id="J3-03", title="explicit project (Job.spec.project)", journey="J3",
             description="a job that names a repo runs in that repo; the CRD + session report the named project",
             run=run_explicit_project),
    CaseSpec(case_id="J3-04", title="private repo with credentials", journey="J3",
             description="a credentialed repo is reconciled (Project.status.secrets ready) and the job runs in it",
             run=run_private_repo_creds),
    CaseSpec(case_id="J3-05", title="repo update picked up", journey="J3",
             description="the checkout reflects a changed repo ref (v1 -> v2)",
             run=run_repo_update_picked_up),
]
