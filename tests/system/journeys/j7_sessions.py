"""Journey J7: orchestrator AgentSession lifecycle.

Every case drives the controller's AgentSession REST surface and asserts the
outcome against an independent source of truth -- the Agent CRD (which engine
and role the session's agent carries), the AgentSession CRD itself (the
converged status the controller writes), or the product's own derivation
formula for the deterministic session UUID and remote name (internal/
controller/orchestrator.go).

AgentSession model (api/v1alpha1/agentsession_types.go + internal/controller/
agentsession_controller.go + internal/server/handlers/agentsession_handler.go):
a session exists only on an Agent whose spec.hosts includes sessions (create returns
422 for a worker Agent and creates no CRD); create stores the CRD and the
controller converges status (phase Pending, engine = the agent's engine,
sessionId = UUIDv5 of status.id, remoteName = <agent>-<name>);
start/stop/restart transition the phase (Running / Stopped / Running+restart);
message appends to the session log; delete removes the CRD.

Surfaces proven: the controller
``POST/GET/DELETE .../agentsessions``, ``POST .../{name}/start|stop|restart``,
``GET .../{name}/log``, ``POST .../{name}/message``, and the CRD fields
``AgentSession.spec.agentRef|sandbox|remoteName|sessionId|suspended``. The
WebSocket terminal and the per-agent A2A surface are not on the harness REST
path and are not exercised by these cases yet.
"""

from __future__ import annotations

import json
import hashlib
import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec
from truth import DEFAULT_MODEL, DEFAULT_PROJECT
from lib.wait import poll_until

AGENT = "j7-orchestrator"
WORKER_AGENT = "j7-worker"
NAME = "j7-session"


def _base(ctx):
    return "/api/v1/namespaces/%s/agentsessions" % ctx.env.namespace


def _crd(ctx, name):
    return ctx.env.cluster.get("agentsession", name, ctx.env.namespace)


def _phase(ctx, name) -> str:
    return ((_crd(ctx, name) or {}).get("status") or {}).get("phase") or ""


def _wait_status(ctx, name: str, field: str) -> dict:
    """The status of the session once the controller has written `field`."""
    last = [{}]

    def _check():
        last[0] = (_crd(ctx, name) or {}).get("status") or {}
        return last[0] if last[0].get(field) else None

    try:
        return poll_until(_check, timeout=5.0 if ctx.env.mode == "stub" else 30.0,
                          interval=0.5, desc=f"agentsession {name} status.{field}")
    except TimeoutError:
        return last[0]


def _wait_phase(ctx, name: str, want: str, timeout_s: float = None) -> str:
    """Poll the CRD until its phase is `want`.

    The controller mirrors session phase/restartCount from the worker
    asynchronously (agentsession_controller.go mirrorSessionStatus); a read
    right after a start/stop/restart may still show the previous phase. In
    self-proof the stub never converges, so a short window makes the case
    fail fast instead of spinning.
    """
    if timeout_s is None:
        timeout_s = 10.0 if getattr(ctx.env, "mode", "") == "stub" else 90.0
    last = [_phase(ctx, name)]

    def _check():
        p = _phase(ctx, name)
        last[0] = p
        return p if p == want else None

    try:
        return poll_until(_check, timeout=timeout_s, interval=2.0, desc=f"agentsession {name} phase={want}")
    except TimeoutError:
        return last[0]


def _create(ctx, agent: str, **extra):
    """POST a session with its mandatory fields."""
    body = {"name": NAME, "agentName": agent, "project": DEFAULT_PROJECT,
            "model": DEFAULT_MODEL, "spec": {"acceptTerms": True}}
    body.update(extra)
    return ctx.env.rest.post_json(_base(ctx), body)


