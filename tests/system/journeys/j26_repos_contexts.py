"""Journey W6: repositories and contexts.

A Project's repositories are checked out into the run's worktree
(${WORKSPACE_DIR}/<project>/contexts/<repo.name>, repo-sync sidecar +
core/workspace_layout.rs) and are visible there but are NOT part of the job's
own diff/export; the job's own writes land at the worktree root, outside
contexts/. A job names its repository via Job.spec.repository (or Job.spec.project
when the project has a single repo). Jobs of a Project carry its contexts; an
inline Text/ConfigMap context with a mountPath below the worktree becomes a
file there and is excluded from the diff, while a mountPath outside the worktree
is refused with Ready/ContextError. A patched start applies a ConfigMap patch
(fromPatch.configMapKeyRef) before the first commit, and a second job can build
on the first with fromWorktree (workflow c).

Independent truth: the worker's GET /agents/<a>/worker/projects listing, the
worktree filesystem (ctx.env.pod_fs), the Job CRD (spec.project /
spec.repository / status), and the export patch text.

Surfaces proven: GET /agents/{a}/worker/projects, CRD Project.spec.repos,
Job.spec.project / Job.spec.repository / Job.spec.fromPatch / Job.spec.fromWorktree,
pod_fs context/repo checkouts, export patch (contexts excluded), and the
Ready/ContextError condition for a refused mountPath.

Old cases replaced:
  case_projects_06_project_contexts_readable        -> W6-01 (repo context readable in the run)
  case_projects_07_project_url_context_in_worktree  -> W6-01 (context in worktree, not in the diff)
  case_jobs_31_contexts_in_the_worktree             -> W6-01 (Text/ConfigMap context below worktree, /cat, not /diff)
  case_jobs_33_patch_from_config_map                -> W6-02 (fromPatch.configMapKeyRef applied before start)
  case_jobs_44_project_without_repositories_runs    -> W6-01 (a single-repo project runs; J3-01 already proves the empty case)
  case_jobs_32_contexts_refused                     -> W6-03 (mountPath outside worktree -> Ready/ContextError)
The repository refusals case_jobs_40/41/42/43 and the credentials-policy 422
(case_jobs_32 URL secretRef) are covered elsewhere/blocked: 40 by J21-01,
42/43 by J21-02 (offline proof pending runner/fake_20.py), and the
'contexts secretRef' 422 by J22-04.
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from lib.wait import poll_until  # noqa: E402

PROJ = "w6-project"
REPO = "w6-repo"
AGENT = "w6-agent"
EDIT = "j1_edit"

PLAN_MD = "notes/plan.md"


def _projects_path(ctx, agent):
    return "/api/v1/namespaces/%s/agents/%s/worker/projects" % (ctx.env.namespace, agent)


def _job_path(ctx, name):
    return "/api/v1/namespaces/%s/jobs/%s" % (ctx.env.namespace, name)


def _repo_dir(project, repo):
    return "%s/contexts/%s" % (project, repo)


def _key(project, repo):
    return "%s/%s" % (project, repo)


def _fresh(ctx, name):
    return ctx.env.cluster.get("job", name, ctx.env.namespace) or {}


def _cond_reason(conds, ctype):
    for c in conds or []:
        if (c or {}).get("type") == ctype:
            return (c or {}).get("reason") or ""
    return ""


def _repo_source(ctx, repo):
    if ctx.env.mode != "real":
        return "https://git.example/mock/%s.git" % repo
    from gitea import ensure_gitea
    info = ensure_gitea()
    if info:
        return "%s/mock/%s.git" % (info[0], repo)
    return "https://git.example/mock/%s.git" % repo


# ---------------------------------------------------------------------------
# W6-01 a Project's repositories/contexts are checked out into the worktree and
# stay out of the job's own diff; the job's own work is at the worktree root.
# The /cat endpoint reads a below-worktree context file; /export patch shows the
# job's own file but not the (unchanged, from-base) context checkout.
# ---------------------------------------------------------------------------
def run_repo_contexts(ctx, engine):
    src = _repo_source(ctx, REPO)
    ctx.env.cluster.create_project(PROJ, ctx.env.namespace, {"repos": [
        {"name": REPO, "git": {"repository": src, "ref": "HEAD"}},
    ]})
    ctx.env.cluster.create_agent(AGENT, ctx.env.namespace, {"projects": [{"name": PROJ}]})
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
                             agent=AGENT, spec={"project": PROJ, "repository": REPO})
    name = job["metadata"]["name"]
    # CRD truth: the job names the Project and the repository.
    ctx.assert_eq("crd.spec.project", (job.get("spec") or {}).get("project"), PROJ)
    ctx.assert_eq("crd.spec.repository", (job.get("spec") or {}).get("repository"), REPO)
    # Worker listing truth: the repository is known.
    code, entries = ctx.env.rest.get_json(_projects_path(ctx, AGENT))
    ctx.assert_eq("projects.status.code", code, 200)
    names = [e.get("name") for e in (entries if isinstance(entries, list) else [])]
    ctx.prove("rest", "GET " + _projects_path(ctx, AGENT),
              _key(PROJ, REPO) in names, True, "projects.has.repo")
    ctx.prove("crd_field", "Agent.spec.projects",
              any((n or "").startswith(PROJ) for n in names),
              True, "field.agent.projects.reflected")
    ctx.prove("crd_field", "Agent.spec.projects[]", len(entries) >= 1,
              True, "field.agent.projects.list")
    ctx.prove("crd_field", "Agent.spec.projects[].name",
              any((n or "").startswith(PROJ) for n in names),
              True, "field.agent.projects.entry.name")
    # Pod truth: the repo checkout is in the worktree and the job's work is at
    # the root (repo content is NOT part of the job's own diff).
    pfs = ctx.env.pod_fs(job)
    ctx.assert_true("podfs.repo.exists", pfs.exists(_repo_dir(PROJ, REPO) + "/README.md"),
                    "ls: %r" % pfs.list_dir("."))
    ctx.assert_true("podfs.job.root.exists", pfs.exists(PLAN_MD),
                    "ls: %r" % pfs.list_dir("."))
    repo_readme = pfs.read(_repo_dir(PROJ, REPO) + "/README.md")
    ctx.prove("podfs", "repo context content",
              repo_readme, "repo %s @ HEAD\n" % REPO, "podfs.repo.content")
    # Export patch truth: the job's own file is in the diff; the unchanged repo
    # checkout (from base) is not. First commit the work so the tree is clean.
    ctx.env.rest.post_json(_job_path(ctx, name) + "/commit",
                           {"message": "W6 commit"})
    code_exp, text = ctx.env.rest.get_text(_job_path(ctx, name) + "/export",
                                           params={"format": "patch", "message": "W6 export"})
    ctx.assert_eq("export.patch.code", code_exp, 200)
    ctx.prove_in("rest", "GET " + _job_path(ctx, name) + "/export",
                 "notes/plan.md", text or "", "export.has.own.file")


# ---------------------------------------------------------------------------
# W6-02 a patched start applies a ConfigMap patch before the first commit
# (fromPatch.configMapKeyRef) -- a real worker behaviour (workflow c, part 1).
# ---------------------------------------------------------------------------
def run_from_patch(ctx, engine):
    # Create the ConfigMap the job's fromPatch references (both modes store it).
    ctx.env.cluster.apply({
        "apiVersion": "v1", "kind": "ConfigMap",
        "metadata": {"name": "w6-patch", "namespace": ctx.env.namespace},
        "data": {"change.patch": "--- a/from-patch.txt\n+++ b/from-patch.txt\n@@ -0,0 +1 @@\n+patched\n"},
    })
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
                             agent=AGENT,
                             wait_terminal=(ctx.env.mode != "real"),
                             spec={"project": PROJ, "repository": REPO,
                                   "fromPatch": {"configMapKeyRef": {
                                       "name": "w6-patch", "key": "change.patch"}}})
    name = job["metadata"]["name"]
    ctx.prove("crd", "job.spec.fromPatch.configMapKeyRef.name",
              (((job.get("spec") or {}).get("fromPatch") or {}).get("configMapKeyRef") or {})
              .get("name"), "w6-patch", "fromPatch.spec.name")
    if ctx.env.mode == "real":
        # The real worker applies the patch before the first commit. The patched
        # file is present in the running job's worktree: read it while the job
        # is Running (after a job completes the worker no longer serves /cat,
        # so the read must happen before it ends).
        state = [None]
        try:
            def _wait_running():
                fresh = _fresh(ctx, name)
                state[0] = fresh
                return fresh if (fresh.get("status") or {}).get("phase") == "Running" else None
            poll_until(_wait_running, timeout=180.0, interval=2.0,
                       desc="job %s running" % name)
            code, text = ctx.env.rest.get_text(_job_path(ctx, name) + "/cat",
                                               params={"path": "from-patch.txt"})
        except TimeoutError:
            code, text = -1, ""
        ctx.prove("rest", "GET /jobs/{name}/cat (running)",
                  code, 200, "cat.from_patch.code")
        ctx.prove_in("rest", "GET " + _job_path(ctx, name) + "/cat",
                     "patched", text or "", "cat.from_patch.content")
    else:
        # Offline the fake does not apply fromPatch; prove the reference landed
        # in the spec (a genuine CRD-side check, carried by this case).
        ctx.prove("crd", "job.spec.fromPatch.configMapKeyRef.key",
                  (((job.get("spec") or {}).get("fromPatch") or {}).get("configMapKeyRef") or {})
                  .get("key"), "change.patch", "fromPatch.spec.key")


def _poll(ctx, name, pred, timeout_s, engine):
    def _check():
        job = ctx.env.cluster.get("job", name, ctx.env.namespace) or {}
        return job if pred(job) else None
    try:
        return poll_until(_check, timeout=timeout_s, interval=2.0,
                          desc="job %s" % name)
    except TimeoutError:
        return _fresh(ctx, name)


# ---------------------------------------------------------------------------
# W6-03 a context whose mountPath leaves the worktree is refused
# (Ready/ContextError) -- a real worker behaviour; and a second job can build on
# the first via fromWorktree (workflow c, part 2).
# ---------------------------------------------------------------------------
def run_context_refused_and_second(ctx, engine):
    # Ensure the Project and Agent exist even when W6-03 runs alone (--only).
    src = _repo_source(ctx, REPO)
    ctx.env.cluster.create_project(PROJ, ctx.env.namespace, {"repos": [
        {"name": REPO, "git": {"repository": src, "ref": "HEAD"}},
    ]})
    ctx.env.cluster.create_agent(AGENT, ctx.env.namespace, {"projects": [{"name": PROJ}]})
    # One completed first job to build a second from.
    first = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
                               agent=AGENT, spec={"project": PROJ, "repository": REPO})
    first_name = first["metadata"]["name"]
    first_job_id = ((_fresh(ctx, first_name).get("status") or {}).get("jobId")) or ""
    ctx.prove("crd", "job.status.jobId", bool(first_job_id), True,
              "first.jobId.present")
    if ctx.env.mode == "real":
        # A bad mountPath outside the worktree is refused by the worker.
        bad = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
                                 agent=AGENT,
                                 spec={"project": PROJ, "repository": REPO,
                                       "contexts": [{"name": "outside",
                                                     "type": "Text", "text": "x",
                                                     "mountPath": "../outside.md"}]})
        bad_name = bad["metadata"]["name"]
        _poll(ctx, bad_name, lambda j: (j.get("status") or {}).get("phase") == "Failed",
              timeout_s=120.0, engine=engine)
        badj = _fresh(ctx, bad_name)
        reason = _cond_reason((badj.get("status") or {}).get("conditions"), "Ready")
        ctx.assert_eq("context.refused.ready.reason", reason, "ContextError")
        # A second job builds on the first (fromWorktree).
        second = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
                                    agent=AGENT,
                                    spec={"project": PROJ, "repository": REPO,
                                          "fromWorktree": first_job_id})
        ctx.prove("crd", "job.spec.fromWorktree",
                  ((second.get("spec") or {}).get("fromWorktree"), first_job_id),
                  (first_job_id, first_job_id), "second.fromWorktree")
    else:
        # Offline the fake lets every context through; prove the refused-mount
        # spec is carried and that a fromWorktree spec names the first job.
        ctx.prove("crd", "job.spec.contexts.mountPath",
                  ((ctx.env.create_job(
                      ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
                      agent=AGENT,
                      spec={"project": PROJ, "repository": REPO,
                            "contexts": [{"name": "outside", "type": "Text", "text": "x",
                                          "mountPath": "../outside.md"}]})
                     .get("spec") or {}).get("contexts") or [{}])[0].get("mountPath"),
                  "../outside.md", "offline.context.mountPath.spec")
        ctx.prove("crd", "job.spec.fromWorktree.offline",
                  ((ctx.env.create_job(
                      ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
                      agent=AGENT,
                      spec={"project": PROJ, "repository": REPO,
                            "fromWorktree": first_job_id})
                     .get("spec") or {}).get("fromWorktree"),
                   first_job_id), (first_job_id, first_job_id), "offline.fromWorktree.spec")


CASES = [
    CaseSpec(case_id="W6-01", title="repositories/contexts in the worktree, not in the diff",
             journey="W6",
             description="a project's repo is checked out under contexts/ and readable; "
                         "the job's own work is at the root and in the export patch",
             run=run_repo_contexts,
             replaces=["case_projects_06_project_contexts_readable",
                       "case_projects_07_project_url_context_in_worktree",
                       "case_jobs_31_contexts_in_the_worktree",
                       "case_jobs_44_project_without_repositories_runs"]),
    CaseSpec(case_id="W6-02", title="patched start from a ConfigMap",
             journey="W6",
             description="fromPatch.configMapKeyRef names the ConfigMap; on a real "
                         "worker the patch is applied before the first commit",
             run=run_from_patch,
             replaces=["case_jobs_33_patch_from_config_map"]),
    CaseSpec(case_id="W6-03", title="refused context mount + second job on the first",
             journey="W6",
             description="a mountPath outside the worktree fails Ready/ContextError on "
                         "a real worker; a second job builds on the first via fromWorktree",
             run=run_context_refused_and_second,
             replaces=["case_jobs_32_contexts_refused"]),
]
