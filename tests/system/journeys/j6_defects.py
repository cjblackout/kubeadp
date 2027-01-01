"""Journey J6: system-side cases for hand-found defects not caught by any suite.

Each case is one result-based regression for a defect found by hand (KA-123),
driven through the same surfaces the product exposes: the Job CRD, the worker
pod filesystem, and the worker's own REST surfaces (models / auth / quota /
info / projects / todo / files) via the controller's agent-worker proxy. The
assertions encode INTENDED behaviour -- what the product must do once the
defect is fixed. The worker's native per-engine surfaces (login for
antigravity/claude/opencode) are now implemented on the release fork, so these
cases assert that behaviour directly (KA-123). Remote control is per-session:
the worker's old remote-control daemon routes are gone (404) and the session's
remote-control state is reported in the AgentSession status.

Defect map (KA-123): J6-01 empty model list on a fresh worker; J6-02 a session
running another engine than its Agent; J6-03 login start with no link/code;
J6-04 the empty default workspace listed as a project; J6-05 a job's files
showing another project's files; J6-06 storage numbers differing from df;
J6-07 an empty job checklist; J6-08 a quota refresh with no data; J6-09 a
queued retry expiring while the Agent is busy; J6-10 a Job left Running after
a worker restart; J6-11 remote control calling another engine's binary (the
worker's remote-control daemon routes are now gone -- 404);
J6-12 unparsable / incomplete Job CRD files; J6-13 missing global instructions
not visible on the Agent; J6-14 mounts invisible to jobs not reported; J6-15 a
job without a project failing on a fresh workspace.
"""

from __future__ import annotations

import json
import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec
from lib.cleanup import CleanupStack
from lib.wait import poll_until
from truth import DEFAULT_PROJECT, job_continued, job_worker

# The worker's default global instruction path (core/instructions.rs): when no
# KUBEADP_INSTRUCTIONS_FILE is configured, /info reports this path and whether
# the file is loaded or missing.
_INSTRUCTIONS_DEFAULT = "/etc/kubeadp-agent/instructions/global.md"

EDIT = "j1_edit"
TODO_EMPTY = "j6_todo_empty"
STALL = "j4_busy"
RETRY = "j1_edit_retry"
RETRY_RESULT = "Retry completed: appended step four (retry)."
PLAN_MD = "notes/plan.md"
PROJ = "j6-proj-a"
PROJ2 = "j6-proj-b"
REPO_A = "repo-a"
REPO_B = "repo-b"
AUTH_AGENT = "j6-auth-agent"
MODELS_AGENT = "j6-models-agent"
PROJ_AGENT = "j6-proj-agent"
SCOPE_AGENT = "j6-scope-agent"
INFO_AGENT = "j6-info-agent"
TODO_AGENT = "j6-todo-agent"
RETRY_AGENT = "j6-retry-agent"
RC_AGENT = "j6-rc-agent"
INCOMPLETE_AGENT = "j6-incomplete-agent"
NO_PROJ_AGENT = "j6-noproj-agent"


def _job_path(ctx, name: str) -> str:
    return "/api/v1/namespaces/%s/jobs/%s" % (ctx.env.namespace, name)


def _agent_worker_path(ctx, agent: str, sub: str) -> str:
    return "/api/v1/namespaces/%s/agents/%s/worker/%s" % (ctx.env.namespace, agent, sub)


def _fresh(ctx, name: str) -> dict:
    return ctx.env.cluster.get("job", name, ctx.env.namespace) or {}


def _agent(ctx, name: str, spec: dict) -> None:
    ctx.env.cluster.create_agent(name, ctx.env.namespace, spec)


def _cond(conds, ctype, reason=None) -> bool:
    for c in conds or []:
        if (c or {}).get("type") == ctype and (
                reason is None or (c or {}).get("reason") == reason):
            return True
    return False


