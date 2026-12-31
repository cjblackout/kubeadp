"""Journey J469: the pod rolls of a session that never started.

A change to the session's instructions cannot be applied live - the
orchestrator rolls the agent pod and the session goes back to Pending
(internal/controller/orchestrator.go:370-379,
agentsession_controller.go:274). For a session still Pending from its
submit, the roll repeats while the session stays Pending, and the user
can start it on the rolled pod. Each sequence observes both of its
transitions on the same session, read back from the cluster.
"""

from __future__ import annotations

from framework import CaseSpec
from lib.cleanup import CleanupStack
from lib.wait import poll_until

ENGINES = ["opencode"]
_MODEL = "mock-model"


def _setup(ctx, engine, tag):
    """Project, team and a sessions-only agent, all fail-fast checked."""
    ns = ctx.env.namespace
    proj = "sys-j469-p-%s-%s" % (tag, engine)
    team = "sys-j469-t-%s-%s" % (tag, engine)
    agent = "sys-j469-a-%s-%s" % (tag, engine)
    cluster = ctx.env.cluster
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1", "kind": "Project",
        "metadata": {"name": proj, "namespace": ns},
        "spec": {"displayName": "j469 %s" % tag},
    })
    cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1", "kind": "Team",
        "metadata": {"name": team, "namespace": ns},
        "spec": {"displayName": "j469 %s" % tag},
    })
    cluster.create_agent(agent, ns, {
        "engine": engine,
        "workspaceDir": "/workspace",
        "projects": [{"name": proj}],
        "teamRef": {"name": team},
        "hosts": ["sessions"],
    })
    stored_a = ((cluster.get("agent", agent, ns) or {}).get("spec") or {})
    ctx.assert_eq("j469.agent.stored", stored_a.get("engine", ""), engine,
                  detail="the agent did not store its engine")
    return ns, proj, team, agent


def _session(ctx, engine, tag, agent, proj, ns):
    sess = "sys-j469-s-%s-%s" % (tag, engine)
    ctx.env.cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession",
        "metadata": {"name": sess, "namespace": ns},
        "spec": {
            "agentRef": {"name": agent},
            "project": proj,
            "model": _MODEL,
            "acceptTerms": True,
        },
    })
    stored_s = ((ctx.env.cluster.get("agentsession", sess, ns) or {})
                .get("spec") or {})
    ctx.assert_eq("j469.session.stored",
                  ((stored_s.get("agentRef") or {}).get("name", "")), agent,
                  detail="the session did not store its agentRef")
    return sess


def _agent_pod(ctx, ns, agent, tag):
    pods = ctx.env.cluster.list_labeled("pod", ns, "kubeadp.io/agent", agent)
    pod = ((pods[0].get("metadata") or {}).get("name", "") if pods else "")
    ctx.assert_eq("j469.%s.pod" % tag, pod != "", True,
                  detail="no server pod for %s" % agent)
    return pod


def _wait_rolled(ctx, ns, agent, before, tag):
    """Wait for the pod roll (a fresh server pod) and read the session."""

    def _rolled():
        pod = _agent_pod(ctx, ns, agent, tag)
        return pod if pod and pod != before else None
    try:
        return poll_until(_rolled, timeout=240.0, interval=5.0,
                          desc="agent pod of %s rolls" % agent)
    except TimeoutError:
        ctx.fail("j469.%s.rolled" % tag,
                 "the agent pod never rolled (still %s)" % before)
        return before


