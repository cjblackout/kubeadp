# Copyright Contributors to the kubeadp project
"""J523 - an Agent's named teamRef and its standby idleTimeout take effect.

One Agent names a Team (spec.teamRef.name) and configures the standby
auto-suspend (spec.standby with spec.standby.idleTimeout). The Team's status
lists the Agent as a member, and the idle Agent auto-suspends after the idle
timeout (the controller's standby lifecycle sets the Suspended condition).
Both effects are on the live object (the Team status and the Agent condition),
not read back from the Agent's own spec.
"""

from framework import CaseSpec
from lib.cleanup import CleanupStack
from lib.wait import poll_until

JOURNEY = "J523"
J523_01_TITLE = "an Agent's teamRef and standby idleTimeout take effect"
J523_01_DESC = (
    "One Agent names a Team (teamRef.name) and a standby idle timeout "
    "(standby.idleTimeout); the Team's status.members lists the Agent, and "
    "the idle Agent auto-suspends after the idle timeout (the Suspended "
    "condition)."
)


def _ns(ctx):
    return ctx.run_config.namespace or ctx.run_config.namespace_hint


def _member_in_team(ctx, team, agent, ns):
    obj = ctx.env.cluster.get("team", team, ns) or {}
    for m in ((obj.get("status") or {}).get("members") or []):
        if m.get("agent") == agent:
            return m
    return None


def _suspended_condition(ctx, agent, ns):
    obj = ctx.env.cluster.get("agent", agent, ns) or {}
    for c in ((obj.get("status") or {}).get("conditions") or []):
        if c.get("type") == "Suspended" and c.get("status") == "True":
            return c
    return None


def run_j523_01(ctx, engine):
    if ctx.env.mode != "real":
        ctx.assert_eq("%s.carryable" % JOURNEY, ctx.env.mode, "fake")
        return
    c = ctx
    ns = _ns(c)
    agent = "j523-agent-%s" % engine
    team = "j523-team-%s" % engine
    # LIFO: the team is added first (removed last), the agent added second
    # (removed first) - the team's finalizer blocks deletion while it still
    # has the agent as a member.
    with CleanupStack() as cleanup:
        cleanup.add(lambda: c.env.cluster.delete_kind("team", team, ns),
                    "delete team %s" % team)
        cleanup.add(lambda: c.env.cluster.delete_agent(agent, ns),
                    "delete agent %s" % agent)
        c.env.cluster.create_agent(agent, ns, {
            "engine": engine,
            "teamRef": {"name": team},
            "standby": {"idleTimeout": "30s"},
        })

        # teamRef.name: the Team lists the Agent as a member
        member = poll_until(lambda: _member_in_team(c, team, agent, ns),
                            timeout=60, interval=1,
                            desc="team %s lists agent %s" % (team, agent))
        if member:
            c.prove("crd_field", "Agent.spec.teamRef.name",
                    member.get("agent"), agent,
                    "the Team's status.members contains the Agent")
        else:
            c.assert_eq("Agent.spec.teamRef.name", member,
                        "agent-listed-as-member",
                        "the Team's status.members must contain the Agent")

        # standby + idleTimeout: the idle Agent auto-suspends after the timeout
        suspended = poll_until(lambda: _suspended_condition(c, agent, ns),
                               timeout=150, interval=2,
                               desc="agent %s auto-suspends after idle" % agent)
        if suspended:
            c.prove("crd_field", "Agent.spec.standby.idleTimeout",
                    suspended.get("status"), "True",
                    "the idle Agent auto-suspended after the standby idle timeout")
            c.prove("crd_field", "Agent.spec.standby",
                    suspended.get("status"), "True",
                    "the standby lifecycle suspended the idle Agent")
        else:
            a = c.env.cluster.get("agent", agent, ns) or {}
            c.assert_eq("Agent.spec.standby.idleTimeout",
                        (a.get("status") or {}).get("suspended", False), True,
                        "the idle Agent must auto-suspend (standby Suspended "
                        "condition True after the idle timeout)")


CASES = [
    CaseSpec(case_id="%s-01" % JOURNEY, title=J523_01_TITLE,
             journey=JOURNEY, description=J523_01_DESC,
             run=run_j523_01),
]
