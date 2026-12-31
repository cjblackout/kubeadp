"""Journey J366: remainder of the operator DELETE REST surface, by effect.

The kinds that were already proven to be deletable over the operator REST API
in earlier journeys (DELETE /agents/{name} in J47-01, DELETE
/agentsessions/{name}/share in J47-02, DELETE /clusterroles/{name} and the
namespaced roles in J52-05) are reported as covered, not re-written here.

This journey proves the remaining DELETE routes for objects the case creates in
the live cluster: DELETE /a2apolicies/{name}, DELETE /agenttemplates/{name} and
DELETE /cronjobs/{name}. Each is proven by its EFFECT on the independent
cluster object store: the object the case created no longer exists after the
DELETE (checked after polling, because the controllers work asynchronously),
never by reading the object's own state back or by a bare status code.

These run against the real cluster (and its object store); the same pattern the
accepted real-only journeys (J47/J52) use: the content/effect work is guarded by
`ctx.env.mode == "real"` and the offline path records one honest marker.
"""
from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)
_RUNNER_DIR = _SYSTEM_DIR + "/runner"
if _RUNNER_DIR not in sys.path:
    sys.path.insert(0, _RUNNER_DIR)

from framework import CaseSpec
from lib.cleanup import CleanupStack
from lib.wait import poll_until

ADMIN = "admin"
NS_LABEL = "j366"


def _ns(ctx) -> str:
    return ctx.env.namespace


def _as(ctx, role: str) -> None:
    if getattr(ctx.env, "mode", "") == "real":
        if role == ADMIN:
            ctx.env.rest._role_token = ""
        else:
            tokens = getattr(ctx.env, "_role_tokens", None)
            if tokens is None:
                tokens = {}
                ctx.env._role_tokens = tokens
            token = tokens.get(role)
            if not token:
                token = ctx.env.cluster.role_token(role, _ns(ctx))
                tokens[role] = token
            ctx.env.rest._role_token = token


def _offline_marker(ctx, label: str) -> None:
    ctx.assert_eq(label, ctx.env.mode, "fake")


def _rest_path(ctx, sub) -> str:
    return "/api/v1/namespaces/%s/%s" % (_ns(ctx), sub)


def _wait_gone(ctx, kind: str, name: str, desc: str) -> None:
    """Poll until the cluster object store no longer holds `name` (the
    controllers and the server reconcile asynchronously after the request)."""
    poll_until(
        lambda: ctx.env.cluster.get(kind, name, _ns(ctx)) is None,
        timeout=60.0, interval=2.0, desc=desc)


def _case_a2apolicy_delete(ctx, engine) -> None:
    """DELETE /a2apolicies/{name} removes an A2APolicy the case created."""
    if ctx.env.mode != "real":
        _offline_marker(ctx, "j366.a2apolicy.offline")
        return
    _as(ctx, ADMIN)
    name = "j366-pol-%s-%s" % (engine, ctx.case.case_id)
    manifest = {
        "apiVersion": "kubeadp.io/v1alpha1", "kind": "A2APolicy",
        "metadata": {"name": name, "namespace": _ns(ctx)},
        "spec": {"rules": [{"name": "no-anon", "effect": "Deny",
                            "actions": ["send"],
                            "from": {"principalKind": "agent"},
                            "to": {"principalKind": "agent"}}]},
    }
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind(
            "a2apolicy", name, _ns(ctx)), "delete a2apolicy %s" % name)
        ctx.env.cluster.apply(manifest)
        path = _rest_path(ctx, "a2apolicies/") + name
        code, _h, _b = ctx.env.rest.delete(path)
        ctx.assert_eq("j366.a2apolicy.delete.code", code, 200)
        # The effect: the policy the case created is gone from the store.
        _wait_gone(ctx, "a2apolicy", name, "a2apolicy %s deleted" % name)
        ctx.prove("rest", "DELETE %s" % path,
                  ctx.env.cluster.get("a2apolicy", name, _ns(ctx)), None,
                  "DELETE a2apolicy removes it from the cluster store")


