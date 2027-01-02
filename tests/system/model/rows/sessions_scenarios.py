# Copyright Contributors to the kubeadp project
"""The drivers, the scenarios, the observer and the invariant of the
sessions area. A driver acts in one way (rest or cli), a scenario walks a
line of use over a whole session, the observer records phase transitions,
the invariant reports unknown phases.
"""

from __future__ import annotations

import base64
import json
import os
import re
import subprocess
import time

import contract as c
from lib.wait import poll_until

from rows.support import (
    _SESSION_LIST_SRC,
    _cond_named,
    _daemon_named,
    _engine_home,
    _ensure_configmap,
    _exec_in,
    _log_events,
    _make_session,
    _obj_named,
    _open_ws,
    _patch_spec,
    _phase_of,
    _pod_uids,
    _procs_named,
    _scen_agent,
    _scen_sweep,
    _session_log,
    _session_url,
    _share_token,
    _share_ws,
    _start_session,
    _stays,
    _term_ws,
    _touch_bridge,
    _use_gitea,
    _wait_running,
    _within,
    _write_creds,
    _write_creds_at,
    _ws_answer,
    _ws_closed,
    _ws_read,
)



# --- actions in several ways ---------------------------------------------------

@c.driver("message session", "rest")
def message_session_rest(world, text="hello from the rows"):
    world.ctx.env.rest.post_json(world.url("AgentSession") + "/message", {"text": text})

@c.driver("message session", "cli")
def message_session_cli(world, text="hello from the rows"):
    rest, ns = world.ctx.env.rest, world.ctx.env.namespace
    world.ctx.prove_cli("session message",
                        ["session", "message", world.names["AgentSession"], text,
                         "--server", rest.base, "--token", rest.token, "-n", ns],
                        text)

@c.driver("start session", "rest")
def start_session_rest(world):
    world.ctx.env.rest.post_json(world.url("AgentSession") + "/start", {})

@c.driver("start session", "cli")
def start_session_cli(world):
    rest, ns = world.ctx.env.rest, world.ctx.env.namespace
    world.ctx.prove_cli("session start",
                        ["session", "start", world.names["AgentSession"],
                         "--server", rest.base, "--token", rest.token, "-n", ns],
                        world.names["AgentSession"])

@c.driver("stop session", "rest")
def stop_session_rest(world):
    world.ctx.env.rest.post_json(world.url("AgentSession") + "/stop", {})

@c.driver("stop session", "cli")
def stop_session_cli(world):
    rest, ns = world.ctx.env.rest, world.ctx.env.namespace
    world.ctx.prove_cli("session stop",
                        ["session", "stop", world.names["AgentSession"],
                         "--server", rest.base, "--token", rest.token, "-n", ns],
                        world.names["AgentSession"])