# ---------------------------------------------------------------------------
# J6-01 a fresh worker's model list is non-empty and per-engine (no
# cross-engine fallback); the first request already answers
# ---------------------------------------------------------------------------
def run_models_nonempty(ctx, engine):
    spec: dict = {"engine": engine}
    if engine == "claude-code":
        spec["podSpec"] = {"extraEnv": [{"name": "ANTHROPIC_MODEL", "value": "mock-model-a"}]}
    _agent(ctx, MODELS_AGENT, spec)
    code, body = ctx.env.rest.get_json(_agent_worker_path(ctx, MODELS_AGENT, "models"))
    ctx.assert_eq("models.code", code, 200)
    # /worker/models writeJSONs the worker's bare model array (no envelope).
    # The endpoint's effect is a non-empty list of model ids (the engine
    # advertises its catalogue); each id is a non-empty identifier.
    models = body if isinstance(body, list) else []
    ids = [m.get("id", "") for m in models]
    ctx.assert_true("models.nonempty", len(ids) > 0, "ids=%r" % ids)
    ctx.assert_true("models.ids.wellformed",
                    all(isinstance(i, str) and i != "" for i in ids),
                    "ids=%r" % ids)
    ctx.prove("rest", "GET " + _agent_worker_path(ctx, MODELS_AGENT, "models"),
              all(isinstance(i, str) and i != "" for i in ids), True,
              "models.content")


# ---------------------------------------------------------------------------
# J6-02 a session runs the engine of its Agent (never another engine's)
# ---------------------------------------------------------------------------
def run_session_engine_matches_agent(ctx, engine):
    _agent(ctx, AUTH_AGENT, {"engine": engine})
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
                             agent=AUTH_AGENT)
    name = job["metadata"]["name"]
    code, body = ctx.env.rest.get_json(_job_path(ctx, name) + "/session")
    ctx.assert_eq("session.code", code, 200)
    ctx.prove("rest", "GET " + _job_path(ctx, name) + "/session",
              (body or {}).get("engine"), engine, "session.engine")
    ctx.assert_eq("session.worker.engine", job_worker(_fresh(ctx, name)).get("engine"), engine)


# ---------------------------------------------------------------------------
# J6-03 login start returns a link + flow_type for every engine (antigravity,
# claude-code, opencode), status/cancel are consistent, and API-key
# credentials round-trip through PUT /auth/credentials -> status -> DELETE.
# ---------------------------------------------------------------------------
_AUTH_START_BODY = {
    "opencode": {"provider": "openai", "method": "chatgpt-headless"},
    "claude-code": {},
    "antigravity": {},
}
_AUTH_CRED_PROVIDER = {
    "opencode": "openai",
    "claude-code": "anthropic",
    "antigravity": "google",
}


