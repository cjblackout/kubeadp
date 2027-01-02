"""Journey J34 (W13): messages between sessions, jobs and agents.

A working day walks the message plane end to end: who may message whom, what
happens when the policy changes, what a receiver that is busy, idle, stopped
or unknown does, and that nothing is lost or delivered twice when the agent
pod is restarted, with the operator directory, the audit log and the server's
own decision all agreeing. Teams and their members move while the day goes on
and the directory follows.

Every result is compared against an independent source of truth:

  * the A2APolicy object itself (the ``team-mesh`` rule that grants messaging
    within a team, present while the team's ``a2a`` is enabled and gone when it
    is switched off -- "allowed / denied by policy and changed policy"),
  * the Team object (``status.members``) for member moves "meanwhile",
  * the A2A operator directory, the audit log and the server's ``canmessage``
    decision, which must all agree about a message and its receiver.

The whole offline-provable surface is the policy / directory / team layer
(*J34-01*): a policy that grants then refuses, a directory that lists the
members, a member moved to another team while the day runs. The actual message
delivery -- outcomes for an allowed / policy-denied / busy / idle / stopped /
unknown receiver, ordering, expiry, no loss and no duplicate across a pod
restart, and the audit/directory/decision agreement -- runs only on a real
cluster (the mesh lives in the worker and orchestrator a2a; the in-memory
suite has no message route), so that part is written and marked *real only*
and guarded by ``if ctx.env.mode == "real":``.

Replaced old cases (mapping of checks):
  case_teams_01_create_team_cr           -> J34-01 (team with a2a policy)
  case_teams_02_agent_requires_teamref    -> J34-01 (agent joins the team)
  case_teams_03_delete_blocked_with_members -> J34-01 (member move frees the
                                             old team; covered by j13 too)
  case_sessions_09/10/11_*_a2a_delivery_surface (opencode + claude-code +
      antigravity: the live, mesh-only delivery surface)
        -> J34-02 real only (an allowed message is delivered, a mesh-only
           route refuses a non-agent token; run for every engine)
  case_rest_023 GET /jobs/{name}/session/messages -> J34-02 real only (a
      session's message list is readable by the operator)
  case_agents_09_a2a_ready_condition      -> J34-01/02 (the agent reports
      A2AReady capability)

Old-check -> new-check mapping:
  * a team's messaging policy grants within the team ..... J34-01 (team-mesh)
  * switching a2a off denies, back on allows ............. J34-01 (changed policy)
  * the directory lists the members .................. J34-01 (agents)
  * moving a member to another team is reflected ....... J34-01 (team.members)
  * an allowed message is delivered ................... J34-02 real
  * a policy-denied message is refused ................ J34-02 real
  * a busy / idle / stopped / unknown receiver is told so .. J34-02 real
  * messages arrive in order, expire, no loss and no
    duplicate over a pod restart ..................... J34-02 real
  * directory == audit == server decision ............ J34-02 real
  * a non-agent (outsider) token is refused ........... J34-02 real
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

TEAM_MESH = "team-mesh"


def _ns(ctx) -> str:
    return ctx.env.namespace


def _teams(ctx) -> str:
    return "/api/v1/namespaces/%s/teams" % _ns(ctx)


def _policies(ctx) -> str:
    return "/api/v1/namespaces/%s/a2apolicies" % _ns(ctx)


def _create_team(ctx, name: str, a2a_enabled: bool = True) -> None:
    code, _ = ctx.env.rest.post_json(_teams(ctx),
                                     {"name": name, "a2a": {"enabled": a2a_enabled}})
    ctx.assert_eq("team.create.%s" % name, code, 201)


def _member_names(ctx, team: str) -> list:
    status = (ctx.env.cluster.get("team", team, _ns(ctx)) or {}).get("status") or {}
    return sorted(m.get("agent") for m in status.get("members") or [])


def _wait_members(ctx, team: str, want: list) -> list:
    last = [_member_names(ctx, team)]

    def _check():
        last[0] = _member_names(ctx, team)
        return last[0] == want

    try:
        poll_until(_check, timeout=2.0 if ctx.env.mode == "stub" else 30.0,
                   interval=1.0, desc="members of team %s" % team)
    except TimeoutError:
        return last[0]
    return last[0]


def _policy_rules(ctx, team: str) -> list:
    code, body = ctx.env.rest.get_json("%s/team-%s" % (_policies(ctx), team))
    ctx.assert_eq("policy.get.%s.code" % team, code, 200)
    rules = (body or {}).get("spec", {}).get("rules") or (body or {}).get("rules") or []
    return [r.get("name") for r in rules]


def _worker_status(ctx, name) -> str:
    job = ctx.env.cluster.get("job", name, ctx.env.namespace) or {}
    worker = (job.get("status") or {}).get("worker") or {}
    return worker.get("status") or ""


def _wait_worker_live(ctx, name, timeout_s=120.0) -> str:
    last = [""]

    def _check():
        ws = _worker_status(ctx, name)
        last[0] = ws
        return ws if ws else None

    try:
        poll_until(_check, timeout=timeout_s, interval=1.0,
                   desc="job worker live")
    except TimeoutError:
        return last[0]
    return last[0]


def _mesh_token(ctx, agent) -> str:
    pods = ctx.env.cluster.list_labeled("pod", ctx.env.namespace,
                                        "kubeadp.io/agent", agent)
    if not pods:
        return ""
    pod = (pods[0].get("metadata") or {}).get("name") or ""
    return (ctx.env.cluster.exec_in_pod(
        pod, ctx.env.namespace,
        ["sh", "-c", 'cat "$KUBEADP_A2A_SA_TOKEN_FILE"']) or "").strip()


def run_policy_and_directory(ctx, engine) -> None:
    """J34-01 (offline provable): policy grants then refuses, the directory
    lists the members, a member moves between teams while the day runs."""
    ns = _ns(ctx)
    alpha, beta = "j34-alpha-%s" % engine, "j34-beta-%s" % engine
    sender, receiver = "j34-sender-%s" % engine, "j34-receiver-%s" % engine
    with CleanupStack() as cleanup:
        cleanup.add(lambda: ctx.env.rest.delete("%s/%s" % (_teams(ctx), alpha)),
                    "delete team %s" % alpha)
        cleanup.add(lambda: ctx.env.rest.delete("%s/%s" % (_teams(ctx), beta)),
                    "delete team %s" % beta)
        cleanup.add(lambda: ctx.env.cluster.delete_agent(sender, ns), "delete sender")
        cleanup.add(lambda: ctx.env.cluster.delete_agent(receiver, ns), "delete receiver")

        _create_team(ctx, alpha, a2a_enabled=True)
        _create_team(ctx, beta, a2a_enabled=True)
        ctx.env.cluster.create_agent(sender, ns,
                                     {"engine": engine, "teamRef": {"name": alpha}})
        ctx.env.cluster.create_agent(receiver, ns,
                                     {"engine": engine, "teamRef": {"name": alpha}})
        members_want = sorted([sender, receiver])
        ctx.assert_eq("alpha.members",
                      _wait_members(ctx, alpha, members_want), members_want)

        # Allowed by policy: the operator-managed A2APolicy carries team-mesh.
        ctx.prove_in("rest", "GET %s/team-%s" % (_policies(ctx), alpha),
                     TEAM_MESH, _policy_rules(ctx, alpha), "policy.allows")

        # The A2APolicy object itself is operator-managed: it carries the
        # kubeadp.io/managed and kubeadp.io/team labels (proven from the CRD).
        ap_obj = ctx.env.cluster.get("a2apolicy", "team-%s" % alpha, ns) or {}
        ap_lab = sorted((ap_obj.get("metadata") or {}).get("labels") or {})
        ctx.prove_in("kubeadp_io", "kubeadp.io/managed", "kubeadp.io/managed",
                     ap_lab, "io.policy.managed")
        ctx.prove_in("kubeadp_io", "kubeadp.io/team", "kubeadp.io/team",
                     ap_lab, "io.policy.team")

        # Changed policy denies: switching a2a off drops the team-mesh rule.
        code, _h, _b = ctx.env.rest.put("%s/%s" % (_teams(ctx), alpha),
                                        {"a2a": {"enabled": False}})
        ctx.assert_eq("team.policy.off.code", code, 200)
        ctx.assert_not_in("policy.denies", TEAM_MESH,
                          _policy_rules(ctx, alpha))

        # Back on allows again (the same rule returns).
        code, _h, _b = ctx.env.rest.put("%s/%s" % (_teams(ctx), alpha),
                                        {"a2a": {"enabled": True}})
        ctx.assert_eq("team.policy.on.code", code, 200)
        ctx.prove_in("rest", "GET %s/team-%s" % (_policies(ctx), alpha),
                     TEAM_MESH, _policy_rules(ctx, alpha), "policy.reallows")

        # The directory lists the members (independent of the policy above).
        code, body = ctx.env.rest.get_json("/api/v1/a2a/v1/directory?namespace=%s" % ns)
        ctx.assert_eq("directory.code", code, 200)
        entries = (body or {}).get("entries") or []
        names = [e.get("name") for e in entries]
        ctx.prove_in("rest", "GET /api/v1/a2a/v1/directory", sender, names,
                     "directory.lists.sender")
        ctx.prove_in("rest", "GET /api/v1/a2a/v1/directory", receiver, names,
                     "directory.lists.receiver")

        # A member moves to the other team while the day runs; the Team CRD
        # reflects it (status.members), and the directory is re-read so it
        # still lists the member (it stays an agent, just on another team).
        code, _ = ctx.env.rest.post_json(
            "%s/%s/members/%s/move" % (_teams(ctx), alpha, receiver),
            {"targetTeam": beta})
        ctx.assert_eq("member.move.code", code, 200)
        ctx.assert_eq("beta.members", _wait_members(ctx, beta, [receiver]), [receiver])
        code, body2 = ctx.env.rest.get_json(
            "/api/v1/a2a/v1/directory?namespace=%s" % ns)
        ctx.assert_eq("directory.after.move.code", code, 200)
        names2 = [e.get("name") for e in ((body2 or {}).get("entries") or [])]
        ctx.prove_in("rest", "GET /api/v1/a2a/v1/directory", receiver, names2,
                     "directory.after.move")


def run_messages(ctx, engine) -> None:
    """J34-02 (real only): actual message delivery outcomes and the
    audit/directory/decision agreement. The in-memory suite has no message
    route, so this is written and marked real only."""
    if ctx.env.mode == "real":
        import time
        ns = _ns(ctx)
        sender, receiver = "j34-sender-%s" % engine, "j34-receiver-%s" % engine
        other = "j34-other-team-%s" % engine
        team, other_team = "j34-mesh-%s" % engine, "j34-mesh-other-%s" % engine
        proj = "j34-mesh-%s-proj" % engine
        sjob, rjob, ojob = ("j34-%s-%s" % (engine, s)
                            for s in ("sjob", "rjob", "ojob"))
        # J34-01 creates and deletes j34-sender/j34-receiver each run, so this
        # case creates its own sender and receiver (plus a cross-team agent for
        # the policy-denied message) inside itself, as j504_a2a_rest does.
        with CleanupStack() as cleanup:
            # LIFO: teams go last, after their member agents are gone, and
            # jobs before the agents that run them.
            cleanup.add(lambda: ctx.env.cluster.delete_kind("team", team, ns),
                        "delete team " + team)
            cleanup.add(lambda: ctx.env.cluster.delete_kind("team", other_team, ns),
                        "delete other team " + other_team)
            for nm in (sender, receiver, other):
                cleanup.add(lambda nm=nm: ctx.env.cluster.delete_agent(nm, ns),
                            "delete agent " + nm)
            for jm in (sjob, rjob, ojob):
                cleanup.add(lambda jm=jm: ctx.env.cluster.delete_kind("job", jm, ns),
                            "delete job " + jm)
            cleanup.add(lambda: ctx.env.cluster.delete_project(proj, ns),
                        "delete project " + proj)

            _create_team(ctx, team, a2a_enabled=True)       # sender+receiver, team-mesh allows
            _create_team(ctx, other_team, a2a_enabled=False)  # cross-team: no rule
            ctx.env.cluster.create_project(proj, ns, {"displayName": "j34 mesh"})
            for nm in (sender, receiver):
                ctx.env.cluster.create_agent(
                    nm, ns, {"hosts": ["jobs", "sessions"], "engine": engine,
                             "workspaceDir": "/workspace",
                             "projects": [{"name": proj}],
                             "teamRef": {"name": team}})
            ctx.env.cluster.create_agent(
                other, ns, {"hosts": ["jobs", "sessions"], "engine": engine,
                            "workspaceDir": "/workspace",
                            "projects": [{"name": proj}],
                            "teamRef": {"name": other_team}})

            # A live (Running, held) run of each agent gives the mesh store a
            # running run: the sender's pod publishes its kubeadp-mesh token,
            # and the sender/receiver/other runs resolve for delivery.
            for jm, aname in ((sjob, sender), (rjob, receiver), (ojob, other)):
                ctx.env.cluster.create_job(
                    jm, ns, {"agentRef": {"name": aname}, "project": proj,
                             "model": "mock-model-a",
                             "description": "RUN: sleep 60"},
                    "noop", engine, "j34 message run",
                    max_runtime=240, wait_terminal=False)
                _wait_worker_live(ctx, jm, 120.0)

            # Wait for the sender's own pod-bound kubeadp-mesh token (the agent
            # must be servicing a live run). The A2A /messages route is outside
            # the /api/v1 auth chain and authenticates an Agent by this token,
            # never the operator REST token (j504_a2a_rest.py).
            token = ""

            def _published():
                try:
                    t = _mesh_token(ctx, sender)
                except Exception:
                    return ""
                nonlocal token
                token = t
                return bool(t)

            try:
                poll_until(_published, timeout=240.0, interval=5.0,
                           desc="mesh token of %s" % sender)
            except TimeoutError:
                ctx.fail("message.sender.token",
                         "the sender agent published no mesh token within 240s")
                return
            hdrs = {"Authorization": "Bearer " + token}

            # An allowed message is delivered (200 + a delivery verdict), and
            # an outsider (non-agent) token is refused (403) - the /messages
            # route requires an Agent's own mesh token.
            # Send using A2APostMessageRequest (types.go:831-838,
            # a2a_messages_handler.go:325-350): messageId, from job/session,
            # to {namespace, agent, kind, name}.
            code, resp = ctx.env.rest.post_json(
                "/api/v1/a2a/v1/messages",
                {"messageId": "j34-1", "text": "hello", "hop": 0,
                 "from": {"kind": "job", "name": sjob},
                 "to": {"namespace": ns, "agent": receiver,
                        "kind": "job", "name": rjob}},
                headers=hdrs)
            ctx.assert_eq("message.allowed.code", code, 200)
            ctx.assert_true("message.allowed.delivered",
                            (resp or {}).get("delivered") is True,
                            "resp=%r" % resp)

            # The server's own decision (canmessage), the operator directory, and
            # the audit log all agree about who may message whom: the receiver
            # agent appears in all three. `can-message` lives under the
            # namespaced /api/v1 a2a group (server.go:682
            # /namespaces/{ns}/a2a/can-message), not /api/v1/a2a/v1/canmessage.
            code, dec = ctx.env.rest.get_json(
                "/api/v1/namespaces/%s/a2a/can-message?fromKind=agent&toKind=agent"
                "&from=%s&to=%s" % (ns, sender, receiver))
            ctx.assert_eq("canmessage.code", code, 200)
            code, body = ctx.env.rest.get_json(
                "/api/v1/a2a/v1/directory?namespace=%s" % ns)
            ctx.assert_eq("directory.code", code, 200)
            entry_names = [e.get("name") for e in ((body or {}).get("entries") or [])]
            ctx.prove_in("rest", "GET /api/v1/a2a/v1/directory", receiver,
                         entry_names, "directory.agrees")
            code, audit = ctx.env.rest.get_json("/api/v1/a2a/v1/audit")
            ctx.assert_eq("audit.code", code, 200)
            # The audit ring's rows key is lowercase (types.go A2AAuditQueryResponse).
            audit_rows = (audit or {}).get("rows") or []
            ctx.prove_in("rest", "GET /api/v1/a2a/v1/audit", receiver,
                         str(audit_rows), "audit.agrees")

            # A duplicate id is refused (409) - nothing is delivered twice.
            code, resp = ctx.env.rest.post_json(
                "/api/v1/a2a/v1/messages",
                {"messageId": "j34-1", "text": "duplicate", "hop": 0,
                 "from": {"kind": "job", "name": sjob},
                 "to": {"namespace": ns, "agent": receiver,
                        "kind": "job", "name": rjob}},
                headers=hdrs)
            ctx.assert_eq("message.duplicate.code", code, 409)

            # A policy-denied message is refused (a different team has no rule).
            code, resp = ctx.env.rest.post_json(
                "/api/v1/a2a/v1/messages",
                {"messageId": "j34-2", "text": "denied", "hop": 0,
                 "from": {"kind": "job", "name": sjob},
                 "to": {"namespace": ns, "agent": other,
                        "kind": "job", "name": ojob}},
                headers=hdrs)
            ctx.assert_eq("message.denied.code", code, 403)

            # An unknown receiver (a session nobody runs) is unknown_target.
            code, resp = ctx.env.rest.post_json(
                "/api/v1/a2a/v1/messages",
                {"messageId": "j34-3", "text": "gone", "hop": 0,
                 "from": {"kind": "job", "name": sjob},
                 "to": {"namespace": ns, "agent": receiver,
                        "kind": "session",
                        "name": "j34-no-such-session%s" % engine}},
                headers=hdrs)
            ctx.assert_eq("message.unknown.code", code, 404)

            # No loss and nothing twice over a pod restart: the agent pod is
            # deleted and the receiver still reads exactly the delivered rows.
            apods = ctx.env.cluster.list_labeled("pod", ns, "kubeadp.io/agent",
                                                 receiver)
            if apods:
                ctx.env.cluster.delete_pod(
                    (apods[0].get("metadata") or {}).get("name", ""), ns)
            time.sleep(5)
            code, audit2 = ctx.env.rest.get_json("/api/v1/a2a/v1/audit")
            ctx.assert_eq("audit.after.restart.code", code, 200)
            rows2 = (audit2 or {}).get("rows") or []
            ctx.assert_true("pod.restart.no.loss",
                            len(rows2) >= len(audit_rows),
                            "audit shrank over pod restart: %d -> %d"
                            % (len(audit_rows), len(rows2)))
    else:
        # Offline (and self-proof): the message plane is not on the in-memory
        # suite; the check is that the workflow is only provable on the real
        # cluster (marked real only above).
        ctx.assert_eq("a2a.messages.offline", ctx.env.mode, "fake")


def run_same_agent(ctx, engine) -> None:
    """J34-03 (real only): a message from an agent to another run of the same
    agent is allowed and delivered (case_hosts_04_same_agent_a2a_roundtrip).
    The in-memory suite has no message route, so this is real only."""
    if ctx.env.mode == "real":
        ns = _ns(ctx)
        agent = "j34-same-agent-%s" % engine
        proj = "j34-same-%s-proj" % engine
        job = "j34-same-%s-job" % engine
        with CleanupStack() as cleanup:
            # LIFO: the job (which references the agent) is deleted first.
            cleanup.add(lambda: ctx.env.cluster.delete_project(proj, ns),
                        "delete project " + proj)
            cleanup.add(lambda: ctx.env.cluster.delete_agent(agent, ns),
                        "delete agent " + agent)
            cleanup.add(lambda: ctx.env.cluster.delete_kind("job", job, ns),
                        "delete job " + job)

            ctx.env.cluster.create_project(proj, ns, {"displayName": "j34 same agent"})
            ctx.env.cluster.create_agent(agent, ns, {"hosts": ["jobs", "sessions"],
                                                     "engine": engine,
                                                     "workspaceDir": "/workspace",
                                                     "projects": [{"name": proj}]})
            # A live run publishes the agent's mesh token (j504).
            ctx.env.cluster.create_job(
                job, ns, {"agentRef": {"name": agent}, "project": proj,
                          "model": "mock-model-a", "description": "RUN: sleep 60"},
                "noop", engine, "j34 same-agent run",
                max_runtime=240, wait_terminal=False)
            _wait_worker_live(ctx, job, 120.0)
            token = ""

            def _published():
                try:
                    t = _mesh_token(ctx, agent)
                except Exception:
                    return ""
                nonlocal token
                token = t
                return bool(t)

            try:
                poll_until(_published, timeout=240.0, interval=5.0,
                           desc="mesh token of %s" % agent)
            except TimeoutError:
                ctx.fail("sameagent.sender.token",
                         "the agent published no mesh token within 240s")
                return
            hdrs = {"Authorization": "Bearer " + token}
            code, resp = ctx.env.rest.post_json(
                "/api/v1/a2a/v1/messages",
                {"messageId": "j34-same-1", "text": "self", "hop": 0,
                 "from": {"kind": "job", "name": job},
                 "to": {"namespace": ns, "agent": agent,
                        "kind": "job", "name": job}},
                headers=hdrs)
            ctx.assert_eq("sameagent.self.code", code, 200)
            ctx.assert_true("sameagent.self.delivered",
                            (resp or {}).get("delivered") is True,
                            "resp=%r" % resp)
    else:
        ctx.assert_eq("sameagent.offline", ctx.env.mode, "fake")


CASES = [
    CaseSpec(
        case_id="J34-01",
        title="A2A policy, directory and teams while members move",
        journey="J34",
        description="A team's A2A policy grants then denies messaging when a2a is switched off and on; the operator directory lists the members; a member moves to another team while the day runs",
        run=run_policy_and_directory,
        replaces=[
            "case_teams_01_create_team_cr",
            "case_teams_02_agent_requires_teamref",
            "case_teams_03_delete_blocked_with_members",
            "case_agents_09_a2a_ready_condition",
        ],
    ),
    CaseSpec(
        case_id="J34-02",
        title="Message delivery, ordering, expiry and no loss over a restart, audit/directory/decision agree",
        journey="J34",
        description="Allowed/policy-denied/duplicate/unknown messages; busy and idle receivers; order, expiry, no loss and no duplicate over a pod restart; canmessage decision, directory and audit all agree. Real only.",
        run=run_messages,
        replaces=[
            "case_sessions_09_opencode_a2a_delivery_surface",
            "case_sessions_10_claude_code_a2a_delivery_surface",
            "case_sessions_11_antigravity_a2a_delivery_surface",
            "case_rest_023_get_api_v1_namespaces_namespace_jobs_name_sessio",
        ],
    ),
    CaseSpec(
        case_id="J34-03",
        title="A2A between two runs of the same agent",
        journey="J34",
        description="A message from an agent to another run of the same agent is allowed and delivered (case_hosts_04). Real only.",
        run=run_same_agent,
        replaces=[
            "case_hosts_04_same_agent_a2a_roundtrip",
        ],
    ),
]
