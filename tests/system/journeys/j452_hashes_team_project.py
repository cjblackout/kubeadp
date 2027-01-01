"""Journey J452: the hashes, labels and finalizers the controllers stamp.

The agent controller annotates the server pod template with
kubeadp.io/worker-config-hash, kubeadp.io/kubeadp-secret-hash,
kubeadp.io/repo-sync-hash and kubeadp.io/orchestrator-config-hash
(internal/controller/agent_controller.go:471-494); a changed worker
configuration re-renders the config and the hash follows. The team controller
labels the team's A2APolicy with kubeadp.io/managed and kubeadp.io/team and
gives the Team a kubeadp.io/team-members finalizer that blocks deletion while
member agents exist (internal/controller/team_controller.go:29,290-291). A
Project's external secrets carry the kubeadp.io/project label
(internal/controller/project_external.go:74).

Everything is polled; the finalizer is proven by the blocked deletion.
"""

from __future__ import annotations

from framework import CaseSpec
from lib.cleanup import CleanupStack
from lib.wait import poll_until

ENGINES = ["opencode"]
_BASE = "kubeadp.io/"
_WAIT = 60.0


def _cond(obj, ctype):
    for c in ((obj.get("status") or {}).get("conditions") or []):
        if c.get("type") == ctype:
            return c
    return {}


def _wait_agent_ready(ctx, cluster, agent, ns, timeout=240.0):
    last = [{}]

    def _ready():
        obj = cluster.get("agent", agent, ns) or {}
        last[0] = obj
        return obj if (obj.get("status") or {}).get("ready") is True else None

    try:
        return poll_until(_ready, timeout=timeout, interval=5.0,
                          desc="agent %s ready" % agent)
    except TimeoutError:
        return last[0]


def _template_annotations(ctx, name, ns):
    dep = ctx.env.cluster.get("deployment", "%s-server" % name, ns) or {}
    t = ((dep.get("spec") or {}).get("template") or {}).get("metadata") or {}
    return t.get("annotations") or {}


def run_config_hashes(ctx, engine):
    """The pod template carries the config hashes; a config change moves them."""
    ns = ctx.env.namespace
    proj = "sys-j452-p-%s" % engine
    agent = "sys-j452-a-%s" % engine
    cluster = ctx.env.cluster

    with CleanupStack() as cleanup:
        cleanup.add(lambda: cluster.delete_agent(agent, ns),
                    "delete agent " + agent)
        cleanup.add(lambda: cluster.delete_project(proj, ns),
                    "delete project " + proj)

        cluster.create_project(proj, ns, {"displayName": "j452 hashes"})
        stored_p = ((cluster.get("project", proj, ns) or {}).get("spec") or {})
        ctx.assert_eq("j452.project.stored", stored_p.get("displayName", ""),
                      "j452 hashes",
                      detail="the project did not store its displayName")
        cluster.create_agent(agent, ns, {"engine": engine,
                                         "projects": [{"name": proj}],
                                         "workspaceDir": "/workspace"})
        stored_a = ((cluster.get("agent", agent, ns) or {}).get("spec") or {})
        ctx.assert_eq("j452.agent.stored", stored_a.get("engine", ""), engine,
                      detail="the agent did not store its engine")
        obj = _wait_agent_ready(ctx, cluster, agent, ns)
        ctx.assert_eq("j452.agent.ready", (obj.get("status") or {}).get("ready"),
                      True, detail="the agent never became ready")

        anns = _template_annotations(ctx, agent, ns)
        for key in ("worker-config-hash", "kubeadp-secret-hash",
                    "orchestrator-config-hash"):
            ctx.assert_eq("j452.hash.%s.set" % key,
                          (anns.get(_BASE + key, "") != ""), True,
                          detail="the pod template carries no %s%s" % (_BASE, key))
            ctx.prove('kubeadp_io', _BASE + key,
                      anns.get(_BASE + key, "") != "", True,
                      label="j452.%s.present" % key)

        # A changed worker configuration re-renders the config: the hash moves.
        before = anns.get(_BASE + "worker-config-hash", "")
        code, _h, raw = ctx.env.rest.request(
            "PATCH", "/api/v1/namespaces/%s/agents/%s" % (ns, agent),
            {"spec": {"worker": {"maxRuntime": "45m"}}})
        ctx.assert_eq("j452.worker.patch", code, 200,
                      detail="the worker patch failed: %s" % str(raw)[-200:])

        after = before
        try:
            def _moved():
                nonlocal after
                after = _template_annotations(ctx, agent, ns).get(
                    _BASE + "worker-config-hash", "")
                return after if (after and after != before) else None
            poll_until(_moved, timeout=180.0, interval=5.0,
                       desc="worker-config-hash moved")
        except TimeoutError:
            after = _template_annotations(ctx, agent, ns).get(
                _BASE + "worker-config-hash", "")
        ctx.assert_eq("j452.worker-hash.changed", (after != "" and after != before),
                      True, detail="the hash stayed %r" % before)
        ctx.prove('kubeadp_io', _BASE + "worker-config-hash",
                  after not in ("", before), True,
                  label="j452.worker-config-hash.effect")


