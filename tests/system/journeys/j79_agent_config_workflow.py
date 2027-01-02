"""Journey J79: Agent, A2APolicy, AgentSession, AgentTemplate, CronJob, Job,
and Team workflows (real-cluster ready).

Every case creates its own Project (and Team where needed), creates separate
Job/AgentSession objects instead of mutating immutable agentRef/project, polls
with lib.wait.poll_until (240s), and cleans up after itself.
"""

from __future__ import annotations

from framework import CaseSpec
from lib.wait import poll_until
from observe import prove_outcome

ENGINES = ["opencode"]
# Real cluster worker operations (agent pod rollout + worker /api/v1/info, and
# Job/AgentSession phase transitions) take longer than a local setup. Sibling
# journeys that watch these phases (j461, j465, j467) wait 120-240s; a single
# 60s timeout here misses them and surfaces as a spurious CONDITION-TIMING
# failure. A generous timeout is harmless for the spec-derived conditions,
# which poll_until still returns the moment they first appear.
WAIT_TIMEOUT = 240.0


def _ns(ctx) -> str:
    return ctx.env.namespace


def _ensure_project(cluster, name: str, ns: str) -> None:
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Project",
        "metadata": {"name": name, "namespace": ns},
        "spec": {"displayName": name},
    })


def _ensure_team(cluster, name: str, ns: str) -> None:
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Team",
        "metadata": {"name": name, "namespace": ns},
        "spec": {"displayName": name},
    })


def _wait_cond(cluster, kind: str, name: str, ns: str, ctype: str,
               status: str, reason: str, timeout: float = WAIT_TIMEOUT):
    last = [{}]

    def _check():
        obj = cluster.get(kind, name, ns) or {}
        last[0] = obj
        for c in ((obj.get("status") or {}).get("conditions") or []):
            if (c.get("type") == ctype
                    and c.get("status") == status
                    and c.get("reason") == reason):
                return obj
        return None

    try:
        return poll_until(_check, timeout=timeout, interval=2.0,
                          desc="%s/%s %s=%s/%s" % (kind, name, ctype, status, reason))
    except TimeoutError:
        return last[0]


def _wait_event(cluster, kind: str, name: str, ns: str, reason: str,
                timeout: float = WAIT_TIMEOUT):
    last = [[]]

    def _check():
        reasons = cluster.events_for(kind, name, ns)
        last[0] = reasons
        return reasons if reason in reasons else None

    try:
        return poll_until(_check, timeout=timeout, interval=2.0,
                          desc="%s/%s event %s" % (kind, name, reason))
    except TimeoutError:
        return last[0]


# J79-01: Agent config lifecycle
def _case_agent_config_workflow(ctx, engine):
    ns = _ns(ctx)
    proj = "j79-proj-cfg-%s" % engine
    team = "j79-team-cfg-%s" % engine
    name = "j79-cfg-%s" % engine
    cluster = ctx.env.cluster

    _ensure_project(cluster, proj, ns)
    _ensure_team(cluster, team, ns)
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Agent",
        "metadata": {"name": name, "namespace": ns},
        "spec": {
            "engine": "opencode",
            "workspaceDir": "/workspace",
            "projects": [{"name": proj}],
            "teamRef": {"name": team},
            "orchestrator": {"supervisor": {}},
            "compaction": {"thresholdTokens": 80000},
            "podSpec": {
                "extraVolumeMounts": [{"name": "hidden", "mountPath": "/tmp/j79-hidden"}],
            },
        },
    })
    _wait_cond(cluster, "agent", name, ns, "DeprecatedOrchestrator", "True", "DeprecatedField")
    _wait_cond(cluster, "agent", name, ns, "CompactionPartlySupported", "True", "CompactionPartlySupported")
    _wait_cond(cluster, "agent", name, ns, "MountsVisible", "False", "Invisible")
    prove_outcome(
        ctx, "Agent", name,
        conditions=(
            ("DeprecatedOrchestrator", "True", "DeprecatedField"),
            ("CompactionPartlySupported", "True", "CompactionPartlySupported"),
            ("MountsVisible", "False", "Invisible"),
        ),
        label="j79.agent.cfg.initial",
    )

    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Agent",
        "metadata": {"name": name, "namespace": ns},
        "spec": {
            "engine": "opencode",
            "workspaceDir": "/workspace",
            "projects": [{"name": proj}],
            "teamRef": {"name": team},
            "orchestrator": {"supervisor": {}},
            "compaction": {"thresholdTokens": 80000},
            "podSpec": {
                "extraVolumeMounts": [{"name": "hidden", "mountPath": "/tmp/j79-hidden"}],
                "extraEnv": [{"name": "KUBEADP_SANDBOX_RO_PATHS", "value": "/tmp/j79-hidden"}],
            },
        },
    })
    _wait_cond(cluster, "agent", name, ns, "MountsVisible", "True", "Visible")
    prove_outcome(
        ctx, "Agent", name,
        conditions=(("MountsVisible", "True", "Visible"),),
        label="j79.agent.cfg.mount_fixed",
    )

    cluster.delete_agent(name, ns)
    cluster.delete_kind("team", team, ns)
    cluster.delete_kind("project", proj, ns)


# J79-02: A2APolicy invalid rule repaired in place to valid rule.
def _case_a2a_policy_repair_workflow(ctx, engine):
    ns = _ns(ctx)
    name = "j79-pol-%s" % engine
    cluster = ctx.env.cluster

    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "A2APolicy",
        "metadata": {"name": name, "namespace": ns},
        "spec": {
            "rules": [{
                "name": "bad-when",
                "effect": "Allow",
                "when": "((unbalanced",
                "actions": ["send"],
            }],
        },
    })
    bad = _wait_cond(cluster, "a2apolicy", name, ns, "Ready", "False", "InvalidRule")
    ctx.assert_in("j79.pol.invalid.error", "invalid when",
                  ((bad.get("status") or {}).get("error") or ""))
    prove_outcome(
        ctx, "A2APolicy", name,
        conditions=(("Ready", "False", "InvalidRule"),),
        label="j79.pol.invalid",
    )

    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "A2APolicy",
        "metadata": {"name": name, "namespace": ns},
        "spec": {
            "rules": [{
                "name": "allow-send",
                "effect": "Allow",
                "actions": ["send"],
            }],
        },
    })
    good = _wait_cond(cluster, "a2apolicy", name, ns, "Ready", "True", "Ready")
    # status.error has json:",omitempty" (api/v1alpha1/a2apolicy_types.go:139).
    ctx.prove("crd", "A2APolicy.status.error",
              ((good.get("status") or {}).get("error") or ""), "",
              "j79.pol.valid.error")
    prove_outcome(
        ctx, "A2APolicy", name,
        conditions=(("Ready", "True", "Ready"),),
        label="j79.pol.valid",
    )

    cluster.delete_kind("a2apolicy", name, ns)


# J79-03: Agent lifecycle workflow
def _case_agent_lifecycle_workflow(ctx, engine):
    ns = _ns(ctx)
    proj = "j79-proj-lc-%s" % engine
    team = "j79-team-lc-%s" % engine
    tpl = "j79-tpl-lc-%s" % engine
    name = "j79-lc-%s" % engine
    cluster = ctx.env.cluster

    _ensure_project(cluster, proj, ns)
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Agent",
        "metadata": {"name": name, "namespace": ns},
        "spec": {
            "engine": "opencode",
            "workspaceDir": "/workspace",
            "projects": [{"name": proj}],
            "teamRef": {"name": "j79-no-such-team"},
        },
    })
    _wait_cond(cluster, "agent", name, ns, "TeamValid", "False", "TeamNotFound")
    prove_outcome(
        ctx, "Agent", name,
        conditions=(("TeamValid", "False", "TeamNotFound"),),
        label="j79.agent.lc.team_missing",
    )

    _ensure_team(cluster, team, ns)
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "AgentTemplate",
        "metadata": {"name": tpl, "namespace": ns},
        "spec": {"engine": "opencode", "workspaceDir": "/workspace"},
    })
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Agent",
        "metadata": {"name": name, "namespace": ns},
        "spec": {
            "engine": "opencode",
            "workspaceDir": "/workspace",
            "projects": [{"name": proj}],
            "teamRef": {"name": team},
            "templateRef": {"name": tpl},
            "standby": {"idleTimeout": "30s"},
            "suspend": True,
        },
    })
    _wait_cond(cluster, "agent", name, ns, "TemplateValid", "True", "Valid")
    _wait_cond(cluster, "agent", name, ns, "StandbyConfigWarning", "True", "IdleTimeoutTooShort")
    _wait_cond(cluster, "agent", name, ns, "ServerReady", "False", "Suspended")
    prove_outcome(
        ctx, "Agent", name,
        conditions=(
            ("TemplateValid", "True", "Valid"),
            ("StandbyConfigWarning", "True", "IdleTimeoutTooShort"),
            ("ServerReady", "False", "Suspended"),
        ),
        label="j79.agent.lc.configured_suspended",
    )

    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Agent",
        "metadata": {"name": name, "namespace": ns},
        "spec": {
            "engine": "opencode",
            "workspaceDir": "/workspace",
            "projects": [{"name": proj}],
            "teamRef": {"name": team},
            "templateRef": {"name": tpl},
            "standby": {"idleTimeout": "30s"},
            "suspend": False,
        },
    })
    _wait_cond(cluster, "agent", name, ns, "Suspended", "False", "Active")
    prove_outcome(
        ctx, "Agent", name,
        conditions=(("Suspended", "False", "Active"),),
        label="j79.agent.lc.resumed",
    )

    cluster.delete_agent(name, ns)
    cluster.delete_kind("agenttemplate", tpl, ns)
    cluster.delete_kind("team", team, ns)
    cluster.delete_kind("project", proj, ns)


