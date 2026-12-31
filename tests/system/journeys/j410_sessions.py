"""Journey J410: the Agent's spec.sessions block renders its orchestrator
half (A2A, global instructions, preview wiring, supervisor settings).

An Agent that hosts sessions with spec.sessions set (the current field; the
deprecated spec.orchestrator alias is read only while spec.sessions is unset)
gets: A2A env + Service labels, the projected global instruction volume,
the preview Service port range, and the supervisor scalars in the rendered
supervisor config.json ConfigMap. Every check reads the controller-rendered
Deployment/Service/ConfigMap, never what the case wrote.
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
        tpl = (d.get("spec") or {}).get("template") or {}
        return d if tpl.get("spec") else None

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


def _wait_config(ctx, agent, key, timeout_s=240.0):
    name = agent + "-orchestrator-config"
    last = [""]

    def _check():
        cm = ctx.env.cluster.get("configmap", name, ctx.env.namespace) or {}
        data = cm.get("data") or {}
        last[0] = data.get(key) or ""
        return last[0] if last[0] else None

    try:
        if getattr(ctx.env, "mode", "") == "stub":
            timeout_s = min(timeout_s, 1.0)
        poll_until(_check, timeout=timeout_s, interval=2.0, desc="cfg %s" % name)
    except TimeoutError:
        return last[0]
    return last[0]


def run_sessions(ctx, engine):
    ns = ctx.env.namespace
    esuf = engine.lower().replace("-", "")
    agent = "j410-sess-%s" % esuf
    instr_cm = "j410-instr-%s" % esuf
    ctx.env.cluster.apply({
        "apiVersion": "v1", "kind": "ConfigMap",
        "metadata": {"name": instr_cm, "namespace": ns},
        "data": {"global.md": "# j410 global instructions\n"}})
    try:
        ctx.env.cluster.create_agent(agent, ns, {
            "engine": engine,
            "workspaceDir": "/ws",
            "sessions": {
                "a2a": {"enabled": True,
                        "labels": {"kubeadp.io/a2a": "j410"},
                        "port": 8210},
                "instructions": {"global": {"name": instr_cm, "key": "global.md"}},
                "preview": {"portStart": 18200, "portEnd": 18229},
                "supervisor": {"claudeSessionArgs": "--model j410",
                               "defaultSandbox": True,
                               "heartbeatIntervalSecs": 5,
                               "staleHeartbeatSecs": 30,
                               "shutdownGraceSecs": 7},
            },
        })
        deploy = _wait_deploy(ctx, agent)
        executor = _executor_spec(deploy)
        pspec = (((deploy.get("spec") or {}).get("template") or {}).get("spec") or {})

        # sessions.a2a.enabled -> KUBEADP_A2A_URL; .port -> listen :8210.
        url = _env_val(executor, "KUBEADP_A2A_URL")
        ctx.prove("crd_field", "Agent.spec.sessions.a2a",
                  url.get("value") or "", "http://" + agent + "." + ns + ".svc:8210",
                  "field.sessions.a2a")
        ctx.prove("crd_field", "Agent.spec.sessions.a2a.enabled",
                  (url.get("value") or "").startswith("http://"),
                  True, "field.sessions.a2a.enabled")
        listen = _env_val(executor, "AGENT_ORCHESTRATE_LISTEN")
        ctx.prove("crd_field", "Agent.spec.sessions.a2a.port",
                  (listen.get("value") or "").endswith(":8210"), True,
                  "field.sessions.a2a.port")

        # sessions.a2a.labels -> the Agent Service metadata labels.
        svc = ctx.env.cluster.get("service", agent, ns) or {}
        svc_labels = (svc.get("metadata") or {}).get("labels") or {}
        ctx.prove("crd_field", "Agent.spec.sessions.a2a.labels",
                  svc_labels.get("kubeadp.io/a2a"), "j410", "field.sessions.a2a.labels")

        # supervisor.claudeSessionArgs -> CLAUDE_SESSION_ARGS executor env.
        ctx.prove("crd_field", "Agent.spec.sessions.supervisor",
                  (_env_val(executor, "CLAUDE_SESSION_ARGS") or {}).get("value"),
                  "--model j410", "field.sessions.supervisor")
        ctx.prove("crd_field", "Agent.spec.sessions.supervisor.claudeSessionArgs",
                  (_env_val(executor, "CLAUDE_SESSION_ARGS") or {}).get("value"),
                  "--model j410", "field.sessions.claude_args")

        # supervisor scals + defaultSandbox -> rendered supervisor config.json.
        cfg = _wait_config(ctx, agent, "config.json")
        try:
            cobj = json.loads(cfg) if cfg else {}
        except ValueError:
            cobj = {}
        ctx.prove("crd_field", "Agent.spec.sessions.supervisor.defaultSandbox",
                  cobj.get("default_sandbox"), True, "field.sessions.default_sandbox")
        ctx.prove("crd_field", "Agent.spec.sessions.supervisor.heartbeatIntervalSecs",
                  cobj.get("heartbeat_interval_secs"), 5,
                  "field.sessions.heartbeat_interval")
        ctx.prove("crd_field", "Agent.spec.sessions.supervisor.staleHeartbeatSecs",
                  cobj.get("stale_heartbeat_secs"), 30,
                  "field.sessions.stale_heartbeat")
        ctx.prove("crd_field", "Agent.spec.sessions.supervisor.shutdownGraceSecs",
                  cobj.get("shutdown_grace_secs"), 7,
                  "field.sessions.shutdown_grace")

        # sessions.instructions.global -> projected 'instructions' volume.
        projected = {}
        for v in pspec.get("volumes") or []:
            if v.get("name") == "instructions":
                proj = (v.get("projected") or {}).get("sources") or []
                if proj:
                    projected = proj[0].get("configMap") or {}
        ctx.prove("crd_field", "Agent.spec.sessions.instructions",
                  projected.get("name"), instr_cm, "field.sessions.instructions")
        ctx.prove("crd_field", "Agent.spec.sessions.instructions.global",
                  (projected.get("items") or [{}])[0].get("key"), "global.md",
                  "field.sessions.instructions.global")

        # sessions.preview.{portStart,portEnd} -> the <agent>-preview Service.
        psvc = ctx.env.cluster.get("service", agent + "-preview", ns) or {}
        pports = [p.get("port") for p in ((psvc.get("spec") or {}).get("ports") or [])]
        ctx.prove("crd_field", "Agent.spec.sessions.preview",
                  len(pports) >= 1, True, "field.sessions.preview")
        ctx.prove("crd_field", "Agent.spec.sessions.preview.portStart",
                  min(pports) if pports else None, 18200, "field.sessions.preview.start")
        ctx.prove("crd_field", "Agent.spec.sessions.preview.portEnd",
                  max(pports) if pports else None, 18229, "field.sessions.preview.end")
        ctx.prove("crd_field", "Agent.spec.sessions",
                  (_env_val(executor, "AGENT_ORCHESTRATE_CONFIG") or {}).get("value") or "",
                  "/etc/agent-orchestrate/config.json", "field.sessions.renders")
    finally:
        ctx.env.cluster.delete_agent(agent, ns)
        ctx.env.cluster.delete_kind("configmap", instr_cm, ns)


CASES = [
    CaseSpec(case_id="J410-A", title="the spec.sessions orchestrator block",
             journey="J410",
             description="an Agent hosting sessions with spec.sessions set renders "
                         "A2A (env/service labels/listen port), the global instruction "
                         "projection, the preview port range and the supervisor scalars",
             run=run_sessions,
             replaces=["case_orchestrator_sessions_settings"]),
]
