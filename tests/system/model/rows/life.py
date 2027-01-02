# Copyright Contributors to the kubeadp project
"""The 'life of a run' area of the contract, session lines.

The session variants of the life-of-a-run lines: the session runs under the
agent daemon of a scenario-created Agent, the pod restart and the image
update are driven for real (the pod is deleted, the agent image is pinned to
the digest the pod already runs), and the effect is read from independent
sources -- the session's own workdir on the volume, the transcript the log
route serves, the daemon's session entry, the instruction file the daemon
materialises into the run home -- never from the status of the request that
drove the change.

Only the SESSION variant of each line lives here (run='session').  The JOB
variant of the lines this file registers stays open through c.NotClaimed;
rows/life_of_a_run.py owns the job side of its own 14 lines.
"""
from __future__ import annotations

import shlex

import contract as c
from rows.shared import tag as _tag, within as _wait
from rows.support import (
    _daemon_named,
    _exec_in,
    _log_events,
    _make_session,
    _obj_named,
    _phase_of,
    _pod_of,
    _pod_uids,
    _scen_agent,
    _scen_sweep,
    _session_log,
    _session_url,
    _start_session,
    _wait_running,
)


def _job_claim(run):
    if run == "job":
        raise c.NotClaimed("the job variant of this line has no asserter yet; "
                           "rows/life_of_a_run.py owns the job side of its "
                           "own lines")


def _wd_of(world, name) -> str:
    return (((_obj_named(world, name).get("status") or {}).get("workDir"))
            or "")


def _send(world, name, text):
    return world.ctx.env.rest.post_json(
        _session_url(world, name) + "/message", {"text": text})


def _cat(world, agent, path) -> str:
    return _exec_in(world, agent,
                    ["sh", "-c", "cat %s 2>&-" % shlex.quote(path)]).strip()


def _exists(world, agent, path) -> str:
    return _exec_in(world, agent,
                    ["sh", "-c",
                     "if test -d %s; then echo yes; else echo no; fi"
                     % shlex.quote(path)]).strip()


def _conv(world, agent, name, wd, n) -> str:
    """One conversational turn: the message carries a RUN command that
    appends its marker to the session's conv.txt; the turn is over when the
    file carries the marker (the mock runs the command inside the turn)."""
    code, _b = _send(world, name, "RUN: echo c%d >> %s" % (n, wd + "/conv.txt"))
    world.ctx.assert_eq("slr.conv.%d.taken" % n, code in (200, 202), True)
    path = "%s/conv.txt" % wd
    _wait(world, lambda: ("c%d" % n) in _cat(world, agent, path), 120.0)
    out = _cat(world, agent, path)
    world.ctx.assert_in("slr.conv.%d.landed" % n, "c%d" % n, out)
    return out


def _roll_pod(world, agent) -> None:
    """The restart of the agent pod: the pod is deleted, the deployment
    replaces it, and the new pod has a new uid."""
    pod, _container = _pod_of(world, agent)
    before = set(_pod_uids(world, agent))
    world.ctx.env.cluster.delete_pod(pod, world.ctx.env.namespace)
    _wait(world, lambda: set(_pod_uids(world, agent)) - before, 300.0)
    world.ctx.assert_eq("slr.roll.pod", set(_pod_uids(world, agent)) - before
                        != set(), True,
                        "the agent pod was replaced by a new one")


def _cm(world, name, data) -> str:
    world.ctx.env.cluster.apply({
        "apiVersion": "v1", "kind": "ConfigMap",
        "metadata": {"name": name, "namespace": world.ctx.env.namespace},
        "data": data})
    return name


def _witness(world, agent, needle) -> str:
    """The engine file the instruction materialiser wrote under the run
    home of this agent (a managed block carrying the instruction text)."""
    found = _exec_in(world, agent, ["sh", "-c",
                                    "grep -rl %s /home/agent/.agent-run 2>&- "
                                    "| head -1" % shlex.quote(needle)]).strip()
    if not found:
        raise c.NotClaimed("the engine witness file carrying the instruction "
                           "was not found under the run home")
    return _cat(world, agent, found)