@c.scenario("agent: is deleted while runs are active, and leaves nothing or what the policy keeps")
def agent_deletion_cascades_to_its_sessions(world, **_):
    """A session belongs to its agent: deleting the agent deletes its sessions.

    Two sessions of a dedicated agent, one running and one stopped, each with
    its share Secret, its ServiceAccount and an access binding. The agent is
    deleted; both session objects, their Secrets, ServiceAccounts, bindings
    and share links are gone and nothing hangs on a finalizer (an object a
    finalizer still holds would stay visible here). An agent created again
    under the same name - with a retained volume, so the daemon's
    applied_sessions store (orchestrate/entry.rs) survives - starts none of
    them.

    The last legs carry a new rule: today the daemon loads such sessions
    again at its next start without an object in the cluster, so they fail
    until the product follows it.
    """
    ctx = world.ctx
    cluster, rest, ns = ctx.env.cluster, ctx.env.rest, ctx.env.namespace
    base = ctx.env.rest.base
    stem = re.sub(r"[^a-z0-9-]", "-", world.names["Agent"].lower()).strip("-")
    agent = ("%s-cascade" % stem)[:50].rstrip("-")
    s1, s2 = "%s-run" % agent, "%s-halt" % agent
    roles = [{"kind": "ClusterRole", "name": "view"}]
    retain = {"sessions": {"size": "1Gi", "deletionPolicy": "Retain"},
              "workspace": {"size": "1Gi", "deletionPolicy": "Retain"}}

    def session_url(name):
        return "/api/v1/namespaces/%s/agentsessions/%s" % (ns, name)

    def make_session(name):
        code, body = rest.post_json("/api/v1/namespaces/%s/agentsessions" % ns, {
            "name": name, "agentName": agent, "project": "mock-project",
            "model": "mock-model-a",
            "spec": {"acceptTerms": True, "access": {"roles": roles}},
        })
        ctx.assert_eq("agent-cascade.create.%s" % name, 200 <= code < 300, True,
                      detail=json.dumps(body or {})[:200])
        return code

    def phase_of(name):
        return (cluster.get("agentsession", name, ns).get("status") or {}).get("phase")

    def sweep():
        """Best effort: the scenario never leaves its objects behind."""
        for name in (s1, s2):
            cluster.delete_kind("agentsession", name, ns, wait=False)
        cluster.delete_kind("agent", agent, ns, wait=False)
        for vol in ("-server-sessions", "-server-workspace"):
            cluster.delete_kind("persistentvolumeclaim", agent + vol, ns)

    cluster.create_agent(agent, ns, {"persistence": retain})
    try:
        # The running one and the stopped one, each with access (ServiceAccount
        # and binding) and a share (Secret).
        make_session(s1)
        rest.post_json(session_url(s1) + "/start", {})
        ctx.assert_eq("agent-cascade.first.running",
                      _within(world, lambda: phase_of(s1) == "Running", 180.0), True)
        make_session(s2)
        rest.post_json(session_url(s2) + "/start", {})
        ctx.assert_eq("agent-cascade.second.started",
                      _within(world, lambda: phase_of(s2) == "Running", 180.0), True)
        rest.post_json(session_url(s2) + "/stop", {})
        ctx.assert_eq("agent-cascade.second.stopped",
                      _within(world, lambda: phase_of(s2) == "Stopped", 120.0), True)

        uids, sas = {}, {}
        for name in (s1, s2):
            obj = cluster.get("agentsession", name, ns) or {}
            uids[name] = (obj.get("metadata") or {}).get("uid") or ""
            sas[name] = (((obj.get("status") or {}).get("access") or {})
                         .get("serviceAccountName")) or ("kubeadp-session-%s" % name)
            rest.post_json(session_url(name) + "/share", {"enabled": True})
            ctx.assert_eq(
                "agent-cascade.share.%s" % name,
                _within(world, lambda n=name: bool(cluster.get(
                    "secret", "%s-share" % n, ns)), 120.0), True)

        def everything_gone():
            checks = [not cluster.get("agent", agent, ns)]
            for name in (s1, s2):
                checks += [not cluster.get("agentsession", name, ns),
                           not cluster.get("secret", "%s-share" % name, ns),
                           not cluster.get("serviceaccount", sas[name], ns)]
                if uids[name]:
                    checks.append(not cluster.list_labeled(
                        "rolebinding", ns, "kubeadp.io/access-owner-uid", uids[name]))
            return all(checks)

        cluster.delete_kind("agent", agent, ns, wait=False)
        ctx.assert_eq("agent-cascade.agent.gone",
                      _within(world, lambda: not cluster.get("agent", agent, ns), 300.0), True)
        # Objects a finalizer still holds would stay visible here: the assert
        # below covers both the GC of every dependent and an unblocked delete.
        ctx.assert_eq("agent-cascade.dependents.gone",
                      _within(world, everything_gone, 240.0), True)

        # The same name again, the retained volume (and the daemon's
        # applied_sessions store on it) comes back with it.
        cluster.create_agent(agent, ns, {"persistence": retain})
        ctx.assert_eq("agent-cascade.recreated",
                      _within(world, lambda: bool(cluster.get("agent", agent, ns)), 240.0), True)

        def daemon_names():
            """The session names the daemon holds, None while it does not answer."""
            try:
                pod, container = cluster.agent_server_pod(agent, ns)
                out = cluster.exec_in_pod(
                    pod, ns, ["sh", "-c", _SESSION_LIST_SRC], container)
                return json.loads(out or "[]")
            except Exception:
                return None

        seen, reads = [], 0
        for _ in range(30):
            names = daemon_names()
            if names is not None:
                reads += 1
                seen = names
                if not (set(names) & {s1, s2}):
                    break
            time.sleep(2.0)
        ctx.assert_eq("agent-cascade.daemon.list.reads", reads > 0, True,
                      "the daemon session list answered")
        # New rule: none of the deleted sessions comes back - not as an
        # object, not in the daemon list, on the retained volume either.
        ctx.assert_eq("agent-cascade.restarted.none", sorted(set(seen) & {s1, s2}), [])
        ctx.assert_eq("agent-cascade.objects.back",
                      (cluster.get("agentsession", s1, ns),
                       cluster.get("agentsession", s2, ns)), ({}, {}))
    finally:
        sweep()



# --- the session lines ---------------------------------------------------------

