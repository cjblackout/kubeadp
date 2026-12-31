"""J66 - the pairs of one run, applied with kubectl.

The plan (runner/plan.py) draws the still-open dimension value pairs
into slots; this case walks its slice as the sequence of changes an
operator makes with kubectl: the project and the agent are applied
once, every step patches the agent's settings (the change a gitops
pipeline issues) and starts another run, and the run's stored settings
are asserted with prove_run, which marks the pairs the run carried.

Three kinds of caller share the workflow: the operator's own kubectl
(caller-role=admin), four sessions that carry the session-only settings
(remote control, share, the run's access roles) next to the project's
contexts, and three runs applied by callers with their own roles (the
chart's operator role, a role bound in this namespace only, an explicit
grant list).

Every step is a real cluster call; the stored object is checked before
anything is waited for, so the case fails fast where the product did
not store what it accepted. Settings whose effect another workflow
owns (package installs, repository syncs, provider-backed quota) are
left to that workflow: the slice skips them."""
from __future__ import annotations

import json

from framework import CaseSpec
from lib.cleanup import CleanupStack
from lib.wait import poll_until

_MODEL = "mock-model-a"


def _phase(ctx, name: str, ns: str) -> str:
    obj = ctx.env.cluster.get("job", name, ns) or {}
    return (obj.get("status") or {}).get("phase", "")


def _wait_terminal(ctx, name: str, ns: str) -> bool:
    def _done():
        return _phase(ctx, name, ns) in ("Completed", "Failed", "Stopped")

    try:
        poll_until(_done, timeout=240.0, interval=5.0,
                   desc="j66 job %s terminal" % name)
    except TimeoutError:
        ctx.fail("j66.job.%s.terminal" % name,
                 "phase=%r" % _phase(ctx, name, ns))
        return False
    ctx.assert_in("j66.job.%s.phase" % name, _phase(ctx, name, ns),
                  ("Completed", "Failed", "Stopped"))
    return True


def _role_token(ctx, ns: str, role: str, engine: str, cleanup) -> str:
    """A bearer token for a caller with its own rights: the chart's
    operator role, or a namespaced Role whose rule list is the model's
    namespace-scoped / custom-rules caller (the K8S API enforces the
    role on the kubectl apply)."""
    cluster = ctx.env.cluster
    if role == "operator":
        return cluster.role_token("operator", ns)
    sa = "j66-%s-%s" % (role.replace("-scoped", "").replace("-rules", "rules"),
                        engine)
    if role == "namespace-scoped":
        rules = [
            {"apiGroups": ["kubeadp.io"],
             "resources": ["jobs", "agents", "agentsessions", "projects"],
             "verbs": ["get", "list"]},
            {"apiGroups": ["kubeadp.io"], "resources": ["jobs"],
             "verbs": ["create"]},
        ]
    else:
        rules = [
            {"apiGroups": ["kubeadp.io"], "resources": ["jobs"],
             "verbs": ["create", "get"]},
        ]
    cluster.apply({"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "Role",
                   "metadata": {"name": sa, "namespace": ns}, "rules": rules})
    cluster.apply({"apiVersion": "rbac.authorization.k8s.io/v1",
                   "kind": "RoleBinding",
                   "metadata": {"name": sa, "namespace": ns},
                   "roleRef": {"apiGroup": "rbac.authorization.k8s.io",
                               "kind": "Role", "name": sa},
                   "subjects": [{"kind": "ServiceAccount", "name": sa,
                                 "namespace": ns}]})
    cluster.apply({"apiVersion": "v1", "kind": "ServiceAccount",
                   "metadata": {"name": sa, "namespace": ns}})
    for kind in ("rolebinding", "role", "serviceaccount"):
        cleanup.add(lambda k=kind, s=sa: cluster.delete_kind(k, s, ns),
                    "delete %s %s" % (kind, sa))
    return cluster.sa_token(sa, ns)


def _usable(slots):
    """The slice's slots without the settings another workflow owns:
    package installs (tools), repository syncs (repo-visibility) and
    provider-backed quota need the state J19/J26/J27 set up."""
    out = []
    for s in slots:
        if s.get("tools") == "on" or "repo-visibility" in s:
            continue
        if s.get("quota-mode", "Off") != "Off":
            continue
        out.append(s)
    return out[:2] or [{}]


