"""Journey J78: Agent, AgentSession, AgentTemplate, CronJob, Job, and Team
condition states from real user workflows.

Every case creates its own Project (and Team where needed), creates separate
Job/AgentSession objects instead of mutating immutable agentRef/project, polls
with lib.wait.poll_until (60s), and cleans up after itself.

Removed from this file:
- J78-25 (Job ActionQueued=True/WaitingForAgent): consumesSlot in
  internal/controller/job_scheduling.go:240 only queues retry requests on
  finished Jobs, so a fresh Pending Job never triggers WaitingForAgent.
"""

from __future__ import annotations

from framework import CaseSpec
from lib.wait import poll_until
from observe import prove_outcome

ENGINES = ["opencode"]
WAIT_TIMEOUT = 60.0


def _ns(ctx) -> str:
    return ctx.env.namespace


def _ensure_project(cluster, project: str, ns: str) -> None:
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Project",
        "metadata": {"name": project, "namespace": ns},
        "spec": {"displayName": project},
    })


def _ensure_team(cluster, team: str, ns: str) -> None:
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Team",
        "metadata": {"name": team, "namespace": ns},
        "spec": {"displayName": team},
    })


def _base_agent(name: str, ns: str, team: str, project: str, spec: dict = None) -> dict:
    return {
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Agent",
        "metadata": {"name": name, "namespace": ns},
        "spec": {
            "engine": "opencode",
            "workspaceDir": "/workspace",
            "projects": [{"name": project}],
            "teamRef": {"name": team},
            **(spec or {}),
        },
    }


def _base_session(name: str, ns: str, agent: str, project: str, spec: dict = None) -> dict:
    return {
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "AgentSession",
        "metadata": {"name": name, "namespace": ns},
        "spec": {
            "agentRef": {"name": agent},
            "project": project,
            "model": "mock-model",
            "acceptTerms": True,
            **(spec or {}),
        },
    }


def _base_job(name: str, ns: str, agent: str, project: str, spec: dict = None) -> dict:
    return {
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Job",
        "metadata": {"name": name, "namespace": ns},
        "spec": {
            "agentRef": {"name": agent},
            "project": project,
            "model": "mock-model",
            **(spec or {}),
        },
    }


def _wait_cond(cluster, kind: str, name: str, ns: str, ctype: str,
               status: str, reason: str, timeout: float = WAIT_TIMEOUT) -> dict:
    last = [{}]

    def _check():
        obj = cluster.get(kind, name, ns) or {}
        last[0] = obj
        for c in ((obj.get("status") or {}).get("conditions") or []):
            if (c.get("type") == ctype and c.get("status") == status
                    and c.get("reason") == reason):
                return obj
        return None

    try:
        return poll_until(_check, timeout=timeout, interval=2.0,
                          desc="%s/%s %s=%s/%s" % (kind, name, ctype, status, reason))
    except TimeoutError:
        return last[0]


# J78-03: Agent ServerReady=False/Suspended and Suspended=False/Active
def _case_suspended_and_active(ctx, engine):
    ns = _ns(ctx)
    proj = "j78-proj-act-%s" % engine
    team = "j78-team-act-%s" % engine
    name = "j78-act-%s" % engine
    cluster = ctx.env.cluster
    _ensure_project(cluster, proj, ns)
    _ensure_team(cluster, team, ns)

    cluster.apply(_base_agent(name, ns, team, proj, spec={"suspend": True}))
    _wait_cond(cluster, "agent", name, ns, "ServerReady", "False", "Suspended")
    prove_outcome(ctx, "Agent", name,
                  conditions=(("ServerReady", "False", "Suspended"),),
                  label="j78.suspended.server_ready")

    cluster.apply(_base_agent(name, ns, team, proj, spec={"suspend": False}))
    _wait_cond(cluster, "agent", name, ns, "Suspended", "False", "Active")
    prove_outcome(ctx, "Agent", name,
                  conditions=(("Suspended", "False", "Active"),),
                  label="j78.active.suspended")
    cluster.delete_agent(name, ns)
    cluster.delete_kind("team", team, ns)
    cluster.delete_kind("project", proj, ns)


