"""Journey J16: an un-cloneable repository does not block the Agent.

A Project whose repository cannot be cloned yet (for example a wrong
credential) must not stop the Agent. Instead:

  * the Agent becomes Ready (``status.ready == true``) with the repositories
    it has;
  * the Agent carries a ``RepositoriesReady`` condition, ``False`` with reason
    ``RepositoryUnavailable`` and a ``<project>/<repository>: <reason>``
    message that names the bad repository (mirrored from the worker's project
    ``note``, see internal/controller/worker_sync.go syncRepositoriesCondition);
  * a Job on that Project is refused (the worker fails the start:
    ``the repository '<project>/<repo>' has no checkout: <reason>``), and the
    Job CR reports it as ``phase: Failed`` with a ``Ready``/``SubmitRefused``
    condition (internal/controller/job_direct_submit.go);
  * once the Secret is corrected the repo-sync sidecar clones the repository
    and the Project becomes usable WITHOUT restarting the Agent (the Agent's
    server pod name stays the same).
"""

from __future__ import annotations

from framework import CaseSpec
from lib.wait import poll_until

AGENT = "j16-repo-agent"
PROJ_GOOD = "j16-good"
PROJ_BAD = "j16-bad"

# The good project's repo is a public gitea repo (clonable without a secret);
# the bad project's repo is the private gitea repo, whose clone needs the
# right credential. j3 seeds repo-b (public) and repo-d (private) in gitea.
REPO_GOOD = "repo-b"
REPO_BAD = "repo-d"
BAD_SECRET = "j16-bad-secret"

EDIT = "j1_edit"

# A short repo-sync interval so the recovery converges quickly after the
# Secret is corrected (the sidecar keeps retrying with its backoff).
SYNC_INTERVAL = "30s"


def _key(project, repo):
    """The worker's repository (project listing) key: <project>/<repo>."""
    return "%s/%s" % (project, repo)


def _repo_dir(project, repo):
    return "%s/contexts/%s" % (project, repo)


def _repo_readme(repo, ref):
    return "repo %s @ %s\n" % (repo, ref)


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


def _condition(agent, ctype):
    for c in ((agent.get("status") or {}).get("conditions") or []):
        if (c or {}).get("type") == ctype:
            return c
    return {}


def _gitea_info(ctx):
    """(base_url, (username, password)) in real mode, None in mock/stub."""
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


def _git_creds(ctx):
    """(username, password) for the gitea mock, or a dummy pair in mock mode.
    The dummy pair is only used to populate the Secret object; mock mode
    cannot model the auth failure (see the module note)."""
    info = _gitea_info(ctx)
    if info is not None:
        _, creds = info
        if creds:
            return creds
    return "mock-user", "mock-password"


def _put_secret(ctx, name, username, password):
    """Create (or update) an Opaque Secret with stringData username/password,
    the same shape the gitea helper (gitea.ensure_git_secret) writes and the
    operator mounts for private repo-sync access."""
    secret = {
        "apiVersion": "v1",
        "kind": "Secret",
        "metadata": {"name": name, "namespace": ctx.env.namespace},
        "type": "Opaque",
        "stringData": {"username": username, "password": password},
    }
    ctx.env.cluster.apply(secret)


def _agent(ctx):
    return ctx.env.cluster.get("agent", AGENT, ctx.env.namespace) or {}


def _job(ctx, name):
    return ctx.env.cluster.get("job", name, ctx.env.namespace) or {}


def _wait_ready_with_condition(ctx, timeout=180.0):
    """Wait until the Agent is Ready AND the RepositoriesReady condition is
    present (the controller mirrors the worker's project notes asynchronously
    after the Agent rises)."""
    last = [_agent(ctx)]

    def _check():
        ag = _agent(ctx)
        last[0] = ag
        if ag.get("metadata", {}).get("name") and (ag.get("status") or {}).get("ready") \
                and _condition(ag, "RepositoriesReady"):
            return ag
        return None

    try:
        return poll_until(_check, timeout=timeout, interval=2.0,
                          desc="Agent %s Ready + RepositoriesReady" % AGENT)
    except TimeoutError:
        return last[0]


