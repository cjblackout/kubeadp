"""Journey J593: the run records its credential delivery and the session its apply.

The controller delivers a run's credentials from the Secret it references and
re-delivers them when their payload changes, recording the fingerprint as
``kubeadp.io/credentials-hash`` and the delivering worker's boot id as
``kubeadp.io/credentials-boot-id`` on the run (run_creds.go); it records what
an AgentSession last accepted as ``kubeadp.io/applied-session``
(agentsession_apply.go) so the apply is idempotent; and it records the content
hash of the rendered context ConfigMap as ``kubeadp.io/context-hash``
(context_processor.go) so the context is re-synced when its content changes.

This case runs a Job that names a Secret in spec.credentials and applies a
session on an Agent attached to a Project that carries a text context, and
proves the workflow by the state the controller records: while the run is
up, it carries the credential fingerprint (a 64-hex hash) and the boot id of
the agent's worker, the credential status is Delivered from the job, and the
Credentials condition says delivered; when the run ends, the annotations are
removed and the condition revokes. The session carries the applied-session
record, and the context ConfigMap the controller rendered carries the
context hash. These annotations are the state the controller tracks for
re-delivery, idempotent apply and re-sync; reading them is the effect, not a
read-back of a spec field.

Real-only: the offline product has no controller to deliver credentials,
apply a session or render a context, so the offline path records one honest
marker.
"""
from __future__ import annotations

import os
import sys
import time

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


def _cond(obj, ctype):
    for c in (obj.get("status") or {}).get("conditions") or []:
        if (c or {}).get("type") == ctype:
            return c
    return {}


def _agent_boot_id(ctx, agent, ns):
    # The worker reports its boot id a few seconds after the Agent is
    # Ready, so wait for it instead of reading it once.
    def _boot():
        obj = ctx.env.cluster.get("agent", agent, ns) or {}
        return (((obj.get("status") or {}).get("worker") or {}).get("bootId")) or ""

    return poll_until(_boot, timeout=120.0, interval=2.0,
                      desc="the worker boot id of %s" % agent)


def _cred_status(job, name):
    for c in (job.get("status") or {}).get("credentials") or []:
        if (c or {}).get("name") == name:
            return c
    return {}


