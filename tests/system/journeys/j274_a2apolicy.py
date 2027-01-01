"""Journey J274: an A2APolicy rule's actions and ttl gate the mesh.

A rule in A2APolicy.spec.rules is a decision (Allow/Deny) for a set of actions
between a sender selector and a target selector, optionally bounded by a TTL.
The operator answers "can A message B?" with the very decision a real message
uses (a2a.Decide), exposed as GET /api/v1/namespaces/{ns}/a2a/can-message. The
case creates two Agents and proves, by the endpoint's decision, (1) that a
rule's ``actions`` governs which actions it allows (a rule with actions=[send]
allows send but denies list) and (2) that a rule's ``ttl`` bounds how long the
rule is active (a 30-second rule allows send until the ttl elapses, after which
the rule is dropped and send is denied by default).

The decision is proven from the answer's content, never from a status code:
the endpoint always answers with HTTP 200 and the decision in the body.

Real-only: the decision is evaluated against live Agents and a live A2APolicy
on the cluster; the offline run and the fault-injecting self-proof stub carry
no mesh, so the offline path records one honest marker.
"""
from __future__ import annotations

import sys

sys.path.insert(0, "/tests/system/runner")

from framework import CaseSpec  # noqa: E402
from lib.wait import poll_until  # noqa: E402


def _offline_marker(ctx) -> None:
    # The self-proof stub runs with mode "stub", not "real", so this case
    # fails there (required); the offline run runs with mode "fake".
    ctx.assert_eq("a2apolicy.real-only", ctx.env.mode, "fake")


def _cm(ctx, ns, frm, to, action):
    """Ask 'can frm message to' for the action; return (decision, rule)."""
    _status, body = ctx.env.rest.get_json(
        "/api/v1/namespaces/%s/a2a/can-message" % ns,
        params={"from": frm, "to": to, "action": action})
    if not isinstance(body, dict):
        return "", ""
    return body.get("decision", ""), body.get("rule", "")


def _apply_policy(ctx, ns, name, rules):
    ctx.env.cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1", "kind": "A2APolicy",
        "metadata": {"name": name, "namespace": ns},
        "spec": {"rules": rules},
    })


def run_a2apolicy(ctx, engine) -> None:
    """Two agents: a rule's actions govern which actions it allows, and a
    rule's ttl bounds how long the rule is active."""
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    c = ctx
    ns = c.env.namespace
    a = "j274-a-%s" % engine
    b = "j274-b-%s" % engine
    p_actions = "j274-actions-%s" % engine
    p_ttl = "j274-ttl-%s" % engine
    try:
        c.env.cluster.create_agent(a, ns, {"engine": engine})
        c.env.cluster.create_agent(b, ns, {"engine": engine})
        # A rule that governs only the "send" action.
        _apply_policy(c, ns, p_actions, [{
            "name": "allow-send", "effect": "Allow",
            "from": {"agent": a}, "to": {"agent": b},
            "actions": ["send"],
        }])
        try:
            poll_until(lambda: _cm(c, ns, a, b, "send")[0] == "allowed",
                       timeout=60, interval=2,
                       desc="the allow-send rule is active (send -> allowed)")
            decision, rule = _cm(c, ns, a, b, "send")
            c.prove("rest", "J274 rules[].actions allows send", decision,
                    "allowed",
                    "a rule whose actions include send allows the send action "
                    "between the two agents")
            c.prove("rest", "J274 rules[].actions is decided by allow-send",
                    (rule or "").rsplit("/", 1)[-1], "allow-send",
                    "the send decision names the allow-send rule")
            decision_list, _ = _cm(c, ns, a, b, "list")
            c.prove("rest", "J274 rules[].actions does not cover list",
                    decision_list, "denied_by_default",
                    "the rule's actions=[send] does not include list, so list "
                    "has no allow rule and is denied")
            c.env.cluster.delete_kind("a2apolicy", p_actions, ns)
            poll_until(lambda: _cm(c, ns, a, b, "send")[0] == "denied_by_default",
                       timeout=60, interval=2,
                       desc="the allow-send rule is deleted (send -> denied_by_default)")
        finally:
            c.env.cluster.delete_kind("a2apolicy", p_actions, ns)
        # A rule bounded by a 30-second ttl (empty actions govern every action).
        _apply_policy(c, ns, p_ttl, [{
            "name": "allow-ttl", "effect": "Allow",
            "from": {"agent": a}, "to": {"agent": b},
            "ttl": "30s",
        }])
        try:
            poll_until(lambda: _cm(c, ns, a, b, "send")[0] == "allowed"
                       and (_cm(c, ns, a, b, "send")[1] or "").rsplit("/", 1)[-1] == "allow-ttl",
                       timeout=60, interval=2,
                       desc="the allow-ttl rule is active (send -> allowed by allow-ttl)")
            decision, rule = _cm(c, ns, a, b, "send")
            c.prove("rest", "J274 rules[].ttl is active before expiry",
                    decision, "allowed",
                    "a ttl-bounded rule is active while its ttl has not elapsed")
            c.prove("rest", "J274 rules[].ttl is decided by allow-ttl",
                    (rule or "").rsplit("/", 1)[-1], "allow-ttl",
                    "a rule with empty actions governs every action, so the "
                    "send decision names the ttl rule")
            poll_until(lambda: _cm(c, ns, a, b, "send")[0] == "denied_by_default",
                       timeout=45, interval=2,
                       desc="the 30s ttl elapsed (send -> denied_by_default)")
            decision, _ = _cm(c, ns, a, b, "send")
            c.prove("rest", "J274 rules[].ttl is dropped after expiry",
                    decision, "denied_by_default",
                    "once the ttl elapses the rule is dropped, so send has no "
                    "allow rule and is denied")
        finally:
            c.env.cluster.delete_kind("a2apolicy", p_ttl, ns)
    finally:
        pass


CASES: list[CaseSpec] = [
    CaseSpec(
        case_id="J274-01",
        title="an A2APolicy rule's actions and ttl gate the mesh",
        journey="J274",
        description=(
            "two Agents and an A2APolicy: a rule with actions=[send] allows "
            "send but denies list (proving the actions field governs which "
            "actions the rule allows), and a rule bounded by a 30s ttl allows "
            "send until the ttl elapses, after which the rule is dropped and "
            "send is denied by default (proving the ttl bounds the rule); the "
            "decisions are read from the can-message endpoint's answer"),
        run=run_a2apolicy,
    ),
]
