"""J67 - the pairs of one run, started with kubeadp-cli.

The plan (runner/plan.py) draws the still-open dimension value pairs
into slots; this case walks its slice as the sequence of changes an
operator makes from the command line of the agent image: the project
and the agent are created once, every step changes the agent's settings
(the merge-patch the operator issues between two runs) and starts the
next run with kubeadp-cli, and the run's stored settings are asserted
with prove_run, which marks the pairs the run carried.

Three kinds of caller share the workflow: the operator's own token
(caller-role=admin), one session created with the CLI whose access
roles are granted afterwards (the change a user makes on an existing
session), and three runs started by callers with their own roles (the
chart's operator role, a role bound in this namespace only, an explicit
grant list) - the CLI authenticates with their token.

Every step is a real cluster call; the stored object is checked before
anything is waited for, so the case fails fast where the product did
not store what it accepted. Settings whose effect another workflow owns
(package installs, repository syncs, provider-backed quota) are left
to that workflow: the slice skips them."""
from __future__ import annotations

import json
import os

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
                   desc="j67 job %s terminal" % name)
    except TimeoutError:
        ctx.fail("j67.job.%s.terminal" % name,
                 "phase=%r" % _phase(ctx, name, ns))
        return False
    ctx.assert_in("j67.job.%s.phase" % name, _phase(ctx, name, ns),
                  ("Completed", "Failed", "Stopped"))
    return True


def _job_names(ctx, ns: str) -> set:
    return {(j.get("metadata") or {}).get("name", "")
            for j in ctx.env.cluster.list("job", ns)}


def _job_agent(ctx, name: str, ns: str) -> str:
    obj = ctx.env.cluster.get("job", name, ns) or {}
    return ((obj.get("spec") or {}).get("agentRef") or {}).get("name", "")


def _cli_env(token: str = "") -> dict:
    env = dict(os.environ)
    env.setdefault("KUBEADP_SERVER", os.environ.get("KUBEADP_API_BASE", ""))
    env["KUBEADP_TOKEN"] = token or os.environ.get("KUBEADP_API_TOKEN", "")
    return env


