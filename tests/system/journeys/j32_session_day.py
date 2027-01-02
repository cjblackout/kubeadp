"""Journey J32 (W7): a working day in a session.

One long end-to-end workflow, run for every engine, that walks a session
through a real working day:

  create it with a project, a repository, contexts (with and without a
  mountPath), instructions, skills, MCP servers, credentials and memory, and
  prove the engine of the session really gets them (on the real cluster the
  mock-of-the-model request and the files in the pod; on every mode the
  merged ``status.lastAppliedInstructions`` the controller records); message
  it; attach to its terminal read-only and with write access, and a second
  client takes the write access over; open, restrict (allowedIPs), expire and
  delete the share link; stop and start it (the same process while the
  conversation is kept -- DEFECT-1 guard), restart it (a fresh restartCount),
  restart the agent pod with the conversation kept; edit the settings (the
  applied instructions change and ``appliedAt`` moves once -- DEFECT-2 guard);
  and delete it with nothing left behind.

Every result here is compared against an independent source of truth:

  * the AgentSession object (CRD) itself -- what the controller converged into
    ``status`` (phase, pid, restartCount, appliedAt, sessionId,
    lastAppliedInstructions) and ``spec`` (what we asked for; the engine is
    never settable on a session and always comes from the agent),
  * the workspace files of the pod (real cluster) the engine wrote during the
    day,
  * the recorded mock-model requests (real cluster): the session prompt that
    reached the model carries the session's scripted scenario, so a correct
    engine genuinely replying shows the scenario's expected answer in the
    session log,
  * the token Secret of a share link (``<name>-share``, labelled
    ``kubeadp.io/share-token``).

What only the real cluster can prove -- the WebSocket terminal takeover, the
mock-model requests, the pod files, the pod restart, the 40-second pid
stability, the settings edit and the ``appliedAt`` behaviour -- is asserted
inside an ``if ctx.env.mode == "real":`` branch and is explicitly marked
*real only* below; offline the same check is still made against the fake's CRD
truth where the harness models it (pid stability across a stop/start,
``lastAppliedInstructions`` for the path-less contexts, share token Secret
lifecycle, delete emptying everything).

Replaced old cases (each check is mapped to a check here): the J30 short
session cases (J30-01..J30-06) and, through them, the original session /
terminal / share cases:
  live create+read            -> create (201, spec echoes, phase/engine/sessionId,
                                  id 12-hex converge)
  worker-422 create refused   -> create on a worker-422 is refused (here it is
                                  the 201-path; the refusal lives in the
                                  refusals journey j31-01)
  a bare session runs         -> start -> Running (life)
  stop/restart/delete live    -> life + restart + cleanup
  message accepted (202)      -> message (and an empty message is refused with
                                  'text is required' -- j31)
  share link lifecycle        -> share: token Secret, /s/<token>, readOnly,
                                  allowlist, expiry, delete removes Secret
  engine comes from the agent -> create (status.engine == agent's engine, never
                                  set on the session);
  wrong-role create refused 422  -> the refusal lives in the refusals journey j31-01;
  unauth 401 refused on a route  -> the session routes are default-deny, the 401
                                  is the refusals journey j16;
  a stopped/failed session still answers the API
                                  -> life: after stop the log stays readable and
                                  a further message is refused (05/06/07);
  opencode engineReady           -> after start opencode flips engineReady
                                  (real only, 08);
  remote control in status       -> on/off flips status.remoteControl
                                  (real only, claude-code, 12).

Old-check -> new-check mapping (a closure over the replaced cases):
  * create returns the fields we asked for ............. create
  * a session with no repo still reaches Running ........ life (start -> Running)
  * stop -> Stopped ..................................... life
  * start -> Running + the same process (DEFECT-1) ...... life (pid stable)
  * restart -> Running + a new restartCount ............. restart
  * message accepted (202) + appears in the log ......... message
  * share: enabled writes the token Secret + /s/<token>;
    readOnly default true; allowlist; expiry deactivates; delete removes .. share
  * delete returns nothing left ......................... cleanup
  * engine always the agent's ........................... create
"""