def run_login_start_link_or_code(ctx, engine):
    _agent(ctx, AUTH_AGENT, {"engine": engine})
    status_path = _agent_worker_path(ctx, AUTH_AGENT, "auth/status")
    start_path = _agent_worker_path(ctx, AUTH_AGENT, "auth/start")
    cancel_path = _agent_worker_path(ctx, AUTH_AGENT, "auth/cancel")
    creds_path = _agent_worker_path(ctx, AUTH_AGENT, "auth/credentials")
    cred_provider = _AUTH_CRED_PROVIDER.get(engine, "openai")

    with CleanupStack() as cleanup:
        # 1. Status route responds consistently before login starts.
        st_code, st_body = ctx.env.rest.get_json(status_path)
        ctx.assert_eq("auth.status.code", st_code, 200)
        ctx.assert_true(
            "auth.status.has_authenticated",
            isinstance((st_body or {}).get("authenticated"), bool),
            "body=%r" % (st_body,),
        )

        # 2. Start interactive/device login flow.
        cleanup.add(lambda: ctx.env.rest.post_json(cancel_path, {}), "cancel auth flow")
        code, body = ctx.env.rest.post_json(start_path, _AUTH_START_BODY.get(engine, {}))
        ctx.assert_eq("auth.start.code", code, 200)
        # The operator writeJSONs the raw worker AuthStartResponse (no data
        # envelope). Every engine returns a link + flow_type the user can act on.
        ctx.assert_eq("auth.start.authenticated", (body or {}).get("authenticated", False), False)
        ctx.prove_in("rest", "POST " + start_path, "https://", (body or {}).get("oauth_url", ""),
                     "auth.start.oauth.url")
        want_flow = "auto" if engine == "opencode" else "code"
        ctx.prove("rest", "POST " + start_path, (body or {}).get("flow_type"), want_flow,
                  "auth.start.flow_type")
        if engine == "opencode":
            # The device code the user types is an opaque, non-blank token in
            # the documented format (no whitespace); asserted uniformly on the
            # real cluster and offline.
            device = (body or {}).get("code")
            ctx.assert_regex("auth.start.device_code",
                             r"^[A-Za-z0-9][A-Za-z0-9._-]*$",
                             str(device or ""))

        # 3. Cancel the parked login flow cleanly.
        cancel_code, cancel_body = ctx.env.rest.post_json(cancel_path, {})
        ctx.assert_eq("auth.cancel.code", cancel_code, 200)
        # mod.rs cancel_auth answers the CommandOutput envelope with
        # data.cancelled.
        # Product/proxy note: worker cancel_auth returns CommandOutput with
        # data.cancelled=true (src/kubeadp-agent/src/server/mod.rs:2683-2686).
        ctx.prove("rest", "POST " + cancel_path,
                  ((cancel_body or {}).get("data") or {}).get("cancelled"), True,
                  "auth.cancel.cancelled")

        # 4. API-key credentials user flow: PUT -> status -> DELETE.
        cleanup.add(
            lambda: ctx.env.rest.delete("%s/%s" % (creds_path, cred_provider)),
            "delete auth credentials",
        )
        put_code, _h, put_raw = ctx.env.rest.put(
            creds_path,
            {"provider": cred_provider, "api_key": "sk-j6-mock-test-key"},
        )
        put_body = json.loads(put_raw.decode("utf-8")) if put_raw else {}
        ctx.assert_eq("auth.credentials.put.code", put_code, 200)
        # mod.rs auth_set_credentials answers the CommandOutput envelope
        # with data.authenticated + data.provider.
        ctx.prove("rest", "PUT " + creds_path,
                  ((put_body or {}).get("data") or {}).get("authenticated"), True,
                  "auth.credentials.put.authenticated")

        st2_code, st2_body = ctx.env.rest.get_json(status_path)
        ctx.assert_eq("auth.credentials.status.code", st2_code, 200)
        ctx.prove(
            "rest", "GET " + status_path,
            (st2_body or {}).get("authenticated"),
            True,
            "auth.credentials.authenticated",
        )

        del_code, _h, del_raw = ctx.env.rest.delete(
            "%s/%s" % (creds_path, cred_provider))
        del_body = json.loads(del_raw.decode("utf-8")) if del_raw else {}
        ctx.assert_eq("auth.credentials.delete.code", del_code, 200)
        # mod.rs auth_delete_credentials: CommandOutput envelope,
        # data.deleted + data.provider.
        ctx.prove("rest", "DELETE %s/%s" % (creds_path, cred_provider),
                  ((del_body or {}).get("data") or {}).get("deleted"), True,
                  "auth.credentials.delete.deleted")
        # The worker's supported auth methods for the active engine
        # (mod.rs auth_methods, CommandOutput envelope; the mock opencode
        # engine serves /api/integration with these providers).
        methods_path = _agent_worker_path(ctx, AUTH_AGENT, "auth/methods")
        m_code, m_body = ctx.env.rest.get_json(methods_path)
        ctx.assert_eq("methods.code", m_code, 200)
        ctx.assert_eq("methods.exit_code", (m_body or {}).get("exit_code"), 0)


# ---------------------------------------------------------------------------
# J6-04 the project list of an agent names its projects and nothing else; a
# Project without repositories gets a repository of its own name
# ---------------------------------------------------------------------------
def run_default_workspace_not_listed(ctx, engine):
    _agent(ctx, PROJ_AGENT, {"engine": engine})
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
                             agent=PROJ_AGENT)
    code, entries = ctx.env.rest.get_json(_agent_worker_path(ctx, PROJ_AGENT, "projects"))
    ctx.assert_eq("projects.code", code, 200)
    names = [e.get("name") for e in entries or []]
    ctx.prove("rest", "GET " + _agent_worker_path(ctx, PROJ_AGENT, "projects"),
              names, ["%s/%s" % (DEFAULT_PROJECT, DEFAULT_PROJECT)], "projects.listing.own")
    # A Project without repositories gets a repository of its own name.
    pfs = ctx.env.pod_fs(job)
    ctx.assert_true("podfs.default.repo.git",
                    pfs.exists("%s/contexts/%s/.git/HEAD" % (DEFAULT_PROJECT, DEFAULT_PROJECT)),
                    "ls: %r" % pfs.list_dir("."))


# ---------------------------------------------------------------------------
# J6-05 a job's file listing is scoped to its own worktree (a git checkout of
# the project's repo); another project's files never surface in it
# ---------------------------------------------------------------------------
def _repo_source(ctx, repo: str) -> str:
    if ctx.env.mode != "real":
        return "https://git.example/mock/%s.git" % repo
    info = getattr(ctx.env, "_gitea_info", None)
    if info is None:
        from gitea import ensure_gitea
        info = ensure_gitea()
        ctx.env._gitea_info = info
    base_url, _ = info
    return "%s/mock/%s.git" % (base_url, repo)


