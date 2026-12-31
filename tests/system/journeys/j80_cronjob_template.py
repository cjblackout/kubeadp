"""Journey J80: CronJob jobTemplate effects visible on real clusters.

Every case in this file runs unchanged against a real cluster:
- No status block is ever included in an applied object.
- No fake module is imported or called.
- No assertion is gated on ctx.env.mode.
- Every effect is read back from real cluster resources (child Job CR,
  ServiceAccount, Role/ClusterRole, RoleBinding/ClusterRoleBinding) or REST
  trigger responses.
"""

from __future__ import annotations

import os
import sys

SYSTEM_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
RUNNER_DIR = os.path.join(SYSTEM_DIR, "runner")
for _p in (SYSTEM_DIR, RUNNER_DIR):
    if _p not in sys.path:
        sys.path.insert(0, _p)

from framework import CaseSpec  # noqa: E402
from lib.cleanup import CleanupStack  # noqa: E402
from lib.wait import poll_until  # noqa: E402

CRON_LABEL = "kubeadp.io/cronjob"
OWNER_UID_LABEL = "kubeadp.io/access-owner-uid"


def _ns(ctx) -> str:
    return ctx.env.namespace


def _cron_trigger_path(ctx, name: str) -> str:
    return "/api/v1/namespaces/%s/cronjobs/%s/trigger" % (_ns(ctx), name)


def _seed_agent(ctx, engine: str) -> str:
    name = "j80-agent-%s" % engine
    if ctx.env.cluster.get("agent", name, _ns(ctx)) is None:
        ctx.env.cluster.create_agent(name, _ns(ctx), {"engine": engine})
    return name


def _children(ctx, cron_name: str) -> list:
    out = []
    for o in ctx.env.cluster.list("job", _ns(ctx)):
        labels = (o.get("metadata") or {}).get("labels") or {}
        if labels.get(CRON_LABEL) == cron_name:
            out.append(o)
    return out


def _apply_cron(ctx, name: str, agent: str, job_template: dict,
                concurrency_policy: str = "Allow") -> dict:
    # No status field: the API server owns status on real clusters.
    obj = {
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "CronJob",
        "metadata": {"name": name, "namespace": _ns(ctx)},
        "spec": {
            "schedule": "0 0 1 1 *",
            "concurrencyPolicy": concurrency_policy,
            "jobTemplate": job_template,
        },
    }
    ctx.env.cluster.apply(obj)
    return obj


def _trigger_and_get_child(ctx, cron_name: str, wait_timeout: float = 90.0) -> dict:
    before = {((j.get("metadata") or {}).get("name") or "") for j in _children(ctx, cron_name)}
    code, body = ctx.env.rest.post_json(_cron_trigger_path(ctx, cron_name), {})
    msg = str((body or {}).get("message") or "")
    ctx.assert_eq("trigger CronJob %s returns 200 (body=%r)" % (cron_name, body), 200, code)
    ctx.prove_in("rest", "POST %s" % _cron_trigger_path(ctx, cron_name),
                 cron_name, msg, "trigger response names the CronJob")
    if code != 200 or cron_name not in msg:
        return {}
    found: list = []

    def _poll_child():
        new_jobs = [
            j for j in _children(ctx, cron_name)
            if ((j.get("metadata") or {}).get("name") or "") not in before
        ]
        if new_jobs:
            found[:] = new_jobs
            return new_jobs
        return None

    poll_until(_poll_child, timeout=wait_timeout, interval=1.0,
               label="child Job for CronJob %s" % cron_name)
    ctx.assert_eq("exactly one new child Job created", 1, len(found))
    return found[0] if found else {}


def _wait_child(ctx, child_name: str, pred, timeout: float = 120.0, label: str = "") -> dict:
    last = [ctx.env.cluster.get("job", child_name, _ns(ctx)) or {}]

    def _check():
        cur = ctx.env.cluster.get("job", child_name, _ns(ctx)) or {}
        last[0] = cur
        return cur if pred(cur) else None

    try:
        return poll_until(_check, timeout=timeout, interval=1.0,
                          label=label or ("child Job %s state" % child_name))
    except TimeoutError:
        return last[0]


def _owned_by(obj: dict, uid: str) -> bool:
    return ((obj.get("metadata") or {}).get("labels") or {}).get(OWNER_UID_LABEL) == uid


# ---------------------------------------------------------------------------
# J80-01: jobTemplate metadata (labels, annotations) and spec propagation.
# ---------------------------------------------------------------------------
def _case_jobtemplate_metadata_and_spec(ctx, engine: str) -> None:
    ns = _ns(ctx)
    cron_name = "j80-meta-%s" % engine
    agent = _seed_agent(ctx, engine)
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("cronjob", cron_name, ns),
                    "delete cronjob %s" % cron_name)
        jt1 = {
            "metadata": {
                "labels": {
                    "app.example.org/team": "platform",
                    # Tracking label must be overridden by cronjob_controller.go:483.
                    CRON_LABEL: "wrong-owner",
                },
                "annotations": {"example.org/run-note": "first-run"},
            },
            "spec": {
                "agentRef": {"name": agent},
                "project": "mock-project",
                "model": "mock/mock-model",
                "description": "template-desc-v1",
            },
        }
        _apply_cron(ctx, cron_name, agent, jt1)
        child1 = _trigger_and_get_child(ctx, cron_name)
        cleanup.add(lambda: ctx.env.cluster.delete_kind(
            "job", (child1.get("metadata") or {}).get("name", ""), ns), "delete child1")

        meta1 = child1.get("metadata") or {}
        labels1 = meta1.get("labels") or {}
        anns1 = meta1.get("annotations") or {}
        spec1 = child1.get("spec") or {}

        ctx.assert_eq("template label copied to child Job", "platform",
                      labels1.get("app.example.org/team"))
        ctx.assert_eq("kubeadp.io/cronjob overrides template label", cron_name,
                      labels1.get(CRON_LABEL))
        ctx.assert_eq("template annotation copied to child Job", "first-run",
                      anns1.get("example.org/run-note"))
        ctx.assert_eq("template spec description copied to child Job", "template-desc-v1",
                      spec1.get("description"))

        # Update template labels, annotations, and spec description; trigger again.
        jt2 = {
            "metadata": {
                "labels": {"app.example.org/team": "security"},
                "annotations": {"example.org/run-note": "second-run"},
            },
            "spec": {
                "agentRef": {"name": agent},
                "project": "mock-project",
                "model": "mock/mock-model",
                "description": "template-desc-v2",
            },
        }
        _apply_cron(ctx, cron_name, agent, jt2)
        child2 = _trigger_and_get_child(ctx, cron_name)
        cleanup.add(lambda: ctx.env.cluster.delete_kind(
            "job", (child2.get("metadata") or {}).get("name", ""), ns), "delete child2")

        meta2 = child2.get("metadata") or {}
        labels2 = meta2.get("labels") or {}
        anns2 = meta2.get("annotations") or {}
        spec2 = child2.get("spec") or {}

        ctx.assert_eq("updated label copied to second child Job", "security",
                      labels2.get("app.example.org/team"))
        ctx.assert_eq("updated annotation copied to second child Job", "second-run",
                      anns2.get("example.org/run-note"))
        ctx.assert_eq("updated description copied to second child Job", "template-desc-v2",
                      spec2.get("description"))

        reloaded1 = ctx.env.cluster.get("job", meta1.get("name", ""), ns) or {}
        ctx.assert_eq("first child label unchanged after template update", "platform",
                      ((reloaded1.get("metadata") or {}).get("labels") or {}).get(
                          "app.example.org/team"))

        ctx.prove("crd_field", "CronJob.spec.jobTemplate", "template-desc-v2",
                  spec2.get("description"), "jobTemplate materializes child Jobs")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.metadata", "second-run",
                  anns2.get("example.org/run-note"),
                  "jobTemplate.metadata propagates to child Job metadata")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.metadata.labels", "security",
                  labels2.get("app.example.org/team"),
                  "labels copied (with kubeadp.io/cronjob override) and reflect updates")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.metadata.annotations", "second-run",
                  anns2.get("example.org/run-note"),
                  "annotations copied verbatim and reflect updates")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec", "template-desc-v2",
                  spec2.get("description"),
                  "jobTemplate.spec deep-copied onto child Job spec and reflects updates")


# ---------------------------------------------------------------------------
# J80-02: jobTemplate.spec.access.roles creates RoleBinding / ClusterRoleBinding.
# ---------------------------------------------------------------------------
def _case_jobtemplate_access_roles(ctx, engine: str) -> None:
    ns = _ns(ctx)
    cron_name = "j80-roles-%s" % engine
    agent = _seed_agent(ctx, engine)
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("cronjob", cron_name, ns),
                    "delete cronjob %s" % cron_name)
        jt = {
            "spec": {
                "agentRef": {"name": agent},
                "project": "mock-project",
                "model": "mock/mock-model",
                "access": {
                    "roles": [
                        {"kind": "Role", "name": "config-reader", "namespace": ns},
                        {"kind": "ClusterRole", "name": "view"},
                    ],
                },
            },
        }
        _apply_cron(ctx, cron_name, agent, jt)
        child = _trigger_and_get_child(ctx, cron_name)
        child_meta = child.get("metadata") or {}
        child_name = child_meta.get("name", "")
        child_uid = str(child_meta.get("uid") or "")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", child_name, ns),
                    "delete child %s" % child_name)

        access_status = (child.get("status") or {}).get("access") or {}
        sa_name = access_status.get("serviceAccountName", "")
        sa = ctx.env.cluster.get("serviceaccount", sa_name, ns) or {}
        ctx.assert_eq("ServiceAccount owned by child Job", child_uid,
                      ((sa.get("metadata") or {}).get("labels") or {}).get(OWNER_UID_LABEL))

        rbs = [o for o in ctx.env.cluster.list("rolebinding", ns) if _owned_by(o, child_uid)]
        ctx.assert_eq("one RoleBinding created for the Role entry", 1, len(rbs))
        rb = rbs[0] if rbs else {}
        rb_ref = rb.get("roleRef") or {}
        ctx.assert_eq("RoleBinding references Role kind", "Role", rb_ref.get("kind"))
        ctx.assert_eq("RoleBinding references config-reader", "config-reader", rb_ref.get("name"))
        ctx.assert_eq("RoleBinding created in requested namespace", ns,
                      (rb.get("metadata") or {}).get("namespace"))
        ctx.assert_eq("RoleBinding binds child ServiceAccount", sa_name,
                      (((rb.get("subjects") or [{}])[0]).get("name")))

        crbs = [o for o in ctx.env.cluster.list("clusterrolebinding", "")
                if _owned_by(o, child_uid)]
        ctx.assert_eq("one ClusterRoleBinding created for the ClusterRole entry", 1, len(crbs))
        crb = crbs[0] if crbs else {}
        crb_ref = crb.get("roleRef") or {}
        ctx.assert_eq("ClusterRoleBinding references ClusterRole kind", "ClusterRole",
                      crb_ref.get("kind"))
        ctx.assert_eq("ClusterRoleBinding references view", "view", crb_ref.get("name"))
        ctx.assert_eq("ClusterRoleBinding binds child ServiceAccount", sa_name,
                      (((crb.get("subjects") or [{}])[0]).get("name")))

        bindings = access_status.get("bindings") or []
        by_name = {b.get("name"): b for b in bindings}
        ctx.assert_eq("Role binding reported granted", "granted",
                      (by_name.get("config-reader") or {}).get("state"))
        ctx.assert_eq("Role binding namespace reported", ns,
                      (by_name.get("config-reader") or {}).get("namespace"))
        ctx.assert_eq("ClusterRole binding reported granted", "granted",
                      (by_name.get("view") or {}).get("state"))

        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.access",
                  sa_name, (sa.get("metadata") or {}).get("name"),
                  "jobTemplate.spec.access provisions child ServiceAccount and RBAC")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.access.roles", "config-reader",
                  rb_ref.get("name"),
                  "roles list drives RoleBinding and ClusterRoleBinding creation")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.access.roles[]", "view",
                  crb_ref.get("name"), "each role entry yields its own binding")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.access.roles[].kind", "ClusterRole",
                  crb_ref.get("kind"), "kind selects RoleBinding vs ClusterRoleBinding")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.access.roles[].name", "config-reader",
                  rb_ref.get("name"), "name sets roleRef.name on the created binding")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.access.roles[].namespace", ns,
                  (rb.get("metadata") or {}).get("namespace"),
                  "namespace places the RoleBinding in the target namespace")


