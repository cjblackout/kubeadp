"""Journey J9: quota & usage.

The operator admits a Job against the Agent's provider quota (spec.quota.provider)
and the usage the model reported. The ledger counts input + output tokens;
thinking and cache are not billed. In strict mode an over-budget Job is denied
(Failed / QuotaDenied); in warn mode it is held (Pending / QuotaWarning) until
a quota-override annotation releases it; in audit mode it runs and the would-deny
reasons are recorded. The worker's /quota view reports the ledger math
(used/remaining percent, provider_status) and the mode-dependent decision.

Every case asserts the outcome against independent truth: the scripted
scenario's reported usage and the Agent's configured budget, both read as data.
"""

from __future__ import annotations

import observe

from framework import CaseSpec
from truth import job_worker

USAGE = "j9_usage"
NOOP = "noop"

# The scripted usage the model reports for j9_usage (input+output = ledger).
J9_USAGE_IN = 2048
J9_USAGE_OUT = 256
J9_LEDGER = J9_USAGE_IN + J9_USAGE_OUT  # 2304 tokens
# The scripted usage the model reports for the noop scenario (tests/system/
# mocks/scenarios.py).
J9_NOOP_IN = 10
J9_NOOP_OUT = 5


def _cond(conds, ctype, reason=None) -> dict:
    for c in conds or []:
        if (c or {}).get("type") == ctype and (
                reason is None or (c or {}).get("reason") == reason):
            return c or {}
    return {}


def _fresh(ctx, name: str) -> dict:
    return ctx.env.cluster.get("job", name, ctx.env.namespace) or {}


def _job_path(ctx, name: str) -> str:
    return "/api/v1/namespaces/%s/jobs/%s" % (ctx.env.namespace, name)


def _agent_path(ctx, name: str) -> str:
    return "/api/v1/namespaces/%s/agents/%s" % (ctx.env.namespace, name)


def _provider_spec(engine: str, enforcement: str, tokens: int) -> dict:
    return {"engine": engine, "quota": {"provider": {"enforcement": enforcement,
                                    "budgets": {"fiveHour": {"tokens": tokens}}}}}


# ---------------------------------------------------------------------------
# J9-01 the worker's tokenUsage is what the model reported
# ---------------------------------------------------------------------------
def run_usage_reported(ctx, engine):
    ns = ctx.env.namespace
    agent = ctx.env.cluster.create_agent("j9-plain-" + engine, ns, {"engine": engine})
    job = ctx.env.create_job(ctx.case.case_id, engine, USAGE, "scenario:%s" % USAGE, agent="j9-plain-" + engine)
    name = job["metadata"]["name"]
    crd = _fresh(ctx, name)
    ctx.assert_eq("job.phase", crd.get("status", {}).get("phase"), "Completed")
    worker = job_worker(crd)
    usage = worker.get("usage") or {}
    # Independent truth: the scenario's reported input/output tokens.
    ctx.assert_eq("usage.input", usage.get("input"), J9_USAGE_IN)
    ctx.assert_eq("usage.output", usage.get("output"), J9_USAGE_OUT)


# ---------------------------------------------------------------------------
# J9-02 strict mode denies with the usage the model reported
# ---------------------------------------------------------------------------
def run_strict_deny(ctx, engine):
    ns = ctx.env.namespace
    agent_name = "j9-strict-" + engine
    # Budget 2000 < the 2304 the first job's model reports.
    ctx.env.cluster.create_agent(agent_name, ns, _provider_spec(engine, "Strict", 2000))
    first = ctx.env.create_job(ctx.case.case_id, engine, USAGE, "scenario:%s" % USAGE, agent=agent_name)
    f1 = _fresh(ctx, first["metadata"]["name"])
    ctx.assert_eq("first.phase", f1.get("status", {}).get("phase"), "Completed")
    # The second job is checked against the ledger (2304) and denied: on
    # creation when the operator knows the usage already, else before the start.
    try:
        second = ctx.env.create_job(ctx.case.case_id, engine, NOOP, "scenario:%s" % NOOP, agent=agent_name)
    except Exception as exc:
        ctx.assert_in("second.refused.webhook", "quota.kubeadp.io", str(exc))
        ctx.assert_in("second.refused.reason", "five-hour quota", str(exc))
        return
    crd = _fresh(ctx, second["metadata"]["name"])
    status = crd.get("status", {})
    ctx.assert_eq("second.phase", status.get("phase"), "Failed")
    cond = _cond(status.get("conditions"), "QuotaDenied", "ProviderQuotaDenied")
    ctx.assert_eq("second.denied.cond", cond.get("type"), "QuotaDenied")
    ctx.assert_in("second.denied.reason", "five_hour", cond.get("message", ""))
    observe.prove_outcome(ctx, "job", second["metadata"]["name"],
                          events=["QuotaDenied"],
                          conditions=[("QuotaDenied", "True", "ProviderQuotaDenied")],
                          finalizers=["kubeadp.io/worker-job"],
                          label="j9.outcome")


