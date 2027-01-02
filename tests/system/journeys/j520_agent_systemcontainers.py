"""Journey J520: Agent.spec.podSpec.systemContainers field effects on the Agent pod.

The Agent's ``podSpec.systemContainers`` customizes the init/sidecar containers
the operator creates on an Agent pod (``context-init``, ``plugin-init`` and the
``repo-sync`` sidecar): ``extraEnv`` adds environment variables and
``extraVolumeMounts`` adds volume mounts to each. Every field is proven by
reading the rendered server Deployment pod template (``<agent>-server``) the
controller builds -- never by reading back the Agent, and never from a live pod,
so the init containers are never run and no package/repository needs to resolve.
"""
from __future__ import annotations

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
    """The Agent's server Deployment (source of the pod template). The controller
    names it <agent>-server and renders all init/sidecar containers into it; read
    via the cluster getter so the pod template is observable without a live pod."""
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
    ctx.assert_eq("agent-systemcontainers.carryable", ctx.env.mode, "fake")


def run_agent_system_containers(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    c = ctx
    ns = _ns(c)
    agent = "j520-sc-agent-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: c.env.cluster.delete_agent(agent, ns), "delete agent %s" % agent)
        # A Text context (+mountPath) renders context-init; a plugin renders
        # plugin-init; a Git context renders the repo-sync init/sidecar. We only
        # ever read the Deployment pod template, so none of the init containers
        # must actually run (the git repo need not be reachable, and the plugin
        # is never npm-installed).
        # Contexts and plugins live on the Project the Agent attaches to; the
        # controller builds the server pod template from the Agent's Project.
        proj = "j520-proj-%s" % engine
        cleanup.add(lambda: c.env.cluster.delete_project(proj, ns),
                    "delete project %s" % proj)
        c.env.cluster.create_project(proj, ns, {
            "contexts": [
                {"type": "Text", "name": "j520-note", "text": "j520 context note",
                 "mountPath": "notes.md"},
                {"type": "Git", "name": "j520-repo", "mountPath": "vendor",
                 "git": {"repository": "https://github.com/cjblackout/kubeadp.git"}},
            ],
            "plugins": [{"name": "@example/j520-plugin", "target": "server"}],
        })
        c.env.cluster.create_agent(agent, ns, {
            "engine": engine,
            "projects": [{"name": proj}],
            "podSpec": {
                "systemContainers": {
                    "contextInit": {
                        "extraEnv": [{"name": "CTX_VAR", "value": "c1"}],
                        "extraVolumeMounts": [{"name": "ctx-vol", "mountPath": "/opt/ctx"}],
                    },
                    "pluginInit": {
                        "extraEnv": [{"name": "PLG_VAR", "value": "p1"}],
                        "extraVolumeMounts": [{"name": "plg-vol", "mountPath": "/opt/plg"}],
                    },
                    "repoSync": {
                        "extraEnv": [{"name": "RS_VAR", "value": "r1"}],
                        "extraVolumeMounts": [{"name": "rs-vol", "mountPath": "/opt/rs"}],
                    },
                },
            },
        })
        deploy = _wait_deploy(c, agent)
        spec = ((deploy.get("spec") or {}).get("template") or {}).get("spec") or {}
        inits = {ic.get("name"): ic for ic in (spec.get("initContainers") or [])}
        sidecars = {cnt.get("name"): cnt for cnt in (spec.get("containers") or [])}

        # Presence checks (not an exact set, so a future url-fetch-N init cannot
        # break the case). context-init / plugin-init are init containers; the
        # git context's repo-sync init is named repo-sync-init.
        for cname in ("context-init", "plugin-init", "repo-sync-init"):
            c.prove("crd_field", "Agent.spec.podSpec.systemContainers",
                    cname in inits, True, "%s init container is rendered" % cname)

        # context-init/plugin-init overrides are on init containers; the repoSync
        # override is applied to the repo-sync sidecar (a regular container).
        targets = (
            ("contextInit", "context-init", inits, "CTX_VAR", "c1", "ctx-vol", "/opt/ctx"),
            ("pluginInit", "plugin-init", inits, "PLG_VAR", "p1", "plg-vol", "/opt/plg"),
            ("repoSync", "repo-sync", sidecars, "RS_VAR", "r1", "rs-vol", "/opt/rs"),
        )
        for key, cname, by_name, evname, evval, mname, mpath in targets:
            ic = by_name.get(cname) or {}
            ev = _find(ic.get("env"), "name", evname)
            vm = _find(ic.get("volumeMounts"), "name", mname)
            base = "Agent.spec.podSpec.systemContainers.%s" % key
            c.prove("crd_field", base, ic.get("name"), cname, "%s is configured" % key)
            c.prove("crd_field", base + ".extraEnv", ev.get("name"), evname,
                    "%s extraEnv merged" % key)
            c.prove("crd_field", base + ".extraEnv[]", ev.get("value"), evval,
                    "%s extraEnv value merged" % key)
            c.prove("crd_field", base + ".extraVolumeMounts", vm.get("name"), mname,
                    "%s extraVolumeMounts merged" % key)
            c.prove("crd_field", base + ".extraVolumeMounts[]", vm.get("mountPath"), mpath,
                    "%s extraVolumeMounts path merged" % key)


CASES = [
    CaseSpec(case_id="J520-01",
             title="An Agent's podSpec.systemContainers reach its containers",
             journey="J520",
             description="An Agent that sets extraEnv and extraVolumeMounts on "
                         "each of its system containers (contextInit, pluginInit, "
                         "repoSync), with a Text + Git context and a plugin so "
                         "all three targets render; the case proves each field by "
                         "reading the matching container on the server Deployment "
                         "pod template the controller builds.",
             run=run_agent_system_containers),
]