# J78-04: Agent StandbyConfigWarning=True/IdleTimeoutTooShort
def _case_standby_idle_timeout_too_short(ctx, engine):
    ns = _ns(ctx)
    proj = "j78-proj-stb-%s" % engine
    team = "j78-team-stb-%s" % engine
    name = "j78-stb-%s" % engine
    cluster = ctx.env.cluster
    _ensure_project(cluster, proj, ns)
    _ensure_team(cluster, team, ns)

    cluster.apply(_base_agent(name, ns, team, proj, spec={"standby": {"idleTimeout": "30s"}}))
    _wait_cond(cluster, "agent", name, ns, "StandbyConfigWarning", "True", "IdleTimeoutTooShort")
    prove_outcome(ctx, "Agent", name,
                  conditions=(("StandbyConfigWarning", "True", "IdleTimeoutTooShort"),),
                  label="j78.standby.too_short")
    cluster.delete_agent(name, ns)
    cluster.delete_kind("team", team, ns)
    cluster.delete_kind("project", proj, ns)


# J78-06: Agent TeamValid=False/TeamNotFound
def _case_team_valid_not_found(ctx, engine):
    ns = _ns(ctx)
    proj = "j78-proj-mt-%s" % engine
    missing_team_name = "j78-missteam-%s" % engine
    cluster = ctx.env.cluster
    _ensure_project(cluster, proj, ns)

    cluster.apply(_base_agent(missing_team_name, ns, "j78-does-not-exist", proj))
    _wait_cond(cluster, "agent", missing_team_name, ns, "TeamValid", "False", "TeamNotFound")
    prove_outcome(ctx, "Agent", missing_team_name,
                  conditions=(("TeamValid", "False", "TeamNotFound"),),
                  label="j78.team_valid.not_found")
    cluster.delete_agent(missing_team_name, ns)
    cluster.delete_kind("project", proj, ns)


# J78-07: Agent TemplateValid=True/Valid
def _case_template_valid(ctx, engine):
    ns = _ns(ctx)
    proj = "j78-proj-tpl-%s" % engine
    team = "j78-team-tpl-%s" % engine
    tpl = "j78-tpl-%s" % engine
    name = "j78-tpl-agent-%s" % engine
    cluster = ctx.env.cluster
    _ensure_project(cluster, proj, ns)
    _ensure_team(cluster, team, ns)

    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "AgentTemplate",
        "metadata": {"name": tpl, "namespace": ns},
        "spec": {"engine": "opencode", "workspaceDir": "/workspace"},
    })
    cluster.apply(_base_agent(name, ns, team, proj, spec={"templateRef": {"name": tpl}}))
    _wait_cond(cluster, "agent", name, ns, "TemplateValid", "True", "Valid")
    prove_outcome(ctx, "Agent", name,
                  conditions=(("TemplateValid", "True", "Valid"),),
                  label="j78.template_valid.valid")
    cluster.delete_agent(name, ns)
    cluster.delete_kind("agenttemplate", tpl, ns)
    cluster.delete_kind("team", team, ns)
    cluster.delete_kind("project", proj, ns)