def run_team_policy(ctx, engine):
    """The team's policy carries its labels; the finalizer holds deletion."""
    ns = ctx.env.namespace
    team = "sys-j452-team-%s" % engine
    agent = "sys-j452-m-%s" % engine
    cluster = ctx.env.cluster

    with CleanupStack() as cleanup:
        cleanup.add(lambda: cluster.delete_agent(agent, ns),
                    "delete agent " + agent)

        cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "Team",
            "metadata": {"name": team, "namespace": ns},
            "spec": {"displayName": "j452 team", "a2a": {"enabled": True}},
        })
        stored_t = ((cluster.get("team", team, ns) or {}).get("spec") or {})
        ctx.assert_eq("j452.team.stored", stored_t.get("displayName", ""),
                      "j452 team",
                      detail="the team did not store its displayName")
        cluster.create_agent(agent, ns, {"engine": engine,
                                         "teamRef": {"name": team},
                                         "workspaceDir": "/workspace"})
        stored_a = ((cluster.get("agent", agent, ns) or {}).get("spec") or {})
        ctx.assert_eq("j452.member.stored", stored_a.get("engine", ""), engine,
                      detail="the member agent did not store its engine")

        # The policy the team controller writes carries the labels.
        policy = {}
        try:
            def _policy():
                nonlocal policy
                policy = cluster.get("a2apolicy", "team-%s" % team, ns) or {}
                return policy if policy else None
            poll_until(_policy, timeout=120.0, interval=2.0,
                       desc="team a2apolicy")
        except TimeoutError:
            policy = cluster.get("a2apolicy", "team-%s" % team, ns) or {}
        labels = (policy.get("metadata") or {}).get("labels") or {}
        ctx.assert_eq("j452.policy.exists", policy != {}, True,
                      detail="the team has no A2APolicy")
        ctx.assert_eq("j452.policy.managed", labels.get(_BASE + "managed", ""),
                      "true", detail="labels=%s" % str(labels)[-200:])
        ctx.assert_eq("j452.policy.team", labels.get(_BASE + "team", ""), team,
                      detail="labels=%s" % str(labels)[-200:])
        ctx.prove('kubeadp_io', _BASE + "managed",
                  labels.get(_BASE + "managed", ""), "true",
                  label="j452.managed.effect")
        ctx.prove('kubeadp_io', _BASE + "team",
                  labels.get(_BASE + "team", ""), team,
                  label="j452.team.effect")

        # The finalizer appears once the members are tracked.
        fin = []
        try:
            def _fin():
                nonlocal fin
                obj = cluster.get("team", team, ns) or {}
                fin = (obj.get("metadata") or {}).get("finalizers") or []
                return fin if (_BASE + "team-members") in fin else None
            poll_until(_fin, timeout=120.0, interval=2.0,
                       desc="team-members finalizer")
        except TimeoutError:
            fin = ((cluster.get("team", team, ns) or {}).get("metadata")
                   or {}).get("finalizers") or []
        ctx.assert_in("j452.finalizer.set", _BASE + "team-members", fin,
                      detail="finalizers=%s" % str(fin)[-200:])
        ctx.prove('kubeadp_io', _BASE + "team-members",
                  (_BASE + "team-members") in fin, True,
                  label="j452.team-members.effect")

        # The blocked deletion: the team survives while the member exists.
        ctx.env.rest.request("DELETE",
                             "/api/v1/namespaces/%s/teams/%s" % (ns, team))
        still = {}
        try:
            def _blocked():
                nonlocal still
                still = cluster.get("team", team, ns) or {}
                return None if still else still
            poll_until(_blocked, timeout=20.0, interval=2.0,
                       desc="team deletion held back")
        except TimeoutError:
            still = cluster.get("team", team, ns) or {}
        ctx.assert_eq("j452.delete.blocked", still != {}, True,
                      detail="the team vanished although the member exists")
        ctx.prove('kubeadp_io', _BASE + "team-members", still != {}, True,
                  label="j452.team-members.hold")

    # After the member is gone the team goes too.
    gone = {}
    try:
        def _gone():
            nonlocal gone
            gone = ctx.env.cluster.get("team", team, ns) or {}
            return gone if not gone else None
        poll_until(_gone, timeout=180.0, interval=3.0,
                   desc="team deleted after the member left")
    except TimeoutError:
        gone = ctx.env.cluster.get("team", team, ns) or {}
    ctx.assert_eq("j452.delete.released", gone, {},
                  detail="the team survived its member: %s" % str(gone)[-200:])