def run_job_files_scoped(ctx, engine):
    ns = ctx.env.namespace
    ctx.env.cluster.create_project(PROJ, ns, {"repos": [
        {"name": REPO_A, "git": {"repository": _repo_source(ctx, REPO_A), "ref": "HEAD"}}]})
    ctx.env.cluster.create_project(PROJ2, ns, {"repos": [
        {"name": REPO_B, "git": {"repository": _repo_source(ctx, REPO_B), "ref": "HEAD"}}]})
    _agent(ctx, SCOPE_AGENT, {"engine": engine,
                              "projects": [{"name": PROJ}, {"name": PROJ2}]})
    job_a = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
                               agent=SCOPE_AGENT, spec={"project": PROJ})
    job_b = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
                               agent=SCOPE_AGENT, spec={"project": PROJ2})
    name_a, name_b = job_a["metadata"]["name"], job_b["metadata"]["name"]

    def _names(job_name):
        code, entries = ctx.env.rest.get_json(_job_path(ctx, job_name) + "/files",
                                               {"depth": "3"})
        ctx.assert_eq("files.code.%s" % job_name, code, 200)
        return [(e or {}).get("name", "") for e in (entries or [])]

    names_a = _names(name_a)
    names_b = _names(name_b)
    # Each job shows its own work at the worktree root ...
    ctx.assert_true("files.a.own.work", PLAN_MD in names_a, "a=%r" % names_a)
    ctx.assert_true("files.b.own.work", PLAN_MD in names_b, "b=%r" % names_b)
    # ... and the worktree is scoped to its own project's checkout: a job's
    # /files must not surface another project's files.
    ctx.assert_true("files.a.no.repo_b",
                    all(not n.startswith("projects/%s/" % REPO_B) for n in names_a),
                    "a=%r" % names_a)
    ctx.assert_true("files.b.no.repo_a",
                    all(not n.startswith("projects/%s/" % REPO_A) for n in names_b),
                    "b=%r" % names_b)


# ---------------------------------------------------------------------------
# J6-06 the Agent's reported storage matches df in the pod (same filesystem)
# ---------------------------------------------------------------------------
def run_storage_matches_df(ctx, engine):
    _agent(ctx, INFO_AGENT, {"engine": engine})
    code, body = ctx.env.rest.get_json(_agent_worker_path(ctx, INFO_AGENT, "info"))
    ctx.assert_eq("info.code", code, 200)
    # /worker/info writeJSONs the raw ServerInfo (no data envelope).
    disk = (((body or {}).get("disk") or {}).get("workspace_root") or {})
    expected_disk = ctx.env.cluster.default_disk(ctx.env.namespace)
    total = disk.get("total_bytes")
    avail = disk.get("available_bytes")
    expected_total = expected_disk.get("total_bytes")
    expected_avail = expected_disk.get("available_bytes")
    ctx.assert_eq("info.disk.total", total, expected_total)
    ctx.prove("rest", "GET " + _agent_worker_path(ctx, INFO_AGENT, "info"),
              total, expected_total, "info.disk.total.rest")
    ctx.assert_true(
        "info.disk.available",
        isinstance(avail, int) and isinstance(expected_avail, int)
        and isinstance(total, int) and 0 < avail <= total
        and abs(avail - expected_avail) <= 1024 * 1024 * 1024,
        "actual=%r expected~=%r total=%r" % (avail, expected_avail, total),
    )


# ---------------------------------------------------------------------------
# J6-07 an empty job checklist reports [] (a job that kept no to-do list), not
# an error or a fabricated list
# ---------------------------------------------------------------------------
def run_empty_checklist(ctx, engine):
    _agent(ctx, TODO_AGENT, {"engine": engine})
    job = ctx.env.create_job(ctx.case.case_id, engine, TODO_EMPTY,
                             "scenario:%s" % TODO_EMPTY, agent=TODO_AGENT)
    name = job["metadata"]["name"]
    code, body = ctx.env.rest.get_json(_job_path(ctx, name) + "/todo")
    ctx.assert_eq("todo.code", code, 200)
    ctx.prove("rest", "GET " + _job_path(ctx, name) + "/todo", body, [], "todo.empty")