# J78-10: AgentSession without spec.access gets NO AccessGranted condition
# (reconcileSessionAccess early-returns when access is disabled and there is no
# access finalizer or prior access status: agentsession_apply.go:110-114), while
# remaining a valid, ConfigValid session.
def _case_session_no_access(ctx, engine):
    ns = _ns(ctx)
    proj = "j78-proj-ag-%s" % engine
    team = "j78-team-ag-%s" % engine
    agent = "j78-ag-agent-%s" % engine
    sess = "j78-ag-%s" % engine
    cluster = ctx.env.cluster
    _ensure_project(cluster, proj, ns)
    _ensure_team(cluster, team, ns)
    cluster.apply(_base_agent(agent, ns, team, proj))

    cluster.apply(_base_session(sess, ns, agent, proj))
    _wait_cond(cluster, "agentsession", sess, ns, "ConfigValid", "True", "Valid")
    fresh = cluster.get("agentsession", sess, ns) or {}
    types = {c.get("type") for c in ((fresh.get("status") or {}).get("conditions") or [])}
    ctx.assert_not_in("j78.session.access.no_access.accessgranted", "AccessGranted", types,
                      "a session without spec.access must not carry an AccessGranted condition")
    prove_outcome(ctx, "AgentSession", sess,
                  conditions=(("ConfigValid", "True", "Valid"),),
                  label="j78.session.access.no_access")
    cluster.delete_kind("agentsession", sess, ns)
    cluster.delete_agent(agent, ns)
    cluster.delete_kind("team", team, ns)
    cluster.delete_kind("project", proj, ns)


# J78-11: AgentSession AgentReady (AgentNotFound, DoesNotHostSessions, HostsSessions)
# Uses separate AgentSession objects because spec.agentRef is immutable.
def _case_session_agent_ready_states(ctx, engine):
    ns = _ns(ctx)
    proj = "j78-proj-ar-%s" % engine
    team = "j78-team-ar-%s" % engine
    jobs_only = "j78-ar-jobs-%s" % engine
    host_agent = "j78-ar-host-%s" % engine
    s_miss = "j78-ar-miss-%s" % engine
    s_jobs = "j78-ar-jonly-%s" % engine
    s_host = "j78-ar-ok-%s" % engine
    cluster = ctx.env.cluster
    _ensure_project(cluster, proj, ns)
    _ensure_team(cluster, team, ns)

    cluster.apply(_base_session(s_miss, ns, "j78-missing-agent", proj))
    _wait_cond(cluster, "agentsession", s_miss, ns, "AgentReady", "False", "AgentNotFound")
    prove_outcome(ctx, "AgentSession", s_miss,
                  conditions=(("AgentReady", "False", "AgentNotFound"),),
                  label="j78.session.agent_ready.not_found")

    cluster.apply(_base_agent(jobs_only, ns, team, proj, spec={"hosts": ["jobs"]}))
    cluster.apply(_base_session(s_jobs, ns, jobs_only, proj))
    _wait_cond(cluster, "agentsession", s_jobs, ns, "AgentReady", "False", "DoesNotHostSessions")
    prove_outcome(ctx, "AgentSession", s_jobs,
                  conditions=(("AgentReady", "False", "DoesNotHostSessions"),),
                  label="j78.session.agent_ready.no_sessions")

    cluster.apply(_base_agent(host_agent, ns, team, proj, spec={"hosts": ["sessions"]}))
    cluster.apply(_base_session(s_host, ns, host_agent, proj))
    _wait_cond(cluster, "agentsession", s_host, ns, "AgentReady", "True", "HostsSessions")
    prove_outcome(ctx, "AgentSession", s_host,
                  conditions=(("AgentReady", "True", "HostsSessions"),),
                  label="j78.session.agent_ready.hosts")

    for s in (s_miss, s_jobs, s_host):
        cluster.delete_kind("agentsession", s, ns)
    cluster.delete_agent(jobs_only, ns)
    cluster.delete_agent(host_agent, ns)
    cluster.delete_kind("team", team, ns)
    cluster.delete_kind("project", proj, ns)