def _wait_condition_cleared(ctx, timeout=360.0):
    """Wait until the RepositoriesReady condition is removed (every repository
    is checked out after the Secret fix); returns the Agent CR."""
    last = [_agent(ctx)]

    def _check():
        ag = _agent(ctx)
        last[0] = ag
        if not _condition(ag, "RepositoriesReady"):
            return ag
        return None

    try:
        return poll_until(_check, timeout=timeout, interval=3.0,
                          desc="Agent %s RepositoriesReady cleared" % AGENT)
    except TimeoutError:
        return last[0]


def _agent_server_pod(ctx):
    """The Agent's server pod name, or None when the env cannot expose it."""
    if getattr(ctx.env, "mode", "") != "real":
        return None
    try:
        pod, _container = ctx.env.cluster.agent_server_pod(AGENT, ctx.env.namespace)
        return pod
    except Exception:  # noqa: BLE001 - pod identity is a best-effort check
        return None


# ---------------------------------------------------------------------------
# J16-01 an un-cloneable repository does not block the Agent: Ready stays
# True, RepositoriesReady is False/RepositoryUnavailable naming the bad repo,
# the good Project still runs, the bad Project is refused until the Secret is
# corrected, and the Project becomes usable WITHOUT a pod restart.
# ---------------------------------------------------------------------------
def run_repository_unavailable(ctx, engine):
    ns = ctx.env.namespace
    good_key = _key(PROJ_GOOD, REPO_GOOD)
    bad_key = _key(PROJ_BAD, REPO_BAD)

    user, pw = _git_creds(ctx)

    # Good project: a public, clonable repository.
    ctx.env.cluster.create_project(PROJ_GOOD, ns, {"repos": [
        {"name": REPO_GOOD,
         "git": {"repository": _repo_source(ctx, REPO_GOOD), "ref": "HEAD"}},
    ]})
    # Bad project: a private repository that cannot be cloned with the
    # (wrong) credential; a short sync interval lets the recovery converge.
    ctx.env.cluster.create_project(PROJ_BAD, ns, {"repos": [
        {"name": REPO_BAD,
         "git": {"repository": _repo_source(ctx, REPO_BAD), "ref": "HEAD",
                 "sync": {"interval": SYNC_INTERVAL},
                 "secretRef": {"name": BAD_SECRET}}},
    ]})

    # A wrong credential first: repo-sync cannot clone the bad repo.
    _put_secret(ctx, BAD_SECRET, user, "wrong-password")
    ctx.env.cluster.create_agent(AGENT, ns, {"projects": [
        {"name": PROJ_GOOD}, {"name": PROJ_BAD},
    ]})

    # 1 + 2. The Agent becomes Ready even though the bad repo cannot be
    # cloned, and reports RepositoriesReady = False / RepositoryUnavailable.
    agent = _wait_ready_with_condition(ctx)
    ctx.assert_true("agent.ready", bool((agent.get("status") or {}).get("ready")),
                    "agent status=%r" % (agent.get("status") or {}))
    repo_cond = _condition(agent, "RepositoriesReady")
    ctx.assert_true("agent.repositories_ready.cond", bool(repo_cond),
                    "conds=%r" % ((agent.get("status") or {}).get("conditions") or []))
    ctx.assert_eq("agent.repositories_ready.status", (repo_cond or {}).get("status"), "False")
    ctx.assert_eq("agent.repositories_ready.reason", (repo_cond or {}).get("reason"), "RepositoryUnavailable")
    ctx.assert_in("agent.repositories_ready.message", bad_key, (repo_cond or {}).get("message", ""))
    # The good repository is listed by the worker; the bad one carries the note.
    code, entries = _project_entries(ctx, AGENT)
    ctx.assert_eq("projects.status.code", code, 200)
    ctx.assert_eq("projects.has.good", _entry_by_name(entries, good_key).get("name"), good_key)
    ctx.assert_eq("projects.has.bad", _entry_by_name(entries, bad_key).get("name"), bad_key)

    # 3. A job on the GOOD project runs and completes.
    job_good = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
                                  agent=AGENT, spec={"project": PROJ_GOOD})
    name_good = job_good["metadata"]["name"]
    ctx.assert_eq("good.phase", (_job(ctx, name_good).get("status") or {}).get("phase"),
                  "Completed")
    pfs = ctx.env.pod_fs(job_good)
    ctx.assert_true("good.checkout.exists",
                    pfs.exists(_repo_dir(PROJ_GOOD, REPO_GOOD) + "/README.md"),
                    "ls: %r" % pfs.list_dir("."))
    ctx.assert_eq("good.checkout.content",
                  pfs.read(_repo_dir(PROJ_GOOD, REPO_GOOD) + "/README.md"),
                  _repo_readme(REPO_GOOD, "HEAD"))

    # 4. A job on the BAD project is refused: it never runs, the Job CR goes
    # Failed with a Ready/SubmitRefused condition whose message names the repo.
    job_bad = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
                                 agent=AGENT, spec={"project": PROJ_BAD})
    name_bad = job_bad["metadata"]["name"]
    bad_fresh = _job(ctx, name_bad)
    ctx.assert_eq("bad.refused.phase", (bad_fresh.get("status") or {}).get("phase"), "Failed")
    refused = [c for c in ((bad_fresh.get("status") or {}).get("conditions") or [])
               if (c or {}).get("type") == "Ready"]
    ctx.assert_true("bad.refused.cond", len(refused) >= 1,
                    "conds=%r" % ((bad_fresh.get("status") or {}).get("conditions") or []))
    if refused:
        ctx.assert_eq("bad.refused.reason", refused[0].get("reason"), "SubmitRefused")
        ctx.assert_in("bad.refused.message", bad_key, refused[0].get("message", ""))

    # The marker in the workspace .roots dir names the bad repository (real
    # mode only; the fake does not materialise the marker yet).
    if getattr(ctx.env, "mode", "") == "real":
        pod, container = ctx.env.cluster.agent_server_pod(AGENT, ns)
        marker = "/workspace/.roots/.place-taken-%s.%s" % (PROJ_BAD, REPO_BAD)
        out = ctx.env.cluster.exec_in_pod(
            pod, ns, ["sh", "-c", "if test -f '%s'; then echo present; else echo absent; fi" % marker],
            container=container).strip()
        ctx.assert_eq("bad.marker", out, "present")

    pod_before = _agent_server_pod(ctx)

    # 5. Correct the credential, then the bad Project becomes usable again.
    _put_secret(ctx, BAD_SECRET, user, pw)
    recovered = _wait_condition_cleared(ctx)
    ctx.assert_true("recovered.repositories_ready.cleared",
                    not _condition(recovered, "RepositoriesReady"),
                    "conds=%r" % ((recovered.get("status") or {}).get("conditions") or []))

    job_bad2 = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
                                  agent=AGENT, spec={"project": PROJ_BAD})
    name_bad2 = job_bad2["metadata"]["name"]
    ctx.assert_eq("bad.recovered.phase", (_job(ctx, name_bad2).get("status") or {}).get("phase"),
                  "Completed")
    pfs2 = ctx.env.pod_fs(job_bad2)
    ctx.assert_true("bad.recovered.checkout.exists",
                    pfs2.exists(_repo_dir(PROJ_BAD, REPO_BAD) + "/README.md"),
                    "ls: %r" % pfs2.list_dir("."))

    # 6. The secret fix happened on the SAME Agent pod (no restart). Pod
    # identity is only exposed in real mode; otherwise this is best-effort.
    pod_after = _agent_server_pod(ctx)
    if pod_before and pod_after:
        ctx.assert_eq("recovered.same.pod", pod_after, pod_before)
    else:
        ctx.assert_true("recovered.same.pod.skipped", True,
                        "pod identity not exposed in this mode")


CASES = [
    CaseSpec(case_id="J16-01", title="un-cloneable repository does not block the Agent", journey="J16",
             description="an Agent whose Project repo cannot be cloned (wrong credential) still "
                         "becomes Ready with RepositoriesReady=False/RepositoryUnavailable naming "
                         "the bad repo; the good Project still runs, the bad Project is refused "
                         "(Failed/SubmitRefused) until the Secret is corrected, then it runs on the "
                         "SAME Agent pod (no restart)",
             run=run_repository_unavailable),
]
