"""Journey J74: Team spec field effects (a2a, a2a.enabled, description, displayName).

Creates a Team via the REST API, waits for and verifies the operator-managed
A2APolicy `team-<name>` (reconcileTeamA2APolicy in
internal/controller/team_controller.go:246-290) and the REST responses,
updates every field while present, and waits for each effect to converge.
"""

from __future__ import annotations

import os
import sys

SYSTEM_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
RUNNER_DIR = os.path.join(SYSTEM_DIR, "runner")
for _p in (SYSTEM_DIR, RUNNER_DIR):
    if _p not in sys.path:
        sys.path.insert(0, _p)

from framework import CaseSpec  # noqa: E402
from lib.cleanup import CleanupStack  # noqa: E402
from lib.wait import poll_until  # noqa: E402


def _ns(ctx) -> str:
    return ctx.env.namespace


def _teams_base(ctx) -> str:
    return "/api/v1/namespaces/%s/teams" % _ns(ctx)


def _team_url(ctx, name: str) -> str:
    return "%s/%s" % (_teams_base(ctx), name)


def _policy_rule_names(ctx, team: str):
    pol = ctx.env.cluster.get("a2apolicy", "team-" + team, _ns(ctx)) or {}
    rules = ((pol.get("spec") or {}).get("rules")) or []
    return [r.get("name") for r in rules]


def _wait_policy_rules(ctx, team: str, expected, timeout: float = 30.0):
    def _check():
        names = _policy_rule_names(ctx, team)
        return names if names == expected else None
    res = poll_until(_check, timeout=timeout, interval=0.5)
    return res if res is not None else _policy_rule_names(ctx, team)


def _case_team_fields(ctx, engine):
    ns = _ns(ctx)
    name = "j74-team-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_kind("team", name, ns),
                    "delete team %s" % name)
        cleanup.add(lambda: ctx.env.cluster.delete_kind("a2apolicy", "team-" + name, ns),
                    "delete policy team-%s" % name)

        code, created = ctx.env.rest.post_json(_teams_base(ctx), {
            "name": name,
            "displayName": "Platform Alpha",
            "description": "Core platform engineering team",
            "a2a": {"enabled": True},
        })
        ctx.assert_eq("POST team returns 201", code, 201)
        ctx.prove("rest", "POST %s" % _teams_base(ctx),
                  ((created or {}).get("metadata") or {}).get("name"), name,
                  "POST returns created Team name")

        code_g, got = ctx.env.rest.get_json(_team_url(ctx, name))
        ctx.assert_eq("GET team returns 200", code_g, 200)
        ctx.prove("rest", "GET %s" % _team_url(ctx, name),
                  (got or {}).get("group"), name,
                  "GET returns Team group")
        ctx.prove("crd_field", "Team.spec.displayName",
                  (got or {}).get("displayName"), "Platform Alpha",
                  "GET returns Team displayName")
        ctx.prove("crd_field", "Team.spec.description",
                  (got or {}).get("description"), "Core platform engineering team",
                  "GET returns Team description")

        code_l, listed = ctx.env.rest.get_json(_teams_base(ctx))
        ctx.assert_eq("GET teams list returns 200", code_l, 200)
        match = [t for t in ((listed or {}).get("teams") or [])
                 if t.get("group") == name or ((t.get("metadata") or {}).get("name")) == name]
        found_name = ""
        if match:
            found_name = match[0].get("group") or ((match[0].get("metadata") or {}).get("name")) or ""
        ctx.prove("rest", "GET %s" % _teams_base(ctx),
                  found_name, name,
                  "list includes created Team")

        rules_on = _wait_policy_rules(ctx, name, ["team-sessions-jobs-start", "team-mesh"])
        ctx.prove("crd_field", "Team.spec.a2a",
                  "team-sessions-jobs-start" in rules_on, True,
                  "operator-managed A2APolicy exists for Team")
        ctx.prove("crd_field", "Team.spec.a2a.enabled",
                  rules_on, ["team-sessions-jobs-start", "team-mesh"],
                  "a2a.enabled=true adds team-mesh rule to A2APolicy")

        # Update displayName, description, and disable a2a.enabled.
        code_p, _h, _b = ctx.env.rest.put(_team_url(ctx, name), {
            "displayName": "Platform Beta",
            "description": "Updated platform team",
            "a2a": {"enabled": False},
        })
        ctx.assert_eq("PUT team returns 200", code_p, 200)

        code_g2, got2 = ctx.env.rest.get_json(_team_url(ctx, name))
        ctx.assert_eq("GET after update returns 200", code_g2, 200)
        ctx.prove("rest", "PUT %s" % _team_url(ctx, name),
                  (got2 or {}).get("displayName"), "Platform Beta",
                  "PUT updates displayName served by GET")

        rules_off = _wait_policy_rules(ctx, name, ["team-sessions-jobs-start"])
        ctx.assert_eq("a2a.enabled=false removes team-mesh rule",
                      rules_off, ["team-sessions-jobs-start"])


CASES = [
    CaseSpec(
        case_id="J74-01",
        title="Team.spec a2a, a2a.enabled, description, displayName effects",
        journey="J74",
        description="Creates and updates a Team; proves displayName and description in API answers and a2a.enabled in the managed A2APolicy.",
        run=_case_team_fields,
        engines=["antigravity"],
    ),
]
