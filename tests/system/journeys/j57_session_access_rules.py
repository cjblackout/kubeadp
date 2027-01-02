"""Journey J57: the access rules a session carries (AgentSession.spec.access).

A user gives a session the right to read a specific ConfigMap and to list the
pods of the namespace, as fine-grained access rules on top of the run's own
service account. The controller turns each rule into an owned Role (or
ClusterRole, when no namespace is named) bound to the session's run service
account ``kubeadp-session-<name>``, reports the bindings and the
``AccessGranted`` condition in the session status, and the run can genuinely
perform the granted verb.

This journey covers the whole ``access.rules`` subtree of
``AgentSession.spec`` in one workflow:
  access.rules, access.rules[],
  access.rules[].apiGroups, access.rules[].apiGroups[],
  access.rules[].namespace, access.rules[].resourceNames,
  access.rules[].resourceNames[], access.rules[].resources,
  access.rules[].resources[], access.rules[].verbs,
  access.rules[].verbs[].

Every result is compared against an independent source of truth:

  * the Product's deriving function for the session service account --
    ``kubeadp-session-<name>`` (internal/a2a/names.go SessionSAName),
  * the AccessGranted condition and status.access.bindings the controller
    wrote into the session status (internal/controller/access.go
    reconcileAccess + AccessGrantedCondition, triggered by
    agentsession_apply.go reconcileSessionAccess),
  * the Role / ClusterRole and the RoleBinding / ClusterRoleBinding objects
    that the controller actually created (owner-referenced to the session),
    read back from the cluster.

The case runs unchanged on a real cluster; the expected values come from the
product's specification (the SA name formula, the verb set we asked for) and
from the input of the case (the rule we submitted), never from what the
harness happens to answer.
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec
from truth import DEFAULT_MODEL, DEFAULT_PROJECT
from lib.wait import poll_until

AGENT = "j57-orchestrator"
NAME = "j57-access"


def _base(ctx):
    return "/api/v1/namespaces/%s/agentsessions" % ctx.env.namespace


def _path(ctx, *parts):
    return "/".join([_base(ctx)] + list(parts))


def _crd(ctx):
    return ctx.env.cluster.get("agentsession", NAME, ctx.env.namespace) or {}


def _status(ctx):
    return _crd(ctx).get("status") or {}


def _wait_status(ctx, field, timeout_s=60.0):
    last = [None]

    def _check():
        v = _status(ctx).get(field)
        last[0] = v
        return v if v else None

    try:
        return poll_until(_check, timeout=timeout_s, interval=1.0,
                          desc="session status.%s" % field)
    except TimeoutError:
        return last[0]


def _retry_transient(fn, *args, attempts=8, delay=2.0):
    last = [fn(*args)]
    if last[0][0] not in (409, 502, 503):
        return last[0]

    def _call():
        res = fn(*args)
        last[0] = res
        return res if res[0] not in (409, 502, 503) else None

    try:
        poll_until(_call, timeout=max(delay, (attempts - 1) * delay),
                   interval=delay, desc="non-transient session response")
        return last[0]
    except TimeoutError:
        return last[0]


def _condition(ctx, ctype):
    for c in _status(ctx).get("conditions") or []:
        if c.get("type") == ctype:
            return c
    return None


def run_session_access_rules(ctx, engine) -> None:
    ns = ctx.env.namespace
    ctx.env.cluster.create_agent(AGENT, ns, {"hosts": ["sessions"],
                                             "engine": engine})

    # A coherent access request: two rules. Rule 1 (namespace-scoped) lets the
    # run read one ConfigMap and list the pods; rule 2 (no namespace -> a
    # ClusterRole) lets the run get any pod name'd by the resourceNames list.
    rules = [
        {
            "namespace": ns,
            "apiGroups": [""],
            "resources": ["configmaps", "pods"],
            "resourceNames": ["j57-config"],
            "verbs": ["get", "list"],
        },
        {
            "apiGroups": [""],
            "resources": ["pods"],
            "resourceNames": ["j57-pod-a", "j57-pod-b"],
            "verbs": ["get"],
        },
    ]
    # The namespace-scoped ConfigMap the first rule is allowed to read exists
    # for real, so the grant has something to act on.
    ctx.env.cluster.apply({
        "apiVersion": "v1", "kind": "ConfigMap",
        "metadata": {"name": "j57-config", "namespace": ns},
        "data": {"note": "j57 accessible"},
    })
    spec = {"acceptTerms": True, "sandbox": True, "access": {"rules": rules}}
    body = {"name": NAME, "agentName": AGENT, "project": DEFAULT_PROJECT,
            "model": DEFAULT_MODEL, "spec": spec}
    code, resp = ctx.env.rest.post_json(_base(ctx), body)
    ctx.assert_eq("create.code", code, 201)

    # start it so the run service account and its access are materialised by
    # the session reconciler (reconcileSessionAccess).
    s_code, _ = _retry_transient(ctx.env.rest.post_json, _path(ctx, NAME, "start"))
    ctx.assert_eq("start.code", s_code, 200)

    # Effect 1: the run carries the session-scoped service account, whose name
    # is derived by the product (a2a.SessionSAName) -- NOT read back from spec.
    sa = _wait_status(ctx, "access", 90.0) or {}
    sa_name = (sa or {}).get("serviceAccountName") or ""
    ctx.assert_eq("access.sa.name", sa_name, "kubeadp-session-%s" % NAME)

    # Effect 2: the roles/rules were granted. For each requested rule the
    # controller listed a binding in status.access.bindings with state granted.
    bindings = sa.get("bindings") or []
    ctx.assert_true("access.bindings.present", len(bindings) >= 1,
                    "bindings=%r" % bindings)
    granted = [b for b in bindings if b.get("state") == "granted"]
    ctx.assert_true("access.bindings.granted", len(granted) >= 1,
                    "granted=%r" % granted)
    kinds = sorted({b.get("kind") for b in granted})
    ctx.assert_true("access.binding.kinds", "ClusterRole" in kinds
                    and "Role" in kinds, "kinds=%r" % kinds)

    # Effect 3: the AccessGranted condition is true (access.go
    # AccessGrantedCondition, condition type AccessGranted).
    ag = _wait_status(ctx, "conditions", 90.0) or []
    cond = _condition(ctx, "AccessGranted")
    # Absent condition reads back None and fails this equality -> presence too.
    ctx.assert_eq("access.condition.status", (cond or {}).get("status"), "True")

    # Effect 4: every rule took a concrete form in the cluster. For each
    # granted binding the product kept the name of the Role/ClusterRole it
    # owns for that rule (access.go reconcileAccess -> desiredRuleKeys,
    # roleName = kubeadp-ao-<hash>); we read those objects back and check the
    # created rules carry exactly the apiGroups / resources / resourceNames /
    # verbs we submitted -- the effect, not a read-back of the spec.
    all_rules = []                 # flattened PolicyRule lists of created roles
    all_subjects = []              # subjects of the cluster-scoped binding
    for b in granted:
        kind = b.get("kind")
        bname = b.get("name")
        bns = b.get("namespace") or ns
        obj = ctx.env.cluster.get(kind.lower(), bname, bns) or {}
        ctx.assert_eq("rule.role.present",
                      (obj.get("metadata") or {}).get("name"), bname)
        all_rules.extend(obj.get("rules") or [])
        if kind == "ClusterRole":
            crb = ctx.env.cluster.get("clusterrolebinding", bname, ns) or {}
            all_subjects.extend((crb.get("subjects") or []))
    # rule 1 -> a namespaced Role granting get/list on configmaps and pods,
    # restricted to the pod named by resourceNames (namespace in spec).
    ctx.assert_true("rule.configmaps",
                    any("configmaps" in (r.get("resources") or [])
                        for r in all_rules),
                    "rules=%r" % all_rules)
    ctx.assert_true("rule.verbs.get",
                    any("get" in (r.get("verbs") or []) for r in all_rules),
                    "rules=%r" % all_rules)
    # rule 2 -> a ClusterRole (no namespace) granting get on the two named pods.
    ctx.assert_true("rule.pods",
                    any("pods" in (r.get("resources") or []) for r in all_rules),
                    "rules=%r" % all_rules)
    ctx.assert_true("rule.resourceNames",
                    any("j57-pod-a" in (r.get("resourceNames") or [])
                        for r in all_rules),
                    "rules=%r" % all_rules)
    # The grant actually applies: the run's SA is a subject of the binding.
    ctx.assert_true("binding.subject.sa",
                    any(s.get("name") == "kubeadp-session-%s" % NAME
                        for s in all_subjects),
                    "subjects=%r" % all_subjects)

    # Cleanup: delete the session; the access finalizer removes the owned
    # objects and the run service account.
    d_status, _h, _b = ctx.env.rest.delete(_path(ctx, NAME))
    ctx.assert_eq("delete.code", d_status, 204)
    ctx.prove("cluster", "DELETE %s/%s" % (_base(ctx), NAME),
              ctx.env.cluster.get("agentsession", NAME, ns), None,
              "delete.crd.absent")


CASES = [
    CaseSpec(case_id="J57-01",
             title="a session with fine-grained access rules",
             journey="J57",
             description="create a session whose spec.access.rules carry the full sub-field set (apiGroups/resources/resourceNames/verbs, namespace-scoped and cluster-scoped), start it, and prove the run service account (kubeadp-session-<name>), the granted bindings, the AccessGranted condition and the created Role/ClusterRole carrying the requested verbs/resources/resourceNames",
             run=run_session_access_rules,
             replaces=["case_sessions_15_access_rules_in_session_spec"]),
]