@c.scenario("session: is opened in the terminal of the console, takes keys, sizes and paste")
def session_terminal_keys(world, engine=None, **_):
    """The console terminal of a running session: the stream opens with a
    state or output frame, pasted keys reach the engine (the mock answers
    'm<n>: ...'), a resize is taken and the stream stays alive after it."""
    ctx = world.ctx
    agent = _scen_agent(world, engine, "term")
    name = "%s-term" % agent
    try:
        _make_session(world, name, agent)
        _start_session(world, name)
        _wait_running(world, name)
        ws = _open_ws(lambda: _term_ws(world, name, "rw"))
        ctx.assert_eq("session-terminal.open", ws is not None, True,
                      "the console terminal opens as a websocket")
        try:
            if ws is None:
                return
            ctx.assert_eq(
                "session-terminal.frames",
                any(op in (0x1, 0x2) and p for op, p in _ws_read(ws, 15.0)), True,
                "a state or terminal frame arrives at once")
            ctx.assert_eq("session-terminal.keys",
                          bool(re.search(rb"m\d+:", _ws_answer(ws, b"hello\n"))),
                          True, "the pasted keys are answered by the engine")
            ws.send_text(json.dumps({"type": "resize", "cols": 120, "rows": 40}))
            ctx.assert_eq("session-terminal.after-resize",
                          bool(re.search(rb"m\d+:", _ws_answer(ws, b"again\n"))),
                          True, "the stream answers after a resize")
        finally:
            if ws is not None:
                ws.close()
        # The command line attaches to the same terminal: a session that is
        # not there is refused with the server's answer, and a --write
        # attach pastes keys into the engine.  The proof of the write is
        # the engine's own action on those keys - the command they carry
        # runs and its marker file lands in the session workdir, read back
        # from the pod; the exit status alone would prove a route, not a
        # write.  The attach ends on the end of the pipe: the client sees
        # the input closed, hands the terminal back and waits for the
        # server's close (terminal.rs bridge).
        rest, ns = ctx.env.rest, ctx.env.namespace
        ctx.prove_cli("session attach",
                      ["session", "attach", "%s-missing" % name,
                       "--server", rest.base, "--token", rest.token,
                       "-n", ns],
                      "the server refused the terminal", code=1,
                      refusal="no such object")
        proc = subprocess.Popen(
            [os.environ.get("KUBEADP_CLI", "kubeadp-cli"),
             "session", "attach", name, "--write",
             "--server", rest.base, "--token", rest.token, "-n", ns],
            stdin=subprocess.PIPE, stdout=subprocess.PIPE,
            stderr=subprocess.STDOUT)
        proc.stdin.write(b"RUN: echo cli-attach > cli-attach.txt\n")
        proc.stdin.close()
        try:
            proc.communicate(timeout=120)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.communicate()
            ctx.fail("session-terminal.cli-attach.hang",
                     "the command line did not end within 120s")
        ctx.assert_eq("session-terminal.cli-attach.code",
                      proc.returncode, 0, "the command line ended cleanly")
        wd = (_obj_named(world, name).get("status") or {}).get("workDir") or ""
        ctx.assert_eq(
            "session-terminal.cli-attach.landed",
            _within(world, lambda: "cli-attach" in _exec_in(
                world, agent,
                ["sh", "-c",
                 "cat '%s/cli-attach.txt' 2>&-; true" % wd]), 120.0),
            True, "the keys the command line pasted reached the engine")
    finally:
        _scen_sweep(world, agent, name)

@c.scenario("session: shows two viewers the same terminal")
def session_two_viewers(world, engine=None, **_):
    """Two attachments (one writable, one read-only) sit on the same
    terminal: keys pasted in the writable one are echoed into both."""
    ctx = world.ctx
    agent = _scen_agent(world, engine, "two")
    name = "%s-two" % agent
    try:
        _make_session(world, name, agent)
        _start_session(world, name)
        _wait_running(world, name)
        rw = _open_ws(lambda: _term_ws(world, name, "rw"))
        ro = _open_ws(lambda: _term_ws(world, name, "ro"))
        ctx.assert_eq("session-viewers.open", (rw is not None, ro is not None),
                      (True, True), "both viewers attach")
        try:
            if rw is None or ro is None:
                return
            rw.send_binary(b"shared keys\n")
            for label, sock in ("rw", rw), ("ro", ro):
                blob = b"".join(p for op, p in _ws_read(sock, 8.0) if op == 0x2)
                ctx.assert_eq("session-viewers.%s.keys" % label,
                              bool(re.search(rb"m\d+:", blob)), True,
                              "the same terminal output reaches both viewers")
        finally:
            for sock in (rw, ro):
                if sock is not None:
                    sock.close()
    finally:
        _scen_sweep(world, agent, name)

