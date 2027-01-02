"""Journey J76: controller event reasons caused by real user workflows.

Every case creates its own Project (and Team where needed), performs only
actions a real user can perform (zero hand-written status), polls with
lib.wait.poll_until (60s), and cleans up after itself.
"""

from __future__ import annotations

from framework import CaseSpec
from lib.wait import poll_until
from observe import prove_outcome

ENGINES = ["opencode"]
WAIT_TIMEOUT = 60.0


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


def _base_agent(name: str, ns: str, project: str, spec: dict) -> dict:
    return {
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Agent",
        "metadata": {"name": name, "namespace": ns},
        "spec": {
            "engine": "opencode",
            "workspaceDir": "/workspace",
            "projects": [{"name": project}],
            **spec,
        },
    }


def _wait_agent(cluster, name: str, ns: str, pred, desc: str) -> dict:
    last = [{}]

    def _check():
        obj = cluster.get("agent", name, ns) or {}
        last[0] = obj
        return obj if pred(obj) else None

    try:
        return poll_until(_check, timeout=WAIT_TIMEOUT, interval=2.0, desc=desc)
    except TimeoutError:
        return last[0]


def _wait_event(cluster, kind: str, name: str, ns: str, reason: str) -> list:
    last = [[]]

    def _check():
        reasons = cluster.events_for(kind, name, ns)
        last[0] = reasons
        return reasons if reason in reasons else None

    try:
        return poll_until(_check, timeout=WAIT_TIMEOUT, interval=2.0,
                          desc="%s/%s event %s" % (kind, name, reason))
    except TimeoutError:
        return last[0]


def _has_cond(obj: dict, ctype: str, status: str, reason: str) -> bool:
    for c in ((obj.get("status") or {}).get("conditions") or []):
        if (c.get("type") == ctype and c.get("status") == status
                and c.get("reason") == reason):
            return True
    return False


# ---------------------------------------------------------------------------
# J76-01: TeamNotFound (agent_controller.go:322-332)
# ---------------------------------------------------------------------------
def _case_team_not_found(ctx, engine):
    ns = _ns(ctx)
    proj = "j76-proj-mt-%s" % engine
    name = "j76-missing-team-%s" % engine
    missing_team = "no-such-team-%s" % engine
    cluster = ctx.env.cluster

    _ensure_project(cluster, proj, ns)
    cluster.apply(_base_agent(name, ns, proj, {"teamRef": {"name": missing_team}}))
    fresh = _wait_agent(
        cluster, name, ns,
        lambda o: not (o.get("status") or {}).get("ready")
        and _has_cond(o, "TeamValid", "False", "TeamNotFound")
        and "TeamNotFound" in cluster.events_for("Agent", name, ns),
        "Agent %s TeamNotFound" % name,
    )
    st = fresh.get("status") or {}
    tv = next((c for c in (st.get("conditions") or []) if c.get("type") == "TeamValid"), {})

    ctx.prove_in("crd", "Agent.status.conditions[TeamValid].message",
                 missing_team, tv.get("message") or "",
                 "j76.team_not_found.message")
    prove_outcome(
        ctx, "Agent", name,
        events=("TeamNotFound",),
        conditions=(("TeamValid", "False", "TeamNotFound"),),
        label="j76.team_not_found",
    )
    cluster.delete_agent(name, ns)
    cluster.delete_kind("project", proj, ns)


