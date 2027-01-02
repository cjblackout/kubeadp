"""Journey J458: the worker-ready to worker-unreachable transition pair.

An agent that just became Ready degrades when its daemon stops answering
(internal/controller/agent_state.go:102-115, Ready=False/WorkerUnreachable),
and recovers when the daemon answers again. The pair recorded here is
Pending--worker-ready-->Ready followed by Ready--worker-unreachable-->Degraded,
read back from the agent's conditions while the agent is cut off
from the network.
"""

from __future__ import annotations

from framework import CaseSpec
from lib.cleanup import CleanupStack
from lib.wait import poll_until

ENGINES = ["opencode"]


def _cond(obj, ctype):
    for c in ((obj.get("status") or {}).get("conditions") or []):
        if c.get("type") == ctype:
            return c
    return {}


def run_ready_degrades(ctx, engine):
    """The fresh Ready agent degrades when its daemon freezes."""
    ns = ctx.env.namespace
    agent = "sys-j458-a-%s" % engine
    cluster = ctx.env.cluster

    with CleanupStack() as cleanup:
        cleanup.add(lambda: cluster.delete_agent(agent, ns),
                    "delete agent " + agent)

        cluster.create_agent(agent, ns, {"engine": engine,
                                         "workspaceDir": "/workspace"})
        stored_a = ((cluster.get("agent", agent, ns) or {}).get("spec") or {})
        ctx.assert_eq("j458.agent.stored", stored_a.get("engine", ""), engine,
                      detail="the agent did not store its engine")

        last = [{}]

        def _ready():
            obj = cluster.get("agent", agent, ns) or {}
            last[0] = obj
            return obj if (obj.get("status") or {}).get("ready") is True else None

        try:
            poll_until(_ready, timeout=240.0, interval=5.0,
                       desc="j458 agent ready")
        except TimeoutError:
            ctx.fail("j458.agent.ready",
                     "the agent never became ready: %s"
                     % str(_cond(last[0], "Ready"))[-200:])
            return
        reason = _cond(last[0], "Ready").get("reason") or ""
        ctx.prove_condition("agent", "Ready", "True", "Ready",
                            _cond(last[0], "Ready"),
                            label="j458.ready")
        ctx.observe("agent", "worker-ready", "Pending", "Ready",
                    key=agent, observed=reason)

        pods = cluster.list_labeled("pod", ns, "kubeadp.io/agent", agent)
        pod = ((pods[0].get("metadata") or {}).get("name", "") if pods else "")
        ctx.assert_eq("j458.pod.found", pod != "", True,
                      detail="no server pod for %s" % agent)

        # Freeze the daemon: the worker stops answering the controller.
        cluster.cut_off(pod, ns)
        try:
            deg = [{}]

            def _degraded():
                obj = cluster.get("agent", agent, ns) or {}
                deg[0] = obj
                c = _cond(obj, "WorkerReachable")
                return obj if (c.get("status") == "False"
                               and c.get("reason") == "WorkerUnreachable") else None

            try:
                poll_until(_degraded, timeout=120.0, interval=5.0,
                           desc="j458 agent degraded")
            except TimeoutError:
                deg[0] = cluster.get("agent", agent, ns) or {}
            c = _cond(deg[0], "WorkerReachable")
            ctx.assert_eq("j458.degraded", c.get("reason"), "WorkerUnreachable",
                          detail="the agent never degraded: %s" % str(c)[-200:])
            ctx.observe("agent", "worker-unreachable", "Ready", "Degraded",
                        key=agent,
                        observed="Degraded" if c.get("reason") == "WorkerUnreachable" else (c.get("reason") or ""))
        finally:
            cluster.reconnect(pod, ns)

        rec = [{}]

        def _recovered():
            obj = cluster.get("agent", agent, ns) or {}
            rec[0] = obj
            c = _cond(obj, "Ready")
            return obj if (c.get("status") == "True"
                           and c.get("reason") == "Ready") else None

        try:
            poll_until(_recovered, timeout=180.0, interval=5.0,
                       desc="j458 agent recovered")
        except TimeoutError:
            rec[0] = cluster.get("agent", agent, ns) or {}
        ctx.assert_eq("j458.recovered", _cond(rec[0], "Ready").get("reason"),
                      "Ready",
                      detail="the agent never recovered: %s"
                             % str(_cond(rec[0], "Ready"))[-200:])


CASES = [
    CaseSpec("J458-01", "the fresh Ready agent degrades and recovers",
             "agents", "worker-ready into worker-unreachable in one life",
             run=run_ready_degrades),
]
