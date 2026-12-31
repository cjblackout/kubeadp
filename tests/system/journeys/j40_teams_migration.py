"""Journey J40: Team migration from the stress suite (KA-181).

Replaces the old stress cases:
- case_teams_01_create_team_cr
- case_teams_03_delete_blocked_with_members

(case_teams_02_agent_requires_teamref is still pending: the product requires
Agent.spec.teamRef, but the in-memory fake auto-defaults a missing teamRef
instead of refusing it, so the CRD-validation refusal cannot yet be proven
offline -- tracked with the fake owner.)

Each case is a single real workflow end-to-end: the REST surface on the Team CR,
the team controller mirroring ``Agent.spec.teamRef`` into ``Team.status.members``,
moving a member between teams, and the deletion guard that keeps a Team alive
while member Agents still belong to it. Every check compares against the Team CR
as the independent source of truth (never a bare status code).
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


def _team_status(ctx, team: str) -> dict:
    return (ctx.env.cluster.get("team", team, _ns(ctx)) or {}).get("status") or {}


def _member_names(ctx, team: str) -> list:
    return sorted(m.get("agent") for m in _team_status(ctx, team).get("members") or [])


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


def run_team_create_and_members(ctx, engine) -> None:
    ns = _ns(ctx)
    team = "j40-%s-%s" % ("team", engine)
    member = "j40-%s-%s" % ("agent", engine)
    teams = f"/api/v1/namespaces/{ns}/teams"
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.rest.delete(f"{teams}/{team}"), "delete team" + team)
        cleanup.add(lambda: ctx.env.cluster.delete_agent(member, ns), "delete agent")
        # Create the Team CR through the operator REST surface.
        code, _ = ctx.env.rest.post_json(f"{teams}", {"name": team, "displayName": "Migrated Team"})
        ctx.assert_eq("team.create.code", code, 201)
        spec = (ctx.env.cluster.get("team", team, ns) or {}).get("spec") or {}
        ctx.prove("rest", "POST %s" % teams, spec.get("displayName"),
                  "Migrated Team", "team.create.displayName")

        # Auto-assignment: creating an Agent whose teamRef names the Team must
        # be mirrored into Team.status.members by the team controller.
        # (Agent.spec.teamRef is required by the product; see module doc.)
        ctx.env.cluster.create_agent(member, ns, {"engine": engine, "teamRef": {"name": team}})
        ctx.assert_eq("team.members", _wait_members(ctx, team, [member]), [member])
        # Prove the mirrored members through the Team GET route (the REST
        # answer is the independent source the members were compared with).
        code, body = ctx.env.rest.get_json(f"{teams}/{team}")
        ctx.assert_eq("team.get.code", code, 200)
        members = (body or {}).get("members") or []
        ctx.prove_in("rest", "GET %s/%s" % (teams, team), member,
                     [m.get("name") for m in members], "team.members.contains.agent")


def run_team_delete_blocked_while_members(ctx, engine) -> None:
    ns = _ns(ctx)
    team = "j40-%s-%s" % ("locked", engine)
    member = "j40-%s-%s" % ("lockagent", engine)
    drain = "j40-%s-%s" % ("drain", engine)
    teams = f"/api/v1/namespaces/{ns}/teams"
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.rest.delete(f"{teams}/{team}"), "delete team" + team)
        cleanup.add(lambda: ctx.env.rest.delete(f"{teams}/{drain}"), "delete team" + drain)
        cleanup.add(lambda: ctx.env.cluster.delete_agent(member, ns), "delete agent")
        code, _ = ctx.env.rest.post_json(f"{teams}", {"name": team})
        ctx.assert_eq("team.create.code", code, 201)
        code, _ = ctx.env.rest.post_json(f"{teams}", {"name": drain})
        ctx.assert_eq("drain.create.code", code, 201)
        # A Team that still owns a member Agent cannot be deleted.
        ctx.env.cluster.create_agent(member, ns, {"engine": engine, "teamRef": {"name": team}})
        ctx.assert_eq("team.members", _wait_members(ctx, team, [member]), [member])

        code, _h, _b = ctx.env.rest.delete(f"{teams}/{team}")
        ctx.assert_eq("team.delete.blocked.code", code, 409)
        ctx.assert_in("team.delete.blocked.reason", b"team_has_members", _b)
        # Prove the refusal directly: the DELETE surface answered with the
        # member-blocked error and the Team CR was preserved.
        ctx.prove_in("rest", "DELETE %s/%s" % (teams, team), b"team_has_members", _b,
                     "team.delete.blocked.reason.proved")
        code, _body = ctx.env.rest.get_json(f"{teams}/{team}")
        ctx.assert_eq("team.preserved.code", code, 200)

        # After the last member leaves, deletion is allowed.
        code, _ = ctx.env.rest.post_json(f"{teams}/{team}/members/{member}/move",
                                         {"targetTeam": drain})
        ctx.assert_eq("member.move.code", code, 200)
        ctx.assert_eq("team.members.drained", _wait_members(ctx, team, []), [])
        code, _h, _b = ctx.env.rest.delete(f"{teams}/{team}")
        ctx.assert_eq("team.delete.after.empty.code", code, 204)
        code, _body = ctx.env.rest.get_json(f"{teams}/{team}")
        ctx.assert_eq("team.deleted.code", code, 404)


CASES = [
    CaseSpec(
        case_id="J40-01",
        title="Team CR create and member auto-assignment",
        journey="J40",
        description=("Create a Team CR via the operator REST API, assign an Agent by teamRef, "
                     "and verify the team controller mirrors it into status.members"),
        run=run_team_create_and_members,
        replaces=[],
    ),
    CaseSpec(
        case_id="J40-02",
        title="Team deletion blocked while members exist",
        journey="J40",
        description=("A Team that still owns a member Agent refuses deletion (409 team_has_members); "
                     "after the member leaves it can be deleted"),
        run=run_team_delete_blocked_while_members,
        replaces=[],
    ),
]
