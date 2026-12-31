"""Journey J271: a Project's plugins reach the agent's engine config.

A ``plugins`` entry in Project.spec.plugins names an npm package to load as
an OpenCode plugin. The controller resolves it (skill_processor.go
resolvePluginPaths) to ``file:///plugins/node_modules/<pkg>`` and splits it by
``target``: a ``server`` (the default) plugin is written to the ``plugin``
array of the agent's opencode config, a ``tui`` plugin to the tui config
(injectPluginsIntoConfig). A plugin without ``options`` is carried as a plain
string entry; one with ``options`` as a ``[path, options]`` tuple. The config
lives in the Context ConfigMap ``<agent>-server-context`` the controller
creates (agent_controller.go reconcileContextConfigMap) -- read from that
ConfigMap, never from the Project.

The case creates the Project, the Team and the Agent WITHOUT waiting for the
Agent to become Ready: the plugin package is installed by a ``plugin-init``
init container that runs ``npm install`` (pod_builder.go
buildPluginInitContainer), which fails on a made-up package name with no local
registry, so the Agent would never become Ready. The engine config is written
by the controller's reconcile independently of that pod, so the case polls the
ConfigMap directly.

Real-only: the config is materialized by the controller on the cluster.
"""
from __future__ import annotations

import json
import os
import sys

_SYSTEM_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from lib.wait import poll_until  # noqa: E402


def _offline_marker(ctx) -> None:
    ctx.assert_eq("project-plugins.carryable", ctx.env.mode, "fake")


def _context_configmap(c, agent):
    # <agent>-server-context (ServerContextMapName), with its opencode key.
    def _ready():
        cm = c.env.cluster.get("configmap", "%s-server-context" % agent,
                               c.env.namespace)
        if cm is None:
            return None
        data = cm.get("data") or {}
        if "tools-opencode.json" not in data:
            return None
        return cm

    return poll_until(
        _ready, timeout=180, interval=3,
        desc="the controller writes the %s-server-context ConfigMap" % agent)


def run_project_plugins(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    c = ctx
    ns = c.env.namespace
    proj = "j271-proj-%s" % engine
    team = "j271-team-%s" % engine
    ag = "j271-agent-%s" % engine
    srv = "file:///plugins/node_modules/j271-srv"
    opt = ["file:///plugins/node_modules/j271-opt", {"theme": "dark", "retries": 3}]
    tui = "file:///plugins/node_modules/j271-tui"
    try:
        c.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1", "kind": "Team",
            "metadata": {"name": team, "namespace": ns}, "spec": {},
        })
        c.env.cluster.create_project(proj, ns, {
            "displayName": "J271",
            "plugins": [
                {"name": "j271-srv", "target": "server"},
                {"name": "j271-opt", "target": "server",
                 "options": {"theme": "dark", "retries": 3}},
                {"name": "j271-tui", "target": "tui"},
            ],
        })
        c.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent",
            "metadata": {"name": ag, "namespace": ns},
            "spec": {
                "engine": engine,
                "teamRef": {"name": team},
                "workspaceDir": "/workspace",
                "persistence": {"sessions": {"size": "1Gi"},
                                "workspace": {"size": "1Gi"}},
                "projects": [{"name": proj}],
            },
        })
        cm = _context_configmap(c, ag)
        plugins = (json.loads(cm["data"]["tools-opencode.json"]).get("plugin")
                   or [])
        c.prove("cluster", "plugins[].name (server, no options)",
                srv in plugins, True,
                "a server plugin without options is carried as the string "
                "file:///plugins/node_modules/<pkg> in the opencode plugin array")
        c.prove("cluster", "plugins[].options (server)",
                opt in plugins, True,
                "a plugin with options is carried as a [path, options] tuple")
        tui_plugins = (json.loads(cm["data"]["tools-tui.json"]).get("plugin")
                       or [])
        c.prove("cluster", "plugins[].target = tui",
                tui in tui_plugins, True,
                "a tui-target plugin is routed to the tui.json plugin array, "
                "not the opencode one")
    finally:
        pass


CASES = [
    CaseSpec(case_id="J271-01",
             title="A Project's plugins reach the agent's engine config",
             journey="J271",
             description="A project with three plugins -- a plain server "
                         "plugin, a server plugin with options, and a tui "
                         "plugin -- attached to an agent; the case reads the "
                         "agent's <agent>-server-context ConfigMap and proves "
                         "each plugin by its name (the file:///plugins/... "
                         "entry), its options (the [path, options] tuple) and "
                         "its target (opencode vs tui routing).",
             run=run_project_plugins),
]