# ---------------------------------------------------------------------------
# J9-03 strict mode admits under budget
# ---------------------------------------------------------------------------
def run_strict_allow(ctx, engine):
    ns = ctx.env.namespace
    agent_name = "j9-strict-ok-" + engine
    # Budget 100000 >> the 2304 the first job's model reports.
    ctx.env.cluster.create_agent(agent_name, ns, _provider_spec(engine, "Strict", 100000))
    first = ctx.env.create_job(ctx.case.case_id, engine, USAGE, "scenario:%s" % USAGE, agent=agent_name)
    f1 = _fresh(ctx, first["metadata"]["name"])
    ctx.assert_eq("first.phase", f1.get("status", {}).get("phase"), "Completed")
    snap = observe.snapshot_metrics(ctx, sources=("controller", "agent"),
                                agent=agent_name, engine=engine)
    second = ctx.env.create_job(ctx.case.case_id, engine, NOOP, "scenario:%s" % NOOP, agent=agent_name)
    crd = _fresh(ctx, second["metadata"]["name"])
    status = crd.get("status", {})
    ctx.assert_eq("second.phase", status.get("phase"), "Completed")
    # The job really ran: the worker reports the noop scenario's usage.
    usage = (job_worker(crd).get("usage")) or {}
    ctx.assert_eq("second.usage.input", usage.get("input"), J9_NOOP_IN)
    ctx.assert_eq("second.usage.output", usage.get("output"), J9_NOOP_OUT)
    ctx.assert_eq("second.no-deny", _cond(status.get("conditions"), "QuotaDenied"), {})
    observe.prove_outcome(ctx, "job", second["metadata"]["name"],
                          conditions=[("Succeeded", "True", "Completed")],
                          finalizers=["kubeadp.io/worker-job"],
                          before=snap,
                          metrics=(("controller", "kubeadp_jobs_total", 1),
                                   ("server", "kubeadp_quota_decisions_total", 1),
                                   ("agent", "agent_requests_total", 1)),
                          agent=agent_name, engine=engine, label="j9.outcome")


# ---------------------------------------------------------------------------
# J9-04 warn mode holds, then a quota-override releases
# ---------------------------------------------------------------------------
def run_warn_hold_override(ctx, engine):
    ns = ctx.env.namespace
    agent_name = "j9-warn-" + engine
    ctx.env.cluster.create_agent(agent_name, ns, _provider_spec(engine, "Warn", 2000))
    first = ctx.env.create_job(ctx.case.case_id, engine, USAGE, "scenario:%s" % USAGE, agent=agent_name)
    f1 = _fresh(ctx, first["metadata"]["name"])
    ctx.assert_eq("first.phase", f1.get("status", {}).get("phase"), "Completed")
    # a held job never finishes on its own: do not wait for a terminal phase
    second = ctx.env.create_job(ctx.case.case_id, engine, NOOP, "scenario:%s" % NOOP, agent=agent_name,
                                wait_terminal=False)
    name = second["metadata"]["name"]
    crd = _fresh(ctx, name)
    status = crd.get("status", {})
    ctx.assert_eq("second.phase", status.get("phase"), "Pending")
    ctx.assert_eq("second.label", (crd.get("metadata", {}).get("labels") or {}).get("kubeadp.io/quota-warning"), "five_hour")
    ctx.assert_eq("second.held.cond", _cond(status.get("conditions"), "QuotaWarning", "HeldForQuota").get("type"), "QuotaWarning")
    code, body = ctx.env.rest.post_json(_job_path(ctx, name) + "/quota-override", {})
    ctx.assert_eq("override.code", code, 200)
    ctx.prove("rest", "POST " + _job_path(ctx, name) + "/quota-override",
              (body or {}).get("overridden"), True, "override.body")
    crd2 = _fresh(ctx, name)
    ctx.assert_eq("override.ann", (crd2.get("metadata", {}).get("annotations") or {}).get("kubeadp.io/quota-override"), "true")
    observe.prove_outcome(ctx, "job", name,
                          events=["QuotaOverride"],
                          conditions=[("QuotaWarning", "True", "HeldForQuota")],
                          labels=["kubeadp.io/quota-warning"],
                          annotations=["kubeadp.io/quota-override"],
                          finalizers=["kubeadp.io/worker-job"],
                          label="j9.outcome")