def run_pending_rolls(ctx, engine):
    """Two instruction changes roll the pod while the session stays
    Pending, and the user starts it on the rolled pod."""
    ns, proj, team, agent = _setup(ctx, engine, "proll")
    sess = _session(ctx, engine, "proll", agent, proj, ns)
    cm = "sys-j469-instr-%s" % engine
    cluster = ctx.env.cluster

    with CleanupStack() as cleanup:
        cleanup.add(lambda: cluster.delete_kind("agentsession", sess, ns),
                    "delete session " + sess)
        cleanup.add(lambda: cluster.delete_agent(agent, ns),
                    "delete agent " + agent)
        cleanup.add(lambda: cluster.delete_kind("configmap", cm, ns),
                    "delete configmap " + cm)
        cleanup.add(lambda: cluster.delete_kind("team", team, ns),
                    "delete team " + team)
        cleanup.add(lambda: cluster.delete_project(proj, ns),
                    "delete project " + proj)

        cluster.apply({
            "apiVersion": "v1", "kind": "ConfigMap",
            "metadata": {"name": cm, "namespace": ns},
            "data": {"session.md": "j469 session instructions"},
        })
        stored_c = ((cluster.get("configmap", cm, ns) or {}).get("data") or {})
        ctx.assert_eq("j469.cm.stored", "session.md" in stored_c, True,
                      detail="the configmap did not store its key")

        # The session is Pending from its submit; the user never started it.
        try:
            poll_until(
                lambda: (lambda o: o if
                         ((o.get("status") or {}).get("phase") or "")
                         == "Pending" else None)(
                    cluster.get("agentsession", sess, ns) or {}),
                timeout=120.0, interval=2.0,
                desc="session %s Pending" % sess)
        except TimeoutError:
            ctx.fail("j469.pending",
                     "the session never read back Pending")
            return
        ctx.observe("session", "submit", "new", "Pending", key=sess,
                    observed="Pending")

        # The first change rolls the pod; the session stays Pending.
        before = _agent_pod(ctx, ns, agent, "first")
        code, _h, raw = ctx.env.rest.request(
            "PATCH", "/api/v1/namespaces/%s/agentsessions/%s" % (ns, sess),
            {"spec": {"instructions": {"name": cm, "key": "session.md"}}})
        ctx.assert_eq("j469.first.patch", code, 200,
                      detail="the instructions patch failed: %s"
                             % str(raw)[-200:])
        _wait_rolled(ctx, ns, agent, before, "first")
        first_pod = _agent_pod(ctx, ns, agent, "first")
        phase = ((cluster.get("agentsession", sess, ns) or {})
                 .get("status") or {}).get("phase") or ""
        ctx.assert_eq("j469.first.pending", phase, "Pending",
                      detail="the session did not stay Pending: %r" % phase)
        ctx.observe("session", "pod-roll", "Pending", "Pending", key=sess,
                    observed=phase)

        # The second change rolls the pod again; the session is still
        # Pending, so the roll repeats.
        code, _h, raw = ctx.env.rest.request(
            "PATCH", "/api/v1/namespaces/%s/agentsessions/%s" % (ns, sess),
            {"spec": {"instructions": {"name": cm, "key": "session.md",
                                       "optional": True}}})
        ctx.assert_eq("j469.second.patch", code, 200,
                      detail="the second instructions patch failed: %s"
                             % str(raw)[-200:])
        _wait_rolled(ctx, ns, agent, first_pod, "second")
        phase = ((cluster.get("agentsession", sess, ns) or {})
                 .get("status") or {}).get("phase") or ""
        ctx.assert_eq("j469.second.pending", phase, "Pending",
                      detail="the session did not stay Pending: %r" % phase)
        ctx.observe("session", "pod-roll", "Pending", "Pending", key=sess,
                    observed=phase)

        # The user starts the session on the rolled pod.
        code, body = ctx.env.rest.post_json(
            "/api/v1/namespaces/%s/agentsessions/%s/start" % (ns, sess), {})
        ctx.assert_eq("j469.start.post", code, 200,
                      detail="the start was refused: %s" % str(body)[:200])
        try:
            def _running():
                o = cluster.get("agentsession", sess, ns) or {}
                return o if ((o.get("status") or {}).get("phase")
                             == "Running") else None
            poll_until(_running, timeout=300.0, interval=5.0,
                       desc="session %s starts on the rolled pod" % sess)
        except TimeoutError:
            ctx.fail("j469.start.running",
                     "the session never started on the rolled pod")
            return
        ctx.observe("session", "start", "Pending", "Running", key=sess,
                    observed="Running")


CASES = [
    CaseSpec("J469-01", "the pod rolls repeat on the pending session",
             "sessions", "two rolls while Pending, then the start",
             run=run_pending_rolls),
]
