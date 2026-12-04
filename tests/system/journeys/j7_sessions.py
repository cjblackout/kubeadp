"""Journey J7: orchestrator AgentSession lifecycle.

Every case drives the controller's AgentSession REST surface and asserts the
outcome against an independent source of truth -- the Agent CRD (which engine
and role the session's agent carries), the AgentSession CRD itself (the
converged status the controller writes), or the product's own derivation
formula for the deterministic session UUID and remote name (internal/
controller/orchestrator.go).

AgentSession model (api/v1alpha1/agentsession_types.go + internal/controller/
agentsession_controller.go + internal/server/handlers/agentsession_handler.go):
a session exists only on an Agent whose spec.role=orchestrator (create returns
422 for a worker Agent and creates no CRD); create stores the CRD and the
controller converges status (phase Pending, engine = the agent's engine,
sessionId = deterministic UUIDv5 of the name, remoteName = <agent>-<name>);
start/stop/restart transition the phase (Running / Stopped / Running+restart);
message appends to the session log; delete removes the CRD.

Surfaces proven (see tests/system/matrix.yaml): the controller
``POST/GET/DELETE .../agentsessions``, ``POST .../{name}/start|stop|restart``,
``GET .../{name}/log``, ``POST .../{name}/message``, and the CRD fields
``AgentSession.spec.agentRef|sandbox|remoteName|sessionId|suspended``. The
WebSocket terminal and the per-agent A2A surface are not on the harness REST
path and stay deferred to KA-106.
"""

from __future__ import annotations

import hashlib

from framework import CaseSpec

AGENT = "j7-orchestrator"
WORKER_AGENT = "j7-worker"
NAME = "j7-session"
ENGINE = "opencode"  # the agent's engine (independent truth for status.engine)


def _base(ctx):
    return "/api/v1/namespaces/%s/agentsessions" % ctx.env.namespace


def _crd(ctx, name):
    return ctx.env.cluster.get("agentsession", name, ctx.env.namespace)


def _session_uuid5(name: str) -> str:
    """The deterministic UUIDv5 of a session name (internal/controller/
    orchestrator.go SessionID: UUIDv5 in the DNS namespace, computed from the
    raw name). Independent of the fake's implementation."""
    h = hashlib.sha1()
    h.update(bytes([0x6b, 0xa7, 0xb8, 0x10, 0x9d, 0xad, 0x11, 0xd1,
                    0x80, 0xb4, 0x00, 0xc0, 0x4f, 0xd4, 0x30, 0xc8]))
    h.update(name.encode("utf-8"))
    b = bytearray(h.digest()[:16])
    b[6] = (b[6] & 0x0f) | 0x50
    b[8] = (b[8] & 0x3f) | 0x80
    return "%s-%s-%s-%s-%s" % (b[0:4].hex(), b[4:6].hex(), b[6:8].hex(),
                               b[8:10].hex(), b[10:16].hex())


# ---------------------------------------------------------------------------
# J7-01 create on an orchestrator Agent: 201, the response mirrors the agent,
# and the converged CRD status carries the agent's engine + phase Pending.
# ---------------------------------------------------------------------------
def run_create_orchestrator(ctx, engine):
    ns = ctx.env.namespace
    ctx.env.cluster.create_agent(AGENT, ns, {"role": "orchestrator", "engine": ENGINE})
    code, resp = ctx.env.rest.post_json(_base(ctx),
                                        {"name": NAME, "agentName": AGENT, "sandbox": True})
    ctx.assert_eq("create.code", code, 201)
    rspec = (resp or {}).get("spec") or {}
    ctx.assert_eq("resp.agentName", (resp or {}).get("agentName"), AGENT)
    ctx.assert_eq("resp.spec.agentRef", rspec.get("agentRef"), AGENT)
    ctx.assert_eq("resp.spec.sandbox", rspec.get("sandbox"), True)
    # The controller converges the CRD status; read it as independent truth.
    crd = _crd(ctx, NAME)
    cs = (crd or {}).get("spec") or {}
    ctx.assert_eq("crd.spec.agentRef.name", (cs.get("agentRef") or {}).get("name"), AGENT)
    ctx.assert_eq("crd.spec.sandbox", cs.get("sandbox"), True)
    st = (crd or {}).get("status") or {}
    ctx.assert_eq("crd.status.phase", st.get("phase"), "Pending")
    ctx.assert_eq("crd.status.engine", st.get("engine"), ENGINE)