def _share_ws_ready(world, token, mode="ro", timeout_s=120.0):
    """A share websocket whose handshake is retried while the server
    answers its documented, retryable 503 (the agent not ready yet, or the
    daemon's engine still warming up); any other refused handshake is
    raised at once."""
    from ws import WsError
    deadline = time.monotonic() + timeout_s
    while True:
        try:
            return _share_ws(world, token, mode=mode)
        except WsError as e:
            if "503" not in str(e) or time.monotonic() >= deadline:
                raise
            time.sleep(2.0)

@c.scenario("session: is shared by a link read-only, and by a link that may write")
def session_share_links(world, engine=None, **_):
    """The share link bridges the same terminal: with readOnly on, pasted
    keys reach no engine; the info route names the link read-only; with
    readOnly off the same link writes and the engine answers."""
    ctx = world.ctx
    agent = _scen_agent(world, engine, "shr")
    name = "%s-shr" % agent
    try:
        _make_session(world, name, agent)
        _start_session(world, name)
        _wait_running(world, name)
        ctx.env.rest.post_json(_session_url(world, name) + "/share",
                               {"enabled": True, "readOnly": True})
        token = _share_token(world, name)
        # The info route answers 503 'The agent of this session is not
        # running. Try again later.' (share_handler.go errShareWaiting)
        # while the agent's Ready status lags the session that is already
        # running: retry that documented answer, nothing else.
        code, info = ctx.env.rest.get_json("/s/%s/info" % token)
        deadline = time.monotonic() + 120.0
        while code == 503 and time.monotonic() < deadline:
            time.sleep(2.0)
            code, info = ctx.env.rest.get_json("/s/%s/info" % token)
        ctx.assert_eq("session-share.info.read-only",
                      (code, (info or {}).get("readOnly")), (200, True))
        # The CLI refuses a share of a session that is not there: non-zero
        # exit with the server's 404 (HttpStatusError prints "HTTP 404 from
        # <path>: <body>", the binary exits 1) - the 'no such object'
        # refusal of the share and unshare commands.
        rest, ns = ctx.env.rest, ctx.env.namespace
        for cmd in ("share", "unshare"):
            ctx.prove_cli("session %s" % cmd,
                          ["session", cmd, "%s-missing" % name,
                           "--server", rest.base, "--token", rest.token,
                           "-n", ns],
                          "HTTP 404", code=1, refusal="no such object")
        link = _open_ws(lambda: _share_ws_ready(world, token, "ro"))
        ctx.assert_eq("session-share.link.open", link is not None, True,
                      "the share link opens as a websocket")
        try:
            if link is None:
                return
            # What the link shows at open is the engine's own start output,
            # not an echo; so read it BEFORE the keys and compare both
            # windows: neither may carry an engine answer.
            before = b"".join(p for op, p in _ws_read(link, 4.0) if op == 0x2)
            after = _ws_answer(link, b"nope\n")
            ctx.assert_eq("session-share.read-only.keys",
                          (re.search(rb"m\d+:", before),
                           re.search(rb"m\d+:", after)),
                          (None, None),
                          "the read-only link drops the keys (the output at "
                          "open is the engine's own start, not an echo)")
        finally:
            if link is not None:
                link.close()
        _patch_spec(world, name, {"share": {"enabled": True, "readOnly": False}})
        link = _open_ws(lambda: _share_ws_ready(world, token, "rw"))
        ctx.assert_eq("session-share.link.reopen", link is not None, True)
        try:
            if link is None:
                return
            ctx.assert_eq("session-share.writable.keys",
                          bool(re.search(rb"m\d+:", _ws_answer(link, b"yes\n"))),
                          True, "the writable link carries the keys to the engine")
        finally:
            if link is not None:
                link.close()
    finally:
        _scen_sweep(world, agent, name)

@c.scenario("session: loses its viewers at once when the link is withdrawn or runs out")
def session_share_withdrawn(world, engine=None, **_):
    """A viewer of a withdrawn link is dropped (the server closes the
    websocket within the revalidate tick) and an expired link refuses a
    new viewer at once."""
    ctx = world.ctx
    agent = _scen_agent(world, engine, "wth")
    name = "%s-wth" % agent
    try:
        _make_session(world, name, agent)
        _start_session(world, name)
        _wait_running(world, name)
        ctx.env.rest.post_json(_session_url(world, name) + "/share",
                               {"enabled": True, "readOnly": True})
        token = _share_token(world, name)
        link = _open_ws(lambda: _share_ws(world, token, "ro"))
        ctx.assert_eq("session-share.viewer.open", link is not None, True,
                      "the viewer attaches before the withdraw")
        try:
            if link is None:
                return
            _ws_read(link, 5.0)
            _patch_spec(world, name, {"share": {"enabled": False}})
            ctx.assert_eq("session-share.withdrawn", _ws_closed(link, 25.0), True,
                          "the withdrawn link drops its viewer")
        finally:
            if link is not None:
                link.close()
        # The link runs out by the duration the request names: expiresIn is
        # a Go duration (agentsession_share_handler.go:119-130); 1s expires
        # at once.
        ctx.env.rest.post_json(_session_url(world, name) + "/share",
                               {"enabled": True, "expiresIn": "1s"})
        token = _share_token(world, name)
        ctx.assert_eq("session-share.expired",
                      _within(world, lambda: _cond_named(
                          world, name, "ShareReady").get("reason") == "Expired",
                          60.0), True)
        refused = False
        try:
            _share_ws(world, token, "ro")
        except Exception:
            refused = True
        ctx.assert_eq("session-share.expired.refused", refused, True,
                      "the expired link refuses a new viewer at once")
    finally:
        _scen_sweep(world, agent, name)