# J78-12: AgentSession ConfigValid (InvalidProject, ProjectNotFound, Valid)
# Uses separate AgentSession objects because spec.project is immutable.
def _case_session_config_valid_states(ctx, engine):
    ns = _ns(ctx)
    proj = "j78-proj-cv-%s" % engine
    team = "j78-team-cv-%s" % engine
    agent = "j78-cv-agent-%s" % engine
    s_inv = "j78-cv-inv-%s" % engine
    s_miss = "j78-cv-miss-%s" % engine
    s_ok = "j78-cv-ok-%s" % engine
    cluster = ctx.env.cluster
    _ensure_project(cluster, proj, ns)
    _ensure_team(cluster, team, ns)
    cluster.apply(_base_agent(agent, ns, team, proj, spec={
        "projects": [{"name": proj}, {"name": "ghost-proj"}],
    }))

    cluster.apply(_base_session(s_inv, ns, agent, "unattached-proj"))
    _wait_cond(cluster, "agentsession", s_inv, ns, "ConfigValid", "False", "InvalidProject")
    prove_outcome(ctx, "AgentSession", s_inv,
                  conditions=(("ConfigValid", "False", "InvalidProject"),),
                  label="j78.session.config.invalid_project")

    cluster.apply(_base_session(s_miss, ns, agent, "ghost-proj"))
    _wait_cond(cluster, "agentsession", s_miss, ns, "ConfigValid", "False", "ProjectNotFound")
    prove_outcome(ctx, "AgentSession", s_miss,
                  conditions=(("ConfigValid", "False", "ProjectNotFound"),),
                  label="j78.session.config.project_not_found")

    cluster.apply(_base_session(s_ok, ns, agent, proj))
    _wait_cond(cluster, "agentsession", s_ok, ns, "ConfigValid", "True", "Valid")
    prove_outcome(ctx, "AgentSession", s_ok,
                  conditions=(("ConfigValid", "True", "Valid"),),
                  label="j78.session.config.valid")

    for s in (s_inv, s_miss, s_ok):
        cluster.delete_kind("agentsession", s, ns)
    cluster.delete_agent(agent, ns)
    cluster.delete_kind("team", team, ns)
    cluster.delete_kind("project", proj, ns)


# J78-18: AgentSession Supervised=False/AgentSuspended
def _case_session_agent_suspended(ctx, engine):
    ns = _ns(ctx)
    proj = "j78-proj-sup-%s" % engine
    team = "j78-team-sup-%s" % engine
    a_susp = "j78-sup-susp-%s" % engine
    sess = "j78-sup-%s" % engine
    cluster = ctx.env.cluster
    _ensure_project(cluster, proj, ns)
    _ensure_team(cluster, team, ns)

    cluster.apply(_base_agent(a_susp, ns, team, proj, spec={"suspend": True}))
    cluster.apply(_base_session(sess, ns, a_susp, proj))
    _wait_cond(cluster, "agentsession", sess, ns, "Supervised", "False", "AgentSuspended")
    prove_outcome(ctx, "AgentSession", sess,
                  conditions=(("Supervised", "False", "AgentSuspended"),),
                  label="j78.session.sup.suspended")

    cluster.delete_kind("agentsession", sess, ns)
    cluster.delete_agent(a_susp, ns)
    cluster.delete_kind("team", team, ns)
    cluster.delete_kind("project", proj, ns)


# J78-19: AgentTemplate Ready=True/Valid
def _case_template_ready_valid(ctx, engine):
    ns = _ns(ctx)
    tpl = "j78-tpl-rdy-%s" % engine
    cluster = ctx.env.cluster
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "AgentTemplate",
        "metadata": {"name": tpl, "namespace": ns},
        "spec": {"engine": "opencode", "workspaceDir": "/workspace"},
    })
    _wait_cond(cluster, "agenttemplate", tpl, ns, "Ready", "True", "Valid")
    tpl_obj = cluster.get("agenttemplate", tpl, ns) or {}
    if ctx.env.mode == "real":
        ctx.assert_true("j78.template.observedGeneration",
                        ((tpl_obj.get("status") or {}).get("observedGeneration") or 0) > 0,
                        "status=%r" % (tpl_obj.get("status") or {}))
    prove_outcome(ctx, "AgentTemplate", tpl,
                  conditions=(("Ready", "True", "Valid"),),
                  label="j78.template.ready")
    cluster.delete_kind("agenttemplate", tpl, ns)