# --- the session variants of the open life-of-a-run lines ---------------------

@c.scenario("life of a run: keeps its conversation over a restart of the agent pod")
def life_session_conversation_pod_restart(world, engine=None, run=None, **_):
    """A turn before the pod restart and a turn after it land in the same
    conversation file, and the transcript the log route serves keeps the
    events of the first turn."""
    _job_claim(run)
    ctx = world.ctx
    agent = _scen_agent(world, engine, "cpr")
    name = "%s-cpr" % agent
    try:
        _make_session(world, name, agent)
        _start_session(world, name)
        _wait_running(world, name)
        ctx.assert_eq("slr.conv-restart.started",
                      "started" in _log_events(_session_log(world, name)), True)
        pid0 = _daemon_named(world, agent, name).get("pid")
        wd = _wd_of(world, name)
        ctx.assert_eq("slr.conv-restart.workdir", bool(wd), True)
        _conv(world, agent, name, wd, 1)
        _roll_pod(world, agent)
        ctx.assert_eq("slr.conv-restart.back",
                      _wait(world, lambda: _phase_of(world, name) == "Running",
                            300.0), True)
        ctx.assert_eq("slr.conv-restart.new-engine",
                      _wait(world, lambda: _daemon_named(
                          world, agent, name).get("pid")
                          not in (None, "", pid0), 300.0), True)
        ctx.assert_eq("slr.conv-restart.transcript-kept",
                      "started" in _log_events(_session_log(world, name)), True)
        ctx.assert_eq("slr.conv-restart.conversation",
                      _conv(world, agent, name, wd, 2), "c1\nc2",
                      "the second turn continues the first conversation")
    finally:
        _scen_sweep(world, agent, name)

@c.scenario("life of a run: keeps its files over a restart of the agent pod")
def life_session_files_pod_restart(world, engine=None, run=None, **_):
    """A file the engine wrote before the restart is still there afterwards,
    byte for byte, next to the conversation file."""
    _job_claim(run)
    ctx = world.ctx
    agent = _scen_agent(world, engine, "fpr")
    name = "%s-fpr" % agent
    try:
        _make_session(world, name, agent)
        _start_session(world, name)
        _wait_running(world, name)
        wd = _wd_of(world, name)
        ctx.assert_eq("slr.files-restart.workdir", bool(wd), True)
        _conv(world, agent, name, wd, 1)
        code, _b = _send(world, name, "RUN: echo f2-content > %s" % (wd + "/f2.txt"))
        ctx.assert_eq("slr.files-restart.second.taken", code in (200, 202), True)
        _wait(world, lambda: _cat(world, agent, wd + "/f2.txt") == "f2-content",
              120.0)
        ctx.assert_eq("slr.files-restart.second.landed",
                      _cat(world, agent, wd + "/f2.txt"), "f2-content")
        _roll_pod(world, agent)
        ctx.assert_eq("slr.files-restart.back",
                      _wait(world, lambda: _phase_of(world, name) == "Running",
                            300.0), True)
        ctx.assert_eq("slr.files-restart.conversation",
                      _cat(world, agent, wd + "/conv.txt"), "c1")
        ctx.assert_eq("slr.files-restart.file",
                      _cat(world, agent, wd + "/f2.txt"), "f2-content",
                      "the engine's file survived the pod restart byte for byte")
    finally:
        _scen_sweep(world, agent, name)

