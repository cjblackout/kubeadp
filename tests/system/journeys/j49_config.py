"""Journey J49: the cluster configuration of the Configuration console page.

A user reads the cluster-scoped KubeadpConfig that the operator uses (the
cleanup policy, the worker defaults and the raw spec) and edits the parts
they own. Each case proves the content the page reads through the REST route
that page uses (the page itself is covered by the browser suite). The cluster
carries the installer-created KubeadpConfig as environment setup, so the cases
only perform user actions (read and edit it via the REST route).
"""
from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402


def _config():
    return "/api/v1/config"


def _ttl(body):
    # The cleanup TTL the page shows. The self-proof stub answers an empty
    # body, so the value is read defensively and asserted against the spec
    # (the offline fake serves the installer-created configuration).
    return ((body or {}).get("cleanup") or {}).get("ttlSecondsAfterFinished")


def run_j49_01(ctx, engine) -> None:
    c = ctx
    code, body = c.env.rest.get_json(_config())
    c.assert_eq("j49-01 get config 200", code, 200)
    c.prove("rest", "GET /api/v1/config", (body or {}).get("name"), "cluster",
            "read the cluster configuration")
    c.assert_eq("j49-01 cleanup ttl shown", _ttl(body), 3600)
    c.assert_eq("j49-01 cleanup retained shown",
                ((body or {}).get("cleanup") or {}).get("maxRetainedJobs"), 100)


def run_j49_02(ctx, engine) -> None:
    c = ctx
    # The settings tab saves the cleanup policy; the page re-reads it and
    # shows the new value.
    code, body = c.env.rest.get_json(_config())
    c.assert_eq("j49-02 pre-edit ttl", _ttl(body), 3600)
    status, _h, _data = c.env.rest.put(_config(),
                                       {"cleanup": {"ttlSecondsAfterFinished": 7200}})
    c.assert_eq("j49-02 save config 200", status, 200)
    code, body = c.env.rest.get_json(_config())
    c.prove("rest", "GET /api/v1/config", _ttl(body), 7200,
            "the saved cleanup policy is served back")


CASES = [
    CaseSpec(case_id="J49-01", journey="J49",
             title="The Configuration page reads the cluster configuration",
             description="A user opens the Configuration page and it shows the cluster-scoped KubeadpConfig.",
             run=run_j49_01),
    CaseSpec(case_id="J49-02", journey="J49",
             title="The Configuration settings tab saves and shows the change",
             description="A user changes the cleanup policy, saves it, and the page shows the new value.",
             run=run_j49_02),
]
