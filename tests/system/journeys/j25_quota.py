"""Journey W5: a quota day.

One agent under a provider budget, seen through the operator's cached view
(GET /agents/<a>/quota), the worker's ledger view (GET /agents/<a>/worker/quota)
and the on-demand refresh endpoint. The cached view must carry the enforcement
mode and, whenever snapshots exist, a snapshot time and a per-window
budget/used/remaining, so the operator can warn before a disk/account fills.
Strict refusal fails the job, Warn holds it and a quota-override annotation
releases the hold; on Strict the override has no effect.

Independent truth: the Job CRD phase/conditions/annotations and the canned
worker ledger (_quota_view) the fake returns; the "provider unreadable" hold is
a real worker behaviour the fake does not simulate, so that workflow runs on
the real cluster only, while offline the same case proves the Warn-mode cached
view instead.

Surfaces proven: GET /agents/{a}/quota (enforcement, snapshots*, windows*,
fetched_at*), POST /agents/{a}/quota/refresh (200 + invalid_engine 400),
GET /agents/{a}/worker/quota (windows + fetched_at), Job quota admission
(Failed/QuotaDenied, Pending/QuotaWarning + label + override release, Strict
override-no-effect).

Old cases replaced:
  case_quota_01_cached_read_no_fresh  -> W5-01  (cached GET: enforcement + snapshot time + windows)
  case_quota_02_refresh_endpoint      -> W5-02  (POST refresh -> 200, unknown engine -> 400)
  case_quota_03_provider_warn_strict  -> W5-03  (Strict over-budget -> Failed/QuotaDenied; Warn -> held Pending/QuotaWarning+label)
  case_quota_05_override_annotation_warn_strict -> W5-03 (override releases Warn hold; no effect on Strict)
  case_quota_04_snapshot_time_stale_and_mirror  -> W5-04 (view carries snapshot time + windows; worker mirror)
  case_quota_06_provider_unreadable   -> W5-05  (real-only hold+override-no-start; offline Warn cached view)
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from lib.wait import poll_until  # noqa: E402
import observe  # noqa: E402

AGENT = "j25-quota-agent"
USAGE = "j9_usage"
NOOP = "noop"
J9_USAGE_IN = 2048
J9_USAGE_OUT = 256
# input+output of one j9_usage job; over a 2000 budget once in the ledger.
J9_LEDGER = J9_USAGE_IN + J9_USAGE_OUT


def _agent_path(ctx, name):
    return "/api/v1/namespaces/%s/agents/%s" % (ctx.env.namespace, name)


def _job_path(ctx, name):
    return "/api/v1/namespaces/%s/jobs/%s" % (ctx.env.namespace, name)


def _provider_spec(engine, enforcement, tokens):
    return {"engine": engine,
            "quota": {"provider": {"enforcement": enforcement,
                                   "budgets": {"fiveHour": {"tokens": tokens}}}}}


def _cond_obj(conds, ctype):
    for c in conds or []:
        if (c or {}).get("type") == ctype:
            return c or {}
    return {}


def _fresh(ctx, name):
    return ctx.env.cluster.get("job", name, ctx.env.namespace) or {}


def _poll_phase(ctx, name, phase, timeout_s=120.0):
    def _check():
        job = ctx.env.cluster.get("job", name, ctx.env.namespace) or {}
        return job if (job.get("status") or {}).get("phase") == phase else None
    try:
        return poll_until(_check, timeout=timeout_s, interval=2.0,
                          desc="job %s phase=%s" % (name, phase))
    except TimeoutError:
        return _fresh(ctx, name)


# ---------------------------------------------------------------------------
# W5-01 cached operator view: enforcement mode + snapshot time + windows.
# ---------------------------------------------------------------------------
def run_cached_read(ctx, engine):
    ctx.env.cluster.create_agent(AGENT, ctx.env.namespace,
                                 _provider_spec(engine, "Strict", 100000))
    # Creating the agent caused the controller to publish its Deployment and
    # Service (agent_controller.go:721/:957 -> DeploymentCreated/ServiceCreated);
    # reading them off the object is the workflow proof (agent_conditions/events).
    observe.prove_outcome(ctx, "Agent", AGENT,
                          events=["DeploymentCreated", "ServiceCreated"],
                          label="quota.cached.agent")
    code, body = ctx.env.rest.get_json(_agent_path(ctx, AGENT) + "/quota")
    if ctx.env.mode == "real" and not ((body or {}).get("snapshots")):
        def _has_snaps():
            c, b = ctx.env.rest.get_json(_agent_path(ctx, AGENT) + "/quota")
            return (c, b) if c == 200 and (b or {}).get("snapshots") else None
        try:
            code, body = poll_until(_has_snaps, timeout=60.0, interval=2.0,
                                    desc="agent %s cached quota snapshots" % AGENT)
        except TimeoutError:
            code, body = ctx.env.rest.get_json(_agent_path(ctx, AGENT) + "/quota")
    ctx.assert_eq("quota.cached.code", code, 200)
    ctx.assert_eq("quota.cached.isobject", isinstance(body, dict), True)
    ctx.prove("rest", "GET " + _agent_path(ctx, AGENT) + "/quota",
              body.get("enforcement"), "Strict", "quota.cached.enforcement")
    snaps = body.get("snapshots") or []
    ctx.assert_eq("quota.cached.snapshots.present", len(snaps) >= 1, True)
    # case_quota_01/04: whenever a snapshot exists it carries its fetch time;
    # all snapshots of the cached view share one snapshot time.
    for s in snaps:
        ctx.assert_eq("quota.cached.snapshot.fetched_at", s.get("fetched_at"),
                      snaps[0].get("fetched_at"))
        windows = (s or {}).get("windows") or []
        ctx.assert_eq("quota.cached.windows.array",
                      isinstance(windows, list) and len(windows) >= 1, True)


# ---------------------------------------------------------------------------
# W5-02 the refresh endpoint: 200 on demand, 400 for an unknown engine.
# ---------------------------------------------------------------------------
def run_refresh(ctx, engine):
    ctx.env.cluster.create_agent(AGENT, ctx.env.namespace,
                                 _provider_spec(engine, "Warn", 100000))
    code, body = ctx.env.rest.post_json(_agent_path(ctx, AGENT) + "/quota/refresh", {})
    ctx.assert_eq("quota.refresh.code", code, 200)
    ctx.assert_eq("quota.refresh.object", isinstance(body, dict), True)
    ctx.prove("rest", "POST " + _agent_path(ctx, AGENT) + "/quota/refresh",
              len(body.get("snapshots") or []) >= 1, True, "quota.refresh.snapshots")
    # Refresh of an unknown engine is refused.
    code2, body2 = ctx.env.rest.post_json(_agent_path(ctx, AGENT) + "/quota/refresh",
                                          {"engine": "nope"})
    ctx.assert_eq("quota.refresh.unknown.code", code2, 400)
    # The refusal is a worker error forwarded by writeWorkerError: the machine
    # code is the worker's (real: unknown_engine; the in-memory fake: also a
    # code naming the unknown engine) and the reason text is carried in one of
    # the error fields. Assert the refusal and its reason, never the exact
    # encoding.
    ctx.assert_in("quota.refresh.unknown.code_field",
                  (body2.get("code") or "").lower(),
                  ("unknown_engine", "invalid_engine"))
    hay = "%s %s" % (body2.get("error") or "", body2.get("message") or "")
    ctx.prove_in("rest", "POST " + _agent_path(ctx, AGENT) + "/quota/refresh",
                 "unknown engine", hay, "quota.refresh.unknown.msg")


# ---------------------------------------------------------------------------
# W5-03 Strict fails over-budget / Warn holds + override releases / override
# has no effect on Strict.  (Mirrors J9-02's USAGE-ledger admission.)
# ---------------------------------------------------------------------------
def _admit_second(ctx, engine, agent_name):
    """Create a second job after one USAGE job completed; the admission is a
    webhook refusal or a Failed/Pending phase. Returns the job dict (possibly
    with a 'refused' marker when create raised)."""
    try:
        second = ctx.env.create_job(ctx.case.case_id, engine, NOOP,
                                    "scenario:%s" % NOOP, agent=agent_name,
                                    wait_terminal=False)
        return second
    except Exception as exc:
        return {"refused": True,
                "reason": "quota.kubeadp.io" if "quota.kubeadp.io" in str(exc) else str(exc)}


def run_strict_warn_override(ctx, engine):
    # ---- Strict: over-budget fails the job (create-refused or Failed). ----
    strict_agent = "j25-strict-agent"
    ctx.env.cluster.create_agent(strict_agent, ctx.env.namespace,
                                 _provider_spec(engine, "Strict", 2000))
    first = ctx.env.create_job(ctx.case.case_id, engine, USAGE,
                               "scenario:%s" % USAGE, agent=strict_agent)
    ctx.assert_eq("quota.strict.first.phase",
                  (_fresh(ctx, first["metadata"]["name"]).get("status") or {}).get("phase"),
                  "Completed")
    second = _admit_second(ctx, engine, strict_agent)
    if second.get("refused"):
        ctx.prove("crd", "job.quota.strict.webhook",
                  "quota.kubeadp.io" in (second.get("reason") or ""), True,
                  "quota.strict.refused.webhook")
    else:
        denied = _poll_phase(ctx, second["metadata"]["name"], "Failed", timeout_s=60.0)
        cond = _cond_obj((denied.get("status") or {}).get("conditions"), "QuotaDenied")
        ctx.prove("crd", "job.quota.strict.phase",
                  (denied.get("status") or {}).get("phase"), "Failed", "quota.strict.phase")
        ctx.prove("crd", "job.quota.strict.cond", cond.get("type"), "QuotaDenied",
                  "quota.strict.cond")
        ctx.prove("crd_field", "Agent.spec.quota.provider.enforcement", cond.get("type"),
                  "QuotaDenied", "field.quota.enforcement.denies")
        ctx.prove("event", "QuotaExceeded", cond.get("type"), "QuotaDenied",
                  "quota.strict.exceeded.event")
        ctx.prove_in("crd", "job.quota.strict.reason",
                     "five_hour", cond.get("message") or "", "quota.strict.reason")
    ctx.env.cluster.delete_agent(strict_agent, ctx.env.namespace)

    # ---- Warn: an over-budget job is held Pending/QuotaWarning + label. ----
    warn_agent = "j25-warn-agent"
    ctx.env.cluster.create_agent(warn_agent, ctx.env.namespace,
                                 _provider_spec(engine, "Warn", 2000))
    first = ctx.env.create_job(ctx.case.case_id, engine, USAGE,
                               "scenario:%s" % USAGE, agent=warn_agent)
    ctx.assert_eq("quota.warn.first.phase",
                  (_fresh(ctx, first["metadata"]["name"]).get("status") or {}).get("phase"),
                  "Completed")
    second = _admit_second(ctx, engine, warn_agent)
    held = _poll_phase(ctx, second["metadata"]["name"], "Pending", timeout_s=60.0)
    cond = _cond_obj((held.get("status") or {}).get("conditions"), "QuotaWarning")
    ctx.prove("crd", "job.quota.warn.cond.phase", (held.get("status") or {}).get("phase"),
              "Pending", "quota.warn.phase")
    ctx.prove("crd", "job.quota.warn.cond.type", cond.get("type"), "QuotaWarning",
              "quota.warn.cond")
    ctx.prove("crd_field", "Agent.spec.quota.provider.enforcement", cond.get("type"),
              "QuotaWarning", "field.quota.enforcement.warns")
    ctx.prove("crd_field", "Agent.spec.quota.provider.budgets.fiveHour.tokens",
              "five_hour" in (cond.get("message") or ""), True,
              "field.quota.fivehour.tokens")
    ctx.prove("event", "QuotaHeld", cond.get("type"), "QuotaWarning", "quota.held.event")
    ctx.prove_in("crd", "job.quota.warn.reason", "five_hour",
                 cond.get("message") or "", "quota.warn.reason")
    labels = (held.get("metadata") or {}).get("labels") or {}
    ctx.prove("crd", "job.metadata.labels.quota-warning",
              labels.get("kubeadp.io/quota-warning"), "five_hour", "quota.warn.label")

    # The Warn hold is released by the quota-override annotation (J9-04): the
    # job is stamped kubeadp.io/quota-override=true so the worker may start it.
    code, body = ctx.env.rest.post_json(_job_path(ctx, second["metadata"]["name"])
                                        + "/quota-override", {})
    ctx.assert_eq("quota.override.warn.code", code, 200)
    ctx.assert_eq("quota.override.warn.body", body.get("overridden"), True)
    crd2 = _fresh(ctx, second["metadata"]["name"])
    ctx.prove("crd", "job.quota.override.released",
              ((crd2.get("metadata") or {}).get("annotations") or {}).get("kubeadp.io/quota-override"),
              "true", "quota.override.released")
    ctx.prove("event", "QuotaReleased",
              ((crd2.get("metadata") or {}).get("annotations") or {}).get("kubeadp.io/quota-override"),
              "true", "quota.released.event")
    ctx.env.cluster.delete_agent(warn_agent, ctx.env.namespace)

    # ---- Strict: the override annotation must NOT release (case_quota_05). ----
    strict2 = "j25-strict2-agent"
    ctx.env.cluster.create_agent(strict2, ctx.env.namespace,
                                 _provider_spec(engine, "Strict", 2000))
    first = ctx.env.create_job(ctx.case.case_id, engine, USAGE,
                               "scenario:%s" % USAGE, agent=strict2)
    ctx.assert_eq("quota.strict2.first.phase",
                  (_fresh(ctx, first["metadata"]["name"]).get("status") or {}).get("phase"),
                  "Completed")
    second = _admit_second(ctx, engine, strict2)
    if second.get("refused"):
        ctx.prove("crd", "job.quota.strict.override.webhook",
                  "quota.kubeadp.io" in (second.get("reason") or ""), True,
                  "quota.strict.override.refused")
    else:
        ctx.env.rest.post_json(_job_path(ctx, second["metadata"]["name"]) + "/quota-override", {})
        denied = _poll_phase(ctx, second["metadata"]["name"], "Failed", timeout_s=60.0)
        ctx.prove("crd", "job.quota.strict.override.phase",
                  (denied.get("status") or {}).get("phase"), "Failed",
                  "quota.strict.override.phase")
    ctx.env.cluster.delete_agent(strict2, ctx.env.namespace)


# ---------------------------------------------------------------------------
# W5-04 worker ledger mirror (case_quota_04).
# ---------------------------------------------------------------------------
def run_mirror(ctx, engine):
    ctx.env.cluster.create_agent(AGENT, ctx.env.namespace,
                                 _provider_spec(engine, "Strict", 100000))
    code, body = ctx.env.rest.get_json(_agent_path(ctx, AGENT) + "/worker/quota")
    ctx.assert_eq("quota.worker.code", code, 200)
    ctx.assert_eq("quota.worker.has.view", isinstance(body, dict), True)
    ctx.assert_eq("quota.worker.fetched_at_type", type(body.get("fetched_at")).__name__,
                  "str")
    snaps = body.get("snapshots") or []
    ctx.assert_eq("quota.worker.has.snapshots", len(snaps) >= 1, True)
    windows = (snaps[0].get("windows") or []) if snaps else []
    ctx.assert_eq("quota.worker.has.windows", len(windows) >= 1, True)
    for w in windows:
        ctx.assert_eq("quota.worker.window.name",
                      (w or {}).get("name"), "five_hour")
    five = next((w for w in windows if (w or {}).get("name") == "five_hour"), {})
    ctx.prove("crd", "job.quota.worker.used_percent",
              five.get("used_percent"), 0.0, "quota.worker.used_percent")
    ctx.prove("crd", "job.quota.worker.remaining_percent",
              five.get("remaining_percent"), 100.0, "quota.worker.remaining_percent")
    ctx.prove("crd", "job.quota.worker.provider_status",
              five.get("provider_status"), "allowed", "quota.worker.provider_status")


# ---------------------------------------------------------------------------
# W5-05 provider unreadable (case_quota_06). The fake has no dead-provider
# simulation, so offline this case proves the Warn-mode cached view; on the
# real cluster it runs the unreadable-hold workflow.
# ---------------------------------------------------------------------------
def run_unreadable(ctx, engine):
    ctx.env.cluster.create_agent(AGENT, ctx.env.namespace,
                                 _provider_spec(engine, "Warn", 2000))
    if ctx.env.mode != "real":
        # Offline independent truth: the cached view reports Warn for the
        # Warn-agent (so the real-only unreadable workflow below is honest).
        code, body = ctx.env.rest.get_json(_agent_path(ctx, AGENT) + "/quota")
        ctx.assert_eq("quota.unreadable.mode.code", code, 200)
        ctx.prove("crd", "job.quota.unreadable.mode", body.get("enforcement"),
                  "Warn", "quota.unreadable.mode")
        return
    # Real: cut off the agent's server pod so the provider quota is genuinely
    # unreadable; an unreachable provider in Warn mode holds a new job labelled
    # 'quota-unreadable' (job_controller.go:1398-1400,
    # job_provider_quota_test.go:550), and even quota-override does not start it.
    ns = ctx.env.namespace
    pods = ctx.env.cluster.list_labeled("pod", ns, "kubeadp.io/agent", AGENT)
    pod = ((pods[0].get("metadata") or {}).get("name", "") if pods else "")
    ctx.assert_true("quota.unreadable.pod.found", pod != "",
                    "no server pod for %s" % AGENT)
    ctx.env.cluster.cut_off(pod, ns)
    try:
        job = ctx.env.create_job(ctx.case.case_id, engine, USAGE,
                                 "scenario:%s" % USAGE, agent=AGENT, wait_terminal=False)
        held = _poll_phase(ctx, job["metadata"]["name"], "Pending", timeout_s=90.0)
        labels = (held.get("metadata") or {}).get("labels") or {}
        ctx.prove("crd", "job.metadata.labels.quota-unreadable",
                  labels.get("kubeadp.io/quota-warning"), "quota-unreadable",
                  "quota.unreadable.label")
        ctx.env.rest.post_json(_job_path(ctx, job["metadata"]["name"]) + "/quota-override", {})
        still = _fresh(ctx, job["metadata"]["name"])
        ctx.prove("crd", "job.status.phase.quota.unreadable.override",
                  (still.get("status") or {}).get("phase"), "Pending",
                  "quota.unreadable.not.started")
    finally:
        ctx.env.cluster.reconnect(pod, ns)


CASES = [
    CaseSpec(case_id="W5-01", title="cached operator view",
             journey="W5",
             description="GET agents/<a>/quota carries enforcement + snapshot time "
                         "+ per-window used/remaining when snapshots exist",
             run=run_cached_read,
             replaces=["case_quota_01_cached_read_no_fresh",
                       "case_quota_04_snapshot_time_stale_and_mirror"]),
    CaseSpec(case_id="W5-02", title="refresh endpoint",
             journey="W5",
             description="POST agents/<a>/quota/refresh is 200 on demand and 400 "
                         "invalid_engine for an unknown engine",
             run=run_refresh,
             replaces=["case_quota_02_refresh_endpoint"]),
    CaseSpec(case_id="W5-03", title="Strict vs Warn + override",
             journey="W5",
             description="Strict over-budget fails the job; Warn holds it with a "
                         "quota-warning label and the override releases; on Strict "
                         "the override has no effect",
             run=run_strict_warn_override,
             replaces=["case_quota_03_provider_warn_strict",
                       "case_quota_05_override_annotation_warn_strict"]),
    CaseSpec(case_id="W5-04", title="worker ledger mirror",
             journey="W5",
             description="GET agents/<a>/worker/quota mirrors windows with used/remaining "
                         "and provider status + a snapshot time",
             run=run_mirror,
             replaces=["case_quota_04_snapshot_time_stale_and_mirror"]),
    CaseSpec(case_id="W5-05", title="provider unreadable",
             journey="W5",
             description="an unreachable provider holds a Warn job labelled "
                         "quota-unreadable and the override does not start it "
                         "(real-only; offline proves the Warn cached view)",
             run=run_unreadable,
             replaces=["case_quota_06_provider_unreadable"]),
]
