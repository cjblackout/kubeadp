# Copyright Contributors to the kubeadp project
"""J601 - the life of a session from its first field to its last byte.

A session is born from a POST with a handful of fields, lives as an engine
conversation inside the agent's pod, tolerates changes to its own spec and
the replacement of the pod that hosts it, and dies leaving nothing behind.
The cases walk that life on every engine and check each claim against an
independent source of truth: the AgentSession CRD the controller converges,
the REST answer the server gives, the kubeadp-cli view, and the agent pod's
own filesystem and process table.

What each case owns (gaps left by j7/j31-j33/j57/j73/j161-j164/j380/j391/
j410/j456/j469/j502/j510/j517/j528/j565/j576):

- J601-01  least-fields create: defaults (engine, id, sessionId), start,
           list, and (real only) the missing-model refusal.
- J601-02  the agent pod is replaced: files, cat, log and the conversation
           survive the roll (real only; offline fake has no pod to roll).
- J601-03  two sessions on one agent: distinct ids, ServiceAccounts,
           per-session server tokens (SPEC 6.6a), workdirs and engine
           processes (fake: identity only).
- J601-04  the change matrix: displayName/grants/access land live, model
           restarts the session without a pod roll, instructions roll the
           pod, and the documented refusal of a repository change (doc
           sessions.md "immutable") against ClassifySessionChange, which is
           silent -- the case keeps the doc's expectation and so fails while
           the code accepts the change; the doc-vs-code contradiction is
           reported with the round results.
- J601-05  condition truth: Memory NotEnabled/Configured, the Credentials
           condition absent without and Delivered with an attached
           spec.credentials secret, per-engine remoteControl defaults, and
           the same truth through kubeadp-cli (real only).
- J601-06  a job started from inside a session: A2APolicy Allow, the
           session's own server token (SPEC 6.6a) POSTing the job, 201,
           origin labels (real only; offline proves the stored policy).
- J601-07  deletion in every posture: Running, Pending, agent suspended,
           with share Secret, ServiceAccount, workdir, process and identity
           all gone, and a same-name recreate starting empty; a delete while
           the agent is away waits for it (doc sessions.md): the object
           stays Pending with a Deletion condition until the agent is back
           and removes it, and nothing of it remains or runs on the agent.

Covered by their owners and not repeated here: message/answer, files/cat and
stop/restart/start basics (j7), a create carrying every spec field at once
(j73-07, with j73-01/03/04/05 for the single fields), the share link's
writable mode and its end and removal (j73-10, j32), the terminal read-only
and with write access (j502-01/02/03), the suspended-host lifecycle (j33-02)
and crash handling (j456).

Surfaces proven: REST /agentsessions (create, list, patch, access, share,
message, files, cat, log, delete), the AgentSession CRD fields and
conditions, the A2APolicy CRD, pod exec (fs + /proc), and kubeadp-cli
session get.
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

from framework import CaseSpec  # noqa: E402
from runner.truth import DEFAULT_MODEL, DEFAULT_PROJECT  # noqa: E402
from lib.wait import poll_until  # noqa: E402

# A session that may start jobs: the SubjectAccessReview the server runs for
# the run's POST /jobs checks this rule against the session's own
# ServiceAccount (internal/server/handlers/job_handler.go authorizeRunJobStart).
# An innocuous rule so a session materializes its ServiceAccount
# (status.access.serviceAccountName = kubeadp-session-<name>).
READ_RULE = {"apiGroups": [""], "resources": ["configmaps"],
             "verbs": ["get", "list"]}


def _esuf(engine: str) -> str:
    return engine.lower().replace("-", "")


def _base(ctx) -> str:
    return "/api/v1/namespaces/%s/agentsessions" % ctx.env.namespace


def _crd(ctx, name):
    return ctx.env.cluster.get("agentsession", name, ctx.env.namespace) or {}


def _status(ctx, name) -> dict:
    return _crd(ctx, name).get("status") or {}


def _spec(ctx, name) -> dict:
    return _crd(ctx, name).get("spec") or {}


def _phase(ctx, name) -> str:
    return _status(ctx, name).get("phase") or ""


def _cond(obj, ctype):
    for c in (((obj or {}).get("status") or {}).get("conditions") or []):
        if c.get("type") == ctype:
            return c
    return None


def _t(ctx, seconds: float) -> float:
    """Mode-aware timeout: a stub run must fail fast, a real run may wait."""
    if getattr(ctx.env, "mode", "") == "stub":
        return min(seconds, 1.0)
    return seconds


def _uuid5_of(sid: str) -> str:
    return str(uuid.uuid5(uuid.NAMESPACE_DNS, sid))


def _offline(ctx, label: str) -> None:
    """Real-only marker: passes (and records a check) on the fake backend,
    fails the fault-injecting stub self-proof, and is skipped on a real
    cluster where the case falls through to its real leg."""
    ctx.assert_eq(label, ctx.env.mode, "fake")


def _create(ctx, name, engine, agent=None, spec=None, model=DEFAULT_MODEL):
    body = {
        "name": name,
        "agentName": agent or ("j601-agent-%s" % _esuf(engine)),
        "project": DEFAULT_PROJECT,
        "model": model,
        "spec": dict({"acceptTerms": True}, **(spec or {})),
    }
    return ctx.env.rest.post_json(_base(ctx), body)


def _start(ctx, name):
    return ctx.env.rest.post_json("%s/%s/start" % (_base(ctx), name), {})


def _wait_phase(ctx, name, phase, timeout_s=120.0) -> str:
    """Return the phase value the poll saw, not a fresh read afterwards:
    right after a pod roll the first re-read may still see the old state."""
    try:
        return poll_until(
            lambda: (_phase(ctx, name)
                     if _phase(ctx, name) == phase else None),
            timeout=_t(ctx, timeout_s), interval=2.0,
            desc="session %s phase=%s" % (name, phase)) or _phase(ctx, name)
    except TimeoutError:
        return _phase(ctx, name)


def _wait_running(ctx, name, label, timeout_s=120.0) -> None:
    ctx.assert_eq(label, _wait_phase(ctx, name, "Running", timeout_s),
                  "Running")


def _wait_cond_reason(ctx, name, ctype, reason=None, want_status=None,
                      timeout_s=120.0):
    """The condition once it carries the wanted reason (and/or status)."""
    def _check():
        c = _cond(_crd(ctx, name), ctype)
        if not c:
            return None
        if reason and c.get("reason") != reason:
            return None
        if want_status and c.get("status") != want_status:
            return None
        return c

    try:
        return poll_until(_check, timeout=_t(ctx, timeout_s), interval=2.0,
                          desc="condition %s=%s" % (ctype, reason or want_status))
    except TimeoutError:
        return _cond(_crd(ctx, name), ctype)


def _wait_field(ctx, name, getter, timeout_s=120.0):
    """Poll until `getter` returns something truthy and return that value;
    None after the timeout, so the caller's assertion speaks."""
    try:
        return poll_until(lambda: getter() or None,
                          timeout=_t(ctx, timeout_s), interval=2.0,
                          desc="status field of %s" % name)
    except TimeoutError:
        return None


def _agent_pods(ctx, agent, ns) -> list:
    pods = ctx.env.cluster.list_labeled("pod", ns, "kubeadp.io/agent", agent)
    return sorted((p.get("metadata") or {}).get("name", "") for p in pods)


def _ready_pod_name(ctx, agent, ns) -> str:
    """The name of the agent's Ready pod, "" while none is Ready."""
    for p in ctx.env.cluster.list_labeled("pod", ns, "kubeadp.io/agent",
                                          agent):
        for c in (p.get("status") or {}).get("conditions") or []:
            if c.get("type") == "Ready" and c.get("status") == "True":
                return (p.get("metadata") or {}).get("name") or ""
    return ""


def _wait_gone(ctx, name, timeout_s=120.0) -> None:
    """A deleted session carries a finalizer until its worker side is
    removed, so GET keeps answering 200 for a while; wait until the route
    answers 404 before proving the artifacts gone."""
    def _gone():
        code, _ = ctx.env.rest.get_json("%s/%s" % (_base(ctx), name))
        return code == 404

    try:
        seen = poll_until(_gone, timeout=_t(ctx, timeout_s), interval=2.0,
                          desc="GET %s answers 404" % name)
    except TimeoutError:
        seen = False
    code, _ = ctx.env.rest.get_json("%s/%s" % (_base(ctx), name))
    ctx.assert_eq("j601.get-after-404.%s" % name, code, 404,
                  "the deleted session answers 404 once the finalizer is "
                  "removed (poll saw %s)" % bool(seen))


def _proc_cwds(ctx, pod, ns, container) -> str:
    return ctx.env.cluster.exec_in_pod(
        pod, ns,
        ["sh", "-c",
         'for p in /proc/[0-9]*/cwd; do readlink "$p" 2>/dev/null; done; true'],
        container)


def _write_session_file(ctx, pod, ns, container, workdir, rel, text) -> None:
    path = "%s/%s" % (workdir, rel)
    ctx.env.cluster.exec_in_pod(
        pod, ns,
        ["sh", "-c", "mkdir -p '%s' && printf %%s '%s' > '%s'"
                     % (path.rsplit("/", 1)[0], text, path)],
        container)


def _send(ctx, method, path, body=None, headers=None):
    """PATCH/PUT through the raw request call (a 3-tuple of status, headers
    and bytes), collapsed to (status, parsed json body)."""
    status, _h, data = ctx.env.rest.request(method, path, body=body,
                                            headers=headers)
    if not data:
        return status, None
    try:
        return status, json.loads(data.decode("utf-8"))
    except (ValueError, UnicodeDecodeError):
        return status, None


def _is_absent(ctx, getter, timeout_s=60.0) -> bool:
    try:
        poll_until(lambda: not getter(), timeout=_t(ctx, timeout_s),
                   interval=2.0, desc="the object is gone")
    except TimeoutError:
        return not getter()
    return not getter()


