"""Journey J521: Agent.spec credentials, plugins and proxy effects on the Agent pod.

An Agent that declares a credential (a secretRef with a mount path), a plugin
and an HTTP proxy is proven by the server Deployment pod template the controller
builds: the credential materializes as a secret pod volume, the plugin is
written into the plugin-init init container's ``PLUGIN_PACKAGES`` env, and the
proxy values are injected as ``HTTP_PROXY`` / ``HTTPS_PROXY`` / ``NO_PROXY`` env
on the main container. Every field is read from the rendered Deployment
template, never from the Agent and never from a live (ready) pod.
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


def _deploy(ctx, agent: str):
    """The Agent's server Deployment (source of the pod template), read via the
    cluster getter so the rendered fields are observable without a live pod."""
    return ctx.env.cluster.get("deployment", agent + "-server", _ns(ctx)) or {}


def _wait_deploy(ctx, agent: str, timeout: float = 240.0):
    """Wait until the server Deployment pod template has containers; returns the
    Deployment (last state on timeout, never raises)."""
    if getattr(ctx.env, "mode", "") == "stub":
        timeout = min(timeout, 1.0)
    def _check():
        d = _deploy(ctx, agent)
        spec = ((d.get("spec") or {}).get("template") or {}).get("spec") or {}
        return d if (spec.get("containers") or []) else None
    try:
        return poll_until(_check, timeout=timeout, interval=3.0,
                          desc="deployment %s-server" % agent)
    except TimeoutError:
        return _deploy(ctx, agent)


def _find(items, key, val):
    for it in items or []:
        if (it or {}).get(key) == val:
            return it
    return {}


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
    plugin = "@example/j521-plugin"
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
                 "secretRef": {"name": sec, "key": "token"},
                 "mountPath": "/etc/j521"},
            ],
            "plugins": [
                {"name": plugin, "options": {"mode": "strict"}, "target": "server"},
            ],
            "proxy": {
                "httpProxy": "http://j521-proxy.example.com:3128",
                "httpsProxy": "http://j521-proxy.example.com:3129",
                "noProxy": "localhost,.svc",
            },
        }, wait_ready=False)
        # Only the Deployment pod template is read, so plugin-init never runs
        # npm install (an unreachable package cannot block readiness) and the
        # proxy needs no reachable host. A credential needs a MountPath to
        # materialize as a secret volume (env+key only would be an env var).
        deploy = _wait_deploy(c, agent)
        spec = ((deploy.get("spec") or {}).get("template") or {}).get("spec") or {}

        # Credential -> secret volume (matched by secretName, not the index name).
        cred_vol = next((v for v in (spec.get("volumes") or [])
                         if ((v.get("secret") or {}).get("secretName") == sec)), {})
        c.prove("crd_field", "Agent.spec.credentials[].secretRef.name",
                (cred_vol.get("secret") or {}).get("secretName"), sec,
                "the credential materializes as a secret pod volume")
        c.prove("crd_field", "Agent.spec.credentials[].name",
                bool(cred_vol.get("name")), True,
                "the credential volume is named")
        # Plugin -> PLUGIN_PACKAGES on the plugin-init init container (package
        # name only; options/target live in the rendered opencode config).
        pinit = _find((spec.get("initContainers") or []), "name", "plugin-init") or {}
        raw_pkgs = _find(pinit.get("env"), "name", "PLUGIN_PACKAGES").get("value") or "[]"
        pkgs = json.loads(raw_pkgs)
        c.prove("crd_field", "Agent.spec.plugins[].name",
                plugin in pkgs, True,
                "plugins[].name is written to plugin-init PLUGIN_PACKAGES")
        # Proxy -> env on the main kubeadp-agent container.
        main = next((cnt for cnt in (spec.get("containers") or [])
                     if cnt.get("name") == "kubeadp-agent"), {})
        c.prove("crd_field", "Agent.spec.proxy.httpProxy",
                _find(main.get("env"), "name", "HTTP_PROXY").get("value"),
                "http://j521-proxy.example.com:3128", "proxy.httpProxy sets HTTP_PROXY")
        c.prove("crd_field", "Agent.spec.proxy.httpsProxy",
                _find(main.get("env"), "name", "HTTPS_PROXY").get("value"),
                "http://j521-proxy.example.com:3129", "proxy.httpsProxy sets HTTPS_PROXY")
        no_proxy = _find(main.get("env"), "name", "NO_PROXY").get("value") or ""
        c.prove("crd_field", "Agent.spec.proxy.noProxy",
                no_proxy.startswith("localhost,.svc"), True,
                "proxy.noProxy seeds NO_PROXY (mandatory cluster suffixes appended)")


CASES = [
    CaseSpec(case_id="J521-01",
             title="An Agent's credential, plugin and proxy reach its pod",
             journey="J521",
             description="An Agent that declares a credential (secretRef), a "
                         "plugin and an HTTP proxy; the case proves each by the "
                         "server Deployment pod template the controller renders: "
                         "the credential secret volume, the plugin-init "
                         "PLUGIN_PACKAGES entry and the "
                         "HTTP_PROXY/HTTPS_PROXY/NO_PROXY env.",
             run=run_agent_pod_settings),
]