def run_project_secret_label(ctx, engine):
    """A project's external secrets carry the kubeadp.io/project label."""
    ns = ctx.env.namespace
    proj = "sys-j452-x-%s" % engine
    cluster = ctx.env.cluster

    with CleanupStack() as cleanup:
        cleanup.add(lambda: cluster.delete_project(proj, ns),
                    "delete project " + proj)
        cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1",
            "kind": "Project",
            "metadata": {"name": proj, "namespace": ns},
            "spec": {
                "displayName": "j452 external",
                "externalSecrets": [{
                    "name": "j452-entry",
                    "storeRef": {"name": "j452-store"},
                    "data": [{"key": "j452/key", "secretKey": "token"}],
                }],
            },
        })
        stored_p = ((cluster.get("project", proj, ns) or {}).get("spec") or {})
        ctx.assert_eq("j452.ext.project.stored",
                      stored_p.get("displayName", ""), "j452 external",
                      detail="the project did not store its displayName")

        entry = "sys-j452-x-%s-j452-entry" % engine
        found = {}
        try:
            def _secret():
                nonlocal found
                found = cluster.get("externalsecret", entry, ns) or {}
                return found if found else None
            poll_until(_secret, timeout=120.0, interval=3.0,
                       desc="project externalsecret")
        except TimeoutError:
            status = ((cluster.get("project", proj, ns) or {}).get("status")
                      or {})
            ctx.fail("j452.ext.secret (env: External Secrets Operator not installed)",
                     "the ExternalSecret never appeared; project status=%s"
                     % str(status)[-300:])
            return
        labels = (found.get("metadata") or {}).get("labels") or {}
        ctx.assert_eq("j452.ext.label", labels.get(_BASE + "project", ""), proj,
                      detail="labels=%s" % str(labels)[-200:])
        ctx.prove('kubeadp_io', _BASE + "project",
                  labels.get(_BASE + "project", ""), proj,
                  label="j452.project.effect")
        cleanup.add(lambda: cluster.delete_kind("externalsecret", entry, ns),
                    "delete externalsecret " + entry)


CASES = [
    CaseSpec("J452-01", "the config hashes follow the configuration",
             "annotations", "the pod template carries and moves the hashes",
             run=run_config_hashes),
    CaseSpec("J452-02", "the team policy and the finalizer that holds it",
             "annotations", "managed/team labels and the members finalizer",
             run=run_team_policy),
    CaseSpec("J452-03", "the project's external secrets wear its label",
             "annotations", "kubeadp.io/project on the ExternalSecret",
             run=run_project_secret_label),
]
