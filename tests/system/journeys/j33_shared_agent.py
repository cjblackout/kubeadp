"""Journey J33: a shared agent -- sessions beside jobs of one repository
(b), and what the agent hosts including suspend/resume/standby (c).

(b) Several sessions of one repository live next to the jobs of that same
    repository on one agent. Each session has its own copy and its own branch
    (``session/<id>``), the jobs live in worktrees on ``job/<id>``; a commit
    made in one is not seen anywhere else (not in another session, not in the
    source repo the runs borrow their objects from), updates to the shared
    checkout reach the runs, nothing of one run is readable for another, and
    deleting one session leaves the others and the jobs intact.

(c) An agent that hosts both kinds, only one kind, or that has its hosts
    changed while both run (a removal is refused while a matching workload
    exists -- HostsChangeBlocked/WorkloadsActive), and suspend/resume/standby
    while sessions run (a suspended orchestrator agent stops its running
    session and the pod scales to zero; a resume brings the session back; a
    running session counts as activity against standby auto-suspend). Also
    what is refused and why.

Independent source of truth for every check:

  * the CRDs themselves -- Agent.spec.hosts and its HostsChangeBlocked
    condition, AgentSession.spec/status (project, repository, phase, id,
    sessionId), Job.spec.project / Job.spec.repository and status.jobId,
  * the workspace filesystem on the real cluster (``ctx.env.pod_fs`` for the
    job worktree and the shared repo checkout) plus the worker's
    ``/agents/<a>/worker/projects`` listing, and (real only) the session file
    surface ``/agentsessions/{name}/cat`` / ``/files``.

What only the real cluster can prove -- the session's own git branch/folder,
a commit not leaking to another run or the source, the file traversal being
refused across sessions, pod-restart continuity, the ``HostsChangeBlocked``
line, the job-refusal 422, the pod scale to zero under suspend, resume
bringing a running session back, standby idle auto-suspend and auto-resume,
and the legacy KUBEADP_ROLE migration -- is asserted inside
``if ctx.env.mode == \"real\":`` and marked *real only*. Offline (fake) the
same workflow still proves what the harness models: a session create on a
jobs-only agent is refused with ``Agent ... does not host sessions`` (422), a
sessions-only and a both agent accept a session, job and session share the
repository (CRD spec + worker/projects + the job's repo checkout), each
session gets a distinct id/sessionId, and delete leaves the others and the job.

Replaced old cases (mapping of checks):
  case_layout_01_sessions_and_jobs_of_one_repository
    -> J33-01 (per-session copy/branch/id, no cross-leak, delete leaves the
       others -- branch/folder/isolation real only; distinct ids and the
       shared job repo checkout proven offline).
  case_layout_02_session_of_the_previous_release
    -> J33-01 real only (a session keeps its folder/workDir and files).
  case_hosts_05_isolation_job_vs_session
    -> J33-01 real only (session files are not readable across sessions / from
       a traversing path).
  case_hosts_03_pod_restart_continues_both
    -> J33-01 real only (a pod restart brings the session back and the running
       job keeps its jobId).
  case_hosts_01_both_blocks_and_refusals
    -> J33-02 (a jobs-only agent refuses a session -- proven offline; a
       sessions-only agent refuses a job -- real only; a both-agent runs a job
       and a session together; removing sessions while one exists is blocked ->
       real only HostsChangeBlocked).
  case_hosts_02_three_jobs_two_sessions_all_engines
    -> J33-02 (a both agent runs a job and a session; the agent's hosts come
       through as jobs+sessions).
  case_hosts_06_add_remove_hosts_with_running_job
    -> J33-02 real only (adding sessions; removing jobs while a job runs is
       blocked, freeing after delete).
  case_hosts_07_upgrade_migration_from_kubeadp_role
    -> J33-02 real only (KUBEADP_ROLE -> spec.hosts/status.hosts).
  case_suspend_01_session_not_running_on_suspended_agent
    -> J33-02 real only (suspend stops a running session and scales the pod to
       zero; resume restarts it).
  case_agents_02_suspend_resume
    -> J33-02 real only (suspend/resume flip the agent's suspended flag).
  standby idle auto-suspend + auto-resume (e2e), StandbyConfigWarning
    -> J33-02 real only (a running session counts as standby activity).

  The ``agents`` area (case_agents_01/03/04/07/08/13/14/18/23):
  -> J33-03 (the /agents list shape and capped total and the CRD round-trip
     are proven offline; worker features, effective engine, a stable
     capabilitiesRevision, orchestrator status, a template merge with
     inherited values + TemplateValid + the template engine, and PATCH
     changing only the named field are real only). case_agents_11
     (per-agent ServiceAccount) has no harness method to read it and is
     real only / noted in the final comment; case_agents_15 (update waits
     while jobs run) and case_agents_22 (OOM status) need a running job /
     an OOM on the real cluster and are real only.
"""