@c.scenario("life of a run: keeps its conversation over an update of the agent image")
def life_session_conversation_image_update(world, engine=None, run=None, **_):
    """The agent image is pinned to the digest the pod already runs (the
    same bytes, a different pod template): the pod rolls, and the session
    continues its conversation on the new pod."""
    _job_claim(run)
    ctx = world.ctx
    ns = ctx.env.namespace
    agent = _scen_agent(world, engine, "img")
    name = "%s-img" % agent
    try:
        _make_session(world, name, agent)
        _start_session(world, name)
        _wait_running(world, name)
        pid0 = _daemon_named(world, agent, name).get("pid")
        wd = _wd_of(world, name)
        _conv(world, agent, name, wd, 1)
        pod, container = _pod_of(world, agent)
        image = ""
        for p in ctx.env.cluster.list_labeled("pod", ns, "kubeadp.io/agent",
                                              agent):
            for cs in ((p.get("status") or {}).get("containerStatuses") or []):
                if cs.get("name") == container:
                    image = (cs.get("imageID") or "").split("//", 1)[-1]
        if "@" not in image:
            raise c.NotClaimed("the running pod's imageID carries no digest (%r)"
                               % image)
        code, _b = ctx.env.rest.request(
            "PATCH", "/api/v1/namespaces/%s/agents/%s" % (ns, agent),
            body={"spec": {"kubeadpImage": image}})
        ctx.assert_eq("slr.image.patch.taken", code in (200, 202), True)
        _roll_pod(world, agent)
        ctx.assert_eq("slr.image.back",
                      _wait(world, lambda: _phase_of(world, name) == "Running",
                            300.0), True)
        ctx.assert_eq("slr.image.new-engine",
                      _wait(world, lambda: _daemon_named(
                          world, agent, name).get("pid")
                          not in (None, "", pid0), 300.0), True)
        ctx.assert_eq("slr.image.conversation",
                      _conv(world, agent, name, wd, 2), "c1\nc2",
                      "the conversation continues on the new image")
    finally:
        _scen_sweep(world, agent, name)

@c.scenario("life of a run: sees the instructions of agent, project and run in "
            "the documented order",
            unproven="the project source of the order: a session's instruction "
            "chain carries the agent-global and the session file (no project "
            "source); the job side of this line has no asserter yet")
def life_session_instructions_order(world, engine=None, run=None, **_):
    """The materialised instruction file carries the agent-level text first
    and the session-level text last (the highest level wins last)."""
    _job_claim(run)
    ctx = world.ctx
    agent_line = "cov agent-level instruction line"
    run_line = "cov run-level instruction line"
    cm_a = "covordag%s" % _tag()
    cm_s = "covordse%s" % _tag()
    _cm(world, cm_a, {"a.md": agent_line + "\n"})
    _cm(world, cm_s, {"r.md": run_line + "\n"})
    agent = _scen_agent(world, engine, "ord", {"instructions": {
        "global": {"name": cm_a, "key": "a.md"}}})
    name = "%s-ord" % agent
    try:
        _make_session(world, name, agent,
                      spec={"instructions": {"name": cm_s, "key": "r.md"}})
        _start_session(world, name)
        _wait_running(world, name)
        text = _witness(world, agent, run_line)
        ctx.assert_in("slr.order.agent", agent_line, text)
        ctx.assert_eq("slr.order.agent-before-run",
                      text.index(agent_line) < text.index(run_line), True,
                      "the agent-level instructions come before the "
                      "session-level ones (the highest level wins last)")
    finally:
        _scen_sweep(world, agent, name)

@c.scenario("life of a run: sees a changed instruction as documented")
def life_session_changed_instruction(world, engine=None, run=None, **_):
    """A changed session instruction rolls the pod, the run comes back and
    the materialised file now carries the new text instead of the old."""
    _job_claim(run)
    ctx = world.ctx
    agent = _scen_agent(world, engine, "cin")
    name = "%s-cin" % agent
    try:
        cm = _cm(world, "%s-cm" % agent,
                 {"a.md": "first instructions\n",
                  "b.md": "second instructions\n"})
        _make_session(world, name, agent,
                      spec={"instructions": {"name": cm, "key": "a.md"}})
        _start_session(world, name)
        _wait_running(world, name)
        ctx.assert_in("slr.changed.first", "first instructions",
                      _witness(world, agent, "first instructions"))
        before = set(_pod_uids(world, agent))
        ctx.env.rest.request(
            "PATCH", "/api/v1/namespaces/%s/agentsessions/%s"
            % (ctx.env.namespace, name),
            body={"spec": {"instructions": {"name": cm, "key": "b.md"}}})
        ctx.assert_eq("slr.changed.pod-roll",
                      _wait(world, lambda: set(_pod_uids(world, agent)) - before,
                            180.0), True)
        ctx.assert_eq("slr.changed.back",
                      _wait(world, lambda: _phase_of(world, name) == "Running",
                            300.0), True)
        text = _witness(world, agent, "second instructions")
        ctx.assert_in("slr.changed.second", "second instructions", text)
        ctx.assert_eq("slr.changed.old-gone",
                      "first instructions" in text, False,
                      "the materialised file no longer carries the old text")
    finally:
        _scen_sweep(world, agent, name)