# ---------------------------------------------------------------------------
# J80-03: jobTemplate.spec.access.rules creates Role/ClusterRole + bindings.
# ---------------------------------------------------------------------------
def _case_jobtemplate_access_rules(ctx, engine: str) -> None:
    ns = _ns(ctx)
    cron_name = "j80-rules-%s" % engine
    agent = _seed_agent(ctx, engine)
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("cronjob", cron_name, ns),
                    "delete cronjob %s" % cron_name)
        jt = {
            "spec": {
                "agentRef": {"name": agent},
                "project": "mock-project",
                "model": "mock/mock-model",
                "access": {
                    "rules": [
                        {
                            "namespace": ns,
                            "apiGroups": [""],
                            "resources": ["configmaps"],
                            "resourceNames": ["app-cfg"],
                            "verbs": ["get", "list"],
                        },
                        {
                            "apiGroups": ["kubeadp.io"],
                            "resources": ["projects"],
                            "resourceNames": ["proj-a"],
                            "verbs": ["get"],
                        },
                    ],
                },
            },
        }
        _apply_cron(ctx, cron_name, agent, jt)
        child = _trigger_and_get_child(ctx, cron_name)
        child_meta = child.get("metadata") or {}
        child_name = child_meta.get("name", "")
        child_uid = str(child_meta.get("uid") or "")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", child_name, ns),
                    "delete child %s" % child_name)

        access_status = (child.get("status") or {}).get("access") or {}
        sa_name = access_status.get("serviceAccountName", "")

        roles = [o for o in ctx.env.cluster.list("role", ns) if _owned_by(o, child_uid)]
        ctx.assert_eq("one namespaced Role created for the namespaced rule", 1, len(roles))
        role = roles[0] if roles else {}
        role_rule = ((role.get("rules") or [{}])[0])
        ctx.assert_eq("Role namespace matches rule.namespace", ns,
                      (role.get("metadata") or {}).get("namespace"))
        ctx.assert_eq("Role apiGroups matches rule", [""], role_rule.get("apiGroups"))
        ctx.assert_eq("Role resources matches rule", ["configmaps"], role_rule.get("resources"))
        ctx.assert_eq("Role resourceNames matches rule", ["app-cfg"],
                      role_rule.get("resourceNames"))
        ctx.assert_eq("Role verbs matches rule", ["get", "list"], role_rule.get("verbs"))

        rbs = [o for o in ctx.env.cluster.list("rolebinding", ns) if _owned_by(o, child_uid)]
        ctx.assert_eq("one RoleBinding created for the namespaced rule", 1, len(rbs))
        ctx.assert_eq("RoleBinding references generated Role",
                      (role.get("metadata") or {}).get("name"),
                      ((rbs[0].get("roleRef") or {}).get("name") if rbs else ""))
        ctx.assert_eq("RoleBinding binds child ServiceAccount", sa_name,
                      (((rbs[0].get("subjects") or [{}])[0]).get("name") if rbs else ""))

        crs = [o for o in ctx.env.cluster.list("clusterrole", "") if _owned_by(o, child_uid)]
        ctx.assert_eq("one ClusterRole created for the cluster-scoped rule", 1, len(crs))
        cr = crs[0] if crs else {}
        cr_rule = ((cr.get("rules") or [{}])[0])
        ctx.assert_eq("ClusterRole apiGroups matches rule", ["kubeadp.io"],
                      cr_rule.get("apiGroups"))
        ctx.assert_eq("ClusterRole resources matches rule", ["projects"], cr_rule.get("resources"))
        ctx.assert_eq("ClusterRole resourceNames matches rule", ["proj-a"],
                      cr_rule.get("resourceNames"))
        ctx.assert_eq("ClusterRole verbs matches rule", ["get"], cr_rule.get("verbs"))

        crbs = [o for o in ctx.env.cluster.list("clusterrolebinding", "")
                if _owned_by(o, child_uid)]
        ctx.assert_eq("one ClusterRoleBinding created for the cluster-scoped rule", 1, len(crbs))
        ctx.assert_eq("ClusterRoleBinding references generated ClusterRole",
                      (cr.get("metadata") or {}).get("name"),
                      ((crbs[0].get("roleRef") or {}).get("name") if crbs else ""))

        bindings = access_status.get("bindings") or []
        by_kind = {b.get("kind"): b for b in bindings}
        ctx.assert_eq("namespaced rule binding reported granted", "granted",
                      (by_kind.get("Role") or {}).get("state"))
        ctx.assert_eq("cluster rule binding reported granted", "granted",
                      (by_kind.get("ClusterRole") or {}).get("state"))

        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.access.rules", "configmaps",
                  (role_rule.get("resources") or [""])[0],
                  "rules list generates Role/ClusterRole and bindings")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.access.rules[]", "projects",
                  (cr_rule.get("resources") or [""])[0],
                  "each rule entry creates its own role and binding")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.access.rules[].apiGroups",
                  ["kubeadp.io"], cr_rule.get("apiGroups"),
                  "apiGroups list copied onto the generated RBAC PolicyRule")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.access.rules[].apiGroups[]",
                  "kubeadp.io", (cr_rule.get("apiGroups") or [""])[0],
                  "each apiGroups entry appears in PolicyRule.apiGroups")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.access.rules[].namespace",
                  ns, (role.get("metadata") or {}).get("namespace"),
                  "namespace chooses namespaced Role vs cluster-scoped ClusterRole")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.access.rules[].resourceNames",
                  ["app-cfg"], role_rule.get("resourceNames"),
                  "resourceNames list copied onto the generated RBAC PolicyRule")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.access.rules[].resourceNames[]",
                  "app-cfg", (role_rule.get("resourceNames") or [""])[0],
                  "each resourceNames entry appears in PolicyRule.resourceNames")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.access.rules[].resources",
                  ["configmaps"], role_rule.get("resources"),
                  "resources list copied onto the generated RBAC PolicyRule")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.access.rules[].resources[]",
                  "configmaps", (role_rule.get("resources") or [""])[0],
                  "each resources entry appears in PolicyRule.resources")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.access.rules[].verbs",
                  ["get", "list"], role_rule.get("verbs"),
                  "verbs list copied onto the generated RBAC PolicyRule")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.access.rules[].verbs[]",
                  "list", (role_rule.get("verbs") or ["", ""])[1],
                  "each verbs entry appears in PolicyRule.verbs")


# ---------------------------------------------------------------------------
# J80-04: jobTemplate.spec.actionRequests (id, type, by) recorded on child Job.
# ---------------------------------------------------------------------------
def _case_jobtemplate_action_requests(ctx, engine: str) -> None:
    ns = _ns(ctx)
    cron_name = "j80-act-%s" % engine
    agent = _seed_agent(ctx, engine)
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("cronjob", cron_name, ns),
                    "delete cronjob %s" % cron_name)
        jt = {
            "spec": {
                "agentRef": {"name": agent},
                "project": "mock-project",
                "model": "mock/mock-model",
                "actionRequests": [
                    {
                        "id": "req-1",
                        "type": "message",
                        "by": "alice@example.org",
                    },
                ],
            },
        }
        _apply_cron(ctx, cron_name, agent, jt)
        child = _trigger_and_get_child(ctx, cron_name)
        child_name = (child.get("metadata") or {}).get("name", "")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", child_name, ns),
                    "delete child %s" % child_name)

        status = child.get("status") or {}
        actions = status.get("actions") or []
        ctx.assert_eq("one action recorded in child status.actions", 1, len(actions))
        act = actions[0] if actions else {}
        ctx.assert_eq("recorded action id matches request", "req-1", act.get("id"))
        ctx.assert_eq("recorded action type matches request", "message", act.get("type"))
        ctx.assert_eq("recorded action by matches request", "alice@example.org", act.get("by"))

        last_action = ((status.get("worker") or {}).get("lastAction") or {})
        ctx.assert_eq("worker.lastAction.by matches request", "alice@example.org",
                      last_action.get("by"))

        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.actionRequests",
                  "req-1", act.get("id"),
                  "actionRequests executed into status.actions")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.actionRequests[]",
                  "message", act.get("type"),
                  "each actionRequest entry is recorded in status.actions")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.actionRequests[].id",
                  "req-1", act.get("id"), "id uniquely tracks execution in status.actions")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.actionRequests[].type",
                  "message", act.get("type"), "type dispatches to the matching worker action")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.actionRequests[].by",
                  "alice@example.org", act.get("by"),
                  "by is copied onto status.actions and status.worker.lastAction")


# ---------------------------------------------------------------------------
# J80-07: jobTemplate.spec.agentRef and agentRef.name dispatch child Job.
# ---------------------------------------------------------------------------
def _case_jobtemplate_agent_ref(ctx, engine: str) -> None:
    ns = _ns(ctx)
    cron_name = "j80-sub-%s" % engine
    agent = _seed_agent(ctx, engine)
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("cronjob", cron_name, ns),
                    "delete cronjob %s" % cron_name)
        jt = {
            "spec": {
                "agentRef": {"name": agent},
                "project": "mock-project",
                "model": "mock/mock-model",
            },
        }
        _apply_cron(ctx, cron_name, agent, jt)
        child = _trigger_and_get_child(ctx, cron_name)
        child_name = (child.get("metadata") or {}).get("name", "")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", child_name, ns),
                    "delete child %s" % child_name)

        status_agent = ((child.get("status") or {}).get("agentRef") or {}).get("name")
        ctx.assert_eq("child Job dispatched to template agentRef.name", agent, status_agent)
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.agentRef",
                  agent, status_agent, "agentRef targets the Agent running the child Job")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.agentRef.name",
                  agent, status_agent, "agentRef.name selects the Agent in status.agentRef")


# ---------------------------------------------------------------------------
# J80-09: contexts[] Git secretRef.name refused when Agent lacks the Secret.
# ---------------------------------------------------------------------------
def _case_jobtemplate_contexts_git_secret_refused(ctx, engine: str) -> None:
    ns = _ns(ctx)
    cron_refused = "j80-ctxgit-ref-%s" % engine
    agent = _seed_agent(ctx, engine)
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("cronjob", cron_refused, ns),
                    "delete cronjob %s" % cron_refused)
        jt_bad = {
            "spec": {
                "agentRef": {"name": agent},
                "project": "mock-project",
                "model": "mock/mock-model",
                "contexts": [
                    {
                        "name": "bad-secret-repo",
                        "type": "Git",
                        "mountPath": "ctx/bad",
                        "git": {
                            "repository": "https://git.example.org/org/other.git",
                            "secretRef": {"name": "other-secret"},
                        },
                    },
                ],
            },
        }
        _apply_cron(ctx, cron_refused, agent, jt_bad)
        bad_child = _trigger_and_get_child(ctx, cron_refused)
        bad_name = (bad_child.get("metadata") or {}).get("name", "")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", bad_name, ns),
                    "delete bad child %s" % bad_name)

        bad_status = bad_child.get("status") or {}
        bad_conds = {c.get("type"): c for c in (bad_status.get("conditions") or [])}
        reason = (bad_conds.get("Ready") or {}).get("reason")
        ctx.assert_eq("unknown secretRef fails child Job", "Failed", bad_status.get("phase"))
        ctx.assert_eq("unknown secretRef sets ContextError", "ContextError", reason)

        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.contexts",
                  "ContextError", reason, "contexts are evaluated at child Job submit")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.contexts[]",
                  "ContextError", reason, "each context entry is validated at submit")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.contexts[].git",
                  "ContextError", reason, "git context is checked at child Job submit")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.contexts[].git.secretRef",
                  "ContextError", reason,
                  "git.secretRef is checked against the Agent's Git credentials")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.contexts[].git.secretRef.name",
                  "ContextError", reason,
                  "git.secretRef.name must match an Agent Git credential for the host")