# J78-20: CronJob Ready=False/InvalidSchedule
def _case_cronjob_invalid_schedule(ctx, engine):
    ns = _ns(ctx)
    proj = "j78-proj-cj-%s" % engine
    cj_bad = "j78-cj-bad-%s" % engine
    cluster = ctx.env.cluster
    _ensure_project(cluster, proj, ns)

    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "CronJob",
        "metadata": {"name": cj_bad, "namespace": ns},
        "spec": {
            "schedule": "not a cron",
            "jobTemplate": {
                "spec": {"agentRef": {"name": "mock-agent"}, "project": proj, "model": "mock-model"},
            },
        },
    })
    _wait_cond(cluster, "cronjob", cj_bad, ns, "Ready", "False", "InvalidSchedule")
    prove_outcome(ctx, "CronJob", cj_bad,
                  conditions=(("Ready", "False", "InvalidSchedule"),),
                  label="j78.cronjob.invalid_schedule")
    cluster.delete_kind("cronjob", cj_bad, ns)
    cluster.delete_kind("project", proj, ns)


# J78-23: Job AgentAvailable & Ready (AgentNotFound, AgentDoesNotHostJobs)
# Uses separate Job objects because spec.agentRef is immutable.
def _case_job_agent_ready_states(ctx, engine):
    ns = _ns(ctx)
    proj = "j78-proj-jar-%s" % engine
    team = "j78-team-jar-%s" % engine
    sess_only = "j78-jar-sess-%s" % engine
    j_miss = "j78-jar-miss-%s" % engine
    j_sess = "j78-jar-sonly-%s" % engine
    cluster = ctx.env.cluster
    _ensure_project(cluster, proj, ns)
    _ensure_team(cluster, team, ns)

    cluster.apply(_base_job(j_miss, ns, "j78-no-such-agent", proj))
    # A job referencing a non-existent Agent fails at admission with Ready
    # False/AgentNotFound (job_controller.go:543-547 -> updateJobFailed:826).
    # The AgentAvailable condition is emitted only by syncWorkerJob for a
    # running job that lost its agent (job_sync.go:97-103, JobID != ""), so it
    # is NOT present on this admission-failure path.
    _wait_cond(cluster, "job", j_miss, ns, "Ready", "False", "AgentNotFound")
    prove_outcome(ctx, "Job", j_miss,
                  conditions=(
                      ("Ready", "False", "AgentNotFound"),
                  ),
                  label="j78.job.agent.not_found")

    cluster.apply(_base_agent(sess_only, ns, team, proj, spec={"hosts": ["sessions"]}))
    cluster.apply(_base_job(j_sess, ns, sess_only, proj))
    _wait_cond(cluster, "job", j_sess, ns, "Ready", "False", "AgentDoesNotHostJobs")
    # No AgentAvailable condition on this admission-failure path either (see
    # the comment above): the Agent fails the job up-front.
    prove_outcome(ctx, "Job", j_sess,
                  conditions=(
                      ("Ready", "False", "AgentDoesNotHostJobs"),
                  ),
                  label="j78.job.agent.no_jobs")

    cluster.delete_kind("job", j_miss, ns)
    cluster.delete_kind("job", j_sess, ns)
    cluster.delete_agent(sess_only, ns)
    cluster.delete_kind("team", team, ns)
    cluster.delete_kind("project", proj, ns)


# J78-24: Job Queued=True/AgentSuspended
def _case_job_queued_suspended(ctx, engine):
    ns = _ns(ctx)
    proj = "j78-proj-jq-%s" % engine
    team = "j78-team-jq-%s" % engine
    a_susp = "j78-jq-sus-%s" % engine
    job = "j78-jq-%s" % engine
    cluster = ctx.env.cluster
    _ensure_project(cluster, proj, ns)
    _ensure_team(cluster, team, ns)

    cluster.apply(_base_agent(a_susp, ns, team, proj, spec={"suspend": True}))
    cluster.apply(_base_job(job, ns, a_susp, proj))
    _wait_cond(cluster, "job", job, ns, "Queued", "True", "AgentSuspended")
    prove_outcome(ctx, "Job", job,
                  conditions=(("Queued", "True", "AgentSuspended"),),
                  label="j78.job.queued.suspended")

    cluster.delete_kind("job", job, ns)
    cluster.delete_agent(a_susp, ns)
    cluster.delete_kind("team", team, ns)
    cluster.delete_kind("project", proj, ns)


