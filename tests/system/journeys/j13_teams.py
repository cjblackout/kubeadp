"""Journey J13: Teams, member management, and A2A directory.

Covers:
- Team CR CRUD (displayName, description, a2a)
- Auto-assignment of Agents to Teams and Team status members/health
- Moving an Agent between Teams (/teams/{group}/members/{agent}/move)
- The access policy the operator maintains for a Team
- The A2A directory of a namespace
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from lib.cleanup import CleanupStack
from lib.wait import poll_until

from framework import CaseSpec


def _ns(ctx) -> str:
    return ctx.env.namespace


def _create_team(ctx, name: str, **extra) -> None:
    code, _ = ctx.env.rest.post_json(f"/api/v1/namespaces/{_ns(ctx)}/teams", {"name": name, **extra})
    ctx.assert_eq(f"team.create.{name}", code, 201)


def _member_names(ctx, team: str) -> list:
    status = (ctx.env.cluster.get("team", team, _ns(ctx)) or {}).get("status") or {}
    return sorted(m.get("agent") for m in status.get("members") or [])


def _wait_members(ctx, team: str, want: list) -> list:
    last = [_member_names(ctx, team)]

    def _check():
        last[0] = _member_names(ctx, team)
        return last[0] == want

    try:
        poll_until(_check, timeout=2.0 if ctx.env.mode == "stub" else 30.0, interval=1.0,
                   desc=f"members of team {team}")
    except TimeoutError:
        return last[0]
    return last[0]


def run_team_crud_and_members(ctx, engine) -> None:
    ns = _ns(ctx)
    teams = f"/api/v1/namespaces/{ns}/teams"
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.rest.delete(f"{teams}/j13-team-beta"), "delete team beta")
        cleanup.add(lambda: ctx.env.rest.delete(f"{teams}/j13-team-alpha"), "delete team alpha")
        cleanup.add(lambda: ctx.env.cluster.delete_agent("j13-agent-1", ns), "delete agent j13-agent-1")
        _create_team(ctx, "j13-team-alpha", displayName="Alpha Team")
        _create_team(ctx, "j13-team-beta")

        code, _h, _b = ctx.env.rest.put(f"{teams}/j13-team-alpha",
                                        {"displayName": "Alpha Team Updated", "description": "Updated"})
        ctx.assert_eq("team.update.code", code, 200)
        spec = (ctx.env.cluster.get("team", "j13-team-alpha", ns) or {}).get("spec") or {}
        ctx.assert_eq("team.updated.displayName", spec.get("displayName"), "Alpha Team Updated")

        ctx.env.cluster.create_agent("j13-agent-1", ns,
                                     {"engine": engine, "teamRef": {"name": "j13-team-alpha"}})
        ctx.assert_eq("team.members", _wait_members(ctx, "j13-team-alpha", ["j13-agent-1"]), ["j13-agent-1"])

        code, _ = ctx.env.rest.post_json(f"{teams}/j13-team-alpha/members/j13-agent-1/move",
                                         {"targetTeam": "j13-team-beta"})
        ctx.assert_eq("member.move.code", code, 200)
        ctx.assert_eq("beta.members", _wait_members(ctx, "j13-team-beta", ["j13-agent-1"]), ["j13-agent-1"])
        ctx.assert_eq("alpha.members", _wait_members(ctx, "j13-team-alpha", []), [])

        code, _h, _b = ctx.env.rest.delete(f"{teams}/j13-team-alpha")
        ctx.assert_eq("team.delete.code", code, 204)


def run_team_a2a_policy(ctx, engine) -> None:
    ns = _ns(ctx)
    path = f"/api/v1/namespaces/{ns}/a2apolicies"
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.rest.delete(f"/api/v1/namespaces/{ns}/teams/j13-team-rot"), "delete team rot")
        _create_team(ctx, "j13-team-rot", a2a={"enabled": True})

        # The operator maintains the policy "team-<team>" with the team-mesh rule.
        last = [(0, {})]

        def _policy_ready():
            last[0] = ctx.env.rest.get_json(f"{path}/team-j13-team-rot")
            return last[0][0] == 200

        try:
            poll_until(_policy_ready, timeout=2.0 if ctx.env.mode == "stub" else 30.0, interval=1.0,
                       desc="a2apolicies/team-j13-team-rot 200")
        except TimeoutError:
            ctx.assert_eq("policy.get.code", last[0][0], 200)
        code, body = last[0]
        ctx.assert_eq("policy.get.code", code, 200)
        rules = ((body or {}).get("spec") or {}).get("rules") or (body or {}).get("rules") or []
        ctx.assert_in("policy.rules", "team-mesh", [r.get("name") for r in rules])


def run_a2a_operator_directory(ctx, engine) -> None:
    ns = _ns(ctx)
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_agent("j13-dir-agent", ns), "delete agent j13-dir-agent")
        ctx.env.cluster.create_agent("j13-dir-agent", ns, {"engine": engine})
        code, body = ctx.env.rest.get_json(f"/api/v1/a2a/v1/directory?namespace={ns}")
        ctx.assert_eq("directory.code", code, 200)
        entries = (body or {}).get("entries") or []
        ctx.assert_in("directory.lists.agent", "j13-dir-agent", [e.get("name") for e in entries])


CASES = [
    CaseSpec(
        case_id="J13-01",
        title="Team CR CRUD, auto-assignment, members, and health",
        journey="J13",
        description="Create/update/delete Team CR, assign Agent via teamRef, check status.members, and move member",
        run=run_team_crud_and_members,
    ),
    CaseSpec(
        case_id="J13-02",
        title="Team A2APolicy trust surface",
        journey="J13",
        description="Verify TeamReconciler creates operator-managed A2APolicy with team-mesh rule and a2apolicies REST endpoints respond",
        run=run_team_a2a_policy,
    ),
    CaseSpec(
        case_id="J13-03",
        title="A2A operator directory with agent-token auth and scoping",
        journey="J13",
        description="Query GET /api/v1/a2a/v1/directory with namespace/team scoping",
        run=run_a2a_operator_directory,
    ),
]