@c.scenario("session: takes a changed model, name, instruction and grant as documented")
def session_changed_fields(world, engine=None, **_):
    """Every change channel of a running session at work: the model and the
    remote name reach the daemon configuration (the applied hash moves), an
    instruction rolls the agent pod, and a grant lands in the bindings."""
    ctx = world.ctx
    agent = _scen_agent(world, engine, "chg")
    name = "%s-chg" % agent
    # spec.instructions is a ConfigMap key selector (agentsession_types.go
    # :162-165): the instruction text lives in a ConfigMap key, and a change
    # of the selector is the instruction change that rolls the pod.
    cm = "%s-cm" % agent
    _ensure_configmap(world, cm, {"a.md": "first instructions\n",
                                  "b.md": "second instructions\n"})
    try:
        _make_session(world, name, agent,
                      spec={"instructions": {"name": cm, "key": "a.md"}})
        _start_session(world, name)
        _wait_running(world, name)
        hash0 = _daemon_named(world, agent, name).get("config_hash")
        pods0 = _pod_uids(world, agent)

        def hash_moved():
            return _daemon_named(world, agent, name).get("config_hash") not in (
                "", None, hash0)

        _patch_spec(world, name, {"model": "mock-model-b"})
        ctx.assert_eq("session-changed.model",
                      _within(world, hash_moved, 60.0), True)
        _patch_spec(world, name, {"remoteName": "renamed-session"})
        ctx.assert_eq("session-changed.name",
                      _within(world, hash_moved, 60.0), True)
        _patch_spec(world, name, {"instructions": {"name": cm, "key": "b.md"}})
        ctx.assert_eq("session-changed.instruction",
                      _within(world, lambda: _pod_uids(world, agent) != pods0,
                              180.0), True)
        _patch_spec(world, name, {"access": {"roles": [
            {"kind": "ClusterRole", "name": "view"}]}})

        def granted():
            return ("granted" in [
                (b.get("state") or "") for b in
                (((_obj_named(world, name).get("status") or {}).get("access")
                  or {}).get("bindings") or [])])

        ctx.assert_eq("session-changed.grant",
                      _within(world, granted, 120.0), True)
    finally:
        _scen_sweep(world, agent, name)

@c.scenario("session: restarts alone; the other sessions of the agent go on")
def session_restarts_alone(world, engine=None, **_):
    """A restart touches one session: its engine process is replaced while
    the other session of the same agent keeps its process and stays
    Running."""
    ctx = world.ctx
    agent = _scen_agent(world, engine, "rst")
    s1, s2 = "%s-a" % agent, "%s-b" % agent
    try:
        for n in (s1, s2):
            _make_session(world, n, agent)
            _start_session(world, n)
        _wait_running(world, s1)
        _wait_running(world, s2)
        pid1 = _daemon_named(world, agent, s1).get("pid")
        pid2 = _daemon_named(world, agent, s2).get("pid")
        ctx.env.rest.post_json(_session_url(world, s1) + "/restart", {})
        ctx.assert_eq("session-restart.alone",
                      _within(world, lambda: _daemon_named(
                          world, agent, s1).get("pid") not in (None, "", pid1),
                          120.0), True)
        ctx.assert_eq("session-restart.other-kept",
                      _daemon_named(world, agent, s2).get("pid"), pid2,
                      "the other session keeps its engine process")
        ctx.assert_eq("session-restart.other-running",
                      _within(world, lambda: _phase_of(world, s2) == "Running",
                              30.0), True)
    finally:
        _scen_sweep(world, agent, s1, s2)