# J78-29: Team A2AReady (Disabled, Enabled), MembersReady=False/NoAgents, Ready=False/NoAgents
def _case_team_condition_states(ctx, engine):
    ns = _ns(ctx)
    team = "j78-tm-%s" % engine
    cluster = ctx.env.cluster

    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Team",
        "metadata": {"name": team, "namespace": ns},
        "spec": {"displayName": "TM", "a2a": {"enabled": False}},
    })
    _wait_cond(cluster, "team", team, ns, "A2AReady", "False", "Disabled")
    _wait_cond(cluster, "team", team, ns, "MembersReady", "False", "NoAgents")
    _wait_cond(cluster, "team", team, ns, "Ready", "False", "NoAgents")
    prove_outcome(ctx, "Team", team,
                  conditions=(
                      ("A2AReady", "False", "Disabled"),
                      ("MembersReady", "False", "NoAgents"),
                      ("Ready", "False", "NoAgents"),
                  ),
                  label="j78.team.empty_disabled")

    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Team",
        "metadata": {"name": team, "namespace": ns},
        "spec": {"displayName": "TM", "a2a": {"enabled": True}},
    })
    _wait_cond(cluster, "team", team, ns, "A2AReady", "True", "Enabled")
    prove_outcome(ctx, "Team", team,
                  conditions=(("A2AReady", "True", "Enabled"),),
                  label="j78.team.enabled")

    cluster.delete_kind("team", team, ns)


# J78-30: Team Valid=False/NoAgents, Valid=True/Valid, Ready=True/Ready
# (team_controller.go:153-225)
def _case_team_valid_and_ready(ctx, engine):
    ns = _ns(ctx)
    proj = "j78-proj-tvr-%s" % engine
    team = "j78-tm-vr-%s" % engine
    agent = "j78-tm-vr-agent-%s" % engine
    cluster = ctx.env.cluster
    _ensure_project(cluster, proj, ns)

    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Team",
        "metadata": {"name": team, "namespace": ns},
        "spec": {"displayName": "Valid Ready Team"},
    })
    _wait_cond(cluster, "team", team, ns, "Valid", "False", "NoAgents")
    prove_outcome(ctx, "Team", team,
                  conditions=(("Valid", "False", "NoAgents"),),
                  label="j78.team.valid_no_agents")

    cluster.create_agent(agent, ns, {
        "engine": engine,
        "workspaceDir": "/workspace",
        "projects": [{"name": proj}],
        "teamRef": {"name": team},
    })
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Team",
        "metadata": {"name": team, "namespace": ns},
        "spec": {"displayName": "Valid Ready Team"},
    })
    _wait_cond(cluster, "team", team, ns, "Valid", "True", "Valid")
    _wait_cond(cluster, "team", team, ns, "Ready", "True", "Ready")
    prove_outcome(ctx, "Team", team,
                  conditions=(
                      ("Valid", "True", "Valid"),
                      ("Ready", "True", "Ready"),
                  ),
                  label="j78.team.valid_ready")

    cluster.delete_agent(agent, ns)
    cluster.delete_kind("team", team, ns)
    cluster.delete_kind("project", proj, ns)


