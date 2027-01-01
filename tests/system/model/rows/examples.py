# Copyright Contributors to the kubeadp project
"""One worked example of each part of the contract (model/contract.py)."""
from __future__ import annotations

import json

import contract as c
from lib.wait import poll_until

_GROUP = "kubeadp.io/v1alpha1"

# --- rows and their probes ---------------------------------------------------

c.rows(
    c.Row("Agent.spec.suspend", good=(True, False), probe="server_replicas", effect=c.NOW),
    c.Row("Job.spec.displayName", good=("first name", "second name"), probe="same_in_rest", effect=c.NOW),
)


@c.probe("server_replicas")
def server_replicas(world, row, value):
    """A suspended agent has no server: seen in the Deployment, not in the Agent."""
    want, cluster = (0 if value else 1), world.ctx.env.cluster
    seen = [None]

    def ready():
        d = cluster.get("deployment", world.names["Agent"] + "-server", world.ctx.env.namespace) or {}
        seen[0] = ((d.get("spec") or {}).get("replicas"), (d.get("status") or {}).get("readyReplicas") or 0)
        return seen[0] == (want, want)
    try:
        # The walker sets probe_timeout for its offline self-proof, where a
        # broken product must be given up quickly, not after the real budget.
        poll_until(ready, timeout=world.notes.get("probe_timeout", 240.0),
                   interval=3, desc="replicas of the agent's server")
    except TimeoutError:
        world.notes["late"] = row.point
    return seen[0], (want, want)


@c.probe("same_in_rest")
def same_in_rest(world, row, value):
    """What the console and the command line show: the answer of the REST API."""
    answer = world.ctx.env.rest.get_json(world.url(row.kind))
    return answer.get(row.path.split(".")[-1]), value


# --- one action, several ways ------------------------------------------------

@c.driver("stop job", "rest")
def stop_rest(world):
    world.ctx.env.rest.post_json(world.url("Job") + "/stop", {})


@c.driver("stop job", "cli")
def stop_cli(world):
    rest, name = world.ctx.env.rest, world.names["Job"]
    world.ctx.prove_cli("job stop", ["job", "stop", name, "--server", rest.base, "--token", rest.token,
                                     "-n", world.ctx.env.namespace], name)


@c.driver("stop job", "kubectl")
def stop_kubectl(world):
    world.ctx.env.cluster.apply({"apiVersion": _GROUP, "kind": "Job", "metadata": {
        "name": world.names["Job"], "namespace": world.ctx.env.namespace,
        "annotations": {"kubeadp.io/stop": "true"}}}, server_side=True)


# --- watching ----------------------------------------------------------------

@c.observer
class events:
    """The event reasons of every object of the world."""

    def __init__(self, world):
        self.world = world

    def __enter__(self):
        return self

    def __exit__(self, *exc):
        w = self.world
        w.notes["events"] = {k: w.ctx.env.cluster.events_for(k.lower(), n, w.ctx.env.namespace)
                             for k, n in w.names.items()}
        return False


@c.invariant
def rest_shows_the_state_of_the_cluster(world):
    out = []
    for kind in ("Job", "AgentSession"):
        if kind not in world.names or not world.get(kind):
            continue
        phases = [None, None]

        def same():
            phases[0] = (world.get(kind).get("status") or {}).get("phase")
            phases[1] = world.ctx.env.rest.get_json(world.url(kind)).get("phase")
            return phases[0] == phases[1]
        try:
            # The walker sets invariant_timeout for its offline self-proof.
            poll_until(same, timeout=world.notes.get("invariant_timeout", 10.0),
                       interval=1, desc="the same phase")
        except TimeoutError:
            out.append("%s: cluster %r, REST %r" % (kind, phases[0], phases[1]))
    return out


@c.invariant
def no_token_in_the_objects(world):
    token = getattr(world.ctx.env.rest, "token", "")
    return [k for k in world.names if token and token in json.dumps(world.get(k))]