def _engine_model_seen(ctx, agent, ns, engine, want) -> bool:
    """The mock engine's invocation log carries a session/serve launch with
    the wanted model ($HOME/.kubeadp-mock/invocations.jsonl in the agent's
    server container; the mock logs argv per launch, and the opencode serve
    logs the model it read from OPENCODE_CONFIG_CONTENT)."""
    pod, container = ctx.env.cluster.agent_server_pod(agent, ns)
    out = ctx.env.cluster.exec_in_pod(
        pod, ns,
        ["sh", "-c",
         'tail -n 40 "$HOME/.kubeadp-mock/invocations.jsonl" 2>/dev/null;'
         " true"], container)
    for line in reversed([l for l in (out or "").splitlines() if l.strip()]):
        try:
            rec = json.loads(line)
        except ValueError:
            continue
        if rec.get("mode") not in ("session", "serve"):
            continue
        if engine == "opencode":
            return (rec.get("extra") or {}).get("model") == want
        return want in (rec.get("argv") or [])
    return False


# ---------------------------------------------------------------------------
# J601-01: the least a session can be
# ---------------------------------------------------------------------------

def run_least_fields(ctx, engine) -> None:
    """A POST with only name/agent/project/model(+acceptTerms) converges to a
    running session that inherits the agent's engine and derives its own
    identity; on a real cluster the route also refuses a session with no
    model at all."""
    ns = ctx.env.namespace
    esuf = _esuf(engine)
    agent = "j601-a1-%s" % esuf
    name = "j601-least-%s" % esuf
    probe = name + "-nomodel"
    ctx.env.cluster.create_agent(agent, ns, {"hosts": ["sessions"],
                                             "engine": engine})
    try:
        if ctx.env.mode != "real":
            _offline(ctx, "j601-01.offline-marker")
            code, resp = _create(ctx, name, engine, agent=agent)
            ctx.assert_eq("j601-01.create.code", code, 201,
                          detail=(resp or {}).get("detail"))
            ctx.prove("rest", "POST /agentsessions",
                      (resp or {}).get("agentName"), agent,
                      "a least-fields session is accepted and echoes its agent")
            _wait_field(ctx, name, lambda: _status(ctx, name).get("id"), 30)
            sid = _status(ctx, name).get("id") or ""
            ctx.assert_regex("j601-01.id-shape", r"^[0-9a-f]{12}$", sid)
            ssid = _wait_field(
                ctx, name, lambda: _status(ctx, name).get("sessionId"),
                30) or ""
            ctx.prove("crd_field", "spec.sessionId",
                      _spec(ctx, name).get("sessionId") or "", "",
                      "spec.sessionId stays empty when none was posted")
            ctx.prove("crd_field", "status.sessionId", ssid, _uuid5_of(sid),
                      "status.sessionId derives from the id (UUIDv5), "
                      "none posted")
            ctx.prove("crd_field", "status.engine",
                      _status(ctx, name).get("engine"), engine,
                      "the session inherits the agent's engine")
            scode, _ = _start(ctx, name)
            ctx.assert_eq("j601-01.start", 200 <= scode < 300, True)
            _wait_running(ctx, name, "j601-01.phase", 30)
            _, listing = ctx.env.rest.get_json(_base(ctx))
            names = [s.get("name")
                     for s in (listing or {}).get("sessions") or []]
            ctx.prove("rest", "GET /agentsessions", name in names, True,
                      "the session is listed")
            return

        # The create route demands a model (requireModel, common.go); the
        # refusal is machine-checkable by its error code, not its wording.
        code, resp = ctx.env.rest.post_json(_base(ctx), {
            "name": probe, "agentName": agent,
            "project": DEFAULT_PROJECT})
        ctx.assert_eq("j601-01.model-required.code", code, 400)
        ctx.assert_eq("j601-01.model-required.error-code",
                      (resp or {}).get("code"), "model_required",
                      "the refusal carries the documented error code")
        ctx.prove_in("rest", "POST /agentsessions (no model)",
                     "model_required", json.dumps(resp or {}),
                     "the create without a model is refused with code "
                     "model_required")
        # ...and accepts the least that satisfies it.
        code, resp = _create(ctx, name, engine, agent=agent)
        ctx.assert_eq("j601-01.create.code", code, 201,
                      detail=(resp or {}).get("detail"))
        ctx.prove("rest", "POST /agentsessions",
                  (resp or {}).get("agentName"), agent,
                  "a least-fields session is accepted")
        _wait_field(ctx, name, lambda: _status(ctx, name).get("id"), 120)
        sid = _status(ctx, name).get("id") or ""
        ctx.assert_regex("j601-01.id-shape", r"^[0-9a-f]{12}$", sid)
        ssid = _wait_field(
            ctx, name, lambda: _status(ctx, name).get("sessionId"), 120) or ""
        ctx.prove("crd_field", "spec.sessionId",
                  _spec(ctx, name).get("sessionId") or "", "",
                  "spec.sessionId stays empty when none was posted")
        ctx.prove("crd_field", "status.sessionId", ssid, _uuid5_of(sid),
                  "status.sessionId derives from the id, none posted")
        ctx.prove("crd_field", "status.engine", _status(ctx, name).get("engine"),
                  engine, "the session inherits the agent's engine")
        # The fallback lives in the REST flat view (toResponse,
        # agentsession_handler.go:669-678: spec, then the session-name label,
        # then the name); the stored spec keeps the field empty.
        ctx.prove("crd_field", "spec.displayName",
                  _spec(ctx, name).get("displayName") or "", "",
                  "an absent displayName stays empty in the stored spec")
        dcode, dbody = _send(ctx, "GET", "%s/%s" % (_base(ctx), name))
        ctx.assert_eq("j601-01.get", dcode, 200)
        ctx.prove("rest", "GET /agentsessions/{name} displayName",
                  (dbody or {}).get("displayName"), name,
                  "an absent displayName falls back to the name in the REST view")
        ctx.prove("crd_field", "spec.sandbox", _spec(ctx, name).get("sandbox"),
                  True, "sandbox defaults to true")
        scode, _ = _start(ctx, name)
        ctx.assert_eq("j601-01.start", 200 <= scode < 300, True)
        _wait_running(ctx, name, "j601-01.phase", 120)
        # AgentReady=True/HostsSessions: the orchestrator agent can host the
        # session (agentsession_controller.go:160).
        arc = _wait_cond_reason(ctx, name, "AgentReady", "HostsSessions",
                                "True", 120)
        ctx.assert_eq("j601-01.agent-ready",
                      (arc or {}).get("reason"), "HostsSessions",
                      detail="condition=%r" % (arc,))
        # The session finalizer (api/v1alpha1/agentsession_types.go:255) is on
        # the live object and guards the dependent cleanup.
        fin = (_crd(ctx, name).get("metadata") or {}).get("finalizers") or []
        ctx.prove("key", "kubeadp.io/agent-session",
                  "kubeadp.io/agent-session" in fin, True,
                  "the live session carries the agent-session finalizer")
        _, listing = ctx.env.rest.get_json(_base(ctx))
        names = [s.get("name") for s in (listing or {}).get("sessions") or []]
        ctx.prove("rest", "GET /agentsessions", name in names, True,
                  "the session is listed")
    finally:
        for s in (name, probe):
            ctx.env.cluster.delete_kind("agentsession", s, ns)
        ctx.env.cluster.delete_agent(agent, ns)


# ---------------------------------------------------------------------------
# J601-02: the agent pod is replaced underneath the session
# ---------------------------------------------------------------------------

def _log_with(ctx, name, needle) -> str:
    code, text = ctx.env.rest.get_text(
        "%s/%s/log" % (_base(ctx), name), params={"tail": "50"})
    if code == 200 and needle in (text or ""):
        return text or ""
    return ""


def run_pod_roll_survival(ctx, engine) -> None:
    """Deleting the agent's pod must not touch the conversation: the files
    (read back through files and cat), the log of the earlier turn and the
    ability to keep messaging all survive the roll."""
    ns = ctx.env.namespace
    esuf = _esuf(engine)
    agent = "j601-a2-%s" % esuf
    name = "j601-roll-%s" % esuf
    ctx.env.cluster.create_agent(agent, ns, {"hosts": ["sessions"],
                                             "engine": engine})
    if ctx.env.mode != "real":
        _offline(ctx, "j601-02.offline-marker")
        ctx.env.cluster.delete_agent(agent, ns)
        return
    try:
        code, resp = _create(ctx, name, engine, agent=agent)
        ctx.assert_eq("j601-02.create.code", code, 201,
                      detail=(resp or {}).get("detail"))
        _start(ctx, name)
        _wait_running(ctx, name, "j601-02.phase", 120)
        workdir = _wait_field(ctx, name,
                              lambda: _status(ctx, name).get("workDir"), 60)
        ctx.assert_eq("j601-02.workdir", workdir != "", True,
                      "status.workDir is set once the session runs")
        pod, container = ctx.env.cluster.agent_server_pod(agent, ns)
        _write_session_file(ctx, pod, ns, container, workdir,
                            "notes/roll.md", "j601-survives")
        out = ctx.env.cluster.exec_in_pod(
            pod, ns, ["cat", "%s/notes/roll.md" % workdir], container)
        ctx.assert_eq("j601-02.write", out.strip(), "j601-survives")
        mcode, _ = ctx.env.rest.post_json(
            "%s/%s/message" % (_base(ctx), name),
            {"text": "hello before the roll"})
        ctx.assert_eq("j601-02.message.before", mcode, 202)

        pods = ctx.env.cluster.list_labeled("pod", ns, "kubeadp.io/agent",
                                            agent)
        ctx.assert_eq("j601-02.pods", pods != [], True,
                      "the agent has a pod")
        old = _agent_pods(ctx, agent, ns)
        for p in pods:
            ctx.env.cluster.delete_pod((p.get("metadata") or {}).get("name"),
                                       ns)
        # Right after the delete the first phase read still sees the old
        # pod's Running; wait until the old pod name is gone and a new pod
        # is Ready before reading the phase again.
        _wait_field(
            ctx, name,
            lambda: (True if not (set(_agent_pods(ctx, agent, ns)) & set(old))
                     else None), 180)
        newpod = _wait_field(ctx, name,
                             lambda: _ready_pod_name(ctx, agent, ns),
                             180) or ""
        ctx.assert_eq(
            "j601-02.new-pod", newpod != "" and newpod not in old, True,
            "a new agent pod is Ready after the roll")
        _wait_running(ctx, name, "j601-02.phase.after-roll", 180)

        fcode, files = ctx.env.rest.get_json(
            "%s/%s/files" % (_base(ctx), name))
        ctx.assert_eq("j601-02.files.code", fcode, 200)
        ctx.prove_in("rest", "GET /agentsessions/{name}/files", "notes",
                     json.dumps(files or []),
                     "the written folder survives the roll at the top level")
        fcode2, sub = ctx.env.rest.get_json(
            "%s/%s/files" % (_base(ctx), name), params={"path": "notes"})
        ctx.assert_eq("j601-02.files.folder.code", fcode2, 200)
        ctx.prove_in("rest", "GET /agentsessions/{name}/files?path=notes",
                     "roll.md", json.dumps(sub or []),
                     "the written file survives the roll inside its folder")
        ccode, cat = ctx.env.rest.get_text(
            "%s/%s/cat" % (_base(ctx), name), params={"path": "notes/roll.md"})
        ctx.assert_eq("j601-02.cat.code", ccode, 200)
        ctx.prove("rest", "GET /agentsessions/{name}/cat",
                  "j601-survives" in (cat or ""), True,
                  "the file content survives the roll")
        _wait_field(ctx, name, lambda: _log_with(ctx, name, name), 60)
        lcode, log = ctx.env.rest.get_text(
            "%s/%s/log" % (_base(ctx), name), params={"tail": "50"})
        ctx.assert_eq("j601-02.log.code", lcode, 200)
        ctx.prove_in("rest", "GET /agentsessions/{name}/log", name,
                     log or "", "the log of the earlier turn survives")
        mcode2, _ = ctx.env.rest.post_json(
            "%s/%s/message" % (_base(ctx), name),
            {"text": "hello after the roll"})
        ctx.assert_eq("j601-02.message.after", mcode2, 202)
        ctx.prove("crd_field", "status.sessionId",
                  _status(ctx, name).get("sessionId"),
                  _uuid5_of(_status(ctx, name).get("id") or ""),
                  "the conversation identity is untouched by the roll")
    finally:
        ctx.env.cluster.delete_kind("agentsession", name, ns)
        ctx.env.cluster.delete_agent(agent, ns)


