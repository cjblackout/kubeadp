# Copyright Contributors to the kubeadp project
"""J512 - the daemon job access-token route, reached through the operator.

A user grants a running job a ServiceAccount through the operator's
PUT /jobs/{name}/access route, which the recorder maps onto the job daemon's
PUT /api/v1/jobs/{job_id}/access-token route (the genuinely-open daemon surface
of this batch). The grant materialises as the job's own derived ServiceAccount
(kubeadp-job-<name>) and the AccessGranted condition. Every check reads the
job status the controller wrote, never what the case put into the request.

The case works on a job that stays Running (the scripted j4_busy scenario holds
the engine alive) so the access install is legal: the handler refuses a
finished job (job_handler.go UpdateAccess). The request carries the job's
current generation, as the handler requires for a conflict-free update.
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from lib.wait import poll_until  # noqa: E402
from runner.truth import DEFAULT_MODEL, DEFAULT_PROJECT  # noqa: E402


def _cond(conds, ctype):
    return any((c or {}).get("type") == ctype and (c or {}).get("status") == "True"
               for c in (conds or []))


def run_daemon_access_token(ctx, engine):
    ns = ctx.env.namespace
    esuf = engine.lower().replace("-", "")
    jname = "j512-access-%s" % esuf
    agent = "j512-agent-%s" % esuf
    ctx.env.cluster.create_agent(agent, ns, {"hosts": ["jobs"], "engine": engine})
    # A holding job so the job stays Running (a finished job would 409).
    job = ctx.env.cluster.create_job(
        jname, ns,
        {"agentRef": {"name": agent}, "project": DEFAULT_PROJECT,
         "model": DEFAULT_MODEL, "sandbox": True, "timeout": "6m"},
        "j4_busy", engine, "scenario:j4_busy", wait_terminal=False)
    access = {
        "roles": [{"kind": "ClusterRole", "name": "view", "namespace": ns}],
        "rules": [{"apiGroups": [""], "resources": ["pods"],
                   "resourceNames": ["j512-pod"], "verbs": ["get", "list"],
                   "namespace": ns}],
    }
    try:
        obj = ctx.env.cluster.get("job", jname, ns) or {}
        gen = ((obj.get("metadata") or {}).get("generation")) or 0
        # The operator route the recorder maps to the daemon job access-token.
        code, _headers, body = ctx.env.rest.put(
            "/api/v1/namespaces/%s/jobs/%s/access" % (ns, jname),
            {"generation": gen, "access": access})
        ctx.assert_eq("j512.access.http", code, 200, detail=body)

        observed = {}

        def _granted():
            cur = ctx.env.cluster.get("job", jname, ns) or {}
            observed["job"] = cur
            js = cur.get("status") or {}
            return (js.get("access") or {}).get("serviceAccountName") \
                if _cond(js.get("conditions"), "AccessGranted") else None

        try:
            sa = poll_until(_granted, timeout=180.0, interval=2.0,
                            desc="access granted for %s" % jname)
        except TimeoutError:
            sa = ("observed status %r"
                  % ((observed.get("job") or {}).get("status") or {}))
        ctx.assert_true("j512.access.sa.present",
                        sa == "kubeadp-job-%s" % jname, "SA=%r" % (sa,))
        ctx.prove("crd_field", "Job.spec.access",
                  sa, "kubeadp-job-%s" % jname,
                  "the job derives its own ServiceAccount from spec.access")
    finally:
        try:
            ctx.env.cluster.free_job(jname, ns)
            ctx.env.cluster.delete_kind("job", jname, ns)
        finally:
            ctx.env.cluster.delete_agent(agent, ns)


CASES = [
    CaseSpec(case_id="J512-A",
             title="the daemon job access-token route (operator PUT access)",
             journey="J512",
             description="a running job is granted a derived ServiceAccount "
                         "through the operator PUT /jobs/{name}/access route "
                         "that maps to the job daemon PUT "
                         "/api/v1/jobs/{job_id}/access-token: the job status "
                         "gains its own kubeadp-job-<name> ServiceAccount and "
                         "the AccessGranted condition",
             run=run_daemon_access_token,
             replaces=["case_daemon_job_access_token"]),
]