def _case_agenttemplate_delete(ctx, engine) -> None:
    """DELETE /agenttemplates/{name} removes an AgentTemplate the case made."""
    if ctx.env.mode != "real":
        _offline_marker(ctx, "j366.agenttemplate.offline")
        return
    _as(ctx, ADMIN)
    name = "j366-tpl-%s" % ctx.case.case_id
    manifest = {
        "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate",
        "metadata": {"name": name, "namespace": _ns(ctx)},
        "spec": {"engine": engine},
    }
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind(
            "agenttemplate", name, _ns(ctx)), "delete agenttemplate %s" % name)
        ctx.env.cluster.apply(manifest)
        path = _rest_path(ctx, "agenttemplates/") + name
        code, _h, _b = ctx.env.rest.delete(path)
        ctx.assert_eq("j366.agenttemplate.delete.code", code, 200)
        _wait_gone(ctx, "agenttemplate", name,
                   "agenttemplate %s deleted" % name)
        ctx.prove("rest", "DELETE %s" % path,
                  ctx.env.cluster.get("agenttemplate", name, _ns(ctx)), None,
                  "DELETE agenttemplate removes it from the cluster store")


def _case_cronjob_delete(ctx, engine) -> None:
    """DELETE /cronjobs/{name} removes a CronJob the case created."""
    if ctx.env.mode != "real":
        _offline_marker(ctx, "j366.cronjob.offline")
        return
    _as(ctx, ADMIN)
    name = "j366-cron-%s" % ctx.case.case_id
    manifest = {
        "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob",
        "metadata": {"name": name, "namespace": _ns(ctx)},
        "spec": {"schedule": "0 0 * * *", "concurrencyPolicy": "Forbid",
                 "suspend": False, "jobTemplate": {"spec": {
                     "agentRef": {"name": name + "-agent"},
                     "project": "mock-project", "model": "mock-model-a"}}},
    }
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind(
            "cronjob", name, _ns(ctx)), "delete cronjob %s" % name)
        ctx.env.cluster.apply(manifest)
        path = _rest_path(ctx, "cronjobs/") + name
        code, _h, _b = ctx.env.rest.delete(path)
        ctx.assert_eq("j366.cronjob.delete.code", code, 200)
        _wait_gone(ctx, "cronjob", name, "cronjob %s deleted" % name)
        ctx.prove("rest", "DELETE %s" % path,
                  ctx.env.cluster.get("cronjob", name, _ns(ctx)), None,
                  "DELETE cronjob removes it from the cluster store")


CASES = [
    CaseSpec(
        "J366-01",
        "DELETE an A2APolicy over the operator REST API",
        journey="rest-delete",
        description="An A2APolicy is created in the cluster then deleted with "
                    "DELETE /a2apolicies/{name}; the effect is that the object "
                    "the case created is gone from the cluster object store "
                    "(after polling). Real-cluster only.",
        run=_case_a2apolicy_delete,
        capabilities=[],
        replaces=[],
    ),
    CaseSpec(
        "J366-02",
        "DELETE an AgentTemplate over the operator REST API",
        journey="rest-delete",
        description="An AgentTemplate is created in the cluster then deleted "
                    "with DELETE /agenttemplates/{name}; the effect is that the "
                    "object is gone from the cluster object store. "
                    "Real-cluster only.",
        run=_case_agenttemplate_delete,
        capabilities=[],
        replaces=[],
    ),
    CaseSpec(
        "J366-03",
        "DELETE a CronJob over the operator REST API",
        journey="rest-delete",
        description="A CronJob is created in the cluster then deleted with "
                    "DELETE /cronjobs/{name}; the effect is that the object is "
                    "gone from the cluster object store. Real-cluster only.",
        run=_case_cronjob_delete,
        capabilities=[],
        replaces=[],
    ),
]
