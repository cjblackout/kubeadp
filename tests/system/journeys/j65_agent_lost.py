"""J65 - the agent that stops answering: four agents whose server pod
disappears from under them, and one that suspends and resumes first.

Surfaces proven: the Degraded state is the Ready condition with reason
WorkerUnreachable (agent_state.go:102-115), raised the moment the
server pod is gone; the suspend/resume walk of a plain agent; and the
transition pairs worker-ready=>worker-unreachable,
spec-change=>worker-unreachable, worker-ready=>suspend,
resume=>suspend, resume=>worker-unreachable,
connection-active=>worker-unreachable.

The fake drops the state when the stored server pod is popped
(fake_product._reconcile_agent); a real cluster notices the same pod
loss through the worker sync."""
from __future__ import annotations

import time

from framework import CaseSpec
from lib.cleanup import CleanupStack

_ANN = "kubeadp.io/last-connection-active"


def _cond_of(obj: dict, ctype: str) -> dict:
    for c in (obj.get("status") or {}).get("conditions") or []:
        if c.get("type") == ctype:
            return c
    return {}


def _ready(ctx, name: str) -> dict:
    return _cond_of(ctx.env.cluster.get("agent", name, ctx.env.namespace) or {},
                    "Ready")


def _patch(ctx, name: str, body: dict) -> None:
    path = "/api/v1/namespaces/%s/agents/%s" % (ctx.env.namespace, name)
    ctx.env.rest.request("PATCH", path, body)


def _now_rfc3339() -> str:
    return time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime())


def _create(ctx, engine, name):
    ns = ctx.env.namespace
    ctx.env.cluster.create_agent(
        name, ns, {"engine": engine, "workspaceDir": "/workspace"})
    ctx.env.cluster.get("agent", name, ns)
    up = _ready(ctx, name)
    ctx.prove_condition("agent", "Ready", "True", "Ready", up,
                        label="j65.%s.ready" % name)
    ctx.observe("agent", "worker-ready", "Pending", "Ready",
                key="agent/" + name)


def run_lost_server(ctx, engine):
    """Four agents lose their server pod from different states."""
    ns = ctx.env.namespace
    fake = ctx.env.mode != "real"

    # a1: a spec change, then the pod is deleted - the update hold
    # clears and the agent degrades.
    with CleanupStack() as cleanup:
        for n in ("sys-j65-a1", "sys-j65-a2", "sys-j65-a3", "sys-j65-a4"):
            cleanup.add(lambda n=n: ctx.env.cluster.delete_agent(n, ns),
                        "delete agent " + n)

        _create(ctx, engine, "sys-j65-a1")
        _patch(ctx, "sys-j65-a1", {"spec": {"maxConcurrentJobs": 3}})
        ctx.observe("agent", "spec-change", "Ready", "Ready",
                    key="agent/sys-j65-a1")
        ctx.env.cluster.delete_pod("sys-j65-a1-server-0", ns)
        ctx.prove_condition("agent", "Ready", "False", "WorkerUnreachable",
                            _ready(ctx, "sys-j65-a1"),
                            label="j65.a1.degraded")
        ctx.observe("agent", "worker-unreachable", "Ready", "Degraded",
                    key="agent/sys-j65-a1")

        # a2: suspend, resume, suspend again, resume, then the pod.
        _create(ctx, engine, "sys-j65-a2")
        agent = ctx.env.cluster.get("agent", "sys-j65-a2", ns)
        agent["spec"]["suspend"] = True
        ctx.env.cluster.put(agent)
        ctx.prove_condition("agent", "Ready", "False", "Suspended",
                            _ready(ctx, "sys-j65-a2"),
                            label="j65.a2.suspended")
        ctx.observe("agent", "suspend", "Ready", "Suspended",
                    key="agent/sys-j65-a2")
        agent = ctx.env.cluster.get("agent", "sys-j65-a2", ns)
        agent["spec"]["suspend"] = False
        ctx.env.cluster.put(agent)
        ctx.prove_condition("agent", "Ready", "True", "Ready",
                            _ready(ctx, "sys-j65-a2"),
                            label="j65.a2.resumed")
        ctx.observe("agent", "resume", "Suspended", "Ready",
                    key="agent/sys-j65-a2")
        agent = ctx.env.cluster.get("agent", "sys-j65-a2", ns)
        agent["spec"]["suspend"] = True
        ctx.env.cluster.put(agent)
        ctx.prove_condition("agent", "Ready", "False", "Suspended",
                            _ready(ctx, "sys-j65-a2"),
                            label="j65.a2.suspended2")
        ctx.observe("agent", "suspend", "Ready", "Suspended",
                    key="agent/sys-j65-a2")
        agent = ctx.env.cluster.get("agent", "sys-j65-a2", ns)
        agent["spec"]["suspend"] = False
        ctx.env.cluster.put(agent)
        ctx.prove_condition("agent", "Ready", "True", "Ready",
                            _ready(ctx, "sys-j65-a2"),
                            label="j65.a2.resumed2")
        ctx.observe("agent", "resume", "Suspended", "Ready",
                    key="agent/sys-j65-a2")
        ctx.env.cluster.delete_pod("sys-j65-a2-server-0", ns)
        ctx.prove_condition("agent", "Ready", "False", "WorkerUnreachable",
                            _ready(ctx, "sys-j65-a2"),
                            label="j65.a2.degraded")
        ctx.observe("agent", "worker-unreachable", "Ready", "Degraded",
                    key="agent/sys-j65-a2")

        # a3: straight from ready into the lost pod.
        _create(ctx, engine, "sys-j65-a3")
        ctx.env.cluster.delete_pod("sys-j65-a3-server-0", ns)
        ctx.prove_condition("agent", "Ready", "False", "WorkerUnreachable",
                            _ready(ctx, "sys-j65-a3"),
                            label="j65.a3.degraded")
        ctx.observe("agent", "worker-unreachable", "Ready", "Degraded",
                    key="agent/sys-j65-a3")

        # a4: woken by a connection, then the pod goes.
        _create(ctx, engine, "sys-j65-a4")
        agent = ctx.env.cluster.get("agent", "sys-j65-a4", ns)
        agent["spec"]["suspend"] = True
        ctx.env.cluster.put(agent)
        ctx.observe("agent", "suspend", "Ready", "Suspended",
                    key="agent/sys-j65-a4")
        _patch(ctx, "sys-j65-a4",
               {"metadata": {"annotations": {_ANN: _now_rfc3339()}}})
        ctx.prove_condition("agent", "Ready", "True", "Ready",
                            _ready(ctx, "sys-j65-a4"),
                            label="j65.a4.woken")
        ctx.observe("agent", "connection-active", "Suspended", "Ready",
                    key="agent/sys-j65-a4")
        _patch(ctx, "sys-j65-a4", {"metadata": {"annotations": {_ANN: None}}})
        ctx.env.cluster.delete_pod("sys-j65-a4-server-0", ns)
        ctx.prove_condition("agent", "Ready", "False", "WorkerUnreachable",
                            _ready(ctx, "sys-j65-a4"),
                            label="j65.a4.degraded")
        ctx.observe("agent", "worker-unreachable", "Ready", "Degraded",
                    key="agent/sys-j65-a4")


CASES = [
    CaseSpec("J65-01",
             "agents degrade when their server pod is gone",
             "J65",
             "the WorkerUnreachable condition follows the pod loss from the "
             "ready, resumed and woken states",
             run_lost_server,
             engines=("opencode",)),
]
