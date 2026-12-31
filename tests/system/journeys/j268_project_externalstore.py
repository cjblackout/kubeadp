"""Journey J268: the external secrets of a Project (spec.externalSecrets).

Each entry in Project.spec.externalSecrets describes a Secret kept in sync
from an external store (OpenBao, Vault, Bitwarden, ...) by the External
Secrets Operator. The controller's effect for an entry is to create one
ExternalSecret CR (external-secrets.io/v1) named ``<project>-<entry>``
(project_external.go ProjectSecretName), mirroring the entry's data and
dataFrom: ``spec.data[].remoteRef.key`` carries the store path of a data
entry, ``spec.dataFrom[].extract.key`` carries the store path of a dataFrom
entry, and ``spec.target.name`` is the Secret the store syncs into.

The case attaches an Agent to the Project, waits for the controller to
create the ExternalSecret CR, and proves the entry's data / dataFrom keys
by reading the created CR -- an independent object the controller
produced, not a read-back of the Project.

Real-only: the controller creates the CR on the cluster; the offline
product has no controller to reconcile it. If the External Secrets Operator
is not installed the CR is never created and the wait times out.
"""
from __future__ import annotations

import os
import sys

_SYSTEM_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from lib.wait import poll_until  # noqa: E402

# The ExternalSecret CR the controller creates for an entry is named
# <project>-<entry> (project_external.go ProjectSecretName) and lives in the
# project's namespace.
_EXO_KIND = "externalsecret.external-secrets.io"


def _offline_marker(ctx) -> None:
    ctx.assert_eq("project-external-secrets.carryable", ctx.env.mode, "fake")


def run_project_external_secrets(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    c = ctx
    ns = ctx.env.namespace
    proj = "j268-proj-%s" % engine
    ag = "j268-agent-%s" % engine
    entry = "vault"
    es_name = "%s-%s" % (proj, entry)
    data_key = "data/app/db"
    from_key = "data/app/certs"
    c.env.cluster.create_project(proj, ns, {
        "displayName": "J268",
        "externalSecrets": [
            {"name": entry,
             "storeRef": {"name": "openbao", "kind": "ClusterSecretStore"},
             "data": [{"secretKey": "db-pass", "key": data_key}],
             "dataFrom": [{"key": from_key}]},
        ],
    })
    try:
        c.env.cluster.create_agent(ag, ns,
                                   {"engine": engine, "workspaceDir": "/workspace",
                                    "projects": [{"name": proj}]})
        cr = poll_until(
            lambda: c.env.cluster.get(_EXO_KIND, es_name, ns),
            timeout=120, interval=2,
            desc="the controller creates the ExternalSecret CR %s" % es_name)
        spec = cr["spec"]
        c.prove("cluster", "externalSecrets[].data[].key",
                spec["data"][0]["remoteRef"]["key"], data_key,
                "a data entry's store path is carried in the created CR")
        c.prove("cluster", "externalSecrets[].dataFrom[].key",
                spec["dataFrom"][0]["extract"]["key"], from_key,
                "a dataFrom entry's store path is carried in the created CR")
        c.prove("cluster", "externalSecrets[] target",
                spec["target"]["name"], es_name,
                "the CR targets the <project>-<entry> Secret")
        c.prove("cluster", "externalSecrets[].data[].secretKey",
                spec["data"][0]["secretKey"], "db-pass",
                "the data entry's Secret key is carried in the created CR")
    finally:
        pass


CASES = [
    CaseSpec(case_id="J268-01",
             title="A Project external secret entry is materialised as an ExternalSecret",
             journey="J268",
             description="A project with one externalSecrets entry (a data key "
                         "and a dataFrom key) is attached to an agent; the "
                         "controller creates the <project>-<entry> "
                         "ExternalSecret CR and the case proves the entry's "
                         "data and dataFrom store paths by reading the CR.",
             run=run_project_external_secrets),
]