def run_apply(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    c = ctx
    ns = ctx.env.namespace
    team = "j593-team-%s" % engine
    proj = "j593-proj-%s" % engine
    ag = "j593-agent-%s" % engine
    sec = "j593-secret-%s" % engine
    job = "j593-job-%s" % engine
    sess = "j593-sess-%s" % engine

    c.env.cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1", "kind": "Team",
        "metadata": {"name": team, "namespace": ns},
        "spec": {"displayName": "J593 team"},
    })
    # A text context: the controller renders it into the Agent's context
    # ConfigMap (<agent>-server-context) that carries the context-hash
    # annotation.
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
    # The worker boot id appears once the server pod is Ready and the
    # controller has synced the worker info (worker_sync.go reads info.BootID);
    # it is not set by create_agent(wait_ready). Wait for it before the run and
    # prove it as an observable, not a bare assert.
    boot_id = ""
    _deadline = time.time() + 180.0
    while time.time() < _deadline:
        boot_id = _agent_boot_id(ctx, ag, ns)
        if boot_id:
            break
        time.sleep(2.0)
    c.prove("object", "the agent reports its worker boot id before a run",
            bool(boot_id), True,
            "status.worker.bootId is set once the server pod reports its info")
    # The Secret the run's credential references.
    c.env.cluster.apply({
        "apiVersion": "v1", "kind": "Secret",
        "metadata": {"name": sec, "namespace": ns},
        "stringData": {"token": "j593-run-token-%s" % engine},
    })

    try:
        # Effect 1: the run carries the credential annotations (hash + boot
        # id) that the controller records when it delivers the run's
        # credentials (run_creds.go), and the credential status reports the
        # delivered Secret from the job.
        j = c.env.cluster.create_job(job, ns, {
            "agentRef": {"name": ag}, "project": proj,
            "model": "mock-model-a", "description": "RUN: sleep 60",
            "credentials": [{"name": "j593", "env": "J593_TOKEN",
                             "secretRef": {"name": sec, "key": "token"}}],
        }, "noop", engine, "j593 run credentials", max_runtime=240,
          wait_terminal=False)
        jname = (j.get("metadata") or {}).get("name") or job

        def _delivered():
            j = _job(c, jname)
            ann = _ann(j)
            if (j.get("status") or {}).get("phase") != "Running":
                return None
            if not ann.get("kubeadp.io/credentials-hash"):
                return None
            return j if _cred_status(j, "j593").get("state") == "Delivered" else None

        poll_until(_delivered, timeout=180.0, interval=2.0,
                   desc="the run's credentials are delivered and recorded")
        j = _job(c, jname)
        jann = _ann(j)
        c.prove_pattern("kubeadp_io", "kubeadp.io/credentials-hash",
                        jann.get("kubeadp.io/credentials-hash", ""), r"^[0-9a-f]{64}$",
                        "the controller records the run credentials fingerprint")
        c.prove("kubeadp_io", "kubeadp.io/credentials-boot-id",
                jann.get("kubeadp.io/credentials-boot-id", ""), boot_id,
                "the recorded boot id is the agent's worker boot id")
        c.prove_condition("job", "Credentials", "True", "Delivered", _cond(j, "Credentials"))
        c.prove("crd", "job.status.credentials[0]", _cred_status(j, "j593"),
                {"name": "j593", "origin": "job", "secretName": sec, "key": "token",
                 "env": "J593_TOKEN", "state": "Delivered"},
                "the delivered credential reports its origin and the Secret")

        # Effect 2: the agent Deployment pod template carries the
        # context-hash annotation computed from <ag>-server-context
        # (agent_controller.go:599-601, context_processor.go:28).
        def _context_hash():
            dep = c.env.cluster.get("deployment", ag + "-server", ns) or {}
            tpl_meta = ((dep.get("spec") or {}).get("template") or {}).get("metadata") or {}
            return _ann({"metadata": tpl_meta}).get("kubeadp.io/context-hash", "")
        poll_until(_context_hash, timeout=120.0, interval=2.0,
                   desc="the agent deployment pod template carries the context hash")
        c.prove_pattern("kubeadp_io", "kubeadp.io/context-hash", _context_hash(),
                        r"^[0-9a-f]{16,}$",
                        "the controller records the context content hash on the pod template")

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
        c.prove_pattern("kubeadp_io", "kubeadp.io/applied-session", _applied(),
                        r"^applied\+[0-9a-f]+",
                        "the controller records what the session last accepted")

        # Effect 4: the run ends: the credential annotations are removed and
        # the condition revokes (run_creds.go clearRunCreds).
        poll_until(lambda: (_job(c, jname).get("status") or {}).get("phase") == "Completed",
                   timeout=300.0, interval=3.0, desc="the run completes")
        jann = _ann(_job(c, jname))
        c.assert_not_in("creds.revoke.hash", "kubeadp.io/credentials-hash", jann)
        c.assert_not_in("creds.revoke.boot-id", "kubeadp.io/credentials-boot-id", jann)
        c.prove_condition("job", "Credentials", "False", "Revoked", _cond(j, "Credentials"))
    finally:
        c.env.cluster.delete_kind("AgentSession", sess, ns)
        c.env.cluster.delete_kind("Job", job, ns)
        c.env.cluster.delete_agent(ag, ns)
        c.env.cluster.delete_kind("Project", proj, ns)
        c.env.cluster.delete_kind("Team", team, ns)
        c.env.cluster.delete_kind("Secret", sec, ns)


CASES = [
    CaseSpec(case_id="J593-01",
             title="The run records its credentials and the session its apply",
             journey="J593",
             description="A run with a Secret in spec.credentials carries while it runs the "
                         "credential fingerprint (64-hex hash), the boot id of the agent's "
                         "worker, the Delivered status from the job and the Credentials "
                         "condition; when it ends the annotations are removed and the "
                         "condition revokes. The applied session carries the applied-session "
                         "record, and the rendered context ConfigMap carries the context hash.",
             run=run_apply),
]