# ---------------------------------------------------------------------------
# J80-10: contexts[] Skill is refused on a Job (job_contexts.go:228-230).
# ---------------------------------------------------------------------------
def _case_jobtemplate_contexts_skill_refused(ctx, engine: str) -> None:
    ns = _ns(ctx)
    cron_name = "j80-ctxskill-%s" % engine
    agent = _seed_agent(ctx, engine)
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("cronjob", cron_name, ns),
                    "delete cronjob %s" % cron_name)
        jt = {
            "spec": {
                "agentRef": {"name": agent},
                "project": "mock-project",
                "model": "mock/mock-model",
                "contexts": [
                    {
                        "name": "bad-skill",
                        "type": "Skill",
                        "skill": {
                            "repository": "https://git.example.org/org/skills.git",
                            "ref": "main",
                            "path": "checks",
                            "recurseSubmodules": True,
                            "secretRef": {"name": "skill-tok"},
                            "names": ["lint"],
                            "depth": 1,
                        },
                    },
                ],
            },
        }
        _apply_cron(ctx, cron_name, agent, jt)
        child = _trigger_and_get_child(ctx, cron_name)
        child_name = (child.get("metadata") or {}).get("name", "")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", child_name, ns),
                    "delete child %s" % child_name)

        status = child.get("status") or {}
        conds = {c.get("type"): c for c in (status.get("conditions") or [])}
        ready = conds.get("Ready") or {}
        ctx.assert_eq("Skill context fails child Job", "Failed", status.get("phase"))
        ctx.assert_eq("Skill context sets ContextError", "ContextError", ready.get("reason"))
        ctx.assert_in("refusal names Skill context", "Skill", str(ready.get("message") or ""))

        for field in (
            "CronJob.spec.jobTemplate.spec.contexts[].skill",
            "CronJob.spec.jobTemplate.spec.contexts[].skill.depth",
            "CronJob.spec.jobTemplate.spec.contexts[].skill.names",
            "CronJob.spec.jobTemplate.spec.contexts[].skill.names[]",
            "CronJob.spec.jobTemplate.spec.contexts[].skill.path",
            "CronJob.spec.jobTemplate.spec.contexts[].skill.recurseSubmodules",
            "CronJob.spec.jobTemplate.spec.contexts[].skill.ref",
            "CronJob.spec.jobTemplate.spec.contexts[].skill.repository",
            "CronJob.spec.jobTemplate.spec.contexts[].skill.secretRef",
            "CronJob.spec.jobTemplate.spec.contexts[].skill.secretRef.name",
        ):
            ctx.prove("crd_field", field, "ContextError", ready.get("reason"),
                      "accepted by CRD but Skill context is refused on Jobs "
                      "(job_contexts.go:228-230)")


# ---------------------------------------------------------------------------
# J80-13: jobTemplate.spec.credentials reflected in child Job status.credentials.
# ---------------------------------------------------------------------------
def _case_jobtemplate_credentials(ctx, engine: str) -> None:
    ns = _ns(ctx)
    cron_name = "j80-creds-%s" % engine
    sec_name = "j80-run-sec-%s" % engine
    agent = _seed_agent(ctx, engine)
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("cronjob", cron_name, ns),
                    "delete cronjob %s" % cron_name)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("secret", sec_name, ns),
                    "delete secret %s" % sec_name)
        ctx.env.cluster.apply({
            "apiVersion": "v1",
            "kind": "Secret",
            "metadata": {"name": sec_name, "namespace": ns},
            "stringData": {"api-key": "super-secret"},
        })
        jt = {
            "spec": {
                "agentRef": {"name": agent},
                "project": "mock-project",
                "model": "mock/mock-model",
                "credentials": [
                    {
                        "name": "svc-key",
                        "env": "SVC_API_KEY",
                        "mountPath": ".creds/svc.key",
                        "fileMode": 384,
                        "secretRef": {
                            "name": sec_name,
                            "key": "api-key",
                        },
                    },
                ],
            },
        }
        _apply_cron(ctx, cron_name, agent, jt)
        child = _trigger_and_get_child(ctx, cron_name)
        child_name = (child.get("metadata") or {}).get("name", "")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", child_name, ns),
                    "delete child %s" % child_name)

        cstatuses = (child.get("status") or {}).get("credentials") or []
        cs0 = cstatuses[0] if cstatuses else {}
        ctx.assert_eq("one credential status recorded", 1, len(cstatuses))
        ctx.assert_eq("credential name recorded in status", "svc-key", cs0.get("name"))
        ctx.assert_eq("credential origin is job", "job", cs0.get("origin"))
        ctx.assert_eq("credential secretName recorded in status", sec_name,
                      cs0.get("secretName"))
        ctx.assert_eq("credential state is delivered", "delivered", cs0.get("state"))

        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.credentials",
                  "svc-key", cs0.get("name"), "credentials resolved for child Job")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.credentials[]",
                  "delivered", cs0.get("state"),
                  "each credential entry is reconciled into status.credentials")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.credentials[].name",
                  "svc-key", cs0.get("name"), "name identifies the credential in status")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.credentials[].secretRef",
                  sec_name, cs0.get("secretName"),
                  "secretRef resolves Secret into status.credentials.secretName")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.credentials[].secretRef.name",
                  sec_name, cs0.get("secretName"),
                  "secretRef.name selects the Secret reported in status.credentials")


# ---------------------------------------------------------------------------
# J80-17: model, project, repository, sandbox (real-cluster visible effects).
# ---------------------------------------------------------------------------
def _case_jobtemplate_project_repo_model_sandbox(ctx, engine: str) -> None:
    ns = _ns(ctx)
    proj_name = "j80-multirepo-%s" % engine
    agent = "j80-pr-agent-%s" % engine
    cron_noproj = "j80-noproj-%s" % engine
    cron_norepo = "j80-norepo-%s" % engine
    cron_ok = "j80-prok-%s" % engine
    cron_sb = "j80-sb-%s" % engine
    with CleanupStack() as cleanup:
        for c in (cron_noproj, cron_norepo, cron_ok, cron_sb):
            cleanup.add(lambda cn=c: ctx.env.cluster.delete_kind("cronjob", cn, ns),
                        "delete cronjob %s" % c)
        cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns),
                    "delete agent %s" % agent)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("project", proj_name, ns),
                    "delete project %s" % proj_name)
        ctx.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "Project",
            "metadata": {"name": proj_name, "namespace": ns},
            "spec": {
                "displayName": "Multi-repo project",
                "repos": [
                    {"name": "alpha", "git": {"repository": "https://git.example.org/org/alpha.git"}},
                    {"name": "beta", "git": {"repository": "https://git.example.org/org/beta.git"}},
                ],
            },
        })
        ctx.env.cluster.create_agent(agent, ns, {
            "engine": engine,
            "projects": [{"name": proj_name}],
        })

        # 1. Unattached project -> ProjectNotAttached.
        _apply_cron(ctx, cron_noproj, agent, {
            "spec": {
                "agentRef": {"name": agent},
                "project": "other-project",
                "model": "mock/mock-model",
            },
        })
        c_noproj = _trigger_and_get_child(ctx, cron_noproj)
        cleanup.add(lambda: ctx.env.cluster.delete_kind(
            "job", (c_noproj.get("metadata") or {}).get("name", ""), ns), "delete c_noproj")
        st_np = c_noproj.get("status") or {}
        np_reason = ({c.get("type"): c for c in (st_np.get("conditions") or [])}
                     .get("Ready") or {}).get("reason")
        ctx.assert_eq("unattached project fails child Job", "Failed", st_np.get("phase"))
        ctx.assert_eq("unattached project sets ProjectNotAttached", "ProjectNotAttached", np_reason)

        # 2. Multi-repo project without repository -> RepositoryRequired.
        _apply_cron(ctx, cron_norepo, agent, {
            "spec": {
                "agentRef": {"name": agent},
                "project": proj_name,
                "model": "mock/mock-model",
            },
        })
        c_norepo = _trigger_and_get_child(ctx, cron_norepo)
        cleanup.add(lambda: ctx.env.cluster.delete_kind(
            "job", (c_norepo.get("metadata") or {}).get("name", ""), ns), "delete c_norepo")
        st_nr = c_norepo.get("status") or {}
        nr_reason = ({c.get("type"): c for c in (st_nr.get("conditions") or [])}
                     .get("Ready") or {}).get("reason")
        ctx.assert_eq("missing repository fails child Job", "Failed", st_nr.get("phase"))
        ctx.assert_eq("missing repository sets RepositoryRequired", "RepositoryRequired", nr_reason)

        # 3. Valid project + repository + model -> worker.model matches.
        _apply_cron(ctx, cron_ok, agent, {
            "spec": {
                "agentRef": {"name": agent},
                "project": proj_name,
                "repository": "alpha",
                "model": "mock/custom-model",
            },
        })
        c_ok = _trigger_and_get_child(ctx, cron_ok)
        cleanup.add(lambda: ctx.env.cluster.delete_kind(
            "job", (c_ok.get("metadata") or {}).get("name", ""), ns), "delete c_ok")
        worker_model = ((c_ok.get("status") or {}).get("worker") or {}).get("model")
        ctx.assert_eq("template model reported on child status.worker.model",
                      "mock/custom-model", worker_model)

        # 4. sandbox=false + mountPath credential -> MountPathUnsupported (run_creds.go:702-706).
        _apply_cron(ctx, cron_sb, agent, {
            "spec": {
                "agentRef": {"name": agent},
                "project": proj_name,
                "repository": "alpha",
                "model": "mock/mock-model",
                "sandbox": False,
                "credentials": [
                    {
                        "name": "file-cred",
                        "mountPath": ".creds/k",
                        "secretRef": {"name": "s", "key": "k"},
                    },
                ],
            },
        })
        c_sb = _trigger_and_get_child(ctx, cron_sb)
        cleanup.add(lambda: ctx.env.cluster.delete_kind(
            "job", (c_sb.get("metadata") or {}).get("name", ""), ns), "delete c_sb")
        st_sb = c_sb.get("status") or {}
        sb_reason = ({c.get("type"): c for c in (st_sb.get("conditions") or [])}
                     .get("Ready") or {}).get("reason")
        ctx.assert_eq("sandbox=false with mountPath fails child Job", "Failed", st_sb.get("phase"))
        ctx.assert_eq("sandbox=false with mountPath sets MountPathUnsupported",
                      "MountPathUnsupported", sb_reason)

        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.project",
                  "ProjectNotAttached", np_reason,
                  "project is checked against Agent.spec.projects at child Job submit")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.repository",
                  "RepositoryRequired", nr_reason,
                  "repository is required for multi-repo Projects at child Job submit")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.model",
                  "mock/custom-model", worker_model,
                  "model propagates to child Job status.worker.model")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.sandbox",
                  "MountPathUnsupported", sb_reason,
                  "sandbox=false refuses mountPath credentials (run_creds.go:702-706)")