@c.scenario("session: is suspended and resumed with its conversation")
def session_suspend_resume(world, engine=None, **_):
    """Suspension is a REST-side change (the pod stays), the engine process
    goes away and comes back, and the session keeps its identity and its
    history (the log still carries the first 'started')."""
    ctx, ns = world.ctx, world.ctx.env.namespace
    agent = _scen_agent(world, engine, "sus")
    name = "%s-sus" % agent
    try:
        _make_session(world, name, agent)
        _start_session(world, name)
        _wait_running(world, name)
        sid0 = (_obj_named(world, name).get("status") or {}).get("sessionId")
        ctx.assert_eq("session-suspend.started-history",
                      "started" in _log_events(_session_log(world, name)), True)
        _patch_spec(world, name, {"suspended": True})
        ctx.assert_eq("session-suspend.paused",
                      _within(world, lambda: _daemon_named(
                          world, agent, name).get("paused") is True, 60.0), True)
        ctx.assert_eq("session-suspend.no-process",
                      _within(world, lambda: _procs_named(world, agent, name) == [],
                              60.0), True)
        # A suspended (paused) session takes no message: the daemon refuses
        # the delivery with 409 not_running (sessions.rs paused -> NotRunning,
        # the refusal the model lists for a stopped session).
        mcode, mbody = world.ctx.env.rest.post_json(
            _session_url(world, name) + "/message", {"text": "while suspended"})
        ctx.assert_eq("session-suspend.message-refused", mcode, 409)
        ctx.assert_in("session-suspend.message-refusal",
                      "not_running", json.dumps(mbody or {}))
        _patch_spec(world, name, {"suspended": False})
        ctx.assert_eq("session-suspend.process-back",
                      _within(world, lambda: bool(_procs_named(world, agent, name)),
                              120.0), True)
        ctx.assert_eq("session-suspend.log-kept",
                      "started" in _log_events(_session_log(world, name)), True)
        ctx.assert_eq("session-suspend.identity",
                      (_obj_named(world, name).get("status") or {}).get("sessionId"),
                      sid0)
    finally:
        _scen_sweep(world, agent, name)

@c.scenario("session: reports remote control as on, off, waiting and not supported")
def session_remote_control(world, engine=None, **_):
    """The daemon reads the engine's remote-control state: opencode has
    none (the field stays empty), claude-code waits after the start and
    follows the sessions file the mock writes (a bridgeSessionId means on,
    gone again means off)."""
    ctx = world.ctx
    agent = _scen_agent(world, engine, "rmt")
    name = "%s-rmt" % agent

    def state():
        return (_daemon_named(world, agent, name).get("remote_control") or {}).get("state")

    try:
        _make_session(world, name, agent)
        _start_session(world, name)
        _wait_running(world, name)
        if (engine or "") == "opencode":
            ctx.assert_eq("session-remote.unsupported",
                          _daemon_named(world, agent, name).get("remote_control")
                          in (None, {}), True,
                          "an engine without remote control reports none")
            return
        ctx.assert_eq("session-remote.waiting",
                      _within(world, lambda: state() == "Pending", 60.0), True,
                      "the start waits for the engine to connect")
        ctx.assert_eq("session-remote.file", _touch_bridge(world, agent, "bridge-1"),
                      "ok", "the mock's sessions file carries the bridge")
        ctx.assert_eq("session-remote.on",
                      _within(world, lambda: state() == "On", 60.0), True)
        ctx.assert_eq("session-remote.file-off", _touch_bridge(world, agent, ""),
                      "ok")
        ctx.assert_eq("session-remote.off",
                      _within(world, lambda: state() == "Off", 60.0), True)
    finally:
        _scen_sweep(world, agent, name)

@c.scenario("session: accepts the terms of the engine as its spec says")
def session_accept_terms(world, engine=None, **_):
    """An engine that demands accepted terms refuses to start a session
    without them and starts once the spec accepts them (the mock
    antigravity carries the gate); an engine without a gate starts the
    session as it is."""
    ctx = world.ctx
    agent = _scen_agent(world, engine, "trm")
    name = "%s-trm" % agent
    try:
        _make_session(world, name, agent, spec={"acceptTerms": False})
        _start_session(world, name)
        if (engine or "") == "antigravity":
            ctx.assert_eq("session-terms.refused",
                          _within(world, lambda: "refused" in _log_events(
                              _session_log(world, name)), 90.0), True,
                          "the engine refuses the session without the terms")
            _patch_spec(world, name, {"acceptTerms": True})
        _wait_running(world, name)
    finally:
        _scen_sweep(world, agent, name)