# ---------------------------------------------------------------------------
# J7-02 create on a non-orchestrator (worker) Agent: 422, no CRD is created.
# ---------------------------------------------------------------------------
def run_deny_non_orchestrator(ctx, engine):
    ns = ctx.env.namespace
    ctx.env.cluster.create_agent(WORKER_AGENT, ns, {"role": "worker", "engine": ENGINE})
    code, resp = ctx.env.rest.post_json(_base(ctx),
                                        {"name": NAME, "agentName": WORKER_AGENT})
    ctx.assert_eq("create.code", code, 422)
    ctx.assert_in("create.error.mentions.orchestrator",
                  "sessions run on orchestrator agents", (resp or {}).get("Error", ""))
    ctx.assert_eq("crd.absent", _crd(ctx, NAME), None)


# ---------------------------------------------------------------------------
# J7-03 read back: the response name/agent/namespace match, and the CRD status
# carries the deterministic sessionId (UUIDv5 of the name) and remoteName
# (<agent>-<name>) the product derives.
# ---------------------------------------------------------------------------
def run_read_back_ids(ctx, engine):
    ctx.env.cluster.create_agent(AGENT, ctx.env.namespace,
                                 {"role": "orchestrator", "engine": ENGINE})
    ctx.env.rest.post_json(_base(ctx), {"name": NAME, "agentName": AGENT})
    code, resp = ctx.env.rest.get_json("%s/%s" % (_base(ctx), NAME))
    ctx.assert_eq("get.code", code, 200)
    ctx.assert_eq("resp.name", (resp or {}).get("name"), NAME)
    ctx.assert_eq("resp.agentName", (resp or {}).get("agentName"), AGENT)
    ctx.assert_eq("resp.namespace", (resp or {}).get("namespace"), ctx.env.namespace)
    st = (_crd(ctx, NAME) or {}).get("status") or {}
    ctx.assert_eq("crd.status.sessionId", st.get("sessionId"), _session_uuid5(NAME))
    ctx.assert_eq("crd.status.remoteName", st.get("remoteName"), AGENT + "-" + NAME)


# ---------------------------------------------------------------------------
# J7-04 message: a non-empty message is 202 and reaches the session log; an
# empty message is rejected with 400.
# ---------------------------------------------------------------------------
def run_message(ctx, engine):
    ctx.env.cluster.create_agent(AGENT, ctx.env.namespace,
                                 {"role": "orchestrator", "engine": ENGINE})
    ctx.env.rest.post_json(_base(ctx), {"name": NAME, "agentName": AGENT})
    code, _resp = ctx.env.rest.post_json("%s/%s/message" % (_base(ctx), NAME),
                                         {"text": "hello j7"})
    ctx.assert_eq("message.code", code, 202)
    lcode, log = ctx.env.rest.get_text("%s/%s/log" % (_base(ctx), NAME))
    ctx.assert_eq("log.code", lcode, 200)
    ctx.assert_in("log.carries.message", "input: hello j7", log)
    ecode, eres = ctx.env.rest.post_json("%s/%s/message" % (_base(ctx), NAME),
                                         {"text": ""})
    ctx.assert_eq("message.empty.code", ecode, 400)
    ctx.assert_eq("message.empty.reason", (eres or {}).get("Message"), "text is required")