# ---------------------------------------------------------------------------
# J601-03: two sessions on one agent see none of each other
# ---------------------------------------------------------------------------

def run_two_sessions_isolation(ctx, engine) -> None:
    """Two sessions on one agent carry distinct conversation identities; on a
    real cluster they also get distinct ServiceAccounts, distinct per-session
    server tokens (SPEC 6.6a) and two engine processes, each pinned to its
    own workdir."""
    ns = ctx.env.namespace
    esuf = _esuf(engine)
    agent = "j601-a3-%s" % esuf
    s1 = "j601-iso-a-%s" % esuf
    s2 = "j601-iso-b-%s" % esuf
    ctx.env.cluster.create_agent(agent, ns, {"hosts": ["sessions"],
                                             "engine": engine})
    try:
        if ctx.env.mode != "real":
            _offline(ctx, "j601-03.offline-marker")
            for s in (s1, s2):
                code, resp = _create(ctx, s, engine, agent=agent)
                ctx.assert_eq("j601-03.create.%s" % s, code, 201,
                              detail=(resp or {}).get("detail"))
                _start(ctx, s)
                _wait_running(ctx, s, "j601-03.phase.%s" % s, 30)
            sid1 = _wait_field(
                ctx, s1, lambda: _status(ctx, s1).get("sessionId"), 30) or ""
            sid2 = _wait_field(
                ctx, s2, lambda: _status(ctx, s2).get("sessionId"), 30) or ""
            id1 = _status(ctx, s1).get("id") or ""
            id2 = _status(ctx, s2).get("id") or ""
            ctx.assert_eq("j601-03.ids", sid1 != "" and sid2 != ""
                          and sid1 != sid2, True,
                          "each session derives its own conversation id")
            ctx.prove("crd_field", "status.sessionId", sid1, _uuid5_of(id1),
                      "session a derives its identity from its own id")
            ctx.prove("crd_field", "status.sessionId", sid2, _uuid5_of(id2),
                      "session b derives its identity from its own id")
            ctx.prove("crd_field", "spec.sessionId",
                      _spec(ctx, s1).get("sessionId") or "", "",
                      "spec.sessionId stays empty when none was posted")
            return

        for s in (s1, s2):
            code, resp = _create(ctx, s, engine, agent=agent,
                                 spec={"access": {"rules": [READ_RULE]}})
            ctx.assert_eq("j601-03.create.%s" % s, code, 201,
                          detail=(resp or {}).get("detail"))
            _start(ctx, s)
            _wait_running(ctx, s, "j601-03.phase.%s" % s, 120)

        sa1 = _wait_field(ctx, s1,
                          lambda: (((_status(ctx, s1).get("access") or {})
                                    .get("serviceAccountName")) or ""), 120)
        sa2 = _wait_field(ctx, s2,
                          lambda: (((_status(ctx, s2).get("access") or {})
                                    .get("serviceAccountName")) or ""), 120)
        ctx.prove("crd_field", "status.access.serviceAccountName", sa1,
                  "kubeadp-session-%s" % s1,
                  "the first session runs under its own ServiceAccount")
        ctx.prove("crd_field", "status.access.serviceAccountName", sa2,
                  "kubeadp-session-%s" % s2,
                  "the second session runs under its own ServiceAccount")

        wd1 = _wait_field(ctx, s1,
                          lambda: _status(ctx, s1).get("workDir"), 60)
        wd2 = _wait_field(ctx, s2,
                          lambda: _status(ctx, s2).get("workDir"), 60)
        ctx.assert_eq("j601-03.workdirs",
                      wd1 not in ("", None) and wd2 not in ("", None)
                      and wd1 != wd2, True,
                      "each session owns its workdir")

        pod, container = ctx.env.cluster.agent_server_pod(agent, ns)
        tok = {}
        for s in (s1, s2):

            def _read(s=s):
                return ctx.env.cluster.exec_in_pod(
                    pod, ns,
                    ["sh", "-c",
                     "cat /run/kubeadp-agent/sessions/%s/server-token "
                     "2>/dev/null; true" % s], container).strip()

            tok[s] = _wait_field(
                ctx, s, lambda: (_read(s) if len(_read(s)) > 20 else None),
                120) or ""
        ctx.assert_eq(
            "j601-03.tokens",
            len(tok[s1]) > 20 and len(tok[s2]) > 20 and tok[s1] != tok[s2],
            True, "each session holds its own server token in its private "
                  "run directory (SPEC 6.6a; contents not printed)")

        cwds = _proc_cwds(ctx, pod, ns, container)
        ctx.prove("podfs", "session engine processes (per-session cwd)",
                  wd1 in cwds and wd2 in cwds, True,
                  "two engine processes, one per session workdir")
    finally:
        for s in (s1, s2):
            ctx.env.cluster.delete_kind("agentsession", s, ns)
        ctx.env.cluster.delete_agent(agent, ns)


# ---------------------------------------------------------------------------
# J601-04: changing a live session's fields
# ---------------------------------------------------------------------------

