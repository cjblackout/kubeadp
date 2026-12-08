"""J9 provider-quota behaviour for the fake product.

Mirrors the operator's admission (internal/controller/quota_gate.go +
admitJobProviderQuota in job_controller.go) and the worker's ledger quota
view (core/quota/providers/ledger.rs + policy.rs) using only the Agent CRD
spec.quota.provider and the usage the model reported. The ledger counts
input + output tokens (thinking and cache are not billed).

A Job is admitted against the agent's CURRENT ledger usage (the sum of the
input+output the agent's earlier jobs' models reported); the job's own usage
enters the ledger only once the run completes.

enforcement:
  Strict + would-deny -> the Job is Failed (QuotaDenied/ProviderQuotaDenied)
  Warn   + would-deny -> the Job is held Pending (QuotaWarning/HeldForQuota,
                         label kubeadp.io/quota-warning); a quota-override
                         annotation releases it
  Audit  + would-deny -> the Job runs, the would-deny reasons are recorded
                         on the kubeadp.io/quota-audit annotation
"""

from __future__ import annotations

from typing import Any, Dict, Optional

STRICT = "Strict"
WARN = "Warn"
AUDIT = "Audit"
OFF = "Off"

CONDITION_QUOTA_DENIED = "QuotaDenied"
REASON_PROVIDER_QUOTA_DENIED = "ProviderQuotaDenied"
CONDITION_QUOTA_WARNING = "QuotaWarning"
REASON_HELD_FOR_QUOTA = "HeldForQuota"
ANNOTATION_QUOTA_AUDIT = "kubeadp.io/quota-audit"
ANNOTATION_QUOTA_OVERRIDE = "kubeadp.io/quota-override"
LABEL_QUOTA_WARNING = "kubeadp.io/quota-warning"

# Default minimum remaining percent per window (quota_types.go defaults).
FIVE_HOUR_MIN_REMAINING = 10
WEEKLY_MIN_REMAINING = 5


def _provider(agent: Optional[Dict[str, Any]]) -> Optional[Dict[str, Any]]:
    """The Agent's spec.quota.provider, or None when no provider is set."""
    if not agent:
        return None
    spec = (agent.get("spec") or {}).get("quota") or {}
    return spec.get("provider") or None


# Wire window name -> CRD config key (the spec uses camelCase for fiveHour).
_WINDOW_CFG_KEY = {"five_hour": "fiveHour", "weekly": "weekly"}


def _window(p: Dict[str, Any], name: str, used_tokens: int):
    """One ledger window {name, used_percent, remaining_percent,
    provider_status, min_remaining} for the agent's fiveHour/weekly budget."""
    cfg_key = _WINDOW_CFG_KEY.get(name, name)
    wcfg = ((p.get("windows") or {}).get(cfg_key)) or {}
    min_remaining = wcfg.get("minRemainingPercent")
    if min_remaining is None:
        min_remaining = FIVE_HOUR_MIN_REMAINING if name == "five_hour" else WEEKLY_MIN_REMAINING
    bcfg = ((p.get("budgets") or {}).get(cfg_key)) or {}
    budget = bcfg.get("tokens")
    if not budget:
        return None
    used_pct = round(min(100.0, (float(used_tokens) / float(budget)) * 100.0), 2)
    remaining_pct = round(100.0 - used_pct, 2)
    return {
        "name": name,
        "budget_tokens": int(budget),
        "used_percent": used_pct,
        "remaining_percent": remaining_pct,
        "provider_status": "rejected" if remaining_pct <= 0 else "allowed",
        "min_remaining": int(min_remaining),
    }


def ledger_windows(p: Dict[str, Any], used_tokens: int) -> Dict[str, Dict[str, Any]]:
    """The enforced ledger windows: five_hour and weekly (weekly only when the
    agent configures a weekly budget, mirroring the worker's env wiring)."""
    out: Dict[str, Dict[str, Any]] = {}
    five = _window(p, "five_hour", used_tokens)
    if five is not None:
        out["five_hour"] = five
    weekly = _window(p, "weekly", used_tokens)
    if weekly is not None:
        out["weekly"] = weekly
    return out


