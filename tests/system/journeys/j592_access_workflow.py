"""Journey J592: the access workflow -- what a run asked for, and when it is gone.

A run that asks for Kubernetes access goes through one workflow in the
controller: the run's own ServiceAccount, the bindings for the roles it named,
the Role the controller creates for the rights it asked for, and the token of
that account, with its lifetime. This journey proves every object the workflow
creates (the RoleBindings, the owned Roles, the run ServiceAccount), the owner
attribution on them, the token annotations on the Job, and the conditions --
and proves that at the end of the run the bindings are revoked and the token
is removed.

The operator of the deployment decides what may be granted
(controller.access.grantableRoles, controller.access.grantAny). On the test
cluster the operator only allows the grantable role "view" and refuses own
access rules (grantAny=false), so:

- the granted path names the grantable ClusterRole "view" (namespaced): the
  run starts, the binding is granted, and the run's project additionally
  receives the use-right on exactly that project as an owned Role;
- the refusal path asks for an own rule: the run fails fast, and every place
  that shows the refusal (the Succeeded condition, the AccessGranted
  condition, the recorded binding) carries the exact reason of the
  deployment's policy; no RBAC object is left behind;
- when the deployment sets controller.access.grantAny=true (the orchestrator
  then sets KUBEADP_ACCESS_GRANT_ANY), the same own rule is granted through
  the Role the controller creates for it.

Real-only: the offline product has no controller to grant or refuse, so the
offline path records one honest marker.
"""

from __future__ import annotations

import os
import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from lib.wait import poll_until  # noqa: E402


RFC3339 = r"^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d+)?Z$"
MANAGED_BY = "app.kubernetes.io/managed-by"
OWNER_KIND = "kubeadp.io/access-owner-kind"
OWNER_UID = "kubeadp.io/access-owner-uid"
OWNER_NAME = "kubeadp.io/access-owner-name"
OWNER_NS = "kubeadp.io/access-owner-namespace"
AR_PREFIX = "kubeadp-ar-"  # the RoleBinding of an access role
AL_PREFIX = "kubeadp-al-"  # the RoleBinding of an owned role
AO_PREFIX = "kubeadp-ao-"  # the Role created for an own rule / the project
SA_PREFIX = "kubeadp-job-"  # the ServiceAccount of a run
TOKEN_KEYS = ("kubeadp.io/access-token-issued-at", "kubeadp.io/access-token-expires-at",
              "kubeadp.io/access-token-boot-id", "kubeadp.io/access-token-k8s-issued-at",
              "kubeadp.io/access-token-k8s-state")


def _refused_rule_reason(verbs, resources, ns):
    """The reason the deployment's policy gives for a refused own rule."""
    what = ", ".join(verbs) + " " + ", ".join(resources) + " in namespace " + ns
    return ("own access rule (" + what + ") is not grantable by the operator; to grant it, create a Role in "
            "that namespace or a ClusterRole with that rule, allow the role in controller.access.grantableRoles "
            "(\"" + ns + "/<name>\" for a Role, or its plain name for a ClusterRole) and name it in access.roles "
            "of the run; as a second way set controller.access.grantAny: true in the Helm values (it makes the "
            "operator as powerful as a cluster administrator)")


def _grant_any() -> bool:
    return os.environ.get("KUBEADP_ACCESS_GRANT_ANY", "").strip().lower() in ("1", "true")


def _cond(job, ctype):
    for c in (job.get("status") or {}).get("conditions") or []:
        if (c or {}).get("type") == ctype:
            return c
    return {}


def _bindings(job):
    return ((job.get("status") or {}).get("access") or {}).get("bindings") or []


def _agent_boot_id(ctx, agent, ns):
    # The worker reports its boot id a few seconds after the Agent is
    # Ready, so wait for it instead of reading it once.
    def _boot():
        agent = ctx.env.cluster.get("agent", agent, ns) or {}
        return (((agent.get("status") or {}).get("worker") or {}).get("bootId")) or ""

    return poll_until(_boot, timeout=120.0, interval=2.0,
                      desc="the worker boot id of %s" % agent)


def _run_role_binding(ctx, jname, ns):
    """The kubeadp-ar- RoleBinding of the run's ServiceAccount (None when gone)."""
    for rb in ctx.env.cluster.list("rolebinding", ns):
        name = ((rb.get("metadata") or {}).get("name")) or ""
        if not name.startswith(AR_PREFIX):
            continue
        subjects = [(s or {}).get("name") or "" for s in rb.get("subjects") or []]
        if SA_PREFIX + jname in subjects:
            return rb
    return None