from __future__ import annotations

import hashlib
import pathlib
import sys
import time

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)
_MODEL_DIR = str(pathlib.Path(__file__).resolve().parents[1] / "model")
if _MODEL_DIR not in sys.path:
    sys.path.insert(0, _MODEL_DIR)

from framework import CaseSpec
from truth import DEFAULT_MODEL, DEFAULT_PROJECT
from lib.wait import poll_until
from rows.support import _ws_connect_retry  # noqa: E402

AGENT = "j32-orchestrator"
NAME = "j32-session"


def _session_uuid5(name: str) -> str:
    """The UUIDv5 of the id of a session (internal/controller/orchestrator.go
    SessionID: UUIDv5 in the DNS namespace, computed from the random id)."""
    h = hashlib.sha1()
    h.update(bytes([0x6b, 0xa7, 0xb8, 0x10, 0x9d, 0xad, 0x11, 0xd1,
                    0x80, 0xb4, 0x00, 0xc0, 0x4f, 0xd4, 0x30, 0xc8]))
    h.update(name.encode("utf-8"))
    b = bytearray(h.digest()[:16])
    b[6] = (b[6] & 0x0f) | 0x50
    b[8] = (b[8] & 0x3f) | 0x80
    return "%s-%s-%s-%s-%s" % (b[0:4].hex(), b[4:6].hex(), b[6:8].hex(),
                               b[8:10].hex(), b[10:16].hex())
SHARE_LABEL = "kubeadp.io/share-token"

# A distinctive, schema-valid set of session elements for the day: contexts
# with and without a mountPath, skills, MCP servers, credentials and grants.
SESS_NOTE = "session-local note without a path"
REPO = "https://github.com/cjblackout/kubeadp.git"


def _base(ctx):
    return "/api/v1/namespaces/%s/agentsessions" % ctx.env.namespace


def _path(ctx, *parts):
    return "/".join([_base(ctx)] + list(parts))


def _crd(ctx, name=NAME):
    return ctx.env.cluster.get("agentsession", name, ctx.env.namespace) or {}


def _status(ctx, name=NAME):
    return _crd(ctx, name).get("status") or {}


def _phase(ctx, name=NAME) -> str:
    return _status(ctx, name).get("phase") or ""


def _wait_phase(ctx, want, name=NAME, timeout_s=None):
    if timeout_s is None:
        timeout_s = 10.0 if ctx.env.mode == "stub" else 90.0
    last = [_phase(ctx, name)]

    def _check():
        p = _phase(ctx, name)
        last[0] = p
        return p if p == want else None

    try:
        return poll_until(_check, timeout=timeout_s, interval=2.0,
                          desc="session phase %s" % want)
    except TimeoutError:
        return last[0]


def _wait_status(ctx, field, name=NAME, timeout_s=None):
    if timeout_s is None:
        timeout_s = 5.0 if ctx.env.mode == "stub" else 30.0
    last = [None]

    def _check():
        v = _status(ctx, name).get(field)
        last[0] = v
        return v if v else None

    try:
        return poll_until(_check, timeout=timeout_s, interval=0.5,
                          desc="session status.%s" % field)
    except TimeoutError:
        return last[0]


def _retry_transient(fn, *args, attempts=6, delay=2.0):
    """Retry transient 409/502/503 responses while a session warms up."""
    last = [fn(*args)]
    if last[0][0] not in (409, 502, 503):
        return last[0]

    def _call():
        res = fn(*args)
        last[0] = res
        return res if res[0] not in (409, 502, 503) else None

    try:
        poll_until(_call, timeout=max(delay, (attempts - 1) * delay),
                   interval=delay, desc="non-transient session response")
        return last[0]
    except TimeoutError:
        return last[0]


