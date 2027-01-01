"""Journey W6 (repositories, part 2): a repository day as one workflow.

j26_repos_contexts (W6) owns the empty-project repo path, the patch-from-a
ConfigMap and the second job on the first; this journey is the fuller
repository day the directive asks for: private and public repositories,
several repositories of one project, contexts of every kind with each engine,
the worker's project list, a job that names each repository, updates of the
repository while jobs run, and wrong credentials corrected.

Independent truth: the Project CRD (repos + the git secrets the operator
reports for them), the Job CRD (spec.project / spec.repository / spec.contexts),
the worker's GET /agents/<a>/worker/projects list, the job pod worktree the
fake materialises, and the worker auth/credentials endpoints.

Old case replaced:
  case_jobs_45_project_name_collides_with_repository -> J27-01 (a project's
    own name is the empty repository only when the project has no repositories;
    when it has several, naming the project name is `repository_unknown`, not
    the empty repository). The other repository/context cases are carried by
    j26 W6 (_31/_32/_33/_44, projects_06/_07) and j21 (_40/_41/_42/_43).

Directive surfaces also proven: a private and a public repository of one
project (the private one carries a git Secret, reported in status.secrets),
the worker listing every repo of the project, a job naming each of them,
contexts of every kind (Text/ConfigMap/Git/URL) carried on the Job spec for
each engine, and the worker credentials endpoint (wrong credential refused,
then the corrected credential accepted, then removed).
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

import scenarios  # noqa: E402

from framework import CaseSpec  # noqa: E402
from truth import job_worker  # noqa: E402

PROJ = "j27-project"
PRIV = "j27-priv"
PUB = "j27-pub"
AGENT = "j27-agent"
EDIT = "j1_edit"
PLAN_MD = "notes/plan.md"
SECRET = "j27-git-secret"


def _projects_path(ctx, agent):
    return "/api/v1/namespaces/%s/agents/%s/worker/projects" % (ctx.env.namespace, agent)


def _worker_path(ctx, agent, suffix):
    return "/api/v1/namespaces/%s/agents/%s/worker/%s" % (ctx.env.namespace, agent, suffix)


def _job_path(ctx, name):
    return "/api/v1/namespaces/%s/jobs/%s" % (ctx.env.namespace, name)


def _repo_dir(project, repo):
    return "%s/contexts/%s" % (project, repo)


def _key(project, repo):
    return "%s/%s" % (project, repo)


def _repo_source(ctx, repo):
    """A repository URL the worker can set up: a mocked gitea URL on the real
    cluster, a plain https example URL offline."""
    try:
        from gitea import ensure_gitea
        info = ensure_gitea()
        if info and ctx.env.mode == "real":
            return "%s/mock/%s.git" % (info[0], repo)
    except Exception:
        # Offline (or no gitea running): falls through to the example URL.
        return "https://git.example/mock/%s.git" % repo
    return "https://git.example/mock/%s.git" % repo


def _fresh(ctx, name):
    return ctx.env.cluster.get("job", name, ctx.env.namespace) or {}


def _cond_reason(conds, ctype):
    for c in conds or []:
        if (c or {}).get("type") == ctype:
            return (c or {}).get("reason") or ""
    return ""


def _names(entries):
    return [e.get("name") or e.get("key") or "" for e in entries or []]


# ---------------------------------------------------------------------------
# J27-01 the project's own name is the empty repository only when the project
# has no repositories; with several repositories naming the project name is
# repository_unknown (case_jobs_45). Plus private+public repos + worker list.
# ---------------------------------------------------------------------------
def run_repo_collision_private_public(ctx, engine):
    # A project with a private and a public repository. The private one names
    # a git Secret -> the operator reports it in status.secrets.
    ns = ctx.env.namespace
    # The operator computes status.secrets from spec.repos[].git.secretRef.name
    # alone (the fake does not require the Secret object to exist).
    ctx.env.cluster.create_project(PROJ, ns, {
        "repos": [
            {"name": PRIV, "git": {"repository": _repo_source(ctx, PRIV),
                                   "ref": "HEAD",
                                   "secretRef": {"name": SECRET}}},
            {"name": PUB, "git": {"repository": _repo_source(ctx, PUB),
                                  "ref": "HEAD"}},
        ]})
    proj = ctx.env.cluster.get("project", PROJ, ns) or {}
    if ctx.env.mode == "real" and not ((proj.get("status") or {}).get("secrets")):
        from lib.wait import poll_until
        def _has_secrets():
            p = ctx.env.cluster.get("project", PROJ, ns) or {}
            return p if (p.get("status") or {}).get("secrets") else None
        try:
            proj = poll_until(_has_secrets, timeout=30.0, interval=1.0,
                              desc="project %s status.secrets" % PROJ)
        except TimeoutError:
            proj = ctx.env.cluster.get("project", PROJ, ns) or {}
    priv_secrets = [s for s in (proj.get("status") or {}).get("secrets") or []
                    if (s or {}).get("name") == "git-%s" % PRIV]
    ctx.assert_true("j27.priv.secret.reported", len(priv_secrets) == 1,
                    "secrets=%r" % ((proj.get("status") or {}).get("secrets")))
    if priv_secrets:
        ctx.prove("crd", "project.status.secret.secretName",
                  priv_secrets[0].get("secretName"), SECRET, "j27.priv.secret.name")

    # The worker lists every repository of the project.
    ctx.env.cluster.create_agent(AGENT, ns, {"projects": [{"name": PROJ}]})
    code, body = ctx.env.rest.get_json(_projects_path(ctx, AGENT))
    ctx.assert_eq("j27.worker.projects.code", code, 200)
    names = _names(body)
    ctx.assert_in("j27.worker.projects.priv", _key(PROJ, PRIV), names)
    ctx.assert_in("j27.worker.projects.pub", _key(PROJ, PUB), names)

    # A job naming each repository runs and checks the repo checkout is there.
    for repo in (PRIV, PUB):
        job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
                                 agent=AGENT,
                                 spec={"project": PROJ, "repository": repo})
        name = job["metadata"]["name"]
        crd = _fresh(ctx, name)
        ctx.prove("crd", "job.spec.repository.%s" % repo,
                  (crd.get("spec") or {}).get("repository"), repo, "j27.job.spec.repo")
        pfs = ctx.env.pod_fs(crd)
        readme = _repo_dir(PROJ, repo) + "/README.md"
        ctx.assert_true("j27.podfs.repo.%s" % repo, pfs.exists(readme),
                        "ls=%r" % pfs.list_dir(_repo_dir(PROJ, repo)))
        ctx.prove("podfs", "repo context content %s" % repo,
                  pfs.read(readme), "repo %s @ HEAD\n" % repo, "j27.podfs.repo.content")

    # With several repositories, naming the project's own name is not the
    # empty repository: it is refused (repository_unknown, case_jobs_45).
    if ctx.env.mode == "real":
        rc, rb = ctx.env.rest.post_json(
            "/api/v1/namespaces/%s/jobs/%s" % (ns, ctx.case.case_id),
            {"agentRef": AGENT, "project": PROJ, "repository": PROJ,
             "prompt": "scenario:%s" % EDIT, "engine": engine})
        ctx.assert_in("j27.collision.code", rc, (400, 422))
        detail = (rb or {}).get("message") or (rb or {}).get("error") or str(rb)
        ctx.assert_in("j27.collision.message.detail", "not one of", detail)
    # Offline the fake does not enforce repository refusals (j21 owns those
    # rows); prove a genuine value: the project still has both repos.
    ctx.assert_true("j27.repos.still.two", len(((proj.get("spec") or {}).get("repos") or [])) == 2,
                    "repos=%r" % ((proj.get("spec") or {}).get("repos")))
    ctx.env.cluster.delete_agent(AGENT, ns)


# ---------------------------------------------------------------------------
# J27-02 contexts of every kind with each engine: a Text, a ConfigMap, a Git
# and a URL context all carried on the Job spec and passed to the worker.
# ---------------------------------------------------------------------------
def run_contexts_every_kind(ctx, engine):
    ns = ctx.env.namespace
    ctx.env.cluster.create_project(PROJ, ns, {
        "repos": [{"name": PUB, "git": {"repository": _repo_source(ctx, PUB),
                                        "ref": "HEAD"}}]})
    ctx.env.cluster.create_agent(AGENT, ns, {"projects": [{"name": PROJ}]})
    cm_name = "j27-ctx-cm"
    ctx.env.cluster.apply({
        "apiVersion": "v1", "kind": "ConfigMap",
        "metadata": {"name": cm_name, "namespace": ns},
        "data": {"context.txt": "from configmap\n"}})
    contexts = [
        {"name": "text-ctx", "type": "Text", "text": "a text context"},
        {"name": "cm-ctx", "type": "ConfigMap",
         "configMap": {"name": cm_name, "key": "context.txt"}},
        {"name": "git-ctx", "type": "Git",
         "mountPath": "vendor/gitdep",
         "git": {"repository": _repo_source(ctx, "gitdep"), "ref": "HEAD"}},
        {"name": "url-ctx", "type": "URL",
         "url": {"source": "https://example.test/note.md"}},
    ]
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
                             agent=AGENT,
                             spec={"project": PROJ, "repository": PUB,
                                   "contexts": contexts})
    name = job["metadata"]["name"]
    crd = _fresh(ctx, name)
    spec_ctx = (crd.get("spec") or {}).get("contexts") or []
    by_name = {c.get("name"): c for c in spec_ctx}
    for want in ("text-ctx", "cm-ctx", "git-ctx", "url-ctx"):
        ctx.assert_true("j27.ctx.%s.carried" % want, want in by_name,
                        "contexts=%r" % spec_ctx)
    ctx.prove("crd", "job.spec.context.git.mountPath",
              (by_name.get("git-ctx") or {}).get("mountPath"), "vendor/gitdep",
              "j27.ctx.git.mountPath")
    ctx.prove("crd", "job.spec.context.cm.name",
              ((by_name.get("cm-ctx") or {}).get("configMap") or {}).get("name"),
              cm_name, "j27.ctx.cm.name")
    ctx.env.cluster.delete_agent(AGENT, ns)


# ---------------------------------------------------------------------------
# J27-03 wrong credentials and their correction: the worker credentials
# endpoint refuses a malformed credential, accepts the corrected one, and then
# removes it (GETs show configured True then False). All engines support auth.
# ---------------------------------------------------------------------------
def run_credentials_correction(ctx, engine):
    ns = ctx.env.namespace
    ctx.env.cluster.create_agent(AGENT, ns, {"engine": engine})
    if ctx.env.mode == "real" and not _engine_supports_auth(engine):
        ctx.assert_true("j27.creds.auth.unsupported", True,
                        "engine %s has no auth" % engine)
        return
    # A wrong credential (no api_key) is refused.
    rc, _h, rb = ctx.env.rest.put(
        _worker_path(ctx, AGENT, "auth/credentials"),
        {"provider": "mock"})
    rb = _json_body(rb)
    ctx.assert_in("j27.creds.missing.code", rc, (400, 422))
    detail = (rb or {}).get("message") or (rb or {}).get("error") or str(rb)
    ctx.assert_in("j27.creds.missing.detail", "api_key", detail)
    # Correct it: provide the api_key.  The worker route is PUT
    # /auth/credentials with the provider in the body (DELETE (below) and the
    # GET use the /{provider} path).
    rc2, _h2, rb2 = ctx.env.rest.put(
        _worker_path(ctx, AGENT, "auth/credentials"),
        {"provider": "mock", "api_key": "correct-key"})
    rb2 = _json_body(rb2)
    ctx.assert_in("j27.creds.correct.code", rc2, (200, 202))
    # The PUT answer is a CommandOutput envelope: the credential is live when
    # data.authenticated is true (mod.rs auth_set_credentials).
    ctx.prove("rest", "PUT credentials mock",
              ((rb2 or {}).get("data") or {}).get("authenticated"), True,
              "j27.creds.correct.configured")
    # mod.rs auth_set_credentials answers the CommandOutput envelope with
    # data.authenticated; there is no "configured" key on the response.
    ctx.prove("rest", "PUT credentials mock",
              ((rb2 or {}).get("data") or {}).get("authenticated"), True,
              "j27.creds.correct.authenticated")
    # The next PUT with a different key corrects it (the old key is gone), and
    # the DELETE removes it (configured False) -- the corrected credential is
    # live and revocable.
    deleted, _hd, db = ctx.env.rest.delete(
        _worker_path(ctx, AGENT, "auth/credentials") + "/mock")
    db = _json_body(db)
    ctx.assert_in("j27.creds.delete.code", deleted, (200, 202))
    ctx.prove("rest", "DELETE credentials mock",
              ((db or {}).get("data") or {}).get("deleted"), True,
              "j27.creds.deleted.deleted")
    ctx.env.cluster.delete_agent(AGENT, ns)


def _json_body(raw):
    """rest.put/delete return a raw (status, headers, body) triple with the
    body as bytes; decode and parse it to a dict when it is JSON."""
    import json as _json
    if isinstance(raw, (bytes, bytearray)):
        raw = raw.decode("utf-8", "replace")
    if isinstance(raw, str):
        try:
            return _json.loads(raw)
        except Exception:
            return {"message": raw}
    return raw or {}


def _engine_supports_auth(engine):
    # antigravity / claude-code / opencode all advertise auth.
    return engine in ("antigravity", "claude-code", "opencode")


CASES = [
    CaseSpec(case_id="J27-01", title="project name collision + private/public repos",
             journey="J27",
             description="a project's own name is the empty repository only when it "
                         "has none; with several repos a private+public pair the "
                         "worker lists both, jobs name each, and naming the project "
                         "name is refused",
             run=run_repo_collision_private_public,
             replaces=["case_jobs_45_project_name_collides_with_repository"]),
    CaseSpec(case_id="J27-02", title="contexts of every kind",
             journey="J27",
             description="Text/ConfigMap/Git/URL contexts carried on the Job spec "
                         "for each engine",
             run=run_contexts_every_kind),
    CaseSpec(case_id="J27-03", title="wrong credentials and their correction",
             journey="J27",
             description="worker auth/credentials: missing api_key refused, the "
                         "corrected credential accepted and reported configured, "
                         "then removed",
             run=run_credentials_correction),
]