def _owned_role(ctx, ns, rules):
    """The kubeadp-ao- Role carrying one of the given rules (None when gone)."""
    for role in ctx.env.cluster.list("role", ns):
        if not (((role.get("metadata") or {}).get("name")) or "").startswith(AO_PREFIX):
            continue
        for r in role.get("rules") or []:
            for want in rules:
                if all((r or {}).get(k) == v for k, v in want.items()):
                    return role
    return None


def _managed_leftovers(ctx, ns):
    """RBAC objects the controller manages that may remain in the namespace."""
    roles = [((r.get("metadata") or {}).get("name")) or ""
             for r in ctx.env.cluster.list("role", ns)]
    rbs = [((r.get("metadata") or {}).get("name")) or ""
           for r in ctx.env.cluster.list("rolebinding", ns)]
    return ([n for n in roles if n.startswith(AO_PREFIX)],
            [n for n in rbs if n.startswith(AR_PREFIX) or n.startswith(AL_PREFIX)])


def _phase(ctx, jname, ns):
    job = ctx.env.cluster.get("job", jname, ns) or {}
    return (job.get("status") or {}).get("phase") or ""


def run_access_workflow(ctx, engine):
    if ctx.env.mode != "real":
        # Self-proof stub mode fails here (required); the offline run passes
        # with this honest marker.
        ctx.assert_eq("access-workflow.real-only", ctx.env.mode, "fake")
        return
    env = ctx.env
    ns = env.namespace
    proj = "j592-proj-" + engine
    agent = "j592-agent-" + engine
    jgranted, jrefused, jgrantany = ("j592-granted-" + engine,
                                     "j592-refused-" + engine,
                                     "j592-grantany-" + engine)
    env.cluster.create_project(proj, ns, {"displayName": "J592",
                                          "description": "the access workflow"})
    try:
        env.cluster.create_agent(agent, ns, {
            "engine": engine, "workspaceDir": "/workspace",
            "projects": [{"name": proj}],
        })
        boot_id = _agent_boot_id(ctx, agent, ns)
        assert boot_id, "the agent must report its worker boot id before a run"

        # -- Phase A: the granted path -----------------------------------------
        # The deployment allows the grantable role "view" (grantAny=false), so
        # the run names it as a namespaced ClusterRole.
        job = env.cluster.create_job(
            jgranted, ns,
            {"agentRef": {"name": agent}, "project": proj, "model": "mock-model-a",
             "description": "RUN: sleep 60",
             "access": {"roles": [{"kind": "ClusterRole", "name": "view", "namespace": ns}]}},
            "noop", engine, "granted access", max_runtime=240, wait_terminal=False)
        jname = job["metadata"]["name"]

        def _running_with_token():
            j = env.cluster.get("job", jname, ns) or {}
            if (j.get("status") or {}).get("phase") != "Running":
                return None
            ann = (j.get("metadata") or {}).get("annotations") or {}
            return j if ann.get("kubeadp.io/access-token-issued-at") else None

        poll_until(_running_with_token, timeout=180.0, interval=2.0,
                   desc="granted job running with its token recorded")
        job = env.cluster.get("job", jname, ns)
        ann = (job.get("metadata") or {}).get("annotations") or {}

        ctx.prove("crd", "job.status.access.serviceAccountName",
                  ((job.get("status") or {}).get("access") or {}).get("serviceAccountName"),
                  SA_PREFIX + jname, "the run uses its own ServiceAccount")
        env.cluster.get("serviceaccount", SA_PREFIX + jname, ns)  # it exists
        ctx.prove("crd", "job.status.access.bindings",
                  [{"kind": "ClusterRole", "name": "view", "namespace": ns, "state": "granted"}],
                  _bindings(job), "the one asked role, granted")
        ctx.prove_condition("job", "AccessGranted", "True", "Granted", _cond(job, "AccessGranted"))
        ctx.prove_condition("job", "AccessToken", "True", "Issued", _cond(job, "AccessToken"))
        ctx.prove_pattern("kubeadp_io", "kubeadp.io/access-token-issued-at",
                          ann.get("kubeadp.io/access-token-issued-at", ""), RFC3339)
        ctx.prove_pattern("kubeadp_io", "kubeadp.io/access-token-expires-at",
                          ann.get("kubeadp.io/access-token-expires-at", ""), RFC3339)
        ctx.prove("kubeadp_io", "kubeadp.io/access-token-boot-id",
                  ann.get("kubeadp.io/access-token-boot-id", ""), boot_id,
                  "the token's boot id is the agent's worker boot id")
        ctx.prove_pattern("kubeadp_io", "kubeadp.io/access-token-k8s-issued-at",
                          ann.get("kubeadp.io/access-token-k8s-issued-at", ""), RFC3339)
        ctx.prove("kubeadp_io", "kubeadp.io/access-token-k8s-state",
                  ann.get("kubeadp.io/access-token-k8s-state", ""), "granted")

        rb = _run_role_binding(ctx, jname, ns)
        assert rb is not None, "the controller creates the role binding for the run's ServiceAccount"
        rmeta = rb.get("metadata") or {}
        ctx.prove("kubeadp_io", OWNER_KIND, (rmeta.get("labels") or {}).get(OWNER_KIND), "job",
                  "the binding names the owner kind")
        ctx.prove("kubeadp_io", OWNER_UID, (rmeta.get("labels") or {}).get(OWNER_UID),
                  (job.get("metadata") or {}).get("uid"), "the binding names the owner uid")
        ctx.prove("kubeadp_io", OWNER_NAME, (rmeta.get("annotations") or {}).get(OWNER_NAME), jname)
        ctx.prove("kubeadp_io", OWNER_NS, (rmeta.get("annotations") or {}).get(OWNER_NS), ns)
        ctx.assert_eq("access.rolebinding.roleRef", (rb.get("roleRef") or {}).get("name"), "view")
        ctx.assert_eq("access.rolebinding.managed", (rmeta.get("labels") or {}).get(MANAGED_BY),
                      "kubeadp-operator")

        # The run named a project: it also receives the use-right on exactly
        # that project, as an owned Role.
        proj_role = _owned_role(ctx, ns, [{"apiGroups": ["kubeadp.io"], "resources": ["projects"],
                                           "resourceNames": [proj], "verbs": ["use"]}])
        assert proj_role is not None, "a run with a project receives the use-right on exactly that project"
        ctx.prove("crd", "access.project-use.role.rules", proj_role.get("rules"),
                  [{"apiGroups": ["kubeadp.io"], "resources": ["projects"],
                    "resourceNames": [proj], "verbs": ["use"]}],
                  "the owned Role grants use on exactly this project")

        # The run ends: the bindings are revoked, the token is removed.
        poll_until(lambda: _phase(ctx, jname, ns) == "Completed",
                   timeout=300.0, interval=3.0, desc="granted job completes")
        job = env.cluster.get("job", jname, ns)
        ctx.assert_eq("access.revoke.binding-gone", _run_role_binding(ctx, jname, ns), None,
                      "the role binding is removed when the run ends")
        ann = (job.get("metadata") or {}).get("annotations") or {}
        for key in TOKEN_KEYS:
            ctx.assert_not_in("access.revoke." + key, key, ann)
        ctx.prove_condition("job", "AccessToken", "False", "Revoked", _cond(job, "AccessToken"))
        ctx.prove_condition("job", "AccessGranted", "False", "AccessRevoked",
                            _cond(job, "AccessGranted"))

        # -- Phase B: the refusal path ------------------------------------------
        # The deployment does not grant own rules (grantAny=false): the run
        # fails fast, and the exact reason of the deployment's policy is shown
        # in every place the refusal is visible.
        reason = _refused_rule_reason(["get", "list"], ["configmaps"], ns)
        job = env.cluster.create_job(
            jrefused, ns,
            {"agentRef": {"name": agent}, "project": proj, "model": "mock-model-a",
             "description": "RUN: sleep 60",
             "access": {"rules": [{"apiGroups": [""], "namespace": ns, "resources": ["configmaps"],
                                   "verbs": ["get", "list"]}]},
             },
            "noop", engine, "refused access", max_runtime=240, wait_terminal=True)
        jname_b = job["metadata"]["name"]
        ctx.assert_eq("refused.phase", (job.get("status") or {}).get("phase"), "Failed",
                      "a refused job fails and never runs")
        cond_succeeded = _cond(job, "Succeeded")
        ctx.prove_condition("job", "Succeeded", "False", "AccessRefused", cond_succeeded)
        ctx.assert_eq("refused.succeeded.message", cond_succeeded.get("message"), reason,
                      "the failure message is the refusal reason of the policy")
        cond_access = _cond(job, "AccessGranted")
        ctx.prove_condition("job", "AccessGranted", "False", "AccessRefused", cond_access)
        ctx.assert_eq("refused.access.message", cond_access.get("message"), reason)
        bindings = _bindings(job)
        ctx.assert_eq("refused.bindings.shape",
                      [(b.get("kind"), b.get("state")) for b in bindings],
                      [("Role", "refused")], "the refused own rule is recorded as one refused binding")
        ctx.prove("crd", "access.bindings[0].state", bindings[0].get("state"), "refused")
        ctx.prove("crd", "access.bindings[0].kind", bindings[0].get("kind"), "Role")
        ctx.prove("crd", "access.bindings[0].reason", bindings[0].get("reason"), reason,
                  "the binding carries the exact policy reason")
        ctx.assert_true("refused.binding.owned-role-name",
                        (bindings[0].get("name") or "").startswith(AO_PREFIX),
                        "the binding names the owned Role the rule would need")
        left_roles, left_rbs = _managed_leftovers(ctx, ns)
        ctx.assert_eq("refused.leftovers.roles", left_roles, [])
        ctx.assert_eq("refused.leftovers.rolebindings", left_rbs, [])
        ann = (job.get("metadata") or {}).get("annotations") or {}
        ctx.assert_not_in("refused.no-token", "kubeadp.io/access-token-issued-at", ann)

        # -- Phase C: the grantAny deployment -----------------------------------
        # Only when the operator sets controller.access.grantAny=true (the
        # orchestrator marks it with KUBEADP_ACCESS_GRANT_ANY): the same own
        # rule is granted through the Role the controller creates for it.
        if _grant_any():
            job = env.cluster.create_job(
                jgrantany, ns,
                {"agentRef": {"name": agent}, "project": proj, "model": "mock-model-a",
                 "description": "RUN: sleep 30",
                 "access": {"rules": [{"apiGroups": [""], "namespace": ns,
                                       "resources": ["configmaps"], "verbs": ["get", "list"]}]},
                 },
                "noop", engine, "grantAny access", max_runtime=240, wait_terminal=False)
            jname_c = job["metadata"]["name"]

            def _running_granted():
                j = env.cluster.get("job", jname_c, ns) or {}
                if (j.get("status") or {}).get("phase") != "Running":
                    return None
                return j if any(b.get("state") == "granted" for b in _bindings(j)) else None

            poll_until(_running_granted, timeout=180.0, interval=2.0,
                       desc="grantAny job running with the own rule granted")
            job = env.cluster.get("job", jname_c, ns)
            ctx.prove_condition("job", "AccessGranted", "True", "Granted",
                                _cond(job, "AccessGranted"))
            ctx.prove("crd", "grantany.bindings",
                      [(b.get("state"), b.get("kind")) for b in _bindings(job)],
                      [("granted", "Role")], "the own rule is granted")
            role = _owned_role(ctx, ns, [{"apiGroups": [""], "resources": ["configmaps"],
                                          "verbs": ["get", "list"]}])
            assert role is not None, "grantAny: the controller creates the Role for the own rule"
            ctx.prove("crd", "grantany.owned-role.rules", role.get("rules"),
                      [{"apiGroups": [""], "resources": ["configmaps"], "verbs": ["get", "list"]}])
            poll_until(lambda: _phase(ctx, jname_c, ns) == "Completed",
                       timeout=300.0, interval=3.0, desc="grantAny job completes")
            left_roles, left_rbs = _managed_leftovers(ctx, ns)
            ctx.assert_eq("grantany.leftovers.roles", left_roles, [],
                          "the owned Role is revoked when the run ends")
            ctx.assert_eq("grantany.leftovers.rolebindings", left_rbs, [])
    finally:
        for j in (jgranted, jrefused, jgrantany):
            env.cluster.delete_kind("job", j, ns)
        env.cluster.delete_agent(agent, ns)
        env.cluster.delete_kind("project", proj, ns)


CASES = [
    CaseSpec(case_id="J592-01",
             title="the access workflow: the grant owner, the token lifecycle, the refusal",
             journey="J592",
             description="a run with the grantable role view starts with its own ServiceAccount, the "
                         "granted binding with the owner attribution, the token annotations and the "
                         "project use-right Role, and ends with the bindings revoked and the token "
                         "removed; a run with an own rule the operator refuses fails with the exact "
                         "policy reason and leaves no RBAC behind; with grantAny the own rule is "
                         "granted through the owned Role",
             run=run_access_workflow),
]