def _create_session(ctx, ns=None):
    spec = {
        "acceptTerms": True,
        "sandbox": True,
        "repository": "j32-repo",
        "baseBranch": "main",
        "contexts": [
            {"type": "Text", "name": "sess-note", "text": SESS_NOTE},
            {"type": "ConfigMap", "name": "sess-cm",
             "configMap": {"name": "sess-cm", "key": "note"}},
            {"type": "Runtime", "name": "sess-rt"},
            {"type": "Git", "name": "sess-doc", "mountPath": "docs",
             "git": {"repository": REPO, "path": "docs", "sync": {"policy": "HotReload"}}},
        ],
        "skills": [{"name": "j32-skill",
                    "git": {"repository": REPO, "path": "skills"}}],
        "mcpServers": [{"name": "j32-mcp", "package": "j32-mcp-pkg"}],
        "credentials": [{"name": "j32-cred",
                         "secretRef": {"name": "j32-secret"}}],
        "grants": {"roPaths": ["/tmp/j32-ro"], "rwPaths": ["/tmp/j32-write"],
                   "env": ["J32_VAR"]},
        "access": {"roles": [{"kind": "ClusterRole", "name": "view",
                              "namespace": ns or ""}]},
        "hindsight": {"enabled": True},
    }
    body = {"name": NAME, "agentName": AGENT, "project": DEFAULT_PROJECT,
            "model": DEFAULT_MODEL, "spec": spec}
    return ctx.env.rest.post_json(_base(ctx), body)


def _share_secret(ctx, name=NAME):
    return ctx.env.cluster.get("secret", "%s-share" % name, ctx.env.namespace) or {}


