"""Journey J500: the compiled A2A policy bundle and the A2A audit ingest.

Two operator routes no earlier journey proves, each proven by content or
effect, never by a bare status code:

  GET /api/v1/a2a/v1/policy
      The compiled A2A policy bundle. The case creates a team with A2A
      enabled, two of its agents and an A2APolicy with a uniquely named rule:
      the rule name must appear in the served bundle, and adding a second
      policy must change the served bytes (the revision advanced).

  POST /api/v1/a2a/v1/audit
      The A2A audit ingest, which accepts only the kubeadp-mesh
      ServiceAccount token of a running Agent (no operator-token fallback).
      The case provisions a real agent, reads that agent's projected mesh
      token out of its server pod, ingests one batch under it with a unique
      message id, and proves the effect: the operator-token
      GET /api/v1/a2a/v1/audit lists the ingested row.

Real-only: both routes need a live operator server and a running agent pod.
The offline path records one honest marker, the way the accepted real-only
journeys J47/J51/J52 write. The orchestrator runs J500 on the real cluster.
"""

from __future__ import annotations

import json
import pathlib
import sys
import time
import uuid

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)
_RUNNER_DIR = _SYSTEM_DIR + "/runner"
if _RUNNER_DIR not in sys.path:
    sys.path.insert(0, _RUNNER_DIR)

from framework import CaseSpec  # noqa: E402
from lib.cleanup import CleanupStack  # noqa: E402


def _ns(ctx) -> str:
    return ctx.env.namespace


def _base(ctx, res: str) -> str:
    return "/api/v1/namespaces/%s/%s" % (_ns(ctx), res)


def _poll(ctx, desc, predicate, state, timeout_s, interval_s):
    """Poll predicate until truthy; on timeout fail naming the last state."""
    deadline = time.monotonic() + timeout_s
    while True:
        try:
            val = predicate()
        except Exception as exc:  # noqa: BLE001
            val = None
        if val:
            return val
        if time.monotonic() >= deadline:
            ctx.assert_true(desc, False,
                            "timed out after %ss; last state: %s"
                            % (int(timeout_s), state()))
        time.sleep(interval_s)


# ---------------------------------------------------------------------------
# J500-01: GET /api/v1/a2a/v1/policy -- the compiled bundle carries the rules
# of the case's A2APolicies and its bytes advance when a new policy is added.
# ---------------------------------------------------------------------------
def _policy_real(ctx, engine) -> None:
    ns = _ns(ctx)
    rest = ctx.env.rest
    cluster = ctx.env.cluster
    team = "j500-team-%s" % engine
    sender = "j500-snd-%s" % engine
    receiver = "j500-rcv-%s" % engine
    pol1 = "j500-pol1-%s" % engine
    rule1 = "j500-rule1-%s" % engine
    pol2 = "j500-pol2-%s" % engine
    rule2 = "j500-rule2-%s" % engine

    with CleanupStack() as cleanup:
        cleanup.add(lambda: cluster.delete_kind("a2apolicy", pol1, ns),
                    "delete policy 1")
        cleanup.add(lambda: cluster.delete_kind("a2apolicy", pol2, ns),
                    "delete policy 2")
        cleanup.add(lambda: cluster.delete_agent(sender, ns),
                    "delete the sender agent")
        cleanup.add(lambda: cluster.delete_agent(receiver, ns),
                    "delete the receiver agent")
        cleanup.add(lambda: cluster.delete_kind("team", team, ns),
                    "delete the team")

        code, _body = rest.post_json(_base(ctx, "teams") + "/",
                                     {"name": team, "a2a": {"enabled": True}})
        ctx.prove("rest", "POST /api/v1/namespaces/{namespace}/teams/", code, 201,
                  "create the team with A2A")
        cluster.create_agent(sender, ns, {"teamRef": {"name": team}})
        cluster.create_agent(receiver, ns, {"teamRef": {"name": team}})
        code, _body = rest.post_json(
            _base(ctx, "a2apolicies") + "/",
            {"name": pol1, "spec": {"rules": [
                {"name": rule1, "effect": "Allow", "actions": ["send"],
                 "from": {"agent": sender}, "to": {"agent": receiver}}]}})
        ctx.prove("rest", "POST /api/v1/namespaces/{namespace}/a2apolicies/", code,
                  201, "create the first policy")

        last = {"code": None, "text": ""}

        def _bundle(rule):
            def _check():
                code, text = rest.get_text("/api/v1/a2a/v1/policy")
                last["code"], last["text"] = code, text or ""
                return text if code == 200 and rule in (text or "") else None
            return _check()

        def _state(rule):
            return "HTTP %s, rule %s present: %s" % (
                last["code"], rule, rule in last["text"])

        bundle1 = _poll(ctx, "j500.bundle.rule1", lambda: _bundle(rule1),
                        lambda: _state(rule1), 90.0, 3.0)
        ctx.prove_in("rest", "GET /api/v1/a2a/v1/policy", rule1, bundle1,
                     "the compiled bundle carries the first rule")

        code, _body = rest.post_json(
            _base(ctx, "a2apolicies") + "/",
            {"name": pol2, "spec": {"rules": [
                {"name": rule2, "effect": "Allow", "actions": ["reply"],
                 "from": {"agent": receiver}, "to": {"agent": sender}}]}})
        ctx.prove("rest", "POST /api/v1/namespaces/{namespace}/a2apolicies/", code,
                  201, "create the second policy")

        bundle2 = _poll(ctx, "j500.bundle.rule2", lambda: _bundle(rule2),
                        lambda: _state(rule2), 90.0, 3.0)
        ctx.prove_in("rest", "GET /api/v1/a2a/v1/policy", rule2, bundle2,
                     "the compiled bundle carries the second rule")
        ctx.assert_true("j500.bundle.advanced", bundle2 != bundle1,
                        "the served bundle bytes did not change after adding "
                        "the second policy")