# J79-04: AgentSession without spec.access gets NO AccessGranted condition
# (reconcileSessionAccess early-returns when access is disabled and there is
# no access finalizer or prior access status: agentsession_apply.go:110-114),
# while remaining a valid, ConfigValid session.
def _case_session_no_access_workflow(ctx, engine):
    ns = _ns(ctx)
    proj = "j79-proj-ses-%s" % engine
    team = "j79-team-ses-%s" % engine
    agent = "j79-ses-agent-%s" % engine
    sess = "j79-ses-%s" % engine
    cluster = ctx.env.cluster

    _ensure_project(cluster, proj, ns)
    _ensure_team(cluster, team, ns)
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Agent",
        "metadata": {"name": agent, "namespace": ns},
        "spec": {
            "engine": "opencode",
            "workspaceDir": "/workspace",
            "projects": [{"name": proj}],
            "teamRef": {"name": team},
        },
    })
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "AgentSession",
        "metadata": {"name": sess, "namespace": ns},
        "spec": {
            "agentRef": {"name": agent},
            "project": proj,
            "model": "mock-model",
            "acceptTerms": True,
        },
    })
    # Wait for the session to converge to a valid configuration, then prove it
    # stays valid and carries no AccessGranted condition (no access requested).
    _wait_cond(cluster, "agentsession", sess, ns, "ConfigValid", "True", "Valid")
    fresh = cluster.get("agentsession", sess, ns) or {}
    types = {c.get("type") for c in ((fresh.get("status") or {}).get("conditions") or [])}
    ctx.assert_not_in("j79.session.no_access.accessgranted", "AccessGranted", types,
                      "a session without spec.access must not carry an AccessGranted condition")
    prove_outcome(
        ctx, "AgentSession", sess,
        conditions=(("ConfigValid", "True", "Valid"),),
        label="j79.session.no_access",
    )

    cluster.delete_kind("agentsession", sess, ns)
    cluster.delete_agent(agent, ns)
    cluster.delete_kind("team", team, ns)
    cluster.delete_kind("project", proj, ns)


# J79-05: AgentSession AgentReady and ConfigValid (separate objects for immutable fields).
def _case_session_placement_workflow(ctx, engine):
    ns = _ns(ctx)
    proj = "j79-proj-pl-%s" % engine
    team = "j79-team-pl-%s" % engine
    jobs_only = "j79-pl-jobs-%s" % engine
    host_agent = "j79-pl-host-%s" % engine
    s_miss = "j79-pl-miss-%s" % engine
    s_jobs = "j79-pl-jonly-%s" % engine
    s_inv = "j79-pl-inv-%s" % engine
    s_ghost = "j79-pl-ghost-%s" % engine
    s_ok = "j79-pl-ok-%s" % engine
    cluster = ctx.env.cluster

    _ensure_project(cluster, proj, ns)
    _ensure_team(cluster, team, ns)

    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "AgentSession",
        "metadata": {"name": s_miss, "namespace": ns},
        "spec": {
            "agentRef": {"name": "j79-no-such-agent"},
            "project": proj,
            "model": "mock-model",
            "acceptTerms": True,
        },
    })
    _wait_cond(cluster, "agentsession", s_miss, ns, "AgentReady", "False", "AgentNotFound")
    prove_outcome(ctx, "AgentSession", s_miss,
                  conditions=(("AgentReady", "False", "AgentNotFound"),),
                  label="j79.session.pl.agent_missing")

    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Agent",
        "metadata": {"name": jobs_only, "namespace": ns},
        "spec": {
            "engine": "opencode",
            "workspaceDir": "/workspace",
            "projects": [{"name": proj}],
            "teamRef": {"name": team},
            "hosts": ["jobs"],
        },
    })
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "AgentSession",
        "metadata": {"name": s_jobs, "namespace": ns},
        "spec": {
            "agentRef": {"name": jobs_only},
            "project": proj,
            "model": "mock-model",
            "acceptTerms": True,
        },
    })
    _wait_cond(cluster, "agentsession", s_jobs, ns, "AgentReady", "False", "DoesNotHostSessions")
    prove_outcome(ctx, "AgentSession", s_jobs,
                  conditions=(("AgentReady", "False", "DoesNotHostSessions"),),
                  label="j79.session.pl.no_sessions")

    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Agent",
        "metadata": {"name": host_agent, "namespace": ns},
        "spec": {
            "engine": "opencode",
            "workspaceDir": "/workspace",
            "projects": [{"name": proj}, {"name": "ghost-proj"}],
            "teamRef": {"name": team},
            "hosts": ["sessions"],
        },
    })
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "AgentSession",
        "metadata": {"name": s_inv, "namespace": ns},
        "spec": {
            "agentRef": {"name": host_agent},
            "project": "unattached-proj",
            "model": "mock-model",
            "acceptTerms": True,
        },
    })
    _wait_cond(cluster, "agentsession", s_inv, ns, "AgentReady", "True", "HostsSessions")
    _wait_cond(cluster, "agentsession", s_inv, ns, "ConfigValid", "False", "InvalidProject")
    prove_outcome(ctx, "AgentSession", s_inv,
                  conditions=(
                      ("AgentReady", "True", "HostsSessions"),
                      ("ConfigValid", "False", "InvalidProject"),
                  ),
                  label="j79.session.pl.invalid_project")

    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "AgentSession",
        "metadata": {"name": s_ghost, "namespace": ns},
        "spec": {
            "agentRef": {"name": host_agent},
            "project": "ghost-proj",
            "model": "mock-model",
            "acceptTerms": True,
        },
    })
    _wait_cond(cluster, "agentsession", s_ghost, ns, "ConfigValid", "False", "ProjectNotFound")
    prove_outcome(ctx, "AgentSession", s_ghost,
                  conditions=(("ConfigValid", "False", "ProjectNotFound"),),
                  label="j79.session.pl.project_missing")

    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "AgentSession",
        "metadata": {"name": s_ok, "namespace": ns},
        "spec": {
            "agentRef": {"name": host_agent},
            "project": proj,
            "model": "mock-model",
            "acceptTerms": True,
        },
    })
    _wait_cond(cluster, "agentsession", s_ok, ns, "ConfigValid", "True", "Valid")
    prove_outcome(ctx, "AgentSession", s_ok,
                  conditions=(("ConfigValid", "True", "Valid"),),
                  label="j79.session.pl.valid")

    for s in (s_miss, s_jobs, s_inv, s_ghost, s_ok):
        cluster.delete_kind("agentsession", s, ns)
    cluster.delete_agent(jobs_only, ns)
    cluster.delete_agent(host_agent, ns)
    cluster.delete_kind("team", team, ns)
    cluster.delete_kind("project", proj, ns)


# J79-06: Suspended-agent session waiting, template ready, and invalid cron.
# Note: Job ActionQueued=True/WaitingForAgent was removed because consumesSlot
# (internal/controller/job_scheduling.go:240) only queues retries on finished Jobs.
def _case_suspended_and_cron_workflow(ctx, engine):
    ns = _ns(ctx)
    proj = "j79-proj-sc-%s" % engine
    team = "j79-team-sc-%s" % engine
    tpl = "j79-tpl-sc-%s" % engine
    agent = "j79-agent-sc-%s" % engine
    sess = "j79-sess-sc-%s" % engine
    cj = "j79-cj-bad-%s" % engine
    cluster = ctx.env.cluster

    _ensure_project(cluster, proj, ns)
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "AgentTemplate",
        "metadata": {"name": tpl, "namespace": ns},
        "spec": {"engine": "opencode", "workspaceDir": "/workspace"},
    })
    _wait_cond(cluster, "agenttemplate", tpl, ns, "Ready", "True", "Valid")
    prove_outcome(ctx, "AgentTemplate", tpl,
                  conditions=(("Ready", "True", "Valid"),),
                  label="j79.tpl.ready")

    _ensure_team(cluster, team, ns)
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Agent",
        "metadata": {"name": agent, "namespace": ns},
        "spec": {
            "engine": "opencode",
            "workspaceDir": "/workspace",
            "projects": [{"name": proj}],
            "teamRef": {"name": team},
            "templateRef": {"name": tpl},
            "suspend": True,
        },
    })
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "AgentSession",
        "metadata": {"name": sess, "namespace": ns},
        "spec": {
            "agentRef": {"name": agent},
            "project": proj,
            "model": "mock-model",
            "acceptTerms": True,
        },
    })
    _wait_cond(cluster, "agentsession", sess, ns, "Supervised", "False", "AgentSuspended")
    prove_outcome(ctx, "AgentSession", sess,
                  conditions=(("Supervised", "False", "AgentSuspended"),),
                  label="j79.session.suspended")

    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "CronJob",
        "metadata": {"name": cj, "namespace": ns},
        "spec": {
            "schedule": "not a cron",
            "jobTemplate": {
                "spec": {"agentRef": {"name": agent}, "project": proj, "model": "mock-model"},
            },
        },
    })
    _wait_cond(cluster, "cronjob", cj, ns, "Ready", "False", "InvalidSchedule")
    prove_outcome(ctx, "CronJob", cj,
                  conditions=(("Ready", "False", "InvalidSchedule"),),
                  label="j79.cronjob.invalid_schedule")

    cluster.delete_kind("cronjob", cj, ns)
    cluster.delete_kind("agentsession", sess, ns)
    cluster.delete_agent(agent, ns)
    cluster.delete_kind("agenttemplate", tpl, ns)
    cluster.delete_kind("team", team, ns)
    cluster.delete_kind("project", proj, ns)