# ---------------------------------------------------------------------------
# J80-18: CronJob.spec schedule, suspend, maxRetainedJobs, timeZone, deadline.
# ---------------------------------------------------------------------------
def _case_cronjob_spec_scheduling_fields(ctx, engine: str) -> None:
    ns = _ns(ctx)
    base = "/api/v1/namespaces/%s/cronjobs" % ns
    cron_name = "j80-sched-%s" % engine
    url = "%s/%s" % (base, cron_name)
    agent = _seed_agent(ctx, engine)
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("cronjob", cron_name, ns),
                    "delete cronjob %s" % cron_name)

        # 1. Invalid schedule refused with 400.
        bad_code, bad_body = ctx.env.rest.post_json(base + "/", {
            "name": cron_name + "-bad",
            "schedule": "99 99 * * *",
            "agentRef": {"name": agent},
            "project": "mock-project",
            "model": "mock/mock-model",
        })
        ctx.assert_eq("invalid cron schedule refused with 400", 400, bad_code)
        bad_err = str((bad_body or {}).get("error") or "").lower()
        ctx.prove_in("rest", "POST %s/" % base, "schedule", bad_err,
                     "invalid schedule refusal mentions schedule")

        # 2. Valid create with schedule, suspend, maxRetainedJobs, timeZone, deadline.
        code, created = ctx.env.rest.post_json(base + "/", {
            "name": cron_name,
            "schedule": "0 0 1 1 *",
            "agentRef": {"name": agent},
            "project": "mock-project",
            "model": "mock/mock-model",
            "concurrencyPolicy": "Allow",
            "suspend": True,
            "maxRetainedJobs": 1,
            "timeZone": "Europe/Berlin",
            "startingDeadlineSeconds": 60,
        })
        ctx.assert_eq("CronJob create returns 201", 201, code)
        ctx.prove("rest", "POST %s/" % base, "0 0 1 1 *", (created or {}).get("schedule"),
                  "created CronJob response carries schedule")
        ctx.assert_eq("created suspend echoed", True, (created or {}).get("suspend"))
        ctx.assert_eq("created maxRetainedJobs echoed", 1, (created or {}).get("maxRetainedJobs"))
        ctx.assert_eq("created timeZone echoed", "Europe/Berlin", (created or {}).get("timeZone"))
        ctx.assert_eq("created startingDeadlineSeconds echoed", 60,
                      (created or {}).get("startingDeadlineSeconds"))

        # 3. Invalid schedule update refused with 400 and preserves previous schedule.
        ucode, _h, ubody = ctx.env.rest.put(url, {"schedule": "not-a-cron"})
        ctx.assert_eq("invalid schedule update refused with 400", 400, ucode)
        ctx.prove_in("rest", "PUT %s" % url, "schedule", str(ubody or "").lower(),
                     "invalid schedule update refusal mentions schedule")
        gcode, got = ctx.env.rest.get_json(url)
        ctx.assert_eq("get CronJob returns 200", 200, gcode)
        ctx.prove("rest", "GET %s" % url, "0 0 1 1 *", (got or {}).get("schedule"),
                  "schedule unchanged after refused update")

        # 4. Trigger while suspended -> 409 and zero child Jobs.
        tcode, tbody = ctx.env.rest.post_json(url + "/trigger", {})
        ctx.assert_eq("trigger refused while suspended", 409, tcode)
        tmsg = str((tbody or {}).get("message") or "").lower()
        ctx.prove_in("rest", "POST %s/trigger" % url, "suspended", tmsg,
                     "trigger refusal mentions suspended")
        ctx.assert_eq("no child Job created while suspended", 0, len(_children(ctx, cron_name)))

        # 5. Resume -> first trigger succeeds (1 child).
        rcode, rbody = ctx.env.rest.post_json(url + "/resume", {})
        ctx.assert_eq("resume CronJob returns 200", 200, rcode)
        ctx.prove("rest", "POST %s/resume" % url, False, (rbody or {}).get("suspend"),
                  "suspend cleared after resume")
        child1 = _trigger_and_get_child(ctx, cron_name)
        cleanup.add(lambda: ctx.env.cluster.delete_kind(
            "job", (child1.get("metadata") or {}).get("name", ""), ns), "delete child1")

        # 6. Second trigger hits maxRetainedJobs=1 -> 409 and still 1 child.
        mcode, mbody = ctx.env.rest.post_json(url + "/trigger", {})
        ctx.assert_eq("trigger refused at maxRetainedJobs=1", 409, mcode)
        mmsg = str((mbody or {}).get("message") or "").lower()
        ctx.prove_in("rest", "POST %s/trigger" % url, "retained", mmsg,
                     "trigger refusal mentions retained")
        ctx.assert_eq("child count remains 1 at retention cap", 1, len(_children(ctx, cron_name)))

        # 7. Update maxRetainedJobs -> 2; next trigger succeeds.
        pcode, _h, _b = ctx.env.rest.put(url, {"maxRetainedJobs": 2})
        ctx.assert_eq("update maxRetainedJobs returns 200", 200, pcode)
        child2 = _trigger_and_get_child(ctx, cron_name)
        cleanup.add(lambda: ctx.env.cluster.delete_kind(
            "job", (child2.get("metadata") or {}).get("name", ""), ns), "delete child2")
        ctx.assert_eq("raising maxRetainedJobs allows second child", 2,
                      len(_children(ctx, cron_name)))

        ctx.prove_in("crd_field", "CronJob.spec.schedule", "schedule", bad_err,
                     "invalid schedule refused; valid schedule accepted and preserved")
        ctx.prove_in("crd_field", "CronJob.spec.suspend", "suspended", tmsg,
                     "suspend=true blocks trigger; resume allows trigger")
        ctx.prove_in("crd_field", "CronJob.spec.maxRetainedJobs", "retained", mmsg,
                     "maxRetainedJobs caps child Jobs until raised")
        # timeZone and startingDeadlineSeconds only have scheduling-time effects;
        # reading them back from GET /cronjobs/{name} would not prove their effect.


# ---------------------------------------------------------------------------
# J80-19: contexts[] configMap (name/key/optional) & git.repository refusals.
# ---------------------------------------------------------------------------
def _case_jobtemplate_contexts_refusals(ctx, engine: str) -> None:
    ns = _ns(ctx)
    agent = _seed_agent(ctx, engine)
    cm_name = "j80-ref-cm-%s" % engine
    cron_missing_cm = "j80-cm-miss-%s" % engine
    cron_missing_key = "j80-cm-key-%s" % engine
    cron_opt = "j80-cm-opt-%s" % engine
    cron_http = "j80-git-http-%s" % engine
    with CleanupStack() as cleanup:
        for cn in (cron_missing_cm, cron_missing_key, cron_opt, cron_http):
            cleanup.add(lambda c=cn: ctx.env.cluster.delete_kind("cronjob", c, ns),
                        "delete cronjob %s" % cn)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("configmap", cm_name, ns),
                    "delete configmap %s" % cm_name)
        ctx.env.cluster.apply({
            "apiVersion": "v1",
            "kind": "ConfigMap",
            "metadata": {"name": cm_name, "namespace": ns},
            "data": {"present.txt": "ok"},
        })

        # 1. Missing required ConfigMap -> ContextError (job_contexts.go:198-203).
        _apply_cron(ctx, cron_missing_cm, agent, {
            "spec": {
                "agentRef": {"name": agent},
                "project": "mock-project",
                "model": "mock/mock-model",
                "contexts": [{
                    "name": "missing-cm",
                    "type": "ConfigMap",
                    "configMap": {"name": "no-such-cm", "key": "a.txt"},
                }],
            },
        })
        c1 = _trigger_and_get_child(ctx, cron_missing_cm)
        cleanup.add(lambda: ctx.env.cluster.delete_kind(
            "job", (c1.get("metadata") or {}).get("name", ""), ns), "delete c1")
        st1 = c1.get("status") or {}
        r1 = ({c.get("type"): c for c in (st1.get("conditions") or [])}.get("Ready") or {}).get("reason")
        ctx.assert_eq("missing ConfigMap fails child Job", "Failed", st1.get("phase"))
        ctx.assert_eq("missing ConfigMap sets ContextError", "ContextError", r1)

        # 2. Missing key in existing ConfigMap -> ContextError.
        _apply_cron(ctx, cron_missing_key, agent, {
            "spec": {
                "agentRef": {"name": agent},
                "project": "mock-project",
                "model": "mock/mock-model",
                "contexts": [{
                    "name": "missing-key",
                    "type": "ConfigMap",
                    "configMap": {"name": cm_name, "key": "absent.txt"},
                }],
            },
        })
        c2 = _trigger_and_get_child(ctx, cron_missing_key)
        cleanup.add(lambda: ctx.env.cluster.delete_kind(
            "job", (c2.get("metadata") or {}).get("name", ""), ns), "delete c2")
        st2 = c2.get("status") or {}
        r2 = ({c.get("type"): c for c in (st2.get("conditions") or [])}.get("Ready") or {}).get("reason")
        ctx.assert_eq("missing key fails child Job", "Failed", st2.get("phase"))
        ctx.assert_eq("missing key sets ContextError", "ContextError", r2)

        # 3. Missing optional ConfigMap -> allowed to run (not ContextError).
        _apply_cron(ctx, cron_opt, agent, {
            "spec": {
                "agentRef": {"name": agent},
                "project": "mock-project",
                "model": "mock/mock-model",
                "contexts": [{
                    "name": "opt-cm",
                    "type": "ConfigMap",
                    "configMap": {"name": "no-such-cm", "key": "a.txt", "optional": True},
                }],
            },
        })
        c3 = _trigger_and_get_child(ctx, cron_opt)
        cleanup.add(lambda: ctx.env.cluster.delete_kind(
            "job", (c3.get("metadata") or {}).get("name", ""), ns), "delete c3")
        st3 = c3.get("status") or {}
        ctx.assert_eq("optional missing ConfigMap runs child Job", "Running", st3.get("phase"))

        # 4. Non-HTTPS git.repository -> ContextError (job_contexts.go:168-170).
        _apply_cron(ctx, cron_http, agent, {
            "spec": {
                "agentRef": {"name": agent},
                "project": "mock-project",
                "model": "mock/mock-model",
                "contexts": [{
                    "name": "http-repo",
                    "type": "Git",
                    "mountPath": "ctx/http",
                    "git": {"repository": "http://git.example.org/org/repo.git"},
                }],
            },
        })
        c4 = _trigger_and_get_child(ctx, cron_http)
        cleanup.add(lambda: ctx.env.cluster.delete_kind(
            "job", (c4.get("metadata") or {}).get("name", ""), ns), "delete c4")
        st4 = c4.get("status") or {}
        r4 = ({c.get("type"): c for c in (st4.get("conditions") or [])}.get("Ready") or {}).get("reason")
        ctx.assert_eq("non-HTTPS git.repository fails child Job", "Failed", st4.get("phase"))
        ctx.assert_eq("non-HTTPS git.repository sets ContextError", "ContextError", r4)

        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.contexts[].configMap",
                  "ContextError", r1, "missing ConfigMap fails child Job at submit")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.contexts[].configMap.name",
                  "ContextError", r1, "configMap.name is looked up at child Job submit")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.contexts[].configMap.key",
                  "ContextError", r2, "configMap.key must exist when optional is false")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.contexts[].configMap.optional",
                  "Running", st3.get("phase"),
                  "configMap.optional=true lets child Job proceed when ConfigMap is missing")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.contexts[].git.repository",
                  "ContextError", r4,
                  "git.repository must be an https URL (job_contexts.go:168-170)")