# ---------------------------------------------------------------------------
# J76-02: UserSuspended (agent_controller.go:1111-1120)
# ---------------------------------------------------------------------------
def _case_user_suspended(ctx, engine):
    ns = _ns(ctx)
    proj = "j76-proj-susp-%s" % engine
    team = "j76-team-susp-%s" % engine
    name = "j76-susp-%s" % engine
    cluster = ctx.env.cluster

    _ensure_project(cluster, proj, ns)
    _ensure_team(cluster, team, ns)
    cluster.apply(_base_agent(name, ns, proj, {"teamRef": {"name": team}, "suspend": False}))
    cluster.apply(_base_agent(name, ns, proj, {"teamRef": {"name": team}, "suspend": True}))

    fresh = _wait_agent(
        cluster, name, ns,
        lambda o: (o.get("status") or {}).get("suspended") is True
        and not (o.get("status") or {}).get("ready")
        and _has_cond(o, "Suspended", "True", "UserRequested")
        and "UserSuspended" in cluster.events_for("Agent", name, ns),
        "Agent %s UserSuspended" % name,
    )
    st = fresh.get("status") or {}
    susp = next((c for c in (st.get("conditions") or []) if c.get("type") == "Suspended"), {})
    ctx.prove("crd", "Agent.status.suspended", st.get("suspended"), True,
              "j76.user_suspended.flag")
    ctx.prove("crd", "Agent.status.conditions[Suspended].reason",
              susp.get("reason") or "", "UserRequested",
              "j76.user_suspended.reason")
    # The Suspended CONDITION reason is UserRequested (agent_controller.go
    # setAgentCondition Suspended/True/UserRequested); the emitted EVENT name
    # is UserSuspended. The two are intentionally different strings.
    prove_outcome(
        ctx, "Agent", name,
        events=("UserSuspended",),
        conditions=(("Suspended", "True", "UserRequested"),),
        label="j76.user_suspended",
    )
    cluster.delete_agent(name, ns)
    cluster.delete_kind("team", team, ns)
    cluster.delete_kind("project", proj, ns)


# ---------------------------------------------------------------------------
# J76-03: VolumesRetained (agent_controller.go:1427-1450)
# ---------------------------------------------------------------------------
def _case_volumes_retained(ctx, engine):
    ns = _ns(ctx)
    proj = "j76-proj-ret-%s" % engine
    team = "j76-team-ret-%s" % engine
    name = "j76-retain-%s" % engine
    cluster = ctx.env.cluster

    _ensure_project(cluster, proj, ns)
    _ensure_team(cluster, team, ns)
    cluster.apply(_base_agent(name, ns, proj, {
        "teamRef": {"name": team},
        "persistence": {
            "deletionPolicy": "Retain",
            "sessions": {"size": "1Gi"},
            "workspace": {"size": "1Gi"},
        },
    }))
    # Wait for the controller to finish its initial reconcile before deleting.
    _wait_agent(
        cluster, name, ns,
        lambda o: _has_cond(o, "TeamValid", "True", "TeamFound")
        or (o.get("status") or {}).get("observedGeneration", 0) > 0,
        "Agent %s reconciled before delete" % name,
    )
    cluster.delete_agent(name, ns)

    reasons = _wait_event(cluster, "Agent", name, ns, "VolumesRetained")
    ctx.prove_in("event", "VolumesRetained", "VolumesRetained", reasons,
                 "j76.volumes_retained.event")
    # The retained PVC's phase reaches Bound asynchronously (volume binding is
    # handled by the CSI/controller), so wait for it instead of reading it once
    # (a single read could still see Pending while the PV binds).
    pvc_last = [{}]

    def _bound():
        pvc = cluster.get("pvc", "%s-server-sessions" % name, ns) or {}
        pvc_last[0] = pvc
        return pvc if ((pvc.get("status") or {}).get("phase") == "Bound") else None

    try:
        sess_pvc = poll_until(_bound, timeout=WAIT_TIMEOUT, interval=2.0,
                              desc="PVC %s-server-sessions Bound" % name)
    except TimeoutError:
        sess_pvc = pvc_last[0]
    ctx.assert_eq("j76.volumes_retained.pvc.phase",
                  (sess_pvc.get("status") or {}).get("phase"), "Bound")
    cluster.delete_kind("pvc", "%s-server-sessions" % name, ns)
    cluster.delete_kind("pvc", "%s-server-workspace" % name, ns)
    cluster.delete_kind("team", team, ns)
    cluster.delete_kind("project", proj, ns)