# ---------------------------------------------------------------------------
# J7-05 lifecycle: create -> Pending; stop -> Stopped; restart -> Running with
# restartCount 1; start -> Running. Each step's phase is read from the CRD.
# ---------------------------------------------------------------------------
def run_lifecycle(ctx, engine):
    ctx.env.cluster.create_agent(AGENT, ctx.env.namespace,
                                 {"role": "orchestrator", "engine": ENGINE})
    ctx.env.rest.post_json(_base(ctx), {"name": NAME, "agentName": AGENT})
    ctx.assert_eq("initial.phase", ((_crd(ctx, NAME) or {}).get("status") or {}).get("phase"),
                  "Pending")
    code, _r = ctx.env.rest.post_json("%s/%s/stop" % (_base(ctx), NAME))
    ctx.assert_eq("stop.code", code, 200)
    ctx.assert_eq("stopped.phase", ((_crd(ctx, NAME) or {}).get("status") or {}).get("phase"),
                  "Stopped")
    rcode, _r2 = ctx.env.rest.post_json("%s/%s/restart" % (_base(ctx), NAME))
    ctx.assert_eq("restart.code", rcode, 200)
    st = (_crd(ctx, NAME) or {}).get("status") or {}
    ctx.assert_eq("restarted.phase", st.get("phase"), "Running")
    ctx.assert_eq("restarted.restartCount", st.get("restartCount"), 1)
    scode, _r3 = ctx.env.rest.post_json("%s/%s/start" % (_base(ctx), NAME))
    ctx.assert_eq("start.code", scode, 200)
    ctx.assert_eq("started.phase", ((_crd(ctx, NAME) or {}).get("status") or {}).get("phase"),
                  "Running")


# ---------------------------------------------------------------------------
# J7-06 duplicate create: the second create of the same name is 409 and leaves
# the original CRD untouched.
# ---------------------------------------------------------------------------
def run_duplicate(ctx, engine):
    ctx.env.cluster.create_agent(AGENT, ctx.env.namespace,
                                 {"role": "orchestrator", "engine": ENGINE})
    code, _r = ctx.env.rest.post_json(_base(ctx), {"name": NAME, "agentName": AGENT})
    ctx.assert_eq("first.code", code, 201)
    dcode, dres = ctx.env.rest.post_json(_base(ctx), {"name": NAME, "agentName": AGENT})
    ctx.assert_eq("second.code", dcode, 409)
    ctx.assert_eq("second.error", (dres or {}).get("Error"), "Session already exists")
    cs = (_crd(ctx, NAME) or {}).get("spec") or {}
    ctx.assert_eq("crd.unchanged.agentRef", (cs.get("agentRef") or {}).get("name"), AGENT)


# ---------------------------------------------------------------------------
# J7-07 log tail: the full log carries the first bootstrap line; tail=2 keeps
# only the last two lines (drops the first, keeps the last); a non-numeric
# tail is rejected with 400.
# ---------------------------------------------------------------------------
def run_log_tail(ctx, engine):
    ctx.env.cluster.create_agent(AGENT, ctx.env.namespace,
                                 {"role": "orchestrator", "engine": ENGINE})
    ctx.env.rest.post_json(_base(ctx), {"name": NAME, "agentName": AGENT})
    log_path = "%s/%s/log" % (_base(ctx), NAME)
    fcode, full = ctx.env.rest.get_text(log_path)
    ctx.assert_eq("log.full.code", fcode, 200)
    ctx.assert_in("log.full.has.first", "session bootstrap", full)
    tcode, tail2 = ctx.env.rest.get_text(log_path, params={"tail": "2"})
    ctx.assert_eq("log.tail.code", tcode, 200)
    ctx.assert_not_in("log.tail.drops.first", "session bootstrap", tail2)
    ctx.assert_in("log.tail.has.last", "session ready", tail2)
    bcode, bres = ctx.env.rest.get_json(log_path, params={"tail": "abc"})
    ctx.assert_eq("log.badtail.code", bcode, 400)
    ctx.assert_eq("log.badtail.error", (bres or {}).get("Error"), "Invalid tail parameter")