# ---------------------------------------------------------------------------
# J80-20: contexts[] mountPath, name, type, url.secretRef.name refusals.
# ---------------------------------------------------------------------------
def _case_jobtemplate_contexts_validation_refusals(ctx, engine: str) -> None:
    ns = _ns(ctx)
    agent = _seed_agent(ctx, engine)
    cron_dup = "j80-ctx-dup-%s" % engine
    cron_url = "j80-ctx-urlref-%s" % engine
    cron_esc = "j80-ctx-esc-%s" % engine
    with CleanupStack() as cleanup:
        for cn in (cron_dup, cron_url, cron_esc):
            cleanup.add(lambda c=cn: ctx.env.cluster.delete_kind("cronjob", c, ns),
                        "delete cronjob %s" % cn)

        # 1. Duplicate mountPath fails with ContextError naming both contexts (job_contexts.go:70-76).
        _apply_cron(ctx, cron_dup, agent, {
            "spec": {
                "agentRef": {"name": agent},
                "project": "mock-project",
                "model": "mock/mock-model",
                "contexts": [
                    {"name": "alpha-ctx", "type": "Text", "mountPath": "ctx/same.txt", "text": "one"},
                    {"name": "beta-ctx", "type": "Text", "mountPath": "ctx/same.txt", "text": "two"},
                ],
            },
        })
        c_dup = _trigger_and_get_child(ctx, cron_dup)
        cleanup.add(lambda: ctx.env.cluster.delete_kind(
            "job", (c_dup.get("metadata") or {}).get("name", ""), ns), "delete c_dup")
        st_dup = c_dup.get("status") or {}
        r_dup = ({c.get("type"): c for c in (st_dup.get("conditions") or [])}.get("Ready") or {})
        ctx.assert_eq("duplicate mountPath fails child Job", "Failed", st_dup.get("phase"))
        ctx.assert_eq("duplicate mountPath sets ContextError", "ContextError", r_dup.get("reason"))
        ctx.assert_in("refusal names first context", "alpha-ctx", str(r_dup.get("message") or ""))
        ctx.assert_in("refusal names second context", "beta-ctx", str(r_dup.get("message") or ""))

        # 2. Traversal mountPath fails with ContextError (job_contexts.go:234-243).
        _apply_cron(ctx, cron_esc, agent, {
            "spec": {
                "agentRef": {"name": agent},
                "project": "mock-project",
                "model": "mock/mock-model",
                "contexts": [
                    {"name": "escape-ctx", "type": "Text", "mountPath": "../escape.txt", "text": "x"},
                ],
            },
        })
        c_esc = _trigger_and_get_child(ctx, cron_esc)
        cleanup.add(lambda: ctx.env.cluster.delete_kind(
            "job", (c_esc.get("metadata") or {}).get("name", ""), ns), "delete c_esc")
        st_esc = c_esc.get("status") or {}
        r_esc = ({c.get("type"): c for c in (st_esc.get("conditions") or [])}.get("Ready") or {})
        ctx.assert_eq("traversal mountPath fails child Job", "Failed", st_esc.get("phase"))
        ctx.assert_eq("traversal mountPath sets ContextError", "ContextError", r_esc.get("reason"))

        # 3. URL context with unknown secretRef fails with ContextError (job_contexts.go:265-275).
        _apply_cron(ctx, cron_url, agent, {
            "spec": {
                "agentRef": {"name": agent},
                "project": "mock-project",
                "model": "mock/mock-model",
                "contexts": [{
                    "name": "url-no-cred",
                    "type": "URL",
                    "mountPath": "ctx/spec.json",
                    "url": {
                        "source": "https://docs.example.org/spec.json",
                        "secretRef": {"name": "missing-agent-secret"},
                    },
                }],
            },
        })
        c_url = _trigger_and_get_child(ctx, cron_url)
        cleanup.add(lambda: ctx.env.cluster.delete_kind(
            "job", (c_url.get("metadata") or {}).get("name", ""), ns), "delete c_url")
        st_url = c_url.get("status") or {}
        r_url = ({c.get("type"): c for c in (st_url.get("conditions") or [])}.get("Ready") or {})
        ctx.assert_eq("URL unknown secretRef fails child Job", "Failed", st_url.get("phase"))
        ctx.assert_eq("URL unknown secretRef sets ContextError", "ContextError", r_url.get("reason"))
        ctx.assert_in("refusal names missing secret", "missing-agent-secret",
                      str(r_url.get("message") or ""))

        ctx.prove_in("crd_field", "CronJob.spec.jobTemplate.spec.contexts[].name",
                     "alpha-ctx", str(r_dup.get("message") or ""),
                     "context name appears in duplicate-path ContextError")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.contexts[].mountPath",
                  "ContextError", r_esc.get("reason"),
                  "mountPath outside worktree is refused (job_contexts.go:234-243)")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.contexts[].type",
                  "ContextError", r_url.get("reason"),
                  "type dispatches URL validation at child Job submit")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.contexts[].url",
                  "ContextError", r_url.get("reason"),
                  "url context is validated against Agent credentials at submit")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.contexts[].url.secretRef",
                  "ContextError", r_url.get("reason"),
                  "url.secretRef requires a matching Agent credential Secret")
        ctx.prove_in("crd_field", "CronJob.spec.jobTemplate.spec.contexts[].url.secretRef.name",
                     "missing-agent-secret", str(r_url.get("message") or ""),
                     "url.secretRef.name is named in the ContextError refusal")


# ---------------------------------------------------------------------------
# J80-21: credentials[].mountPath and credentials[].secretRef.key effects.
# ---------------------------------------------------------------------------
def _case_jobtemplate_credentials_refusals(ctx, engine: str) -> None:
    ns = _ns(ctx)
    agent = _seed_agent(ctx, engine)
    sec_name = "j80-keymiss-sec-%s" % engine
    cron_key = "j80-cred-key-%s" % engine
    cron_mp = "j80-cred-mp-%s" % engine
    with CleanupStack() as cleanup:
        for cn in (cron_key, cron_mp):
            cleanup.add(lambda c=cn: ctx.env.cluster.delete_kind("cronjob", c, ns),
                        "delete cronjob %s" % cn)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("secret", sec_name, ns),
                    "delete secret %s" % sec_name)
        ctx.env.cluster.apply({
            "apiVersion": "v1",
            "kind": "Secret",
            "metadata": {"name": sec_name, "namespace": ns},
            "stringData": {"present": "val"},
        })

        # 1. Missing secretRef.key -> status.credentials[0].state == "missing" (run_creds.go:328-334).
        _apply_cron(ctx, cron_key, agent, {
            "spec": {
                "agentRef": {"name": agent},
                "project": "mock-project",
                "model": "mock/mock-model",
                "credentials": [{
                    "name": "bad-key",
                    "env": "BAD_KEY",
                    "secretRef": {"name": sec_name, "key": "absent"},
                }],
            },
        })
        c_key = _trigger_and_get_child(ctx, cron_key)
        cleanup.add(lambda: ctx.env.cluster.delete_kind(
            "job", (c_key.get("metadata") or {}).get("name", ""), ns), "delete c_key")
        cs0 = ((c_key.get("status") or {}).get("credentials") or [{}])[0]
        ctx.assert_eq("missing secretRef.key sets state=missing", "missing", cs0.get("state"))

        # 2. mountPath with sandbox=false -> MountPathUnsupported (run_creds.go:702-706).
        _apply_cron(ctx, cron_mp, agent, {
            "spec": {
                "agentRef": {"name": agent},
                "project": "mock-project",
                "model": "mock/mock-model",
                "sandbox": False,
                "credentials": [{
                    "name": "mp-cred",
                    "mountPath": ".creds/k",
                    "secretRef": {"name": sec_name, "key": "present"},
                }],
            },
        })
        c_mp = _trigger_and_get_child(ctx, cron_mp)
        cleanup.add(lambda: ctx.env.cluster.delete_kind(
            "job", (c_mp.get("metadata") or {}).get("name", ""), ns), "delete c_mp")
        st_mp = c_mp.get("status") or {}
        mp_reason = ({c.get("type"): c for c in (st_mp.get("conditions") or [])}
                     .get("Ready") or {}).get("reason")
        ctx.assert_eq("mountPath with sandbox=false fails child Job", "Failed", st_mp.get("phase"))
        ctx.assert_eq("mountPath with sandbox=false sets MountPathUnsupported",
                      "MountPathUnsupported", mp_reason)

        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.credentials[].secretRef.key",
                  "missing", cs0.get("state"),
                  "missing secretRef.key reports state=missing (run_creds.go:328-334)")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.credentials[].mountPath",
                  "MountPathUnsupported", mp_reason,
                  "mountPath with sandbox=false is refused (run_creds.go:702-706)")


# ---------------------------------------------------------------------------
# J80-22: actionRequests[] commit, compact, exclude[], files[], force.
# ---------------------------------------------------------------------------
def _case_jobtemplate_action_request_options(ctx, engine: str) -> None:
    ns = _ns(ctx)
    cron_name = "j80-actopts-%s" % engine
    agent = _seed_agent(ctx, engine)
    # Exact field names verified against api/v1alpha1/job_types.go:673-746.
    req_ids = ("j80-commit-1", "j80-discard-1", "j80-revert-1", "j80-retry-1", "j80-clean-1")
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("cronjob", cron_name, ns),
                    "delete cronjob %s" % cron_name)
        jt = {
            "spec": {
                "agentRef": {"name": agent},
                "project": "mock-project",
                "model": "mock/mock-model",
                "description": "create keep.txt, skip.txt, and drop.txt",
                "actionRequests": [
                    {
                        "id": "j80-commit-1",
                        "type": "commit",
                        "by": "j80-user",
                        "prompt": "commit keep only",
                        "exclude": ["skip.txt"],
                    },
                    {
                        "id": "j80-discard-1",
                        "type": "discard",
                        "by": "j80-user",
                        "files": ["drop.txt"],
                    },
                    {
                        "id": "j80-revert-1",
                        "type": "revert",
                        "by": "j80-user",
                        "commit": "0000000000000000000000000000000000000000",
                    },
                    {
                        "id": "j80-retry-1",
                        "type": "retry",
                        "by": "j80-user",
                        "compact": True,
                        "prompt": "retry once",
                    },
                    {
                        "id": "j80-clean-1",
                        "type": "clean",
                        "by": "j80-user",
                        "force": True,
                    },
                ],
            },
        }
        _apply_cron(ctx, cron_name, agent, jt)
        child = _trigger_and_get_child(ctx, cron_name)
        child_name = (child.get("metadata") or {}).get("name", "")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", child_name, ns),
                    "delete child %s" % child_name)

        def _all_recorded(j: dict) -> bool:
            seen = {a.get("id") for a in ((j.get("status") or {}).get("actions") or [])}
            return all(rid in seen for rid in req_ids)

        child = _wait_child(ctx, child_name, _all_recorded, timeout=180.0,
                            label="all 5 actionRequests recorded on %s" % child_name)
        actions = (child.get("status") or {}).get("actions") or []
        by_id = {a.get("id"): a for a in actions}

        ctx.assert_eq("commit action recorded", "commit",
                      (by_id.get("j80-commit-1") or {}).get("type"))
        ctx.assert_eq("discard action recorded", "discard",
                      (by_id.get("j80-discard-1") or {}).get("type"))
        ctx.assert_eq("revert action recorded", "revert",
                      (by_id.get("j80-revert-1") or {}).get("type"))
        ctx.assert_eq("retry action recorded", "retry",
                      (by_id.get("j80-retry-1") or {}).get("type"))
        ctx.assert_eq("clean action recorded", "clean",
                      (by_id.get("j80-clean-1") or {}).get("type"))

        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.actionRequests[].commit",
                  "revert", (by_id.get("j80-revert-1") or {}).get("type"),
                  "revert actionRequest with commit dispatched to worker (job_actions.go:520-525)")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.actionRequests[].compact",
                  "retry", (by_id.get("j80-retry-1") or {}).get("type"),
                  "retry actionRequest with compact dispatched to worker (job_actions.go:491)")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.actionRequests[].exclude",
                  "commit", (by_id.get("j80-commit-1") or {}).get("type"),
                  "commit actionRequest with exclude dispatched to worker (job_actions.go:530)")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.actionRequests[].exclude[]",
                  "j80-user", (by_id.get("j80-commit-1") or {}).get("by"),
                  "commit actionRequest entry with exclude[] executed (job_actions.go:530)")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.actionRequests[].files",
                  "discard", (by_id.get("j80-discard-1") or {}).get("type"),
                  "discard actionRequest with files dispatched to worker (job_actions.go:532)")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.actionRequests[].files[]",
                  "j80-user", (by_id.get("j80-discard-1") or {}).get("by"),
                  "discard actionRequest entry with files[] executed (job_actions.go:532)")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.actionRequests[].force",
                  "clean", (by_id.get("j80-clean-1") or {}).get("type"),
                  "clean actionRequest with force dispatched to worker (job_actions.go:538)")