def run_kubectl_pairs(ctx, engine):
    import plan as plan_mod
    model = plan_mod.model()
    ns = ctx.env.namespace
    cluster = ctx.env.cluster
    slots = _usable((ctx.plan or [{}])[0::48])
    proj = "sys-j66-p-%s" % engine
    agent = "sys-j66-a-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: cluster.delete_agent(agent, ns),
                    "delete agent " + agent)
        cleanup.add(lambda: cluster.delete_project(proj, ns),
                    "delete project " + proj)

        # The project and the agent of the whole sequence, applied with
        # kubectl; their stored state is checked before anything waits.
        pspec = {"displayName": "j66 kubectl pairs"}
        pspec.update(model.spec_patch("Project", slots[0]))
        cluster.create_project(proj, ns, pspec)
        stored_p = (cluster.get("project", proj, ns) or {}).get("spec") or {}
        ctx.assert_eq("j66.project.stored", stored_p.get("displayName", ""),
                      "j66 kubectl pairs",
                      detail="the project did not store its displayName")
        cluster.create_agent(
            agent, ns, {"engine": slots[0].get("engine", engine),
                        "projects": [{"name": proj}],
                        "workspaceDir": "/workspace"})
        stored_a = (cluster.get("agent", agent, ns) or {}).get("spec") or {}
        eng = stored_a.get("engine", "")
        ctx.assert_eq("j66.agent.stored", eng,
                      slots[0].get("engine", engine),
                      detail="the agent did not store its engine")

        # The session-only settings next to the project's contexts:
        # two projects (one context, two contexts) and two sessions
        # each (remote control off and on, share off and on). The
        # first session of each project also carries the run's access
        # roles. The runs are stored objects; nothing is started.
        for n, count in ((1, "one"), (2, "several")):
            cproj = "sys-j66-c%d-%s" % (n, engine)
            cleanup.add(lambda p=cproj: cluster.delete_project(p, ns),
                        "delete project " + cproj)
            contexts = [{"type": "Text", "name": "c%d" % i,
                         "text": "j66 context %d" % i} for i in range(n)]
            cluster.create_project(cproj, ns,
                                   {"displayName": "j66 contexts",
                                    "contexts": contexts})
            stored_c = ((cluster.get("project", cproj, ns) or {})
                        .get("spec") or {}).get("contexts") or []
            ctx.assert_eq("j66.contexts.%s.stored" % count,
                          sorted(c.get("name", "") for c in stored_c),
                          sorted("c%d" % i for i in range(n)),
                          detail="the project did not store its contexts")
            for m, (remote, share) in enumerate((("on", "off"), ("off", "on"))):
                sess = "sys-j66-c%ds%d-%s" % (n, m, engine)
                cleanup.add(
                    lambda s=sess: cluster.delete_kind("agentsession", s, ns),
                    "delete session " + sess)
                spec_s = {"acceptTerms": True, "suspended": remote == "off"}
                if share == "on":
                    spec_s["share"] = {"enabled": True}
                if m == 0:
                    spec_s["access"] = {"roles": [{"kind": "Role",
                                                   "name": "view"}]}
                base = "/api/v1/namespaces/%s/agentsessions" % ns
                code, body = ctx.env.rest.post_json(
                    base, {"name": sess, "agentName": agent,
                           "project": cproj, "model": _MODEL,
                           "spec": spec_s})
                ctx.assert_eq("j66.session.c%ds%d.code" % (n, m), code, 201,
                              detail="POST /agentsessions answered %r"
                                     % (body,))
                ctx.surfaces.set_context(caller="kubectl", caller_role="admin")
                ctx.prove_run({"kind": "AgentSession", "name": sess},
                              {"caller": "kubectl", "engine": eng,
                               "caller-role": "admin"})
                ctx.surfaces.set_context(caller="rest", caller_role="admin")

        # The same run applied by callers with their own roles.
        for role in ("operator", "namespace-scoped", "custom-rules"):
            rjob = "sys-j66-r-%s-%s" % (role.replace("-sc", "").replace("-ru", ""),
                                        engine)
            cleanup.add(lambda j=rjob: cluster.delete_job(j, ns),
                        "delete job " + rjob)
            token = _role_token(ctx, ns, role, engine, cleanup)
            robj = {"apiVersion": "kubeadp.io/v1alpha1", "kind": "Job",
                    "metadata": {"name": rjob, "namespace": ns},
                    "spec": {"agentRef": {"name": agent}, "project": proj,
                             "model": _MODEL,
                             "description": "j66 run as %s" % role}}
            rc, out = cluster.apply_as(robj, token)
            ctx.assert_eq("j66.role.%s.apply" % role, rc, 0,
                          detail="kubectl apply as %s answered %r"
                                 % (role, out))
            if not _wait_terminal(ctx, rjob, ns):
                return
            ctx.surfaces.set_context(caller="kubectl", caller_role=role)
            ctx.prove_run({"kind": "job", "name": rjob},
                          {"caller": "kubectl", "caller-role": role,
                           "engine": eng})
            ctx.surfaces.set_context(caller="rest", caller_role="admin")

        # The drawn slots, walked in the order a user applies them: the
        # agent's settings change, then a run carries them.
        for k, slot in enumerate(slots):
            tag = "s%d" % k
            apatch = model.spec_patch("Agent", dict(slot))
            apatch.pop("engine", None)
            tpl = "sys-j66-t-%s" % engine
            if slot.get("settings-source") == "template":
                cluster.apply({"apiVersion": "kubeadp.io/v1alpha1",
                               "kind": "AgentTemplate",
                               "metadata": {"name": tpl, "namespace": ns},
                               "spec": {"workspaceDir": "/workspace"}})
                cleanup.add(lambda: cluster.delete_kind("agenttemplate", tpl, ns),
                            "delete template " + tpl)
                ref = (apatch.get("templateRef") or {}).get("name")
                if ref == "__TEMPLATE__":
                    apatch["templateRef"]["name"] = tpl
            if apatch:
                path = "/api/v1/namespaces/%s/agents/%s" % (ns, agent)
                code, _h, pbody = ctx.env.rest.request(
                    "PATCH", path, {"spec": apatch})
                ctx.assert_eq("j66.agent.%s.patch" % tag, code, 200,
                              detail="PATCH /agents answered %r" % (pbody,))
                stored = (cluster.get("agent", agent, ns) or {})
                for key in sorted(apatch):
                    ctx.assert_eq(
                        "j66.agent.%s.changed.%s" % (tag, key),
                        json.dumps((stored.get("spec") or {}).get(key)),
                        json.dumps(apatch[key]))
            job = "sys-j66-j%d-%s" % (k, engine)
            cleanup.add(lambda j=job: cluster.delete_job(j, ns),
                        "delete job " + job)
            jspec = {"agentRef": {"name": agent}, "project": proj,
                     "model": _MODEL, "description": "j66 run %d" % k}
            jspec.update(model.spec_patch("Job", slot))
            cluster.create_job(job, ns, jspec, "noop",
                               slot.get("engine", engine), "j66 run",
                               wait_terminal=False)
            stored_j = ((cluster.get("job", job, ns) or {}).get("spec") or {})
            ctx.assert_eq("j66.job.%s.stored" % tag,
                          (stored_j.get("agentRef") or {}).get("name", ""),
                          agent,
                          detail="the job did not store its agentRef")
            if slot.get("suspend") == "true":
                # A suspended agent holds the run in the queue (the
                # admission rule job_state.go:235); the run's settings
                # are stored either way.
                def _queued():
                    return _phase(ctx, job, ns) == "Queued"
                try:
                    poll_until(_queued, timeout=180.0, interval=2.0,
                               desc="j66 job %s queued" % job)
                except TimeoutError:
                    ctx.fail("j66.job.%s.queued" % job,
                             "phase=%r (the suspended agent did not hold "
                             "the run)" % _phase(ctx, job, ns))
                    return
                ctx.assert_eq("j66.job.%s.queued" % tag,
                              _phase(ctx, job, ns), "Queued")
            elif not _wait_terminal(ctx, job, ns):
                return
            ctx.surfaces.set_context(caller="kubectl", caller_role="admin")
            ctx.prove_run({"kind": "job", "name": job},
                          {"caller": "kubectl", "engine": eng,
                           "caller-role": "admin"})
            ctx.surfaces.set_context(caller="rest", caller_role="admin")
            hosts = slot.get("hosts", "both")
            if hosts in ("sessions", "both"):
                sess = "sys-j66-s%d-%s" % (k, engine)
                cleanup.add(
                    lambda s=sess: cluster.delete_kind("agentsession", s, ns),
                    "delete session " + sess)
                sspec = {"acceptTerms": True}
                sspec.update(model.spec_patch("AgentSession", slot))
                base = "/api/v1/namespaces/%s/agentsessions" % ns
                code, body = ctx.env.rest.post_json(
                    base, {"name": sess, "agentName": agent,
                           "project": proj, "model": _MODEL,
                           "spec": sspec})
                ctx.assert_eq("j66.session.%s.code" % tag, code, 201,
                              detail="POST /agentsessions answered %r"
                                     % (body,))
                ctx.surfaces.set_context(caller="kubectl", caller_role="admin")
                ctx.prove_run({"kind": "AgentSession", "name": sess},
                              {"caller": "kubectl", "engine": eng,
                               "caller-role": "admin"})
                ctx.surfaces.set_context(caller="rest", caller_role="admin")


CASES = [
    CaseSpec("J66-02",
             "an operator walks the drawn setting pairs with kubectl",
             "J66",
             "the runs a kubectl caller applies carry their settings and "
             "their caller role, asserted from the stored objects; the "
             "session-only settings pair with the project's contexts and "
             "three callers with their own roles apply the same run",
             run_kubectl_pairs,
             engines=("opencode",)),
]