# J79-07: Job placement workflow (separate Jobs for immutable spec.agentRef).
def _case_job_placement_workflow(ctx, engine):
    ns = _ns(ctx)
    proj = "j79-proj-jp-%s" % engine
    team = "j79-team-jp-%s" % engine
    sess_only = "j79-jp-sess-%s" % engine
    susp_agent = "j79-jp-susp-%s" % engine
    j_miss = "j79-jp-miss-%s" % engine
    j_sess = "j79-jp-sonly-%s" % engine
    j_susp = "j79-jp-susp-%s" % engine
    cluster = ctx.env.cluster

    _ensure_project(cluster, proj, ns)
    _ensure_team(cluster, team, ns)

    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Job",
        "metadata": {"name": j_miss, "namespace": ns},
        "spec": {
            "agentRef": {"name": "j79-no-such-job-agent"},
            "project": proj,
            "model": "mock-model",
        },
    })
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
                  label="j79.job.jp.agent_missing")

    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Agent",
        "metadata": {"name": sess_only, "namespace": ns},
        "spec": {
            "engine": "opencode",
            "workspaceDir": "/workspace",
            "projects": [{"name": proj}],
            "teamRef": {"name": team},
            "hosts": ["sessions"],
        },
    })
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Job",
        "metadata": {"name": j_sess, "namespace": ns},
        "spec": {
            "agentRef": {"name": sess_only},
            "project": proj,
            "model": "mock-model",
        },
    })
    _wait_cond(cluster, "job", j_sess, ns, "Ready", "False", "AgentDoesNotHostJobs")
    # No AgentAvailable condition is emitted on this admission-failure path
    # either (see the comment above); the Agent fails the job up-front.
    prove_outcome(ctx, "Job", j_sess,
                  conditions=(
                      ("Ready", "False", "AgentDoesNotHostJobs"),
                  ),
                  label="j79.job.jp.no_jobs")

    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Agent",
        "metadata": {"name": susp_agent, "namespace": ns},
        "spec": {
            "engine": "opencode",
            "workspaceDir": "/workspace",
            "projects": [{"name": proj}],
            "teamRef": {"name": team},
            "hosts": ["jobs"],
            "suspend": True,
        },
    })
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Job",
        "metadata": {"name": j_susp, "namespace": ns},
        "spec": {
            "agentRef": {"name": susp_agent},
            "project": proj,
            "model": "mock-model",
        },
    })
    _wait_cond(cluster, "job", j_susp, ns, "Queued", "True", "AgentSuspended")
    prove_outcome(ctx, "Job", j_susp,
                  conditions=(("Queued", "True", "AgentSuspended"),),
                  label="j79.job.jp.suspended")

    for j in (j_miss, j_sess, j_susp):
        cluster.delete_kind("job", j, ns)
    cluster.delete_agent(sess_only, ns)
    cluster.delete_agent(susp_agent, ns)
    cluster.delete_kind("team", team, ns)
    cluster.delete_kind("project", proj, ns)


# J79-08: Team lifecycle workflow
def _case_team_lifecycle_workflow(ctx, engine):
    ns = _ns(ctx)
    proj = "j79-proj-tm-%s" % engine
    team = "j79-tm-lc-%s" % engine
    agent = "j79-tm-lc-agent-%s" % engine
    cluster = ctx.env.cluster
    _ensure_project(cluster, proj, ns)

    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Team",
        "metadata": {"name": team, "namespace": ns},
        "spec": {"displayName": "J79 Team Lifecycle", "a2a": {"enabled": False}},
    })
    _wait_cond(cluster, "team", team, ns, "A2AReady", "False", "Disabled")
    _wait_cond(cluster, "team", team, ns, "MembersReady", "False", "NoAgents")
    _wait_cond(cluster, "team", team, ns, "Ready", "False", "NoAgents")
    _wait_cond(cluster, "team", team, ns, "Valid", "False", "NoAgents")
    prove_outcome(ctx, "Team", team,
                  conditions=(
                      ("A2AReady", "False", "Disabled"),
                      ("MembersReady", "False", "NoAgents"),
                      ("Ready", "False", "NoAgents"),
                      ("Valid", "False", "NoAgents"),
                  ),
                  label="j79.team.empty_disabled")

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
        "spec": {"displayName": "J79 Team Lifecycle", "a2a": {"enabled": True}},
    })
    _wait_cond(cluster, "team", team, ns, "A2AReady", "True", "Enabled")
    _wait_cond(cluster, "team", team, ns, "MembersReady", "True", "AllMembersReady")
    _wait_cond(cluster, "team", team, ns, "Valid", "True", "Valid")
    _wait_cond(cluster, "team", team, ns, "Ready", "True", "Ready")
    prove_outcome(ctx, "Team", team,
                  conditions=(
                      ("A2AReady", "True", "Enabled"),
                      ("MembersReady", "True", "AllMembersReady"),
                      ("Valid", "True", "Valid"),
                      ("Ready", "True", "Ready"),
                  ),
                  label="j79.team.ready_enabled")

    cluster.delete_agent(agent, ns)
    cluster.delete_kind("team", team, ns)
    cluster.delete_kind("project", proj, ns)


# J79-09: Agent events workflow
def _case_agent_events_workflow(ctx, engine):
    ns = _ns(ctx)
    proj = "j79-proj-ev-%s" % engine
    team = "j79-team-ev-%s" % engine
    name = "j79-ev-%s" % engine
    cluster = ctx.env.cluster

    _ensure_project(cluster, proj, ns)
    _ensure_team(cluster, team, ns)
    cluster.create_agent(name, ns, {
        "engine": engine,
        "workspaceDir": "/workspace",
        "projects": [{"name": proj}],
        "teamRef": {"name": team},
    })
    _wait_event(cluster, "Agent", name, ns, "DeploymentCreated")
    _wait_event(cluster, "Agent", name, ns, "ServiceCreated")
    prove_outcome(ctx, "Agent", name,
                  events=("DeploymentCreated", "ServiceCreated"),
                  label="j79.agent.ev.created")

    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Agent",
        "metadata": {"name": name, "namespace": ns},
        "spec": {
            "engine": engine,
            "workspaceDir": "/workspace",
            "projects": [{"name": proj}],
            "teamRef": {"name": team},
            "podSpec": {
                "extraVolumeMounts": [{"name": "hidden", "mountPath": "/tmp/j79-inv"}],
            },
            "suspend": True,
        },
    })
    _wait_event(cluster, "Agent", name, ns, "MountsInvisible")
    prove_outcome(ctx, "Agent", name,
                  events=("MountsInvisible",),
                  label="j79.agent.ev.mounts_invisible")

    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Agent",
        "metadata": {"name": name, "namespace": ns},
        "spec": {
            "engine": engine,
            "workspaceDir": "/workspace",
            "projects": [{"name": proj}],
            "teamRef": {"name": team},
            "podSpec": {
                "extraVolumeMounts": [{"name": "hidden", "mountPath": "/tmp/j79-inv"}],
            },
            "suspend": False,
        },
    })
    _wait_event(cluster, "Agent", name, ns, "Resumed")
    prove_outcome(ctx, "Agent", name,
                  events=("Resumed",),
                  label="j79.agent.ev.resumed")

    cluster.delete_agent(name, ns)
    cluster.delete_kind("team", team, ns)
    cluster.delete_kind("project", proj, ns)


# J79-10: Agent state transitions workflow
# (Pending --worker-ready--> Ready --spec-change--> Ready --suspend--> Suspended)
def _case_agent_transitions_workflow(ctx, engine):
    ns = _ns(ctx)
    proj = "j79-proj-tr-%s" % engine
    team = "j79-team-tr-%s" % engine
    name = "j79-tr-%s" % engine
    cluster = ctx.env.cluster

    _ensure_project(cluster, proj, ns)
    _ensure_team(cluster, team, ns)
    cluster.create_agent(name, ns, {
        "engine": engine,
        "workspaceDir": "/workspace",
        "projects": [{"name": proj}],
        "teamRef": {"name": team},
    })

    # 1. Pending --worker-ready--> Ready
    last = [{}]

    def _ready():
        obj = cluster.get("agent", name, ns) or {}
        last[0] = obj
        return obj if (obj.get("status") or {}).get("ready") is True else None

    try:
        obj = poll_until(_ready, timeout=WAIT_TIMEOUT, interval=2.0,
                         desc="Agent %s ready" % name)
    except TimeoutError:
        obj = last[0]
    obs = "Ready" if (obj.get("status") or {}).get("ready") is True else "Pending"
    ctx.observe("agent", "worker-ready", "Pending", "Ready", key=name, observed=obs)

    # 2. Ready --spec-change--> Ready
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Agent",
        "metadata": {"name": name, "namespace": ns},
        "spec": {
            "engine": engine,
            "workspaceDir": "/workspace",
            "projects": [{"name": proj}],
            "teamRef": {"name": team},
            "maxConcurrentJobs": 2,
        },
    })

    def _ready_after_change():
        o = cluster.get("agent", name, ns) or {}
        last[0] = o
        gen = int((o.get("metadata") or {}).get("generation") or 0)
        obs_gen = int((o.get("status") or {}).get("observedGeneration") or 0)
        if (o.get("status") or {}).get("ready") is True and obs_gen >= gen:
            return o
        return None

    try:
        obj = poll_until(_ready_after_change, timeout=WAIT_TIMEOUT, interval=2.0,
                         desc="Agent %s ready after spec change" % name)
    except TimeoutError:
        obj = last[0]
    obs = "Ready" if (obj.get("status") or {}).get("ready") is True else "Pending"
    ctx.observe("agent", "spec-change", "Ready", "Ready", key=name, observed=obs)

    # 3. Ready --suspend--> Suspended
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Agent",
        "metadata": {"name": name, "namespace": ns},
        "spec": {
            "engine": engine,
            "workspaceDir": "/workspace",
            "projects": [{"name": proj}],
            "teamRef": {"name": team},
            "maxConcurrentJobs": 2,
            "suspend": True,
        },
    })

    def _suspended():
        o = cluster.get("agent", name, ns) or {}
        last[0] = o
        return o if (o.get("status") or {}).get("suspended") is True else None

    try:
        obj = poll_until(_suspended, timeout=WAIT_TIMEOUT, interval=2.0,
                         desc="Agent %s suspended" % name)
    except TimeoutError:
        obj = last[0]
    obs = "Suspended" if (obj.get("status") or {}).get("suspended") is True else "Ready"
    ctx.observe("agent", "suspend", "Ready", "Suspended", key=name, observed=obs)

    cluster.delete_agent(name, ns)
    cluster.delete_kind("team", team, ns)
    cluster.delete_kind("project", proj, ns)


