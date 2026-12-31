"""J68 - the pairs of one run, started by an agent through the mesh.

The plan (runner/plan.py) draws the still-open dimension value pairs
into slots; this case walks its slice as the sequence of changes an
agent makes when it starts runs on a neighbour through the A2A mesh:
the team, the project and the two agents are created once, the mesh
policy admits the sender's jobs:start, and every step changes the
settings the run will inherit (the merge-patch an operator issues on
the target agent and the project) before the sender starts the next
run with its mesh token. The run's stored settings are asserted with
prove_run, which marks the pairs the run carried.

Every step is a real cluster call; the stored object is checked before
anything is waited for, so the case fails fast where the product did
not store what it accepted. Settings whose effect another workflow owns
(package installs, repository syncs, provider-backed quota) are left
to that workflow: the slice skips them. The job settings a mesh start
cannot name (the route builds the run from the agent, the project and
the model, job_handler.go:321) stay with the agent and project."""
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
                   desc="j68 job %s terminal" % name)
    except TimeoutError:
        ctx.fail("j68.job.%s.terminal" % name,
                 "phase=%r" % _phase(ctx, name, ns))
        return False
    ctx.assert_in("j68.job.%s.phase" % name, _phase(ctx, name, ns),
                  ("Completed", "Failed", "Stopped"))
    return True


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