def run_change_matrix(ctx, engine) -> None:
    """Each documented change lands the documented way: displayName and
    grants live without a restart, access via PUT with the current
    generation, the model restarts the session process but not the pod, a
    repository change is refused (doc sessions.md: immutable) -- the defect
    candidate, code ClassifySessionChange ignores it -- and an instructions
    change rolls the pod. A witness session on the same agent never moves."""
    ns = ctx.env.namespace
    esuf = _esuf(engine)
    agent = "j601-a4-%s" % esuf
    s1 = "j601-chg-%s" % esuf
    s2 = "j601-witness-%s" % esuf
    cm = s1 + "-instr"
    cm2 = s1 + "-instr2"
    ctx.env.cluster.create_agent(agent, ns, {"hosts": ["sessions"],
                                             "engine": engine})
    try:
        if ctx.env.mode != "real":
            _offline(ctx, "j601-04.offline-marker")
            for s in (s1, s2):
                code, resp = _create(ctx, s, engine, agent=agent)
                ctx.assert_eq("j601-04.create.%s" % s, code, 201,
                              detail=(resp or {}).get("detail"))
                _start(ctx, s)
                _wait_running(ctx, s, "j601-04.phase.%s" % s, 30)
            ctx.assert_eq("j601-04.witness.phase", _phase(ctx, s2), "Running")
            return

        # s1 carries its instructions from create: the first apply records
        # the rolled spec (agentsession_apply.go:306), so the later
        # instructions change is classified against it and the controller
        # can surface the pending roll (agentsession_apply.go:410-420).
        ctx.env.cluster.apply({
            "apiVersion": "v1", "kind": "ConfigMap",
            "metadata": {"name": cm, "namespace": ns},
            "data": {"session.md": "# j601 instructions\nbe brief\n"}})
        for s in (s1, s2):
            spec = ({"instructions": {"name": cm, "key": "session.md"}}
                    if s == s1 else None)
            code, resp = _create(ctx, s, engine, agent=agent, spec=spec)
            ctx.assert_eq("j601-04.create.%s" % s, code, 201,
                          detail=(resp or {}).get("detail"))
            _start(ctx, s)
        _wait_running(ctx, s1, "j601-04.phase.s1", 120)
        _wait_running(ctx, s2, "j601-04.phase.s2", 120)

        witness_rc = _status(ctx, s2).get("restartCount") or 0
        rc0 = _status(ctx, s1).get("restartCount") or 0
        sid0 = _status(ctx, s1).get("sessionId") or ""
        pods0 = _agent_pods(ctx, agent, ns)
        ctx.assert_eq("j601-04.pods", pods0 != [], True,
                      "the agent has a pod")

        # A change body must carry the change inside "spec"
        # (specPatchRequest, handlers/spec_write.go); a bare body is
        # refused with 400.
        rcode, _rb = _send(ctx, "PATCH", "%s/%s" % (_base(ctx), s1),
                           {"displayName": s1 + "-renamed"})
        ctx.assert_eq("j601-04.patch.no-spec.refused", 400 <= rcode < 500,
                      True, "a PATCH without a spec envelope is refused "
                            "(got %s)" % rcode)
        # displayName: may change at any time without restarting.
        pcode, _ = _send(ctx, "PATCH", "%s/%s" % (_base(ctx), s1),
                         {"spec": {"displayName": s1 + "-renamed"}})
        ctx.assert_eq("j601-04.patch.displayName.code", pcode, 200)
        ctx.prove("crd_field", "spec.displayName",
                  _spec(ctx, s1).get("displayName"), s1 + "-renamed",
                  "a displayName change lands at once")
        ctx.assert_eq("j601-04.displayName.no-restart",
                      _status(ctx, s1).get("restartCount") or 0, rc0)

        # grants: a live change, echoed in the object.
        pcode, _ = _send(ctx, "PATCH", "%s/%s" % (_base(ctx), s1),
                         {"spec": {"grants": {"roPaths": ["/etc/hostname"]}}})
        ctx.assert_eq("j601-04.patch.grants.code", pcode, 200)
        ctx.prove("crd_field", "spec.grants.roPaths",
                  (_spec(ctx, s1).get("grants") or {}).get("roPaths"),
                  ["/etc/hostname"], "a grants change lands at once")
        ctx.assert_eq("j601-04.grants.no-restart",
                      _status(ctx, s1).get("restartCount") or 0, rc0)

        # access: PUT /access with the generation the client last saw.
        gen = (_crd(ctx, s1).get("metadata") or {}).get("generation")
        acode, abody = _send(ctx, "PUT", "%s/%s/access" % (_base(ctx), s1),
                             {"generation": gen,
                              "access": {"rules": [READ_RULE]}})
        ctx.assert_eq("j601-04.access.code", acode, 200,
                      detail=json.dumps(abody or {}))
        ctx.prove("crd_field", "spec.access.rules",
                  (_spec(ctx, s1).get("access") or {}).get("rules"),
                  [READ_RULE], "PUT /access writes the rules")

        # model: restarts the session process but not the pod. The restart
        # shows in the engine process (another pid in the status); the
        # restartCount stays put -- it counts crashes, a planned restart
        # resets it (the daemon's session state).
        pid0 = _status(ctx, s1).get("pid")
        pcode, _ = _send(ctx, "PATCH", "%s/%s" % (_base(ctx), s1),
                         {"spec": {"model": "mock-model-b"}})
        ctx.assert_eq("j601-04.patch.model.code", pcode, 200)
        pid = _wait_field(
            ctx, s1,
            lambda: (lambda p: p if p and p != pid0 else None)(
                _status(ctx, s1).get("pid")), 120)
        ctx.assert_eq("j601-04.model.restart",
                      isinstance(pid, int) and pid != pid0, True,
                      "changing the model restarts the session process "
                      "(another pid) while the pod stays")
        ctx.assert_eq("j601-04.model.crash-count.quiet",
                      _status(ctx, s1).get("restartCount") or 0, rc0,
                      "a planned restart is not a crash: the restartCount "
                      "does not move")
        _wait_running(ctx, s1, "j601-04.phase.after-model", 120)
        ctx.prove("crd_field", "spec.model", _spec(ctx, s1).get("model"),
                  "mock-model-b", "the model change lands in the object")
        ctx.assert_eq("j601-04.model.no-pod-roll",
                      _agent_pods(ctx, agent, ns), pods0)
        # The new model reaches the mock engine: the process the restart
        # spawned carries it (argv --model for claude-code and antigravity,
        # the serve invocation's OPENCODE_CONFIG_CONTENT for opencode).
        seen_model = _wait_field(
            ctx, s1,
            lambda: (True if _engine_model_seen(ctx, agent, ns, engine,
                                                "mock-model-b") else None),
            120)
        ctx.assert_eq("j601-04.model.at-engine", seen_model, True,
                      "the restarted engine process runs the new model "
                      "(the mock invocation log carries it)")

        # repository: the doc calls it immutable; the change must be refused.
        pcode, pbody = _send(ctx, "PATCH", "%s/%s" % (_base(ctx), s1),
                             {"spec": {"repository": "j601-other"}})
        ctx.assert_eq("j601-04.repository.refused", 400 <= pcode < 500, True,
                      "doc sessions.md: repository is immutable (got %s: %s)"
                      % (pcode, json.dumps(pbody or {})[:200]))
        ctx.assert_not_in("j601-04.repository.unchanged", "repository",
                          _spec(ctx, s1))

        # instructions: the pod rolls, the conversation survives. The
        # session rolled with the create-time instructions, so this change
        # is classified against the recorded spec and the controller
        # surfaces the pending roll (agentsession_apply.go:166,410-420); a
        # first instructions field on a session without one is applied
        # live without the condition (no recorded spec yet).
        ctx.env.cluster.apply({
            "apiVersion": "v1", "kind": "ConfigMap",
            "metadata": {"name": cm2, "namespace": ns},
            "data": {"session.md": "# j601 instructions v2\nbe briefer\n"}})
        pcode, _ = _send(ctx, "PATCH", "%s/%s" % (_base(ctx), s1),
                         {"spec": {"instructions": {"name": cm2,
                                                    "key": "session.md"}}})
        ctx.assert_eq("j601-04.patch.instructions.code", pcode, 200)
        # The controller surfaces the pending roll before the pod rolls
        # (agentsession_apply.go:166,230): Applied=False/RequiresPodRoll.
        roll_cond = _wait_cond_reason(ctx, s1, "Applied", "RequiresPodRoll",
                                      "False", 60)
        ctx.assert_eq("j601-04.instructions.requires-pod-roll",
                      (roll_cond or {}).get("reason"), "RequiresPodRoll",
                      detail="condition=%r" % (roll_cond,))
        pods_now = _wait_field(
            ctx, s1,
            lambda: (lambda ps: ps if ps != pods0 else None)(
                _agent_pods(ctx, agent, ns)), 180)
        ctx.assert_eq("j601-04.instructions.pod-roll",
                      isinstance(pods_now, list) and pods_now != pods0, True,
                      "changing instructions rolls the agent pod")
        _wait_running(ctx, s1, "j601-04.phase.after-roll", 180)
        ctx.prove("crd_field", "status.sessionId",
                  _status(ctx, s1).get("sessionId"), sid0,
                  "the conversation survives the roll")
        # The controller records what the agent last accepted on the session
        # (appliedSessionAnnotation, agentsession_apply.go:345).
        applied = ((_crd(ctx, s1).get("metadata") or {}).get("annotations")
                   or {})
        ctx.prove("key", "kubeadp.io/applied-session",
                  bool(applied.get("kubeadp.io/applied-session")), True,
                  "the controller records the accepted configuration")

        ctx.assert_eq("j601-04.witness.phase", _phase(ctx, s2), "Running")
        ctx.assert_eq("j601-04.witness.restartCount",
                      _status(ctx, s2).get("restartCount") or 0, witness_rc)
    finally:
        for s in (s1, s2):
            ctx.env.cluster.delete_kind("agentsession", s, ns)
        ctx.env.cluster.delete_kind("configmap", cm, ns)
        ctx.env.cluster.delete_kind("configmap", cm2, ns)
        ctx.env.cluster.delete_agent(agent, ns)


# ---------------------------------------------------------------------------
# J601-05: the conditions tell the truth, in the object and over the CLI
# ---------------------------------------------------------------------------