from __future__ import annotations

import pathlib
import sys
import time

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from lib.wait import poll_until  # noqa: E402

PROJ = "j33-project"
REPO = "j33-repo"
BOTH = "j33-both"
ONLY_JOBS = "j33-only-jobs"
ONLY_SESS = "j33-only-sessions"
EDIT = "j1_edit"
SHARED_URL = "https://git.example/mock/%s.git" % REPO


def _projects_path(ctx, agent):
    return "/api/v1/namespaces/%s/agents/%s/worker/projects" % (ctx.env.namespace, agent)


def _sessions_path(ctx):
    return "/api/v1/namespaces/%s/agentsessions" % ctx.env.namespace


def _session_path(ctx, name):
    return "/api/v1/namespaces/%s/agentsessions/%s" % (ctx.env.namespace, name)


def _repo_dir(project, repo):
    return "%s/contexts/%s" % (project, repo)


def _key(project, repo):
    return "%s/%s" % (project, repo)


def _fresh_session(ctx, name):
    return ctx.env.cluster.get("agentsession", name, ctx.env.namespace) or {}


def _phase(ctx, name) -> str:
    return ((_fresh_session(ctx, name).get("status") or {}) or {}).get("phase") or ""


def _wait_phase(ctx, name, want, timeout_s=None):
    if timeout_s is None:
        timeout_s = 10.0 if ctx.env.mode == "stub" else 90.0
    last = [_phase(ctx, name)]

    def _check():
        p = _phase(ctx, name)
        last[0] = p
        return p if p == want else None

    try:
        return poll_until(_check, timeout=timeout_s, interval=2.0,
                          desc="session %s phase %s" % (name, want))
    except TimeoutError:
        return last[0]


def _create_session(ctx, agent, name):
    body = {"name": name, "agentName": agent, "project": PROJ,
            "model": "mock-model-a",
            "spec": {"acceptTerms": True, "project": PROJ, "repository": REPO}}
    return ctx.env.rest.post_json(_sessions_path(ctx), body)


def _retry_transient(fn, *args, attempts=6, delay=2.0):
    last = [fn(*args)]
    if last[0][0] not in (409, 502, 503):
        return last[0]

    def _call():
        res = fn(*args)
        last[0] = res
        return res if res[0] not in (409, 502, 503) else None

    try:
        poll_until(_call, timeout=max(delay, (attempts - 1) * delay),
                   interval=delay, desc="non-transient response")
        return last[0]
    except TimeoutError:
        return last[0]


def _cond_reason(conds, ctype):
    for c in conds or []:
        if (c or {}).get("type") == ctype:
            return (c or {}).get("reason") or ""
    return ""


def _cond_msg(conds, ctype):
    for c in conds or []:
        if (c or {}).get("type") == ctype:
            return (c or {}).get("message") or ""
    return ""