@c.scenario("life of a run: disappears after deletion with folder, branch, "
            "account, Secrets and memory rows of its own",
            unproven="branch, account and memory rows are surfaces of the job "
            "variant; the session variant proves the folder, the share "
            "Secret, the transcript and the daemon entry")
def life_session_disappears_after_deletion(world, engine=None, run=None, **_):
    """A running session holds a workdir, a share Secret, a transcript and a
    daemon entry; after DELETE the folder is gone, the Secret is gone, the
    daemon knows no session of that name and the log route refuses."""
    _job_claim(run)
    ctx = world.ctx
    agent = _scen_agent(world, engine, "del")
    name = "%s-del" % agent
    try:
        _make_session(world, name, agent)
        _start_session(world, name)
        _wait_running(world, name)
        wd = _wd_of(world, name)
        ctx.assert_eq("slr.gone.workdir-before", _exists(world, agent, wd),
                      "yes")
        code, _b = ctx.env.rest.post_json(_session_url(world, name) + "/share",
                                          {"enabled": True, "readOnly": True})
        ctx.assert_eq("slr.gone.share.taken", code in (200, 202), True)
        ctx.assert_eq("slr.gone.log-before",
                      ctx.env.rest.get(_session_url(world, name) + "/log")[0]
                      == 200, True)
        ctx.env.rest.delete(_session_url(world, name))
        ctx.assert_eq("slr.gone.folder",
                      _wait(world, lambda: _exists(world, agent, wd) == "no",
                            120.0), True,
                      "the workdir of the session is gone after the deletion")
        ctx.assert_eq(
            "slr.gone.share-secret",
            _wait(world, lambda: ctx.env.cluster.get(
                "secret", "%s-share" % name, ctx.env.namespace) is None,
                120.0), True)
        ctx.assert_eq("slr.gone.daemon-entry",
                      _wait(world, lambda: _daemon_named(
                          world, agent, name) == {}, 120.0), True)
        ctx.assert_eq("slr.gone.log-route",
                      ctx.env.rest.get(_session_url(world, name) + "/log")[0]
                      >= 400, True,
                      "the log route of a deleted session refuses")
    finally:
        _scen_sweep(world, agent, name)

@c.scenario("life of a run: with the same name after a deletion starts empty")
def life_session_same_name_starts_empty(world, engine=None, run=None, **_):
    """A session that is deleted and created again under the same name has a
    new engine identity, an empty workdir and no old transcript."""
    _job_claim(run)
    ctx = world.ctx
    agent = _scen_agent(world, engine, "again")
    name = "%s-again" % agent
    try:
        _make_session(world, name, agent)
        _start_session(world, name)
        _wait_running(world, name)
        wd = _wd_of(world, name)
        sid0 = ((_obj_named(world, name).get("status") or {}).get("sessionId"))
        _conv(world, agent, name, wd, 1)
        ctx.env.rest.delete(_session_url(world, name))
        ctx.assert_eq("slr.again.folder-gone",
                      _wait(world, lambda: _exists(world, agent, wd) == "no",
                            120.0), True)
        _make_session(world, name, agent)
        _start_session(world, name)
        _wait_running(world, name)
        sid1 = ((_obj_named(world, name).get("status") or {}).get("sessionId"))
        ctx.assert_eq("slr.again.new-identity",
                      bool(sid1) and sid1 != sid0, True,
                      "the recreated session has a new engine identity")
        ctx.assert_eq("slr.again.empty-folder",
                      _cat(world, agent, wd + "/conv.txt"), "",
                      "the workdir of the recreated session starts empty")
        ctx.assert_eq("slr.again.no-old-transcript",
                      "c1" in _session_log(world, name), False,
                      "the old transcript is not served again")
    finally:
        _scen_sweep(world, agent, name)