# ---------------------------------------------------------------------------
# J76-04: InvalidProjects, InvalidWorkerConfig, InvalidContexts
# (agent_controller.go:224, 255, 304)
# ---------------------------------------------------------------------------
def _case_agent_validation_events(ctx, engine):
    ns = _ns(ctx)
    proj = "j76-proj-val-%s" % engine
    team = "j76-team-val-%s" % engine
    name = "j76-val-%s" % engine
    cluster = ctx.env.cluster

    _ensure_team(cluster, team, ns)

    # 1. Missing Project -> InvalidProjects event.
    cluster.apply(_base_agent(name, ns, "j76-no-such-proj", {"teamRef": {"name": team}}))
    reasons = _wait_event(cluster, "Agent", name, ns, "InvalidProjects")
    ctx.prove_in("event", "InvalidProjects", "InvalidProjects", reasons,
                 "j76.val.invalid_projects")

    # 2. Valid Project + maxConcurrentJobs=100 (passes CRD min:0, fails worker 1-64 bound).
    _ensure_project(cluster, proj, ns)
    cluster.apply(_base_agent(name, ns, proj, {
        "teamRef": {"name": team},
        "maxConcurrentJobs": 100,
    }))
    reasons = _wait_event(cluster, "Agent", name, ns, "InvalidWorkerConfig")
    ctx.prove_in("event", "InvalidWorkerConfig", "InvalidWorkerConfig", reasons,
                 "j76.val.invalid_worker_config")

    # 3. Valid maxConcurrentJobs + Project ConfigMap context referencing a missing ConfigMap.
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Project",
        "metadata": {"name": proj, "namespace": ns},
        "spec": {
            "displayName": proj,
            "contexts": [{
                "name": "missing-cm",
                "type": "ConfigMap",
                "configMap": {"name": "j76-no-such-configmap"},
                "mountPath": "notes/missing.txt",
            }],
        },
    })
    cluster.apply(_base_agent(name, ns, proj, {
        "teamRef": {"name": team},
        "maxConcurrentJobs": 1,
    }))
    reasons = _wait_event(cluster, "Agent", name, ns, "InvalidContexts")
    ctx.prove_in("event", "InvalidContexts", "InvalidContexts", reasons,
                 "j76.val.invalid_contexts")

    cluster.delete_agent(name, ns)
    cluster.delete_kind("team", team, ns)
    cluster.delete_kind("project", proj, ns)


# ---------------------------------------------------------------------------
# J76-05: CronJob JobCreated, JobStillActive, ReplacedJobs
# (cronjob_controller.go:263, 434, 539)
# ---------------------------------------------------------------------------
def _case_cronjob_events(ctx, engine):
    ns = _ns(ctx)
    proj = "j76-proj-cj-%s" % engine
    team = "j76-team-cj-%s" % engine
    agent = "j76-cj-agent-%s" % engine
    cj = "j76-cj-ev-%s" % engine
    cluster = ctx.env.cluster

    _ensure_project(cluster, proj, ns)
    _ensure_team(cluster, team, ns)
    cluster.create_agent(agent, ns, {
        "engine": engine,
        "workspaceDir": "/workspace",
        "projects": [{"name": proj}],
        "teamRef": {"name": team},
    })

    # 1. Create CronJob with Forbid and trigger once -> JobCreated.
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "CronJob",
        "metadata": {
            "name": cj,
            "namespace": ns,
            "annotations": {"kubeadp.io/trigger": "true"},
        },
        "spec": {
            "schedule": "0 0 * * *",
            "concurrencyPolicy": "Forbid",
            "startingDeadlineSeconds": 300,
            "jobTemplate": {
                "spec": {"agentRef": {"name": agent}, "project": proj, "model": "mock-model"},
            },
        },
    })
    reasons = _wait_event(cluster, "CronJob", cj, ns, "JobCreated")
    ctx.prove_in("event", "JobCreated", "JobCreated", reasons,
                 "j76.cj.job_created")

    # 2. Switch to Replace and trigger while active -> ReplacedJobs.
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "CronJob",
        "metadata": {
            "name": cj,
            "namespace": ns,
            "annotations": {"kubeadp.io/trigger": "true"},
        },
        "spec": {
            "schedule": "0 0 * * *",
            "concurrencyPolicy": "Replace",
            "startingDeadlineSeconds": 300,
            "jobTemplate": {
                "spec": {"agentRef": {"name": agent}, "project": proj, "model": "mock-model"},
            },
        },
    })
    reasons = _wait_event(cluster, "CronJob", cj, ns, "ReplacedJobs")
    ctx.prove_in("event", "ReplacedJobs", "ReplacedJobs", reasons,
                 "j76.cj.replaced_jobs")

    cluster.delete_kind("cronjob", cj, ns)
    cluster.delete_agent(agent, ns)
    cluster.delete_kind("team", team, ns)
    cluster.delete_kind("project", proj, ns)