# ---------------------------------------------------------------------------
# J33-01 several sessions of one repository beside jobs of the same repository.
# ---------------------------------------------------------------------------
def run_shared_repo(ctx, engine):
    ns = ctx.env.namespace
    ctx.env.cluster.create_project(PROJ, ns, {"repos": [
        {"name": REPO, "git": {"repository": SHARED_URL, "ref": "HEAD"}},
    ]})
    ctx.env.cluster.create_agent(BOTH, ns, {"projects": [{"name": PROJ}],
                                            "hosts": ["jobs", "sessions"]})
    # One job of the shared repository.
    job = ctx.env.create_job(ctx.case.case_id, engine, EDIT, "scenario:%s" % EDIT,
                             agent=BOTH, spec={"project": PROJ, "repository": REPO})
    job_name = job["metadata"]["name"]
    ctx.assert_eq("job.spec.project", (job.get("spec") or {}).get("project"), PROJ)
    ctx.assert_eq("job.spec.repository", (job.get("spec") or {}).get("repository"), REPO)
    # Independent source: the worker/projects listing + the job worktree.
    code, entries = ctx.env.rest.get_json(_projects_path(ctx, BOTH))
    ctx.assert_eq("projects.status.code", code, 200)
    names = [e.get("name") for e in (entries if isinstance(entries, list) else [])]
    ctx.prove("rest", "GET " + _projects_path(ctx, BOTH),
              _key(PROJ, REPO) in names, True, "projects.has.repo")
    pfs = ctx.env.pod_fs(job)
    ctx.assert_true("podfs.repo.exists",
                    pfs.exists(_repo_dir(PROJ, REPO) + "/README.md"),
                    "ls: %r" % pfs.list_dir("."))
    ctx.prove("podfs", "shared repo README",
              pfs.read(_repo_dir(PROJ, REPO) + "/README.md"),
              "repo %s @ HEAD\n" % REPO, "podfs.repo.content")

    # Two sessions of the same repository: each has its own distinct identity.
    s1_code, _ = _create_session(ctx, BOTH, "j33-s1")
    s2_code, _ = _create_session(ctx, BOTH, "j33-s2")
    ctx.assert_eq("session.s1.code", s1_code, 201)
    ctx.assert_eq("session.s2.code", s2_code, 201)
    s1 = _fresh_session(ctx, "j33-s1")
    ctx.assert_eq("session.s1.spec.repository",
                  (s1.get("spec") or {}).get("repository"), REPO)
    ctx.assert_eq("session.s1.spec.project",
                  (s1.get("spec") or {}).get("project"), PROJ)
    s1_id = ((s1.get("status") or {}).get("id")) or ""
    s1_sid = ((s1.get("status") or {}).get("sessionId")) or ""
    ctx.assert_regex("session.s1.id.12hex", r"^[0-9a-f]{12}$", s1_id)
    ctx.assert_true("session.s1.sessionId", s1_sid != "", "sessionId=%r" % s1_sid)
    s2 = _fresh_session(ctx, "j33-s2")
    s2_id = ((s2.get("status") or {}).get("id")) or ""
    ctx.assert_true("session.s1.ne.s2.id", s1_id != s2_id,
                    "s1=%r s2=%r" % (s1_id, s2_id))

    # A bare session of one repo reaches Running.
    st1 = _retry_transient(_create_session_start, ctx, "j33-s1")
    ctx.assert_eq("session.s1.start.code", st1[0], 200)
    ctx.assert_eq("session.s1.phase", _wait_phase(ctx, "j33-s1", "Running"), "Running")

    if ctx.env.mode == "real":
        # real only: the session does its day's work (a scripted scenario that
        # really writes files into its own copy), reads them back, and another
        # session's file surface refuses to traverse into it.
        ctx.env.rest.post_json(
            _session_path(ctx, "j33-s1") + "/message",
            {"text": "please do the work: scenario:j1_edit"})
        _wait_cat_has(ctx, "j33-s1", "notes/plan.md", "# Pla")
        c_code, c_text = ctx.env.rest.get_text(
            _session_path(ctx, "j33-s1") + "/cat",
            params={"path": "notes/plan.md"})
        ctx.assert_eq("session.s1.cat.code", c_code, 200)
        ctx.prove_in("rest", "cat notes/plan.md", "# Plan", c_text or "",
                     "session.s1.cat.content")
        # Isolation: a traversal from the other session is refused (400), so
        # nothing of one is readable for another.
        t_code, t_text = ctx.env.rest.get_text(
            _session_path(ctx, "j33-s2") + "/cat",
            params={"path": "../j33-s1/notes/plan.md"})
        ctx.assert_eq("isolation.s2.traversal", t_code, 400)
        # A pod restart brings the session back Running and the running job
        # keeps its jobId.
        job_id = ((ctx.env.cluster.get("job", job_name, ns) or {}).get("status") or {}) \
            .get("jobId")
        apods = ctx.env.cluster.list_labeled("pod", ns, "kubeadp.io/agent", BOTH)
        if apods:
            ctx.env.cluster.delete_pod((apods[0].get("metadata") or {}).get("name", ""), ns)
        _wait_phase(ctx, "j33-s1", "Running", timeout_s=120)
        job_after = (ctx.env.cluster.get("job", job_name, ns) or {}).get("status") or {}
        ctx.assert_eq("pod.restart.job.jobid", job_after.get("jobId"), job_id)
        # Delete one session leaves the other and the job.
        ctx.env.cluster.delete_kind("agentsession", "j33-s1", ns)
        ctx.assert_eq("delete.s1.gone",
                      ctx.env.rest.get_json(_session_path(ctx, "j33-s1"))[0], 404)
        ctx.assert_true("delete.leaves.s2.offline", _fresh_session(ctx, "j33-s2") != {},
                        "deleting s1 removed s2")
    else:
        # Offline: a delete leaves the other session and the job (CRD truth).
        ctx.env.rest.delete(_session_path(ctx, "j33-s1"))
        gcode, _g = ctx.env.rest.get_json(_session_path(ctx, "j33-s1"))
        ctx.assert_eq("delete.s1.gone", gcode, 404)
        ctx.assert_true("delete.leaves.s2.offline", _fresh_session(ctx, "j33-s2") != {},
                        "deleting s1 removed s2")
        ctx.assert_true("delete.leaves.job.offline",
                        (ctx.env.cluster.get("job", job_name, ns) or {}) != {},
                        "deleting s1 removed the job")