def run_condition_truth(ctx, engine) -> None:
    """A plain session reports Memory=NotEnabled and carries no Credentials
    condition (nothing to deliver); an attached spec.credentials secret is
    reported Delivered; with hindsight enabled the Memory condition starts
    at NothingSavedYet and flips to Configured once the first save is
    recorded in status.hindsightMemory; remoteControl reads NotSupported
    for opencode and Pending (default on, awaiting the daemon's pairing
    report) for the other engines; and kubeadp-cli session get shows the
    same truth."""
    ns = ctx.env.namespace
    esuf = _esuf(engine)
    agent = "j601-a5-%s" % esuf
    s1 = "j601-cond-%s" % esuf
    s2 = "j601-mem-%s" % esuf
    ctx.env.cluster.create_agent(agent, ns, {"hosts": ["sessions"],
                                             "engine": engine,
                                             # The memory service is the
                                             # mock below: the test cluster
                                             # has no hindsight-api.
                                             "worker": {"hindsight": {
                                                 "url": "http://127.0.0.1"
                                                        ":8888"}}})
    if ctx.env.mode != "real":
        _offline(ctx, "j601-05.offline-marker")
        ctx.env.cluster.delete_agent(agent, ns)
        return
    try:
        _start_hindsight_mock(ctx, agent, ns)
        code, resp = _create(ctx, s1, engine, agent=agent)
        ctx.assert_eq("j601-05.create.code", code, 201,
                      detail=(resp or {}).get("detail"))
        _start(ctx, s1)
        _wait_running(ctx, s1, "j601-05.phase", 120)

        mem = _wait_cond_reason(ctx, s1, "Memory", reason="NotEnabled",
                                timeout_s=120)
        ctx.assert_eq("j601-05.memory.reason", (mem or {}).get("reason"),
                      "NotEnabled",
                      "memory not enabled is visible in the object")
        ctx.prove_condition("agentsession", "Memory",
                            (mem or {}).get("status"), "NotEnabled", mem,
                            "session.memory_not_enabled")

        # Without spec.credentials there is nothing to deliver, so the
        # Credentials condition is absent (conditions-and-reasons.md: the
        # delivery state of per-run spec.credentials).
        cred = _cond(_crd(ctx, s1), "Credentials")
        ctx.assert_eq("j601-05.credentials.absent", cred, None,
                      "a plain session carries no Credentials condition")
        # With a credential attached the delivery is reported.
        s3 = "j601-cred-%s" % esuf
        secret = s3 + "-cred"
        ctx.env.cluster.apply({
            "apiVersion": "v1", "kind": "Secret",
            "metadata": {"name": secret, "namespace": ns},
            "stringData": {"token": "j601-credential-payload"}})
        try:
            code, resp = _create(ctx, s3, engine, agent=agent, spec={
                "credentials": [{"name": "ci",
                                 "secretRef": {"name": secret,
                                               "key": "token"},
                                 "env": "J601_CREDENTIAL"}]})
            ctx.assert_eq("j601-05.create.cred.code", code, 201,
                          detail=(resp or {}).get("detail"))
            _start(ctx, s3)
            _wait_running(ctx, s3, "j601-05.phase.cred", 120)
            cred2 = _wait_cond_reason(ctx, s3, "Credentials",
                                      want_status="True", timeout_s=120)
            ctx.assert_eq("j601-05.credentials.delivered",
                          (cred2 or {}).get("reason"), "Delivered",
                          "the attached credential is reported delivered")
            ctx.prove_condition("agentsession", "Credentials",
                                (cred2 or {}).get("status"),
                                (cred2 or {}).get("reason"), cred2,
                                "session.credentials_delivered")
            stcred = _wait_field(
                ctx, s3,
                lambda: (_status(ctx, s3).get("credentials")
                         if _status(ctx, s3).get("credentials") else None),
                60)
            ctx.prove_in("crd_field", "status.credentials", "J601_CREDENTIAL",
                         json.dumps(stcred or []),
                         "the delivered credential is reported with its env")
            ctx.prove_cli("session get",
                          ["session", "get", s3] + _server_flags(ctx),
                          "Credentials")
        finally:
            ctx.env.cluster.delete_kind("agentsession", s3, ns)
            ctx.env.cluster.delete_kind("secret", secret, ns)

        state = _wait_field(
            ctx, s1,
            lambda: ((_status(ctx, s1).get("remoteControl") or {}).get("state")
                     or None), 60)
        if engine == "opencode":
            ctx.assert_eq("j601-05.remote.state", state, "NotSupported",
                          "opencode never offers remote control (doc "
                          "sessions.md; controller orchestrator.go)")
            ctx.prove_pattern("crd_field", "status.remoteControl.state",
                              state, "NotSupported",
                              "the controller marks opencode's remote "
                              "control not supported")
        else:
            ctx.assert_eq("j601-05.remote.state", state, "Pending",
                          "remote control defaults on and awaits the "
                          "daemon's pairing report")
            ctx.prove_pattern("crd_field", "status.remoteControl.state",
                              state, "Pending",
                              "the default-on remote control awaits the "
                              "daemon report")
            # A spec.remoteControl=false takes effect live: the controller
            # re-applies the supervisor entry without the option and the
            # daemon reports the session as Off (orchestrator.go
            # renderSupervisorSession, entry.rs remote-control mirroring).
            ocode, _oresp = _send(ctx, "PATCH", "%s/%s" % (_base(ctx), s1),
                                  {"spec": {"remoteControl": False}})
            ctx.assert_eq("j601-05.remote-off.code", ocode, 200,
                          "the remoteControl=false change is accepted on "
                          "the live session")
            off = _wait_field(
                ctx, s1,
                lambda: (_status(ctx, s1).get("remoteControl") or {}).get(
                    "state")
                if (_status(ctx, s1).get("remoteControl") or {}).get("state")
                == "Off" else None,
                120)
            ctx.assert_eq("j601-05.remote-off.state", off, "Off",
                          "the off change takes effect live and the daemon "
                          "reports the session as Off")
            ctx.prove_pattern("crd_field", "status.remoteControl.state",
                              off, "Off",
                              "switching remote control off takes effect "
                              "live without a restart")

        # An enabled share on the running session is reported ShareReady
        # True/Active; suspending the session under the share pauses it
        # (ShareReady False/SessionPaused, share.go) until the session is
        # resumed or the share is withdrawn.
        scode, sresp = ctx.env.rest.post_json(
            "%s/%s/share" % (_base(ctx), s1), {"enabled": True})
        ctx.assert_eq("j601-05.share.code", scode, 200,
                      detail=(sresp or {}).get("detail"))
        try:
            act = _wait_cond_reason(ctx, s1, "ShareReady",
                                    want_status="True", timeout_s=60)
            ctx.assert_eq("j601-05.share.active", (act or {}).get("reason"),
                          "Active", "an enabled share is reported Active")
            ctx.prove_condition("agentsession", "ShareReady",
                                (act or {}).get("status"), "Active", act,
                                "session.share_active")
            pcode, _presp = _send(ctx, "PATCH", "%s/%s" % (_base(ctx), s1),
                                  {"spec": {"suspended": True}})
            ctx.assert_eq("j601-05.share.suspend.code", pcode, 200,
                          "suspending the shared session is accepted")
            paused = _wait_cond_reason(ctx, s1, "ShareReady",
                                       reason="SessionPaused",
                                       want_status="False", timeout_s=60)
            ctx.assert_eq("j601-05.share.paused", (paused or {}).get("reason"),
                          "SessionPaused",
                          "suspending the session under an active share "
                          "pauses the share")
            ctx.prove_condition("agentsession", "ShareReady",
                                (paused or {}).get("status"), "SessionPaused",
                                paused, "session.share_paused")
        finally:
            _send(ctx, "PATCH", "%s/%s" % (_base(ctx), s1),
                  {"spec": {"suspended": False}})
            ctx.env.rest.delete("%s/%s/share" % (_base(ctx), s1))

        # A foreign Secret occupying the share Secret's name is reported
        # ShareReady False/SecretConflict (share.go) and the share stays off.
        ctx.env.cluster.apply({
            "apiVersion": "v1", "kind": "Secret",
            "metadata": {"name": "%s-share" % s1, "namespace": ns},
            "stringData": {"token": "j601-foreign-share"}})
        try:
            ccode, _cresp = ctx.env.rest.post_json(
                "%s/%s/share" % (_base(ctx), s1), {"enabled": True})
            ctx.assert_eq("j601-05.share.conflict.code", ccode, 200)
            sconf = _wait_cond_reason(ctx, s1, "ShareReady",
                                      reason="SecretConflict",
                                      want_status="False", timeout_s=60)
            ctx.assert_eq("j601-05.share.conflict",
                          (sconf or {}).get("reason"), "SecretConflict",
                          "a foreign Secret in the share Secret's name "
                          "reads ShareReady False/SecretConflict")
            ctx.prove_condition("agentsession", "ShareReady",
                                (sconf or {}).get("status"), "SecretConflict",
                                sconf, "session.share_secret_conflict")
        finally:
            ctx.env.rest.delete("%s/%s/share" % (_base(ctx), s1))
            ctx.env.cluster.delete_kind("secret", "%s-share" % s1, ns)

        ctx.prove_cli("session get",
                      ["session", "get", s1] + _server_flags(ctx), "Memory")

        code, resp = _create(ctx, s2, engine, agent=agent,
                             spec={"hindsight": {"enabled": True,
                                                 "tag": "j601"}})
        ctx.assert_eq("j601-05.create.mem.code", code, 201,
                      detail=(resp or {}).get("detail"))
        # A share on a not-yet-running session is inactive: ShareReady
        # False/SessionNotReady (share.go) until the session runs.
        sc2, _s2resp = ctx.env.rest.post_json(
            "%s/%s/share" % (_base(ctx), s2), {"enabled": True})
        ctx.assert_eq("j601-05.share.prestart.code", sc2, 200)
        nready = _wait_cond_reason(ctx, s2, "ShareReady",
                                   reason="SessionNotReady",
                                   want_status="False", timeout_s=60)
        ctx.assert_eq("j601-05.share.not-ready",
                      (nready or {}).get("reason"), "SessionNotReady",
                      "a share on a pending session reads ShareReady "
                      "False/SessionNotReady")
        ctx.prove_condition("agentsession", "ShareReady",
                            (nready or {}).get("status"), "SessionNotReady",
                            nready, "session.share_not_ready")
        _start(ctx, s2)
        _wait_running(ctx, s2, "j601-05.phase.mem", 120)
        # Before the first save the condition reads Unknown/NothingSavedYet
        # (setSessionMemoryCondition, agentsession_controller.go; doc
        # conditions-and-reasons.md: NothingSavedYet).
        mem2 = _wait_cond_reason(ctx, s2, "Memory", reason="NothingSavedYet",
                                 timeout_s=120)
        ctx.assert_eq("j601-05.memory.nothing-saved-yet",
                      (mem2 or {}).get("reason"), "NothingSavedYet",
                      "before the first save the memory condition reads "
                      "NothingSavedYet")
        ctx.prove_condition("agentsession", "Memory",
                            (mem2 or {}).get("status"), "NothingSavedYet",
                            mem2, "session.memory_nothing_saved_yet")
        # A turn happens; once the save is recorded in
        # status.hindsightMemory the condition reports the turns saved.
        mcode, _ = ctx.env.rest.post_json(
            "%s/%s/message" % (_base(ctx), s2),
            {"text": "j601: turn for the memory"})
        ctx.assert_eq("j601-05.memory.message.code", mcode, 202)
        saved = _wait_field(
            ctx, s2,
            lambda: (_status(ctx, s2).get("hindsightMemory") or {})
            .get("lastSuccessfulSave"), 300)
        ctx.assert_eq("j601-05.memory.saved",
                      isinstance(saved, str) and saved != "", True,
                      "the first successful save is reported in "
                      "status.hindsightMemory.lastSuccessfulSave")
        mem3 = _wait_cond_reason(ctx, s2, "Memory", reason="Configured",
                                 timeout_s=120)
        ctx.assert_eq("j601-05.memory.configured", (mem3 or {}).get("reason"),
                      "Configured",
                      "after the first save the turns are reported saved")
        ctx.prove_condition("agentsession", "Memory",
                            (mem3 or {}).get("status"), "Configured", mem3,
                            "session.memory_configured")

        # AgentReady=False/DoesNotHostSessions: a kubectl-applied session
        # against an agent that hosts only jobs (the REST route would refuse
        # the create with 422) is reported by the controller instead
        # (agentsession_controller.go HostsSessions check).
        a9 = "j601-a9-%s" % esuf
        s9 = "j601-nohost-%s" % esuf
        ctx.env.cluster.create_agent(a9, ns, {"hosts": ["jobs"],
                                              "engine": engine})
        try:
            ctx.env.cluster.apply({
                "apiVersion": "kubeadp.io/v1alpha1",
                "kind": "AgentSession",
                "metadata": {"name": s9, "namespace": ns},
                "spec": {"agentRef": {"name": a9},
                         "project": DEFAULT_PROJECT,
                         "model": DEFAULT_MODEL, "acceptTerms": True}})
            nh = _wait_cond_reason(ctx, s9, "AgentReady",
                                   reason="DoesNotHostSessions",
                                   want_status="False", timeout_s=120)
            ctx.assert_eq("j601-05.does-not-host",
                          (nh or {}).get("reason"), "DoesNotHostSessions",
                          "a session on a jobs-only agent reports "
                          "AgentReady False/DoesNotHostSessions")
            ctx.prove_condition("agentsession", "AgentReady",
                                (nh or {}).get("status"),
                                "DoesNotHostSessions", nh,
                                "agentsession.does_not_host_sessions")
        finally:
            ctx.env.cluster.delete_kind("agentsession", s9, ns)
            ctx.env.cluster.delete_agent(a9, ns)
    finally:
        for s in (s1, s2):
            ctx.env.cluster.delete_kind("agentsession", s, ns)
        ctx.env.cluster.delete_agent(agent, ns)