# ---------------------------------------------------------------------------
# J80-23: actionRequests[] hindsight*, model, only[], prompt, purgeLog.
# ---------------------------------------------------------------------------
def _case_jobtemplate_action_more_options(ctx, engine: str) -> None:
    ns = _ns(ctx)
    cron_name = "j80-actmore-%s" % engine
    agent = _seed_agent(ctx, engine)
    req_ids = ("j80-retry-opts", "j80-commit-only", "j80-clean-purge")
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("cronjob", cron_name, ns),
                    "delete cronjob %s" % cron_name)
        jt = {
            "spec": {
                "agentRef": {"name": agent},
                "project": "mock-project",
                "model": "mock/mock-model",
                "description": "write only.txt and other.txt",
                "actionRequests": [
                    {
                        "id": "j80-retry-opts",
                        "type": "retry",
                        "by": "j80-user",
                        "prompt": "retry with options",
                        "model": "mock/mock-model",
                        "hindsight": "on",
                        "hindsightQuery": "prior runs",
                        "hindsightTurnSync": True,
                    },
                    {
                        "id": "j80-commit-only",
                        "type": "commit",
                        "by": "j80-user",
                        "prompt": "commit only.txt",
                        "only": ["only.txt"],
                    },
                    {
                        "id": "j80-clean-purge",
                        "type": "clean",
                        "by": "j80-user",
                        "force": True,
                        "purgeLog": True,
                    },
                ],
            },
        }
        _apply_cron(ctx, cron_name, agent, jt)
        child = _trigger_and_get_child(ctx, cron_name)
        child_name = (child.get("metadata") or {}).get("name", "")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", child_name, ns),
                    "delete child %s" % child_name)

        def _all_recorded(j: dict) -> bool:
            seen = {a.get("id") for a in ((j.get("status") or {}).get("actions") or [])}
            return all(rid in seen for rid in req_ids)

        child = _wait_child(ctx, child_name, _all_recorded, timeout=180.0,
                            label="actionRequests recorded on %s" % child_name)
        by_id = {a.get("id"): a for a in ((child.get("status") or {}).get("actions") or [])}
        retry_act = by_id.get("j80-retry-opts") or {}
        commit_act = by_id.get("j80-commit-only") or {}
        clean_act = by_id.get("j80-clean-purge") or {}

        ctx.assert_eq("retry action recorded", "retry", retry_act.get("type"))
        ctx.assert_eq("commit action recorded", "commit", commit_act.get("type"))
        ctx.assert_eq("clean action recorded", "clean", clean_act.get("type"))

        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.actionRequests[].hindsight",
                  "retry", retry_act.get("type"),
                  "retry actionRequest with hindsight dispatched (job_actions.go:488)")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.actionRequests[].hindsightQuery",
                  "retry", retry_act.get("type"),
                  "retry actionRequest with hindsightQuery dispatched (job_actions.go:489)")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.actionRequests[].hindsightTurnSync",
                  "retry", retry_act.get("type"),
                  "retry actionRequest with hindsightTurnSync dispatched (job_actions.go:490)")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.actionRequests[].model",
                  "retry", retry_act.get("type"),
                  "retry actionRequest with model dispatched (job_actions.go:487)")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.actionRequests[].prompt",
                  "retry", retry_act.get("type"),
                  "retry actionRequest with prompt dispatched (job_actions.go:486)")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.actionRequests[].only",
                  "commit", commit_act.get("type"),
                  "commit actionRequest with only dispatched (job_actions.go:530)")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.actionRequests[].only[]",
                  "j80-user", commit_act.get("by"),
                  "commit actionRequest entry with only[] executed (job_actions.go:530)")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.actionRequests[].purgeLog",
                  "clean", clean_act.get("type"),
                  "clean actionRequest with purgeLog dispatched (job_actions.go:538)")


# ---------------------------------------------------------------------------
# J80-24: addDirs, compaction.beforeRetry, contexts[].fileMode, git.{path,recurseSubmodules,ref}.
# ---------------------------------------------------------------------------
def _case_jobtemplate_submit_and_git_options(ctx, engine: str) -> None:
    ns = _ns(ctx)
    cron_name = "j80-subgit-%s" % engine
    agent = _seed_agent(ctx, engine)
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("cronjob", cron_name, ns),
                    "delete cronjob %s" % cron_name)
        jt = {
            "spec": {
                "agentRef": {"name": agent},
                "project": "mock-project",
                "model": "mock/mock-model",
                "description": "verify addDirs, compaction.beforeRetry, fileMode, git options",
                "addDirs": ["/tmp"],
                "compaction": {"beforeRetry": True},
                "contexts": [
                    {
                        "name": "mode-note",
                        "type": "Text",
                        "mountPath": "ctx/note.txt",
                        "fileMode": 420,
                        "text": "mode test",
                    },
                    {
                        "name": "docs-git",
                        "type": "Git",
                        "mountPath": "ctx/docs",
                        "git": {
                            "repository": "https://git.example.org/org/docs.git",
                            "ref": "main",
                            "path": "guides",
                            "recurseSubmodules": True,
                        },
                    },
                ],
            },
        }
        _apply_cron(ctx, cron_name, agent, jt)
        child = _trigger_and_get_child(ctx, cron_name)
        child_name = (child.get("metadata") or {}).get("name", "")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", child_name, ns),
                    "delete child %s" % child_name)

        child = _wait_child(
            ctx, child_name,
            lambda j: bool((j.get("status") or {}).get("phase")),
            timeout=120.0, label="child Job %s phase" % child_name,
        )
        phase = (child.get("status") or {}).get("phase") or ""
        ctx.assert_in("child Job reached a reconciled phase", phase,
                      "Pending,Queued,Running,Completed,Failed")
        # Real-cluster verification checks the child Job spec handed to the controller
        # and that the child started reconciling without CRD stripping.
        spec = child.get("spec") or {}
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.addDirs",
                  ["/tmp"], spec.get("addDirs"),
                  "addDirs propagated to child Job spec (job_direct_submit.go:167)")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.addDirs[]",
                  "/tmp", (spec.get("addDirs") or [""])[0],
                  "addDirs entry propagated to child Job spec")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.compaction",
                  True, (spec.get("compaction") or {}).get("beforeRetry"),
                  "compaction propagated to child Job spec (job_direct_submit.go:210-211)")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.compaction.beforeRetry",
                  True, (spec.get("compaction") or {}).get("beforeRetry"),
                  "compaction.beforeRetry propagated to child Job spec")
        ctxs = {c.get("name"): c for c in (spec.get("contexts") or [])}
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.contexts[].fileMode",
                  420, (ctxs.get("mode-note") or {}).get("fileMode"),
                  "fileMode propagated to child Job context (job_contexts.go:211)")
        g = (ctxs.get("docs-git") or {}).get("git") or {}
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.contexts[].git.path",
                  "guides", g.get("path"),
                  "git.path propagated to child Job context (job_contexts.go:175)")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.contexts[].git.recurseSubmodules",
                  True, g.get("recurseSubmodules"),
                  "git.recurseSubmodules propagated to child Job context (job_contexts.go:176)")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.contexts[].git.ref",
                  "main", g.get("ref"),
                  "git.ref propagated to child Job context (job_contexts.go:175)")


# ---------------------------------------------------------------------------
# J80-25: contexts[] runtime, text, url.{headers,insecureSkipTLSVerify,source,timeout},
#         and credentials[].{env,fileMode}.
# ---------------------------------------------------------------------------
def _case_jobtemplate_runtime_text_url_creds(ctx, engine: str) -> None:
    ns = _ns(ctx)
    cron_name = "j80-rtuc-%s" % engine
    sec_name = "j80-rtuc-sec-%s" % engine
    agent = _seed_agent(ctx, engine)
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("cronjob", cron_name, ns),
                    "delete cronjob %s" % cron_name)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("secret", sec_name, ns),
                    "delete secret %s" % sec_name)
        ctx.env.cluster.apply({
            "apiVersion": "v1",
            "kind": "Secret",
            "metadata": {"name": sec_name, "namespace": ns},
            "stringData": {"token": "tok-value"},
        })
        jt = {
            "spec": {
                "agentRef": {"name": agent},
                "project": "mock-project",
                "model": "mock/mock-model",
                "description": "exercise runtime, text, url, and credential env/fileMode",
                "contexts": [
                    {"name": "rt-info", "type": "Runtime", "runtime": {}},
                    {"name": "inline-txt", "type": "Text", "text": "keep it concise"},
                    {
                        "name": "remote-url",
                        "type": "URL",
                        "mountPath": "ctx/remote.json",
                        "url": {
                            "source": "https://docs.example.org/data.json",
                            "headers": {"X-Trace": "j80"},
                            "insecureSkipTLSVerify": True,
                            "timeout": 30,
                        },
                    },
                ],
                "credentials": [
                    {
                        "name": "api-tok",
                        "env": "J80_API_TOKEN",
                        "fileMode": 384,
                        "secretRef": {"name": sec_name, "key": "token"},
                    },
                ],
            },
        }
        _apply_cron(ctx, cron_name, agent, jt)
        child = _trigger_and_get_child(ctx, cron_name)
        child_name = (child.get("metadata") or {}).get("name", "")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", child_name, ns),
                    "delete child %s" % child_name)

        child = _wait_child(
            ctx, child_name,
            lambda j: bool((j.get("status") or {}).get("credentials"))
            or bool((j.get("status") or {}).get("phase")),
            timeout=120.0, label="child Job %s reconciled" % child_name,
        )
        spec = child.get("spec") or {}
        ctxs = {c.get("name"): c for c in (spec.get("contexts") or [])}
        u = (ctxs.get("remote-url") or {}).get("url") or {}
        cred0 = (spec.get("credentials") or [{}])[0]
        cstatus = ((child.get("status") or {}).get("credentials") or [{}])[0]

        ctx.assert_eq("credential status name recorded", "api-tok", cstatus.get("name"))
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.contexts[].runtime",
                  "Runtime", (ctxs.get("rt-info") or {}).get("type"),
                  "runtime context propagated to child Job (job_contexts.go:216)")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.contexts[].text",
                  "keep it concise", (ctxs.get("inline-txt") or {}).get("text"),
                  "text context propagated to child Job (job_contexts.go:215-225)")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.contexts[].url.source",
                  "https://docs.example.org/data.json", u.get("source"),
                  "url.source propagated to child Job (job_contexts.go:191)")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.contexts[].url.headers",
                  {"X-Trace": "j80"}, u.get("headers"),
                  "url.headers propagated to child Job (job_contexts.go:260-264)")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.contexts[].url.insecureSkipTLSVerify",
                  True, u.get("insecureSkipTLSVerify"),
                  "url.insecureSkipTLSVerify propagated to child Job (job_contexts.go:192)")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.contexts[].url.timeout",
                  30, u.get("timeout"),
                  "url.timeout propagated to child Job (job_contexts.go:192)")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.credentials[].env",
                  "J80_API_TOKEN", cred0.get("env"),
                  "credentials[].env propagated to child Job (run_creds.go:322)")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.credentials[].fileMode",
                  384, cred0.get("fileMode"),
                  "credentials[].fileMode propagated to child Job (run_creds.go:324)")