def _role_token(ctx, ns: str, role: str, engine: str, cleanup) -> str:
    """A bearer token for a caller with its own rights: the chart's
    operator role, or a namespaced Role whose rule list is the model's
    namespace-scoped / custom-rules caller (the server authorizes the
    CLI's token with it)."""
    cluster = ctx.env.cluster
    if role == "operator":
        return cluster.role_token("operator", ns)
    sa = "j67-%s-%s" % (role.replace("-scoped", "").replace("-rules", "rules"),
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


def _cli_start(ctx, engine, ns, proj, agent, argv, env, tag, cleanup):
    """One run started with the CLI: the new job of the agent is found
    by name, waited out and returned."""
    before = set(_job_names(ctx, ns))
    ctx.prove_cli("kubeadp-cli", argv, agent, code=0, env=env)
    found: list = []

    def _started():
        fresh = [n for n in set(_job_names(ctx, ns)) - before
                 if _job_agent(ctx, n, ns) == agent]
        found[:] = fresh
        return bool(fresh)

    try:
        poll_until(_started, timeout=60.0, interval=2.0,
                   desc="j67 cli job %s appears" % tag)
    except TimeoutError:
        ctx.fail("j67.cli.%s.appeared" % tag,
                 "no new job of %s within 60s" % agent)
        return ""
    job = found[0]
    cleanup.add(lambda j=job: ctx.env.cluster.delete_job(j, ns),
                "delete job " + job)
    return job


def run_cli_pairs(ctx, engine):
    import plan as plan_mod
    model = plan_mod.model()
    ns = ctx.env.namespace
    cluster = ctx.env.cluster
    slots = _usable((ctx.plan or [{}])[1::48])
    proj = "sys-j67-p-%s" % engine
    agent = "sys-j67-a-%s" % engine
    env = _cli_env()
    with CleanupStack() as cleanup:
        cleanup.add(lambda: cluster.delete_agent(agent, ns),
                    "delete agent " + agent)
        cleanup.add(lambda: cluster.delete_project(proj, ns),
                    "delete project " + proj)

        cluster.create_project(proj, ns, {"displayName": "j67 cli pairs"})
        stored_p = (cluster.get("project", proj, ns) or {}).get("spec") or {}
        ctx.assert_eq("j67.project.stored", stored_p.get("displayName", ""),
                      "j67 cli pairs",
                      detail="the project did not store its displayName")
        cluster.create_agent(
            agent, ns, {"engine": slots[0].get("engine", engine),
                        "projects": [{"name": proj}],
                        "workspaceDir": "/workspace"})
        stored_a = (cluster.get("agent", agent, ns) or {}).get("spec") or {}
        eng = stored_a.get("engine", "")
        ctx.assert_eq("j67.agent.stored", eng,
                      slots[0].get("engine", engine),
                      detail="the agent did not store its engine")

        # A session created with the CLI; the access roles are granted
        # afterwards - the change a user makes on an existing session.
        sess = "sys-j67-s-%s" % engine
        cleanup.add(lambda s=sess: cluster.delete_kind("agentsession", s, ns),
                    "delete session " + sess)
        ctx.prove_cli("kubeadp-cli",
                      ["session", "apply", sess, "--project", proj,
                       "--agent", agent, "--model", _MODEL],
                      sess, code=0, env=env)
        stored_s = (cluster.get("agentsession", sess, ns) or {}).get("spec") or {}
        ctx.assert_eq("j67.session.stored", stored_s.get("project", ""), proj,
                      detail="the session did not store its project")
        path = "/api/v1/namespaces/%s/agentsessions/%s" % (ns, sess)
        code, _h, pbody = ctx.env.rest.request(
            "PATCH", path,
            {"spec": {"access": {"roles": [{"kind": "Role",
                                            "name": "view"}]}}})
        ctx.assert_eq("j67.session.access.patch", code, 200,
                      detail="PATCH /agentsessions answered %r" % (pbody,))
        granted = ((cluster.get("agentsession", sess, ns) or {})
                   .get("spec") or {}).get("access") or {}
        ctx.assert_eq("j67.session.access.stored",
                      ((granted.get("roles") or [{}])[0].get("name", "")),
                      "view",
                      detail="the session did not store its access roles")
        ctx.surfaces.set_context(caller="kubeadp-cli", caller_role="admin")
        ctx.prove_run({"kind": "AgentSession", "name": sess},
                      {"caller": "kubeadp-cli", "engine": eng,
                       "caller-role": "admin", "access-of-run": "with"})
        ctx.surfaces.set_context(caller="rest", caller_role="admin")

        # The same run started by callers with their own roles; the CLI
        # authenticates with their token.
        for role in ("operator", "namespace-scoped", "custom-rules"):
            rjob = _cli_start(
                ctx, engine, ns, proj, agent,
                ["job", "start", proj, "j67 run as %s" % role,
                 "--agent", agent, "--model", _MODEL],
                _cli_env(_role_token(ctx, ns, role, engine, cleanup)),
                "role-" + role, cleanup)
            if not rjob or not _wait_terminal(ctx, rjob, ns):
                return
            ctx.surfaces.set_context(caller="kubeadp-cli", caller_role=role)
            ctx.prove_run({"kind": "job", "name": rjob},
                          {"caller": "kubeadp-cli", "caller-role": role,
                           "engine": eng})
            ctx.surfaces.set_context(caller="rest", caller_role="admin")

        # The drawn slots, walked in the order a user applies them: the
        # agent's settings change, then a CLI run carries them (the
        # flags the CLI has name the run's own settings).
        for k, slot in enumerate(slots):
            tag = "s%d" % k
            apatch = model.spec_patch("Agent", dict(slot))
            apatch.pop("engine", None)
            tpl = "sys-j67-t-%s" % engine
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
                ctx.assert_eq("j67.agent.%s.patch" % tag, code, 200,
                              detail="PATCH /agents answered %r" % (pbody,))
                stored = (cluster.get("agent", agent, ns) or {})
                for key in sorted(apatch):
                    ctx.assert_eq(
                        "j67.agent.%s.changed.%s" % (tag, key),
                        json.dumps((stored.get("spec") or {}).get(key)),
                        json.dumps(apatch[key]))
            argv = ["job", "start", proj, "j67 run %d" % k,
                    "--agent", agent, "--model", _MODEL]
            if slot.get("sandbox") == "on":
                argv.append("--sandbox")
            if slot.get("memory") in ("on", "off"):
                argv += ["--hindsight", slot["memory"]]
            job = _cli_start(ctx, engine, ns, proj, agent, argv, env,
                             tag, cleanup)
            if not job:
                return
            # The settings the CLI cannot name are changed on the run
            # itself (the merge-patch the operator issues after the
            # start); the stored run carries them next to its caller.
            jpatch = model.spec_patch("Job", slot)
            if jpatch:
                jpath = "/api/v1/namespaces/%s/jobs/%s" % (ns, job)
                jcode, _h, jbody = ctx.env.rest.request(
                    "PATCH", jpath, {"spec": jpatch})
                ctx.assert_eq("j67.job.%s.patch" % tag, jcode, 200,
                              detail="PATCH /jobs answered %r" % (jbody,))
            if slot.get("suspend") == "true":
                def _queued():
                    return _phase(ctx, job, ns) == "Queued"
                try:
                    poll_until(_queued, timeout=180.0, interval=2.0,
                               desc="j67 job %s queued" % job)
                except TimeoutError:
                    ctx.fail("j67.job.%s.queued" % job,
                             "phase=%r (the suspended agent did not hold "
                             "the run)" % _phase(ctx, job, ns))
                    return
                ctx.assert_eq("j67.job.%s.queued" % tag,
                              _phase(ctx, job, ns), "Queued")
            elif not _wait_terminal(ctx, job, ns):
                return
            ctx.surfaces.set_context(caller="kubeadp-cli", caller_role="admin")
            ctx.prove_run({"kind": "job", "name": job},
                          {"caller": "kubeadp-cli", "engine": eng,
                           "caller-role": "admin"})
            ctx.surfaces.set_context(caller="rest", caller_role="admin")
            hosts = slot.get("hosts", "both")
            if hosts in ("sessions", "both"):
                ssess = "sys-j67-s%d-%s" % (k, engine)
                cleanup.add(
                    lambda s=ssess: cluster.delete_kind("agentsession", s, ns),
                    "delete session " + ssess)
                sspec = {"acceptTerms": True}
                sspec.update(model.spec_patch("AgentSession", slot))
                base = "/api/v1/namespaces/%s/agentsessions" % ns
                code, body = ctx.env.rest.post_json(
                    base, {"name": ssess, "agentName": agent,
                           "project": proj, "model": _MODEL,
                           "spec": sspec})
                ctx.assert_eq("j67.session.%s.code" % tag, code, 201,
                              detail="POST /agentsessions answered %r"
                                     % (body,))
                ctx.surfaces.set_context(caller="kubeadp-cli",
                                         caller_role="admin")
                ctx.prove_run({"kind": "AgentSession", "name": ssess},
                              {"caller": "kubeadp-cli", "engine": eng,
                               "caller-role": "admin"})
                ctx.surfaces.set_context(caller="rest", caller_role="admin")


CASES = [
    CaseSpec("J67-01",
             "an operator walks the drawn setting pairs with kubeadp-cli",
             "J67",
             "the runs a kubeadp-cli caller starts carry their settings and "
             "their caller role, asserted from the stored objects; the "
             "CLI-created session takes its access roles afterwards and "
             "three callers with their own roles start the same run",
             run_cli_pairs,
             engines=("opencode",)),
]