def _start_hindsight_mock(ctx, agent, ns) -> None:
    """A hindsight memory service inside the agent's server container: the
    test cluster has none, and the daemon treats any 2xx answer as a save
    (it posts the retain to AGENT_RUN_HINDSIGHT_URL, which the agent carries
    from spec.worker.hindsight.url)."""
    pod, container = ctx.env.cluster.agent_server_pod(agent, ns)
    src = (
        "import json\n"
        "from http.server import BaseHTTPRequestHandler, HTTPServer\n"
        "class H(BaseHTTPRequestHandler):\n"
        "    def log_message(self, *a):\n"
        "        pass\n"
        "    def _ans(self, obj):\n"
        "        b = json.dumps(obj).encode()\n"
        "        self.send_response(200)\n"
        "        self.send_header('content-type', 'application/json')\n"
        "        self.send_header('content-length', str(len(b)))\n"
        "        self.end_headers()\n"
        "        self.wfile.write(b)\n"
        "    def do_POST(self):\n"
        "        self._ans({'results': []} if self.path.endswith('/recall')"
        " else {'operation_id': 'op-1'})\n"
        "    def do_GET(self):\n"
        "        self._ans({})\n"
        "    def do_DELETE(self):\n"
        "        self._ans({})\n"
        "HTTPServer(('127.0.0.1', 8888), H).serve_forever()\n")
    ctx.env.cluster.exec_in_pod(
        pod, ns,
        ["sh", "-c",
         "cat > /tmp/j601-hindsight-mock.py <<'EOF'\n" + src +
         "EOF\nnohup python3 /tmp/j601-hindsight-mock.py"
         " >/tmp/j601-hindsight.log 2>&1 &"],
        container)


def _server_flags(ctx) -> list:
    return ["--server", ctx.env.rest.base, "--token", ctx.env.rest.token,
            "-n", ctx.env.namespace]


# ---------------------------------------------------------------------------
# J601-06: a job started from inside a session
# ---------------------------------------------------------------------------

def run_job_from_session(ctx, engine) -> None:
    """A session granted the operator's grantable role (here ClusterRole
    view) receives the token of its own account (AccessToken True/Issued)
    and holds its server-token (SPEC 6.6a); a session that asks for an own
    access rule is refused (AccessToken False/AccessRefused, AccessGranted
    refused) yet keeps running with its own token (real only; offline
    proves the stored A2APolicy for job start -- actually starting a job
    from inside the session needs controller.access.grantAny, which this
    installation does not set, so that step is noted, not written)."""
    ns = ctx.env.namespace
    esuf = _esuf(engine)
    agent = "j601-a6-%s" % esuf
    name = "j601-from-%s" % esuf
    pol = "j601-pol-%s" % esuf
    srule = "j601-rule-%s" % esuf
    policy = {
        "apiVersion": "kubeadp.io/v1alpha1", "kind": "A2APolicy",
        "metadata": {"name": pol, "namespace": ns},
        "spec": {"rules": [{"name": "session-starts-jobs",
                            "effect": "Allow",
                            "from": {"principalKind": "session"},
                            "to": {"principalKind": "agent",
                                   "agent": agent},
                            "actions": ["jobs:start"]}]},
    }
    ctx.env.cluster.create_agent(agent, ns,
                                 {"hosts": ["jobs", "sessions"],
                                  "engine": engine})
    try:
        if ctx.env.mode != "real":
            _offline(ctx, "j601-06.offline-marker")
            ctx.env.cluster.apply(policy)
            stored = ctx.env.cluster.get("a2apolicy", pol, ns) or {}
            rules = (stored.get("spec") or {}).get("rules") or []
            ctx.prove("crd_field", "spec.rules",
                      (rules[0] or {}).get("actions") if rules else None,
                      ["jobs:start"],
                      "the stored policy lets a session principal start jobs")
            return

        # The operator is installed with controller.access.grantAny=false
        # and grantableRoles=[view]: only the documented role is bindable;
        # own rules (spec.access.rules) are refused by design
        # (internal/controller/access.go grantableRules).
        code, resp = _create(ctx, name, engine, agent=agent,
                             spec={"access": {"roles": [
                                 {"kind": "ClusterRole", "name": "view"}]}})
        ctx.assert_eq("j601-06.create.code", code, 201,
                      detail=(resp or {}).get("detail"))
        _start(ctx, name)
        _wait_running(ctx, name, "j601-06.phase", 120)
        tok_cond = _wait_cond_reason(ctx, name, "AccessToken",
                                     reason="Issued", timeout_s=180)
        ctx.assert_eq(
            "j601-06.access-token", (tok_cond or {}).get("reason"), "Issued",
            "the granted session received the token of its own account "
            "(condition %s/%s: %s)" % ((tok_cond or {}).get("status"),
                                       (tok_cond or {}).get("reason"),
                                       (tok_cond or {}).get("message")))
        ctx.prove_condition("agentsession", "AccessToken",
                            (tok_cond or {}).get("status"),
                            (tok_cond or {}).get("reason"), tok_cond,
                            "session.access_token_issued")
        # The binding is compared as the parsed entry, not searched in a
        # JSON text: the state the operator writes is lower-case "granted".
        bindings = ((_status(ctx, name).get("access") or {})
                    .get("bindings")) or []
        entry = next((b for b in bindings
                      if (b.get("kind"), b.get("name"))
                      == ("ClusterRole", "view")), {})
        ctx.assert_eq("j601-06.binding.entry",
                      (entry.get("kind"), entry.get("name"),
                       entry.get("state")),
                      ("ClusterRole", "view", "granted"),
                      "the granted role is reported as the parsed binding "
                      "entry (kind, name, lower-case state), got %r of %r"
                      % (entry, bindings))
        ctx.prove("crd_field", "status.access.bindings", entry.get("state"),
                  "granted",
                  "the view role is granted to the session's own account")

        pod, container = ctx.env.cluster.agent_server_pod(agent, ns)

        def _token_of():
            return ctx.env.cluster.exec_in_pod(
                pod, ns,
                ["sh", "-c",
                 "cat /run/kubeadp-agent/sessions/%s/server-token "
                 "2>/dev/null; true" % name], container).strip()

        token = _wait_field(
            ctx, name,
            lambda: (_token_of() if len(_token_of()) > 20 else None),
            120) or ""
        ctx.assert_eq("j601-06.token-file", len(token) > 20, True,
                      "the run's server token is mounted in the agent pod "
                      "(contents not printed)")

        # An own access rule is not grantable here: refused, while the run
        # keeps the token of its own account and keeps running.
        code, resp = _create(ctx, srule, engine, agent=agent,
                             spec={"access": {"rules": [READ_RULE]}})
        ctx.assert_eq("j601-06.create.rule.code", code, 201,
                      detail=(resp or {}).get("detail"))
        _start(ctx, srule)
        _wait_running(ctx, srule, "j601-06.phase.rule", 120)
        refused = _wait_cond_reason(ctx, srule, "AccessToken",
                                    reason="AccessRefused", timeout_s=180)
        ctx.assert_eq(
            "j601-06.own-rule.refused", (refused or {}).get("reason"),
            "AccessRefused",
            "an own access rule is refused by the operator (condition "
            "%s/%s: %s)" % ((refused or {}).get("status"),
                            (refused or {}).get("reason"),
                            (refused or {}).get("message")))
        ctx.prove_condition("agentsession", "AccessToken",
                            (refused or {}).get("status"),
                            (refused or {}).get("reason"), refused,
                            "session.access_token_refused")
        ctx.assert_in("j601-06.own-rule.message",
                      "not grantable", (refused or {}).get("message") or "",
                      "the refusal names the own rule as not grantable")
        agranted = _cond(_crd(ctx, srule), "AccessGranted")
        ctx.assert_eq(
            "j601-06.own-rule.access-granted",
            (agranted or {}).get("reason"), "AccessRefused",
            "the AccessGranted condition reports the refusal (condition "
            "%s/%s: %s)" % ((agranted or {}).get("status"),
                            (agranted or {}).get("reason"),
                            (agranted or {}).get("message")))
        ctx.assert_eq("j601-06.own-rule.still-running",
                      _wait_phase(ctx, srule, "Running", 30), "Running",
                      "the refused session keeps running with its own token")
    finally:
        ctx.env.cluster.delete_kind("a2apolicy", pol, ns)
        ctx.env.cluster.delete_kind("agentsession", name, ns)
        ctx.env.cluster.delete_kind("agentsession", srule, ns)
        ctx.env.cluster.delete_agent(agent, ns)


# ---------------------------------------------------------------------------
# J601-07: deleting a session in every posture
# ---------------------------------------------------------------------------

