"""Journey J371: the object PUT write routes (J371).

A single operator drives the object PUT (replace) routes of the operator REST
API against the real cluster: projects replace their ProjectSpec, agenttemplates
replace their whole manifest, cronjobs apply a partial JSON update and
a2apolicies replace their rules. Each is proven by the object reading back with
the sent value after the request (the accepted content effect).

The PUT routes that would destroy or dangerously replace a live shared object
are reported, not driven: PUT /agents/{name} replaces the whole Agent spec
(agent_handler.go:472 decodeManifest + updateSpec), and PUT /config replaces the
whole shared, cluster-scoped 'cluster' KubeadpConfig spec (config_handler.go:48),
neither restorable by a case that only sees the response shape.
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


def _ns(ctx) -> str:
    return ctx.env.namespace


def _as_admin(ctx) -> None:
    if getattr(ctx.env, "mode", "") == "real":
        ctx.env.rest._role_token = ""


def _ns_item(ctx, res, name) -> str:
    return "/api/v1/namespaces/%s/%s/%s" % (_ns(ctx), res, name)


def _present(ctx, res, name) -> None:
    poll_until(lambda: ctx.env.rest.get_json(_ns_item(ctx, res, name))[0] == 200,
               timeout=60.0, interval=2.0, desc="%s %s present" % (res, name))


# ---------------------------------------------------------------------------
# J71-01: PUT projects (bare ProjectSpec) and PUT agenttemplates (full
# manifest), proven by the object reading back the changed field.
# ---------------------------------------------------------------------------
def _project_and_template(ctx, engine) -> None:
    _as_admin(ctx)
    proj = "j71-proj-%s" % engine
    tmpl = "j71-tmpl-%s" % engine

    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("project", proj, _ns(ctx)),
                    "delete project")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("agenttemplate", tmpl, _ns(ctx)),
                    "delete agenttemplate")

        # PUT projects: body is a BARE ProjectSpec (projects.go:323).
        ctx.env.cluster.create_project(proj, _ns(ctx), {"displayName": "before"})
        _present(ctx, "projects", proj)
        code, _h, _b = ctx.env.rest.put(
            _ns_item(ctx, "projects", proj), {"displayName": "after-put"})
        ctx.assert_eq("j71.project.put.status", code, 200)
        code, item = ctx.env.rest.get_json(_ns_item(ctx, "projects", proj))
        ctx.prove("rest", "PUT /api/v1/namespaces/{namespace}/projects/{name}",
                  (item or {}).get("displayName"), "after-put",
                  "PUT replaces the project displayName")

        # PUT agenttemplates: body is a FULL manifest (decodeManifest).
        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentTemplate",
            "metadata": {"name": tmpl, "namespace": _ns(ctx)},
            "spec": {"engine": "opencode"}})
        _present(ctx, "agenttemplates", tmpl)
        code, _h, _b = ctx.env.rest.put(
            _ns_item(ctx, "agenttemplates", tmpl),
            {"metadata": {"name": tmpl, "namespace": _ns(ctx)},
             "spec": {"engine": "claude-code"}})
        ctx.assert_eq("j71.template.put.status", code, 200)
        code, item = ctx.env.rest.get_json(_ns_item(ctx, "agenttemplates", tmpl))
        ctx.prove("rest", "PUT /api/v1/namespaces/{namespace}/agenttemplates/{name}",
                  (item or {}).get("engine"), "claude-code",
                  "PUT replaces the agenttemplate engine")


# ---------------------------------------------------------------------------
# J71-02: PUT cronjobs (JSON partial update) and PUT a2apolicies (replace
# rules), proven by the object reading back the changed field.
# ---------------------------------------------------------------------------
def _cron_and_policy(ctx, engine) -> None:
    _as_admin(ctx)
    cron = "j71-cron-%s" % engine
    policy = "j71-pol-%s" % engine
    rules_a = [{"name": "r1", "effect": "Deny", "actions": ["send"],
                "from": {"agent": "*"}, "to": {"agent": "*"}}]
    rules_b = [{"name": "r2", "effect": "Allow", "actions": ["send"],
                "from": {"agent": "sys-mock-opencode"}, "to": {"agent": "*"}}]

    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("cronjob", cron, _ns(ctx)),
                    "delete cronjob")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("a2apolicy", policy, _ns(ctx)),
                    "delete a2apolicy")

        # PUT cronjobs: JSON partial update (UpdateCronJobRequest top-level fields).
        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1", "kind": "CronJob",
            "metadata": {"name": cron, "namespace": _ns(ctx)},
            "spec": {"schedule": "0 0 * * *", "concurrencyPolicy": "Forbid",
                     "suspend": False,
                     "jobTemplate": {"spec": {
                         "agentRef": {"name": "mock-agent"},
                         "project": "mock-project", "model": "mock-model-a"}}}})
        _present(ctx, "cronjobs", cron)
        code, _h, _b = ctx.env.rest.put(
            _ns_item(ctx, "cronjobs", cron), {"schedule": "5 4 * * *"})
        ctx.assert_eq("j71.cron.put.status", code, 200)
        code, item = ctx.env.rest.get_json(_ns_item(ctx, "cronjobs", cron))
        ctx.prove("rest", "PUT /api/v1/namespaces/{namespace}/cronjobs/{name}",
                  (item or {}).get("schedule"), "5 4 * * *",
                  "PUT replaces the cronjob schedule")

        # PUT a2apolicies: replace the rules (A2APolicyUpdateRequest).
        code, made = ctx.env.rest.post_json(
            "/api/v1/namespaces/%s/a2apolicies" % _ns(ctx),
            {"name": policy, "spec": {"rules": rules_a}})
        ctx.assert_eq("j71.policy.create.status", code, 201)
        code, _h, _b = ctx.env.rest.put(
            _ns_item(ctx, "a2apolicies", policy), {"spec": {"rules": rules_b}})
        ctx.assert_eq("j71.policy.put.status", code, 200)
        code, item = ctx.env.rest.get_json(_ns_item(ctx, "a2apolicies", policy))
        read_rules = ((item or {}).get("spec") or {}).get("rules") or []
        first_name = (read_rules[0] if read_rules else {}).get("name")
        ctx.prove("rest", "PUT /api/v1/namespaces/{namespace}/a2apolicies/{name}",
                  first_name, "r2",
                  "PUT replaces the a2apolicy rules")


CASES = [
    CaseSpec(
        "J371-01",
        "PUT a Project and an AgentTemplate over operator REST",
        journey="rest-put",
        description="PUT replaces a Project's bare ProjectSpec (displayName) "
                    "and an AgentTemplate's full manifest (engine); each reads "
                    "back the changed field. Runs on the test cluster.",
        run=_project_and_template,
        capabilities=[],
        replaces=[],
    ),
    CaseSpec(
        "J371-02",
        "PUT a CronJob and an A2APolicy over operator REST",
        journey="rest-put",
        description="PUT applies a JSON partial update to a CronJob (schedule) "
                    "and replaces an A2APolicy's rules; each reads back the "
                    "changed field. Runs on the test cluster.",
        run=_cron_and_policy,
        capabilities=[],
        replaces=[],
    ),
]
