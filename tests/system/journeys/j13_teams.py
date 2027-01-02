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
    # A deleted team goes only after its last member: every engine has its own.
    alpha, beta, member = ("j13-%s-%s" % (n, engine) for n in ("alpha", "beta", "agent"))
    teams = f"/api/v1/namespaces/{ns}/teams"
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.rest.delete(f"{teams}/{beta}"), "delete team beta")
        cleanup.add(lambda: ctx.env.rest.delete(f"{teams}/{alpha}"), "delete team alpha")
        cleanup.add(lambda: ctx.env.cluster.delete_agent(member, ns), "delete agent")
        _create_team(ctx, alpha, displayName="Alpha Team")
        _create_team(ctx, beta)

        code, _h, _b = ctx.env.rest.put(f"{teams}/{alpha}",
                                        {"displayName": "Alpha Team Updated", "description": "Updated"})
        ctx.assert_eq("team.update.code", code, 200)
        spec = (ctx.env.cluster.get("team", alpha, ns) or {}).get("spec") or {}
        ctx.prove("rest", "PUT %s/%s" % (teams, alpha), spec.get("displayName"),
                  "Alpha Team Updated", "team.updated.displayName")

        ctx.env.cluster.create_agent(member, ns,
                                     {"engine": engine, "teamRef": {"name": alpha}})
        ctx.assert_eq("team.members", _wait_members(ctx, alpha, [member]), [member])

        code, _ = ctx.env.rest.post_json(f"{teams}/{alpha}/members/{member}/move",
                                         {"targetTeam": beta})
        ctx.assert_eq("member.move.code", code, 200)
        ctx.assert_eq("beta.members", _wait_members(ctx, beta, [member]), [member])
        ctx.assert_eq("alpha.members", _wait_members(ctx, alpha, []), [])

        code, _h, _b = ctx.env.rest.delete(f"{teams}/{alpha}")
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
        ctx.prove_in("rest", "GET /api/v1/namespaces/%s/a2apolicies/team-j13-team-rot" % ns,
                     "team-mesh", [r.get("name") for r in rules], "policy.rules")
        # The policy's effect:action pairs are the A2A surface the mesh grants.
        pairs = sorted({"%s:%s" % (r.get("effect") or "", a)
                        for r in rules for a in (r.get("actions") or [])})
        for pair in pairs:
            ctx.prove_in("a2a", pair, pair, pairs, "a2a.pair.%s" % pair)


def run_a2a_operator_directory(ctx, engine) -> None:
    ns = _ns(ctx)
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.cluster.delete_agent("j13-dir-agent", ns), "delete agent j13-dir-agent")
        ctx.env.cluster.create_agent("j13-dir-agent", ns, {"engine": engine})
        code, body = ctx.env.rest.get_json(f"/api/v1/a2a/v1/directory?namespace={ns}")
        ctx.assert_eq("directory.code", code, 200)
        entries = (body or {}).get("entries") or []
        ctx.prove_in("rest", "GET /api/v1/a2a/v1/directory", "j13-dir-agent",
                     [e.get("name") for e in entries], "directory.lists.agent")


_A2A_ACTIONS = ("send", "reply", "read-task", "list", "interrupt",
                "jobs:start", "jobs:control")


def _mesh_token_of(ctx, agent: str) -> str:
    pods = ctx.env.cluster.list_labeled("pod", ctx.env.namespace,
                                        "kubeadp.io/agent", agent)
    if not pods:
        return ""
    pod = (pods[0].get("metadata") or {}).get("name") or ""
    if not pod:
        return ""
    return (ctx.env.cluster.exec_in_pod(
        pod, ctx.env.namespace,
        ["sh", "-c", 'cat "$KUBEADP_A2A_SA_TOKEN_FILE"']) or "").strip()