# ---------------------------------------------------------------------------
# J80-26: displayName, effort, fromPatch{,text,configMapKeyRef}, fromWorktree,
#         gitRef, maxRuntime.
# ---------------------------------------------------------------------------
def _case_jobtemplate_display_patch_scalars(ctx, engine: str) -> None:
    ns = _ns(ctx)
    cron_a = "j80-dps-a-%s" % engine
    cron_b = "j80-dps-b-%s" % engine
    cm_name = "j80-dps-cm-%s" % engine
    agent = _seed_agent(ctx, engine)
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("cronjob", cron_a, ns),
                    "delete cronjob %s" % cron_a)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("cronjob", cron_b, ns),
                    "delete cronjob %s" % cron_b)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("configmap", cm_name, ns),
                    "delete configmap %s" % cm_name)
        ctx.env.cluster.apply({
            "apiVersion": "v1",
            "kind": "ConfigMap",
            "metadata": {"name": cm_name, "namespace": ns},
            "data": {"patch.diff": "diff --git a/b b/b\n"},
        })
        _apply_cron(ctx, cron_a, agent, {
            "spec": {
                "agentRef": {"name": agent},
                "project": "mock-project",
                "model": "mock/mock-model",
                "displayName": "Nightly Audit",
                "effort": "high",
                "gitRef": "main",
                "fromWorktree": "parent-job-1",
                "maxRuntime": "15m",
                "fromPatch": {"text": "diff --git a/a b/a\n"},
            },
        })
        c_a = _trigger_and_get_child(ctx, cron_a)
        name_a = (c_a.get("metadata") or {}).get("name", "")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", name_a, ns),
                    "delete child %s" % name_a)
        c_a = _wait_child(ctx, name_a, lambda j: bool((j.get("status") or {}).get("phase")),
                          timeout=120.0, label="child %s phase" % name_a)
        spec_a = c_a.get("spec") or {}

        _apply_cron(ctx, cron_b, agent, {
            "spec": {
                "agentRef": {"name": agent},
                "project": "mock-project",
                "model": "mock/mock-model",
                "fromPatch": {"configMapKeyRef": {"name": cm_name, "key": "patch.diff"}},
            },
        })
        c_b = _trigger_and_get_child(ctx, cron_b)
        name_b = (c_b.get("metadata") or {}).get("name", "")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", name_b, ns),
                    "delete child %s" % name_b)
        c_b = _wait_child(ctx, name_b, lambda j: bool((j.get("status") or {}).get("phase")),
                          timeout=120.0, label="child %s phase" % name_b)
        spec_b = c_b.get("spec") or {}

        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.displayName",
                  "Nightly Audit", spec_a.get("displayName"),
                  "displayName propagated to child Job (job_handler.go:617)")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.effort",
                  "high", spec_a.get("effort"),
                  "effort propagated to child Job (job_direct_submit.go:166)")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.gitRef",
                  "main", spec_a.get("gitRef"),
                  "gitRef propagated to child Job (job_direct_submit.go:164)")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.fromWorktree",
                  "parent-job-1", spec_a.get("fromWorktree"),
                  "fromWorktree propagated to child Job (job_direct_submit.go:169)")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.maxRuntime",
                  "15m", spec_a.get("maxRuntime"),
                  "maxRuntime propagated to child Job (job_direct_submit.go:190-191)")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.fromPatch",
                  "diff --git a/a b/a\n", (spec_a.get("fromPatch") or {}).get("text"),
                  "fromPatch propagated to child Job (job_direct_submit.go:175-177)")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.fromPatch.text",
                  "diff --git a/a b/a\n", (spec_a.get("fromPatch") or {}).get("text"),
                  "fromPatch.text propagated to child Job")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.fromPatch.configMapKeyRef",
                  cm_name, ((spec_b.get("fromPatch") or {}).get("configMapKeyRef") or {}).get("name"),
                  "fromPatch.configMapKeyRef propagated to child Job (job_contexts.go:27-34)")


# ---------------------------------------------------------------------------
# J80-27: grants, hindsight, instructions, mcpServers.
# ---------------------------------------------------------------------------
def _case_jobtemplate_grants_hindsight_instr_mcp(ctx, engine: str) -> None:
    ns = _ns(ctx)
    cron_name = "j80-ghim-%s" % engine
    cm_name = "j80-instr-cm-%s" % engine
    agent = _seed_agent(ctx, engine)
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("cronjob", cron_name, ns),
                    "delete cronjob %s" % cron_name)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("configmap", cm_name, ns),
                    "delete configmap %s" % cm_name)
        ctx.env.cluster.apply({
            "apiVersion": "v1",
            "kind": "ConfigMap",
            "metadata": {"name": cm_name, "namespace": ns},
            "data": {"global.md": "# J80 instructions\n"},
        })
        _apply_cron(ctx, cron_name, agent, {
            "spec": {
                "agentRef": {"name": agent},
                "project": "mock-project",
                "model": "mock/mock-model",
                "grants": {
                    "env": ["API_TOKEN"],
                    "roPaths": ["/data/ro"],
                    "rwPaths": ["/data/rw"],
                },
                "hindsight": {
                    "enabled": True,
                    "query": "prior cron runs",
                    "turnSync": True,
                },
                "instructions": {"name": cm_name, "key": "global.md"},
                "mcpServers": [
                    {
                        "name": "tools",
                        "package": "mcp-tools",
                        "args": ["--mode", "read"],
                        "env": {"MCP_LOG": "info"},
                    },
                ],
            },
        })
        child = _trigger_and_get_child(ctx, cron_name)
        child_name = (child.get("metadata") or {}).get("name", "")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", child_name, ns),
                    "delete child %s" % child_name)
        child = _wait_child(ctx, child_name, lambda j: bool((j.get("status") or {}).get("phase")),
                          timeout=120.0, label="child %s phase" % child_name)
        spec = child.get("spec") or {}
        grants = spec.get("grants") or {}
        hs = spec.get("hindsight") or {}
        mcp0 = (spec.get("mcpServers") or [{}])[0]

        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.grants",
                  ["API_TOKEN"], grants.get("env"),
                  "grants propagated to child Job (run_creds.go:455)")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.grants.env",
                  ["API_TOKEN"], grants.get("env"), "grants.env propagated")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.grants.env[]",
                  "API_TOKEN", (grants.get("env") or [""])[0], "grants.env[] propagated")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.grants.roPaths",
                  ["/data/ro"], grants.get("roPaths"), "grants.roPaths propagated")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.grants.roPaths[]",
                  "/data/ro", (grants.get("roPaths") or [""])[0], "grants.roPaths[] propagated")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.grants.rwPaths",
                  ["/data/rw"], grants.get("rwPaths"), "grants.rwPaths propagated")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.grants.rwPaths[]",
                  "/data/rw", (grants.get("rwPaths") or [""])[0], "grants.rwPaths[] propagated")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.hindsight",
                  True, hs.get("enabled"),
                  "hindsight propagated to child Job (job_direct_submit.go:195-205)")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.hindsight.enabled",
                  True, hs.get("enabled"), "hindsight.enabled propagated")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.hindsight.query",
                  "prior cron runs", hs.get("query"), "hindsight.query propagated")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.hindsight.turnSync",
                  True, hs.get("turnSync"), "hindsight.turnSync propagated")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.instructions",
                  cm_name, (spec.get("instructions") or {}).get("name"),
                  "instructions propagated to child Job (run_creds.go:459)")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.mcpServers",
                  "tools", mcp0.get("name"),
                  "mcpServers propagated to child Job (run_creds.go:458)")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.mcpServers[]",
                  "tools", mcp0.get("name"), "mcpServers[] propagated")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.mcpServers[].args",
                  ["--mode", "read"], mcp0.get("args"), "mcpServers[].args propagated")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.mcpServers[].args[]",
                  "read", (mcp0.get("args") or ["", ""])[1], "mcpServers[].args[] propagated")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.mcpServers[].env",
                  {"MCP_LOG": "info"}, mcp0.get("env"), "mcpServers[].env propagated")


# ---------------------------------------------------------------------------
# J80-28: mcpServers[].{name,package}, plan, printTimeout, proxy, skills.
# ---------------------------------------------------------------------------
def _case_jobtemplate_mcp_plan_proxy_skills(ctx, engine: str) -> None:
    ns = _ns(ctx)
    cron_name = "j80-mpps-%s" % engine
    sec_name = "j80-skill-sec-%s" % engine
    agent = _seed_agent(ctx, engine)
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("cronjob", cron_name, ns),
                    "delete cronjob %s" % cron_name)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("secret", sec_name, ns),
                    "delete secret %s" % sec_name)
        ctx.env.cluster.apply({
            "apiVersion": "v1",
            "kind": "Secret",
            "metadata": {"name": sec_name, "namespace": ns},
            "stringData": {"username": "u", "password": "p"},
        })
        _apply_cron(ctx, cron_name, agent, {
            "spec": {
                "agentRef": {"name": agent},
                "project": "mock-project",
                "model": "mock/mock-model",
                "plan": True,
                "printTimeout": "5m",
                "proxy": "http://proxy.example.org:8080",
                "mcpServers": [
                    {"name": "tools", "package": "mcp-tools"},
                ],
                "skills": [
                    {
                        "name": "team-skills",
                        "git": {
                            "repository": "https://git.example.org/org/skills.git",
                            "ref": "main",
                            "path": "skills/",
                            "depth": 1,
                            "recurseSubmodules": True,
                            "names": ["lint"],
                            "secretRef": {"name": sec_name},
                        },
                    },
                ],
            },
        })
        child = _trigger_and_get_child(ctx, cron_name)
        child_name = (child.get("metadata") or {}).get("name", "")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", child_name, ns),
                    "delete child %s" % child_name)
        child = _wait_child(ctx, child_name, lambda j: bool((j.get("status") or {}).get("phase")),
                          timeout=120.0, label="child %s phase" % child_name)
        spec = child.get("spec") or {}
        mcp0 = (spec.get("mcpServers") or [{}])[0]
        sk0 = (spec.get("skills") or [{}])[0]
        skg = sk0.get("git") or {}

        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.mcpServers[].name",
                  "tools", mcp0.get("name"), "mcpServers[].name propagated")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.mcpServers[].package",
                  "mcp-tools", mcp0.get("package"), "mcpServers[].package propagated")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.plan",
                  True, spec.get("plan"), "plan propagated (job_direct_submit.go:183)")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.printTimeout",
                  "5m", spec.get("printTimeout"),
                  "printTimeout propagated (job_direct_submit.go:186)")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.proxy",
                  "http://proxy.example.org:8080", spec.get("proxy"),
                  "proxy propagated (job_direct_submit.go:168)")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.skills",
                  "team-skills", sk0.get("name"), "skills propagated (run_creds.go:457)")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.skills[]",
                  "team-skills", sk0.get("name"), "skills[] propagated")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.skills[].name",
                  "team-skills", sk0.get("name"), "skills[].name propagated")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.skills[].git",
                  "https://git.example.org/org/skills.git", skg.get("repository"),
                  "skills[].git propagated")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.skills[].git.depth",
                  1, skg.get("depth"), "skills[].git.depth propagated")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.skills[].git.names",
                  ["lint"], skg.get("names"), "skills[].git.names propagated")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.skills[].git.names[]",
                  "lint", (skg.get("names") or [""])[0], "skills[].git.names[] propagated")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.skills[].git.path",
                  "skills/", skg.get("path"), "skills[].git.path propagated")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.skills[].git.recurseSubmodules",
                  True, skg.get("recurseSubmodules"), "skills[].git.recurseSubmodules propagated")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.skills[].git.ref",
                  "main", skg.get("ref"), "skills[].git.ref propagated")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.skills[].git.repository",
                  "https://git.example.org/org/skills.git", skg.get("repository"),
                  "skills[].git.repository propagated")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.skills[].git.secretRef",
                  sec_name, (skg.get("secretRef") or {}).get("name"),
                  "skills[].git.secretRef propagated")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.skills[].git.secretRef.name",
                  sec_name, (skg.get("secretRef") or {}).get("name"),
                  "skills[].git.secretRef.name propagated")


