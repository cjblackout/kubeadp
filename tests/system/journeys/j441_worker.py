"""Journey J441: the rest of the Agent's worker daemon settings render into the
worker daemon's config.toml (and the secret-ref proxy into executor env).

A user tunes the worker daemon's hindsight memory (enabled/autoRetain/turnSync/
profile/tag/url), its timers (launchTimeoutSecs/maxRuntime/shutdownGraceSecs/
stallMinutes) and its outbound proxy, both inline ([common] http_proxy/... /
https_proxy / no_proxy) and from a Secret (AGENT_RUN_HTTP_PROXY / HTTPS / NO
_PROXY env on the executor pod). Every check reads the controller-rendered
`<agent>-worker-config` ConfigMap and the Deployment template, never what the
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


def _wait_worker_toml(ctx, agent, want_substr, timeout_s=240.0):
    if getattr(ctx.env, "mode", "") == "stub":
        timeout_s = min(timeout_s, 1.0)
    last = [""]
    name = agent + "-worker-config"

    def _check():
        cm = ctx.env.cluster.get("configmap", name, ctx.env.namespace) or {}
        toml = (cm.get("data") or {}).get("config.toml", "")
        last[0] = toml
        return cm if want_substr in toml else None

    try:
        poll_until(_check, timeout=timeout_s, interval=2.0,
                   desc="worker cfg %s" % name)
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
            out[k.strip()] = v.strip().strip('"')
    return out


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


def _env_sref(container, name):
    ev = next((e for e in (container.get("env") or []) if e.get("name") == name), {})
    return (ev.get("valueFrom") or {}).get("secretKeyRef") or {}


def run_worker_more(ctx, engine):
    ns = ctx.env.namespace
    esuf = engine.lower().replace("-", "")
    agent = "j441-cfg-%s" % esuf
    agent_sec = "j441-sec-%s" % esuf
    sec = "j441-pxy-%s" % esuf
    ctx.env.cluster.apply({
        "apiVersion": "v1", "kind": "Secret",
        "stringData": {"http": "http://s1.example:3128",
                       "https": "http://s2.example:3129",
                       "noproxy": "localhost,.svc"},
        "metadata": {"name": sec, "namespace": ns}})
    try:
        # A1: inline worker settings render into [worker] and [common].
        ctx.env.cluster.create_agent(agent, ns, {
            "engine": engine,
            "workspaceDir": "/ws",
            "worker": {
                "launchTimeoutSecs": 45,
                "maxRuntime": "1h20m",
                "shutdownGraceSecs": 12,
                "stallMinutes": 17,
                "hindsight": {"enabled": True, "autoRetain": True,
                              "turnSync": True, "profile": "coding",
                              "tag": "stable",
                              "url": "https://hs.kubeadp.test"},
                "proxy": {"http": {"value": "http://p1.example:3128"},
                          "https": {"value": "http://p2.example:3129"},
                          "noProxy": {"value": "localhost,.svc"}},
            },
        })
        toml = _wait_worker_toml(ctx, agent, "launch_timeout_secs")
        w = _section_map(toml, "worker")
        c = _section_map(toml, "common")

        ctx.prove("crd_field", "Agent.spec.worker",
                  w.get("launch_timeout_secs"), "45", "field.worker.renders")
        ctx.prove("crd_field", "Agent.spec.worker.launchTimeoutSecs",
                  w.get("launch_timeout_secs"), "45", "field.worker.launch")
        ctx.prove("crd_field", "Agent.spec.worker.maxRuntime",
                  w.get("max_runtime"), "1h20m", "field.worker.max_runtime")
        ctx.prove("crd_field", "Agent.spec.worker.shutdownGraceSecs",
                  w.get("shutdown_grace_secs"), "12", "field.worker.shutdown")
        ctx.prove("crd_field", "Agent.spec.worker.stallMinutes",
                  w.get("stall_minutes"), "17", "field.worker.stall_minutes")

        ctx.prove("crd_field", "Agent.spec.worker.hindsight",
                  w.get("hindsight_enabled"), "true", "field.worker.hindsight")
        ctx.prove("crd_field", "Agent.spec.worker.hindsight.enabled",
                  w.get("hindsight_enabled"), "true", "field.worker.hs.enabled")
        ctx.prove("crd_field", "Agent.spec.worker.hindsight.autoRetain",
                  w.get("hindsight_auto_retain"), "true", "field.worker.hs.retain")
        ctx.prove("crd_field", "Agent.spec.worker.hindsight.turnSync",
                  w.get("hindsight_turn_sync"), "true", "field.worker.hs.turnsync")
        ctx.prove("crd_field", "Agent.spec.worker.hindsight.profile",
                  w.get("hindsight_profile"), "coding", "field.worker.hs.profile")
        ctx.prove("crd_field", "Agent.spec.worker.hindsight.tag",
                  w.get("hindsight_tag"), "stable", "field.worker.hs.tag")
        ctx.prove("crd_field", "Agent.spec.worker.hindsight.url",
                  w.get("hindsight_url"), "https://hs.kubeadp.test",
                  "field.worker.hs.url")

        ctx.prove("crd_field", "Agent.spec.worker.proxy",
                  c.get("http_proxy"), "http://p1.example:3128",
                  "field.worker.proxy.renders")
        ctx.prove("crd_field", "Agent.spec.worker.proxy.http",
                  c.get("http_proxy"), "http://p1.example:3128",
                  "field.worker.proxy.http")
        ctx.prove("crd_field", "Agent.spec.worker.proxy.http.value",
                  c.get("http_proxy"), "http://p1.example:3128",
                  "field.worker.proxy.http.value")
        ctx.prove("crd_field", "Agent.spec.worker.proxy.https",
                  c.get("https_proxy"), "http://p2.example:3129",
                  "field.worker.proxy.https")
        ctx.prove("crd_field", "Agent.spec.worker.proxy.https.value",
                  c.get("https_proxy"), "http://p2.example:3129",
                  "field.worker.proxy.https.value")
        ctx.prove("crd_field", "Agent.spec.worker.proxy.noProxy",
                  c.get("no_proxy"), "localhost,.svc",
                  "field.worker.proxy.noproxy")
        ctx.prove("crd_field", "Agent.spec.worker.proxy.noProxy.value",
                  c.get("no_proxy"), "localhost,.svc",
                  "field.worker.proxy.noproxy.value")

        # A2: proxy from a Secret -> AGENT_RUN_*_PROXY env sources on the pod.
        ctx.env.cluster.create_agent(agent_sec, ns, {
            "engine": engine,
            "workspaceDir": "/ws",
            "worker": {
                "proxy": {"http": {"secretKeyRef": {"name": sec, "key": "http"}},
                          "https": {"secretKeyRef": {"name": sec, "key": "https"}},
                          "noProxy": {"secretKeyRef": {"name": sec, "key": "noproxy"}}},
            },
        })
        deploy = _wait_deploy(ctx, agent_sec)
        executor = _executor_spec(deploy)
        ctx.prove("crd_field", "Agent.spec.worker.proxy.http.secretKeyRef",
                  _env_sref(executor, "AGENT_RUN_HTTP_PROXY").get("name"), sec,
                  "field.worker.proxy.http.sref.name")
        ctx.prove("crd_field", "Agent.spec.worker.proxy.http.secretKeyRef",
                  _env_sref(executor, "AGENT_RUN_HTTP_PROXY").get("key"), "http",
                  "field.worker.proxy.http.sref.key")
        ctx.prove("crd_field", "Agent.spec.worker.proxy.https.secretKeyRef",
                  _env_sref(executor, "AGENT_RUN_HTTPS_PROXY").get("name"), sec,
                  "field.worker.proxy.https.sref.name")
        ctx.prove("crd_field", "Agent.spec.worker.proxy.https.secretKeyRef",
                  _env_sref(executor, "AGENT_RUN_HTTPS_PROXY").get("key"), "https",
                  "field.worker.proxy.https.sref.key")
        ctx.prove("crd_field", "Agent.spec.worker.proxy.noProxy.secretKeyRef",
                  _env_sref(executor, "AGENT_RUN_NO_PROXY").get("name"), sec,
                  "field.worker.proxy.noproxy.sref.name")
        ctx.prove("crd_field", "Agent.spec.worker.proxy.noProxy.secretKeyRef",
                  _env_sref(executor, "AGENT_RUN_NO_PROXY").get("key"), "noproxy",
                  "field.worker.proxy.noproxy.sref.key")
    finally:
        ctx.env.cluster.delete_agent(agent, ns)
        ctx.env.cluster.delete_agent(agent_sec, ns)
        ctx.env.cluster.delete_kind("secret", sec, ns)


CASES = [
    CaseSpec(case_id="J441-A", title="more worker daemon settings",
             journey="J441",
             description="an Agent's worker hindsight/timers and proxy "
                         "(inline in [common], and from a Secret as "
                         "AGENT_RUN_*_PROXY env) render into the worker "
                         "config and the executor pod",
             run=run_worker_more,
             replaces=["case_worker_hindsight_more", "case_worker_proxy",
                       "case_worker_timers"]),
]