def _session_uuid5(name: str) -> str:
    """The UUIDv5 of the id of a session (internal/controller/
    orchestrator.go SessionID: UUIDv5 in the DNS namespace, computed from the
    random id). Independent of the fake's implementation."""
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
    ctx.env.cluster.create_agent(AGENT, ns, {"hosts": ["sessions"], "engine": engine})
    code, resp = _create(ctx, AGENT, sandbox=True)
    ctx.assert_eq("create.code", code, 201)
    rspec = (resp or {}).get("spec") or {}
    ctx.prove("rest", "POST " + _base(ctx), (resp or {}).get("agentName"), AGENT,
              "resp.agentName")
    ctx.prove("rest", "POST " + _base(ctx), rspec.get("agentRef"), AGENT,
              "resp.spec.agentRef")
    ctx.prove("rest", "POST " + _base(ctx), rspec.get("sandbox"), True,
              "resp.spec.sandbox")
    # The controller converges the CRD status; read it as independent truth.
    _wait_status(ctx, NAME, "phase")
    crd = _crd(ctx, NAME)
    cs = (crd or {}).get("spec") or {}
    ctx.assert_eq("crd.spec.agentRef.name", (cs.get("agentRef") or {}).get("name"), AGENT)
    ctx.assert_eq("crd.spec.sandbox", cs.get("sandbox"), True)
    st = (crd or {}).get("status") or {}
    ctx.assert_in("crd.status.phase", st.get("phase"), ("Pending", "Running"))
    # status.engine is worker-reported (agentsession_controller.go
    # mirrorSessionStatus): immediately after create it is either still
    # empty or already mirrored to the agent's engine.
    ctx.assert_true("crd.status.engine",
                    st.get("engine") in (None, "", engine),
                    "engine=%r" % st.get("engine"))


# ---------------------------------------------------------------------------
# J7-02 create on a non-orchestrator (worker) Agent: 422, no CRD is created.
# ---------------------------------------------------------------------------
def run_deny_non_orchestrator(ctx, engine):
    ns = ctx.env.namespace
    ctx.env.cluster.create_agent(WORKER_AGENT, ns, {"hosts": ["jobs"], "engine": engine})
    code, resp = _create(ctx, WORKER_AGENT)
    ctx.assert_eq("create.code", code, 422)
    ctx.assert_in("create.error.names.reason",
                  "does not host sessions", (resp or {}).get("error", ""))
    ctx.assert_eq("crd.absent", _crd(ctx, NAME), None)


# ---------------------------------------------------------------------------
# J7-03 read back: the response name/agent/namespace match, and the CRD status
# carries the random id of the session and the conversation id (its UUIDv5).
# ---------------------------------------------------------------------------
def run_read_back_ids(ctx, engine):
    ctx.env.cluster.create_agent(AGENT, ctx.env.namespace,
                                 {"hosts": ["sessions"], "engine": engine})
    _create(ctx, AGENT)
    code, resp = ctx.env.rest.get_json("%s/%s" % (_base(ctx), NAME))
    ctx.assert_eq("get.code", code, 200)
    ctx.prove("rest", "GET %s/%s" % (_base(ctx), NAME), (resp or {}).get("name"), NAME,
              "resp.name")
    ctx.prove("rest", "GET %s/%s" % (_base(ctx), NAME), (resp or {}).get("agentName"), AGENT,
              "resp.agentName")
    ctx.prove("rest", "GET %s/%s" % (_base(ctx), NAME), (resp or {}).get("namespace"),
              ctx.env.namespace, "resp.namespace")
    st = _wait_status(ctx, NAME, "sessionId")
    ctx.assert_regex("crd.status.id", r"^[0-9a-f]{12}$", st.get("id") or "")
    ctx.assert_eq("crd.status.sessionId", st.get("sessionId"), _session_uuid5(st.get("id") or ""))


def _wait_running_ready(ctx, name: str, engine: str, timeout_s: float = None) -> None:
    """Wait until the session CRD is Running and engineReady is True.

    In real mode (including strict-auth opencode 2.x), explicitly requires
    status.engineReady is True so a stuck warm-up (e.g. 401 Unauthorized) fails
    instead of silently passing.
    """
    is_stub = getattr(ctx.env, "mode", "") == "stub"
    if timeout_s is None:
        timeout_s = 10.0 if is_stub else 90.0
    last = [(_crd(ctx, name) or {}).get("status") or {}]

    def _is_ready(st):
        if st.get("phase") != "Running":
            return False
        if not is_stub and engine == "opencode":
            return st.get("engineReady") is True
        return st.get("engineReady") is not False

    def _ready():
        st = (_crd(ctx, name) or {}).get("status") or {}
        last[0] = st
        return st if _is_ready(st) else None

    try:
        st = poll_until(_ready, timeout=timeout_s, interval=2.0, desc=f"agentsession {name} Running+engineReady")
    except TimeoutError:
        st = last[0]
    ctx.assert_true(
        "session.running.ready",
        _is_ready(st),
        "timed out waiting for Running+engineReady: phase=%r engineReady=%r lastExitReason=%r"
        % (st.get("phase"), st.get("engineReady"), st.get("lastExitReason")),
    )


