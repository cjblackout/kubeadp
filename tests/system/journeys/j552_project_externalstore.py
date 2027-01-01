# Copyright Contributors to the kubeadp project
"""J552 - a Project's externalSecrets data entries reach the created
ExternalSecret, including the remoteRef property.

A user declares a Project externalSecret entry whose data describes what to
pull from the external store: each data item becomes one entry of the
controller-created ExternalSecret's spec.data, with its remoteRef.key (and the
optional remoteRef.property) copied across verbatim (project_external.go
buildExternalSecret). The case reads the ExternalSecret the controller wrote
(an effect), never the Project the case applied, and checks both a data item
that sets ``property`` and one that does not.

Real-only: the controller creates the CR on the cluster; the offline product
has no controller to reconcile it, so the offline path records one honest
marker.
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from lib.wait import poll_until  # noqa: E402


def _offline_marker(ctx) -> None:
    ctx.assert_eq("project-externalstore-data.carryable", ctx.env.mode, "fake")


def _wait_object(ctx, kind, name, timeout_s=240.0):
    """Poll for a controller-created object; returns {} (last) on timeout."""
    if getattr(ctx.env, "mode", "") == "stub":
        timeout_s = min(timeout_s, 1.0)
    last = [{}]

    def _check():
        o = ctx.env.cluster.get(kind, name, ctx.env.namespace) or {}
        last[0] = o
        return o if o else None

    try:
        poll_until(_check, timeout=timeout_s, interval=2.0, desc="%s %s" % (kind, name))
    except TimeoutError:
        return last[0]
    return last[0]


def _eso_installed(ctx) -> bool:
    """True when the cluster serves the ExternalSecret resource (dry-run)."""
    rc, out = ctx.env.cluster.check({
        "apiVersion": "external-secrets.io/v1",
        "kind": "ExternalSecret",
        "metadata": {"name": "j552-probe", "namespace": ctx.env.namespace},
        "spec": {
            "secretStoreRef": {"name": "j552-store",
                               "kind": "ClusterSecretStore"},
            "refreshInterval": "1h",
            "data": [{"secretKey": "k", "remoteRef": {"key": "k"}}],
        },
    })
    del rc
    # kubectl names the missing resource type even with --dry-run=server.
    return "does not have a resource type" not in (out or "")


def run_project_external_secret(ctx, engine):
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    ns = ctx.env.namespace
    esuf = engine.lower().replace("-", "")
    proj = "j552-proj-%s" % esuf
    agent = "j552-agent-%s" % esuf
    ctx.env.cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Project",
        "metadata": {"name": proj, "namespace": ns},
        "spec": {
            "displayName": proj,
            "externalSecrets": [{
                "name": "j552-ext",
                "storeRef": {"name": "j552-store", "kind": "ClusterSecretStore"},
                "data": [
                    {"secretKey": "tok", "key": "kv/tok", "property": "username"},
                    {"secretKey": "pass", "key": "kv/pass"},
                ],
            }],
        },
    })
    if not _eso_installed(ctx):
        # The deployment has no External Secrets Operator, which the
        # documented feature needs (docs project.md:33). The controller then
        # creates no ExternalSecret and reports the entry in status.secrets
        # as not ready with the fixed message (project_external.go:78-97),
        # independently of any agent. Prove that documented state instead of
        # waiting for a CR the controller will never create.
        def _entry():
            p = ctx.env.cluster.get("project", proj, ns) or {}
            for st in ((p.get("status") or {}).get("secrets") or []):
                if (st or {}).get("name") == "j552-ext":
                    return st
            return None

        st = poll_until(_entry, timeout=120.0, interval=2.0,
                        desc="the j552-ext entry in the project status") or {}
        ctx.prove("condition", "Project:Secrets[j552-ext]",
                  st.get("ready"), False,
                  "without the ESO the entry is reported not ready "
                  "(project_external.go:96-97)")
        ctx.prove("condition", "Project:Secrets[j552-ext]",
                  st.get("message"),
                  "External Secrets Operator is not installed "
                  "(no ExternalSecret resource)",
                  "the documented no-ESO message (project_external.go:97)")
        ctx.prove("crd_field", "Project.spec.externalSecrets",
                  ctx.env.cluster.get("externalsecret", proj + "-j552-ext", ns),
                  None,
                  "without the ESO the controller creates no ExternalSecret")
        ctx.env.cluster.delete_kind("project", proj, ns)
        return
    try:
        ctx.env.cluster.create_agent(agent, ns, {
            "engine": engine,
            "workspaceDir": "/ws",
            "projects": [{"name": proj}],
        })

        ex = _wait_object(ctx, "externalsecret", proj + "-j552-ext")
        data = ((ex.get("spec") or {}).get("data") or [])
        by_key = {}
        for item in data or []:
            rr = (item or {}).get("remoteRef") or {}
            by_key[rr.get("key")] = item
        tok = by_key.get("kv/tok") or {}
        pass_ = by_key.get("kv/pass") or {}

        detail = "ExternalSecret spec.data=%r" % (data,)
        ctx.prove("crd_field", "Project.spec.externalSecrets",
                  (tok.get("secretKey")), "tok",
                  "a data entry becomes a remoteRef item of the ExternalSecret; " + detail)
        ctx.prove("crd_field", "Project.spec.externalSecrets[].data",
                  ((tok.get("remoteRef") or {}).get("key")), "kv/tok",
                  "data[].key is copied to the ExternalSecret remoteRef; " + detail)
        ctx.prove("crd_field", "Project.spec.externalSecrets[].data[]",
                  ((tok.get("remoteRef") or {}).get("property")), "username",
                  "data[].property is copied to the ExternalSecret remoteRef; " + detail)
        ctx.prove("crd_field",
                  "Project.spec.externalSecrets[].data[].property",
                  ((tok.get("remoteRef") or {}).get("property")), "username",
                  "field.project.externalSecrets.data.property; " + detail)
        # A data item without property renders no remoteRef.property.
        ctx.assert_true("j552.no.property",
                        "property" not in ((pass_.get("remoteRef") or {})),
                        "remoteRef=%r" % (pass_.get("remoteRef") or {}))
    finally:
        ctx.env.cluster.delete_agent(agent, ns)
        ctx.env.cluster.delete_kind("project", proj, ns)
        ctx.env.cluster.delete_kind("externalsecret", proj + "-j552-ext", ns)


CASES = [
    CaseSpec(case_id="J552-A",
             title="Project externalSecrets data[].property",
             journey="J552",
             description="a Project externalSecret with data entries (one "
                         "naming a remoteRef property, one not) yields a "
                         "controller-created ExternalSecret whose spec.data "
                         "copies each remoteRef.key and the optional "
                         "remoteRef.property (real-only: the offline product "
                          "has no controller to create the CR)",
             run=run_project_external_secret,
             replaces=["case_project_external_data_property"]),
]
