# Copyright Contributors to the kubeadp project
"""Journey J443: the deprecated Agent.spec.orchestrator block and
Agent.spec.engineTerms render the session A2A surface and the supervisor
engine-terms declaration.

A user configures session hosting with the current-but-superseded
spec.orchestrator field (read when spec.sessions is unset): its a2a block sets
the orchestrator A2A listen URL, and engineTerms.dataSharing is declared to the
supervisor. Every check reads the controller-rendered Deployment env and the
supervisor config.json ConfigMap, never what the case wrote.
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

EXECUTOR = "kubeadp-agent"


def _wait_deploy(ctx, agent, timeout_s=240.0):
    if getattr(ctx.env, "mode", "") == "stub":
        timeout_s = min(timeout_s, 1.0)
    last = [ctx.env.cluster.get("deployment", agent + "-server", ctx.env.namespace) or {}]

    def _check():
        d = ctx.env.cluster.get("deployment", agent + "-server", ctx.env.namespace) or {}
        last[0] = d
        if ((d.get("spec") or {}).get("template") or {}).get("spec"):
            return d
        return None

    try:
        poll_until(_check, timeout=timeout_s, interval=2.0, desc="deploy %s" % agent)
    except TimeoutError:
        return last[0]
    return last[0]


def _executor_spec(deploy):
    tpl = ((deploy.get("spec") or {}).get("template") or {}).get("spec") or {}
    for c in tpl.get("containers") or []:
        if c.get("name") == EXECUTOR:
            return c
    return {}


def _env_val(container, name):
    for e in (container.get("env") or []):
        if e.get("name") == name:
            return e
    return {}


def _wait_config(ctx, agent, timeout_s=240.0):
    name = agent + "-orchestrator-config"
    last = [{}]

    def _check():
        cm = ctx.env.cluster.get("configmap", name, ctx.env.namespace) or {}
        data = (cm.get("data") or {}).get("config.json") or ""
        try:
            obj = json.loads(data) if data else {}
        except ValueError:
            obj = {}
        last[0] = obj
        return cm if obj else None

    try:
        if getattr(ctx.env, "mode", "") == "stub":
            timeout_s = min(timeout_s, 1.0)
        poll_until(_check, timeout=timeout_s, interval=2.0, desc="cfg %s" % name)
    except TimeoutError:
        return last[0]
    return last[0]


def run_orchestrator(ctx, engine):
    ns = ctx.env.namespace
    esuf = engine.lower().replace("-", "")
    agent = "j443-orc-%s" % esuf
    ctx.env.cluster.create_agent(agent, ns, {
        "engine": engine,
        "workspaceDir": "/ws",
        # Deprecated orchestrator block (read because spec.sessions is unset).
        "orchestrator": {"a2a": {"enabled": True, "port": 8320}},
        "engineTerms": {"dataSharing": True},
    })
    try:
        deploy = _wait_deploy(ctx, agent)
        executor = _executor_spec(deploy)

        # orchestrator.a2a.enabled + .port -> the orchestrator A2A listen URL.
        url = _env_val(executor, "KUBEADP_A2A_URL")
        ctx.prove("crd_field", "Agent.spec.orchestrator.a2a",
                  url.get("value") or "",
                  "http://%s.%s.svc:8320" % (agent, ns),
                  "field.orchestrator.a2a.renders_url")
        ctx.prove("crd_field", "Agent.spec.orchestrator.a2a.enabled",
                  (url.get("value") or "").startswith("http://"),
                  True, "field.orchestrator.a2a.enabled")
        listen = _env_val(executor, "AGENT_ORCHESTRATE_LISTEN")
        ctx.prove("crd_field", "Agent.spec.orchestrator.a2a.port",
                  (listen.get("value") or "").endswith(":8320"),
                  True, "field.orchestrator.a2a.port")

        # engineTerms.dataSharing -> supervisor config.json engine_terms.
        cfg = _wait_config(ctx, agent)
        terms = (cfg.get("engine_terms") or {})
        ctx.prove("crd_field", "Agent.spec.engineTerms",
                  terms.get("data_sharing"), True,
                  "field.engineTerms.declares")
        ctx.prove("crd_field", "Agent.spec.engineTerms.dataSharing",
                  terms.get("data_sharing"), True,
                  "field.engineTerms.dataSharing")
    finally:
        ctx.env.cluster.delete_agent(agent, ns)


CASES = [
    CaseSpec(case_id="J443-A", title="deprecated orchestrator block and engineTerms",
             journey="J443",
             description="an Agent using the deprecated spec.orchestrator.a2a "
                         "block (read when spec.sessions is unset) renders the "
                         "orchestrator A2A URL, and spec.engineTerms.dataSharing "
                         "is declared to the supervisor in config.json",
             run=run_orchestrator,
             replaces=["case_orchestrator_a2a_report", "case_engine_terms"]),
]
