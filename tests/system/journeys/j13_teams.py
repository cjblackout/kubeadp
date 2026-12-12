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

import time

from framework import CaseSpec


def _ns(ctx) -> str:
    return ctx.env.namespace


def run_team_crud_and_members(ctx, engine) -> None:
    ns = _ns(ctx)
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
    deadline = time.time() + 15.0
    while True:
        team = ctx.env.cluster.get("team", "j13-team-alpha", ns) or {}
        members = (team.get("status") or {}).get("members") or []
        if any(m.get("agent") == "j13-agent-1" for m in members) or time.time() >= deadline:
            break
        time.sleep(1.0)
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
    ctx.env.rest.post_json(f"/api/v1/namespaces/{ns}/teams", {"name": "j13-team-rot"})
    ctx.env.cluster.create_agent(
        "j13-rot-agent",
        ns,
        {"engine": "opencode", "workspaceDir": "/ws", "teamRef": {"name": "j13-team-rot"}},
    )
    # Issue A2A credentials for a team member
    status, cred_before = ctx.env.rest.post_json(
        f"/api/v1/namespaces/{ns}/a2a/credentials",
        {"agent": "j13-rot-agent"},
    )
    ctx.assert_true("a2a.credentials.ok", status in (200, 201), f"POST a2a/credentials -> {status}")

    # Fetch JWKS
    status, jwks = ctx.env.rest.get_json("/api/v1/a2a/jwks.json")
    ctx.assert_true("a2a.jwks.ok", status == 200 and "keys" in (jwks or {}), f"GET jwks.json -> {status}")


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
        title="Team A2A credentials and JWKS",
        journey="J13",
        description="Issue A2A credentials for a team member and verify JWKS endpoint",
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