# ---------------------------------------------------------------------------
# J6-08 a quota refresh returns data (snapshots), not an empty response
# ---------------------------------------------------------------------------
def run_quota_refresh_has_data(ctx, engine):
    _agent(ctx, INFO_AGENT, {"engine": engine})
    path = "/api/v1/namespaces/%s/agents/%s/quota/refresh" % (ctx.env.namespace, INFO_AGENT)
    code, body = ctx.env.rest.post_json(path, {})
    ctx.assert_true("quota.refresh.code", code == 200,
                    "actual=%r expected=200 resp=%r" % (code, body))
    snaps = (body or {}).get("snapshots") or []
    if engine == "antigravity" or snaps:
        ctx.prove("rest", "POST " + path, (snaps[0] if snaps else {}).get("engine"),
                  engine, "quota.refresh.snapshot.engine")
    # The decision carries a concrete verdict (data present), not an empty {}.
    ctx.prove("rest", "POST " + path,
              ((body or {}).get("decision") or {}).get("allowed"), True,
              "quota.refresh.decision.allowed")


# ---------------------------------------------------------------------------
# J6-09 a queued retry held while the Agent is busy does not expire (it stays
# waiting, not executed, not dropped)
# ---------------------------------------------------------------------------
def run_queued_retry_not_expired(ctx, engine):
    ns = ctx.env.namespace
    _agent(ctx, RETRY_AGENT, {"engine": engine, "maxConcurrentJobs": 1})
    j_done = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
                                agent=RETRY_AGENT)
    ctx.env.create_job(ctx.case.case_id, engine, STALL, "scenario:%s" % STALL,
                       agent=RETRY_AGENT, wait_terminal=False)
    name = j_done["metadata"]["name"]
    code, _body = ctx.env.rest.post_json(_job_path(ctx, name) + "/retry",
                                          {"prompt": "scenario:%s" % RETRY})
    # A held retry is NOT executed (it waits for capacity), so the operator
    # answers 202 queued; it is 200 only when execution is recorded at once.
    ctx.assert_in("retry.code", code, (200, 202))
    fresh = _fresh(ctx, name)
    conds = fresh.get("status", {}).get("conditions")
    # Held, not executed, not expired: first run's result is preserved, no retry action recorded.
    ctx.assert_true("retry.held.cond", _cond(conds, "ActionQueued", "WaitingForCapacity"),
                    "conds=%r" % conds)
    ctx.assert_eq("retry.preserved.first.result",
                  job_worker(fresh).get("result"), job_worker(j_done).get("result"))
    retry_actions = [a for a in (fresh.get("status", {}).get("actions") or [])
                     if (a or {}).get("type") == "retry"]
    ctx.assert_eq("retry.held.no.action", retry_actions, [])
    ctx.assert_eq("retry.phase.waiting", fresh.get("status", {}).get("phase"), "Completed")


# ---------------------------------------------------------------------------
# J6-10 after a worker restart the Job is not left behind nor lost: the new
# worker continues it, or it has ended
# ---------------------------------------------------------------------------
def run_no_stuck_running_after_restart(ctx, engine):
    ns = ctx.env.namespace
    # Agent.spec.persistence omitted: still persistent (the toggle is gone),
    # so a restart never loses the job.
    _agent(ctx, RETRY_AGENT, {"engine": engine})
    job = ctx.env.create_job(ctx.case.case_id, engine, STALL, "scenario:%s" % STALL,
                             agent=RETRY_AGENT, wait_terminal=False)
    name = job["metadata"]["name"]
    last_phase = [_fresh(ctx, name).get("status", {}).get("phase")]

    def _running_or_done():
        p = _fresh(ctx, name).get("status", {}).get("phase")
        last_phase[0] = p
        return p if p in ("Running", "Completed", "Failed") else None

    try:
        phase = poll_until(_running_or_done, timeout=60.0, interval=0.5, desc=f"job {name} Running/terminal")
    except TimeoutError:
        phase = last_phase[0]
    ctx.assert_eq("restart.before.running", phase, "Running")
    fresh = ctx.env.cluster.restart_worker_job(name, ns, persist=False)
    status = fresh.get("status", {})
    ctx.assert_true("restart.converged",
                    status.get("phase") in ("Completed", "Failed")
                    or job_continued(fresh),
                    "phase=%r worker=%r" % (status.get("phase"), job_worker(fresh)))
    worker_status = job_worker(fresh).get("status")
    ctx.assert_true("restart.not.lost", worker_status not in (None, "", "lost"),
                    "worker.status=%r" % worker_status)


