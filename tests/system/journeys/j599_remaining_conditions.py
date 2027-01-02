"""Journey J599: remaining Agent, AgentSession, AgentTemplate conditions, events and kubeadp.io keys.

Covers 26 uncovered points confirmed in origin/job/fixes-2027.1.1:

- J599-01 (Agent steady-state & quota):
  EngineSetupRequired=False/Ready, InstructionsLoaded=False/NotConfigured,
  QuotaOK=False/NoProviderQuota, QuotaOK=True/ProviderQuotaOK,
  QuotaOK=False/ProviderQuotaExceeded, WorkerSyncStale=False/WorkerSyncFresh,
  HostsChangeBlocked=True/WorkloadsActive, EngineValid=False/EngineChanged,
  event UserSuspended, event TeamNotFound.
- J599-02 (AgentSession conditions):
  Applied=True/Applied, Supervised=True/Synchronized, ShareReady=True/Active,
  ShareReady=False/SessionPaused, ConfigValid=False/ProjectNotAttached.
- J599-03 (AgentTemplate conditions):
  ConfigValid=True/ValidWorkerConfig, ConfigValid=False/InvalidProjects.
- J599-04 (Events & kubeadp.io keys):
  event Queued, event Stopped, event Triggered, event QuotaOverride,
  kubeadp.io/quota-warning, kubeadp.io/quota-override, kubeadp.io/job,
  Agent:ServerReady=False/DeploymentNotReady, Agent:ServerHealthy=False/DeploymentNotReady.

Real-only: the offline stub has no controller reconciler, so offline mode
records an honest marker that fails in --self-proof.
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from lib.cleanup import CleanupStack  # noqa: E402
from lib.wait import poll_until  # noqa: E402

BUSY = "j4_busy"
USAGE = "j9_usage"


def _ns(ctx) -> str:
    return ctx.env.namespace


def _cond(obj, ctype: str):
    for c in ((obj or {}).get("status") or {}).get("conditions") or []:
        if c.get("type") == ctype:
            return c
    return {}


def _wait_cond(ctx, kind: str, name: str, ctype: str, status: str, reason: str,
               timeout_s: float = 180.0):
    ns = _ns(ctx)
    last = [{}]

    def _ok():
        obj = ctx.env.cluster.get(kind, name, ns) or {}
        c = _cond(obj, ctype)
        last[0] = c
        if c.get("status") == status and c.get("reason") == reason:
            return c
        return None

    try:
        return poll_until(_ok, timeout=timeout_s, interval=3.0,
                          desc="%s/%s %s=%s/%s" % (kind, name, ctype, status, reason))
    except TimeoutError:
        return last[0]


def _wait_event(ctx, kind: str, name: str, reason: str, timeout_s: float = 120.0):
    ns = _ns(ctx)
    last = [[]]

    def _ok():
        ev = ctx.env.cluster.events_for(kind, name, ns)
        last[0] = ev
        return ev if reason in ev else None

    try:
        found = poll_until(_ok, timeout=timeout_s, interval=3.0,
                           desc="%s/%s event %s" % (kind, name, reason))
    except TimeoutError:
        found = last[0]
    ctx.prove_in("event", reason, reason, found, "j599.event.%s" % reason)


def _case_agent_conditions_and_events(ctx, engine):
    if ctx.env.mode != "real":
        ctx.assert_eq("j599.1.offline.skipped", ctx.env.mode, "fake")
        return
    ns = _ns(ctx)
    plain = "j599-plain-%s" % engine
    qag = "j599-qag-%s" % engine
    misstm = "j599-misstm-%s" % engine
    other_engine = "claude-code" if engine != "claude-code" else "opencode"
    with CleanupStack() as cleanup:
        ctx.env.cluster.create_agent(plain, ns, {"engine": engine, "hosts": ["jobs", "sessions"]})
        ctx.env.cluster.create_agent(qag, ns, {
            "engine": engine,
            "quota": {"provider": {"enforcement": "Strict",
                                   "budgets": {"fiveHour": {"tokens": 2000}}}}})
        ctx.env.cluster.create_agent(misstm, ns, {
            "engine": engine, "teamRef": {"name": "j599-absent-team"}})
        for ag in (plain, qag, misstm):
            cleanup.add(lambda n=ag: ctx.env.cluster.delete_agent(n, ns), "agent " + ag)

        ctx.prove_condition("Agent", "EngineSetupRequired", "False", "Ready",
                            _wait_cond(ctx, "agent", plain, "EngineSetupRequired", "False", "Ready"),
                            label="j599.agent.engine_ready")
        ctx.prove_condition("Agent", "InstructionsLoaded", "False", "NotConfigured",
                            _wait_cond(ctx, "agent", plain, "InstructionsLoaded", "False", "NotConfigured"),
                            label="j599.agent.instr_not_configured")
        ctx.prove_condition("Agent", "QuotaOK", "False", "NoProviderQuota",
                            _wait_cond(ctx, "agent", plain, "QuotaOK", "False", "NoProviderQuota"),
                            label="j599.agent.no_quota")
        ctx.prove_condition("Agent", "WorkerSyncStale", "False", "WorkerSyncFresh",
                            _wait_cond(ctx, "agent", plain, "WorkerSyncStale", "False", "WorkerSyncFresh"),
                            label="j599.agent.sync_fresh")
        ctx.prove_condition("Agent", "QuotaOK", "True", "ProviderQuotaOK",
                            _wait_cond(ctx, "agent", qag, "QuotaOK", "True", "ProviderQuotaOK"),
                            label="j599.agent.quota_ok")
        _wait_event(ctx, "agent", misstm, "TeamNotFound")

        # Exhaust quota on qag -> ProviderQuotaExceeded.
        ju = ctx.env.create_job(ctx.case.case_id, engine, USAGE,
                                "scenario:%s" % USAGE, agent=qag,
                                wait_terminal=True)["metadata"]["name"]
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", ju, ns), "job " + ju)
        ctx.env.rest.post_json("/api/v1/namespaces/%s/agents/%s/quota/refresh" % (ns, qag), {})
        ctx.prove_condition("Agent", "QuotaOK", "False", "ProviderQuotaExceeded",
                            _wait_cond(ctx, "agent", qag, "QuotaOK", "False", "ProviderQuotaExceeded"),
                            label="j599.agent.quota_exceeded")

        # Start a busy job on plain -> patch hosts (HostsChangeBlocked), patch engine (EngineChanged).
        jb = ctx.env.create_job(ctx.case.case_id, engine, BUSY,
                                "scenario:%s" % BUSY, agent=plain,
                                wait_terminal=False)["metadata"]["name"]
        cleanup.add(lambda: ctx.env.cluster.free_job(jb, ns), "free " + jb)
        poll_until(
            lambda: "Running" if ((ctx.env.cluster.get("job", jb, ns) or {})
                                  .get("status") or {}).get("phase") == "Running" else None,
            timeout=180.0, interval=3.0, desc="busy job running on " + plain)
        obj = ctx.env.cluster.get("agent", plain, ns)
        obj.setdefault("spec", {})["hosts"] = ["jobs"]
        ctx.env.cluster.put(obj)
        ctx.prove_condition("Agent", "HostsChangeBlocked", "True", "WorkloadsActive",
                            _wait_cond(ctx, "agent", plain, "HostsChangeBlocked", "True", "WorkloadsActive"),
                            label="j599.agent.hosts_blocked")
        obj = ctx.env.cluster.get("agent", plain, ns)
        obj.setdefault("spec", {})["engine"] = other_engine
        ctx.env.cluster.put(obj)
        ctx.prove_condition("Agent", "EngineValid", "False", "EngineChanged",
                            _wait_cond(ctx, "agent", plain, "EngineValid", "False", "EngineChanged"),
                            label="j599.agent.engine_changed")

        # Suspend plain -> event UserSuspended.
        obj = ctx.env.cluster.get("agent", plain, ns)
        obj.setdefault("spec", {})["suspend"] = True
        ctx.env.cluster.put(obj)
        _wait_event(ctx, "agent", plain, "UserSuspended")


def _case_session_conditions(ctx, engine):
    if ctx.env.mode != "real":
        ctx.assert_eq("j599.2.offline.skipped", ctx.env.mode, "fake")
        return
    ns = _ns(ctx)
    p_att = "j599-patt-%s" % engine
    p_un = "j599-pun-%s" % engine
    agent = "j599-sag-%s" % engine
    s_ok = "j599-sok-%s" % engine
    s_un = "j599-sun-%s" % engine
    with CleanupStack() as cleanup:
        ctx.env.cluster.create_project(p_att, ns, {"displayName": "attached"})
        ctx.env.cluster.create_project(p_un, ns, {"displayName": "unattached"})
        ctx.env.cluster.create_agent(agent, ns, {
            "engine": engine, "hosts": ["sessions"],
            "projects": [{"name": p_att}]})
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns), "agent " + agent)
        cleanup.add(lambda: ctx.env.cluster.delete_project(p_att, ns), "project " + p_att)
        cleanup.add(lambda: ctx.env.cluster.delete_project(p_un, ns), "project " + p_un)

        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession",
            "metadata": {"name": s_un, "namespace": ns},
            "spec": {"agentRef": {"name": agent}, "project": p_un,
                     "model": "mock-model-a", "acceptTerms": True},
        })
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agentsession", s_un, ns),
                    "session " + s_un)
        ctx.prove_condition("AgentSession", "ConfigValid", "False", "ProjectNotAttached",
                            _wait_cond(ctx, "agentsession", s_un, "ConfigValid", "False", "ProjectNotAttached"),
                            label="j599.sess.project_not_attached")

        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession",
            "metadata": {"name": s_ok, "namespace": ns},
            "spec": {"agentRef": {"name": agent}, "project": p_att,
                     "model": "mock-model-a", "acceptTerms": True,
                     "share": {"enabled": True, "readOnly": True}},
        })
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agentsession", s_ok, ns),
                    "session " + s_ok)
        ctx.prove_condition("AgentSession", "Applied", "True", "Applied",
                            _wait_cond(ctx, "agentsession", s_ok, "Applied", "True", "Applied"),
                            label="j599.sess.applied")
        ctx.prove_condition("AgentSession", "Supervised", "True", "Synchronized",
                            _wait_cond(ctx, "agentsession", s_ok, "Supervised", "True", "Synchronized"),
                            label="j599.sess.synchronized")
        ctx.prove_condition("AgentSession", "ShareReady", "True", "Active",
                            _wait_cond(ctx, "agentsession", s_ok, "ShareReady", "True", "Active"),
                            label="j599.sess.share_active")

        # Pause session -> ShareReady=False/SessionPaused.
        ctx.env.rest.post_json(
            "/api/v1/namespaces/%s/agentsessions/%s/pause" % (ns, s_ok), {})
        ctx.prove_condition("AgentSession", "ShareReady", "False", "SessionPaused",
                            _wait_cond(ctx, "agentsession", s_ok, "ShareReady", "False", "SessionPaused"),
                            label="j599.sess.share_paused")


def _case_template_conditions(ctx, engine):
    if ctx.env.mode != "real":
        ctx.assert_eq("j599.3.offline.skipped", ctx.env.mode, "fake")
        return
    ns = _ns(ctx)
    proj = "j599-tproj-%s" % engine
    t_ok = "j599-tpl-ok-%s" % engine
    t_bad = "j599-tpl-bad-%s" % engine
    with CleanupStack() as cleanup:
        ctx.env.cluster.create_project(proj, ns, {"displayName": "tpl proj"})
        cleanup.add(lambda: ctx.env.cluster.delete_project(proj, ns), "project " + proj)
        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate",
            "metadata": {"name": t_ok, "namespace": ns},
            "spec": {"engine": engine, "projects": [{"name": proj}]},
        })
        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate",
            "metadata": {"name": t_bad, "namespace": ns},
            "spec": {"engine": engine, "projects": [{"name": "j599-no-such-proj"}]},
        })
        for t in (t_ok, t_bad):
            cleanup.add(lambda n=t: ctx.env.cluster.delete_kind("agenttemplate", n, ns),
                        "template " + t)
        ctx.prove_condition("AgentTemplate", "ConfigValid", "True", "ValidWorkerConfig",
                            _wait_cond(ctx, "agenttemplate", t_ok, "ConfigValid", "True", "ValidWorkerConfig"),
                            label="j599.tpl.valid")
        ctx.prove_condition("AgentTemplate", "ConfigValid", "False", "InvalidProjects",
                            _wait_cond(ctx, "agenttemplate", t_bad, "ConfigValid", "False", "InvalidProjects"),
                            label="j599.tpl.invalid_projects")

        t_ctx = "j599-tpl-ctx-%s" % engine
        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate",
            "metadata": {"name": t_ctx, "namespace": ns},
            "spec": {"engine": engine, "projects": [{"name": proj}],
                     "contexts": [{"name": "bad-cm",
                                   "configMap": {"name": "j599-absent-cm"}}]},
        })
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agenttemplate", t_ctx, ns),
                    "template " + t_ctx)
        ctx.prove_condition("AgentTemplate", "ConfigValid", "False", "InvalidContexts",
                            _wait_cond(ctx, "agenttemplate", t_ctx, "ConfigValid", "False", "InvalidContexts"),
                            label="j599.tpl.invalid_contexts")


def _case_events_and_keys(ctx, engine):
    if ctx.env.mode != "real":
        ctx.assert_eq("j599.4.offline.skipped", ctx.env.mode, "fake")
        return
    ns = _ns(ctx)
    susp = "j599-esusp-%s" % engine
    qag = "j599-eqag-%s" % engine
    cron = "j599-ecron-%s" % engine
    with CleanupStack() as cleanup:
        ctx.env.cluster.create_agent(susp, ns, {"engine": engine, "suspend": True})
        ctx.env.cluster.create_agent(qag, ns, {
            "engine": engine,
            "quota": {"provider": {"enforcement": "Strict",
                                   "budgets": {"fiveHour": {"tokens": 2000}}}}})
        cleanup.add(lambda: ctx.env.cluster.delete_agent(susp, ns), "agent " + susp)
        cleanup.add(lambda: ctx.env.cluster.delete_agent(qag, ns), "agent " + qag)

        # Suspended agent -> DeploymentNotReady + Job event Queued.
        ctx.prove_condition("Agent", "ServerReady", "False", "DeploymentNotReady",
                            _wait_cond(ctx, "agent", susp, "ServerReady", "False", "DeploymentNotReady",
                                       timeout_s=30.0),
                            label="j599.agent.server_not_ready")
        ctx.prove_condition("Agent", "ServerHealthy", "False", "DeploymentNotReady",
                            _wait_cond(ctx, "agent", susp, "ServerHealthy", "False", "DeploymentNotReady",
                                       timeout_s=30.0),
                            label="j599.agent.health_not_ready")
        jq = "j599-qjob-%s" % engine
        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1", "kind": "Job",
            "metadata": {"name": jq, "namespace": ns},
            "spec": {"agentRef": {"name": susp}, "project": "mock-project",
                     "model": "mock-model-a", "description": "scenario:noop"},
        })
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", jq, ns), "job " + jq)
        _wait_event(ctx, "job", jq, "Queued")

        # Quota warning + override keys & event.
        ju = ctx.env.create_job(ctx.case.case_id, engine, USAGE,
                                "scenario:%s" % USAGE, agent=qag,
                                wait_terminal=True)["metadata"]["name"]
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", ju, ns), "job " + ju)
        ctx.env.rest.post_json("/api/v1/namespaces/%s/agents/%s/quota/refresh" % (ns, qag), {})
        jh = ctx.env.create_job(ctx.case.case_id, engine, "noop",
                                "scenario:noop", agent=qag,
                                wait_terminal=False)["metadata"]["name"]
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", jh, ns), "job " + jh)
        _wait_cond(ctx, "job", jh, "Queued", "True", "QuotaExceeded")
        hobj = ctx.env.cluster.get("job", jh, ns) or {}
        hlabs = (hobj.get("metadata") or {}).get("labels") or {}
        ctx.prove("kubeadp_io", "kubeadp.io/quota-warning",
                  hlabs.get("kubeadp.io/quota-warning"), "true",
                  label="j599.quota.warning.label")

        hobj.setdefault("metadata", {}).setdefault("annotations", {})[
            "kubeadp.io/quota-override"] = "true"
        ctx.env.cluster.put(hobj)
        _wait_event(ctx, "job", jh, "QuotaOverride")
        hobj2 = ctx.env.cluster.get("job", jh, ns) or {}
        hanns = (hobj2.get("metadata") or {}).get("annotations") or {}
        ctx.prove("kubeadp_io", "kubeadp.io/quota-override",
                  hanns.get("kubeadp.io/quota-override"), "true",
                  label="j599.quota.override.ann")

        # Stop a running job -> event Stopped.
        js = ctx.env.create_job(ctx.case.case_id, engine, BUSY,
                                "scenario:%s" % BUSY, agent=qag,
                                wait_terminal=False)["metadata"]["name"]
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", js, ns), "job " + js)
        poll_until(
            lambda: "Running" if ((ctx.env.cluster.get("job", js, ns) or {})
                                  .get("status") or {}).get("phase") == "Running" else None,
            timeout=180.0, interval=3.0, desc="job running before stop")
        sobj = ctx.env.cluster.get("job", js, ns) or {}
        sobj.setdefault("metadata", {}).setdefault("annotations", {})[
            "kubeadp.io/stop"] = "true"
        ctx.env.cluster.put(sobj)
        _wait_event(ctx, "job", js, "Stopped")

        # CronJob manual trigger -> event Triggered + child job carries kubeadp.io/job label.
        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob",
            "metadata": {"name": cron, "namespace": ns},
            "spec": {"schedule": "0 * * * *", "suspend": False,
                     "jobTemplate": {"spec": {
                         "agentRef": {"name": qag}, "project": "mock-project",
                         "model": "mock-model-a", "description": "scenario:noop"}}},
        })
        cleanup.add(lambda: ctx.env.cluster.delete_kind("cronjob", cron, ns),
                    "cronjob " + cron)
        ctx.env.rest.post_json("/api/v1/namespaces/%s/cronjobs/%s/trigger" % (ns, cron), {})
        _wait_event(ctx, "cronjob", cron, "Triggered")
        jobs = ctx.env.cluster.list_labeled("job", ns, "kubeadp.io/cronjob", cron)
        jname = (jobs[0].get("metadata") or {}).get("name", "") if jobs else ""
        jobj = ctx.env.cluster.get("job", jname, ns) or {} if jname else {}
        jlabs = (jobj.get("metadata") or {}).get("labels") or {}
        ctx.prove("kubeadp_io", "kubeadp.io/job",
                  jlabs.get("kubeadp.io/job"), jname,
                  label="j599.job.label")


CASES = [
    CaseSpec("J599-01", "Agent steady-state, quota, hosts-block, engine-change and events",
             "conditions", "EngineSetupRequired, InstructionsLoaded, QuotaOK, WorkerSyncStale, HostsChangeBlocked, EngineValid, UserSuspended, TeamNotFound",
             run=_case_agent_conditions_and_events),
    CaseSpec("J599-02", "AgentSession Applied, Synchronized, ShareReady and ProjectNotAttached",
             "conditions", "Session conditions across attached/unattached projects and pause",
             run=_case_session_conditions),
    CaseSpec("J599-03", "AgentTemplate ConfigValid valid and invalid projects",
             "conditions", "ValidWorkerConfig and InvalidProjects",
             run=_case_template_conditions),
    CaseSpec("J599-04", "Events Queued, Stopped, Triggered, QuotaOverride and quota/job keys",
             "conditions", "ServerReady/ServerHealthy not ready, quota-warning/override/job keys",
             run=_case_events_and_keys),
]