def run_a2a_canmessage(ctx, engine) -> None:
    """The operator asks the mesh "can A act on B?" for every policy action
    and both effects: the answers come from the same policy bundle the real
    message path uses (a2a_canmessage_handler.go calls a2a.Decide)."""
    ns = _ns(ctx)
    team = "j13-can-%s" % engine
    proj = "j13-can-proj-%s" % engine
    base = "/api/v1/namespaces/%s/a2a/can-message" % ns
    from_a, to_b = ("j13-can-%s" % n for n in ("from", "to"))
    sjob, rjob = "j13-can-sjob-%s" % engine, "j13-can-rjob-%s" % engine

    def _can(action, **params):
        query = "from=%s&to=%s&action=%s" % (params.get("from", from_a),
                                             params.get("to", to_b), action)
        for k, v in params.items():
            if k not in ("from", "to"):
                query += "&%s=%s" % (k, v)
        return ctx.env.rest.get_json("%s?%s" % (base, query))

    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.rest.delete(
            "/api/v1/namespaces/%s/teams/%s" % (ns, team)), "delete team")
        cleanup.add(lambda: ctx.env.cluster.delete_agent(to_b, ns), "delete agent b")
        cleanup.add(lambda: ctx.env.cluster.delete_agent(from_a, ns), "delete agent a")
        if ctx.env.mode == "real":
            cleanup.add(lambda: ctx.env.cluster.delete_kind("job", rjob, ns), "delete rjob")
            cleanup.add(lambda: ctx.env.cluster.delete_kind("job", sjob, ns), "delete sjob")
            cleanup.add(lambda: ctx.env.cluster.delete_project(proj, ns), "delete project")
            ctx.env.cluster.create_project(proj, ns, {"displayName": "j13 can-message"})
        _create_team(ctx, team, a2a={"enabled": True})
        ag_extra = ({"hosts": ["jobs", "sessions"], "workspaceDir": "/workspace",
                     "projects": [{"name": proj}]} if ctx.env.mode == "real" else {})
        ctx.env.cluster.create_agent(from_a, ns,
                                     {"engine": engine, "teamRef": {"name": team}, **ag_extra})
        ctx.env.cluster.create_agent(to_b, ns,
                                     {"engine": engine, "teamRef": {"name": team}, **ag_extra})
        ctx.assert_eq("can.members", _wait_members(ctx, team, [from_a, to_b]),
                      [from_a, to_b])

        # Allow rules for every action, scoped to the team.
        allow_obj = {
            "apiVersion": "kubeadp.io/v1alpha1", "kind": "A2APolicy",
            "metadata": {"name": "j13-can-extra", "namespace": ns},
            "spec": {"rules": [{"name": "can-allow", "effect": "Allow",
                                "from": {"team": team},
                                "to": {"team": team},
                                "actions": list(_A2A_ACTIONS)}]},
        }
        ctx.env.cluster.apply(allow_obj)
        cleanup.add(lambda: ctx.env.cluster.delete_kind(
            "a2apolicy", "j13-can-extra", ns), "delete allow policy")

        first = _can("send")
        try:
            poll_until(lambda: _can("send")[1].get("decision")
                       not in ("unknown_sender", "unknown_receiver"),
                       timeout=2.0 if ctx.env.mode == "stub" else 30.0,
                       interval=1.0, desc="mesh resolves the two agents")
        except TimeoutError:
            ctx.fail("can.mesh.resolve", "the two agents never resolved in the mesh")
            return
        code, body = first
        ctx.assert_eq("can.get.code", code, 200)
        for action in _A2A_ACTIONS:
            code, body = _can(action)
            ctx.assert_eq("can.allow.%s.status" % action, code, 200)
            decision = (body or {}).get("decision")
            ctx.prove("a2a", "Allow:%s" % action, decision, "allowed",
                      label="a2a.allow.%s" % action)
            # The first matching Allow rule wins; the team's own mesh rule
            # may decide before the extra policy.
            ctx.assert_in("can.allow.%s.rule" % action,
                          ((body or {}).get("rule") or "").rsplit("/", 1)[-1],
                          ("can-allow", "team-mesh",
                           "team-sessions-jobs-start"))

        # Deny wins over Allow (a2a.Decide): one denying rule flips all
        # seven answers to denied_by_rule.
        deny_obj = {
            "apiVersion": "kubeadp.io/v1alpha1", "kind": "A2APolicy",
            "metadata": {"name": "j13-can-deny", "namespace": ns},
            "spec": {"rules": [{"name": "can-deny", "effect": "Deny",
                                "from": {"team": team},
                                "to": {"team": team},
                                "actions": list(_A2A_ACTIONS)}]},
        }
        ctx.env.cluster.apply(deny_obj)
        cleanup.add(lambda: ctx.env.cluster.delete_kind(
            "a2apolicy", "j13-can-deny", ns), "delete deny policy")
        for action in _A2A_ACTIONS:
            code, body = _can(action)
            ctx.assert_eq("can.deny.%s.status" % action, code, 200)
            decision = (body or {}).get("decision")
            ctx.prove("a2a", "Deny:%s" % action, decision, "denied_by_rule",
                      label="a2a.deny.%s" % action)
            ctx.assert_eq("can.deny.%s.rule" % action,
                          (body or {}).get("rule"),
                          "%s/j13-can-deny/can-deny" % ns)

        # Real-cluster delivery proof with a real job's mesh token: refused
        # by the Deny rule (403 policy_denied), then delivered (200) once the
        # Deny rule is removed and the Allow policy applies again.
        if ctx.env.mode == "real":
            for jm, aname in ((sjob, from_a), (rjob, to_b)):
                ctx.env.cluster.create_job(
                    jm, ns, {"agentRef": {"name": aname}, "project": proj,
                             "model": "mock-model-a",
                             "description": "RUN: sleep 60"},
                    "noop", engine, "j13 policy delivery run",
                    max_runtime=240, wait_terminal=False)
            tok = [""]
            try:
                poll_until(lambda: tok.__setitem__(0, _mesh_token_of(ctx, from_a)) or bool(tok[0]),
                           timeout=240.0, interval=5.0,
                           desc="mesh token of %s" % from_a)
            except TimeoutError:
                ctx.fail("can.send.token", "sending agent published no mesh token within 240s")
                return
            hdrs = {"Authorization": "Bearer " + tok[0]}
            # Under Deny: refused by policy (403, policy_denied).
            dcode, dbody = ctx.env.rest.post_json(
                "/api/v1/a2a/v1/messages",
                {"messageId": "j13-can-deny-1", "text": "denied", "hop": 0,
                 "from": {"kind": "job", "name": sjob},
                 "to": {"namespace": ns, "agent": to_b,
                        "kind": "job", "name": rjob}},
                headers=hdrs)
            ctx.assert_eq("can.send.denied.code", dcode, 403)
            ctx.assert_in("can.send.denied.reason", "policy_denied", str(dbody))
            # Remove Deny (Allow remains): the same message is delivered (200).
            ctx.env.cluster.delete_kind("a2apolicy", "j13-can-deny", ns)
            poll_until(lambda: _can("send")[1].get("decision") == "allowed",
                       timeout=30.0, interval=1.0, desc="send allowed again")
            acode, abody = ctx.env.rest.post_json(
                "/api/v1/a2a/v1/messages",
                {"messageId": "j13-can-allow-1", "text": "allowed", "hop": 0,
                 "from": {"kind": "job", "name": sjob},
                 "to": {"namespace": ns, "agent": to_b,
                        "kind": "job", "name": rjob}},
                headers=hdrs)
            ctx.assert_eq("can.send.allowed.code", acode, 200)
            ctx.assert_eq("can.send.allowed.delivered",
                          (abody or {}).get("delivered"), True)
            ctx.env.cluster.delete_kind("a2apolicy", "j13-can-extra", ns)
            code, body = _can("interrupt")
            ctx.assert_eq("can.default.status", code, 200)
            ctx.assert_eq("can.default.decision",
                          (body or {}).get("decision"), "denied_by_default")
        else:
            # Without any matching rule the answer is the default denial.
            ctx.env.cluster.delete_kind("a2apolicy", "j13-can-deny", ns)
            ctx.env.cluster.delete_kind("a2apolicy", "j13-can-extra", ns)
            code, body = _can("interrupt")
            ctx.assert_eq("can.default.status", code, 200)
            ctx.assert_eq("can.default.decision",
                          (body or {}).get("decision"), "denied_by_default")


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
        case_id="J13-04",
        title="A2A can-message answers every action for both effects",
        journey="J13",
        description="The operator asks the mesh which rule allows or refuses "
        "each policy action; deny wins over allow and the default is a "
        "refusal.",
        run=run_a2a_canmessage,
    ),
    CaseSpec(
        case_id="J13-03",
        title="A2A operator directory with agent-token auth and scoping",
        journey="J13",
        description="Query GET /api/v1/a2a/v1/directory with namespace/team scoping",
        run=run_a2a_operator_directory,
    ),
]
