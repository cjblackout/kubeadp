"""Journey J278: an A2APolicy rule's ``when`` clause is evaluated.

A rule in A2APolicy.spec.rules may carry a ``when`` CEL expression; the rule
applies only when the expression evaluates true for the sender, target and
request. The operator answers "can A message B?" with the very decision a real
message uses (a2a.Decide), exposed as GET /api/v1/namespaces/{ns}/a2a/can-message.

The case proves the ``when`` is evaluated and honored by contrast: two Agents,
a rule that allows the sender to message the target and a ``when`` that is true
for an agent sender (``sender.principalKind == "agent"``) yields an allowed
decision; the same rule with a ``when`` that is false for an agent sender
(``sender.principalKind == "job"``) is denied. The only difference between the
two is the ``when``, so the flip isolates it. The false-``when`` policy is
confirmed processed (its Ready condition) before the denial is read, so the
denial is the false ``when``, not a lagging policy.

The decision is proven from the answer's content, never from a status code: the
endpoint always answers with HTTP 200 and the decision in the body.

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
    ctx.assert_eq("a2apolicy-when.real-only", ctx.env.mode, "fake")


def _cm(ctx, ns, frm, to, action):
    """Ask 'can frm message to' for the action; return (decision, rule)."""
    _status, body = ctx.env.rest.get_json(
        "/api/v1/namespaces/%s/a2a/can-message" % ns,
        params={"from": frm, "to": to, "action": action})
    if not isinstance(body, dict):
        return "", ""
    return body.get("decision", ""), body.get("rule", "")


def _ready(ctx, ns, name):
    """True once the controller has compiled the policy (Ready condition)."""
    pol = ctx.env.cluster.get("a2apolicy", name, ns)
    if not pol:
        return False
    for cond in (pol.get("status") or {}).get("conditions") or []:
        if cond.get("type") == "Ready":
            return cond.get("status") == "True"
    return False


def _apply_policy(ctx, ns, name, rules):
    ctx.env.cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1", "kind": "A2APolicy",
        "metadata": {"name": name, "namespace": ns},
        "spec": {"rules": rules},
    })


def run_a2apolicy_when(ctx, engine) -> None:
    """A rule's ``when`` is evaluated: true allows, false (confirmed Ready)
    denies, with only the ``when`` differing."""
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    c = ctx
    ns = c.env.namespace
    a = "j278-a-%s" % engine
    b = "j278-b-%s" % engine
    p_true = "j278-true-%s" % engine
    p_false = "j278-false-%s" % engine
    try:
        c.env.cluster.create_agent(a, ns, {"engine": engine})
        c.env.cluster.create_agent(b, ns, {"engine": engine})
        # A rule whose when is TRUE for an agent sender.
        # internal/a2a/bundle.go:247 qualifies compiled rule names as
        # namespace/policy/rule.
        expected_rule = "%s/%s/when-agent" % (ns, p_true)
        _apply_policy(c, ns, p_true, [{
            "name": "when-agent", "effect": "Allow",
            "from": {"agent": a}, "to": {"agent": b},
            "when": 'sender.principalKind == "agent"',
        }])
        try:
            poll_until(lambda: _cm(c, ns, a, b, "send") == ("allowed", expected_rule),
                       timeout=60, interval=2,
                       desc="the true-when rule allows send (allowed by %s)" % expected_rule)
            decision, rule = _cm(c, ns, a, b, "send")
            c.prove("rest", "J278 when==agent allows send", decision, "allowed",
                    "a rule whose when is true for the sender allows the action")
            c.prove("rest", "J278 the true-when rule is named", rule, expected_rule,
                    "the send decision names the true-when rule")
            c.env.cluster.delete_kind("a2apolicy", p_true, ns)
            poll_until(lambda: _cm(c, ns, a, b, "send")[0] == "denied_by_default",
                       timeout=60, interval=2,
                       desc="the true-when rule is deleted (send -> denied_by_default)")
        finally:
            c.env.cluster.delete_kind("a2apolicy", p_true, ns)
        # The same rule whose when is FALSE for an agent sender.
        _apply_policy(c, ns, p_false, [{
            "name": "when-job", "effect": "Allow",
            "from": {"agent": a}, "to": {"agent": b},
            "when": 'sender.principalKind == "job"',
        }])
        try:
            poll_until(
                lambda: _ready(c, ns, p_false)
                and _cm(c, ns, a, b, "send")[0] == "denied_by_default",
                timeout=60, interval=2,
                desc="the false-when rule is compiled (Ready) and denies send")
            decision, _ = _cm(c, ns, a, b, "send")
            c.prove("rest", "J278 when==job denies send", decision,
                    "denied_by_default",
                    "the same rule with a when that is false for the sender "
                    "does not apply, so send is denied by default; only the "
                    "when differs from the allowing case")
        finally:
            c.env.cluster.delete_kind("a2apolicy", p_false, ns)
    finally:
        pass


CASES: list[CaseSpec] = [
    CaseSpec(
        case_id="J278-01",
        title="an A2APolicy rule's when clause is evaluated",
        journey="J278",
        description=(
            "two Agents and an A2APolicy: a rule that allows the sender to "
            "message the target with a when that is true for an agent sender "
            "yields allowed, and the same rule with a when that is false for "
            "an agent sender is denied by default (the policy confirmed "
            "compiled); only the when differs, so the flip proves the when is "
            "evaluated and honored; the decisions are read from the can-message "
            "endpoint's answer"),
        run=run_a2apolicy_when,
    ),
]
