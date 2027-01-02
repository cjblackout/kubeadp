# Copyright Contributors to the kubeadp project
"""Shared helpers of the rows of all areas (wait, probe job, mesh).
Registers nothing: the rows files import from here instead of carrying
their own copy of the same helper."""
from __future__ import annotations

import re
import time
from contextlib import contextmanager

from lib.wait import poll_until
from truth import resource


def gone(ctx, kind, name, ns):
    """The deletion of a 'finally' (RULES.md rule 4): 'not found' is
    gone; every other failure is reported. Offline, the world's store
    keeps it. One copy for all areas.

    The delete is idempotent and the API server may answer a transient
    failure (for example 'Couldn't get current server API group list'
    mid discovery), so a non-NotFound answer is retried in a bound
    before it is reported."""
    cluster = ctx.env.cluster
    if getattr(ctx.env, "mode", "real") != "real":
        cluster.delete_kind(kind, name, ns)
        return
    for attempt in range(3):
        try:
            cluster._run("kubectl", "delete", resource(kind), name, "-n", ns,
                         "--wait=false")
            return
        except Exception as e:
            if "NotFound" in str(e):
                return
            if attempt == 2:
                raise
            time.sleep(2.0)


def probe_timeout(world) -> float:
    """The default wait for a row effect: the walker's note, else 240 s."""
    return world.notes.get("probe_timeout", 240.0)


def snapshot(world) -> str:
    """The product state a failed wait met: phase, worker status, the reason
    and message of every condition, and the last action with its error. It is
    read from the world's objects (the case's job, or the job the case named
    in world.notes['job']) and is meant to be appended to a failed wait, so a
    re-run names what it saw last instead of only the sentence. \"\" when
    there is no object to read (nothing useful to add)."""
    cluster = getattr(getattr(world, "ctx", None), "env", None)
    if cluster is None:
        return ""
    cluster = getattr(cluster, "cluster", None)
    ns = getattr(getattr(world.ctx, "env", None), "namespace", "")
    if cluster is None or not ns:
        return ""
    case = getattr(world.ctx, "case", None)
    names: list = []
    if case is not None and getattr(case, "case_id", ""):
        names.append(case.case_id)
        # A job of a case is named sys-<case id without other characters>-...
        stem = "sys-" + re.sub(r"[^a-z0-9]", "", case.case_id.lower())
        names += [n for n in ((j.get("metadata") or {}).get("name") or ""
                              for j in cluster.list("job", ns) or [])
                  if n.startswith(stem)]
    names.append(world.notes.get("job") or "")
    seen: list = []
    parts: list = []
    for n in names:
        if not n or n in seen:
            continue
        seen.append(n)
        obj = cluster.get("job", n, ns) or {}
        status = obj.get("status") or {}
        bits = []
        if status.get("phase"):
            bits.append("phase=%s" % status.get("phase"))
        worker = status.get("worker") or {}
        if worker:
            bits.append("worker.status=%s" % (worker.get("status") or "?"))
            res = worker.get("result")
            if isinstance(res, str) and res.strip():
                bits.append("worker.result=%r" % res[:80])
        conds = ["%s=%s/%s(%s)" % (
            (co.get("type") or ""), (co.get("status") or ""),
            (co.get("reason") or ""), ((co.get("message") or "")[:80]))
            for co in (status.get("conditions") or [])]
        if conds:
            bits.append("conditions[%s]" % ", ".join(conds))
        actions = status.get("actions") or []
        if actions:
            last = actions[-1] or {}
            err = last.get("error") or last.get("result")
            bits.append("last_action=%s%s" % (
                last.get("type") or "?", (":%s" % str(err)[:80] if err else "")))
        if bits:
            parts.append("job %s: %s" % (n, "; ".join(bits)))
    return " | ".join(parts)


def within(world, fn, timeout=None, interval=2.0) -> bool:
    """True once fn() is truthy inside the timeout (default probe_timeout),
    else False (the caller asserts, so a timeout is a plain False and never
    an error). A timeout leaves a snapshot of what was seen last on
    world.ctx.wait_diag, which the failing assertion then names."""
    timeout = probe_timeout(world) if timeout is None else timeout
    try:
        poll_until(fn, timeout=timeout, interval=interval, desc="row effect")
        return True
    except TimeoutError:
        world.ctx.wait_diag = snapshot(world)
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
            gone(ctx, "job", job, ns)
