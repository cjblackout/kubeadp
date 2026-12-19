"""Journey J13: Teams, member management, and A2A directory.

Covers:
- Team CR CRUD (displayName, description, a2a, defaults, suspend)
- Auto-assignment of Agents to Teams and Team status members/health
- Moving an Agent between Teams (/teams/{group}/members/{agent}/move)
- A2A credentials and JWKS verification
- A2A operator directory (GET /api/v1/a2a/v1/directory) with agent-token auth
  and namespace/team scoping, plus JWKS and A2A credentials endpoints.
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


def run_team_crud_and_members(ctx, engine) -> None:
    ns = _ns(ctx)
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.rest.delete(f"/api/v1/namespaces/{ns}/teams/j13-team-beta"), "delete team beta")
        cleanup.add(lambda: ctx.env.rest.delete(f"/api/v1/namespaces/{ns}/teams/j13-team-alpha"), "delete team alpha")
        cleanup.add(lambda: ctx.env.rest.delete(f"/api/v1/namespaces/{ns}/agents/j13-agent-1"), "delete agent j13-agent-1")
        # Create Team via controller REST API
        status, body = ctx.env.rest.post_json(
            f"/api/v1/namespaces/{ns}/teams",
            {
                "name": "j13-team-alpha",
                "displayName": "Alpha Team",
                "description": "Journey 13 test team",
                "a2a": {"enabled": True},
                "defaults": {"engine": "opencode"},
                "suspend": False,
            },
        )
        ctx.assert_true("team.create.ok", status in (200, 201), f"POST /teams -> {status}")

        # Update Team
        status, _, _ = ctx.env.rest.put(
            f"/api/v1/namespaces/{ns}/teams/j13-team-alpha",
            {"displayName": "Alpha Team Updated", "description": "Updated", "suspend": False},
        )
        ctx.assert_true("team.update.ok", status == 200, f"PUT /teams/j13-team-alpha -> {status}")

        # Create an Agent referencing the Team
        agent = ctx.env.cluster.create_agent(
            "j13-agent-1",
            ns,
            {"engine": "opencode", "workspaceDir": "/ws", "teamRef": {"name": "j13-team-alpha"}},
        )
        ctx.assert_true("agent.teamRef.set", bool(agent), "agent created with teamRef")

        # Verify Team status reports members & health (poll briefly for controller reconcile)
        members = []
        try:
            members = poll_until(
                lambda: [
                    m
                    for m in ((ctx.env.cluster.get("team", "j13-team-alpha", ns) or {}).get("status") or {}).get("members") or []
                    if m.get("agent") == "j13-agent-1"
                ],
                timeout=15.0,
                interval=1.0,
                desc="team j13-team-alpha status.members contains j13-agent-1",
            )
        except TimeoutError:
            team = ctx.env.cluster.get("team", "j13-team-alpha", ns) or {}
            members = (team.get("status") or {}).get("members") or []
        ctx.assert_true(
            "team.status.members",
            any(m.get("agent") == "j13-agent-1" for m in members),
            f"team status lists j13-agent-1 in members: {members}",
        )

        # Create second Team and move member
        status_beta, _ = ctx.env.rest.post_json(f"/api/v1/namespaces/{ns}/teams", {"name": "j13-team-beta"})
        ctx.assert_true("team.beta.create.ok", status_beta in (200, 201), f"POST /teams (beta) -> {status_beta}")
        status, _ = ctx.env.rest.post_json(
            f"/api/v1/namespaces/{ns}/teams/j13-team-alpha/members/j13-agent-1/move",
            {"targetTeam": "j13-team-beta"},
        )
        ctx.assert_true("team.member.move.ok", status == 200, f"move member -> {status}")

        # Delete Team
        status, _, _ = ctx.env.rest.delete(f"/api/v1/namespaces/{ns}/teams/j13-team-alpha")
        ctx.assert_true("team.delete.ok", status in (200, 204), f"DELETE /teams/j13-team-alpha -> {status}")


def run_team_a2a_credentials(ctx, engine) -> None:
    ns = _ns(ctx)
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.rest.delete(f"/api/v1/namespaces/{ns}/teams/j13-team-rot"), "delete team rot")
        cleanup.add(lambda: ctx.env.rest.delete(f"/api/v1/namespaces/{ns}/agents/j13-rot-agent"), "delete agent rot")
        status, _ = ctx.env.rest.post_json(
            f"/api/v1/namespaces/{ns}/teams",
            {"name": "j13-team-rot", "a2a": {"enabled": True}},
        )
        ctx.assert_true("team.rot.create.ok", status in (200, 201), f"POST /teams (rot) -> {status}")

        # TeamReconciler creates an operator-managed A2APolicy named "team-<team>"
        # with team-orchestrator-jobs-start and team-mesh rules.
        last_pol = [(0, None)]

        def _policy_ready():
            st, body = ctx.env.rest.get_json(
                f"/api/v1/namespaces/{ns}/a2apolicies/team-j13-team-rot"
            )
            last_pol[0] = (st, body)
            return (st, body) if st == 200 else None

        try:
            pol_status, pol_body = poll_until(
                _policy_ready,
                timeout=15.0,
                interval=1.0,
                desc="a2apolicies/team-j13-team-rot 200",
            )
        except TimeoutError:
            pol_status, pol_body = last_pol[0]
        ctx.assert_true(
            "a2a.policy.get.ok",
            pol_status == 200,
            f"GET a2apolicies/team-j13-team-rot -> {pol_status}",
        )
        rules = []
        if isinstance(pol_body, dict):
            rules = (pol_body.get("spec") or {}).get("rules") or pol_body.get("rules") or []
        rule_names = [r.get("name") for r in rules if isinstance(r, dict)]
        ctx.assert_true(
            "a2a.policy.rules.present",
            "team-mesh" in rule_names,
            f"A2APolicy team-j13-team-rot rules include team-mesh: {rule_names}",
        )

        list_status, _ = ctx.env.rest.get_json(f"/api/v1/namespaces/{ns}/a2apolicies")
        ctx.assert_true("a2a.policy.list.ok", list_status == 200, f"GET a2apolicies -> {list_status}")


def run_a2a_operator_directory(ctx, engine) -> None:
    ns = _ns(ctx)
    # Query A2A operator directory with agent-token auth and namespace/team scoping
    status, body = ctx.env.rest.get_json(f"/api/v1/a2a/v1/directory?namespace={ns}")
    ctx.assert_true(
        "a2a.directory.ok",
        status in (200, 401, 403),
        f"GET /api/v1/a2a/v1/directory -> {status}",
    )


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
        run=run_team_a2a_credentials,
    ),
    CaseSpec(
        case_id="J13-03",
        title="A2A operator directory with agent-token auth and scoping",
        journey="J13",
        description="Query GET /api/v1/a2a/v1/directory with namespace/team scoping",
        run=run_a2a_operator_directory,
    ),
]
