# Copyright Contributors to the kubeadp project
"""Shared helpers of the rows of all areas (wait, probe job, mesh).
Registers nothing: the rows files import from here instead of carrying
their own copy of the same helper."""
from __future__ import annotations

import time
from contextlib import contextmanager

from lib.wait import poll_until


def probe_timeout(world) -> float:
    """The default wait for a row effect: the walker's note, else 240 s."""
    return world.notes.get("probe_timeout", 240.0)


def within(world, fn, timeout=None, interval=2.0) -> bool:
    """True once fn() is truthy inside the timeout (default probe_timeout),
    else False (the caller asserts, so a timeout is a plain False and never
    an error)."""
    timeout = probe_timeout(world) if timeout is None else timeout
    try:
        poll_until(fn, timeout=timeout, interval=interval, desc="row effect")
        return True
    except TimeoutError:
        return False


def tag() -> str:
    """A short unique name suffix (time-based)."""
    return "x%d" % (int(time.time() * 1000) % 100000000)


def mesh_token(world, agent):
    """The pod-bound A2A mesh token of the agent's pod, or None while the
    pod is not up (the sender of an a2a message is this token, never a body
    field)."""
    cluster, ns = world.ctx.env.cluster, world.ctx.env.namespace
    pods = cluster.list_labeled("pod", ns, "kubeadp.io/agent", agent) or []
    if not pods:
        return None
    pod = pods[0]["metadata"]["name"]
    tok = cluster.exec_in_pod(
        pod, ns, ["sh", "-c", 'cat "$KUBEADP_A2A_SA_TOKEN_FILE"']) or ""
    return tok.strip() or None


@contextmanager
def probe_job(world, prompt, agent=None, project=None):
    """A throwaway job on the named agent (default: the world agent); yields
    (job_obj, fs) and deletes the job after the probe has read the run."""
    ctx = world.ctx
    ns = ctx.env.namespace
    agent = agent or world.names["Agent"]
    job = "%s-run-%d" % (agent, int(time.time() * 1000) % 100000000)
    job_obj = ctx.env.cluster.create_job(
        job, ns,
        {"agentRef": {"name": agent},
         "project": project or world.names["Project"],
         "model": "mock-model-a",
         "description": prompt},
        "noop", ctx.engine, "row run probe", max_runtime=30, wait_terminal=True)
    try:
        yield job_obj, (ctx.env.pod_fs(job_obj) if job_obj is not None else None)
    finally:
        if job_obj is not None:
            try:
                ctx.env.cluster.delete_kind("job", job, ns)
            except Exception:
                pass