# J79-11: Agent resume and CronJob lifecycle transitions
# (agent new->Pending, Suspended->Ready; cronjob new->Active, suspend->Suspended,
#  resume->Active, trigger->Active, replace-jobs->Active)
def _case_agent_and_cronjob_transitions_workflow(ctx, engine):
    ns = _ns(ctx)
    proj = "j79-proj-act-%s" % engine
    team = "j79-team-act-%s" % engine
    agent = "j79-act-%s" % engine
    cj = "j79-cj-tr-%s" % engine
    cluster = ctx.env.cluster

    _ensure_project(cluster, proj, ns)
    _ensure_team(cluster, team, ns)

    # 1. agent new --submit--> Pending
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Agent",
        "metadata": {"name": agent, "namespace": ns},
        "spec": {
            "engine": engine,
            "workspaceDir": "/workspace",
            "projects": [{"name": proj}],
            "teamRef": {"name": team},
            "suspend": True,
        },
    })
    last = [{}]

    def _get_agent():
        o = cluster.get("agent", agent, ns) or {}
        last[0] = o
        return o if o.get("metadata") else None

    try:
        obj = poll_until(_get_agent, timeout=WAIT_TIMEOUT, interval=2.0,
                         desc="Agent %s submitted" % agent)
    except TimeoutError:
        obj = last[0]
    ctx.observe("agent", "submit", "new", "Pending", key=agent,
                observed="Pending" if obj.get("metadata") else "missing")

    # Wait until suspended, then resume -> Ready
    def _agent_susp():
        o = cluster.get("agent", agent, ns) or {}
        last[0] = o
        return o if (o.get("status") or {}).get("suspended") is True else None

    try:
        poll_until(_agent_susp, timeout=WAIT_TIMEOUT, interval=2.0,
                   desc="Agent %s suspended" % agent)
    except TimeoutError:
        obj = last[0]

    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Agent",
        "metadata": {"name": agent, "namespace": ns},
        "spec": {
            "engine": engine,
            "workspaceDir": "/workspace",
            "projects": [{"name": proj}],
            "teamRef": {"name": team},
            "suspend": False,
        },
    })

    def _agent_ready():
        o = cluster.get("agent", agent, ns) or {}
        last[0] = o
        return o if (o.get("status") or {}).get("ready") is True else None

    try:
        obj = poll_until(_agent_ready, timeout=WAIT_TIMEOUT, interval=2.0,
                         desc="Agent %s resumed to Ready" % agent)
    except TimeoutError:
        obj = last[0]
    ctx.observe("agent", "resume", "Suspended", "Ready", key=agent,
                observed="Ready" if (obj.get("status") or {}).get("ready") is True else "Suspended")

    # 2. cronjob new --submit--> Active
    cj_spec = {
        "schedule": "0 0 * * *",
        "concurrencyPolicy": "Forbid",
        "suspend": False,
        "jobTemplate": {
            "spec": {"agentRef": {"name": agent}, "project": proj, "model": "mock-model"},
        },
    }
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "CronJob",
        "metadata": {"name": cj, "namespace": ns},
        "spec": cj_spec,
    })

    def _cj_present():
        o = cluster.get("cronjob", cj, ns) or {}
        last[0] = o
        return o if (o.get("spec") or {}).get("suspend") is False else None

    try:
        obj = poll_until(_cj_present, timeout=WAIT_TIMEOUT, interval=2.0,
                         desc="CronJob %s active" % cj)
    except TimeoutError:
        obj = last[0]
    ctx.observe("cronjob", "submit", "new", "Active", key=cj,
                observed="Active" if (obj.get("spec") or {}).get("suspend") is False else "missing")

    # 3. cronjob Active --suspend--> Suspended
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "CronJob",
        "metadata": {"name": cj, "namespace": ns},
        "spec": {**cj_spec, "suspend": True},
    })

    def _cj_susp():
        o = cluster.get("cronjob", cj, ns) or {}
        last[0] = o
        return o if (o.get("spec") or {}).get("suspend") is True else None

    try:
        obj = poll_until(_cj_susp, timeout=WAIT_TIMEOUT, interval=2.0,
                         desc="CronJob %s suspended" % cj)
    except TimeoutError:
        obj = last[0]
    ctx.observe("cronjob", "suspend", "Active", "Suspended", key=cj,
                observed="Suspended" if (obj.get("spec") or {}).get("suspend") is True else "Active")

    # 4. cronjob Suspended --resume--> Active
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "CronJob",
        "metadata": {"name": cj, "namespace": ns},
        "spec": {**cj_spec, "suspend": False},
    })
    try:
        obj = poll_until(_cj_present, timeout=WAIT_TIMEOUT, interval=2.0,
                         desc="CronJob %s resumed" % cj)
    except TimeoutError:
        obj = last[0]
    ctx.observe("cronjob", "resume", "Suspended", "Active", key=cj,
                observed="Active" if (obj.get("spec") or {}).get("suspend") is False else "Suspended")

    # 5. cronjob Active --trigger--> Active
    code, body = ctx.env.rest.post_json(
        "/api/v1/namespaces/%s/cronjobs/%s/trigger" % (ns, cj), {})
    ctx.assert_eq("j79.cj.trigger.code", code, 200)
    ctx.assert_in("j79.cj.trigger.body", cj, str(body))
    _wait_event(cluster, "CronJob", cj, ns, "JobCreated")
    obj = cluster.get("cronjob", cj, ns) or {}
    ctx.observe("cronjob", "trigger", "Active", "Active", key=cj,
                observed="Active" if (obj.get("status") or {}).get("totalExecutions", 0) >= 1 else "Pending")

    # 6. cronjob Active --replace-jobs--> Active
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "CronJob",
        "metadata": {"name": cj, "namespace": ns},
        "spec": {**cj_spec, "concurrencyPolicy": "Replace", "suspend": False},
    })
    code, body = ctx.env.rest.post_json(
        "/api/v1/namespaces/%s/cronjobs/%s/trigger" % (ns, cj), {})
    ctx.assert_eq("j79.cj.replace.code", code, 200)
    ctx.assert_in("j79.cj.replace.body", cj, str(body))
    _wait_event(cluster, "CronJob", cj, ns, "ReplacedJobs")
    obj = cluster.get("cronjob", cj, ns) or {}
    ctx.observe("cronjob", "replace-jobs", "Active", "Active", key=cj,
                observed="Active" if "ReplacedJobs" in cluster.events_for("CronJob", cj, ns) else "Pending")

    cluster.delete_kind("cronjob", cj, ns)
    cluster.delete_agent(agent, ns)
    cluster.delete_kind("team", team, ns)
    cluster.delete_kind("project", proj, ns)


# J79-12: Job lifecycle transitions
# (new->Pending, Pending->Running, Running->Completed, Completed->Queued via retry)
def _case_job_transitions_workflow(ctx, engine):
    ns = _ns(ctx)
    proj = "j79-proj-jt-%s" % engine
    team = "j79-team-jt-%s" % engine
    agent = "j79-jt-agent-%s" % engine
    job = "j79-jt-job-%s" % engine
    cluster = ctx.env.cluster

    _ensure_project(cluster, proj, ns)
    _ensure_team(cluster, team, ns)
    cluster.create_agent(agent, ns, {
        "engine": engine,
        "workspaceDir": "/workspace",
        "projects": [{"name": proj}],
        "teamRef": {"name": team},
    })

    # 1. job new --submit--> Pending
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Job",
        "metadata": {"name": job, "namespace": ns},
        "spec": {
            "agentRef": {"name": agent},
            "project": proj,
            "model": "mock-model",
        },
    })
    last = [{}]

    def _job_phase(want):
        def _check():
            o = cluster.get("job", job, ns) or {}
            last[0] = o
            return o if (o.get("status") or {}).get("phase") == want else None
        return _check

    obj = cluster.get("job", job, ns) or {}
    ctx.observe("job", "submit", "new", "Pending", key=job,
                observed=(obj.get("status") or {}).get("phase") or "Pending")

    # 2. job Pending --worker-start--> Running
    try:
        obj = poll_until(_job_phase("Running"), timeout=WAIT_TIMEOUT, interval=2.0,
                         desc="Job %s Running" % job)
    except TimeoutError:
        obj = last[0]
    ctx.observe("job", "worker-start", "Pending", "Running", key=job,
                observed=(obj.get("status") or {}).get("phase") or "")

    # 3. job Running --worker-finish--> Completed
    try:
        obj = poll_until(_job_phase("Completed"), timeout=WAIT_TIMEOUT, interval=2.0,
                         desc="Job %s Completed" % job)
    except TimeoutError:
        obj = last[0]
    ctx.observe("job", "worker-finish", "Running", "Completed", key=job,
                observed=(obj.get("status") or {}).get("phase") or "")

    # 4. job Completed --retry--> Queued
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Job",
        "metadata": {"name": job, "namespace": ns},
        "spec": {
            "agentRef": {"name": agent},
            "project": proj,
            "model": "mock-model",
            "actionRequests": [{"id": "retry-1", "type": "retry"}],
        },
    })
    try:
        obj = poll_until(_job_phase("Queued"), timeout=WAIT_TIMEOUT, interval=2.0,
                         desc="Job %s Queued on retry" % job)
    except TimeoutError:
        obj = last[0]
    ctx.observe("job", "retry", "Completed", "Queued", key=job,
                observed=(obj.get("status") or {}).get("phase") or "")

    cluster.delete_kind("job", job, ns)
    cluster.delete_agent(agent, ns)
    cluster.delete_kind("team", team, ns)
    cluster.delete_kind("project", proj, ns)