def _case_policy(ctx, engine) -> None:
    if ctx.env.mode != "real":
        ctx.assert_eq("j500.policy.offline.skipped", ctx.env.mode, "fake")
        return
    _policy_real(ctx, engine)


# ---------------------------------------------------------------------------
# J500-02: POST /api/v1/a2a/v1/audit -- ingest under the agent's kubeadp-mesh
# token; the ingested row shows up in the operator-token audit read.
# ---------------------------------------------------------------------------
def _audit_real(ctx, engine) -> None:
    ns = _ns(ctx)
    rest = ctx.env.rest
    cluster = ctx.env.cluster
    # A held job provisions (in real mode) and runs on a real mock agent:
    # the agent is the case's, and its server pod carries the mesh token.
    job = ctx.env.create_job(ctx.case.case_id, engine, "j4_busy",
                             "scenario:j4_busy", wait_terminal=False)
    jobname = job["metadata"]["name"]
    agent = (job.get("spec") or {}).get("agentRef", {}).get("name")
    message_id = "j500-audit-%s-%s" % (engine, uuid.uuid4().hex[:8])

    with CleanupStack() as cleanup:
        cleanup.add(lambda: cluster.delete_agent(agent, ns),
                    "delete the audit agent")
        cleanup.add(lambda: cluster.delete_kind("job", jobname, ns),
                    "delete the held job")
        cleanup.add(lambda: rest.post_json(
            "%s/%s/kill" % (_base(ctx, "jobs"), jobname), {}),
            "stop the held job")

        # The pod is READY once the held job runs on it.
        last = {"phase": None}

        def _running():
            code, item = rest.get_json("%s/%s" % (_base(ctx, "jobs"), jobname))
            last["phase"] = (item or {}).get("phase") \
                if isinstance(item, dict) else None
            return True if code == 200 and last["phase"] == "Running" else None

        _poll(ctx, "j500.job.running", _running,
              lambda: "job phase %s" % last["phase"], 120.0, 3.0)

        pod, container = cluster.agent_server_pod(agent, ns)
        # The mesh credential is a projected SA-token volume mounted at
        # /var/run/secrets/kubeadp/mesh (a directory); the kubeadp-mesh
        # audience token is the file named 'token' inside it.
        # (server_builder.go MeshTokenVolumeName / MeshTokenMountPath /
        #  MeshTokenKey -> /var/run/secrets/kubeadp/mesh/token)
        mesh = cluster.exec_in_pod(
            pod, ns, ["cat", "/var/run/secrets/kubeadp/mesh/token"],
            container).strip()
        ctx.assert_true("j500.mesh.token", len(mesh) > 0,
                        "the agent server pod exposes no mesh token")

        code, resp = rest.post_json(
            "/api/v1/a2a/v1/audit",
            {"rows": [{"timestamp": int(time.time()), "fromAgentId": agent,
                       "toAgentId": agent, "messageId": message_id,
                       "outcome": "injected"}]},
            headers={"Authorization": "Bearer " + mesh})
        ctx.prove("rest", "POST /api/v1/a2a/v1/audit", code, 202,
                  "ingest under the agent mesh token")
        ctx.assert_true("j500.audit.accepted",
                        isinstance(resp, dict) and (resp.get("accepted") or 0) >= 1,
                        "accepted rows: %r" % (resp,))

        last = {"code": None, "rows": None}

        def _found():
            code, body = rest.get_json("/api/v1/a2a/v1/audit")
            rows = (body or {}).get("rows") if isinstance(body, dict) else None
            last["code"], last["rows"] = code, rows
            if code == 200 and rows and any(
                    (r or {}).get("messageId") == message_id for r in rows):
                return rows
            return None

        def _state():
            have = len(last["rows"]) if last["rows"] else 0
            return "HTTP %s, rows listed: %d" % (last["code"], have)

        rows = _poll(ctx, "j500.audit.row", _found, _state, 60.0, 3.0)
        ctx.prove_in("rest", "GET /api/v1/a2a/v1/audit", message_id,
                     json.dumps(rows),
                     "the ingested row is listed by the audit read")


def _case_audit(ctx, engine) -> None:
    if ctx.env.mode != "real":
        ctx.assert_eq("j500.audit.offline.skipped", ctx.env.mode, "fake")
        return
    _audit_real(ctx, engine)


CASES = [
    CaseSpec(case_id="J500-01", title="the compiled A2A policy bundle",
             journey="J500",
             description="create a team with A2A enabled and two policies with "
                         "uniquely named rules; the served bundle carries both "
                         "rule names and its bytes advance when the second "
                         "policy is added",
             run=_case_policy),
    CaseSpec(case_id="J500-02", title="the A2A audit ingest under a mesh token",
             journey="J500",
             description="read a running agent's projected kubeadp-mesh token "
                         "out of its server pod, ingest one audit batch with a "
                         "unique message id, and prove the row is listed by the "
                         "operator-token audit read",
             run=_case_audit),
]
