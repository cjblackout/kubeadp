"""Journey J593: the run records its credential delivery and the session its apply.

The controller re-delivers a run's credentials when their hash (or the pod's
boot id) changes, recording both as annotations on the run (run_creds.go
runCredsHashAnnotation / runCredsBootIDAnnotation); it records what an
AgentSession last accepted as ``kubeadp.io/applied-session`` (agentsession_apply.go
recordAppliedSession) so the apply is idempotent; and it records the content
hash of a context ConfigMap as ``kubeadp.io/context-hash`` (context_processor.go)
so the context is re-synced when its content changes.

This case runs a Job and applies a session on an Agent attached to a Project
that carries a text context, and proves the workflow by the state the
controller records: the run carries the credential annotations (hash + boot
id), the session carries the applied-session record, and the context
ConfigMap the controller rendered carries the context hash. The annotations
are the state the controller tracks for re-delivery, idempotent apply and
re-sync; reading them is the effect, not a read-back of a spec field.

Real-only: the offline product has no controller to deliver credentials,
apply a session or render a context, so the offline path records one honest
marker.
"""
from __future__ import annotations

import os
import sys

_SYSTEM_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from lib.wait import poll_until  # noqa: E402


def _offline_marker(ctx) -> None:
    ctx.assert_eq("run-apply.real-only", ctx.env.mode, "fake")


def _job(ctx, name):
    return ctx.env.cluster.get("job", name, ctx.env.namespace) or {}


def _ann(obj):
    return (obj.get("metadata") or {}).get("annotations") or {}


def run_apply(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    c = ctx
    ns = ctx.env.namespace
    team = "j593-team-%s" % engine
    proj = "j593-proj-%s" % engine
    ag = "j593-agent-%s" % engine
    job = "j593-job-%s" % engine
    sess = "j593-sess-%s" % engine

    c.env.cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1", "kind": "Team",
        "metadata": {"name": team, "namespace": ns},
        "spec": {"displayName": "J593 team"},
    })
    # A text context: the controller renders it into a context ConfigMap that
    # carries the context-hash annotation.
    c.env.cluster.create_project(proj, ns, {
        "displayName": "J593",
        "contexts": [{"name": "j593-note", "type": "Text",
                      "text": "j593 context content"}],
    })
    c.env.cluster.create_agent(ag, ns, {
        "engine": engine, "workspaceDir": "/workspace",
        "teamRef": {"name": team}, "projects": [{"name": proj}],
        "hosts": ["jobs", "sessions"],
    })

    def _context_hash():
        for cm in c.env.cluster.list("configmap", ns):
            if _ann(cm).get("kubeadp.io/context-hash"):
                return _ann(cm)["kubeadp.io/context-hash"]
        return ""

    try:
        # Effect 1: the run carries the credential annotations (hash + boot
        # id) that the controller records when it delivers the run's
        # credentials (run_creds.go).
        j = c.env.cluster.create_job(job, ns, {
            "agentRef": {"name": ag}, "project": proj,
            "model": "mock-model-a", "description": "j593 run credentials",
        }, "noop", engine, "j593 run credentials", max_runtime=30,
          wait_terminal=True)
        jname = (j.get("metadata") or {}).get("name") or job
        def _creds():
            return bool(_ann(_job(c, jname)).get("kubeadp.io/credentials-hash"))
        poll_until(_creds, timeout=120.0, interval=2.0,
                   desc="the run's credential hash is recorded")
        jann = _ann(_job(c, jname))
        c.prove("cluster", "the run carries the credentials hash",
                bool(jann.get("kubeadp.io/credentials-hash")), True,
                "the controller records the run credentials hash on the run")
        c.prove("cluster", "the run carries the credentials boot id",
                bool(jann.get("kubeadp.io/credentials-boot-id")), True,
                "the controller records the run credentials boot id on the run")

        # Effect 2: the context ConfigMap the controller rendered carries the
        # context-hash annotation (context_processor.go).
        poll_until(lambda: _context_hash(), timeout=120.0, interval=2.0,
                   desc="the context ConfigMap carries the context hash")
        c.prove_pattern("cluster", "the context ConfigMap carries a context hash",
                        _context_hash(), r"^[0-9a-f]{16,}$",
                        "the controller records the context content hash")

        # Effect 3: the session carries the applied-session record
        # (agentsession_apply.go recordAppliedSession: applied+<ConfigHash>).
        code, _body = c.env.rest.request(
            "POST", "/api/v1/namespaces/%s/agentsessions" % ns,
            {"name": sess, "agentName": ag, "project": proj,
             "model": "mock-model-a"})
        c.assert_eq("session.create.code", code, 201)
        _code, _ = c.env.rest.request(
            "POST", "/api/v1/namespaces/%s/agentsessions/%s/start" % (ns, sess), {})
        def _applied():
            s = c.env.cluster.get("agentsession", sess, ns) or {}
            return _ann(s).get("kubeadp.io/applied-session", "")
        poll_until(lambda: _applied().startswith("applied+"), timeout=180.0,
                   interval=2.0, desc="the session is applied (applied+<hash>)")
        c.prove_pattern("cluster", "the session carries the applied-session record",
                        _applied(), r"^applied\+",
                        "the controller records what the session last accepted")
    finally:
        c.env.cluster.delete_kind("AgentSession", sess, ns)
        c.env.cluster.delete_kind("Job", job, ns)
        c.env.cluster.delete_kind("Agent", ag, ns)
        c.env.cluster.delete_kind("Project", proj, ns)
        c.env.cluster.delete_kind("Team", team, ns)


CASES = [
    CaseSpec(case_id="J593-01",
             title="The run records its credentials and the session its apply",
             journey="J593",
             description="A run and a session on an Agent attached to a Project "
                         "with a text context; the case proves the run carries "
                         "the credential annotations (hash + boot id), the "
                         "session carries the applied-session record, and the "
                         "context ConfigMap carries the context hash.",
             run=run_apply),
]
