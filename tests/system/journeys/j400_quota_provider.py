"""Journey J400: the Agent's quota provider settings render into the worker's
[quota] config.toml.

A user configures one Agent with a provider account and per-window budgets and
windows. The operator renders these into the worker's quota configuration
(worker_config.go renderQuotaTOML -> <agent>-worker-config config.toml [quota]
section) so the worker enforces the same limits the operator's gate checks.
Every check reads the rendered ConfigMap, never what the case wrote.
"""

from __future__ import annotations

import json
import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from lib.wait import poll_until  # noqa: E402


def _wait_worker_config(ctx, agent, timeout_s=240.0):
    """Poll for the rendered worker-config ConfigMap, then return its
    config.toml text ('' on timeout). The controller renders it after the
    Agent exists, so never read it right after apply."""
    name = agent + "-worker-config"
    last = [""]

    def _check():
        cm = ctx.env.cluster.get("configmap", name, ctx.env.namespace) or {}
        data = cm.get("data") or {}
        last[0] = data.get("config.toml") or ""
        return last[0] if last[0] else None

    try:
        if getattr(ctx.env, "mode", "") == "stub":
            timeout_s = min(timeout_s, 1.0)
        poll_until(_check, timeout=timeout_s, interval=2.0,
                   desc="worker config %s" % name)
    except TimeoutError:
        return last[0]
    return last[0]


def _quota_map(toml):
    """{key: value} from the [quota] section of the config.toml text."""
    out = {}
    in_quota = False
    for line in (toml or "").splitlines():
        s = line.strip()
        if s.startswith("[quota]"):
            in_quota = True
            continue
        if in_quota:
            if s.startswith("[") or "=" not in s:
                continue
            k, _, v = s.partition("=")
            out[k.strip()] = v.strip()
    return out


def run_quota_provider(ctx, engine):
    ns = ctx.env.namespace
    esuf = engine.lower().replace("-", "")
    agent = "j400-quota-%s" % esuf
    try:
        ctx.env.cluster.create_agent(agent, ns, {
            "engine": engine,
            "workspaceDir": "/ws",
            "quota": {
                "maxJobStarts": 2,
                "windowSeconds": 3600,
                "provider": {
                    "enforcement": "Strict",
                    "accountKey": "j400-acct",
                    "staleAfter": "60s",
                    "minRefreshInterval": "30s",
                    "budgets": {
                        "costUSD": "100",
                        "fiveHour": {"tokens": 1000, "costUSD": "5.5"},
                        "weekly": {"tokens": 9000, "costUSD": "20"},
                    },
                    "windows": {
                        "fiveHour": {"minRemainingPercent": 10,
                                     "reservePercent": 5,
                                     "pacing": True},
                        "weekly": {"minRemainingPercent": 20,
                                   "reservePercent": 10,
                                   "pacing": True},
                    },
                },
            },
        })
        toml = _wait_worker_config(ctx, agent)
        q = _quota_map(toml)

        # staleAfter / minRefreshInterval -> the provider's refresh policy.
        ctx.prove("crd_field", "Agent.spec.quota.provider.minRefreshInterval",
                  q.get("min_refresh_interval_secs"), "30",
                  "field.quota.min_refresh_interval")
        ctx.prove("crd_field", "Agent.spec.quota.provider.staleAfter",
                  q.get("stale_after_secs"), "60", "field.quota.stale_after")

        # Per-window budgets -> five_hour/weekly token+cost budgets.
        ctx.prove("crd_field", "Agent.spec.quota.provider.budgets.fiveHour.costUSD",
                  q.get("five_hour_cost_usd"), "5.5", "field.quota.five_hour_cost")
        ctx.prove("crd_field", "Agent.spec.quota.provider.budgets.weekly.costUSD",
                  q.get("weekly_cost_usd"), "20", "field.quota.weekly_cost")
        ctx.prove("crd_field", "Agent.spec.quota.provider.budgets.weekly.tokens",
                  q.get("weekly_tokens"), "9000", "field.quota.weekly_tokens")

        # Per-window pacing policy -> five_hour/weekly min-remaining + reserve
        # (and the weekly pacing flag; five_hour pacing is not rendered by the
        # worker, only weekly, see worker_config.go renderQuotaTOML).
        ctx.prove("crd_field", "Agent.spec.quota.provider.windows",
                  q.get("five_hour_min_remaining_percent"), "10",
                  "field.quota.windows")
        ctx.prove("crd_field",
                  "Agent.spec.quota.provider.windows.fiveHour.minRemainingPercent",
                  q.get("five_hour_min_remaining_percent"), "10",
                  "field.quota.five_hour_min_remaining")
        ctx.prove("crd_field",
                  "Agent.spec.quota.provider.windows.fiveHour.reservePercent",
                  q.get("five_hour_reserve_percent"), "5",
                  "field.quota.five_hour_reserve")
        ctx.prove("crd_field",
                  "Agent.spec.quota.provider.windows.weekly.minRemainingPercent",
                  q.get("weekly_min_remaining_percent"), "20",
                  "field.quota.weekly_min_remaining")
        ctx.prove("crd_field",
                  "Agent.spec.quota.provider.windows.weekly.reservePercent",
                  q.get("weekly_reserve_percent"), "10",
                  "field.quota.weekly_reserve")
        ctx.prove("crd_field",
                  "Agent.spec.quota.provider.windows.weekly.pacing",
                  q.get("weekly_pacing"), "true", "field.quota.weekly_pacing")
        # windows.fiveHour[].pacing has no worker counterpart (renderQuotaTOML
        # emits weekly_pacing only) - reported, not proven.
    finally:
        ctx.env.cluster.delete_agent(agent, ns)


CASES = [
    CaseSpec(case_id="J400-A", title="quota provider settings render into the worker config",
             journey="J400",
             description="an Agent's quota provider staleAfter/minRefreshInterval/"
                         "budgets/windows render into <agent>-worker-config "
                         "config.toml [quota] so the worker enforces the same limits",
             run=run_quota_provider,
             replaces=["case_quota_07_window_shaping"]),
]