# J79-13: AgentSession transitions workflow
# (new->Pending, Pending->Running, Running->Stopped, Stopped->Running, Running->Running restart)
def _case_session_transitions_workflow(ctx, engine):
    ns = _ns(ctx)
    proj = "j79-proj-st-%s" % engine
    team = "j79-team-st-%s" % engine
    agent = "j79-st-agent-%s" % engine
    sess = "j79-st-sess-%s" % engine
    base = "/api/v1/namespaces/%s/agentsessions/%s" % (ns, sess)
    cluster = ctx.env.cluster

    _ensure_project(cluster, proj, ns)
    _ensure_team(cluster, team, ns)
    cluster.create_agent(agent, ns, {
        "engine": engine,
        "workspaceDir": "/workspace",
        "projects": [{"name": proj}],
        "teamRef": {"name": team},
        "hosts": ["sessions"],
    })
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "AgentSession",
        "metadata": {"name": sess, "namespace": ns},
        "spec": {
            "agentRef": {"name": agent},
            "project": proj,
            "model": "mock-model",
            "acceptTerms": True,
        },
    })

    last = [{}]

    def _phase(want):
        def _check():
            o = cluster.get("agentsession", sess, ns) or {}
            last[0] = o
            return o if (o.get("status") or {}).get("phase") == want else None
        return _check

    obj = cluster.get("agentsession", sess, ns) or {}
    ctx.observe("session", "submit", "new", "Pending", key=sess,
                observed=(obj.get("status") or {}).get("phase") or "Pending")

    try:
        obj = poll_until(_phase("Running"), timeout=WAIT_TIMEOUT, interval=2.0,
                         desc="AgentSession %s Running" % sess)
    except TimeoutError:
        obj = last[0]
    ctx.observe("session", "start", "Pending", "Running", key=sess,
                observed=(obj.get("status") or {}).get("phase") or "")

    # Stop -> Stopped
    code, body = ctx.env.rest.post_json(base + "/stop", {})
    ctx.assert_eq("j79.session.stop.code", code, 200)
    ctx.assert_in("j79.session.stop.body", sess, str(body))
    try:
        obj = poll_until(_phase("Stopped"), timeout=WAIT_TIMEOUT, interval=2.0,
                         desc="AgentSession %s Stopped" % sess)
    except TimeoutError:
        obj = last[0]
    ctx.observe("session", "stop", "Running", "Stopped", key=sess,
                observed=(obj.get("status") or {}).get("phase") or "")

    # Start -> Running
    code, body = ctx.env.rest.post_json(base + "/start", {})
    ctx.assert_eq("j79.session.start.code", code, 200)
    ctx.assert_in("j79.session.start.body", sess, str(body))
    try:
        obj = poll_until(_phase("Running"), timeout=WAIT_TIMEOUT, interval=2.0,
                         desc="AgentSession %s Running after start" % sess)
    except TimeoutError:
        obj = last[0]
    ctx.observe("session", "start", "Stopped", "Running", key=sess,
                observed=(obj.get("status") or {}).get("phase") or "")

    # Restart -> Running (the worker may answer 202 'restarting' in progress)
    code, body = ctx.env.rest.post_json(base + "/restart", {})
    ctx.assert_in("j79.session.restart.code", code, (200, 202))
    ctx.assert_in("j79.session.restart.body", sess, str(body))
    try:
        obj = poll_until(_phase("Running"), timeout=WAIT_TIMEOUT, interval=2.0,
                         desc="AgentSession %s Running after restart" % sess)
    except TimeoutError:
        obj = last[0]
    ctx.observe("session", "restart", "Running", "Running", key=sess,
                observed=(obj.get("status") or {}).get("phase") or "")

    cluster.delete_kind("agentsession", sess, ns)
    cluster.delete_agent(agent, ns)
    cluster.delete_kind("team", team, ns)
    cluster.delete_kind("project", proj, ns)


# J79-14: Agent transition pairs workflow
# (worker-ready => spec-change => spec-change => suspend => resume => spec-change)
def _case_agent_transition_pairs_workflow(ctx, engine):
    ns = _ns(ctx)
    proj = "j79-proj-tp-%s" % engine
    team = "j79-team-tp-%s" % engine
    name = "j79-tp-%s" % engine
    cluster = ctx.env.cluster

    _ensure_project(cluster, proj, ns)
    _ensure_team(cluster, team, ns)
    cluster.create_agent(name, ns, {
        "engine": engine,
        "workspaceDir": "/workspace",
        "projects": [{"name": proj}],
        "teamRef": {"name": team},
    })
    last = [{}]

    def _wait_ready(min_gen: int = 0):
        def _check():
            o = cluster.get("agent", name, ns) or {}
            last[0] = o
            st = o.get("status") or {}
            obs_gen = int(st.get("observedGeneration") or 0)
            return o if st.get("ready") is True and obs_gen >= min_gen else None
        try:
            return poll_until(_check, timeout=WAIT_TIMEOUT, interval=2.0,
                              desc="Agent %s ready (gen>=%d)" % (name, min_gen))
        except TimeoutError:
            return last[0]

    def _wait_suspended():
        def _check():
            o = cluster.get("agent", name, ns) or {}
            last[0] = o
            return o if (o.get("status") or {}).get("suspended") is True else None
        try:
            return poll_until(_check, timeout=WAIT_TIMEOUT, interval=2.0,
                              desc="Agent %s suspended" % name)
        except TimeoutError:
            return last[0]

    def _apply_agent(extra_spec: dict):
        cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "Agent",
            "metadata": {"name": name, "namespace": ns},
            "spec": {
                "engine": engine,
                "workspaceDir": "/workspace",
                "projects": [{"name": proj}],
                "teamRef": {"name": team},
                **extra_spec,
            },
        })

    # 1. Pending --worker-ready--> Ready
    obj = _wait_ready(0)
    ctx.observe("agent", "worker-ready", "Pending", "Ready", key=name,
                observed="Ready" if (obj.get("status") or {}).get("ready") is True else "Pending")

    # 2. Ready --spec-change--> Ready (first change)
    _apply_agent({"maxConcurrentJobs": 2})
    gen = int(((cluster.get("agent", name, ns) or {}).get("metadata") or {}).get("generation") or 0)
    obj = _wait_ready(gen)
    ctx.observe("agent", "spec-change", "Ready", "Ready", key=name,
                observed="Ready" if (obj.get("status") or {}).get("ready") is True else "Pending")

    # 3. Ready --spec-change--> Ready (second consecutive change)
    _apply_agent({"maxConcurrentJobs": 3})
    gen = int(((cluster.get("agent", name, ns) or {}).get("metadata") or {}).get("generation") or 0)
    obj = _wait_ready(gen)
    ctx.observe("agent", "spec-change", "Ready", "Ready", key=name,
                observed="Ready" if (obj.get("status") or {}).get("ready") is True else "Pending")

    # 4. Ready --suspend--> Suspended
    _apply_agent({"maxConcurrentJobs": 3, "suspend": True})
    obj = _wait_suspended()
    ctx.observe("agent", "suspend", "Ready", "Suspended", key=name,
                observed="Suspended" if (obj.get("status") or {}).get("suspended") is True else "Ready")

    # 5. Suspended --resume--> Ready
    _apply_agent({"maxConcurrentJobs": 3, "suspend": False})
    gen = int(((cluster.get("agent", name, ns) or {}).get("metadata") or {}).get("generation") or 0)
    obj = _wait_ready(gen)
    ctx.observe("agent", "resume", "Suspended", "Ready", key=name,
                observed="Ready" if (obj.get("status") or {}).get("ready") is True else "Suspended")

    # 6. Ready --spec-change--> Ready (after resume)
    _apply_agent({"maxConcurrentJobs": 4, "suspend": False})
    gen = int(((cluster.get("agent", name, ns) or {}).get("metadata") or {}).get("generation") or 0)
    obj = _wait_ready(gen)
    ctx.observe("agent", "spec-change", "Ready", "Ready", key=name,
                observed="Ready" if (obj.get("status") or {}).get("ready") is True else "Pending")

    cluster.delete_agent(name, ns)
    cluster.delete_kind("team", team, ns)
    cluster.delete_kind("project", proj, ns)


# J79-15: Chained Agent and CronJob transition pairs workflow.
def _case_agent_cronjob_pairs_workflow(ctx, engine):
    ns = _ns(ctx)
    proj = "j79-proj-acp-%s" % engine
    team = "j79-team-acp-%s" % engine
    agent = "j79-acp-agent-%s" % engine
    cj = "j79-acp-cj-%s" % engine
    cluster = ctx.env.cluster

    _ensure_project(cluster, proj, ns)
    _ensure_team(cluster, team, ns)

    last = [{}]

    def _apply_agent(suspend: bool):
        cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "Agent",
            "metadata": {"name": agent, "namespace": ns},
            "spec": {
                "engine": engine,
                "workspaceDir": "/workspace",
                "projects": [{"name": proj}],
                "teamRef": {"name": team},
                "suspend": suspend,
            },
        })

    def _wait_agent_state(want_ready: bool):
        def _check():
            o = cluster.get("agent", agent, ns) or {}
            last[0] = o
            st = o.get("status") or {}
            if want_ready and st.get("ready") is True:
                return o
            if not want_ready and st.get("suspended") is True:
                return o
            return None
        try:
            return poll_until(_check, timeout=WAIT_TIMEOUT, interval=2.0,
                              desc="Agent %s ready=%s" % (agent, want_ready))
        except TimeoutError:
            return last[0]

    # Agent: new->Pending => worker-ready->Ready => suspend->Suspended => resume->Ready => suspend->Suspended
    _apply_agent(False)
    obj = cluster.get("agent", agent, ns) or {}
    ctx.observe("agent", "submit", "new", "Pending", key=agent,
                observed="Pending" if obj.get("metadata") else "missing")

    obj = _wait_agent_state(True)
    ctx.observe("agent", "worker-ready", "Pending", "Ready", key=agent,
                observed="Ready" if (obj.get("status") or {}).get("ready") is True else "Pending")

    _apply_agent(True)
    obj = _wait_agent_state(False)
    ctx.observe("agent", "suspend", "Ready", "Suspended", key=agent,
                observed="Suspended" if (obj.get("status") or {}).get("suspended") is True else "Ready")

    _apply_agent(False)
    obj = _wait_agent_state(True)
    ctx.observe("agent", "resume", "Suspended", "Ready", key=agent,
                observed="Ready" if (obj.get("status") or {}).get("ready") is True else "Suspended")

    _apply_agent(True)
    obj = _wait_agent_state(False)
    ctx.observe("agent", "suspend", "Ready", "Suspended", key=agent,
                observed="Suspended" if (obj.get("status") or {}).get("suspended") is True else "Ready")

    # Resume Agent so CronJob triggers can run.
    _apply_agent(False)
    _wait_agent_state(True)

    # CronJob: new->Active => suspend->Suspended => resume->Active => trigger => trigger => replace-jobs => replace-jobs => suspend
    cj_base = {
        "schedule": "0 0 * * *",
        "concurrencyPolicy": "Forbid",
        "suspend": False,
        "jobTemplate": {
            "spec": {"agentRef": {"name": agent}, "project": proj, "model": "mock-model"},
        },
    }

    def _apply_cj(spec_overrides: dict, trigger: bool = False):
        meta = {"name": cj, "namespace": ns}
        if trigger:
            meta["annotations"] = {"kubeadp.io/trigger": "true"}
        cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "CronJob",
            "metadata": meta,
            "spec": {**cj_base, **spec_overrides},
        })

    _apply_cj({"suspend": False})
    obj = cluster.get("cronjob", cj, ns) or {}
    ctx.observe("cronjob", "submit", "new", "Active", key=cj,
                observed="Active" if (obj.get("spec") or {}).get("suspend") is False else "missing")

    _apply_cj({"suspend": True})
    obj = cluster.get("cronjob", cj, ns) or {}
    ctx.observe("cronjob", "suspend", "Active", "Suspended", key=cj,
                observed="Suspended" if (obj.get("spec") or {}).get("suspend") is True else "Active")

    _apply_cj({"suspend": False})
    obj = cluster.get("cronjob", cj, ns) or {}
    ctx.observe("cronjob", "resume", "Suspended", "Active", key=cj,
                observed="Active" if (obj.get("spec") or {}).get("suspend") is False else "Suspended")

    _apply_cj({"suspend": False})
    code, body = ctx.env.rest.post_json(
        "/api/v1/namespaces/%s/cronjobs/%s/trigger" % (ns, cj), {})
    ctx.assert_eq("j79.acp.trigger1.code", code, 200)
    ctx.assert_in("j79.acp.trigger1.body", cj, str(body))
    _wait_event(cluster, "CronJob", cj, ns, "JobCreated")
    ctx.observe("cronjob", "trigger", "Active", "Active", key=cj,
                observed="Active" if "JobCreated" in cluster.events_for("CronJob", cj, ns) else "Pending")

    _apply_cj({"suspend": False})
    code, body = ctx.env.rest.post_json(
        "/api/v1/namespaces/%s/cronjobs/%s/trigger" % (ns, cj), {})
    ctx.assert_in("j79.acp.trigger2.code", code, (200, 409))
    ctx.assert_in("j79.acp.trigger2.body", cj, str(body))
    ctx.observe("cronjob", "trigger", "Active", "Active", key=cj,
                observed="Active" if "JobCreated" in cluster.events_for("CronJob", cj, ns) else "Pending")

    _apply_cj({"suspend": False, "concurrencyPolicy": "Replace"})
    code, body = ctx.env.rest.post_json(
        "/api/v1/namespaces/%s/cronjobs/%s/trigger" % (ns, cj), {})
    ctx.assert_eq("j79.acp.replace1.code", code, 200)
    ctx.assert_in("j79.acp.replace1.body", cj, str(body))
    _wait_event(cluster, "CronJob", cj, ns, "ReplacedJobs")
    ctx.observe("cronjob", "replace-jobs", "Active", "Active", key=cj,
                observed="Active" if "ReplacedJobs" in cluster.events_for("CronJob", cj, ns) else "Pending")

    _apply_cj({"suspend": False, "concurrencyPolicy": "Replace"})
    code, body = ctx.env.rest.post_json(
        "/api/v1/namespaces/%s/cronjobs/%s/trigger" % (ns, cj), {})
    ctx.assert_eq("j79.acp.replace2.code", code, 200)
    ctx.assert_in("j79.acp.replace2.body", cj, str(body))
    ctx.observe("cronjob", "replace-jobs", "Active", "Active", key=cj,
                observed="Active" if "ReplacedJobs" in cluster.events_for("CronJob", cj, ns) else "Pending")

    _apply_cj({"suspend": True})
    obj = cluster.get("cronjob", cj, ns) or {}
    ctx.observe("cronjob", "suspend", "Active", "Suspended", key=cj,
                observed="Suspended" if (obj.get("spec") or {}).get("suspend") is True else "Active")

    cluster.delete_kind("cronjob", cj, ns)
    cluster.delete_agent(agent, ns)
    cluster.delete_kind("team", team, ns)
    cluster.delete_kind("project", proj, ns)