def run_mesh_pairs(ctx, engine):
    import plan as plan_mod
    model = plan_mod.model()
    ns = ctx.env.namespace
    cluster = ctx.env.cluster
    slots = _usable((ctx.plan or [{}])[2::48])
    team = "sys-j68-team-%s" % engine
    proj = "sys-j68-p-%s" % engine
    sender = "sys-j68-from-%s" % engine
    target = "sys-j68-to-%s" % engine
    with CleanupStack() as cleanup:
        # LIFO: the team goes last, after its member agents are gone.
        cleanup.add(lambda: cluster.delete_kind("team", team, ns),
                    "delete team " + team)
        cleanup.add(lambda: cluster.delete_agent(sender, ns),
                    "delete agent " + sender)
        cleanup.add(lambda: cluster.delete_agent(target, ns),
                    "delete agent " + target)
        cleanup.add(lambda: cluster.delete_project(proj, ns),
                    "delete project " + proj)
        cleanup.add(lambda: cluster.delete_kind(
            "a2apolicy", "sys-j68-mesh-%s" % engine, ns),
            "delete the mesh policy")

        cluster.create_project(proj, ns, {"displayName": "j68 mesh pairs"})
        stored_p = (cluster.get("project", proj, ns) or {}).get("spec") or {}
        ctx.assert_eq("j68.project.stored", stored_p.get("displayName", ""),
                      "j68 mesh pairs",
                      detail="the project did not store its displayName")
        for name in (sender, target):
            cluster.create_agent(
                name, ns, {"engine": slots[0].get("engine", engine),
                           "projects": [{"name": proj}],
                           "teamRef": {"name": team},
                           "workspaceDir": "/workspace"})
        stored_a = (cluster.get("agent", target, ns) or {}).get("spec") or {}
        eng = stored_a.get("engine", "")
        ctx.assert_eq("j68.agent.stored", eng,
                      slots[0].get("engine", engine),
                      detail="the agent did not store its engine")

        # The sender presents its projected mesh token; it appears when
        # the sender's pod runs (the controller mounts it at start,
        # server_builder.go:761).
        tokens: list = []

        def _token():
            try:
                tok = (cluster.exec_in_pod(
                    "%s-server-0" % sender, ns,
                    ["cat", "/var/run/secrets/kubeadp/mesh/token"])
                    or "").strip()
            except Exception:
                return ""
            tokens[:] = [tok]
            return bool(tok)

        try:
            poll_until(_token, timeout=240.0, interval=5.0,
                       desc="j68 mesh token of %s" % sender)
        except TimeoutError:
            ctx.fail("j68.mesh.token",
                     "the sender agent published no mesh token within 240s")
            return
        token = tokens[0]
        ctx.assert_regex("j68.mesh.token",
                         r"eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+\.[A-Za-z0-9_-]+",
                         token)

        # The mesh policy admits the sender's jobs:start on the target.
        cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1", "kind": "A2APolicy",
            "metadata": {"name": "sys-j68-mesh-%s" % engine, "namespace": ns},
            "spec": {"rules": [{"name": "j68-jobs-start",
                                "effect": "Allow",
                                "from": {"principalKind": "agent",
                                         "agent": sender},
                                "to": {"principalKind": "agent",
                                       "agent": target},
                                "actions": ["jobs:start"]}]}})
        stored_r = ((cluster.get("a2apolicy", "sys-j68-mesh-%s" % engine, ns)
                     or {}).get("spec") or {}).get("rules") or []
        ctx.assert_eq("j68.policy.stored",
                      sorted(r.get("name", "") for r in stored_r),
                      ["j68-jobs-start"],
                      detail="the policy did not store its rule")

        # The drawn slots, walked in the order a user applies them: the
        # settings the run will inherit change, then the sender starts
        # the run on the target through the mesh.
        for k, slot in enumerate(slots):
            tag = "s%d" % k
            apatch = model.spec_patch("Agent", dict(slot))
            apatch.pop("engine", None)
            tpl = "sys-j68-t-%s" % engine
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
                path = "/api/v1/namespaces/%s/agents/%s" % (ns, target)
                code, _h, pbody = ctx.env.rest.request(
                    "PATCH", path, {"spec": apatch})
                ctx.assert_eq("j68.agent.%s.patch" % tag, code, 200,
                              detail="PATCH /agents answered %r" % (pbody,))
                stored = (cluster.get("agent", target, ns) or {})
                for key in sorted(apatch):
                    ctx.assert_eq(
                        "j68.agent.%s.changed.%s" % (tag, key),
                        json.dumps((stored.get("spec") or {}).get(key)),
                        json.dumps(apatch[key]))
            ppatch = model.spec_patch("Project", dict(slot))
            if ppatch:
                path = "/api/v1/namespaces/%s/projects/%s" % (ns, proj)
                code, _h, pbody = ctx.env.rest.request(
                    "PATCH", path, {"spec": ppatch})
                ctx.assert_eq("j68.project.%s.patch" % tag, code, 200,
                              detail="PATCH /projects answered %r" % (pbody,))
                stored = (cluster.get("project", proj, ns) or {})
                for key in sorted(ppatch):
                    ctx.assert_eq(
                        "j68.project.%s.changed.%s" % (tag, key),
                        json.dumps((stored.get("spec") or {}).get(key)),
                        json.dumps(ppatch[key]))
            code, _h, body = ctx.env.rest.request(
                "POST", "/api/v1/namespaces/%s/jobs" % ns,
                {"agentRef": {"name": target}, "project": proj,
                 "model": _MODEL, "description": "j68 mesh run %d" % k},
                headers={"Authorization": "Bearer %s" % token})
            ctx.assert_eq("j68.mesh.%s.start" % tag, code, 201,
                          detail="the mesh start answered %r" % (body,))
            job = ((json.loads(body.decode()) or {})
                   .get("metadata", {}).get("name", ""))
            ctx.assert_regex("j68.mesh.%s.job" % tag,
                             r"[a-z0-9]([a-z0-9-]*[a-z0-9])?", job)
            cleanup.add(lambda j=job: cluster.delete_job(j, ns),
                        "delete job " + job)
            # The settings a mesh start cannot name are changed on the
            # run itself; the stored run carries them next to its
            # caller (the run principal stays the sender agent).
            jpatch = model.spec_patch("Job", slot)
            if jpatch:
                jpath = "/api/v1/namespaces/%s/jobs/%s" % (ns, job)
                jcode, _h, jbody = ctx.env.rest.request(
                    "PATCH", jpath, {"spec": jpatch})
                ctx.assert_eq("j68.job.%s.patch" % tag, jcode, 200,
                              detail="PATCH /jobs answered %r" % (jbody,))
            if slot.get("suspend") == "true":
                def _queued():
                    return _phase(ctx, job, ns) == "Queued"
                try:
                    poll_until(_queued, timeout=180.0, interval=2.0,
                               desc="j68 job %s queued" % job)
                except TimeoutError:
                    ctx.fail("j68.job.%s.queued" % job,
                             "phase=%r (the suspended agent did not hold "
                             "the run)" % _phase(ctx, job, ns))
                    return
                ctx.assert_eq("j68.job.%s.queued" % tag,
                              _phase(ctx, job, ns), "Queued")
            elif not _wait_terminal(ctx, job, ns):
                return
            ctx.surfaces.set_context(caller="agent-message",
                                     caller_role="admin")
            ctx.prove_run({"kind": "job", "name": job},
                          {"caller": "agent-message", "engine": eng,
                           "caller-role": "admin"})
            ctx.surfaces.set_context(caller="rest", caller_role="admin")


CASES = [
    CaseSpec("J68-02",
             "an agent walks the drawn setting pairs through the mesh",
             "J68",
             "the runs an agent starts on a neighbour through the A2A mesh "
             "carry the settings the run inherited, asserted from the "
             "stored objects; the mesh token authenticates the sender and "
             "the policy admits its jobs:start",
             run_mesh_pairs,
             engines=("opencode",)),
]