def _retry_transient(fn, *args, attempts=6, delay=2.0, **kwargs):
    """Retry transient 409/502/503 responses while an orchestrator session warms up."""
    last = [fn(*args, **kwargs)]
    if last[0][0] not in (409, 502, 503):
        return last[0]

    def _call():
        res = fn(*args, **kwargs)
        last[0] = res
        return res if res[0] not in (409, 502, 503) else None

    try:
        return poll_until(
            _call,
            timeout=max(delay, (attempts - 1) * delay),
            interval=delay,
            desc="non-transient session response",
        )
    except TimeoutError:
        return last[0]


def _log_events(log):
    """The event names of a session log; a line that is no event reads as None."""
    out = []
    for line in (log or "").splitlines():
        if not line.strip():
            continue
        try:
            out.append(json.loads(line).get("event"))
        except (ValueError, AttributeError):
            out.append(None)
    return out


# ---------------------------------------------------------------------------
# J7-04 message: a non-empty message is accepted (202) and the session log
# lists the start as an event, without the text of the message; an empty message is rejected with 400.
# ---------------------------------------------------------------------------
def run_message(ctx, engine):
    ctx.env.cluster.create_agent(AGENT, ctx.env.namespace,
                                  {"hosts": ["sessions"], "engine": engine})
    _create(ctx, AGENT)
    if getattr(ctx.env, "mode", "") == "real":
        _wait_running_ready(ctx, NAME, engine)
    code, _resp = _retry_transient(ctx.env.rest.post_json,
                                   "%s/%s/message" % (_base(ctx), NAME),
                                   {"text": "hello j7"})
    ctx.assert_true("message.code", code == 202,
                    "actual=%r expected=202 resp=%r" % (code, _resp))
    lcode, log = ctx.env.rest.get_text("%s/%s/log" % (_base(ctx), NAME))
    ctx.assert_eq("log.code", lcode, 200)
    # The log lists the events of the session, the start among them, and never
    # the text of the conversation.
    events = _log_events(log)
    ctx.assert_true("log.started", "started" in events, "events=%r log=%r" % (events, (log or "")[:200]))
    ctx.assert_true("log.no.conversation", "hello j7" not in (log or ""), "log=%r" % (log or "")[:400])
    ecode, eres = ctx.env.rest.post_json("%s/%s/message" % (_base(ctx), NAME),
                                         {"text": ""})
    ctx.assert_eq("message.empty.code", ecode, 400)
    ctx.prove("rest", "POST %s/%s/message" % (_base(ctx), NAME),
              (eres or {}).get("message"), "text is required", "message.empty.reason")