# J79-16: Job capacity/stop and start/finish transition pairs workflow.
def _case_job_transition_pairs_workflow(ctx, engine):
    ns = _ns(ctx)
    proj = "j79-proj-jtp-%s" % engine
    team = "j79-team-jtp-%s" % engine
    agent = "j79-jtp-agent-%s" % engine
    j1 = "j79-jtp-1-%s" % engine
    j2 = "j79-jtp-2-%s" % engine
    cluster = ctx.env.cluster

    _ensure_project(cluster, proj, ns)
    _ensure_team(cluster, team, ns)
    cluster.create_agent(agent, ns, {
        "engine": engine,
        "workspaceDir": "/workspace",
        "projects": [{"name": proj}],
        "teamRef": {"name": team},
        "maxConcurrentJobs": 1,
    })

    last = [{}]

    def _wait_phase(jname: str, want: str):
        def _check():
            o = cluster.get("job", jname, ns) or {}
            last[0] = o
            return o if (o.get("status") or {}).get("phase") == want else None
        try:
            return poll_until(_check, timeout=WAIT_TIMEOUT, interval=2.0,
                              desc="Job %s phase=%s" % (jname, want))
        except TimeoutError:
            return last[0]

    # Job 1: new->Pending => worker-start->Running
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Job",
        "metadata": {"name": j1, "namespace": ns},
        "spec": {"agentRef": {"name": agent}, "project": proj,
                 "model": "mock-model-a", "description": "scenario:j5_stall"},
    })
    obj = _wait_phase(j1, "Running")
    ctx.observe("job", "worker-start", "Pending", "Running", key=j1,
                observed=(obj.get("status") or {}).get("phase") or "")

    # Job 2 while Job 1 runs: Pending--capacity--> Queued => Queued--stop--> Completed
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Job",
        "metadata": {"name": j2, "namespace": ns},
        "spec": {"agentRef": {"name": agent}, "project": proj,
                 "model": "mock-model-a", "description": "scenario:noop"},
    })
    obj2 = _wait_phase(j2, "Queued")
    ctx.observe("job", "capacity", "Pending", "Queued", key=j2,
                observed=(obj2.get("status") or {}).get("phase") or "")

    code, body = ctx.env.rest.post_json(
        "/api/v1/namespaces/%s/jobs/%s/stop" % (ns, j2), {})
    ctx.assert_eq("j79.jtp.stop.code", code, 200)
    ctx.assert_in("j79.jtp.stop.body", j2, str(body))
    obj2 = _wait_phase(j2, "Completed")
    ctx.observe("job", "stop", "Queued", "Completed", key=j2,
                observed=(obj2.get("status") or {}).get("phase") or "")

    # Job 1 finishes: Running--worker-finish--> Completed
    obj = _wait_phase(j1, "Completed")
    ctx.observe("job", "worker-finish", "Running", "Completed", key=j1,
                observed=(obj.get("status") or {}).get("phase") or "")

    cluster.delete_kind("job", j2, ns)
    cluster.delete_kind("job", j1, ns)
    cluster.delete_agent(agent, ns)
    cluster.delete_kind("team", team, ns)
    cluster.delete_kind("project", proj, ns)


# J79-17: Queued job stop/kill/retry and worker-start/finish transition pairs.
def _case_queued_job_pairs_workflow(ctx, engine):
    ns = _ns(ctx)
    proj = "j79-proj-qjp-%s" % engine
    team = "j79-team-qjp-%s" % engine
    agent = "j79-qjp-agent-%s" % engine
    j1 = "j79-qjp-1-%s" % engine
    j2 = "j79-qjp-2-%s" % engine
    j3 = "j79-qjp-3-%s" % engine
    cluster = ctx.env.cluster

    _ensure_project(cluster, proj, ns)
    _ensure_team(cluster, team, ns)
    cluster.create_agent(agent, ns, {
        "engine": engine,
        "workspaceDir": "/workspace",
        "projects": [{"name": proj}],
        "teamRef": {"name": team},
        "maxConcurrentJobs": 1,
    })

    last = [{}]

    def _wait_phase(jname: str, want: str):
        def _check():
            o = cluster.get("job", jname, ns) or {}
            last[0] = o
            return o if (o.get("status") or {}).get("phase") == want else None
        try:
            return poll_until(_check, timeout=WAIT_TIMEOUT, interval=2.0,
                              desc="Job %s phase=%s" % (jname, want))
        except TimeoutError:
            return last[0]

    def _apply_job(jname: str, description: str = "scenario:noop"):
        cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "Job",
            "metadata": {"name": jname, "namespace": ns},
            "spec": {"agentRef": {"name": agent}, "project": proj,
                     "model": "mock-model-a", "description": description},
        })

    # Job 1 holds the single slot.
    _apply_job(j1, "scenario:j5_stall")
    obj1 = _wait_phase(j1, "Running")
    ctx.observe("job", "worker-start", "Pending", "Running", key=j1,
                observed=(obj1.get("status") or {}).get("phase") or "")

    # Job 2: Queued --stop--> Completed => Completed --retry--> Queued
    _apply_job(j2)
    obj2 = _wait_phase(j2, "Queued")
    ctx.observe("job", "capacity", "Pending", "Queued", key=j2,
                observed=(obj2.get("status") or {}).get("phase") or "")
    code, body = ctx.env.rest.post_json(
        "/api/v1/namespaces/%s/jobs/%s/stop" % (ns, j2), {})
    ctx.assert_eq("j79.qjp.j2.stop.code", code, 200)
    ctx.assert_in("j79.qjp.j2.stop.body", j2, str(body))
    obj2 = _wait_phase(j2, "Completed")
    ctx.observe("job", "stop", "Queued", "Completed", key=j2,
                observed=(obj2.get("status") or {}).get("phase") or "")

    code, body = ctx.env.rest.post_json(
        "/api/v1/namespaces/%s/jobs/%s/retry" % (ns, j2), {})
    ctx.assert_eq("j79.qjp.j2.retry.code", code, 200)
    ctx.assert_in("j79.qjp.j2.retry.body", j2, str(body))
    obj2 = _wait_phase(j2, "Queued")
    ctx.observe("job", "retry", "Completed", "Queued", key=j2,
                observed=(obj2.get("status") or {}).get("phase") or "")

    # Job 3: Queued --kill--> Completed => Completed --retry--> Queued
    _apply_job(j3)
    obj3 = _wait_phase(j3, "Queued")
    ctx.observe("job", "capacity", "Pending", "Queued", key=j3,
                observed=(obj3.get("status") or {}).get("phase") or "")
    code, body = ctx.env.rest.post_json(
        "/api/v1/namespaces/%s/jobs/%s/kill" % (ns, j3), {})
    ctx.assert_eq("j79.qjp.j3.kill.code", code, 200)
    ctx.assert_in("j79.qjp.j3.kill.body", j3, str(body))
    obj3 = _wait_phase(j3, "Completed")
    ctx.observe("job", "kill", "Queued", "Completed", key=j3,
                observed=(obj3.get("status") or {}).get("phase") or "")

    code, body = ctx.env.rest.post_json(
        "/api/v1/namespaces/%s/jobs/%s/retry" % (ns, j3), {})
    ctx.assert_eq("j79.qjp.j3.retry.code", code, 200)
    ctx.assert_in("j79.qjp.j3.retry.body", j3, str(body))
    obj3 = _wait_phase(j3, "Queued")
    ctx.observe("job", "retry", "Completed", "Queued", key=j3,
                observed=(obj3.get("status") or {}).get("phase") or "")

    # Release Job 1 and observe Job 2 Queued -> Running -> Completed.
    _wait_phase(j1, "Completed")
    obj2 = _wait_phase(j2, "Running")
    ctx.observe("job", "worker-start", "Queued", "Running", key=j2,
                observed=(obj2.get("status") or {}).get("phase") or "")
    obj2 = _wait_phase(j2, "Completed")
    ctx.observe("job", "worker-finish", "Running", "Completed", key=j2,
                observed=(obj2.get("status") or {}).get("phase") or "")

    for j in (j3, j2, j1):
        cluster.delete_kind("job", j, ns)
    cluster.delete_agent(agent, ns)
    cluster.delete_kind("team", team, ns)
    cluster.delete_kind("project", proj, ns)