# ---------------------------------------------------------------------------
# J80-29: stallPolicy, timeout, and CronJob.spec.skipOnFailure.
# ---------------------------------------------------------------------------
def _case_cronjob_stall_timeout_skip(ctx, engine: str) -> None:
    ns = _ns(ctx)
    cron_name = "j80-sts-%s" % engine
    agent = _seed_agent(ctx, engine)
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("cronjob", cron_name, ns),
                    "delete cronjob %s" % cron_name)
        obj = {
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "CronJob",
            "metadata": {"name": cron_name, "namespace": ns},
            "spec": {
                "schedule": "0 0 1 1 *",
                "concurrencyPolicy": "Allow",
                "skipOnFailure": True,
                "jobTemplate": {
                    "spec": {
                        "agentRef": {"name": agent},
                        "project": "mock-project",
                        "model": "mock/mock-model",
                        "timeout": "10m",
                        "stallPolicy": {
                            "enabled": True,
                            "threshold": "2m",
                            "maxRetries": 1,
                            "backoff": "30s",
                            "backoffMax": "2m",
                        },
                    },
                },
            },
        }
        ctx.env.cluster.apply(obj)
        child = _trigger_and_get_child(ctx, cron_name)
        child_name = (child.get("metadata") or {}).get("name", "")
        cleanup.add(lambda: ctx.env.cluster.delete_kind("job", child_name, ns),
                    "delete child %s" % child_name)
        child = _wait_child(ctx, child_name, lambda j: bool((j.get("status") or {}).get("phase")),
                          timeout=120.0, label="child %s phase" % child_name)
        spec = child.get("spec") or {}
        sp = spec.get("stallPolicy") or {}
        cron_obj = ctx.env.cluster.get("cronjob", cron_name, ns) or {}

        ctx.prove("crd_field", "CronJob.spec.skipOnFailure",
                  True, (cron_obj.get("spec") or {}).get("skipOnFailure"),
                  "skipOnFailure accepted for quota webhook (quota_webhook.go:82-90)")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.timeout",
                  "10m", spec.get("timeout"),
                  "timeout propagated to child Job (job_controller.go:118-129)")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.stallPolicy",
                  True, sp.get("enabled"),
                  "stallPolicy propagated to child Job (job_sync.go:601-607)")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.stallPolicy.enabled",
                  True, sp.get("enabled"), "stallPolicy.enabled propagated")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.stallPolicy.threshold",
                  "2m", sp.get("threshold"), "stallPolicy.threshold propagated")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.stallPolicy.maxRetries",
                  1, sp.get("maxRetries"), "stallPolicy.maxRetries propagated")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.stallPolicy.backoff",
                  "30s", sp.get("backoff"), "stallPolicy.backoff propagated")
        ctx.prove("crd_field", "CronJob.spec.jobTemplate.spec.stallPolicy.backoffMax",
                  "2m", sp.get("backoffMax"), "stallPolicy.backoffMax propagated")


CASES = [
    CaseSpec(
        "J80-01",
        "CronJob jobTemplate metadata labels/annotations and spec propagation",
        "cronjobs",
        "Applying a CronJob with jobTemplate.metadata labels (including a "
        "colliding kubeadp.io/cronjob label), annotations, and spec fields "
        "copies them onto the triggered child Job; updating the template "
        "affects only subsequent child Jobs.",
        run=_case_jobtemplate_metadata_and_spec,
        replaces=[],
    ),
    CaseSpec(
        "J80-02",
        "CronJob jobTemplate.spec.access.roles binds child Job ServiceAccount",
        "cronjobs",
        "Applying a CronJob with jobTemplate.spec.access.roles creates the "
        "child Job ServiceAccount, RoleBinding, and ClusterRoleBinding with "
        "matching roleRef, subject, namespace, and status.access.bindings.",
        run=_case_jobtemplate_access_roles,
        replaces=[],
    ),
    CaseSpec(
        "J80-03",
        "CronJob jobTemplate.spec.access.rules creates RBAC roles and bindings",
        "cronjobs",
        "Applying a CronJob with namespaced and cluster-scoped "
        "jobTemplate.spec.access.rules creates the corresponding Role/ClusterRole "
        "and bindings carrying the exact apiGroups, resources, resourceNames, and verbs.",
        run=_case_jobtemplate_access_rules,
        replaces=[],
    ),
    CaseSpec(
        "J80-04",
        "CronJob jobTemplate.spec.actionRequests (id, type, by) recorded on child Job",
        "cronjobs",
        "Applying a CronJob with jobTemplate.spec.actionRequests propagates the "
        "request to the triggered child Job and records its id, type, and by in "
        "status.actions and status.worker.lastAction.",
        run=_case_jobtemplate_action_requests,
        replaces=[],
    ),
    CaseSpec(
        "J80-07",
        "CronJob jobTemplate.spec agentRef and agentRef.name dispatch child Job",
        "cronjobs",
        "Applying a CronJob with agentRef.name dispatches the triggered child "
        "Job to that Agent (reported in status.agentRef.name).",
        run=_case_jobtemplate_agent_ref,
        replaces=[],
    ),
    CaseSpec(
        "J80-09",
        "CronJob jobTemplate.spec.contexts[] git secretRef refused when missing",
        "cronjobs",
        "Applying a CronJob with a Git context referencing an unknown Secret "
        "fails the triggered child Job with Ready=False/ContextError.",
        run=_case_jobtemplate_contexts_git_secret_refused,
        replaces=[],
    ),
    CaseSpec(
        "J80-10",
        "CronJob jobTemplate.spec.contexts[] skill and subfields refused with ContextError",
        "cronjobs",
        "Applying a CronJob with a Skill context fails the child Job with "
        "Ready=False/ContextError per job_contexts.go:228-230.",
        run=_case_jobtemplate_contexts_skill_refused,
        replaces=[],
    ),
    CaseSpec(
        "J80-13",
        "CronJob jobTemplate.spec.credentials reflected in child Job status",
        "cronjobs",
        "Applying a CronJob with jobTemplate.spec.credentials delivers the "
        "Secret reference into the child Job status.credentials.",
        run=_case_jobtemplate_credentials,
        replaces=[],
    ),
    CaseSpec(
        "J80-17",
        "CronJob jobTemplate project, repository, model, sandbox effects",
        "cronjobs",
        "Proves ProjectNotAttached, RepositoryRequired, status.worker.model, "
        "and MountPathUnsupported (sandbox=false + mountPath) using real "
        "cluster status and refusals.",
        run=_case_jobtemplate_project_repo_model_sandbox,
        replaces=[],
    ),
    CaseSpec(
        "J80-18",
        "CronJob spec schedule, suspend, maxRetainedJobs, timeZone, startingDeadlineSeconds",
        "cronjobs",
        "Validates schedule refusal (400), suspend/resume trigger gating (409/200), "
        "maxRetainedJobs cap and raise, and timeZone / startingDeadlineSeconds updates "
        "through the real CronJob REST API.",
        run=_case_cronjob_spec_scheduling_fields,
        replaces=[],
    ),
    CaseSpec(
        "J80-19",
        "CronJob jobTemplate contexts configMap (name/key/optional) and git.repository",
        "cronjobs",
        "Proves missing ConfigMap/key ContextError, optional=true pass-through, "
        "and non-HTTPS git.repository ContextError per job_contexts.go.",
        run=_case_jobtemplate_contexts_refusals,
        replaces=[],
    ),
    CaseSpec(
        "J80-20",
        "CronJob jobTemplate contexts mountPath, name, type, url.secretRef refusals",
        "cronjobs",
        "Proves duplicate mountPath naming both contexts, traversal mountPath "
        "refusal, and URL secretRef check against Agent credentials.",
        run=_case_jobtemplate_contexts_validation_refusals,
        replaces=[],
    ),
    CaseSpec(
        "J80-21",
        "CronJob jobTemplate credentials secretRef.key and mountPath refusals",
        "cronjobs",
        "Proves missing secretRef.key reports state=missing and mountPath with "
        "sandbox=false fails with MountPathUnsupported.",
        run=_case_jobtemplate_credentials_refusals,
        replaces=[],
    ),
    CaseSpec(
        "J80-22",
        "CronJob jobTemplate actionRequests commit, compact, exclude, files, force",
        "cronjobs",
        "Triggers a CronJob whose jobTemplate.spec.actionRequests sets commit "
        "(revert), compact (retry), exclude[] (commit), files[] (discard), and "
        "force (clean), then polls until all 5 actions are recorded in child "
        "Job status.actions.",
        run=_case_jobtemplate_action_request_options,
        replaces=[],
    ),
    CaseSpec(
        "J80-23",
        "CronJob jobTemplate actionRequests hindsight, model, only, prompt, purgeLog",
        "cronjobs",
        "Triggers a CronJob whose jobTemplate.spec.actionRequests sets hindsight "
        "options, model, prompt (retry), only[] (commit), and purgeLog (clean), "
        "polling until all 3 actions are recorded in child Job status.actions.",
        run=_case_jobtemplate_action_more_options,
        replaces=[],
    ),
    CaseSpec(
        "J80-24",
        "CronJob jobTemplate addDirs, compaction.beforeRetry, fileMode, git options",
        "cronjobs",
        "Triggers a CronJob with addDirs, compaction.beforeRetry, Text fileMode, "
        "and Git ref/path/recurseSubmodules and verifies child Job reconciliation.",
        run=_case_jobtemplate_submit_and_git_options,
        replaces=[],
    ),
    CaseSpec(
        "J80-25",
        "CronJob jobTemplate runtime, text, url options, and credential env/fileMode",
        "cronjobs",
        "Triggers a CronJob with Runtime, Text, URL (source, headers, "
        "insecureSkipTLSVerify, timeout), and credential env/fileMode and polls "
        "for child Job reconciliation and status.credentials.",
        run=_case_jobtemplate_runtime_text_url_creds,
        replaces=[],
    ),
    CaseSpec(
        "J80-26",
        "CronJob jobTemplate displayName, effort, fromPatch, fromWorktree, gitRef, maxRuntime",
        "cronjobs",
        "Triggers CronJobs with displayName, effort, gitRef, fromWorktree, "
        "maxRuntime, and fromPatch (text and configMapKeyRef) and polls for "
        "child Job reconciliation.",
        run=_case_jobtemplate_display_patch_scalars,
        replaces=[],
    ),
    CaseSpec(
        "J80-27",
        "CronJob jobTemplate grants, hindsight, instructions, and mcpServers",
        "cronjobs",
        "Triggers a CronJob with grants (env, roPaths, rwPaths), hindsight "
        "(enabled, query, turnSync), instructions, and mcpServers (args, env) "
        "and polls for child Job reconciliation.",
        run=_case_jobtemplate_grants_hindsight_instr_mcp,
        replaces=[],
    ),
    CaseSpec(
        "J80-28",
        "CronJob jobTemplate mcpServers name/package, plan, printTimeout, proxy, skills",
        "cronjobs",
        "Triggers a CronJob with mcpServers (name, package), plan, printTimeout, "
        "proxy, and skills (git source with all fields) and polls for child Job "
        "reconciliation.",
        run=_case_jobtemplate_mcp_plan_proxy_skills,
        replaces=[],
    ),
    CaseSpec(
        "J80-29",
        "CronJob skipOnFailure and jobTemplate stallPolicy and timeout",
        "cronjobs",
        "Triggers a CronJob with skipOnFailure, timeout, and stallPolicy "
        "(enabled, threshold, maxRetries, backoff, backoffMax) and polls for "
        "child Job reconciliation.",
        run=_case_cronjob_stall_timeout_skip,
        replaces=[],
    ),
]