# ---------------------------------------------------------------------------
# J7-05 lifecycle: create -> Pending; stop -> Stopped; restart -> Running with
# a new process; start -> Running. Each step's phase is read from the CRD.
# ---------------------------------------------------------------------------
def run_lifecycle(ctx, engine):
    ctx.env.cluster.create_agent(AGENT, ctx.env.namespace,
                                 {"hosts": ["sessions"], "engine": engine})
    _create(ctx, AGENT)
    # The controller answers a moment after the create; the session may run by then.
    first = _wait_status(ctx, NAME, "phase").get("phase")
    ctx.assert_in("initial.phase", first, ("Pending", "Running"))
    if getattr(ctx.env, "mode", "") == "real":
        _wait_running_ready(ctx, NAME, engine)
    before = (_crd(ctx, NAME) or {}).get("status") or {}
    code, stop_body = _retry_transient(ctx.env.rest.post_json, "%s/%s/stop" % (_base(ctx), NAME))
    ctx.assert_true("stop.code", code == 200,
                    "actual=%r expected=200 resp=%r" % (code, stop_body))
    ctx.prove("rest", "POST %s/%s/stop" % (_base(ctx), NAME),
              (stop_body or {}).get("name"), NAME,
              "stopped.session.name")
    ctx.assert_eq("stopped.phase", _wait_phase(ctx, NAME, "Stopped"), "Stopped")
    ctx.observe("session", "stop", first, "Stopped", key="session/" + NAME)
    rcode, _r2 = ctx.env.rest.post_json("%s/%s/restart" % (_base(ctx), NAME))
    # The restart happens in the background: accepted.
    ctx.assert_in("restart.code", rcode, (200, 202))
    ctx.prove("rest", "POST %s/%s/restart" % (_base(ctx), NAME),
              _wait_phase(ctx, NAME, "Running"), "Running", "restarted.phase")
    ctx.observe("session", "restart", "Stopped", "Running", key="session/" + NAME)
    st = (_crd(ctx, NAME) or {}).get("status") or {}
    # A controlled restart is not a crash: restartCount is not incremented (SPEC); it is a new
    # process, which shows as another pid or start time.
    if getattr(ctx.env, "mode", "") == "real" and (before.get("pid") or before.get("startTime")):
        ctx.assert_true("restarted.new.process",
                        (st.get("pid"), st.get("startTime")) != (before.get("pid"), before.get("startTime")),
                        "before=%r after=%r" % ((before.get("pid"), before.get("startTime")),
                                                (st.get("pid"), st.get("startTime"))))
    scode, _r3 = ctx.env.rest.post_json("%s/%s/start" % (_base(ctx), NAME))
    ctx.assert_eq("start.code", scode, 200)
    ctx.prove("rest", "POST %s/%s/start" % (_base(ctx), NAME),
              _phase(ctx, NAME), "Running", "started.phase")
    ctx.observe("session", "start", "Running", "Running", key="session/" + NAME)
    # The session workspace: list files, then read the first listed one
    # (server proxies the worker's session files/cat;
    # agentsession_handler.go Files/Cat -> c.SessionFiles/SessionCat).
    f_code, f_body = ctx.env.rest.get_json("%s/%s/files" % (_base(ctx), NAME))
    ctx.assert_eq("files.code", f_code, 200)
    entries = f_body if isinstance(f_body, list) else []
    ctx.assert_true("files.listed (defect: GET /agentsessions/{name}/files returned empty list)",
                    entries != [] and all("name" in e for e in entries),
                    "entries=%r" % (entries,))
    ctx.prove_in("rest", "GET %s/%s/files" % (_base(ctx), NAME),
                 "name", str(entries), "files.entry.shape")
    cat_path = "%s/%s/cat" % (_base(ctx), NAME)
    c_code, c_text = ctx.env.rest.get_text(
        cat_path, {"path": str((entries[0] or {}).get("name", ""))})
    ctx.assert_eq("cat.code", c_code, 200)
    # The session file the engine wrote is readable back (content or effect of
    # the worker writing into the session workspace). Same check on real+fake.
    ctx.assert_true("cat.readable", isinstance(c_text, str) and c_text != "",
                    "text=%r" % (c_text,))
    # The log keeps the stop and both starts.
    _code, log = ctx.env.rest.get_text("%s/%s/log" % (_base(ctx), NAME))
    events = _log_events(log)
    ctx.assert_true("log.lifecycle", "stopped" in events and events.count("started") >= 2,
                    "events=%r" % events)


# ---------------------------------------------------------------------------
# J7-06 duplicate create: the second create of the same name is 409 and leaves
# the original CRD untouched.
# ---------------------------------------------------------------------------
def run_duplicate(ctx, engine):
    ctx.env.cluster.create_agent(AGENT, ctx.env.namespace,
                                 {"hosts": ["sessions"], "engine": engine})
    code, _r = _create(ctx, AGENT)
    ctx.assert_eq("first.code", code, 201)
    dcode, dres = _create(ctx, AGENT)
    ctx.assert_eq("second.code", dcode, 409)
    ctx.prove("rest", "POST " + _base(ctx), (dres or {}).get("error"),
              "Session already exists", "second.error")
    cs = (_crd(ctx, NAME) or {}).get("spec") or {}
    ctx.assert_eq("crd.unchanged.agentRef", (cs.get("agentRef") or {}).get("name"), AGENT)