# ---------------------------------------------------------------------------
# J9-05 audit mode runs and stamps the would-deny reasons
# ---------------------------------------------------------------------------
def run_audit_runs_stamps(ctx, engine):
    ns = ctx.env.namespace
    agent_name = "j9-audit-" + engine
    ctx.env.cluster.create_agent(agent_name, ns, _provider_spec(engine, "Audit", 2000))
    first = ctx.env.create_job(ctx.case.case_id, engine, USAGE, "scenario:%s" % USAGE, agent=agent_name)
    f1 = _fresh(ctx, first["metadata"]["name"])
    ctx.assert_eq("first.phase", f1.get("status", {}).get("phase"), "Completed")
    second = ctx.env.create_job(ctx.case.case_id, engine, NOOP, "scenario:%s" % NOOP, agent=agent_name)
    crd = _fresh(ctx, second["metadata"]["name"])
    status = crd.get("status", {})
    ctx.assert_eq("second.phase", status.get("phase"), "Completed")
    audit = (crd.get("metadata", {}).get("annotations") or {}).get("kubeadp.io/quota-audit", "")
    ctx.assert_in("second.audit.reason", "five_hour", audit)
    ctx.prove_in("kubeadp_io", "kubeadp.io/quota-audit", "kubeadp.io/quota-audit",
                 sorted((crd.get("metadata", {}).get("annotations") or {})),
                 "io.quota.audit")


# ---------------------------------------------------------------------------
# J9-06 the worker's /quota reports the ledger math and decision
# ---------------------------------------------------------------------------
def run_worker_quota_ledger(ctx, engine):
    ns = ctx.env.namespace
    agent_name = "j9-ledger-%s" % engine
    # Budget 2304 == the usage the first job's model reports -> 100% used.
    ctx.env.cluster.create_agent(agent_name, ns, _provider_spec(engine, "Strict", J9_LEDGER))
    first = ctx.env.create_job(ctx.case.case_id, engine, USAGE, "scenario:%s" % USAGE, agent=agent_name)
    f1 = _fresh(ctx, first["metadata"]["name"])
    ctx.assert_eq("first.phase", f1.get("status", {}).get("phase"), "Completed")
    code, body = ctx.env.rest.get_json(_agent_path(ctx, agent_name) + "/worker/quota")
    ctx.assert_eq("quota.code", code, 200)
    snaps = (body or {}).get("snapshots") or []
    snap = snaps[0] if snaps else {}
    ctx.prove("rest", "GET " + _agent_path(ctx, agent_name) + "/worker/quota",
              snap.get("source"), "ledger", "snap.source")
    ctx.prove("rest", "GET " + _agent_path(ctx, agent_name) + "/worker/quota",
              snap.get("engine"), engine, "snap.engine")
    wins = snap.get("windows") or []
    five = next((w for w in wins if (w or {}).get("name") == "five_hour"), {})
    ctx.prove("rest", "GET " + _agent_path(ctx, agent_name) + "/worker/quota",
              five.get("used_percent"), 100.0, "five.used")
    ctx.prove("rest", "GET " + _agent_path(ctx, agent_name) + "/worker/quota",
              five.get("remaining_percent"), 0.0, "five.remaining")
    ctx.prove("rest", "GET " + _agent_path(ctx, agent_name) + "/worker/quota",
              five.get("provider_status"), "rejected", "five.status")
    decision = (body or {}).get("decision") or {}
    # the worker's own quota endpoint spells the mode in lower case
    ctx.prove("rest", "GET " + _agent_path(ctx, agent_name) + "/worker/quota",
              decision.get("mode"), "strict", "decision.mode")
    ctx.prove("rest", "GET " + _agent_path(ctx, agent_name) + "/worker/quota",
              decision.get("would_deny"), True, "decision.would_deny")
    ctx.prove("rest", "GET " + _agent_path(ctx, agent_name) + "/worker/quota",
              decision.get("allowed"), False, "decision.allowed")


CASES = [
    CaseSpec(case_id="J9-01", title="usage reported = model-reported tokens",
             journey="J9", description="the worker's tokenUsage input/output match the scripted scenario",
             run=run_usage_reported),
    CaseSpec(case_id="J9-02", title="strict budget deny with reported usage",
             journey="J9", description="a strict over-budget Job is Failed/QuotaDenied; the reason names the window",
             run=run_strict_deny),
    CaseSpec(case_id="J9-03", title="strict admits under budget",
             journey="J9", description="a strict within-budget Job runs Completed with no QuotaDenied",
             run=run_strict_allow),
    CaseSpec(case_id="J9-04", title="warn holds then quota-override releases",
             journey="J9", description="a warn over-budget Job is Pending/labeled; the override sets the annotation",
             run=run_warn_hold_override),
    CaseSpec(case_id="J9-05", title="audit runs and stamps would-deny reasons",
             journey="J9", description="an audit over-budget Job runs Completed and carries the quota-audit annotation",
             run=run_audit_runs_stamps),
    CaseSpec(case_id="J9-06", title="worker /quota ledger math + decision",
             journey="J9", description="the worker's /quota reports the ledger used/remaining and the strict decision",
             run=run_worker_quota_ledger),
]
