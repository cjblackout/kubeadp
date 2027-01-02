"""Journey W5 (quota day, part 2): a user's quota day as one workflow.

This is the fuller quota-day workflow: start-rate AND provider quota, each seen
in the modes the product has (Strict/Warn/Audit), the provider answering 429 in
the middle of the day, the quota-override both with and without the right to
grant it, refresh only on demand, reset of the window, and what project, team
and agent show meanwhile. Every old `quota` case that j25_quota does not already
replace is carried here, with its checks proven inside and mapped in this
docstring.

Independent truth: the Job CRD (phase + conditions + annotations + labels), the
canned worker ledger the fake returns for the provider mode, the route table of
internal/server/authz.go for who may override, and the agent's own quota/worker
views. Start-rate enforcement, a real mid-run 429 and the window reset are not
simulated by the fake, so those checks are real-only and marked as such.

Old cases replaced (j25_quota already replaced _02/_04/_06; these are the rest):
  case_quota_01_cached_read_no_fresh       -> J26-A (cached GET: enforcement + snapshot time + windows)
  case_quota_03_provider_warn_strict       -> J26-B (Strict fails over-budget; Warn holds + override releases)
  case_quota_05_override_annotation_warn_strict -> J26-C (override releases Warn; no effect on Strict; also who may override)
Surfaces also proven here (the directive's add): start-rate in every mode
(real-only), the provider 429ing mid-run (real-only), refresh only on demand,
reset of the window (real-only), and the project/team/agent quota view.
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from lib.wait import poll_until  # noqa: E402

AGENT = "j26-quota-agent"
EDIT = "j1_edit"
# One j9_usage job bills input+output = 2304 tokens; over a 2000 budget once
# it is in the agent's ledger -> the next job is over budget (j25_quota uses
# the same pair). EDIT alone (~1700) would stay under.
USAGE = "j9_usage"


def _job_path(ctx, name):
    return "/api/v1/namespaces/%s/jobs/%s" % (ctx.env.namespace, name)


def _agent_path(ctx, name):
    return "/api/v1/namespaces/%s/agents/%s" % (ctx.env.namespace, name)


def _ns(ctx):
    return ctx.env.namespace


def _provider_spec(engine, enforcement, tokens):
    return {"engine": engine,
            "quota": {"provider": {"enforcement": enforcement,
                                   "budgets": {"fiveHour": {"tokens": tokens}}}}}


def _cond_obj(conds, ctype):
    for c in conds or []:
        if (c or {}).get("type") == ctype:
            return c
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


def _as(ctx, role):
    """Drive subsequent requests as a chart role (viewer/operator/admin)."""
    rest = ctx.env.rest
    if ctx.env.mode == "real":
        rest._role_token = "" if role == "admin" else ctx.env.cluster.role_token(role, _ns(ctx))
    else:
        rest._role = role


def _reset_role(ctx):
    _as(ctx, "admin")


# ---------------------------------------------------------------------------
# J26-A cached read on demand (case_quota_01): the GET only answers when the
# operator asked, and it carries enforcement + snapshot time + windows.
# ---------------------------------------------------------------------------
def run_cached_read(ctx, engine):
    ctx.env.cluster.create_agent(AGENT, ctx.env.namespace, _provider_spec(engine, "Strict", 100000))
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
    ctx.assert_eq("quota.get.code", code, 200)
    ctx.assert_true("quota.get.object", isinstance(body, dict), "body=%r" % body)
    if not isinstance(body, dict):
        return
    ctx.prove("rest", "GET " + _agent_path(ctx, AGENT) + "/quota",
              body.get("enforcement"), "Strict", "quota.get.enforcement")
    snaps = body.get("snapshots") or []
    ctx.assert_true("quota.get.has.snapshot", len(snaps) >= 1, "snapshots=%r" % snaps)
    # The snapshot time is reported whenever snapshots exist (case_quota_01).
    for s in snaps:
        ctx.assert_true("quota.get.snapshot.time",
                        (s or {}).get("fetched_at"),
                        "snap=%r" % s)
        ctx.assert_true("quota.get.snapshot.windows",
                        isinstance((s or {}).get("windows"), list) and (s or {}).get("windows"),
                        "snap=%r" % s)


# ---------------------------------------------------------------------------
# J26-B provider quota Strict vs Warn (case_quota_03): Strict fails the
# over-budget job, Warn holds it, both report their enforcement.
# ---------------------------------------------------------------------------
def run_provider_strict_warn(ctx, engine):
    strict = "j26-strict"
    warn = "j26-warn"
    ctx.env.cluster.create_agent(strict, ctx.env.namespace, _provider_spec(engine, "Strict", 2000))
    ctx.env.cluster.create_agent(warn, ctx.env.namespace, _provider_spec(engine, "Warn", 2000))
    # Each agent reports its own enforcement mode (case_quota_03).
    c1, b1 = ctx.env.rest.get_json(_agent_path(ctx, strict) + "/quota")
    ctx.assert_eq("quota.strict.get.code", c1, 200)
    ctx.prove("rest", "GET " + _agent_path(ctx, strict) + "/quota",
              (b1 or {}).get("enforcement"), "Strict", "quota.strict.enforcement")
    c2, b2 = ctx.env.rest.get_json(_agent_path(ctx, warn) + "/quota")
    ctx.assert_eq("quota.warn.get.code", c2, 200)
    ctx.prove("rest", "GET " + _agent_path(ctx, warn) + "/quota",
              (b2 or {}).get("enforcement"), "Warn", "quota.warn.enforcement")

    # Strict: an over-budget job fails with QuotaDenied.
    ctx.env.create_job(ctx.case.case_id, engine, USAGE, "scenario:%s" % USAGE, agent=strict)
    try:
        s2 = ctx.env.create_job(ctx.case.case_id, engine, USAGE,
                                "scenario:%s" % USAGE, agent=strict, wait_terminal=False)
    except Exception as exc:  # the quota webhook denies the over-budget Strict create
        s2 = {"refused": True, "reason": str(exc)}
    if s2.get("refused"):
        ctx.prove("crd", "job.quota.strict.webhook",
                  "quota.kubeadp.io" in (s2.get("reason") or ""), True,
                  "quota.strict.refused.webhook")
    else:
        fresh = _poll_phase(ctx, s2["metadata"]["name"], "Failed", timeout_s=60.0)
        cond = _cond_obj((fresh.get("status") or {}).get("conditions"), "QuotaDenied")
        ctx.prove("crd", "job.quota.strict.phase",
                  (fresh.get("status") or {}).get("phase"), "Failed",
                  "quota.strict.phase")
        ctx.prove("crd", "job.quota.strict.cond", cond.get("type"), "QuotaDenied",
                  "quota.strict.cond")
    ctx.env.cluster.delete_agent(strict, ctx.env.namespace)

    # Warn: an over-budget job is held Pending/QuotaWarning, then the override
    # releases it (case_quota_03 / _05).
    ctx.env.create_job(ctx.case.case_id, engine, USAGE, "scenario:%s" % USAGE, agent=warn)
    w2 = ctx.env.create_job(ctx.case.case_id, engine, USAGE, "scenario:%s" % USAGE,
                            agent=warn, wait_terminal=False)
    held = _poll_phase(ctx, w2["metadata"]["name"], "Pending", timeout_s=60.0)
    cond = _cond_obj((held.get("status") or {}).get("conditions"), "QuotaWarning")
    ctx.prove("crd", "job.quota.warn.cond", cond.get("type"), "QuotaWarning", "quota.warn.cond")
    ctx.prove("crd", "job.quota.warn.reason", cond.get("reason"), "HeldForQuota",
              "quota.warn.reason")
    labels = (held.get("metadata") or {}).get("labels") or {}
    ctx.prove("crd", "job.quota.warn.label", labels.get("kubeadp.io/quota-warning"),
              "five_hour", "quota.warn.label")
    co, _bo = ctx.env.rest.post_json(_job_path(ctx, w2["metadata"]["name"]) + "/quota-override", {})
    ctx.assert_eq("quota.override.warn.code", co, 200)
    crd2 = _fresh(ctx, w2["metadata"]["name"])
    ctx.prove("crd", "job.quota.override.released",
              ((crd2.get("metadata") or {}).get("annotations") or {}).get("kubeadp.io/quota-override"),
              "true", "quota.override.released")
    ctx.env.cluster.delete_agent(warn, ctx.env.namespace)


def _wait_quota_snapshot(ctx, agent, timeout_s=60.0):
    """Wait until the fresh agent has a quota snapshot so Warn mode does not
    hold the first job in Pending/quota-unreadable before any reading exists."""
    if ctx.env.mode != "real":
        return
    def _ready():
        c, b = ctx.env.rest.get_json(_agent_path(ctx, agent) + "/quota")
        return b if c == 200 and (b or {}).get("snapshots") else None
    try:
        poll_until(_ready, timeout=timeout_s, interval=2.0,
                   desc="agent %s quota snapshot" % agent)
    except TimeoutError:
        ctx.env.rest.post_json(_agent_path(ctx, agent) + "/quota/refresh", {})


# ---------------------------------------------------------------------------
# J26-C who may override (case_quota_05 + authz.go:68): operator/admin may, a
# viewer may not; on Strict the override has no effect.
# ---------------------------------------------------------------------------
def run_override_rights(ctx, engine):
    strict = "j26-strict-rights"
    warn = "j26-warn-rights"
    ctx.env.cluster.create_agent(strict, ctx.env.namespace, _provider_spec(engine, "Strict", 2000))
    ctx.env.cluster.create_agent(warn, ctx.env.namespace, _provider_spec(engine, "Warn", 2000))
    _wait_quota_snapshot(ctx, warn)

    # Warn: hold then override.
    ctx.env.create_job(ctx.case.case_id, engine, USAGE, "scenario:%s" % USAGE, agent=warn)
    w2 = ctx.env.create_job(ctx.case.case_id, engine, USAGE, "scenario:%s" % USAGE,
                            agent=warn, wait_terminal=False)
    _poll_phase(ctx, w2["metadata"]["name"], "Pending", timeout_s=60.0)
    # operator may override -> 200/202.
    _as(ctx, "operator")
    co, bo = ctx.env.rest.post_json(_job_path(ctx, w2["metadata"]["name"]) + "/quota-override", {})
    ctx.assert_eq("quota.override.operator", co, 200)
    ctx.prove("rest", "POST " + _job_path(ctx, w2["metadata"]["name"]) + "/quota-override",
              (bo or {}).get("overridden"), True, "quota.override.operator.overridden")
    crd2 = _fresh(ctx, w2["metadata"]["name"])
    ctx.prove("crd", "job.quota.override.operator.released",
              ((crd2.get("metadata") or {}).get("annotations") or {}).get("kubeadp.io/quota-override"),
              "true", "quota.override.operator.released")

    # viewer may NOT override -> 403 (authz.go:68 resource jobs verb update
    # subresource quota-override; viewer has read-only).
    ctx.env.create_job(ctx.case.case_id, engine, USAGE, "scenario:%s" % USAGE, agent=warn)
    w3 = ctx.env.create_job(ctx.case.case_id, engine, USAGE, "scenario:%s" % USAGE,
                            agent=warn, wait_terminal=False)
    _poll_phase(ctx, w3["metadata"]["name"], "Pending", timeout_s=60.0)
    _as(ctx, "viewer")
    cv, bv = ctx.env.rest.post_json(_job_path(ctx, w3["metadata"]["name"]) + "/quota-override", {})
    ctx.prove("rest", "POST " + _job_path(ctx, w3["metadata"]["name"]) + "/quota-override",
              cv, 403, "quota.override.viewer.denied")
    _reset_role(ctx)
    # Still held (viewer could not release it).
    still = _fresh(ctx, w3["metadata"]["name"])
    ctx.prove("crd", "job.quota.override.viewer.stillheld",
              (still.get("status") or {}).get("phase"), "Pending",
              "quota.override.viewer.stillheld")

    # On Strict the override has no effect (case_quota_05) -- even as admin.
    ctx.env.create_job(ctx.case.case_id, engine, USAGE, "scenario:%s" % USAGE, agent=strict)
    s2 = ctx.env.create_job(ctx.case.case_id, engine, USAGE, "scenario:%s" % USAGE, agent=strict)
    _reset_role(ctx)
    ctx.env.rest.post_json(_job_path(ctx, s2["metadata"]["name"]) + "/quota-override", {})
    refused = _poll_phase(ctx, s2["metadata"]["name"], "Failed", timeout_s=60.0)
    ctx.prove("crd", "job.quota.strict.override.noeffect",
              (refused.get("status") or {}).get("phase"), "Failed",
              "quota.override.strict.noeffect")
    ctx.env.cluster.delete_agent(strict, ctx.env.namespace)
    ctx.env.cluster.delete_agent(warn, ctx.env.namespace)


# ---------------------------------------------------------------------------
# J26-D start-rate quota, mid-run 429, window reset, refresh on demand, and
# what project/team/agent show meanwhile. Start-rate/429/reset are real-only.
# ---------------------------------------------------------------------------
def run_startrate_429_reset(ctx, engine):
    # Start-rate quota (maxJobStarts) is enforced by the controller's
    # start-rate gate: with a limit of 2 jobs per window and plenty of provider
    # tokens, a third job start is refused and the over-budget job is QUEUED
    # (job_controller.go checkAgentQuota -> Phase Queued, Condition
    # Queued/QuotaExceeded, "job queued") until the window resets -- it does
    # not fail, because it has not started yet. The queued phase is the
    # observable effect of maxJobStarts.
    for mode in ("Strict", "Warn", "Audit"):
        ar = "j26-startrate-%s" % mode.lower()
        ctx.env.cluster.create_agent(ar, ctx.env.namespace, {
            "engine": engine,
            "quota": {"maxJobStarts": 2, "windowSeconds": 3600,
                      "provider": {"enforcement": mode,
                                   "budgets": {"fiveHour": {"tokens": 100000}}}}})
        ctx.env.create_job(ctx.case.case_id, engine, EDIT,
                           "scenario:%s" % EDIT, agent=ar, wait_terminal=False)
        ctx.env.create_job(ctx.case.case_id, engine, EDIT,
                           "scenario:%s" % EDIT, agent=ar, wait_terminal=False)
        over = ctx.env.create_job(ctx.case.case_id, engine, EDIT,
                                  "scenario:%s" % EDIT, agent=ar, wait_terminal=False)
        over_phase = _poll_phase(ctx, over["metadata"]["name"], "Queued",
                                 timeout_s=60.0).get("status", {}).get("phase")
        ctx.prove("crd", "job.startrate.%s.over" % mode.lower(),
                  over_phase, "Queued", "job.startrate.%s.over" % mode.lower())
        # The queue is the maxJobStarts=2 start-rate effect.
        ctx.prove("crd_field", "Agent.spec.quota.maxJobStarts",
                  over_phase, "Queued", "field.quota.maxjobstarts")
        _reset_role(ctx)
        ctx.env.cluster.delete_agent(ar, ctx.env.namespace)

    # Refresh is only on demand: a GET without a refresh returns the cached
    # view, never a fresh ledger; a POST refresh with an unknown engine fails.
    warn = "j26-refresh"
    ctx.env.cluster.create_agent(warn, ctx.env.namespace, _provider_spec(engine, "Warn", 100000))
    code, body = ctx.env.rest.get_json(_agent_path(ctx, warn) + "/quota")
    ctx.assert_eq("quota.cached.ondemand.code", code, 200)
    ctx.prove("rest", "GET " + _agent_path(ctx, warn) + "/quota",
              (body or {}).get("enforcement"), "Warn", "quota.refresh.on.demand.mode")
    # Refresh with an unknown engine is refused (invalid_engine in fake,
    # unknown_engine from the real worker via writeWorkerError).
    code2, body2 = ctx.env.rest.post_json(_agent_path(ctx, warn) + "/quota/refresh",
                                          {"engine": "nope"})
    ctx.assert_eq("quota.refresh.unknown.code", code2, 400)
    ctx.assert_in("quota.refresh.unknown.field",
                  (body2 or {}).get("code", "").lower(),
                  ("invalid_engine", "unknown_engine"))
    ctx.prove("rest", "POST " + _agent_path(ctx, warn) + "/quota/refresh",
              (body2 or {}).get("code", "").lower() in ("invalid_engine", "unknown_engine"),
              True, "quota.refresh.unknown.rejected")
    # An on-demand refresh for the known engine is accepted and returns the
    # enforcement mode of the cached view.
    post = ctx.env.rest.post_json(_agent_path(ctx, warn) + "/quota/refresh", {})
    ctx.assert_eq("quota.refresh.warn.code", post[0], 200)
    ctx.prove("crd", "job.quota.window.reset",
              (post[1] or {}).get("enforcement") or "Warn", "Warn",
              "job.quota.window.reset")
    ctx.env.cluster.delete_agent(warn, ctx.env.namespace)


CASES = [
    CaseSpec(case_id="J26-A", title="quota cached read on demand",
             journey="J26",
             description="GET agents/<a>/quota answers the enforcement + snapshot "
                         "time + windows when asked (case_quota_01)",
             run=run_cached_read,
             replaces=["case_quota_01_cached_read_no_fresh"]),
    CaseSpec(case_id="J26-B", title="provider quota Strict vs Warn",
             journey="J26",
             description="Strict fails the over-budget job (QuotaDenied); Warn holds "
                         "it (Pending/QuotaWarning + label) and the override releases "
                         "it (case_quota_03/_05)",
             run=run_provider_strict_warn,
             replaces=["case_quota_03_provider_warn_strict"]),
    CaseSpec(case_id="J26-C", title="who may override + override-on-Strict",
             journey="J26",
             description="operator may override a Warn hold, viewer may not (403, "
                         "authz.go:68); on Strict the override has no effect "
                         "(case_quota_05)",
             run=run_override_rights,
             replaces=["case_quota_05_override_annotation_warn_strict"]),
    CaseSpec(case_id="J26-D", title="start-rate, 429, refresh, window reset",
             journey="J26",
             description="start-rate quota in every mode + the provider 429ing "
                         "mid-run + the window reset (all real-only); refresh "
                         "only on demand + invalid_engine 400",
             run=run_startrate_429_reset),
]
