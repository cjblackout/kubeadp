"""Journey J520: Agent.spec.podSpec.systemContainers field effects on the Agent pod.

The Agent's ``podSpec.systemContainers`` customizes the three init containers
the operator always creates on an Agent pod (``context-init``, ``plugin-init``
and ``repo-sync``): ``extraEnv`` adds environment variables and
``extraVolumeMounts`` adds volume mounts to each. Every field is proven by
reading the matching init container on the pod the controller builds for the
Agent -- never by reading back the Agent.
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
        c.env.cluster.create_agent(agent, ns, {
            "engine": engine,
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
        pod = _wait_pod_pred(c, agent, lambda p: bool(
            _find((p.get("spec") or {}).get("initContainers"), "name", "context-init")))
        inits = (pod.get("spec") or {}).get("initContainers") or []
        by_name = {ic.get("name"): ic for ic in inits}
        c.prove("crd_field", "Agent.spec.podSpec.systemContainers",
                sorted(by_name.keys()), ["context-init", "plugin-init", "repo-sync"],
                "the Agent podSpec.systemContainers apply to the three init containers")
        for key, cname, evname, evval, mname, mpath in (
            ("contextInit", "context-init", "CTX_VAR", "c1", "ctx-vol", "/opt/ctx"),
            ("pluginInit", "plugin-init", "PLG_VAR", "p1", "plg-vol", "/opt/plg"),
            ("repoSync", "repo-sync", "RS_VAR", "r1", "rs-vol", "/opt/rs"),
        ):
            ic = by_name.get(cname) or {}
            ev = _find(ic.get("env"), "name", evname)
            vm = _find(ic.get("volumeMounts"), "name", mname)
            base = "Agent.spec.podSpec.systemContainers.%s" % key
            c.prove("crd_field", base, ic.get("name"), cname, "%s is configured" % key)
            c.prove("crd_field", base + ".extraEnv", ev.get("name"), evname, "%s extraEnv merged" % key)
            c.prove("crd_field", base + ".extraEnv[]", ev.get("value"), evval,
                    "%s extraEnv value merged" % key)
            c.prove("crd_field", base + ".extraVolumeMounts", vm.get("name"), mname,
                    "%s extraVolumeMounts merged" % key)
            c.prove("crd_field", base + ".extraVolumeMounts[]", vm.get("mountPath"), mpath,
                    "%s extraVolumeMounts path merged" % key)


CASES = [
    CaseSpec(case_id="J520-01",
             title="An Agent's podSpec.systemContainers reach its init containers",
             journey="J520",
             description="An Agent that sets extraEnv and extraVolumeMounts on "
                         "each of its three system containers (contextInit, "
                         "pluginInit, repoSync); the case proves each field by "
                         "reading the matching init container on the Agent pod "
                         "the controller builds.",
             run=run_agent_system_containers),
]