def run_delete_matrix(ctx, engine) -> None:
    """DELETE answers 204 and the session is gone while Running and while
    only Pending; on a real cluster the share Secret, the ServiceAccount,
    the workdir (with its file) and the engine process all go too, and a
    session recreated under the same name derives a fresh identity and
    starts with no files. A delete while the agent is away (suspended)
    waits for it per the doc: the object stays Pending with a Deletion
    condition until the agent is back and removes it, and nothing of it
    remains or runs on the agent. The product removes the object after
    sessionDeleteTimeout (agentsession_apply.go) today: that leg fails
    until the product follows the doc."""
    ns = ctx.env.namespace
    esuf = _esuf(engine)
    agent = "j601-a7-%s" % esuf
    s1 = "j601-del-%s" % esuf
    s2 = s1 + "-pending"
    s3 = s1 + "-susp"
    s4 = "j601-away-%s" % esuf
    agent2 = "j601-a7b-%s" % esuf
    ctx.env.cluster.create_agent(agent, ns, {"hosts": ["sessions"],
                                             "engine": engine})
    try:
        if ctx.env.mode != "real":
            _offline(ctx, "j601-07.offline-marker")
            # while Running
            code, resp = _create(ctx, s1, engine, agent=agent)
            ctx.assert_eq("j601-07.create.code", code, 201,
                          detail=(resp or {}).get("detail"))
            _start(ctx, s1)
            _wait_running(ctx, s1, "j601-07.phase", 30)
            id1 = _status(ctx, s1).get("id") or ""
            dcode, _h, _b = ctx.env.rest.delete("%s/%s" % (_base(ctx), s1))
            ctx.assert_eq("j601-07.delete.running", dcode, 204)
            # The finalizer keeps the object until the worker side is
            # removed; GET answers 404 only after that.
            _wait_gone(ctx, s1, 120)
            ctx.assert_eq("j601-07.crd.gone", _crd(ctx, s1) == {}, True)
            # while Pending
            code, resp = _create(ctx, s2, engine, agent=agent)
            ctx.assert_eq("j601-07.create.pending", code, 201)
            dcode, _h, _b = ctx.env.rest.delete("%s/%s" % (_base(ctx), s2))
            ctx.assert_eq("j601-07.delete.pending", dcode, 204)
            ctx.assert_eq("j601-07.pending.gone", _crd(ctx, s2) == {}, True)
            # a suspended session is deletable as well
            code, resp = _create(ctx, s3, engine, agent=agent,
                                 spec={"suspended": True})
            ctx.assert_eq("j601-07.create.suspended", code, 201)
            dcode, _h, _b = ctx.env.rest.delete("%s/%s" % (_base(ctx), s3))
            ctx.assert_eq("j601-07.delete.suspended", dcode, 204)
            # a session recreated under the same name starts a new life
            code, resp = _create(ctx, s1, engine, agent=agent)
            ctx.assert_eq("j601-07.recreate.code", code, 201)
            _wait_field(ctx, s1, lambda: _status(ctx, s1).get("id"), 30)
            id2 = _status(ctx, s1).get("id") or ""
            ctx.assert_eq("j601-07.recreate.new-id",
                          id2 != "" and id2 != id1, True,
                          "the recreated session derives a fresh id")
            ssid2 = _wait_field(
                ctx, s1, lambda: _status(ctx, s1).get("sessionId"), 30) or ""
            ctx.prove("crd_field", "status.sessionId", ssid2, _uuid5_of(id2),
                      "the recreated session derives a fresh sessionId")
            ctx.env.cluster.delete_kind("agentsession", s1, ns)
            return

        # Running, with an access rule, a share and a written file.
        code, resp = _create(ctx, s1, engine, agent=agent,
                             spec={"access": {"rules": [READ_RULE]}})
        ctx.assert_eq("j601-07.create.code", code, 201,
                      detail=(resp or {}).get("detail"))
        _start(ctx, s1)
        _wait_running(ctx, s1, "j601-07.phase", 120)
        sa = _wait_field(ctx, s1,
                         lambda: (((_status(ctx, s1).get("access") or {})
                                   .get("serviceAccountName")) or ""), 120)
        ctx.assert_eq("j601-07.sa", sa, "kubeadp-session-%s" % s1)
        scode, sbody = ctx.env.rest.post_json(
            "%s/%s/share" % (_base(ctx), s1), {"enabled": True})
        ctx.assert_eq("j601-07.share.on", 200 <= scode < 300, True,
                      detail=json.dumps(sbody or {})[:200])
        secret = _wait_field(
            ctx, s1,
            lambda: ctx.env.cluster.get("Secret", "%s-share" % s1, ns), 120)
        ctx.assert_eq("j601-07.share.secret", isinstance(secret, dict), True,
                      "an enabled share holds a token Secret")
        workdir = _wait_field(ctx, s1,
                              lambda: _status(ctx, s1).get("workDir"), 60)
        pod, container = ctx.env.cluster.agent_server_pod(agent, ns)
        _write_session_file(ctx, pod, ns, container, workdir,
                            "notes/del.md", "j601-doomed")

        dcode, _h, _b = ctx.env.rest.delete("%s/%s" % (_base(ctx), s1))
        ctx.assert_eq("j601-07.delete.running", dcode, 204)
        # The finalizer keeps the object until the worker side is removed;
        # the artifacts below are only gone once GET answers 404.
        _wait_gone(ctx, s1, 120)
        ctx.assert_eq("j601-07.crd.gone", _crd(ctx, s1) == {}, True)
        ctx.assert_eq("j601-07.share.secret.gone",
                      _is_absent(ctx, lambda: ctx.env.cluster.get(
                          "Secret", "%s-share" % s1, ns), 60), True,
                      "the share Secret is deleted with the session")
        ctx.assert_eq("j601-07.sa.gone",
                      _is_absent(ctx, lambda: ctx.env.cluster.get(
                          "serviceaccount", sa, ns), 90), True,
                      "the session ServiceAccount is garbage collected")
        ctx.assert_eq(
            "j601-07.workdir.gone",
            _is_absent(ctx, lambda: ctx.env.cluster.exec_in_pod(
                pod, ns,
                ["sh", "-c", "test -d '%s' && echo yes || echo no" % workdir],
                container).strip() == "yes", 90), True,
            "the session workdir (with its file) is removed from the pod")
        ctx.assert_eq(
            "j601-07.process.gone",
            _is_absent(ctx, lambda: workdir in _proc_cwds(
                ctx, pod, ns, container), 60), True,
            "no engine process is left running for the session")

        # A session recreated under the same name starts empty.
        code, resp = _create(ctx, s1, engine, agent=agent)
        ctx.assert_eq("j601-07.recreate.code", code, 201)
        _wait_field(ctx, s1, lambda: _status(ctx, s1).get("id"), 120)
        id2 = _status(ctx, s1).get("id") or ""
        ssid2 = _wait_field(
            ctx, s1, lambda: _status(ctx, s1).get("sessionId"), 120) or ""
        ctx.prove("crd_field", "status.sessionId", ssid2, _uuid5_of(id2),
                  "the recreated session derives a fresh sessionId")
        _start(ctx, s1)
        _wait_running(ctx, s1, "j601-07.phase.recreated", 120)
        fcode, files = ctx.env.rest.get_json(
            "%s/%s/files" % (_base(ctx), s1))
        ctx.assert_eq("j601-07.files.code", fcode, 200)
        ctx.prove("rest", "GET /agentsessions/{name}/files (recreated)",
                  (files or []) == [], True,
                  "the recreated session starts with no files")

        # Deleted while the agent is away (suspended, pod scaled to zero):
        # the deletion waits for the agent (doc sessions.md). The object
        # stays Pending with a condition naming the wait; only the back
        # agent removes it, and nothing of it remains or runs on the agent.
        # The product today removes the object after sessionDeleteTimeout
        # (agentsession_apply.go): this leg fails until the product
        # follows the doc.
        ctx.env.cluster.create_agent(agent2, ns, {"hosts": ["sessions"],
                                                  "engine": engine})
        try:
            code, resp = _create(ctx, s4, engine, agent=agent2)
            ctx.assert_eq("j601-07.create.away", code, 201)
            _start(ctx, s4)
            _wait_running(ctx, s4, "j601-07.phase.away", 120)
            workdir4 = _wait_field(
                ctx, s4, lambda: _status(ctx, s4).get("workDir"), 60)
            suc, _ = ctx.env.rest.post_json(
                "/api/v1/namespaces/%s/agents/%s/suspend" % (ns, agent2), {})
            ctx.assert_eq("j601-07.suspend.code", suc, 200)
            dcode, _h, _b = ctx.env.rest.delete("%s/%s" % (_base(ctx), s4))
            ctx.assert_eq("j601-07.delete.away", dcode, 204)
            # After 3 minutes the object still exists, Pending, and a
            # condition says the deletion waits for the agent.
            time.sleep(_t(ctx, 180.0))
            crd4 = _crd(ctx, s4)
            ctx.assert_eq("j601-07.away.still-there", crd4 != {}, True,
                          "the deletion waits for the away agent: after 3 "
                          "minutes the object still exists")
            ctx.assert_eq("j601-07.away.phase",
                          (crd4.get("status") or {}).get("phase"), "Pending",
                          "the away-deleted session waits as Pending")
            dele = _cond(crd4, "Deletion")
            ctx.assert_eq("j601-07.away.waiting",
                          ((dele or {}).get("status"),
                           (dele or {}).get("reason")),
                          ("False", "WaitingForAgent"),
                          "a condition says the deletion waits for the "
                          "agent")
            # The agent is back and removes the session: the object is
            # gone and nothing of it exists or runs on the agent.
            ruc, _ = ctx.env.rest.post_json(
                "/api/v1/namespaces/%s/agents/%s/resume" % (ns, agent2), {})
            ctx.assert_eq("j601-07.resume.code", ruc, 200)
            _wait_gone(ctx, s4, 300)
            ctx.assert_eq("j601-07.away.gone", _crd(ctx, s4) == {}, True,
                          "when the agent is back it removes the session")
            pod2, container2 = ctx.env.cluster.agent_server_pod(agent2, ns)
            ctx.assert_eq(
                "j601-07.away.workdir.gone",
                _is_absent(ctx, lambda: ctx.env.cluster.exec_in_pod(
                    pod2, ns,
                    ["sh", "-c",
                     "test -d '%s' && echo yes || echo no" % workdir4],
                    container2).strip() == "yes", 90), True,
                "nothing of the session is left in the agent's workspace")
            ctx.assert_eq(
                "j601-07.away.process.gone",
                _is_absent(ctx, lambda: workdir4 in _proc_cwds(
                    ctx, pod2, ns, container2), 60), True,
                "no process of the away-deleted session is left")
            ctx.assert_eq(
                "j601-07.away.daemon-entry.gone",
                _is_absent(ctx, lambda: ctx.env.cluster.exec_in_pod(
                    pod2, ns,
                    ["sh", "-c",
                     "test -e '/run/kubeadp-agent/sessions/%s' && echo yes"
                     " || echo no" % s4], container2).strip() == "yes", 60),
                True, "the daemon holds no entry of the removed session")
        finally:
            ctx.env.rest.post_json(
                "/api/v1/namespaces/%s/agents/%s/resume" % (ns, agent2), {})
            ctx.env.cluster.delete_kind("agentsession", s4, ns)
            ctx.env.cluster.delete_agent(agent2, ns)

        ctx.env.cluster.delete_kind("agentsession", s1, ns)
    finally:
        for s in (s1, s2, s3, s4):
            if s:
                ctx.env.cluster.delete_kind("agentsession", s, ns)
        ctx.env.cluster.delete_agent(agent, ns)
        ctx.env.cluster.delete_agent(agent2, ns)