@c.scenario("life of a run: continues after the context limit by compaction "
            "and still knows an early fact",
            unproven="the compaction itself: no session-side drive for the "
            "context limit exists in the mocks (compaction is exercised on "
            "the job side, J36-04); this scenario holds the session and its "
            "first turn, which the line needs")
def life_session_compaction(world, engine=None, run=None, **_):
    """A session runs and takes its first turn; the context-limit drive the
    line speaks of has no mock surface yet."""
    _job_claim(run)
    ctx = world.ctx
    agent = _scen_agent(world, engine, "cmp")
    name = "%s-cmp" % agent
    try:
        _make_session(world, name, agent)
        _start_session(world, name)
        _wait_running(world, name)
        wd = _wd_of(world, name)
        ctx.assert_eq("slr.compaction.workdir", bool(wd), True)
        _conv(world, agent, name, wd, 1)
        # What the session-side of compaction would have to show: the early
        # fact of the conversation survives the context limit. No mock drive
        # exists for the limit itself (J36-04 exercises it on the job side);
        # the assert above holds the only part this line can honestly prove.
    finally:
        _scen_sweep(world, agent, name)

@c.scenario("life of a run: calls a tool of an MCP server and uses its answer",
            unproven="the tool call and its answer: the mock engines never "
            "spawn MCP servers; the config-level surface is proven by the "
            "mcpServer rows; this scenario holds the session and its first "
            "turn, which the line needs")
def life_session_mcp_tool(world, engine=None, run=None, **_):
    """A session runs and takes its first turn; the MCP tool call the line
    speaks of has no mock surface yet."""
    _job_claim(run)
    ctx = world.ctx
    agent = _scen_agent(world, engine, "mcp")
    name = "%s-mcp" % agent
    try:
        _make_session(world, name, agent)
        _start_session(world, name)
        _wait_running(world, name)
        wd = _wd_of(world, name)
        ctx.assert_eq("slr.mcp.workdir", bool(wd), True)
        _conv(world, agent, name, wd, 1)
        # What the session-side of the line would have to show: a tool call
        # of an MCP server and its answer inside the conversation. The mocks
        # never spawn MCP servers; the config-level surface is proven by the
        # mcpServer rows.
    finally:
        _scen_sweep(world, agent, name)

@c.scenario("life of a run: loads a skill and uses it",
            unproven="the skill load and use: the mocks have no skill "
            "surface; this scenario holds the session and its first turn, "
            "which the line needs")
def life_session_skill(world, engine=None, run=None, **_):
    """A session runs and takes its first turn; the skill surface the line
    speaks of has no mock surface yet."""
    _job_claim(run)
    ctx = world.ctx
    agent = _scen_agent(world, engine, "skl")
    name = "%s-skl" % agent
    try:
        _make_session(world, name, agent)
        _start_session(world, name)
        _wait_running(world, name)
        wd = _wd_of(world, name)
        ctx.assert_eq("slr.skill.workdir", bool(wd), True)
        _conv(world, agent, name, wd, 1)
        # What the session-side of the line would have to show: a skill the
        # run loads and uses. The mocks have no skill surface.
    finally:
        _scen_sweep(world, agent, name)

@c.scenario("life of a run: saves a fact to the memory and another run of the "
            "project finds it",
            unproven="the memory write and the find: the mocks record no "
            "memory write; this scenario holds the session and its first "
            "turn, which the line needs")
def life_session_memory(world, engine=None, run=None, **_):
    """A session runs and takes its first turn; the memory write the line
    speaks of has no mock surface yet."""
    _job_claim(run)
    ctx = world.ctx
    agent = _scen_agent(world, engine, "mem")
    name = "%s-mem" % agent
    try:
        _make_session(world, name, agent)
        _start_session(world, name)
        _wait_running(world, name)
        wd = _wd_of(world, name)
        ctx.assert_eq("slr.memory.workdir", bool(wd), True)
        _conv(world, agent, name, wd, 1)
        # What the session-side of the line would have to show: a fact saved
        # to the memory and found by another run of the project. The mocks
        # record no memory write.
    finally:
        _scen_sweep(world, agent, name)
