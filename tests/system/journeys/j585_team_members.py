"""Journey J585: a Team waiting on a member that is not Ready.

A Team whose members are not all Ready reports the condition MembersReady with
reason MembersNotReady (team_controller.go).  The workflow is a Team with one
member Agent that is itself never Ready (its Project does not exist, so
ConfigValid stays False/InvalidProjects): the member is counted as active but
not ready, so membersReady stays False with reason MembersNotReady.

Real cluster only: the Team and Agent are created on the test cluster and the
controller reports the condition there.
"""
import os
import sys

_SYSTEM_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from lib.wait import poll_until  # noqa: E402


def _offline_marker(ctx) -> None:
    ctx.assert_eq("team-members.carryable", ctx.env.mode, "fake")


def _cond_of(obj, ctype):
    for c in (obj.get("status") or {}).get("conditions") or []:
        if (c.get("type") or "") == ctype:
            return c
    return None


def _wait_condition(ctx, kind, name, ctype, want, reason, timeout_s=150.0):
    last = [None]

    def _check():
        obj = ctx.env.cluster.get(kind, name, ctx.env.namespace) or {}
        c = _cond_of(obj, ctype)
        last[0] = c or None
        if c is not None and (c.get("status") or "") == want and \
                (c.get("reason") or "") == reason:
            return c
        return None

    try:
        return poll_until(_check, timeout=timeout_s, interval=3.0,
                          desc="%s %s condition %s=%s/%s" % (kind, name, ctype, want, reason))
    except TimeoutError:
        return last[0]


def run_team_members_not_ready(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    ns = ctx.env.namespace
    team = "j585-team-%s" % engine
    ag = "j585-ag-%s" % engine
    # The name of a Project that does not exist: the Agent is a member of the
    # Team but never becomes Ready (ConfigValid=False/InvalidProjects), so its
    # Team reports MembersReady=False/MembersNotReady.  The case wants a
    # not-ready Agent, so it does not wait for one (wait_ready=False).
    missing = "j585-missing-%s" % engine
    ctx.env.cluster.create_agent(
        ag, ns,
        {"engine": engine, "workspaceDir": "/workspace",
         "projects": [{"name": missing}],
         "teamRef": {"name": team}},
        wait_ready=False)
    try:
        c = _wait_condition(ctx, "team", team, "MembersReady",
                            "False", "MembersNotReady", timeout_s=150.0)
        ctx.prove_condition("team", "MembersReady", "False", "MembersNotReady", c,
                            label="j585.membersnotready")
    finally:
        ctx.env.cluster.delete_agent(ag, ns)


CASES = [
    CaseSpec(
        case_id="J585-01",
        title="a Team reports MembersNotReady while a member is not Ready",
        journey="J585",
        description=(
            "A Team whose one member Agent is never Ready (its Project does "
            "not exist) reports MembersReady=False/MembersNotReady."),
        run=run_team_members_not_ready,
    ),
]