# ---------------------------------------------------------------------------
# J7-08 delete: DELETE is 204, the session then 404s and the CRD is gone.
# ---------------------------------------------------------------------------
def run_delete(ctx, engine):
    ctx.env.cluster.create_agent(AGENT, ctx.env.namespace,
                                 {"role": "orchestrator", "engine": ENGINE})
    ctx.env.rest.post_json(_base(ctx), {"name": NAME, "agentName": AGENT})
    status, _h, _b = ctx.env.rest.delete("%s/%s" % (_base(ctx), NAME))
    ctx.assert_eq("delete.code", status, 204)
    gcode, _g = ctx.env.rest.get_json("%s/%s" % (_base(ctx), NAME))
    ctx.assert_eq("get.after.delete.code", gcode, 404)
    ctx.assert_eq("crd.absent", _crd(ctx, NAME), None)


# ---------------------------------------------------------------------------
# J7-09 the suspended flag: set on the CRD it is reported by the API and
# survives (the CRD still carries it).
# ---------------------------------------------------------------------------
def run_suspended(ctx, engine):
    ns = ctx.env.namespace
    ctx.env.cluster.create_agent(AGENT, ns, {"role": "orchestrator", "engine": ENGINE})
    ctx.env.rest.post_json(_base(ctx), {"name": NAME, "agentName": AGENT})
    crd = _crd(ctx, NAME)
    crd["spec"]["suspended"] = True
    ctx.env.cluster.put(crd)
    code, resp = ctx.env.rest.get_json("%s/%s" % (_base(ctx), NAME))
    ctx.assert_eq("get.code", code, 200)
    ctx.assert_eq("resp.spec.suspended", ((resp or {}).get("spec") or {}).get("suspended"), True)
    cs = (_crd(ctx, NAME) or {}).get("spec") or {}
    ctx.assert_eq("crd.spec.suspended", cs.get("suspended"), True)


CASES = [
    CaseSpec(case_id="J7-01", title="create on an orchestrator agent", journey="J7",
             description="POST create on an orchestrator agent -> 201; the CRD converges to phase Pending with the agent's engine",
             run=run_create_orchestrator),
    CaseSpec(case_id="J7-02", title="deny create on a worker agent", journey="J7",
             description="POST create on a worker (non-orchestrator) agent -> 422 and no CRD",
             run=run_deny_non_orchestrator),
    CaseSpec(case_id="J7-03", title="read back + deterministic ids", journey="J7",
             description="GET the session; the CRD status carries the deterministic UUIDv5 sessionId and the <agent>-<name> remoteName",
             run=run_read_back_ids),
    CaseSpec(case_id="J7-04", title="message reaches the log", journey="J7",
             description="a non-empty message is 202 and appears in the session log; an empty message is 400",
             run=run_message),
    CaseSpec(case_id="J7-05", title="lifecycle start/stop/restart", journey="J7",
             description="create (Pending) -> stop (Stopped) -> restart (Running, restartCount 1) -> start (Running)",
             run=run_lifecycle),
    CaseSpec(case_id="J7-06", title="duplicate create is rejected", journey="J7",
             description="a second create of the same name -> 409; the original CRD is unchanged",
             run=run_duplicate),
    CaseSpec(case_id="J7-07", title="log tail", journey="J7",
             description="the full log carries the first line; tail=2 keeps only the last two; a non-numeric tail is 400",
             run=run_log_tail),
    CaseSpec(case_id="J7-08", title="delete", journey="J7",
             description="DELETE -> 204; the session 404s and the CRD is gone",
             run=run_delete),
    CaseSpec(case_id="J7-09", title="suspended flag", journey="J7",
             description="suspended set on the CRD is reported by the API and persists",
             run=run_suspended),
]