CASES = [
    CaseSpec(
        case_id="J78-03",
        title="Agent ServerReady=False/Suspended and Suspended=False/Active",
        journey="J78",
        description="Proves ServerReady=False/Suspended when suspended and Suspended=False/Active when resumed.",
        run=_case_suspended_and_active,
        engines=ENGINES,
    ),
    CaseSpec(
        case_id="J78-04",
        title="Agent StandbyConfigWarning=True/IdleTimeoutTooShort",
        journey="J78",
        description="Proves StandbyConfigWarning=True/IdleTimeoutTooShort when idleTimeout < 2m.",
        run=_case_standby_idle_timeout_too_short,
        engines=ENGINES,
    ),
    CaseSpec(
        case_id="J78-06",
        title="Agent TeamValid=False/TeamNotFound when referenced Team is missing",
        journey="J78",
        description="Proves TeamValid=False/TeamNotFound.",
        run=_case_team_valid_not_found,
        engines=ENGINES,
    ),
    CaseSpec(
        case_id="J78-07",
        title="Agent TemplateValid=True/Valid when templateRef exists",
        journey="J78",
        description="Proves TemplateValid=True/Valid.",
        run=_case_template_valid,
        engines=ENGINES,
    ),
    CaseSpec(
        case_id="J78-10",
        title="AgentSession without spec.access stays valid with no AccessGranted condition",
        journey="J78",
        description="Proves a session without spec.access stays ConfigValid=True/Valid with no AccessGranted condition (reconcileSessionAccess early-returns: agentsession_apply.go:110-114).",
        run=_case_session_no_access,
        engines=ENGINES,
    ),
    CaseSpec(
        case_id="J78-11",
        title="AgentSession AgentReady covers AgentNotFound, DoesNotHostSessions, HostsSessions",
        journey="J78",
        description="Proves all three AgentReady condition states on separate AgentSessions.",
        run=_case_session_agent_ready_states,
        engines=ENGINES,
    ),
    CaseSpec(
        case_id="J78-12",
        title="AgentSession ConfigValid covers InvalidProject, ProjectNotFound, Valid",
        journey="J78",
        description="Proves ConfigValid error and valid states on separate AgentSessions.",
        run=_case_session_config_valid_states,
        engines=ENGINES,
    ),
    CaseSpec(
        case_id="J78-18",
        title="AgentSession Supervised=False/AgentSuspended when host Agent is suspended",
        journey="J78",
        description="Proves Supervised=False/AgentSuspended on AgentSession.",
        run=_case_session_agent_suspended,
        engines=ENGINES,
    ),
    CaseSpec(
        case_id="J78-19",
        title="AgentTemplate Ready=True/Valid when created",
        journey="J78",
        description="Proves AgentTemplate Ready=True/Valid.",
        run=_case_template_ready_valid,
        engines=ENGINES,
    ),
    CaseSpec(
        case_id="J78-20",
        title="CronJob Ready=False/InvalidSchedule on malformed schedule",
        journey="J78",
        description="Proves CronJob Ready=False/InvalidSchedule.",
        run=_case_cronjob_invalid_schedule,
        engines=ENGINES,
    ),
    CaseSpec(
        case_id="J78-23",
        title="Job Ready covers missing and session-only Agents",
        journey="J78",
        description="Proves Ready=False/AgentNotFound (missing Agent) and Ready=False/AgentDoesNotHostJobs (session-only Agent) on separate Jobs. No AgentAvailable condition is emitted on the admission-failure path (job_sync.go:97-103 only runs for a Job with a JobID).",
        run=_case_job_agent_ready_states,
        engines=ENGINES,
    ),
    CaseSpec(
        case_id="J78-24",
        title="Job Queued=True/AgentSuspended when host Agent is suspended",
        journey="J78",
        description="Proves Job Queued=True/AgentSuspended.",
        run=_case_job_queued_suspended,
        engines=ENGINES,
    ),
    CaseSpec(
        case_id="J78-29",
        title="Team A2AReady, MembersReady=False/NoAgents, Ready=False/NoAgents",
        journey="J78",
        description="Proves Team A2AReady Disabled/Enabled and NoAgents states.",
        run=_case_team_condition_states,
        engines=ENGINES,
    ),
    CaseSpec(
        case_id="J78-30",
        title="Team Valid=False/NoAgents, Valid=True/Valid, Ready=True/Ready",
        journey="J78",
        description="Proves Team Valid and Ready transitions when a real Agent joins.",
        run=_case_team_valid_and_ready,
        engines=ENGINES,
    ),
]
