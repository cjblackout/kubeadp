"""Journey J269: the full data mapping of a Project external secret entry.

J68 proves the store paths of a data / dataFrom entry. This journey covers
the remaining per-entry fields of Project.spec.externalSecrets -- the data
entry's ``secretKey``, ``property`` and ``version``, the entry's ``name``,
``refreshInterval`` and ``storeRef`` (``name`` and ``kind``) -- by the same
independent effect: the ExternalSecret CR the controller creates
(project_external.go buildExternalSecret). Each field is read from the
created CR, never from the Project.

The store kind is set to ``SecretStore`` (not the ``ClusterSecretStore``
default) and a distinct refreshInterval so the case proves the value was
carried through, not defaulted.

Real-only: the controller creates the CR on the cluster; if the External
Secrets Operator is not installed the CR is never created and the wait
times out.
"""
from __future__ import annotations

import os
import sys

_SYSTEM_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from lib.wait import poll_until  # noqa: E402

_EXO_KIND = "externalsecret.external-secrets.io"


def _offline_marker(ctx) -> None:
    ctx.assert_eq("project-external-secret-fields.carryable", ctx.env.mode, "fake")


def run_project_external_secret_fields(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    c = ctx
    ns = ctx.env.namespace
    proj = "j269-proj-%s" % engine
    ag = "j269-agent-%s" % engine
    entry = "deep"
    es_name = "%s-%s" % (proj, entry)
    secret_key = "api-token"
    prop = "token"
    version = "v7"
    store_name = "openbao2"
    store_kind = "SecretStore"
    refresh = "30m"
    c.env.cluster.create_project(proj, ns, {
        "displayName": "J269",
        "externalSecrets": [
            {"name": entry,
             "storeRef": {"name": store_name, "kind": store_kind},
             "refreshInterval": refresh,
             "data": [{"secretKey": secret_key, "key": "kv/app/token",
                       "property": prop, "version": version}],
             "dataFrom": [{"key": "kv/app/certs"}]},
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
        c.prove("cluster", "externalSecrets[].data[].secretKey",
                spec["data"][0]["secretKey"], secret_key,
                "the data entry's Secret key is carried in the created CR")
        c.prove("cluster", "externalSecrets[].data[].property",
                spec["data"][0]["remoteRef"]["property"], prop,
                "the data entry's property is carried in the created CR")
        c.prove("cluster", "externalSecrets[].data[].version",
                spec["data"][0]["remoteRef"]["version"], version,
                "the data entry's version is carried in the created CR")
        c.prove("cluster", "externalSecrets[].refreshInterval",
                spec["refreshInterval"], refresh,
                "the entry's refreshInterval is carried in the created CR")
        c.prove("cluster", "externalSecrets[].storeRef.name",
                spec["secretStoreRef"]["name"], store_name,
                "the store name is carried in the created CR")
        c.prove("cluster", "externalSecrets[].storeRef.kind",
                spec["secretStoreRef"]["kind"], store_kind,
                "the store kind is carried through (not defaulted)")
        c.prove("cluster", "externalSecrets[].name",
                spec["target"]["name"], es_name,
                "the entry name selects the <project>-<entry> target Secret")
    finally:
        pass


CASES = [
    CaseSpec(case_id="J269-01",
             title="A Project external secret entry carries its full data mapping",
             journey="J269",
             description="A project with one externalSecrets entry that sets a "
                         "data property/version, a refreshInterval and a "
                         "SecretStore storeRef is attached to an agent; the "
                         "controller creates the <project>-<entry> "
                         "ExternalSecret CR and the case proves each field "
                         "(secretKey, property, version, refreshInterval, "
                         "storeRef name and kind, the entry name) by reading "
                         "the CR.",
             run=run_project_external_secret_fields),
]