@c.scenario("session: uses a renewed sign-in without a restart")
def session_signin_renewed(world, engine=None, **_):
    """Renewing the engine credentials in place (file present, file
    present) is invisible to a running session: the process is not
    replaced and the session is not reported signed out."""
    ctx = world.ctx
    agent = _scen_agent(world, engine, "ren")
    name = "%s-ren" % agent
    try:
        _make_session(world, name, agent)
        _start_session(world, name)
        _wait_running(world, name)
        pid0 = _daemon_named(world, agent, name).get("pid")
        renewed = True
        if (engine or "") == "claude-code":
            renewed = _write_creds(world, agent, name)
        ctx.assert_eq("session-renew.creds", renewed, True,
                      "the renewed sign-in was written in place")
        ctx.assert_eq("session-renew.quiet",
                      _stays(lambda: _daemon_named(
                          world, agent, name).get("pid") == pid0, 45.0), True,
                      "the session is not restarted by the renewal")
        ctx.assert_eq("session-renew.signed-out-free",
                      "signed_out" not in _log_events(_session_log(world, name)),
                      True)
    finally:
        _scen_sweep(world, agent, name)

@c.scenario("session: reports an expired sign-in and names the way to renew it")
def session_signin_expired(world, engine=None, **_):
    """A session whose engine is signed out does not start: the operator
    reports EngineSignedOut/NotSignedIn with the message naming the Auth
    tab and the log records the signed-out event; with the credentials in
    the home the readiness probe inherits, the session starts (the way the
    renewal works)."""
    ctx = world.ctx
    agent = _scen_agent(world, engine, "exp")
    name = "%s-exp" % agent
    try:
        _make_session(world, name, agent)
        _start_session(world, name)
        if (engine or "") != "claude-code":
            _wait_running(world, name)
            ctx.assert_eq("session-expiry.other-engine-ok",
                          _cond_named(world, name, "EngineSignedOut"), {},
                          "no sign-in report while the session is healthy")
            return
        ctx.assert_eq("session-expiry.signed-out",
                      _within(world, lambda: _cond_named(
                          world, name, "EngineSignedOut").get("reason")
                          == "NotSignedIn", 120.0), True)
        ctx.assert_eq("session-expiry.names-renewal",
                      "Auth tab" in (_cond_named(
                          world, name, "EngineSignedOut").get("message") or ""),
                      True)
        ctx.assert_eq("session-expiry.signed-out-event",
                      "signed_out" in _log_events(_session_log(world, name)),
                      True)
        ctx.assert_eq("session-expiry.creds-taken",
                      _write_creds_at(world, agent, "/home/agent"), True,
                      "the sign-in is placed in the home the readiness "
                      "probe inherits (the supervisor's HOME)")
        ctx.assert_eq("session-expiry.starts",
                      _within(world, lambda: _phase_of(world, name) == "Running",
                              180.0), True,
                      "with the sign-in in place the session starts")
    finally:
        _scen_sweep(world, agent, name)

@c.scenario("session: falls back to backoff when the engine ends at once, and recovers")
def session_backoff_recovery(world, engine=None, **_):
    """The mock scenario 'f_stream_cut' makes the engine exit at once: the
    daemon logs the failure, waits out the backoff and starts the engine
    again; a follow-up message is taken and the session stays Running."""
    ctx = world.ctx
    agent = _scen_agent(world, engine, "bak")
    name = "%s-bak" % agent
    try:
        _make_session(world, name, agent)
        _start_session(world, name)
        _wait_running(world, name)
        pid0 = _daemon_named(world, agent, name).get("pid")
        ctx.env.rest.post_json(_session_url(world, name) + "/message",
                               {"text": "f_stream_cut"})
        ctx.assert_eq("session-backoff.failed",
                      _within(world, lambda: any(
                          e in ("error", "failed")
                          for e in _log_events(_session_log(world, name))),
                          60.0), True,
                      "the engine end is reported")
        ctx.assert_eq("session-backoff.recovered",
                      _within(world, lambda: _daemon_named(
                          world, agent, name).get("pid")
                          not in (None, "", pid0), 120.0), True,
                      "the engine comes back after the backoff")
        ctx.assert_eq("session-backoff.running",
                      _within(world, lambda: _phase_of(world, name) == "Running",
                              120.0), True)
        ctx.env.rest.post_json(_session_url(world, name) + "/message",
                               {"text": "again"})
        ctx.assert_eq("session-backoff.keeps-running",
                      _within(world, lambda: _phase_of(world, name) == "Running",
                              60.0), True)
    finally:
        _scen_sweep(world, agent, name)