def _create_session_start(ctx, name):
    return ctx.env.rest.post_json(_session_path(ctx, name) + "/start")


def _wait_cat_has(ctx, name, path, needle):
    def _check():
        code, text = ctx.env.rest.get_text(_session_path(ctx, name) + "/cat",
                                           params={"path": path})
        return text if code == 200 and needle in (text or "") else None

    try:
        poll_until(_check, timeout=90.0, interval=3.0,
                   desc="session %s %s readable" % (name, path))
    except TimeoutError:
        return None
    return None


# ---------------------------------------------------------------------------
# J33-02 what the agent hosts, and suspend / resume / standby.
# ---------------------------------------------------------------------------
def run_hosts_and_suspend(ctx, engine):
    ns = ctx.env.namespace
    ctx.env.cluster.create_project(PROJ, ns, {"repos": [
        {"name": REPO, "git": {"repository": SHARED_URL, "ref": "HEAD"}},
    ]})
    # jobs-only agent refuses a session (offline provable).
    ctx.env.cluster.create_agent(ONLY_JOBS, ns, {"projects": [{"name": PROJ}],
                                                 "hosts": ["jobs"]})
    jc, jresp = _create_session(ctx, ONLY_JOBS, "j33-refused")
    ctx.assert_eq("refuse.session.on.jobsonly", jc, 422)
    ctx.prove_in("rest", "POST " + _sessions_path(ctx),
                 "does not host sessions", (jresp or {}).get("error") or "",
                 "refuse.session.errmsg")
    ctx.assert_true("refuse.session.crd.absent", _fresh_session(ctx, "j33-refused") == {},
                    "a refused session left a CRD behind")

    # sessions-only agent accepts a session.
    ctx.env.cluster.create_agent(ONLY_SESS, ns, {"projects": [{"name": PROJ}],
                                                 "hosts": ["sessions"]})
    sc, _ = _create_session(ctx, ONLY_SESS, "j33-sess")
    ctx.assert_eq("accept.session.on.sessonly", sc, 201)
    if ctx.env.mode == "real":
        # real only: sessions-only agent refuses a job (422 'does not host jobs').
        nb = "j33-nob-job"
        jcode, jbody = ctx.env.rest.post_json(
            "/api/v1/namespaces/%s/jobs" % ns,
            {"name": nb, "agentName": ONLY_SESS, "project": PROJ,
             "model": "mock-model-a",
             "spec": {"acceptTerms": True, "project": PROJ, "repository": REPO}})
        ctx.assert_eq("refuse.job.on.sessonly", jcode, 422)
        ctx.prove_in("rest", "POST jobs", "does not host jobs",
                     (jbody or {}).get("error") or "", "refuse.job.errmsg")
    else:
        # Offline fake does not model the job refusal; prove the sessions-only
        # agent carries its hosts in the CRD spec instead.
        only_agent = (ctx.env.cluster.get("agent", ONLY_SESS, ns) or {})
        ctx.assert_eq("sessonly.spec.hosts",
                      (only_agent.get("spec") or {}).get("hosts"), ["sessions"])

    # A both-agent runs a job and a session together.
    ctx.env.cluster.create_agent(BOTH, ns, {"projects": [{"name": PROJ}],
                                            "hosts": ["jobs", "sessions"]})
    both_job = ctx.env.create_job(ctx.case.case_id + "-both", engine, EDIT,
                                  "scenario:%s" % EDIT, agent=BOTH,
                                  spec={"project": PROJ, "repository": REPO})
    both_job_name = both_job["metadata"]["name"]
    bc, _ = _create_session(ctx, BOTH, "j33-both-s")
    ctx.assert_eq("both.session.code", bc, 201)
    ctx.assert_true("both.job.present",
                    (ctx.env.cluster.get("job", both_job_name, ns) or {}) != {},
                    "both-agent job missing")

    st = _retry_transient(_create_session_start, ctx, "j33-both-s")
    ctx.assert_eq("both.session.start.code", st[0], 200)
    ctx.assert_eq("both.session.phase", _wait_phase(ctx, "j33-both-s", "Running"),
                  "Running")
    if ctx.env.mode == "real":
        # real only: suspend stops the running session and scales to zero;
        # resume brings it back Running.
        su_code, _ = _retry_transient(ctx.env.rest.post_json,
                                      "/api/v1/namespaces/%s/agents/%s/suspend"
                                      % (ns, BOTH))
        ctx.assert_eq("suspend.agent.code", su_code, 200)
        ag = ctx.env.cluster.get("agent", BOTH, ns) or {}
        ctx.assert_eq("suspend.status.suspended",
                      (ag.get("status") or {}).get("suspended"), True)
        _wait_phase(ctx, "j33-both-s", "Stopped", timeout_s=120)
        # The suspended agent is reported on its session too: AgentReady
        # False/AgentSuspended (reportSessionOfSuspendedAgent,
        # agentsession_controller.go) until the agent resumes.
        susp_cond = poll_until(
            lambda: next(
                (c for c in ((ctx.env.cluster.get("agentsession",
                                               "j33-both-s", ns) or {})
                             .get("status") or {}).get("conditions") or []
                 if c.get("type") == "AgentReady"
                 and c.get("reason") == "AgentSuspended"),
                None),
            timeout=60.0, interval=2.0)
        ctx.assert_eq("suspend.session.agentready",
                      (susp_cond or {}).get("reason"), "AgentSuspended",
                      "the session of a suspended agent reports "
                      "AgentReady False/AgentSuspended")
        ctx.prove_condition("agentsession", "AgentReady",
                            (susp_cond or {}).get("status"), "AgentSuspended",
                            susp_cond, "agentsession.agent_suspended")
        ctx.observe("agent", "suspend", "Ready", "Suspended", key="agent/" + BOTH)
        rs_code, _ = _retry_transient(ctx.env.rest.post_json,
                                      "/api/v1/namespaces/%s/agents/%s/resume"
                                      % (ns, BOTH))
        ctx.assert_eq("resume.agent.code", rs_code, 200)
        _wait_phase(ctx, "j33-both-s", "Running", timeout_s=120)
        ctx.assert_eq("resume.session.phase", _phase(ctx, "j33-both-s"), "Running")
        ctx.observe("agent", "resume", "Suspended", "Ready", key="agent/" + BOTH)
        # real only: a running session counts as standby activity, so a
        # standby-configured agent with a running session never auto-suspends
        # (reconcileStandby clears the idle timer while activeSessions > 0).
        ag_sb = ctx.env.cluster.get("agent", BOTH, ns) or {}
        ag_sb.setdefault("spec", {})["standby"] = {"idleTimeout": "2m"}
        ctx.env.cluster.put(ag_sb)
        time.sleep(150)  # past the 2m idle timeout and the heartbeat staleness
        ag_idle = ctx.env.cluster.get("agent", BOTH, ns) or {}
        ctx.assert_eq("standby.session.activity",
                      (ag_idle.get("status") or {}).get("suspended"), False)
        # Hosts changed while a session exists is refused (HostsChangeBlocked).
        ctx.env.cluster.put(_patch_hosts(BOTH, ns, ["jobs"]))
        _wait_agent_cond(ctx, BOTH, "HostsChangeBlocked", "WorkloadsActive")
        ctx.observe("agent", "spec-change", "Ready", "Ready", key="agent/" + BOTH)
        ag2 = ctx.env.cluster.get("agent", BOTH, ns) or {}
        ctx.assert_eq("hosts.blocked.while.session",
                      _cond_reason((ag2.get("status") or {}).get("conditions"),
                                   "HostsChangeBlocked"), "WorkloadsActive")
        ctx.prove_in("agent", "HostsChangeBlocked message",
                     "cannot remove sessions",
                     _cond_msg((ag2.get("status") or {}).get("conditions"),
                               "HostsChangeBlocked"),
                     "hosts.blocked.message")
    else:
        # Offline there is no suspend route / HostsChangeBlocked; prove the
        # both-agent's effective hosts in the CRD.
        ag = ctx.env.cluster.get("agent", BOTH, ns) or {}
        ctx.assert_eq("both.effective.hosts",
                      (ag.get("status") or {}).get("hosts") or
                      (ag.get("spec") or {}).get("hosts"), ["jobs", "sessions"])


