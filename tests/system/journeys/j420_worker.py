"""Journey J420: the Agent's worker settings render into the worker daemon's
config.toml [worker] section (and hindsight's API key into an env source).

A user tunes how its worker daemon behaves: default effort, GC age, A2A
timing/features, and hindsight recall. The operator renders these into the
worker's configuration (worker_config.go renderWorkerConfig -> <agent>-worker-config
config.toml [worker]) and the hindsight API key as an executor env source.
Every check reads the rendered ConfigMap / deployment template, never what the
case wrote.
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from lib.wait import poll_until  # noqa: E402

EXECUTOR = "kubeadp-agent"


def _wait_worker_config(ctx, agent, timeout_s=240.0):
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


def _section_map(toml, section):
    out = {}
    in_sec = False
    for line in (toml or "").splitlines():
        s = line.strip()
        if s.startswith("["):
            in_sec = s == "[%s]" % section
            continue
        if in_sec and s and "=" in s:
            k, _, v = s.partition("=")
            out[k.strip()] = v.strip()
    return out


def _wait_deploy(ctx, agent, timeout_s=240.0):
    if getattr(ctx.env, "mode", "") == "stub":
        timeout_s = min(timeout_s, 1.0)
    last = [ctx.env.cluster.get("deployment", agent + "-server", ctx.env.namespace) or {}]

    def _check():
        d = ctx.env.cluster.get("deployment", agent + "-server", ctx.env.namespace) or {}
        last[0] = d
        return d if (((d.get("spec") or {}).get("template") or {}).get("spec")) else None

    try:
        poll_until(_check, timeout=timeout_s, interval=2.0, desc="deploy %s" % agent)
    except TimeoutError:
        return last[0]
    return last[0]


def _executor_spec(deploy):
    tpl = (((deploy.get("spec") or {}).get("template") or {}).get("spec") or {})
    for c in tpl.get("containers") or []:
        if c.get("name") == EXECUTOR:
            return c
    return {}


def run_worker(ctx, engine):
    ns = ctx.env.namespace
    esuf = engine.lower().replace("-", "")
    agent = "j420-wrk-%s" % esuf
    secret = "j420-hindsight-%s" % esuf
    ctx.env.cluster.apply({
        "apiVersion": "v1", "kind": "Secret",
        "stringData": {"key": "hindsight-token-%s" % esuf},
        "metadata": {"name": secret, "namespace": ns}})
    try:
        ctx.env.cluster.create_agent(agent, ns, {
            "engine": engine,
            "workspaceDir": "/ws",
            "worker": {
                "defaultEffort": "high",
                "gcMaxAgeDays": 21,
                "a2a": {
                    "ackSecs": 11, "echo": True, "enabled": True,
                    "forceSecs": 33, "inboxTtlSecs": 44,
                    "interruptMinSecs": 5, "liveIdleSecs": 60,
                    "liveStdin": True, "mcpEnabled": True},
                "hindsight": {
                    "autoRecall": True,
                    "apiKeySecretRef": {"name": secret, "key": "key"}},
            },
        })
        toml = _wait_worker_config(ctx, agent)
        w = _section_map(toml, "worker")

        ctx.prove("crd_field", "Agent.spec.worker.defaultEffort",
                  w.get("default_effort"), '"high"', "field.worker.default_effort")
        ctx.prove("crd_field", "Agent.spec.worker.gcMaxAgeDays",
                  w.get("gc_max_age_days"), "21", "field.worker.gc_max_age_days")

        ctx.prove("crd_field", "Agent.spec.worker.a2a.ackSecs",
                  w.get("a2a_ack_secs"), "11", "field.worker.a2a_ack")
        ctx.prove("crd_field", "Agent.spec.worker.a2a.echo",
                  w.get("a2a_echo"), "true", "field.worker.a2a_echo")
        ctx.prove("crd_field", "Agent.spec.worker.a2a.forceSecs",
                  w.get("a2a_force_secs"), "33", "field.worker.a2a_force")
        ctx.prove("crd_field", "Agent.spec.worker.a2a.inboxTtlSecs",
                  w.get("a2a_inbox_ttl_secs"), "44", "field.worker.a2a_inbox")
        ctx.prove("crd_field", "Agent.spec.worker.a2a.interruptMinSecs",
                  w.get("a2a_interrupt_min_secs"), "5", "field.worker.a2a_interrupt")
        ctx.prove("crd_field", "Agent.spec.worker.a2a.liveIdleSecs",
                  w.get("a2a_live_idle_secs"), "60", "field.worker.a2a_live_idle")
        ctx.prove("crd_field", "Agent.spec.worker.a2a.liveStdin",
                  w.get("a2a_live_stdin"), "true", "field.worker.a2a_live_stdin")
        ctx.prove("crd_field", "Agent.spec.worker.a2a.mcpEnabled",
                  w.get("a2a_mcp_enabled"), "true", "field.worker.a2a_mcp")
        # worker.a2a.enabled has no static render (it gates the A2A feature set
        # the worker runs; the timing keys above are the rendered surface).

        ctx.prove("crd_field", "Agent.spec.worker.hindsight",
                  w.get("hindsight_auto_recall"), "true", "field.worker.hindsight")
        ctx.prove("crd_field", "Agent.spec.worker.hindsight.autoRecall",
                  w.get("hindsight_auto_recall"), "true", "field.worker.hindsight_auto")

        deploy = _wait_deploy(ctx, agent)
        executor = _executor_spec(deploy)
        envs = {e.get("name"): e for e in (executor.get("env") or [])}
        hkey = (envs.get("AGENT_RUN_HINDSIGHT_API_KEY") or {}).get("valueFrom") or {}
        skr = hkey.get("secretKeyRef") or {}
        ctx.prove("crd_field", "Agent.spec.worker.hindsight.apiKeySecretRef",
                  skr.get("name"), secret, "field.worker.hindsight_api")
        ctx.prove("crd_field",
                  "Agent.spec.worker.hindsight.apiKeySecretRef.name",
                  skr.get("name"), secret, "field.worker.hindsight_api_name")
        ctx.prove("crd_field",
                  "Agent.spec.worker.hindsight.apiKeySecretRef.key",
                  skr.get("key"), "key", "field.worker.hindsight_api_key")
    finally:
        ctx.env.cluster.delete_agent(agent, ns)
        ctx.env.cluster.delete_kind("secret", secret, ns)


CASES = [
    CaseSpec(case_id="J420-A", title="worker daemon settings",
             journey="J420",
             description="an Agent's worker defaultEffort/gcMaxAgeDays/A2A timing/"
                         "hindsight render into <agent>-worker-config [worker] and "
                         "the hindsight API key into an executor env secret source",
             run=run_worker,
             replaces=["case_worker_a2a_config", "case_worker_default_effort",
                       "case_hindsight_auto_recall"]),
]