@c.scenario("session: opens a second repository only with a grant")
def session_second_repo(world, engine=None, **_):
    """A project repository synced into <workspaceDir>/.roots/<name> stays
    invisible to a sandboxed session: without a grant the read fails, and
    with the roPaths grant the same read returns the clone's README."""
    ctx = world.ctx
    ns = ctx.env.namespace
    _use_gitea(world)
    base = world.notes["gitea.base"]
    esuf = (engine or "opencode").lower().replace("-", "")
    proj = "cov2rp%s" % esuf
    secret = "cov2rp%s-git" % esuf
    repo = "repod"
    root = "/workspace/.roots/%s" % repo
    from gitea import ensure_git_secret

    ensure_git_secret(ns, secret, world.notes.get("gitea.creds"))
    ctx.env.cluster.create_project(proj, ns, {
        "repos": [{"name": repo, "baseBranch": "main",
                   "git": {"repository": "%s/mock/repo-d.git" % base,
                           "ref": "main",
                           "secretRef": {"name": secret},
                           "sync": {"enabled": True, "interval": "30s"}}}]})
    agent = _scen_agent(world, engine, "2rp",
                        {"projects": [{"name": proj}],
                         "workspaceDir": "/workspace"})
    s1, s2 = "%s-plain" % agent, "%s-granted" % agent
    try:
        ctx.assert_eq("session-2repo.clone",
                      _within(world, lambda: "repo repo-d" in _exec_in(
                          world, agent,
                          ["sh", "-c", "cat %s/README.md 2>&-" % root]),
                          300.0), True,
                      "repo-sync clones the project repository into the "
                      "workspace (.roots/<name>)")
        for name, granted in ((s1, False), (s2, True)):
            wd = ((_obj_named(world, name).get("status") or {}).get("workDir")
                  or "")
            spec = {"sandbox": True}
            if granted:
                spec["grants"] = {"roPaths": [root]}
            _make_session(world, name, agent, spec=spec, project=proj)
            _start_session(world, name)
            _wait_running(world, name)
            _exec_in(world, agent,
                     ["sh", "-c", "rm -f %s/leg.txt" % wd])
            ctx.env.rest.post_json(_session_url(world, name) + "/message",
                                   {"text": "RUN: cat %s/README.md > leg.txt "
                                            "2>&1" % root})
            ctx.assert_eq("session-2repo.landed",
                          _within(world, lambda: _exec_in(
                              world, agent,
                              ["sh", "-c", "cat %s/leg.txt 2>&-" % wd]) != "",
                              120.0), True)
            body = _exec_in(world, agent,
                            ["sh", "-c", "cat %s/leg.txt 2>&-" % wd])
            if granted:
                ctx.assert_in("session-2repo.granted", "repo repo-d @", body,
                              "with the roPaths grant the second repository "
                              "is readable")
            else:
                ctx.assert_not_in("session-2repo.denied", "repo repo-d", body,
                                  "without the grant the sandboxed session "
                                  "reads nothing of the repository")
    finally:
        _scen_sweep(world, agent, s1, s2)
        ctx.env.cluster.delete_kind("Project", proj, ns, wait=False)
        ctx.env.cluster.delete_kind("Secret", secret, ns, wait=False)


# --- watching (model/transitions.py session entries without a live asserter) ----

@c.observer
class session_lifecycle:
    """Records the phase transition every AgentSession of the world made
    while it was watched (ctx.observe records only; the assertion stays
    wherever the change was driven). Phase pairs whose action the phases
    alone cannot name - Running --> Running (start, restart or crash
    restart) and Pending --> Pending (pod roll) - are left to the journeys
    that know which action they performed."""

    _ACTIONS = {
        ("", "Pending"): "submit",
        ("Pending", "Running"): "start",
        ("Stopped", "Running"): "start",
        ("Pending", "Stopped"): "stop",
        ("Running", "Stopped"): "stop",
        ("Running", "Pending"): "pod-roll",
        ("Running", "Failed"): "fail",
    }

    def __init__(self, world):
        self.world = world
        self.first = {}

    def __enter__(self):
        for kind, name in self.world.names.items():
            if kind == "AgentSession":
                self.first[name] = self._phase(name)
        return self

    def __exit__(self, *exc):
        w = self.world
        for name, before in self.first.items():
            after = self._phase(name)
            action = self._ACTIONS.get((before, after))
            if action:
                w.ctx.observe("session", action, before, after,
                              key="session/%s" % name, observed=after)
        return False

    def _phase(self, name):
        obj = self.world.ctx.env.cluster.get(
            "agentsession", name, self.world.ctx.env.namespace) or {}
        return ((obj.get("status") or {}).get("phase")) or ""

@c.invariant
def session_phase_is_known(world):
    """Every AgentSession of the world sits in a phase the model knows
    (transitions.py); a new phase is a model gap, reported, never passed."""
    known = {"Pending", "Running", "Stopped", "Failed"}
    out = []
    for kind, name in world.names.items():
        if kind != "AgentSession":
            continue
        phase = ((world.get(kind).get("status") or {}).get("phase")) or ""
        if phase and phase not in known:
            out.append("%s: phase %r is not in the model" % (name, phase))
    return out