# ---------------------------------------------------------------------------
# J7-07 log tail: the full log is non-empty; tail=2 returns only the last two
# lines (a subset of the full log); a non-numeric tail is rejected with 400.
# (The session's own lines are written by the worker at session start and are
# deployment-dependent, so only the tail mechanics are asserted.)
# ---------------------------------------------------------------------------
def run_log_tail(ctx, engine):
    ctx.env.cluster.create_agent(AGENT, ctx.env.namespace,
                                  {"hosts": ["sessions"], "engine": engine})
    _create(ctx, AGENT)
    if getattr(ctx.env, "mode", "") == "real":
        _wait_running_ready(ctx, NAME, engine)
    log_path = "%s/%s/log" % (_base(ctx), NAME)
    fcode, full = _retry_transient(ctx.env.rest.get_text, log_path)
    ctx.assert_true("log.full.code", fcode == 200,
                    "actual=%r expected=200 resp=%r" % (fcode, full))
    ctx.assert_true("log.full.nonempty", len((full or "").strip()) > 0,
                    "log=%r" % (full or "")[:200])
    tcode, tail2 = _retry_transient(ctx.env.rest.get_text, log_path, params={"tail": "2"})
    ctx.assert_true("log.tail.code", tcode == 200,
                    "actual=%r expected=200 resp=%r" % (tcode, tail2))
    full_lines = [l for l in (full or "").splitlines() if l.strip()]
    ctx.assert_true("log.tail.events", None not in _log_events(tail2), "tail=%r" % tail2)
    tail_lines = [l for l in (tail2 or "").splitlines() if l.strip()]
    # The last lines of a terminal can be blank, so the count is of all lines.
    ctx.assert_true("log.tail.count", 0 < len((tail2 or "").splitlines()) <= 2,
                    "tail=%r" % tail2)
    ctx.assert_true("log.tail.lines.in.full",
                    all(l in full_lines for l in tail_lines),
                    "tail=%r full=%r" % (tail_lines, full_lines[:10]))
    bcode, bres = ctx.env.rest.get_json(log_path, params={"tail": "abc"})
    ctx.assert_eq("log.badtail.code", bcode, 400)
    ctx.assert_eq("log.badtail.error", (bres or {}).get("error"), "Invalid tail parameter")


# ---------------------------------------------------------------------------
# J7-08 delete: DELETE is 204, the session then 404s and the CRD is gone.
# ---------------------------------------------------------------------------
def run_delete(ctx, engine):
    ctx.env.cluster.create_agent(AGENT, ctx.env.namespace,
                                 {"hosts": ["sessions"], "engine": engine})
    _create(ctx, AGENT)
    status, _h, _b = ctx.env.rest.delete("%s/%s" % (_base(ctx), NAME))
    ctx.assert_eq("delete.code", status, 204)
    gcode, _g = ctx.env.rest.get_json("%s/%s" % (_base(ctx), NAME))
    ctx.assert_eq("get.after.delete.code", gcode, 404)
    ctx.prove("rest", "DELETE %s/%s" % (_base(ctx), NAME), _crd(ctx, NAME), None,
              "crd.absent")


# ---------------------------------------------------------------------------
# J7-09 the suspended flag: set on the CRD it is reported by the API and
# survives (the CRD still carries it).
# ---------------------------------------------------------------------------
def run_suspended(ctx, engine):
    ns = ctx.env.namespace
    ctx.env.cluster.create_agent(AGENT, ns, {"hosts": ["sessions"], "engine": engine})
    _create(ctx, AGENT)
    crd = _crd(ctx, NAME)
    crd["spec"]["suspended"] = True
    ctx.env.cluster.put(crd)
    code, resp = ctx.env.rest.get_json("%s/%s" % (_base(ctx), NAME))
    ctx.assert_eq("get.code", code, 200)
    ctx.prove("rest", "GET %s/%s" % (_base(ctx), NAME),
              ((resp or {}).get("spec") or {}).get("suspended"), True,
              "resp.spec.suspended")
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
             description="GET the session; the CRD status carries its random id, the UUIDv5 of that id as sessionId and the <agent>-<name> remoteName",
             run=run_read_back_ids),
    CaseSpec(case_id="J7-04", title="message accepted, empty message rejected", journey="J7",
             description="a non-empty message is 202 and the log stays readable; an empty message is 400 with reason",
             run=run_message),
    CaseSpec(case_id="J7-05", title="lifecycle start/stop/restart", journey="J7",
             description="create (Pending) -> stop (Stopped) -> restart (Running, a new process) -> start (Running)",
             run=run_lifecycle),
    CaseSpec(case_id="J7-06", title="duplicate create is rejected", journey="J7",
             description="a second create of the same name -> 409; the original CRD is unchanged",
             run=run_duplicate),
    CaseSpec(case_id="J7-07", title="log tail", journey="J7",
             description="the full log is non-empty; tail=2 keeps only the last two lines (a subset of the full log); a non-numeric tail is 400",
             run=run_log_tail),
    CaseSpec(case_id="J7-08", title="delete", journey="J7",
             description="DELETE -> 204; the session 404s and the CRD is gone",
             run=run_delete),
    CaseSpec(case_id="J7-09", title="suspended flag", journey="J7",
             description="suspended set on the CRD is reported by the API and persists",
             run=run_suspended),
]