def evaluate(p: Dict[str, Any], used_tokens: int) -> Dict[str, Any]:
    """policy.rs evaluation over the agent's ledger windows: reasons (a
    rejected window, or one below its min remaining percent), can-use percent
    (min remaining across windows), would_deny and the mode-dependent verdict."""
    mode = (p or {}).get("enforcement") or WARN
    windows = ledger_windows(p or {}, used_tokens)
    reasons: list = []
    for name, w in sorted(windows.items()):
        if w["provider_status"] == "rejected":
            reasons.append('%s budget exhausted (used %s%% of %d tokens)'
                           % (name, w["used_percent"], w["budget_tokens"]))
        elif w["remaining_percent"] < w["min_remaining"]:
            reasons.append('%s remaining %d%% below minimum %d%%'
                           % (name, int(w["remaining_percent"]), w["min_remaining"]))
    would_deny = bool(reasons) and bool(windows)
    return {
        "mode": mode,
        "reasons": reasons,
        "can_use_percent": (max(0.0, min(w["remaining_percent"] for w in windows.values()))
                            if windows else 100.0),
        "window": sorted(windows)[0] if windows else "",
        "windows": windows,
        "would_deny": would_deny,
        "allowed": not (mode == STRICT and would_deny),
    }


def provider_admit(agent: Optional[Dict[str, Any]],
                   used_tokens: int) -> tuple:
    """Admission verdict for a new Job: ("run"|"failed"|"held", info). The
    info dict is the evaluate() result (reasons / can-use / window)."""
    p = _provider(agent)
    if p is None:
        return "run", {}
    ev = evaluate(p, used_tokens)
    if not ev["windows"] or not ev["would_deny"]:
        return "run", ev
    if ev["mode"] == STRICT:
        return "failed", ev
    if ev["mode"] == WARN:
        return "held", ev
    return "run", ev  # Audit (and Off) admit; the reasons stay recorded


def quota_response(agent: Optional[Dict[str, Any]], used_tokens: int,
                   fetched_at: str = "2026-01-01T10:00:00Z") -> Dict[str, Any]:
    """The worker's GET /api/v1/quota shape (ledger source) for an agent with
    a provider: {buckets, fetched_at, pacing, snapshots, decision}."""
    p = _provider(agent)
    if p is None:
        return {}
    engine = ((agent or {}).get("spec") or {}).get("engine", "") or "antigravity"
    ev = evaluate(p, used_tokens)
    snap_windows = []
    for name in ("five_hour", "weekly"):
        w = ev["windows"].get(name)
        if w is None:
            continue
        snap_windows.append({
            "name": name,
            "group": "account",
            "used_percent": w["used_percent"],
            "remaining_percent": w["remaining_percent"],
            "provider_status": w["provider_status"],
            "enforced": True,
        })
    return {
        "buckets": [],
        "fetched_at": fetched_at,
        "pacing": {"active": False},
        "snapshots": [{
            "engine": engine,
            "account_key": "",
            "source": "ledger",
            "via": "ledger",
            "fetched_at": fetched_at,
            "windows": snap_windows,
        }],
        "decision": {
            "mode": ev["mode"].lower(),
            "allowed": ev["allowed"],
            "would_deny": ev["would_deny"],
            "reasons": ev["reasons"],
            "can_use_percent": ev["can_use_percent"],
        },
    }


def legacy_quota_response(agent: Optional[Dict[str, Any]],
                          fetched_at: str = "2026-01-01T10:00:00Z") -> Dict[str, Any]:
    """The pre-provider request-count shape (an agent with no provider keeps
    the legacy data present, as J6-08 asserts)."""
    engine = ((agent or {}).get("spec") or {}).get("engine", "") or "antigravity"
    return {"buckets": [{"name": "requests", "limit": 1000, "used": 12}],
            "fetched_at": fetched_at,
            "pacing": {"active": False},
            "snapshots": [{"engine": engine, "account": "mock",
                           "requests": {"limit": 1000, "used": 12}}],
            "decision": {"allowed": True, "reason": "within quota"}}