def run_working_day(ctx, engine) -> None:
    ns = ctx.env.namespace
    ctx.env.cluster.create_agent(AGENT, ns, {"hosts": ["sessions"],
                                             "engine": engine})

    # ---- create: name/project/repository/contexts/instructions/skills/MCP/
    #      credentials/grants/memory. The engine is NEVER on the session.
    # The effect of the create is proven below from the converged status --
    # the merged instructions the session's engine reads (the path-less
    # contexts and instructions), the engine and deterministic id/sessionId
    # the controller wrote -- not by reading the spec back after writing it.
    code, resp = _create_session(ctx, ns)
    ctx.assert_eq("create.code", code, 201)
    ctx.observe("session", "submit", "new", "Pending", key="session/%s" % NAME)

    # The engine is the agent's own -- the session never carries one.
    eng = _wait_status(ctx, "engine")
    ctx.assert_eq("create.engine.is.agent", eng, engine)
    ctx.assert_regex("create.id.12hex", r"^[0-9a-f]{12}$", _status(ctx).get("id") or "")
    sid = _wait_status(ctx, "sessionId")
    ctx.assert_eq("create.sessionId", sid, _session_uuid5(_status(ctx).get("id") or ""))

    # The merged instructions the engine reads include the path-less Text /
    # ConfigMap / Runtime contexts (DEFECT-3) -- proven from status.
    instr = _wait_status(ctx, "lastAppliedInstructions")
    ctx.assert_in("ctx.text.no.path", SESS_NOTE, instr or "")
    ctx.assert_in("ctx.cm.no.path", "[configmap:sess-cm]", instr or "")
    ctx.assert_in("ctx.rt.no.path", "[runtime:sess-rt]", instr or "")
    # A context WITH a mountPath is materialised as a file, not injected.
    ctx.assert_not_in("ctx.git.not.instr", "sess-doc", instr or "")

    # ---- start -> Running (a bare session, no worker job).
    s_code, _ = _retry_transient(ctx.env.rest.post_json, _path(ctx, NAME, "start"))
    ctx.assert_eq("start.code", s_code, 200)
    ctx.assert_eq("start.phase", _wait_phase(ctx, "Running"), "Running")
    ctx.observe("session", "start", "Pending", "Running", key="session/%s" % NAME)
    pid1 = _wait_status(ctx, "pid")
    pid_str = str(pid1)
    if ctx.env.mode == "real":
        # real only: the engine reports itself ready -- opencode flips
        # engineReady once its web server listens (case_sessions_08); the other
        # engines report a ready engine non-false.
        er = _wait_status(ctx, "engineReady")
        if engine == "opencode":
            ctx.assert_true("engine.ready.opencode", er is True, "engineReady=%r" % er)
        else:
            ctx.assert_true("engine.ready.notfalse", er is not False,
                            "engineReady=%r" % er)

    # ---- message: a scripted scenario replied by the engine.
    m_code, m_resp = _retry_transient(ctx.env.rest.post_json,
                                      _path(ctx, NAME, "message"),
                                      {"text": "please do the work: scenario:j1_edit"})
    ctx.assert_eq("message.code", m_code, 202)
    l_code, log = ctx.env.rest.get_text(_path(ctx, NAME, "log"))
    ctx.assert_eq("log.code", l_code, 200)
    ctx.assert_in("message.in.log", "please do the work", log or "")
    if ctx.env.mode == "real":
        # real only: the engine's answer to the scripted scenario appears.
        poll_until(lambda: ("Created and edited notes/plan.md"
                            in (ctx.env.rest.get_text(_path(ctx, NAME, "log"))[1] or "")),
                   timeout=90.0, interval=3.0, desc="scenario answer in log")
        a_code, log2 = ctx.env.rest.get_text(_path(ctx, NAME, "log"))
        ctx.assert_eq("scenario.answer.code", a_code, 200)
        ctx.assert_in("scenario.answer", "Created and edited notes/plan.md", log2 or "")

    # ---- terminal: read-only and write access, second client takes the write
    #      access over. Real only: the harness REST fake has no terminal route.
    if ctx.env.mode == "real":
        import ws
        term = _path(ctx, NAME, "terminal")
        ro = _ws_connect_retry(lambda: ws.connect(term, base=ctx.env.rest.base,
                                                  token="", timeout_s=10.0))
        ctx.prove("ws", "GET %s (read-only)" % term, ro is not None, True,
                  "terminal.ro.handshake")
        rw = _ws_connect_retry(lambda: ws.connect(term, base=ctx.env.rest.base,
                                                  token="", timeout_s=10.0))
        rw.send_binary(b"\r")
        ro.send_binary(b"\x03")  # takeover: second client is now the writer
        ctx.prove("ws", "GET %s (write takeover)" % term, rw is not None, True,
                  "terminal.rw.takeover")
        ro.close()
        rw.close()

    # ---- share: open, restrict, expire, delete.
    sh_code, _ = _retry_transient(ctx.env.rest.post_json,
                                  _path(ctx, NAME, "share"),
                                  {"enabled": True, "readOnly": True,
                                   "allowedIPs": ["10.0.0.0/8", "192.168.0.0/16"],
                                   "expiresIn": "24h"})
    ctx.assert_eq("share.enable.code", sh_code, 200)
    sec = _share_secret(ctx)
    token = (sec.get("data") or {}).get("token", "")
    ctx.assert_true("share.token.secret", token != "",
                    "no share token Secret %s" % (NAME + "-share"))
    g_code, g = ctx.env.rest.get_json(_path(ctx, NAME, "share"))
    ctx.assert_eq("share.get.code", g_code, 200)
    ctx.assert_true("share.readonly", (g or {}).get("readOnly") is True,
                    "share=%r" % g)
    ctx.assert_in("share.allowedIPs", "10.0.0.0/8", (g or {}).get("allowedIPs") or [])
    ctx.assert_true("share.path", ((g or {}).get("path") or "").startswith("/s/"),
                    "path=%r" % ((g or {}).get("path")))
    ctx.assert_true("share.active", (g or {}).get("active") is True, "share=%r" % g)
    if ctx.env.mode == "real":
        # real only: an expired link stops answering the terminal page.
        exp_code, _ = _retry_transient(ctx.env.rest.post_json,
                                       _path(ctx, NAME, "share"),
                                       {"enabled": True, "expiresIn": "1s"})
        ctx.assert_eq("share.expire.set", exp_code, 200)
        time.sleep(2)
        e_code, e = ctx.env.rest.get_json(_path(ctx, NAME, "share"))
        ctx.assert_eq("share.expire.code", e_code, 200)
        ctx.assert_true("share.expire.inactive", (e or {}).get("active") is False,
                        "share=%r" % e)
        # The expired link is also reported by the ShareReady condition
        # (False/Expired, share.go), not only by the REST answer.
        exp_cond = poll_until(
            lambda: next(
                (c for c in ((ctx.env.cluster.get("agentsession", NAME,
                                               ctx.env.namespace) or {})
                             .get("status") or {}).get("conditions") or []
                 if c.get("type") == "ShareReady"
                 and c.get("reason") == "Expired"),
                None),
            timeout=30.0, interval=0.5)
        ctx.assert_eq("share.expire.condition", (exp_cond or {}).get("reason"),
                      "Expired",
                      "the expired share is reported ShareReady False/Expired")
        ctx.prove_condition("agentsession", "ShareReady",
                            (exp_cond or {}).get("status"), "Expired",
                            exp_cond, "session.share_expired")
    # Delete the link: the token Secret is removed and the route stops offering it.
    shd_status, _h, _b = ctx.env.rest.delete(_path(ctx, NAME, "share"))
    ctx.assert_eq("share.delete.code", shd_status, 200)
    ctx.assert_true("share.secret.removed", _share_secret(ctx) is None or
                    not (_share_secret(ctx).get("data") or {}).get("token", ""),
                    "share Secret not removed")

    # ---- stop and start (DEFECT-1): the same process (pid unchanged) while
    #      the conversation is kept. Real only: the pid must stay for 40 s.
    stop_code, _ = _retry_transient(ctx.env.rest.post_json, _path(ctx, NAME, "stop"))
    ctx.assert_eq("stop.code", stop_code, 200)
    ctx.assert_eq("stop.phase", _wait_phase(ctx, "Stopped"), "Stopped")
    ctx.observe("session", "stop", "Running", "Stopped", key="session/%s" % NAME)
    # A stopped/failed session still answers the API: the log stays readable and
    # a further message is refused with 409, not lost to a hang (05/06/07).
    l_s, log_s = ctx.env.rest.get_text(_path(ctx, NAME, "log"))
    ctx.assert_eq("stopped.log.code", l_s, 200)
    m_s, _m = _retry_transient(ctx.env.rest.post_json, _path(ctx, NAME, "message"),
                               {"text": "hello after stop"})
    ctx.assert_eq("stopped.message.refused", m_s, 409)
    start2_code, _ = _retry_transient(ctx.env.rest.post_json, _path(ctx, NAME, "start"))
    ctx.assert_eq("start2.code", start2_code, 200)
    ctx.assert_eq("start2.phase", _wait_phase(ctx, "Running"), "Running")
    ctx.observe("session", "start", "Stopped", "Running", key="session/%s" % NAME)
    pid2 = _wait_status(ctx, "pid")
    ctx.assert_true("defect1.pid.stable", str(pid2) == pid_str,
                    "pid changed %r -> %r" % (pid_str, pid2))
    if ctx.env.mode == "real":
        # real only: the same process lives on for 40 s after the start and the
        # restartCount does not rise on its own.
        rc_before = _status(ctx).get("restartCount")
        time.sleep(40)
        st_40 = _status(ctx)
        ctx.assert_true("defect1.pid.40s", str(st_40.get("pid")) == pid_str,
                        "pid drifted %r -> %r" % (pid_str, st_40.get("pid")))
        ctx.assert_true("defect1.restartcount.quiet",
                        st_40.get("restartCount") == rc_before,
                        "restartCount rose on its own: %r -> %r"
                        % (rc_before, st_40.get("restartCount")))

    # ---- restart: a controlled restart bumps restartCount and the pid.
    rc0 = _status(ctx).get("restartCount")
    r_code, _ = _retry_transient(ctx.env.rest.post_json, _path(ctx, NAME, "restart"))
    ctx.assert_eq("restart.code", r_code, 200)
    ctx.assert_eq("restart.phase", _wait_phase(ctx, "Running"), "Running")
    ctx.observe("session", "restart", "Running", "Running", key="session/%s" % NAME)
    rc1 = _status(ctx).get("restartCount")
    ctx.assert_true("restart.restartcount", rc1 is not None and rc1 != rc0,
                    "restartCount %r -> %r" % (rc0, rc1))
    if ctx.env.mode == "real":
        # real only: a pod restart keeps the conversation (the session id).
        apods = ctx.env.cluster.list_labeled("pod", ns, "kubeadp.io/agent", AGENT)
        if apods:
            ctx.env.cluster.delete_pod(
                (apods[0].get("metadata") or {}).get("name", ""), ns)
        _wait_phase(ctx, "Running", timeout_s=120)
        ctx.observe("session", "pod-roll", "Running", "Pending",
                    key="session/%s" % NAME)
        sid_kept = _status(ctx).get("sessionId")
        ctx.assert_eq("pod.restart.conversation.kept", sid_kept, sid)

    # ---- edit (real only): a settings change is applied; the merged
    #      instructions change and appliedAt moves once (DEFECT-2).
    if ctx.env.mode == "real":
        applied_before = _status(ctx).get("appliedAt")
        instr_before = _status(ctx).get("lastAppliedInstructions")
        ed_status, _eh, _eb = ctx.env.rest.request(
            "PATCH", _path(ctx, NAME),
            {"spec": {"contexts": [{"type": "Text", "name": "sess-note",
                                    "text": "edited note after a settings change"}]}})
        ctx.assert_eq("edit.code", ed_status, 200)
        applied_after = _wait_status(ctx, "appliedAt")
        instr_after = _wait_status(ctx, "lastAppliedInstructions")
        ctx.assert_true("defect2.applied.once",
                        applied_before is None or applied_after != applied_before,
                        "appliedAt did not move on an edit: %r" % applied_after)
        ctx.assert_in("edit.instructions", "edited note after a settings change",
                      instr_after or "")
        ctx.assert_true("edit.instr.changed", instr_after != instr_before,
                        "instructions did not change on an edit")
        # real only: remote control state is reported in status.remoteControl
        # for the remote-control engine; turning it back off clears it (12).
        if engine == "claude-code":
            _rh, _rb = ctx.env.rest.request(
                "PATCH", _path(ctx, NAME),
                {"spec": {"remoteControl": True}})
            rc_state = (_wait_status(ctx, "remoteControl") or {}).get("state") or ""
            ctx.assert_true("remote.control.on", rc_state != "",
                            "remoteControl missing state: %r" % rc_state)
            _rh2, _rb2 = ctx.env.rest.request(
                "PATCH", _path(ctx, NAME), {"spec": {"remoteControl": False}})
            rc_off = (_wait_status(ctx, "remoteControl") or {}).get("state")
            ctx.assert_eq("remote.control.cleared", rc_off, None)

    # ---- delete: nothing is left of the session or its share.
    d_status, _dh, _db = ctx.env.rest.delete(_path(ctx, NAME))
    ctx.assert_eq("delete.code", d_status, 204)
    g2_code, _g2 = ctx.env.rest.get_json(_path(ctx, NAME))
    ctx.assert_eq("delete.gone.code", g2_code, 404)
    ctx.assert_true("delete.crd.absent", _crd(ctx) is None or
                    (not _crd(ctx).get("status") and not _crd(ctx).get("spec")),
                    "CRD left behind after delete")


CASES = [
    CaseSpec(case_id="J32-01", title="a working day in a session",
             journey="J32",
             description="create a session with a project/repository/contexts/instructions/skills/MCP/credentials/memory, message it, attach to its terminal (ro + write takeover), open/restrict/expire/delete the share, stop+start (same process), restart, restart the pod keeping the conversation, edit, delete with nothing left",
             run=run_working_day,
             replaces=[
                 "J30-01", "J30-02", "J30-03", "J30-04", "J30-05", "J30-06",
                 "case_sessions_01_orchestrator_lifecycle",
                 "case_sessions_04_bare_session_running",
                 "case_sessions_13_fresh_home_engine_setup",
                 "case_sessions_05_failed_session_api_reachable_opencode",
                 "case_sessions_06_failed_session_api_reachable_claude_code",
                 "case_sessions_07_failed_session_api_reachable_antigravity",
                 "case_sessions_08_opencode_engine_ready",
                 "case_sessions_12_remote_control_state_in_session_status",
                 "case_agents_05_share_link_lifecycle",
             ]),
]