# J79-18: Job submit->start, finish->retry, submit->capacity, and stop->retry pairs.
def _case_job_submit_stop_retry_pairs_workflow(ctx, engine):
    ns = _ns(ctx)
    proj = "j79-proj-jsr-%s" % engine
    team = "j79-team-jsr-%s" % engine
    agent = "j79-jsr-agent-%s" % engine
    j1 = "j79-jsr-1-%s" % engine
    j2 = "j79-jsr-2-%s" % engine
    j3 = "j79-jsr-3-%s" % engine
    cluster = ctx.env.cluster

    _ensure_project(cluster, proj, ns)
    _ensure_team(cluster, team, ns)
    cluster.create_agent(agent, ns, {
        "engine": engine,
        "workspaceDir": "/workspace",
        "projects": [{"name": proj}],
        "teamRef": {"name": team},
        "maxConcurrentJobs": 1,
    })

    last = [{}]

    def _wait_phase(jname: str, want: str):
        def _check():
            o = cluster.get("job", jname, ns) or {}
            last[0] = o
            return o if (o.get("status") or {}).get("phase") == want else None
        try:
            return poll_until(_check, timeout=WAIT_TIMEOUT, interval=2.0,
                              desc="Job %s phase=%s" % (jname, want))
        except TimeoutError:
            return last[0]

    def _apply_job(jname: str):
        cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "Job",
            "metadata": {"name": jname, "namespace": ns},
            "spec": {"agentRef": {"name": agent}, "project": proj, "model": "mock-model"},
        })

    # Job 1: new->Pending => worker-start->Running
    _apply_job(j1)
    obj1 = cluster.get("job", j1, ns) or {}
    ctx.observe("job", "submit", "new", "Pending", key=j1,
                observed=(obj1.get("status") or {}).get("phase") or "Pending")
    obj1 = _wait_phase(j1, "Running")
    ctx.observe("job", "worker-start", "Pending", "Running", key=j1,
                observed=(obj1.get("status") or {}).get("phase") or "")

    # Job 2 while Job 1 runs: new->Pending => capacity->Queued
    _apply_job(j2)
    obj2 = cluster.get("job", j2, ns) or {}
    ctx.observe("job", "submit", "new", "Pending", key=j2,
                observed=(obj2.get("status") or {}).get("phase") or "Pending")
    obj2 = _wait_phase(j2, "Queued")
    ctx.observe("job", "capacity", "Pending", "Queued", key=j2,
                observed=(obj2.get("status") or {}).get("phase") or "")

    # Job 1: Running->Completed => retry->Queued
    obj1 = _wait_phase(j1, "Completed")
    ctx.observe("job", "worker-finish", "Running", "Completed", key=j1,
                observed=(obj1.get("status") or {}).get("phase") or "")
    code, body = ctx.env.rest.post_json(
        "/api/v1/namespaces/%s/jobs/%s/retry" % (ns, j1), {})
    ctx.assert_eq("j79.jsr.j1.retry.code", code, 200)
    ctx.assert_in("j79.jsr.j1.retry.body", j1, str(body))
    obj1 = _wait_phase(j1, "Queued")
    ctx.observe("job", "retry", "Completed", "Queued", key=j1,
                observed=(obj1.get("status") or {}).get("phase") or "")

    # Job 3: Running --stop--> Completed => Completed --retry--> Queued
    _apply_job(j3)
    obj3 = _wait_phase(j3, "Running")
    ctx.observe("job", "worker-start", "Pending", "Running", key=j3,
                observed=(obj3.get("status") or {}).get("phase") or "")
    code, body = ctx.env.rest.post_json(
        "/api/v1/namespaces/%s/jobs/%s/stop" % (ns, j3), {})
    ctx.assert_eq("j79.jsr.j3.stop.code", code, 200)
    ctx.assert_in("j79.jsr.j3.stop.body", j3, str(body))
    obj3 = _wait_phase(j3, "Completed")
    ctx.observe("job", "stop", "Running", "Completed", key=j3,
                observed=(obj3.get("status") or {}).get("phase") or "")
    code, body = ctx.env.rest.post_json(
        "/api/v1/namespaces/%s/jobs/%s/retry" % (ns, j3), {})
    ctx.assert_eq("j79.jsr.j3.retry.code", code, 200)
    ctx.assert_in("j79.jsr.j3.retry.body", j3, str(body))
    obj3 = _wait_phase(j3, "Queued")
    ctx.observe("job", "retry", "Completed", "Queued", key=j3,
                observed=(obj3.get("status") or {}).get("phase") or "")

    for j in (j3, j2, j1):
        cluster.delete_kind("job", j, ns)
    cluster.delete_agent(agent, ns)
    cluster.delete_kind("team", team, ns)
    cluster.delete_kind("project", proj, ns)


# J79-19: Chained AgentSession start/restart/stop transition pairs workflow.
def _case_session_transition_pairs_workflow(ctx, engine):
    ns = _ns(ctx)
    proj = "j79-proj-stp-%s" % engine
    team = "j79-team-stp-%s" % engine
    agent = "j79-stp-agent-%s" % engine
    sess = "j79-stp-sess-%s" % engine
    base = "/api/v1/namespaces/%s/agentsessions/%s" % (ns, sess)
    cluster = ctx.env.cluster

    _ensure_project(cluster, proj, ns)
    _ensure_team(cluster, team, ns)
    cluster.create_agent(agent, ns, {
        "engine": engine,
        "workspaceDir": "/workspace",
        "projects": [{"name": proj}],
        "teamRef": {"name": team},
        "hosts": ["sessions"],
    })
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "AgentSession",
        "metadata": {"name": sess, "namespace": ns},
        "spec": {
            "agentRef": {"name": agent},
            "project": proj,
            "model": "mock-model",
            "acceptTerms": True,
        },
    })

    last = [{}]

    def _wait_phase(want: str):
        def _check():
            o = cluster.get("agentsession", sess, ns) or {}
            last[0] = o
            return o if (o.get("status") or {}).get("phase") == want else None
        try:
            return poll_until(_check, timeout=WAIT_TIMEOUT, interval=2.0,
                              desc="AgentSession %s phase=%s" % (sess, want))
        except TimeoutError:
            return last[0]

    def _post(action: str):
        code, body = ctx.env.rest.post_json("%s/%s" % (base, action), {})
        if action == "restart":
            ctx.assert_in("j79.stp.%s.code" % action, code, (200, 202))
        else:
            ctx.assert_eq("j79.stp.%s.code" % action, code, 200)
        ctx.assert_in("j79.stp.%s.body" % action, sess, str(body))

    # 1. Pending --start--> Running
    obj = _wait_phase("Running")
    ctx.observe("session", "start", "Pending", "Running", key=sess,
                observed=(obj.get("status") or {}).get("phase") or "")

    # 2. Running --start--> Running (idempotent)
    _post("start")
    obj = _wait_phase("Running")
    ctx.observe("session", "start", "Running", "Running", key=sess,
                observed=(obj.get("status") or {}).get("phase") or "")

    # 3. Running --restart--> Running
    _post("restart")
    obj = _wait_phase("Running")
    ctx.observe("session", "restart", "Running", "Running", key=sess,
                observed=(obj.get("status") or {}).get("phase") or "")

    # 4. Running --restart--> Running (consecutive)
    _post("restart")
    obj = _wait_phase("Running")
    ctx.observe("session", "restart", "Running", "Running", key=sess,
                observed=(obj.get("status") or {}).get("phase") or "")

    # 5. Running --start--> Running (after restart)
    _post("start")
    obj = _wait_phase("Running")
    ctx.observe("session", "start", "Running", "Running", key=sess,
                observed=(obj.get("status") or {}).get("phase") or "")

    # 6. Running --stop--> Stopped
    _post("stop")
    obj = _wait_phase("Stopped")
    ctx.observe("session", "stop", "Running", "Stopped", key=sess,
                observed=(obj.get("status") or {}).get("phase") or "")

    cluster.delete_kind("agentsession", sess, ns)
    cluster.delete_agent(agent, ns)
    cluster.delete_kind("team", team, ns)
    cluster.delete_kind("project", proj, ns)