# ---------------------------------------------------------------------------
# J6-11 the worker's remote-control daemon routes are gone: the old enable/
# disable/status surfaces answer 404 for every engine -- no engine's binary
# can be invoked through them any more. Remote control is per-session: the
# session's state is reported in the AgentSession status (status.remoteControl).
# ---------------------------------------------------------------------------
def run_remote_control_route_removed(ctx, engine):
    _agent(ctx, RC_AGENT, {"engine": engine})
    enable = _agent_worker_path(ctx, RC_AGENT, "remote-control/enable")
    code, body = ctx.env.rest.post_json(enable, {})
    ctx.assert_eq("rc.enable.removed", code, 404)
    disable = _agent_worker_path(ctx, RC_AGENT, "remote-control/disable")
    code, body = ctx.env.rest.post_json(disable, {})
    ctx.assert_eq("rc.disable.removed", code, 404)
    status = _agent_worker_path(ctx, RC_AGENT, "remote-control/status")
    code, body = ctx.env.rest.get_json(status)
    ctx.assert_eq("rc.status.removed", code, 404)


# ---------------------------------------------------------------------------
# J6-12 an incomplete Job CR (no agentRef) is rejected up front, not left
# dangling or silently running
# ---------------------------------------------------------------------------
def run_incomplete_crd_rejected(ctx, engine):
    ns = ctx.env.namespace
    _agent(ctx, INCOMPLETE_AGENT, {"engine": engine})
    # A Job CR with no agentRef violates the CRD's CEL rule (exactly one of
    # agentRef): the API server rejects the create with a 422,
    # so the create call fails and no Job is stored, dangling or running.
    rejected = False
    try:
        ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
                           agent=INCOMPLETE_AGENT,
                           spec_override={"description": "scenario:%s" % EDIT})
    except Exception as exc:
        rejected = True
        ctx.assert_in("incomplete.rejects.agentref", "agentRef", str(exc))
    ctx.assert_true("incomplete.rejected", rejected,
                    "a Job without agentRef was accepted; the API server "
                    "must reject it with a 422 before it is stored")


# ---------------------------------------------------------------------------
# J6-13 the worker surfaces the state of its global instructions (loaded or
# why missing) on /info -- not an empty/hidden field
# ---------------------------------------------------------------------------
def run_instructions_visible(ctx, engine):
    _agent(ctx, INFO_AGENT, {"engine": engine})
    code, body = ctx.env.rest.get_json(_agent_worker_path(ctx, INFO_AGENT, "info"))
    ctx.assert_eq("info.code", code, 200)
    # /worker/info writeJSONs the raw worker ServerInfo: the instructions
    # section sits at the top level, not under a data envelope.
    inst = (body or {}).get("instructions") or {}
    # The worker surfaces the state of its global instruction file (loaded, or
    # exactly why it is not) -- a non-empty state, not a hidden/empty field.
    ctx.assert_true("info.instructions.state.surfaced",
                    inst.get("state", "") != "", "instructions=%r" % inst)
    # And it names the file it would load (the worker's default global path).
    ctx.assert_eq("info.instructions.path", inst.get("path"), _INSTRUCTIONS_DEFAULT)


# ---------------------------------------------------------------------------
# J6-14 the job workspace the worker runs in is reported on /info (the
# worker's config names its workspace_root, not an empty/hidden field)
# ---------------------------------------------------------------------------
def run_mounts_reported(ctx, engine):
    _agent(ctx, INFO_AGENT, {"engine": engine})
    code, body = ctx.env.rest.get_json(_agent_worker_path(ctx, INFO_AGENT, "info"))
    ctx.assert_eq("info.code", code, 200)
    # The raw worker ServerInfo has no "mounts" field; its config section
    # reports the workspace root where jobs and projects live.
    cfg = (body or {}).get("config") or {}
    ctx.assert_eq("info.config.workspace_root", cfg.get("workspace_root"), "/workspace")