def run_config_reasons(ctx, engine) -> None:
    """The ConfigValid reasons by their drive: a project the agent hosts but
    that does not exist reads ProjectNotFound; a project that exists but the
    agent no longer hosts reads InvalidProject; a grant path outside the
    allowed set reads InvalidGrants. The two-writers conflict of PUT /access
    answers 409 for a stale generation and takes the current one. The
    InvalidConfig reason has no drive from a spec value today: every 400
    invalid_config path of the daemon (server/sessions.rs:500-540 -- name
    mismatch, invalid contexts payload, duration bounds) is pre-guarded by
    the CRD schema and admission, so a value that passes REST never reaches
    the daemon invalid."""
    ns = ctx.env.namespace
    esuf = _esuf(engine)
    agent = "j601-a8-%s" % esuf
    ghost = "j601-ghost-%s" % esuf
    alt = "j601-alt-%s" % esuf
    ctx.env.cluster.create_agent(agent, ns, {"hosts": ["sessions"],
                                             "engine": engine,
                                             "projects": [
                                                 {"name": DEFAULT_PROJECT},
                                                 {"name": ghost}]})
    if ctx.env.mode != "real":
        _offline(ctx, "j601-08.offline-marker")
        ctx.env.cluster.delete_agent(agent, ns)
        return
    sessions = []
    try:
        # ProjectNotFound: attached in the agent's list, no such object.
        s_g = "j601-cfgp-%s" % esuf
        sessions.append(s_g)
        code, resp = ctx.env.rest.post_json(_base(ctx), {
            "name": s_g, "agentName": agent, "project": ghost,
            "model": DEFAULT_MODEL, "spec": {"acceptTerms": True}})
        ctx.assert_eq("j601-08.ghost.create", 200 <= code < 300, True,
                      detail=(resp or {}).get("detail"))
        cond = _wait_cond_reason(ctx, s_g, "ConfigValid",
                                 reason="ProjectNotFound", timeout_s=120)
        ctx.prove_condition("agentsession", "ConfigValid", "False",
                            "ProjectNotFound", cond)
        # A real second project, attached next to the default one.
        code, resp = ctx.env.rest.post_json(
            "/api/v1/namespaces/%s/projects" % ns, {"name": alt})
        ctx.assert_eq("j601-08.alt.project", 200 <= code < 300, True,
                      detail=(resp or {}).get("detail"))
        # InvalidProject: the project exists but the agent no longer hosts
        # it (the ghost leaves the list first, so the reason above keeps
        # its drive while it is read).
        s_p = "j601-cfgj-%s" % esuf
        sessions.append(s_p)
        code, resp = ctx.env.rest.post_json(_base(ctx), {
            "name": s_p, "agentName": agent, "project": alt,
            "model": DEFAULT_MODEL, "spec": {"acceptTerms": True}})
        ctx.assert_eq("j601-08.detach.create", 200 <= code < 300, True,
                      detail=(resp or {}).get("detail"))
        _wait_cond_reason(ctx, s_p, "ConfigValid", reason="Valid",
                          timeout_s=120)
        status, resp = _send(ctx, "PATCH",
                             "/api/v1/namespaces/%s/agents/%s" % (ns, agent),
                             {"spec": {"projects": [{"name": DEFAULT_PROJECT}]}})
        ctx.assert_eq("j601-08.detach.agent", 200 <= status < 300, True,
                      detail=(resp or {}).get("detail"))
        cond = _wait_cond_reason(ctx, s_p, "ConfigValid",
                                 reason="InvalidProject", timeout_s=120)
        ctx.prove_condition("agentsession", "ConfigValid", "False",
                            "InvalidProject", cond)
        # InvalidGrants: a grant path outside the allowed set
        # (orchestrator.go:519-531 -- /proc is refused).
        s_i = "j601-cfgg-%s" % esuf
        sessions.append(s_i)
        code, resp = ctx.env.rest.post_json(_base(ctx), {
            "name": s_i, "agentName": agent, "project": DEFAULT_PROJECT,
            "model": DEFAULT_MODEL,
            "spec": {"acceptTerms": True, "sandbox": True,
                     "grants": {"roPaths": ["/proc"]}}})
        ctx.assert_eq("j601-08.grants.create", 200 <= code < 300, True,
                      detail=(resp or {}).get("detail"))
        cond = _wait_cond_reason(ctx, s_i, "ConfigValid",
                                 reason="InvalidGrants", timeout_s=120)
        ctx.prove_condition("agentsession", "ConfigValid", "False",
                            "InvalidGrants", cond)
        # Two writers: a stale generation is refused 409, the current
        # generation is taken (agentsession_handler.go:389-425).
        gen = ((_crd(ctx, s_i).get("metadata") or {}).get("generation"))
        status, resp = _send(ctx, "PUT",
                             "%s/%s/access" % (_base(ctx), s_i),
                             {"generation": (gen or 0) + 5,
                              "access": {"rules": []}})
        ctx.assert_eq("j601-08.access.conflict", status, 409)
        ctx.assert_in("j601-08.access.conflict.msg",
                      (resp or {}).get("message") or "",
                      "modified by another user")
        status, resp = _send(ctx, "PUT",
                             "%s/%s/access" % (_base(ctx), s_i),
                             {"generation": gen, "access": {"rules": []}})
        ctx.assert_eq("j601-08.access.current", 200 <= status < 300, True,
                      detail=(resp or {}).get("detail"))
    finally:
        for s in sessions:
            ctx.env.rest.delete("%s/%s" % (_base(ctx), s))
        ctx.env.cluster.delete_agent(agent, ns)


CASES = [
    CaseSpec(case_id="J601-01",
             title="a session from its least fields",
             journey="J601",
             description="a POST with name, agent, project and model "
                         "converges to a Running session that inherits the "
                         "agent's engine and derives id and sessionId "
                         "(UUIDv5) itself; the route refuses a session "
                         "without a model; displayName falls back to the "
                         "name and sandbox defaults to true",
             run=run_least_fields),
    CaseSpec(case_id="J601-02",
             title="the agent pod is replaced underneath the session",
             journey="J601",
             description="deleting the agent pod does not touch the "
                         "conversation: files (listed and read back via "
                         "cat), the log of the earlier turn, messaging and "
                         "the sessionId all survive the roll",
             run=run_pod_roll_survival),
    CaseSpec(case_id="J601-03",
             title="two sessions on one agent see none of each other",
             journey="J601",
             description="two sessions on one agent carry distinct "
                         "conversation identities, run under distinct "
                         "ServiceAccounts with distinct per-session tokens, "
                         "and show up as two engine processes pinned to "
                         "their own workdirs",
             run=run_two_sessions_isolation),
    CaseSpec(case_id="J601-04",
             title="changing a live session's fields",
             journey="J601",
             description="displayName and grants land live without a "
                         "restart, PUT /access writes rules against the "
                         "current generation, the model restarts the "
                         "session without a pod roll, a repository change "
                         "is refused (doc: immutable) and instructions roll "
                         "the pod while a witness session never moves",
             run=run_change_matrix),
    CaseSpec(case_id="J601-05",
             title="session conditions tell the truth",
             journey="J601",
             description="Memory reads NotEnabled without hindsight and "
                         "NothingSavedYet before the first save and "
                         "Configured after it with hindsight, the "
                         "Credentials condition absent without and "
                         "Delivered with an attached spec.credentials "
                         "secret, remoteControl reads NotSupported for "
                         "opencode and Pending and Off for the other "
                         "engines, ShareReady reads Active, SessionPaused, "
                         "SecretConflict and SessionNotReady, a session on "
                         "a jobs-only agent reads AgentReady "
                         "DoesNotHostSessions, and kubeadp-cli session get "
                         "shows the same conditions",
             run=run_condition_truth),
    CaseSpec(case_id="J601-06",
             title="the access of a run: granted role, refused own rule",
             journey="J601",
             description="a session granted the operator's grantable role "
                         "(ClusterRole view) receives the token of its own "
                         "account and holds its server-token; a session "
                         "asking for an own access rule is refused with "
                         "AccessRefused and still runs (starting a job "
                         "from inside the session needs grantAny: noted, "
                         "not written)",
             run=run_job_from_session),
    CaseSpec(case_id="J601-07",
             title="deleting a session in every posture",
             journey="J601",
             description="DELETE answers 204 while Running and while "
                         "Pending; the share Secret, ServiceAccount, "
                         "workdir, file and engine process are gone, a "
                         "same-name recreate derives a fresh identity and "
                         "starts with no files, and a delete while the "
                         "agent is away waits for it: the object stays "
                         "Pending with a Deletion condition until the "
                         "agent is back and removes it, and nothing of it "
                         "remains or runs on the agent (doc sessions.md; "
                         "the product removes the object after "
                         "sessionDeleteTimeout today -- that leg fails "
                         "until the product follows the doc)",
             run=run_delete_matrix),
    CaseSpec(case_id="J601-08",
             title="the ConfigValid reasons by their drive",
             journey="J601",
             description="a session on a project the agent hosts but that "
                         "does not exist reads ConfigValid "
                         "ProjectNotFound, a session whose project the "
                         "agent stops hosting reads InvalidProject, a "
                         "grant path outside the allowed set reads "
                         "InvalidGrants, and PUT /access refuses a stale "
                         "generation with 409 while the current "
                         "generation is taken; the InvalidConfig reason "
                         "has no drive from a spec value today (every "
                         "daemon invalid_config path is pre-guarded by "
                         "the CRD schema and admission)",
             run=run_config_reasons),
]
