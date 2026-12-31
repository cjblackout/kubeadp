"""Journey J521: Agent.spec credentials, plugins and proxy effects on the Agent pod.

An Agent that declares a credential (a secretRef), a plugin (with options and a
target) and an HTTP proxy is proven by the pod the controller builds: the
credential materializes as a pod volume, the plugin is written into the
plugin-init init container's ``PLUGIN_PACKAGES`` env, and the proxy values are
injected as ``HTTP_PROXY`` / ``HTTPS_PROXY`` / ``NO_PROXY`` env on the main
container. Every field is read from the pod, never from the Agent.
"""
from __future__ import annotations

import json
import os
import sys

_SYSTEM_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from lib.cleanup import CleanupStack  # noqa: E402
from lib.wait import poll_until  # noqa: E402


def _ns(ctx) -> str:
    return ctx.env.namespace


def _pod(ctx, agent: str):
    try:
        pname, _ = ctx.env.cluster.agent_server_pod(agent, _ns(ctx))
    except Exception:
        return {}
    return ctx.env.cluster.get("pod", pname, _ns(ctx)) or {}


def _find(items, key, val):
    for it in items or []:
        if (it or {}).get(key) == val:
            return it
    return {}


def _wait_pod_pred(ctx, agent: str, pred, timeout: float = 90.0):
    def _check():
        p = _pod(ctx, agent)
        return p if pred(p) else None
    try:
        res = poll_until(_check, timeout=timeout, interval=0.5)
    except TimeoutError:
        return _pod(ctx, agent)
    return res if res is not None else _pod(ctx, agent)


def _offline_marker(ctx) -> None:
    ctx.assert_eq("agent-pod-settings.carryable", ctx.env.mode, "fake")


def run_agent_pod_settings(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    c = ctx
    ns = _ns(c)
    agent = "j521-pod-agent-%s" % engine
    sec = "j521-cred-sec-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: c.env.cluster.delete_agent(agent, ns), "delete agent %s" % agent)
        cleanup.add(lambda: c.env.cluster.delete_kind("secret", sec, ns), "delete secret %s" % sec)
        c.env.cluster.apply({"apiVersion": "v1", "kind": "Secret",
                             "metadata": {"name": sec, "namespace": ns},
                             "stringData": {"token": "j521-token"}})
        c.env.cluster.create_agent(agent, ns, {
            "engine": engine,
            "credentials": [
                {"name": "j521-cred", "env": "J521_TOKEN",
                 "secretRef": {"name": sec, "key": "token"}},
            ],
            "plugins": [
                {"name": "@example/j521-plugin", "options": {"mode": "strict"}, "target": "server"},
            ],
            "proxy": {
                "httpProxy": "http://j521-proxy.example.com:3128",
                "httpsProxy": "http://j521-proxy.example.com:3129",
                "noProxy": "localhost,.svc",
            },
        })
        pod = _wait_pod_pred(c, agent, lambda p: bool(
            _find((p.get("spec") or {}).get("volumes"), "name", "credential-1").get("secret")))
        pspec = pod.get("spec") or {}
        vol = _find(pspec.get("volumes"), "name", "credential-1")
        c.prove("crd_field", "Agent.spec.credentials[].name", vol.get("name"), "credential-1",
                "the credential materializes as a pod volume")
        pinit = _find(pspec.get("initContainers"), "name", "plugin-init") or {}
        raw_pkgs = _find(pinit.get("env"), "name", "PLUGIN_PACKAGES").get("value") or "[]"
        entry = next((e for e in json.loads(raw_pkgs)
                      if e.get("name") == "@example/j521-plugin"), {})
        c.prove("crd_field", "Agent.spec.plugins[].options",
                (entry.get("options") or {}).get("mode"), "strict",
                "plugins[].options is written to PLUGIN_PACKAGES")
        c.prove("crd_field", "Agent.spec.plugins[].target", entry.get("target"), "server",
                "plugins[].target is written to PLUGIN_PACKAGES")
        cont = (pspec.get("containers") or [{}])[0]
        c.prove("crd_field", "Agent.spec.proxy.httpProxy",
                _find(cont.get("env"), "name", "HTTP_PROXY").get("value"),
                "http://j521-proxy.example.com:3128", "proxy.httpProxy sets HTTP_PROXY")
        c.prove("crd_field", "Agent.spec.proxy.httpsProxy",
                _find(cont.get("env"), "name", "HTTPS_PROXY").get("value"),
                "http://j521-proxy.example.com:3129", "proxy.httpsProxy sets HTTPS_PROXY")
        c.prove("crd_field", "Agent.spec.proxy.noProxy",
                _find(cont.get("env"), "name", "NO_PROXY").get("value"),
                "localhost,.svc", "proxy.noProxy sets NO_PROXY")


CASES = [
    CaseSpec(case_id="J521-01",
             title="An Agent's credential, plugin and proxy reach its pod",
             journey="J521",
             description="An Agent that declares a credential (secretRef), a "
                         "plugin (options + target) and an HTTP proxy; the case "
                         "proves each by the pod the controller builds: the "
                         "credential volume, the plugin-init PLUGIN_PACKAGES "
                         "entry and the HTTP_PROXY/HTTPS_PROXY/NO_PROXY env.",
             run=run_agent_pod_settings),
]