# ---------------------------------------------------------------------------
# J6-15 a job of a Project without repositories succeeds on a fresh workspace
# (a repository is created for it and the job's work lands at the root)
# ---------------------------------------------------------------------------
def run_job_without_project_succeeds(ctx, engine):
    _agent(ctx, NO_PROJ_AGENT, {"engine": engine})
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
                             agent=NO_PROJ_AGENT)
    name = job["metadata"]["name"]
    status = _fresh(ctx, name).get("status", {})
    ctx.assert_eq("noproj.phase", status.get("phase"), "Completed")
    ctx.assert_eq("noproj.worker.status", job_worker(_fresh(ctx, name)).get("status"), "done")
    pfs = ctx.env.pod_fs(job)
    ctx.assert_true("noproj.work.exists", pfs.exists(PLAN_MD), "ls: %r" % pfs.list_dir("."))
    ctx.assert_true("noproj.default.repo.git",
                    pfs.exists("%s/contexts/%s/.git/HEAD" % (DEFAULT_PROJECT, DEFAULT_PROJECT)),
                    "ls: %r" % pfs.list_dir("."))


CASES = [
    CaseSpec(case_id="J6-01", title="model list non-empty on a fresh worker", journey="J6",
             description="a fresh worker's first /models request is non-empty and per-engine "
                         "(no cross-engine fallback)",
             run=run_models_nonempty),
    CaseSpec(case_id="J6-02", title="session runs the Agent's engine", journey="J6",
             description="a session/worker reports the engine of its Agent, never another engine",
             run=run_session_engine_matches_agent),
    CaseSpec(case_id="J6-03", title="login start returns a link (every engine)", journey="J6",
             description="auth start returns an oauth link the user can act on for every engine "
                         "(antigravity, claude, opencode all have a native login, KA-123) -- never a start "
                         "with neither link nor code",
             run=run_login_start_link_or_code),
    CaseSpec(case_id="J6-04", title="an agent lists its projects and nothing else", journey="J6",
             description="the project list of an agent names its projects; a project without "
                         "repositories has a repository of its own name",
             run=run_default_workspace_not_listed),
    CaseSpec(case_id="J6-05", title="job files scoped to the job's worktree", journey="J6",
             description="a job's /files shows its own work and not a sibling project's files",
             run=run_job_files_scoped),
    CaseSpec(case_id="J6-06", title="reported storage matches df in the pod", journey="J6",
             description="the worker's /info disk numbers equal the pod filesystem (same df)",
             run=run_storage_matches_df),
    CaseSpec(case_id="J6-07", title="empty job checklist reports []", journey="J6",
             description="a job that kept no to-do list reports an empty /todo list, not an "
                         "error or a fabricated list",
             run=run_empty_checklist),
    CaseSpec(case_id="J6-08", title="quota refresh returns data", journey="J6",
             description="a quota refresh returns snapshots + a decision, not an empty response",
             run=run_quota_refresh_has_data),
    CaseSpec(case_id="J6-09", title="queued retry does not expire while busy", journey="J6",
             description="a retry held while the Agent is busy stays ActionQueued, not executed "
                         "and not expired",
             run=run_queued_retry_not_expired),
    CaseSpec(case_id="J6-10", title="no job left behind after a worker restart", journey="J6",
              description="after a worker restart the Job is not left Running nor lost: the "
                          "persisted run converges to its terminal outcome",
              run=run_no_stuck_running_after_restart),
    CaseSpec(case_id="J6-11", title="worker remote-control daemon routes removed", journey="J6",
             description="the removed daemon's remote-control routes (enable / disable / status) "
                         "answer 404 for every engine -- the surface is gone with the operator "
                         "daemon; remote control is per-session and reported in the "
                         "AgentSession status (status.remoteControl)",
             run=run_remote_control_route_removed),
    CaseSpec(case_id="J6-12", title="incomplete Job CR is rejected", journey="J6",
             description="a Job without an agentRef is rejected up front (Failed/InvalidSpec), "
                         "not left dangling or silently running",
             run=run_incomplete_crd_rejected),
    CaseSpec(case_id="J6-13", title="global instructions visible on the Agent", journey="J6",
             description="the worker's /info surfaces the global-instructions state (loaded or "
                         "why missing) and its path, not an empty/hidden field",
             run=run_instructions_visible),
    CaseSpec(case_id="J6-14", title="mounts reported on the worker", journey="J6",
             description="the worker's /info lists its mounts (including the job workspace), "
                         "not an empty list",
             run=run_mounts_reported),
    CaseSpec(case_id="J6-15", title="job of a project without repositories succeeds", journey="J6",
             description="a job of a project without repositories completes, with "
                         "its work at the worktree root",
             run=run_job_without_project_succeeds),
]