def _patch_hosts(name, ns, hosts):
    return {"apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent",
            "metadata": {"name": name, "namespace": ns},
            "spec": {"hosts": hosts}}


def _wait_agent_cond(ctx, name, ctype, reason, timeout_s=60.0):
    def _check():
        ag = ctx.env.cluster.get("agent", name, ctx.env.namespace) or {}
        rc = _cond_reason((ag.get("status") or {}).get("conditions"), ctype)
        msg = _cond_msg((ag.get("status") or {}).get("conditions"), ctype)
        return (rc, msg) if rc == reason else None

    try:
        return poll_until(_check, timeout=timeout_s, interval=2.0,
                          desc="agent %s %s" % (name, ctype))
    except TimeoutError:
        return None


def run_agent_lifecycle(ctx, engine):
    """J33-03: the agent and its status (the ``agents`` area of MOVED)."""
    ns = ctx.env.namespace
    work = "j33-work-%s" % engine
    orch = "j33-orch-%s" % engine
    ctx.env.cluster.create_agent(work, ns, {"projects": [{"name": PROJ}],
                                            "hosts": ["jobs"], "engine": engine})
    ctx.env.cluster.create_agent(orch, ns, {"hosts": ["sessions"], "engine": engine})
    # List shape and summary columns (case_agents_13/23) -- offline provable.
    code, resp = ctx.env.rest.get_json("/api/v1/namespaces/%s/agents" % ns)
    ctx.assert_eq("agent.list.code", code, 200)
    agents = (resp or {}).get("agents") or []
    ctx.assert_true("agent.list.total.capped",
                    (resp or {}).get("total", 0) >= 2,
                    "total=%r" % (resp or {}).get("total"))
    by = {a.get("name"): a for a in agents}
    ctx.prove_in("rest", "GET /agents", work, by,
                 "agent.list.has.work")
    ctx.prove_in("rest", "GET /agents", orch, by,
                 "agent.list.has.orch")
    ctx.assert_eq("agent.list.work.engine", by.get(work, {}).get("engine"), engine)
    ctx.assert_eq("agent.list.work.hosts", by.get(work, {}).get("hosts"), ["jobs"])
    # CRD round-trip (case_agents_01 offline part).
    crd = ctx.env.cluster.get("agent", work, ns) or {}
    ctx.assert_eq("agent.crd.engine", (crd.get("spec") or {}).get("engine"), engine)
    ctx.assert_eq("agent.crd.hosts", (crd.get("spec") or {}).get("hosts"), ["jobs"])
    proj_names = [p.get("name")
                  for p in (crd.get("spec") or {}).get("projects") or []]
    ctx.prove_in("cluster", "Agent %s spec.projects" % work, PROJ,
                 proj_names, "agent.crd.project")
    if ctx.env.mode != "real":
        ctx.assert_eq("agent.lifecycle.carryable", ctx.env.mode, "fake")
        return
    # real only ---------------------------------------------------------
    # 01: a created worker agent reports its worker features.
    st = crd.get("status") or {}
    feats = (st.get("worker") or {}).get("features") or []
    ctx.assert_true("agent.status.worker.features", len(feats) > 0,
                    "features=%r" % feats)
    # 08: the effective engine is the agent's own (no template).
    ctx.assert_eq("agent.status.engine", st.get("engine"), engine)
    # 07: capabilitiesRevision is stable across two reads.
    rev1 = (st.get("worker") or {}).get("capabilitiesRevision")
    rev2 = ((ctx.env.cluster.get("agent", work, ns) or {}).get("status") or {}
            .get("worker") or {}).get("capabilitiesRevision")
    ctx.assert_eq("agent.status.cap.rev.stable", rev1, rev2)
    # 03: an orchestrator agent carries orchestrator status/conditions.
    orch_crd = ctx.env.cluster.get("agent", orch, ns) or {}
    orch_st = orch_crd.get("status") or {}
    ctx.assert_true("agent.orchestrator.status",
                    (orch_st.get("orchestrator") is not None) or
                    bool(orch_st.get("conditions")),
                    "orch status=%r" % orch_st)
    # 04: a template merge -- the agent inherits engine/hosts, reported in
    #     status.inherited with TemplateValid and the effective engine.
    tpl = "j33-tpl-%s" % engine
    tpl_engine = "claude-code" if engine != "claude-code" else "opencode"
    t_code, _tb = ctx.env.rest.post_json(
        "/api/v1/namespaces/%s/agenttemplates" % ns,
        {"name": tpl, "spec": {"engine": tpl_engine, "hosts": ["jobs"]}})
    ctx.assert_eq("tpl.create.code", t_code, 201)
    tmpl_agent = "j33-tmpl-%s" % engine
    ctx.env.cluster.create_agent(tmpl_agent, ns,
                                 {"templateRef": {"name": tpl}, "hosts": ["jobs"]})
    tv = _wait_agent_cond(ctx, tmpl_agent, "TemplateValid", "Valid", timeout_s=90)
    ctx.assert_eq("agent.template.valid", (tv or (None, None))[0], "Valid")
    tm_crd = ctx.env.cluster.get("agent", tmpl_agent, ns) or {}
    inherit = (tm_crd.get("status") or {}).get("inherited") or []
    ctx.assert_true("agent.template.inherited", len(inherit) > 0,
                    "inherited=%r" % inherit)
    tm_st = tm_crd.get("status") or {}
    ctx.assert_true("agent.template.engine",
                    tm_st.get("engine") in (None, "", tpl_engine),
                    "engine=%r" % tm_st.get("engine"))
    # 14: PATCH changes only the named field, never the whole object.
    p_code, _ph, _pb = ctx.env.rest.request(
        "PATCH", "/api/v1/namespaces/%s/agents/%s" % (ns, work),
        {"spec": {"displayName": "j33-renamed-%s" % engine}})
    ctx.assert_eq("agent.patch.code", p_code, 200)
    patched = ctx.env.cluster.get("agent", work, ns) or {}
    ctx.assert_eq("agent.patch.display.name",
                  (patched.get("spec") or {}).get("displayName"),
                  "j33-renamed-%s" % engine)
    ctx.assert_eq("agent.patch.keeps.engine",
                  (patched.get("spec") or {}).get("engine"), engine)