# ---------------------------------------------------------------------------
# J76-06: InvalidRetryCompact (job_actions.go:65)
# ---------------------------------------------------------------------------
def _case_invalid_retry_compact_event(ctx, engine):
    ns = _ns(ctx)
    proj = "j76-proj-irc-%s" % engine
    team = "j76-team-irc-%s" % engine
    agent = "j76-irc-agent-%s" % engine
    job = "j76-irc-job-%s" % engine
    cluster = ctx.env.cluster

    _ensure_project(cluster, proj, ns)
    _ensure_team(cluster, team, ns)
    cluster.create_agent(agent, ns, {
        "engine": engine,
        "workspaceDir": "/workspace",
        "projects": [{"name": proj}],
        "teamRef": {"name": team},
    })
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Job",
        "metadata": {
            "name": job,
            "namespace": ns,
            "annotations": {
                "kubeadp.io/retry": "j76-bad-nonce",
                "kubeadp.io/retry-compact": "maybe",
            },
        },
        "spec": {
            "agentRef": {"name": agent},
            "project": proj,
            "model": "mock-model",
        },
    })
    reasons = _wait_event(cluster, "Job", job, ns, "InvalidRetryCompact")
    ctx.prove_in("event", "InvalidRetryCompact", "InvalidRetryCompact", reasons,
                 "j76.job.invalid_retry_compact")

    cluster.delete_kind("job", job, ns)
    cluster.delete_agent(agent, ns)
    cluster.delete_kind("team", team, ns)
    cluster.delete_kind("project", proj, ns)


# ---------------------------------------------------------------------------
# J76-07: AgentTemplate label + StandbySuspended event
# (agent_controller.go:1116, 1934)
# ---------------------------------------------------------------------------
def _case_standby_and_template_label(ctx, engine):
    ns = _ns(ctx)
    proj = "j76-proj-stb-%s" % engine
    team = "j76-team-stb-%s" % engine
    tpl = "j76-tpl-stb-%s" % engine
    name = "j76-stb-%s" % engine
    cluster = ctx.env.cluster

    _ensure_project(cluster, proj, ns)
    _ensure_team(cluster, team, ns)
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "AgentTemplate",
        "metadata": {"name": tpl, "namespace": ns},
        "spec": {"engine": engine, "workspaceDir": "/workspace"},
    })
    cluster.create_agent(name, ns, {
        "engine": engine,
        "workspaceDir": "/workspace",
        "projects": [{"name": proj}],
        "teamRef": {"name": team},
        "templateRef": {"name": tpl},
        "standby": {"idleTimeout": "10s"},
    })

    fresh = _wait_agent(
        cluster, name, ns,
        lambda o: (((o.get("metadata") or {}).get("labels") or {}).get("kubeadp.io/agent-template") == tpl)
        and "StandbySuspended" in cluster.events_for("Agent", name, ns),
        "Agent %s template label and StandbySuspended" % name,
    )
    labels = sorted(((fresh.get("metadata") or {}).get("labels") or {}).keys())
    ctx.prove_in("kubeadp_io", "kubeadp.io/agent-template",
                 "kubeadp.io/agent-template", labels, "j76.stb.template_label")
    reasons = cluster.events_for("Agent", name, ns)
    ctx.prove_in("event", "StandbySuspended", "StandbySuspended", reasons,
                 "j76.stb.standby_suspended")

    # Removing spec.templateRef clears the kubeadp.io/agent-template label.
    if ctx.env.mode == "real":
        ag_obj = cluster.get("agent", name, ns) or {}
        (ag_obj.get("spec") or {}).pop("templateRef", None)
        cluster.apply(ag_obj)
        cleared = _wait_agent(
            cluster, name, ns,
            lambda o: "kubeadp.io/agent-template" not in ((o.get("metadata") or {}).get("labels") or {}),
            "Agent %s template label removed" % name,
        )
        ctx.assert_true(
            "j76.stb.template_label.removed",
            "kubeadp.io/agent-template" not in ((cleared.get("metadata") or {}).get("labels") or {}),
            "labels=%r" % ((cleared.get("metadata") or {}).get("labels") or {}))

    cluster.delete_agent(name, ns)
    cluster.delete_kind("agenttemplate", tpl, ns)
    cluster.delete_kind("team", team, ns)
    cluster.delete_kind("project", proj, ns)


