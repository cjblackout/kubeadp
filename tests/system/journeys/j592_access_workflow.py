"""Journey J592: the access workflow records the owner and the token lifecycle.

When a run is granted its own access (Job.spec.access.rules), the controller
creates the run's own ServiceAccount and binds it to a Role (the access grant).
The grant object carries the owner identity as labels (access.go
accessOwnerLabels/annotations) so it can be attributed to the run that
requested it, and the run carries its own API-token lifecycle as annotations
(access_token.go: issued-at, expires-at, boot-id) so the controller can
decide when to re-issue the token.

This case grants a run a namespace-scoped rule to read a ConfigMap, and proves
the workflow by the state the controller records: the RoleBinding the
controller created carries the owner labels (access-owner-kind/name/namespace,
the run's kind, namespace and name), and the run carries the token annotations
(issued-at, expires-at, boot-id). The annotations/labels are the state the
controller tracks for the re-issue and the attribution; reading them is the
effect of the grant, not a read-back of a spec field.

Real-only: the offline product has no controller to create the grant or issue
the token, so the offline path records one honest marker.
"""
from __future__ import annotations

import os
import sys
from datetime import datetime, timezone

_SYSTEM_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from lib.wait import poll_until  # noqa: E402


def _offline_marker(ctx) -> None:
    ctx.assert_eq("access-workflow.real-only", ctx.env.mode, "fake")


def _job(ctx, name):
    return ctx.env.cluster.get("job", name, ctx.env.namespace) or {}


def _wait_access(ctx, name, timeout=120.0):
    """Wait until the run's own SA is recorded in status.access (the grant
    is converged), so the token annotations and the RoleBinding exist."""
    def _granted():
        sa = (_job(ctx, name).get("status") or {}).get("access") or {}
        return bool(sa.get("serviceAccountName")) and bool(sa.get("bindings"))
    poll_until(_granted, timeout=timeout, interval=2.0,
               desc="the access grant converges (run SA + bindings)")


def run_access_workflow(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    c = ctx
    ns = ctx.env.namespace
    team = "j592-team-%s" % engine
    proj = "j592-proj-%s" % engine
    ag = "j592-agent-%s" % engine
    job = "j592-job-%s" % engine

    # A ConfigMap the rule is allowed to read (the grant is for a real object).
    c.env.cluster.apply({
        "apiVersion": "v1", "kind": "ConfigMap",
        "metadata": {"name": "j592-cm", "namespace": ns},
        "data": {"note": "j592 accessible"},
    })
    c.env.cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1", "kind": "Team",
        "metadata": {"name": team, "namespace": ns},
        "spec": {"displayName": "J592 team"},
    })
    c.env.cluster.create_project(proj, ns, {"displayName": "J592"})
    c.env.cluster.create_agent(ag, ns, {
        "engine": engine, "workspaceDir": "/workspace",
        "teamRef": {"name": team}, "projects": [{"name": proj}],
    })

    # A namespace-scoped rule to read the ConfigMap: the controller binds the
    # run SA to a Role/RoleBinding (kubeadp-ar-*) carrying the owner labels.
    rules = [{
        "apiGroups": [""], "namespace": ns,
        "resources": ["configmaps"], "verbs": ["get", "list"],
    }]
    try:
        j = c.env.cluster.create_job(job, ns, {
            "agentRef": {"name": ag}, "project": proj,
            "model": "mock-model-a", "description": "j592 access workflow",
            "access": {"rules": rules},
        }, "noop", engine, "j592 access workflow", max_runtime=30)
        jname = (j.get("metadata") or {}).get("name") or job
        _wait_access(c, jname)

        # Effect 1: the run carries the token lifecycle annotations
        # (issued-at, expires-at, boot-id) that the controller sets when it
        # issues the run's own API token (access_token.go).
        ann = (_job(c, jname).get("metadata") or {}).get("annotations") or {}
        for key in ("access-token-issued-at", "access-token-expires-at",
                    "access-token-boot-id"):
            val = ann.get("kubeadp.io/%s" % key, "")
            c.prove("cluster", "the run's %s is recorded" % key,
                    bool(val), True,
                    "the controller records the run's token %s on the run" % key)
        # The issued-at is an RFC3339 timestamp the controller wrote.
        c.prove_pattern("cluster", "the run's access-token-issued-at is a timestamp",
                        ann.get("kubeadp.io/access-token-issued-at", ""),
                        r"^\d{4}-\d{2}-\d{2}T", "RFC3339 issued-at")

        # Effect 2: the RoleBinding the controller created (kubeadp-ar-*)
        # carries the owner labels (access-owner-kind/name/namespace) that
        # attribute the grant to the run (access.go).
        def _rb_labels():
            for rb in c.env.cluster.list("rolebinding", ns):
                if (rb.get("metadata", {}).get("name") or "").startswith("kubeadp-ar-"):
                    return (rb.get("metadata") or {}).get("labels") or {}
            return {}
        poll_until(lambda: _rb_labels().get("kubeadp.io/access-owner-name"),
                   timeout=120.0, interval=2.0,
                   desc="the access RoleBinding carries the owner labels")
        labels = _rb_labels()
        c.prove("cluster", "the grant is bound to the run's kind",
                labels.get("kubeadp.io/access-owner-kind", ""), "Job",
                "the owner label records the run's kind")
        c.prove("cluster", "the grant is bound to the run's name",
                labels.get("kubeadp.io/access-owner-name", ""), jname,
                "the owner label records the run's name")
        c.prove("cluster", "the grant is bound to the run's namespace",
                labels.get("kubeadp.io/access-owner-namespace", ""), ns,
                "the owner label records the run's namespace")
    finally:
        c.env.cluster.delete_kind("Job", job, ns)
        c.env.cluster.delete_kind("Agent", ag, ns)
        c.env.cluster.delete_kind("Project", proj, ns)
        c.env.cluster.delete_kind("Team", team, ns)
        c.env.cluster.delete_kind("ConfigMap", "j592-cm", ns)


CASES = [
    CaseSpec(case_id="J592-01",
             title="The access workflow records the grant owner and the token lifecycle",
             journey="J592",
             description="A run granted a namespace-scoped rule gets its own "
                         "ServiceAccount and a RoleBinding (kubeadp-ar-*); the "
                         "case proves the RoleBinding carries the owner labels "
                         "(access-owner-kind/name/namespace) and the run carries "
                         "the token lifecycle annotations (issued-at, "
                         "expires-at, boot-id).",
             run=run_access_workflow),
]