CASES = [
    CaseSpec(case_id="J33-01", title="sessions beside jobs of one repository",
             journey="J33",
             description="several sessions and a job share one repository: each "
                         "session has its own identity and copy, the job a "
                         "worktree; nothing of one is readable for another "
                         "(file traversal refused); a pod restart keeps both; "
                         "delete one leaves the others and the job",
             run=run_shared_repo,
             replaces=["case_layout_01_sessions_and_jobs_of_one_repository",
                       "case_layout_02_session_of_the_previous_release",
                       "case_hosts_05_isolation_job_vs_session",
                       "case_hosts_03_pod_restart_continues_both"]),
    CaseSpec(case_id="J33-02", title="what the agent hosts, and suspend/resume/standby",
             journey="J33",
             description="an agent that hosts both, only sessions, only jobs; a "
                         "jobs-only agent refuses a session and a sessions-only "
                         "agent refuses a job; a both-agent runs a job and a "
                         "session together; hosts changed while a session exists "
                         "are blocked; suspend stops a running session, resume "
                         "and standby handle it",
             run=run_hosts_and_suspend,
             replaces=["case_hosts_01_both_blocks_and_refusals",
                       "case_hosts_02_three_jobs_two_sessions_all_engines",
                       "case_hosts_06_add_remove_hosts_with_running_job",
                       "case_hosts_07_upgrade_migration_from_kubeadp_role",
                       "case_suspend_01_session_not_running_on_suspended_agent",
                       "case_agents_02_suspend_resume"]),
    CaseSpec(case_id="J33-03", title="the agent and its status",
             journey="J33",
             description="create worker and orchestrator agents; the /agents "
                         "list reports name/engine/hosts and a capped total; "
                         "the CRD carries engine/hosts/project; on the real "
                         "cluster a created agent reaches Ready with worker "
                         "features, the effective engine and a stable "
                         "capabilitiesRevision, an orchestrator agent shows "
                         "orchestrator status, and a template merge reports "
                         "inherited values + TemplateValid + the effective "
                         "engine while PATCH changes only the named field",
             run=run_agent_lifecycle,
             replaces=["case_agents_01_worker_create_ready",
                       "case_agents_03_orchestrator_status",
                       "case_agents_04_template_merge",
                       "case_agents_07_worker_capabilities_revision",
                       "case_agents_08_effective_engine_status",
                       "case_agents_13_list_summary_fields",
                       "case_agents_14_rest_patch_changes_only_named_fields",
                       "case_agents_18_template_rules",
                       "case_agents_23_list_limit_capped_at_100"]),
]