# ---------------------------------------------------------------------------
# J76-08: AgentSession finalizers kubeadp.io/agent-session and kubeadp.io/access
# (agentsession_types.go:255, access.go:34)
# ---------------------------------------------------------------------------
def _case_session_finalizers(ctx, engine):
    ns = _ns(ctx)
    proj = "j76-proj-fin-%s" % engine
    team = "j76-team-fin-%s" % engine
    agent = "j76-fin-agent-%s" % engine
    sess = "j76-fin-sess-%s" % engine
    cluster = ctx.env.cluster

    _ensure_project(cluster, proj, ns)
    _ensure_team(cluster, team, ns)
    cluster.create_agent(agent, ns, {
        "engine": engine,
        "workspaceDir": "/workspace",
        "projects": [{"name": proj}],
        "teamRef": {"name": team},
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
            "access": {
                "roles": [{"kind": "ClusterRole", "name": "view"}],
            },
        },
    })

    last = [{}]

    def _check():
        obj = cluster.get("agentsession", sess, ns) or {}
        last[0] = obj
        fins = (obj.get("metadata") or {}).get("finalizers") or []
        if "kubeadp.io/agent-session" in fins and "kubeadp.io/access" in fins:
            return obj
        return None

    try:
        fresh = poll_until(_check, timeout=WAIT_TIMEOUT, interval=2.0,
                           desc="AgentSession %s finalizers" % sess)
    except TimeoutError:
        fresh = last[0]

    fins = sorted(((fresh.get("metadata") or {}).get("finalizers") or []))
    ctx.prove_in("kubeadp_io", "kubeadp.io/agent-session",
                 "kubeadp.io/agent-session", fins, "j76.fin.agent_session")
    ctx.prove_in("kubeadp_io", "kubeadp.io/access",
                 "kubeadp.io/access", fins, "j76.fin.access")

    cluster.delete_kind("agentsession", sess, ns)
    cluster.delete_agent(agent, ns)
    cluster.delete_kind("team", team, ns)
    cluster.delete_kind("project", proj, ns)


CASES = [
    CaseSpec(
        case_id="J76-01",
        title="Agent emits TeamNotFound when teamRef is missing",
        journey="J76",
        description="Creates a Project and an Agent referencing a missing Team, waits for TeamNotFound event and TeamValid=False.",
        run=_case_team_not_found,
        engines=ENGINES,
    ),
    CaseSpec(
        case_id="J76-02",
        title="Agent emits UserSuspended when spec.suspend becomes true",
        journey="J76",
        description="Suspends an Agent with a valid Project and Team, waits for UserSuspended event and status.suspended=True.",
        run=_case_user_suspended,
        engines=ENGINES,
    ),
    CaseSpec(
        case_id="J76-03",
        title="Agent emits VolumesRetained on delete with Retain policy",
        journey="J76",
        description="Deletes an Agent with persistence deletionPolicy=Retain after reconcile, waits for VolumesRetained and kept PVC.",
        run=_case_volumes_retained,
        engines=ENGINES,
    ),
    CaseSpec(
        case_id="J76-04",
        title="Agent emits InvalidProjects, InvalidWorkerConfig, and InvalidContexts",
        journey="J76",
        description="Drives Agent config validation errors in sequence and proves all three Warning events.",
        run=_case_agent_validation_events,
        engines=ENGINES,
    ),
    CaseSpec(
        case_id="J76-05",
        title="CronJob emits JobCreated and ReplacedJobs on manual triggers",
        journey="J76",
        description="Creates a CronJob with a valid Agent, triggers creation, switches to Replace and triggers again.",
        run=_case_cronjob_events,
        engines=ENGINES,
    ),
    CaseSpec(
        case_id="J76-06",
        title="Job emits InvalidRetryCompact on malformed retry-compact annotation",
        journey="J76",
        description="Applies a Job with kubeadp.io/retry-compact=maybe and proves the InvalidRetryCompact event.",
        run=_case_invalid_retry_compact_event,
        engines=ENGINES,
    ),
    CaseSpec(
        case_id="J76-07",
        title="Agent sets kubeadp.io/agent-template label and emits StandbySuspended",
        journey="J76",
        description="Creates an Agent referencing an AgentTemplate with a short standby idleTimeout and proves the label and StandbySuspended event.",
        run=_case_standby_and_template_label,
        engines=ENGINES,
    ),
    CaseSpec(
        case_id="J76-08",
        title="AgentSession carries agent-session and access finalizers",
        journey="J76",
        description="Creates an AgentSession with spec.access and proves kubeadp.io/agent-session and kubeadp.io/access finalizers.",
        run=_case_session_finalizers,
        engines=ENGINES,
    ),
]