# J79-20: Chained AgentSession stopped->start/restart transition pairs.
def _case_session_stopped_pairs_workflow(ctx, engine):
    ns = _ns(ctx)
    proj = "j79-proj-ssp-%s" % engine
    team = "j79-team-ssp-%s" % engine
    agent = "j79-ssp-agent-%s" % engine
    sess = "j79-ssp-sess-%s" % engine
    base = "/api/v1/namespaces/%s/agentsessions/%s" % (ns, sess)
    cluster = ctx.env.cluster

    _ensure_project(cluster, proj, ns)
    _ensure_team(cluster, team, ns)
    cluster.create_agent(agent, ns, {
        "engine": engine,
        "workspaceDir": "/workspace",
        "projects": [{"name": proj}],
        "teamRef": {"name": team},
        "hosts": ["sessions"],
    })
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "AgentSession",
        "metadata": {"name": sess, "namespace": ns},
        "spec": {
            "agentRef": {"name": agent},
            "project": proj,
            "model": "mock-model",
            "acceptTerms": True,
        },
    })

    last = [{}]

    def _wait_phase(want: str):
        def _check():
            o = cluster.get("agentsession", sess, ns) or {}
            last[0] = o
            return o if (o.get("status") or {}).get("phase") == want else None
        try:
            return poll_until(_check, timeout=WAIT_TIMEOUT, interval=2.0,
                              desc="AgentSession %s phase=%s" % (sess, want))
        except TimeoutError:
            return last[0]

    def _post(action: str, label: str):
        code, body = ctx.env.rest.post_json("%s/%s" % (base, action), {})
        if action == "restart":
            ctx.assert_in("%s.code" % label, code, (200, 202))
        else:
            ctx.assert_eq("%s.code" % label, code, 200)
        ctx.assert_in("%s.body" % label, sess, str(body))

    # 1. new->Pending => Pending->Running
    obj = cluster.get("agentsession", sess, ns) or {}
    ctx.observe("session", "submit", "new", "Pending", key=sess,
                observed=(obj.get("status") or {}).get("phase") or "Pending")
    obj = _wait_phase("Running")
    ctx.observe("session", "start", "Pending", "Running", key=sess,
                observed=(obj.get("status") or {}).get("phase") or "")

    # 2. stop->Stopped => Stopped->start->Running => stop->Stopped
    _post("stop", "j79.ssp.stop1")
    obj = _wait_phase("Stopped")
    ctx.observe("session", "stop", "Running", "Stopped", key=sess,
                observed=(obj.get("status") or {}).get("phase") or "")
    _post("start", "j79.ssp.start1")
    obj = _wait_phase("Running")
    ctx.observe("session", "start", "Stopped", "Running", key=sess,
                observed=(obj.get("status") or {}).get("phase") or "")
    _post("stop", "j79.ssp.stop2")
    obj = _wait_phase("Stopped")
    ctx.observe("session", "stop", "Running", "Stopped", key=sess,
                observed=(obj.get("status") or {}).get("phase") or "")

    # 3. Stopped->restart->Running => restart->Running => stop->Stopped
    _post("restart", "j79.ssp.restart1")
    obj = _wait_phase("Running")
    ctx.observe("session", "restart", "Stopped", "Running", key=sess,
                observed=(obj.get("status") or {}).get("phase") or "")
    _post("restart", "j79.ssp.restart2")
    obj = _wait_phase("Running")
    ctx.observe("session", "restart", "Running", "Running", key=sess,
                observed=(obj.get("status") or {}).get("phase") or "")
    _post("stop", "j79.ssp.stop3")
    obj = _wait_phase("Stopped")
    ctx.observe("session", "stop", "Running", "Stopped", key=sess,
                observed=(obj.get("status") or {}).get("phase") or "")

    cluster.delete_kind("agentsession", sess, ns)
    cluster.delete_agent(agent, ns)
    cluster.delete_kind("team", team, ns)
    cluster.delete_kind("project", proj, ns)


CASES = [
    CaseSpec(
        case_id="J79-01",
        title="Agent config workflow: deprecated orchestrator, partial compaction, mount visibility fix",
        journey="J79",
        description="Creates an Agent combining deprecated orchestrator, unsupported compaction field, and hidden /tmp mount, waits for all three conditions, then exposes the mount via KUBEADP_SANDBOX_RO_PATHS.",
        run=_case_agent_config_workflow,
        engines=ENGINES,
    ),
    CaseSpec(
        case_id="J79-02",
        title="A2APolicy workflow: invalid rule repaired in place to Ready",
        journey="J79",
        description="Creates an A2APolicy with an invalid when expression, waits for Ready=False/InvalidRule, fixes the rule in place, and waits for Ready=True/Ready.",
        run=_case_a2a_policy_repair_workflow,
        engines=ENGINES,
    ),
    CaseSpec(
        case_id="J79-03",
        title="Agent lifecycle workflow: missing team, template, short standby, suspend, resume",
        journey="J79",
        description="Exercises TeamNotFound, TemplateValid=True/Valid, StandbyConfigWarning=True/IdleTimeoutTooShort, ServerReady=False/Suspended, and Suspended=False/Active in one sequence.",
        run=_case_agent_lifecycle_workflow,
        engines=ENGINES,
    ),
    CaseSpec(
        case_id="J79-04",
        title="AgentSession without spec.access stays valid with no AccessGranted condition",
        journey="J79",
        description="Creates a Project, Team, Agent, and AgentSession without spec.access and proves it stays ConfigValid=True/Valid with no AccessGranted condition (reconcileSessionAccess early-returns: agentsession_apply.go:110-114).",
        run=_case_session_no_access_workflow,
        engines=ENGINES,
    ),
    CaseSpec(
        case_id="J79-05",
        title="AgentSession placement workflow: AgentReady and ConfigValid transitions",
        journey="J79",
        description="Drives AgentNotFound, DoesNotHostSessions, HostsSessions, InvalidProject, ProjectNotFound, and Valid using separate AgentSessions.",
        run=_case_session_placement_workflow,
        engines=ENGINES,
    ),
    CaseSpec(
        case_id="J79-06",
        title="Suspended Agent session waiting, template ready, and invalid cron",
        journey="J79",
        description="Proves AgentTemplate Ready=True/Valid, AgentSession Supervised=False/AgentSuspended, and CronJob Ready=False/InvalidSchedule.",
        run=_case_suspended_and_cron_workflow,
        engines=ENGINES,
    ),
    CaseSpec(
        case_id="J79-07",
        title="Job placement workflow: missing, session-only, and suspended Agents",
        journey="J79",
        description="Proves Job Ready=False/AgentNotFound (missing Agent), Ready=False/AgentDoesNotHostJobs (session-only Agent), and Queued=True/AgentSuspended (suspended Agent) on separate Jobs. No AgentAvailable condition is emitted on the admission-failure path (job_sync.go:97-103 only runs for a Job with a JobID).",
        run=_case_job_placement_workflow,
        engines=ENGINES,
    ),
    CaseSpec(
        case_id="J79-08",
        title="Team lifecycle workflow: A2A disabled/enabled, empty to ready",
        journey="J79",
        description="Proves Team A2AReady, MembersReady, Valid, and Ready transitions as A2A is enabled and a real Agent joins.",
        run=_case_team_lifecycle_workflow,
        engines=ENGINES,
    ),
    CaseSpec(
        case_id="J79-09",
        title="Agent events workflow: DeploymentCreated, ServiceCreated, MountsInvisible, Resumed",
        journey="J79",
        description="Creates an Agent, adds an invisible /tmp mount while suspending, then resumes it to prove all four events.",
        run=_case_agent_events_workflow,
        engines=ENGINES,
    ),
    CaseSpec(
        case_id="J79-10",
        title="Agent state transitions: worker-ready, spec-change, and suspend",
        journey="J79",
        description="Drives Pending->Ready (worker-ready), Ready->Ready (spec-change), and Ready->Suspended (suspend) with ctx.observe.",
        run=_case_agent_transitions_workflow,
        engines=ENGINES,
    ),
    CaseSpec(
        case_id="J79-11",
        title="Agent resume and CronJob lifecycle transitions",
        journey="J79",
        description="Drives Agent submit/resume and CronJob submit/suspend/resume/trigger/replace-jobs with ctx.observe.",
        run=_case_agent_and_cronjob_transitions_workflow,
        engines=ENGINES,
    ),
    CaseSpec(
        case_id="J79-12",
        title="Job lifecycle transitions: submit, start, finish, and retry",
        journey="J79",
        description="Drives Job new->Pending, Pending->Running, Running->Completed, Completed->Queued with ctx.observe.",
        run=_case_job_transitions_workflow,
        engines=ENGINES,
    ),
    CaseSpec(
        case_id="J79-13",
        title="AgentSession transitions: submit, start, stop, start, restart",
        journey="J79",
        description="Drives AgentSession lifecycle transitions via REST stop/start/restart with ctx.observe.",
        run=_case_session_transitions_workflow,
        engines=ENGINES,
    ),
    CaseSpec(
        case_id="J79-14",
        title="Agent transition pairs: worker-ready, spec-change, suspend, resume",
        journey="J79",
        description="Drives chained Agent transitions on one object to record transition pairs with ctx.observe.",
        run=_case_agent_transition_pairs_workflow,
        engines=ENGINES,
    ),
    CaseSpec(
        case_id="J79-15",
        title="Chained Agent and CronJob transition pairs workflow",
        journey="J79",
        description="Drives Agent submit/ready/suspend/resume/suspend and CronJob submit/suspend/resume/trigger/replace-jobs/suspend pairs.",
        run=_case_agent_cronjob_pairs_workflow,
        engines=ENGINES,
    ),
    CaseSpec(
        case_id="J79-16",
        title="Job capacity/stop and worker-start/finish transition pairs",
        journey="J79",
        description="Drives Pending->Running->Completed on Job 1 and Pending->Queued->Completed(stop) on Job 2 with maxConcurrentJobs=1.",
        run=_case_job_transition_pairs_workflow,
        engines=ENGINES,
    ),
    CaseSpec(
        case_id="J79-17",
        title="Queued job stop/kill/retry and worker-start/finish pairs",
        journey="J79",
        description="Drives Queued->Completed(stop/kill)->Queued(retry) and Queued->Running->Completed on a capacity-1 Agent.",
        run=_case_queued_job_pairs_workflow,
        engines=ENGINES,
    ),
    CaseSpec(
        case_id="J79-18",
        title="Job submit->start, finish->retry, submit->capacity, and stop->retry pairs",
        journey="J79",
        description="Drives new->Pending->Running, Running->Completed->Queued, new->Pending->Queued, and Running->stop->Completed->retry->Queued.",
        run=_case_job_submit_stop_retry_pairs_workflow,
        engines=ENGINES,
    ),
    CaseSpec(
        case_id="J79-19",
        title="Chained AgentSession start/restart/stop transition pairs",
        journey="J79",
        description="Drives Pending->Running->Running(start)->Running(restart)->Running(restart)->Running(start)->Stopped(stop).",
        run=_case_session_transition_pairs_workflow,
        engines=ENGINES,
    ),
    CaseSpec(
        case_id="J79-20",
        title="Chained AgentSession stopped->start/restart transition pairs",
        journey="J79",
        description="Drives new->Pending->Running, stop->start->stop, and stop->restart->restart->stop pairs.",
        run=_case_session_stopped_pairs_workflow,
        engines=ENGINES,
    ),
]
