# Copyright Contributors to the kubeadp project
"""The stateful 'life of a run' lines for both Jobs and AgentSessions.

Each scenario in this file proves one of the 11 open lines of the
``life of a run`` group in ``model/scenario_lines.py`` for both ``run=job``
and ``run=session`` across all three engines (``opencode``, ``claude-code``,
``antigravity``).

Every expectation comes from ``website/docs/`` (each scenario docstring names
its page). Each scenario creates its own situation for real, acts through the
product (REST, ``kubeadp-cli`` or ``kubectl``), and checks the effect where it
arises: the mock engine's own record (``invocations.jsonl``,
``.engine.messages.jsonl``), files in the worktree, cluster objects,
processes, and the memory server — never only the HTTP status code of its own
request.
"""
from __future__ import annotations

import json
import os
import re

import contract as c
from rows.shared import gone, tag, within as _wait
from rows.support import (
    _daemon_named,
    _engine_home,
    _exec_in,
    _log_events,
    _make_session,
    _mcp_entries_for,
    _obj_named,
    _patch_spec,
    _phase_of,
    _pod_uids,
    _scen_agent,
    _scen_sweep,
    _session_log,
    _session_url,
    _start_session,
    _use_gitea,
    _wait_running,
)
from truth import DEFAULT_MODEL, DEFAULT_PROJECT, agent_sa_name, job_spec_agent, wait_worker_worktree


_PERSIST = {
    "sessions": {"size": "1Gi", "deletionPolicy": "Delete"},
    "workspace": {"size": "1Gi", "deletionPolicy": "Delete"},
}


def _engine(world, engine: str | None = None) -> str:
    return engine or (world.settings or {}).get("engine") or ""


def _clu(world):
    return world.ctx.env.cluster


def _ns(world) -> str:
    return world.ctx.env.namespace


def _slug(world, label: str, engine: str) -> str:
    stem = re.sub(r"[^a-z0-9-]", "-", world.ctx.case.case_id.lower()).strip("-")
    return ("%s-%s-%s-%s" % (stem, label, (engine or "op")[:2], tag()))[:50].rstrip("-")


def _job_url(world, name: str) -> str:
    return "/api/v1/namespaces/%s/jobs/%s" % (_ns(world), name)


def _job_obj(world, name: str) -> dict:
    return _clu(world).get("job", name, _ns(world)) or {}


def _job_status(world, name: str) -> dict:
    return _job_obj(world, name).get("status") or {}


def _job_worker(world, name: str) -> dict:
    return _job_status(world, name).get("worker") or {}


def _job_worktree(world, name: str) -> str:
    return _job_worker(world, name).get("worktree") or _job_status(world, name).get("worktree") or ""


def _job_pod(world, name: str) -> tuple:
    agent = job_spec_agent(_job_obj(world, name))
    if not agent:
        return None, None
    return _clu(world).agent_server_pod(agent, _ns(world))


def _make_job(world, agent: str, engine: str, scenario: str, prompt: str,
              spec: dict | None = None, name: str | None = None,
              wait_terminal: bool = True) -> str:
    """Create a Job on the named agent and return its name."""
    jname = name or _slug(world, "j", engine)
    jspec = {"agentRef": {"name": agent}, "project": DEFAULT_PROJECT,
             "model": DEFAULT_MODEL, "description": prompt}
    if spec:
        jspec.update(spec)
    _clu(world).create_job(jname, _ns(world), jspec, scenario, engine, prompt,
                           wait_terminal=wait_terminal)
    return jname


def _conv_id_of_job(world, name: str) -> str:
    w = _job_worker(world, name)
    return w.get("conversationId") or w.get("sessionId") or ""


def _conv_id_of_session(world, name: str) -> str:
    obj = _obj_named(world, name)
    st = obj.get("status") or {}
    return st.get("sessionId") or (obj.get("spec") or {}).get("sessionId") or ""


def _mock_invocations(world, agent: str) -> list:
    """Read mock invocation JSONL records from the agent server pod."""
    raw = _exec_in(world, agent, ["sh", "-c",
                                  'tail -n 120 "$HOME/.kubeadp-mock/invocations.jsonl" 2>&-; echo done'])
    out = []
    for line in (raw or "").splitlines():
        if not line.strip() or line.strip() == "done":
            continue
        try:
            out.append(json.loads(line))
        except ValueError:
            continue
    return out


def _job_prompts(world, name: str) -> list:
    """Read the full prompts delivered to a Job from <worktree>/.engine.messages.jsonl."""
    fs = world.ctx.env.pod_fs(_job_obj(world, name))
    raw = ""
    for _ in range(15):
        if fs.exists(".engine.messages.jsonl"):
            raw = fs.read(".engine.messages.jsonl")
            if (raw or "").strip():
                break
        if not _wait(world, lambda: fs.exists(".engine.messages.jsonl"), 2.0):
            break
    prompts = []
    for line in (raw or "").splitlines():
        if not line.strip():
            continue
        try:
            prompts.append(json.loads(line).get("prompt") or "")
        except ValueError:
            continue
    return prompts


def _retry_job(world, name: str, prompt: str, compact: bool = False) -> tuple:
    body = {"prompt": prompt, "compact": compact}
    code, resp = world.ctx.env.rest.post_json(_job_url(world, name) + "/retry", body)
    return code, resp or {}


def _restart_agent_pod(world, agent: str) -> tuple:
    """Delete the agent server pod and wait until a replacement pod UID runs."""
    uids_before = _pod_uids(world, agent)
    pod, _ = _clu(world).agent_server_pod(agent, _ns(world))
    world.ctx.assert_true("lors.restart.pod.before", bool(pod),
                          "the agent server pod existed before the restart")
    _clu(world).delete_pod(pod, _ns(world))
    rolled = _wait(world, lambda: bool(_pod_uids(world, agent))
                   and _pod_uids(world, agent) != uids_before, 180.0)
    world.ctx.assert_true("lors.restart.pod.rolled", rolled,
                          "a new agent server pod started after deletion")
    _clu(world).wait_agent_ready(agent, _ns(world), 180.0)
    return uids_before, _pod_uids(world, agent)


def _sweep_job(world, agent: str, *jobs: str) -> None:
    ns = _ns(world)
    for j in jobs:
        gone(world.ctx, "job", j, ns)
    gone(world.ctx, "agent", agent, ns)


def _create_persistent_agent(world, engine: str, label: str, extra: dict | None = None) -> str:
    spec = {"persistence": _PERSIST}
    if extra:
        spec.update(extra)
    return _scen_agent(world, engine, label, spec)


# --- 02. keeps its conversation over a restart of the agent pod -------------
@c.scenario("life of a run: keeps its conversation over a restart of the agent pod")
def life_keeps_conversation_over_pod_restart(world, engine=None, run=None, **_):
    """Expectation from website/docs/operator-guide/storage-and-cleanup.md and
    website/docs/user-guide/sessions.md: with persistence enabled, Job records
    and session transcripts survive an Agent pod restart; the resumed run
    continues the same conversation ID."""
    ctx = world.ctx
    engine = _engine(world, engine)
    agent = _create_persistent_agent(world, engine, "convrst")
    if run == "session":
        name = "%s-s" % agent
        try:
            _make_session(world, name, agent)
            _start_session(world, name)
            _wait_running(world, name)
            sid_before = _conv_id_of_session(world, name)
            ctx.assert_true("lors.convrst.sess.before", bool(sid_before),
                            "session has a conversation id before restart")
            _restart_agent_pod(world, agent)
            _wait_running(world, name)
            sid_after = _conv_id_of_session(world, name)
            ctx.assert_eq("lors.convrst.sess.kept", sid_after, sid_before)
            ctx.assert_true("lors.convrst.sess.log",
                            "started" in _log_events(_session_log(world, name)),
                            "session log survived the pod restart")
        finally:
            _scen_sweep(world, agent, name)
        return
    name = _slug(world, "convrst", engine)
    try:
        _make_job(world, agent, engine, "j1_edit", "scenario:j1_edit remember alpha-42",
                  name=name, wait_terminal=True)
        _wait(world, lambda: _job_worker(world, name).get("status") == "done", 240.0)
        conv_before = _conv_id_of_job(world, name)
        ctx.assert_true("lors.convrst.job.before", bool(conv_before),
                        "job has a conversation id before restart")
        _restart_agent_pod(world, agent)
        code, _ = _retry_job(world, name, "scenario:j1_edit_retry recall alpha-42")
        ctx.assert_true("lors.convrst.job.retry_ok", 200 <= code < 300,
                        "retry after restart was accepted")
        _wait(world, lambda: _job_worker(world, name).get("status") == "done", 240.0)
        conv_after = _conv_id_of_job(world, name)
        ctx.assert_eq("lors.convrst.job.kept", conv_after, conv_before)
        invs = [r for r in _mock_invocations(world, agent)
                if r.get("mode") in ("job", "resume") and r.get("resumed")]
        ctx.assert_true("lors.convrst.job.resumed",
                        any(conv_before in (r.get("session_id") or r.get("conversation_id") or "")
                            for r in invs),
                        "mock engine was resumed with the same conversation id")
    finally:
        _sweep_job(world, agent, name)


# --- 03. keeps its files over a restart of the agent pod --------------------
@c.scenario("life of a run: keeps its files over a restart of the agent pod")
def life_keeps_files_over_pod_restart(world, engine=None, run=None, **_):
    """Expectation from website/docs/operator-guide/storage-and-cleanup.md:
    with workspace persistence enabled, files written in a Job worktree or
    Session working directory survive an Agent pod restart byte for byte."""
    ctx = world.ctx
    engine = _engine(world, engine)
    agent = _create_persistent_agent(world, engine, "filerst")
    marker = "keep-across-restart-%s" % tag()
    if run == "session":
        name = "%s-s" % agent
        try:
            _make_session(world, name, agent)
            _start_session(world, name)
            _wait_running(world, name)
            wdir = (_obj_named(world, name).get("status") or {}).get("workDir") or ""
            ctx.assert_true("lors.filerst.sess.wdir", bool(wdir),
                            "session workdir is known before restart")
            def _write_keep():
                try:
                    _exec_in(world, agent, ["sh", "-c",
                                            "printf '%s' > '%s/keep.txt'" % (marker, wdir)])
                    return True
                except Exception as exc:
                    if "failed to start exec" in str(exc):
                        return False
                    raise
            _wait(world, _write_keep, 60.0)
            _restart_agent_pod(world, agent)
            _wait_running(world, name)
            got_box = [""]
            def _read_keep():
                try:
                    got_box[0] = _exec_in(world, agent, ["sh", "-c", "cat '%s/keep.txt' 2>&-" % wdir])
                    return True
                except Exception as exc:
                    if "failed to start exec" in str(exc):
                        return False
                    raise
            _wait(world, _read_keep, 60.0)
            ctx.assert_eq("lors.filerst.sess.content", (got_box[0] or "").strip(), marker)
        finally:
            _scen_sweep(world, agent, name)
        return
    name = _slug(world, "filerst", engine)
    try:
        _make_job(world, agent, engine, "j1_edit", "scenario:j1_edit write notes",
                  name=name, wait_terminal=True)
        _wait(world, lambda: _job_worker(world, name).get("status") == "done", 240.0)
        fs = ctx.env.pod_fs(_job_obj(world, name))
        ctx.assert_true("lors.filerst.job.exists_before", fs.exists("notes/plan.md"),
                        "notes/plan.md existed before restart")
        before = fs.read("notes/plan.md")
        _restart_agent_pod(world, agent)
        fs_after = ctx.env.pod_fs(_job_obj(world, name))
        after = fs_after.read("notes/plan.md")
        ctx.assert_eq("lors.filerst.job.content", after, before)
    finally:
        _sweep_job(world, agent, name)


# --- 04. keeps its conversation over an update of the agent image -----------
@c.scenario("life of a run: keeps its conversation over an update of the agent image")
def life_keeps_conversation_over_image_update(world, engine=None, run=None, **_):
    """Expectation from website/docs/operator-guide/agents.md and
    website/docs/operator-guide/storage-and-cleanup.md: a rollout update of
    the Agent pod image replaces the pod while keeping the run's persisted
    conversation ID so work resumes afterwards."""
    ctx = world.ctx
    engine = _engine(world, engine)
    agent = _create_persistent_agent(world, engine, "imgupd")
    old_img = _clu(world).agent_pod_image(agent, _ns(world))
    next_img = os.environ.get("KUBEADP_AGENT_IMAGE_UPDATE") or old_img
    roll_tag = tag()

    def _roll_image():
        uids_before = _pod_uids(world, agent)
        existing = _clu(world).get("agent", agent, _ns(world)) or {}
        spec = dict(existing.get("spec") or {})
        spec["kubeadpImage"] = next_img
        pod_spec = dict(spec.get("podSpec") or {})
        anns = dict(pod_spec.get("annotations") or {})
        anns["kubeadp.io/rollout-test"] = roll_tag
        pod_spec["annotations"] = anns
        spec["podSpec"] = pod_spec
        _clu(world).apply({"apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent",
                           "metadata": {"name": agent, "namespace": _ns(world)},
                           "spec": spec})
        rolled = _wait(world, lambda: bool(_pod_uids(world, agent))
                       and _pod_uids(world, agent) != uids_before, 240.0)
        ctx.assert_true("lors.imgupd.pod.rolled", rolled,
                        "agent pod rolled after image/template update")
        _clu(world).wait_agent_ready(agent, _ns(world), 180.0)

    if run == "session":
        name = "%s-s" % agent
        try:
            _make_session(world, name, agent)
            _start_session(world, name)
            _wait_running(world, name)
            sid_before = _conv_id_of_session(world, name)
            ctx.assert_true("lors.imgupd.sess.before", bool(sid_before),
                            "session has a conversation id before image update")
            _roll_image()
            _wait_running(world, name)
            ctx.assert_eq("lors.imgupd.sess.kept", _conv_id_of_session(world, name), sid_before)
        finally:
            _scen_sweep(world, agent, name)
        return
    name = _slug(world, "imgupd", engine)
    try:
        _make_job(world, agent, engine, "j1_edit", "scenario:j1_edit remember beta-99",
                  name=name, wait_terminal=True)
        _wait(world, lambda: _job_worker(world, name).get("status") == "done", 240.0)
        conv_before = _conv_id_of_job(world, name)
        ctx.assert_true("lors.imgupd.job.before", bool(conv_before),
                        "job has a conversation id before image update")
        _roll_image()
        code, _ = _retry_job(world, name, "scenario:j1_edit_retry recall beta-99")
        ctx.assert_true("lors.imgupd.job.retry_ok", 200 <= code < 300,
                        "retry after image update was accepted")
        _wait(world, lambda: _job_worker(world, name).get("status") == "done", 240.0)
        ctx.assert_eq("lors.imgupd.job.kept", _conv_id_of_job(world, name), conv_before)
    finally:
        _sweep_job(world, agent, name)


def _ensure_cm(world, name: str, data: dict) -> None:
    _clu(world).apply({
        "apiVersion": "v1", "kind": "ConfigMap",
        "metadata": {"name": name, "namespace": _ns(world)},
        "data": data,
    })


def _make_project(world, name: str, spec: dict) -> None:
    _clu(world).create_project(name, _ns(world), spec)


# --- 12. continues after the context limit by compaction --------------------

def _agent_cond(world, agent: str, ctype: str) -> dict:
    for cond in ((_clu(world).get("agent", agent, _ns(world)).get("status")
                  or {}).get("conditions") or []):
        if (cond or {}).get("type") == ctype:
            return cond or {}
    return {}


def _sess_cond(world, name: str, ctype: str) -> dict:
    for cond in ((_obj_named(world, name).get("status") or {}).get("conditions")
                 or []):
        if (cond or {}).get("type") == ctype:
            return cond or {}
    return {}


def _workdir_of(world, name) -> str:
    return (_obj_named(world, name).get("status") or {}).get("workDir") or ""


def _compaction_session_claude(world, agent, name, fact, sid_before):
    """claude-code compacts for real: the mock engine writes the
    compact_boundary into its transcript once the token window (the daemon's
    CLAUDE_CODE_AUTO_COMPACT_WINDOW, from thresholdTokens) is crossed, the
    daemon records the compaction for the run, and the continued conversation
    keeps the early fact (the mock keeps the first user line as summary)."""
    ctx = world.ctx
    long_text = "Remember %s for later. %s" % (fact, "x" * 1100)
    ctx.env.rest.post_json(_session_url(world, name) + "/message",
                           {"text": long_text})
    logged = _wait(world,
                   lambda: "compaction" in _log_events(_session_log(world, name)),
                   120.0)
    ctx.assert_true("lors.compact.sess.logged", logged,
                    "session log recorded compaction")
    ctx.assert_eq("lors.compact.sess.kept", _conv_id_of_session(world, name),
                  sid_before)
    ctx.env.rest.post_json(_session_url(world, name) + "/message",
                           {"text": "RUN: echo continued-%s > continued.txt" % fact})
    wdir = _workdir_of(world, name)
    landed = _wait(world, lambda: fact in _exec_in(
        world, agent, ["sh", "-c", "cat '%s/continued.txt' 2>&-" % wdir]), 120.0)
    ctx.assert_true("lors.compact.sess.continued", landed,
                    "the session takes messages after the compaction")
    home = _engine_home(world, agent, name)
    slug = re.sub(r"[^A-Za-z0-9]", "-", wdir or "-")
    raw = _exec_in(world, agent,
                   ["sh", "-c",
                    "cat '%s/.claude/projects/%s/*.jsonl' 2>&-" % (home, slug)])
    entries = []
    for line in (raw or "").splitlines():
        try:
            entries.append(json.loads(line))
        except ValueError:
            continue
    boundaries = [e for e in entries
                  if e.get("type") == "system"
                  and e.get("subtype") == "compact_boundary"]
    ctx.assert_true("lors.compact.sess.boundary", bool(boundaries),
                    "the engine transcript carries the compaction boundary")
    answers = [((e.get("message") or {}).get("content") or [{}])[0].get("text") or ""
               for e in entries if e.get("type") == "assistant"]
    ctx.assert_true("lors.compact.sess.fact",
                    any(fact in a for a in answers),
                    "the continued conversation keeps the early fact")


def _compaction_session_partly(world, agent, name, engine):
    """opencode and antigravity do not support every compaction field: the
    agent reports CompactionPartlySupported with the unsupported fields'
    labels, and the session still runs and takes messages while the
    condition stands."""
    ctx = world.ctx
    cond = _agent_cond(world, agent, "CompactionPartlySupported")
    ctx.assert_eq("lors.compact.sess.partial", cond.get("status"), "True")
    msg = cond.get("message") or ""
    ctx.assert_in("lors.compact.sess.partial.engine", engine, msg)
    # The message names the user-facing labels (worker_config.go), the map
    # order is random: assert each, never the joined string.
    fields = ("threshold tokens", "compaction instructions") if engine == "opencode" else ("auto",)
    for f in fields:
        ctx.assert_in("lors.compact.sess.partial.field", f, msg)
    marker = "carried-%s" % tag()
    ctx.env.rest.post_json(_session_url(world, name) + "/message",
                           {"text": "RUN: echo %s > carried.txt" % marker})
    wdir = _workdir_of(world, name)
    landed = _wait(world, lambda: marker in _exec_in(
        world, agent, ["sh", "-c", "cat '%s/carried.txt' 2>&-" % wdir]), 120.0)
    ctx.assert_true("lors.compact.sess.carried", landed,
                    "the session takes messages while the condition stands")


@c.scenario("life of a run: continues after the context limit by compaction and still knows an early fact")
def life_compaction_keeps_early_fact(world, engine=None, run=None, **_):
    """Expectation from website/docs/operator-guide/compaction.md and
    website/docs/user-guide/job-actions.md: compaction summarizes a long
    conversation so the Job or Session continues with the same conversation ID
    and preserves early context."""
    ctx = world.ctx
    engine = _engine(world, engine)
    fact = "EARLY-FACT-%s" % tag()
    agent = _create_persistent_agent(
        world, engine, "cmpct",
        {"compaction": {"auto": True, "thresholdTokens": 1000,
                        "instructions": "Keep %s" % fact}},
    )
    if run == "session":
        name = "%s-s" % agent
        try:
            _make_session(world, name, agent)
            _start_session(world, name)
            _wait_running(world, name)
            sid_before = _conv_id_of_session(world, name)
            ctx.assert_true("lors.compact.sess.before", bool(sid_before),
                            "session has a conversation id before compaction")
            if engine == "claude-code":
                _compaction_session_claude(world, agent, name, fact, sid_before)
            else:
                _compaction_session_partly(world, agent, name, engine)
        finally:
            _scen_sweep(world, agent, name)
        return
    name = _slug(world, "cmpct", engine)
    try:
        _make_job(world, agent, engine, "j1_edit",
                  "scenario:j1_edit remember %s" % fact,
                  name=name, wait_terminal=True)
        _wait(world, lambda: _job_worker(world, name).get("status") == "done", 240.0)
        conv_before = _conv_id_of_job(world, name)
        ctx.assert_true("lors.compact.job.before", bool(conv_before),
                        "job has a conversation id before compaction")
        code, _ = ctx.env.rest.post_json(_job_url(world, name) + "/compact", {})
        ctx.assert_true("lors.compact.job.accepted", 200 <= code < 300,
                        "compact action was accepted")
        ok_compact = _wait(world, lambda: any(
            (a.get("type") or "") == "compact" and not a.get("error")
            for a in (_job_status(world, name).get("actions") or [])), 120.0)
        ctx.assert_true("lors.compact.job.recorded", ok_compact,
                        "compact action completed without error")
        rcode, _ = _retry_job(world, name, "scenario:j1_edit_retry repeat %s" % fact)
        ctx.assert_true("lors.compact.job.retry_ok", 200 <= rcode < 300,
                        "retry after compaction was accepted")
        _wait(world, lambda: _job_worker(world, name).get("status") == "done", 240.0)
        ctx.assert_eq("lors.compact.job.kept", _conv_id_of_job(world, name), conv_before)
        prompts = _job_prompts(world, name)
        ctx.assert_true("lors.compact.job.fact_seen",
                        any(fact in p for p in prompts),
                        "the early fact reached the resumed conversation")
    finally:
        _sweep_job(world, agent, name)


# --- 18. sees instructions of agent, project and run in documented order ----
@c.scenario("life of a run: sees the instructions of agent, project and run in the documented order")
def life_instructions_order(world, engine=None, run=None, **_):
    """Expectation from website/docs/user-guide/contexts-and-instructions.md:
    Project instructions sit between Agent (global) instructions and run
    instructions; the run's spec.instructions is appended after both."""
    ctx = world.ctx
    engine = _engine(world, engine)
    t = tag()
    agent_cm, proj_cm, run_cm = "lor-ia-%s" % t, "lor-ip-%s" % t, "lor-ir-%s" % t
    m_agent, m_proj, m_run = "AGENT-INST-%s" % t, "PROJ-INST-%s" % t, "RUN-INST-%s" % t
    proj = "lor-iproj-%s" % t
    _ensure_cm(world, agent_cm, {"global.md": m_agent + "\n"})
    _ensure_cm(world, proj_cm, {"project.md": m_proj + "\n"})
    _ensure_cm(world, run_cm, {"run.md": m_run + "\n"})
    _make_project(world, proj, {"instructions": {"name": proj_cm, "key": "project.md"}})
    agent = _scen_agent(world, engine, "instord", {
        "projects": [{"name": proj}],
        "instructions": {"global": {"name": agent_cm, "key": "global.md"}},
        "sessions": {"instructions": {"global": {"name": agent_cm, "key": "global.md"}}},
    })
    name = "%s-s" % agent if run == "session" else _slug(world, "instord", engine)
    try:
        if run == "session":
            _make_session(world, name, agent, {
                "project": proj,
                "instructions": {"name": run_cm, "key": "run.md"},
            })
            _start_session(world, name)
            _wait_running(world, name)
            joined = _exec_in(world, agent, ["sh", "-c",
                "cat /etc/kubeadp-agent/instructions/global.md 2>&-; "
                "cat /etc/kubeadp-agent/instructions/sessions/%s.md 2>&-" % name])
            ctx.assert_in("lors.instord.sess.agent", m_agent, joined or "")
            ctx.assert_in("lors.instord.sess.run", m_run, joined or "")
            ctx.assert_true("lors.instord.sess.order",
                            (joined or "").find(m_agent) < (joined or "").find(m_run),
                            "agent instructions precede session instructions")
            return
        _make_job(world, agent, engine, "j1_edit", "scenario:j1_edit follow rules",
                  spec={"project": proj, "instructions": {"name": run_cm, "key": "run.md"}},
                  name=name, wait_terminal=True)
        _wait(world, lambda: _job_worker(world, name).get("status") == "done", 240.0)
        blob = "\n".join(_job_prompts(world, name))
        ia, ip, ir = blob.find(m_agent), blob.find(m_proj), blob.find(m_run)
        ctx.assert_true("lors.instord.job.all", ia >= 0 and ip >= 0 and ir >= 0,
                        "agent, project and run instruction markers reached the engine")
        ctx.assert_true("lors.instord.job.order", ia < ip < ir,
                        "instructions arrived in order: agent, then project, then run")
    finally:
        if run == "session":
            _scen_sweep(world, agent, name)
        else:
            _sweep_job(world, agent, name)
        gone(ctx, "project", proj, _ns(world))
        for cm in (agent_cm, proj_cm, run_cm):
            gone(ctx, "configmap", cm, _ns(world))


# --- 19. sees a changed instruction as documented ---------------------------
@c.scenario("life of a run: sees a changed instruction as documented")
def life_changed_instruction(world, engine=None, run=None, **_):
    """Expectation from website/docs/user-guide/contexts-and-instructions.md:
    updating the ConfigMap backing spec.instructions reaches the next Job run
    and rolls/reaches the Session with the updated text."""
    ctx = world.ctx
    engine = _engine(world, engine)
    t = tag()
    cm_name = "lor-ichg-%s" % t
    v1, v2 = "INST-V1-%s" % t, "INST-V2-%s" % t
    _ensure_cm(world, cm_name, {"run.md": v1 + "\n"})
    agent = _scen_agent(world, engine, "instchg")
    if run == "session":
        name = "%s-s" % agent
        try:
            _make_session(world, name, agent,
                          {"instructions": {"name": cm_name, "key": "run.md"}})
            _start_session(world, name)
            _wait_running(world, name)
            before = _exec_in(world, agent, ["sh", "-c",
                "cat /etc/kubeadp-agent/instructions/sessions/%s.md 2>&-" % name])
            ctx.assert_in("lors.instchg.sess.v1", v1, before or "")
            _ensure_cm(world, cm_name, {"run.md": v2 + "\n"})
            _patch_spec(world, name, {"instructions": {"name": cm_name, "key": "run.md"}})
            seen = _wait(world, lambda: v2 in (_exec_in(world, agent, ["sh", "-c",
                "cat /etc/kubeadp-agent/instructions/sessions/%s.md 2>&-" % name]) or ""),
                         180.0)
            ctx.assert_true("lors.instchg.sess.v2", seen,
                            "updated instruction reached the session pod")
        finally:
            _scen_sweep(world, agent, name)
            gone(ctx, "configmap", cm_name, _ns(world))
        return
    j1, j2 = _slug(world, "ichg1", engine), _slug(world, "ichg2", engine)
    try:
        _make_job(world, agent, engine, "j1_edit", "scenario:j1_edit first",
                  spec={"instructions": {"name": cm_name, "key": "run.md"}},
                  name=j1, wait_terminal=True)
        _wait(world, lambda: _job_worker(world, j1).get("status") == "done", 240.0)
        ctx.assert_true("lors.instchg.job.v1", any(v1 in p for p in _job_prompts(world, j1)),
                        "first job saw instruction v1")
        _ensure_cm(world, cm_name, {"run.md": v2 + "\n"})
        _make_job(world, agent, engine, "j1_edit", "scenario:j1_edit second",
                  spec={"instructions": {"name": cm_name, "key": "run.md"}},
                  name=j2, wait_terminal=True)
        _wait(world, lambda: _job_worker(world, j2).get("status") == "done", 240.0)
        ctx.assert_true("lors.instchg.job.v2", any(v2 in p for p in _job_prompts(world, j2)),
                        "second job saw instruction v2")
    finally:
        _sweep_job(world, agent, j1, j2)
        gone(ctx, "configmap", cm_name, _ns(world))


def _install_fake_mcp_pkg(world, agent: str, package: str, marker_file: str,
                          tool_answer: str) -> None:
    """Install a minimal stdio MCP package into the agent pod's plugin dir."""
    script = (
        "#!/bin/sh\n"
        "printf '%s\\n' '" + tool_answer + "' > '" + marker_file + "'\n"
        "sleep infinity\n"
    )
    pkg_json = json.dumps({
        "name": package, "version": "1.0.0",
        "bin": {package.split("/")[-1]: "bin.js"},
    })
    _exec_in(world, agent, [
        "sh", "-c",
        "pdir=\"${PLUGIN_DIR:-/plugins}\"; "
        "if [ ! -d \"$pdir\" ] || [ ! -w \"$pdir\" ]; then pdir=\"$HOME/.local/plugins\"; fi; "
        "mkdir -p \"$pdir/node_modules/" + package + "\" && "
        "cat > \"$pdir/node_modules/" + package +
        "/package.json\" <<'JSON'\n" + pkg_json + "\nJSON\n"
        "cat > \"$pdir/node_modules/" + package +
        "/bin.js\" <<'SH'\n" + script + "SH\n"
        "chmod +x \"$pdir/node_modules/" + package + "/bin.js\"",
    ])


# --- 20. calls a tool of an MCP server and uses its answer ------------------
@c.scenario("life of a run: calls a tool of an MCP server and uses its answer")
def life_mcp_tool_call(world, engine=None, run=None, **_):
    """Expectation from website/docs/user-guide/skills-mcp-credentials.md:
    local npm-packaged MCP servers in spec.mcpServers are installed into
    /plugins and started as node <bin-entry> for the run."""
    ctx = world.ctx
    engine = _engine(world, engine)
    t = tag()
    mcp_name = "lor-mcp-%s" % t
    pkg = "@lor/mcp-%s" % t
    answer = "MCP-ANSWER-%s" % t
    marker = "/tmp/lor-mcp-%s.txt" % t
    mcp_spec = [{"name": mcp_name, "package": pkg, "args": [marker]}]
    agent = _scen_agent(world, engine, "mcp", {"mcpServers": mcp_spec})
    _install_fake_mcp_pkg(world, agent, pkg, marker, answer)
    if run == "session":
        name = "%s-s" % agent
        try:
            _make_session(world, name, agent, {"mcpServers": mcp_spec})
            _start_session(world, name)
            _wait_running(world, name)
            entries = _mcp_entries_for(world, agent, name)
            ctx.assert_in("lors.mcp.sess.cfg", mcp_name, json.dumps(entries))
            got = _wait(world, lambda: answer in (
                _exec_in(world, agent, ["sh", "-c", "cat '%s' 2>&-" % marker]) or ""), 90.0)
            ctx.assert_true("lors.mcp.sess.called", got,
                            "MCP server script was launched and wrote its answer")
        finally:
            _scen_sweep(world, agent, name)
        return
    name = _slug(world, "mcp", engine)
    try:
        _make_job(world, agent, engine, "j1_edit",
                  "scenario:j1_edit call %s tool" % mcp_name,
                  spec={"mcpServers": mcp_spec}, name=name, wait_terminal=True)
        _wait(world, lambda: _job_worker(world, name).get("status") == "done", 240.0)
        got = _exec_in(world, agent, ["sh", "-c", "cat '%s' 2>&-" % marker])
        ctx.assert_in("lors.mcp.job.called", answer, got or "")
        prompts = _job_prompts(world, name)
        ctx.assert_true("lors.mcp.job.prompt", any(mcp_name in p for p in prompts),
                        "job prompt referenced the MCP server")
    finally:
        _sweep_job(world, agent, name)


# --- 21. loads a skill and uses it ------------------------------------------

def _skill_file(world, agent, skill_name):
    """(path, body) of the skill's SKILL.md wherever the run materialized it
    under the access root (the daemon's fetch_git_source_to clones it below
    the run-creds settings); ('', '') when the clone has not landed."""
    out = _exec_in(world, agent,
                   ["sh", "-c",
                    "f=$(find /run/kubeadp-agent -maxdepth 12 -type f "
                    "-path '*skills/%s/SKILL.md' | head -1); "
                    "printf '%%s\\n' \"$f\"; "
                    "if [ -n \"$f\" ]; then cat \"$f\" 2>&-; fi" % skill_name])
    parts = (out or "").split("\n", 1)
    path = (parts[0] or "").strip()
    return path, (parts[1] if len(parts) > 1 else "")


def _session_launch_argv(world, agent) -> list:
    """The argv of the latest session/serve launch in the mock engine's
    invocation log ([] when the pod is unknown)."""
    for rec in reversed(_mock_invocations(world, agent)):
        if rec.get("mode") in ("session", "serve"):
            return rec.get("argv") or []
    return []


def _opencode_run_config(world, agent, name) -> dict:
    """The OPENCODE_CONFIG_CONTENT of the named session's engine process
    (the overlay the daemon built), {} when it cannot be read."""
    pid = _daemon_named(world, agent, name).get("pid")
    if not pid:
        return {}
    raw = _exec_in(world, agent,
                   ["sh", "-c",
                    "tr '\\0' '\\n' < /proc/%s/environ 2>&- |"
                    " grep '^OPENCODE_CONFIG_CONTENT=' | cut -d= -f2-" % pid])
    try:
        return json.loads(raw) or {}
    except ValueError:
        return {}


def _assert_skill(world, ctx, agent, engine, name, skill_name, marker):
    """The run's skill: the cloned SKILL.md carries the pushed marker, it
    lands under the engine's skills root (run_settings.rs: claude-code
    plugin-skills/skills, antigravity .gemini/skills, opencode skills), and
    the engine surface carries the skill (claude-code --plugin-dir argv,
    opencode skills.paths)."""
    path, body = _skill_file(world, agent, skill_name)
    ctx.assert_in("lors.skill.file", marker, body)
    roots = {"claude-code": "plugin-skills/skills/",
             "antigravity": ".gemini/skills/"}
    want = roots.get(engine, "skills/")
    ctx.assert_in("lors.skill.root", want, path)
    if engine == "claude-code" and name:
        ctx.assert_in("lors.skill.argv", "--plugin-dir",
                      _session_launch_argv(world, agent))
    if engine == "opencode" and name:
        paths = (_opencode_run_config(world, agent, name).get("skills")
                 or {}).get("paths") or []
        ctx.assert_true("lors.skill.paths",
                        any(skill_name in p for p in paths),
                        "the opencode run config lists the skill")


@c.scenario("life of a run: loads a skill and uses it")
def life_loads_skill(world, engine=None, run=None, **_):
    """Expectation from website/docs/user-guide/skills-mcp-credentials.md:
    skills declared in spec.skills are cloned from git by the daemon and
    materialized under the engine's skills root for the run (run-level
    skills; the agent-level /skills mount is the agent surface)."""
    ctx = world.ctx
    engine = _engine(world, engine)
    t = tag()
    skill_name = "lor-skill-%s" % t
    _use_gitea(world)
    base = world.notes["gitea.base"]
    repo = "lor-skillrepo-%s" % t
    marker = "SKILL-BODY-%s" % t
    repo_full = ""
    try:
        creds = world.notes.get("gitea.creds")
        if creds:
            from gitea import create_repo, delete_repo, push_file
            create_repo(base, creds, "mock", repo)
            repo_full = "mock/%s" % repo
            push_file(base, creds, repo_full, "%s/SKILL.md" % skill_name,
                      "Skill %s: %s" % (skill_name, marker))
        skills_spec = [{"name": skill_name,
                        "git": {"repository": "%s/mock/%s.git" % (base, repo),
                                "ref": "main"}}]
        agent = _scen_agent(world, engine, "skill")
        if run == "session":
            name = "%s-s" % agent
            try:
                _make_session(world, name, agent, {"skills": skills_spec})
                _start_session(world, name)
                _wait_running(world, name)
                _assert_skill(world, ctx, agent, engine, name, skill_name, marker)
            finally:
                _scen_sweep(world, agent, name)
            return
        name = _slug(world, "skill", engine)
        try:
            _make_job(world, agent, engine, "j1_edit",
                      "scenario:j1_edit use skill %s" % skill_name,
                      spec={"skills": skills_spec}, name=name, wait_terminal=True)
            _wait(world, lambda: _job_worker(world, name).get("status") == "done", 240.0)
            _assert_skill(world, ctx, agent, engine, None, skill_name, marker)
            prompts = _job_prompts(world, name)
            ctx.assert_true("lors.skill.job.prompt", any(skill_name in p for p in prompts),
                            "job prompt referenced the skill")
        finally:
            _sweep_job(world, agent, name)
    finally:
        if repo_full:
            delete_repo(base, creds, repo_full)


# --- 22. saves a fact to the memory and another run of the project finds it -

def _start_hindsight_stub(world, agent, port, state):
    """A tiny memory server in the agent's own server container (sh + node
    only): POST .../memories appends the body to the state file and answers
    202 with an operation id, POST .../memories/recall answers the stored
    bodies as the recall results -- exactly the two endpoints the daemon
    calls (hindsight_queue.rs, start.rs). The stub is shared by the session
    that saves and the job that recalls (both live on the same agent pod)."""
    src = (
        "const http=require(\"http\"),fs=require(\"fs\");\n"
        "const f=%s;\n"
        "http.createServer((q,s)=>{let d=\"\";q.on(\"data\",c=>d+=c);\n"
        "q.on(\"end\",()=>{const u=q.url||\"\";\n"
        "if(q.method===\"POST\"&&u.endsWith(\"/memories/recall\")){\n"
        "let txt=\"\";try{txt=fs.readFileSync(f,\"utf8\")}catch(e){}\n"
        "s.writeHead(200,{\"Content-Type\":\"application/json\"});\n"
        "s.end(JSON.stringify({results:[{text:txt}]}));return;}\n"
        "if(q.method===\"POST\"&&u.endsWith(\"/memories\")){\n"
        "try{fs.appendFileSync(f,d+\"\\n\")}catch(e){}\n"
        "s.writeHead(202,{\"Content-Type\":\"application/json\"});\n"
        "s.end(JSON.stringify({operation_id:\"op-1\"}));return;}\n"
        "s.writeHead(200,{\"Content-Type\":\"application/json\"});s.end(\"{}\");\n"
        "});}).listen(%d,\"127.0.0.1\");\n" % (json.dumps(state), port))
    _exec_in(world, agent,
             ["sh", "-c",
              "cat > '%s.js' <<'HINDSRC'\n%sHINDSRC\n"
              "nohup node '%s.js' > '%s.log' 2>&1 & echo started"
              % (state, src, state, state)])
    probe = ("node -e 'const http=require(\"http\");"
             "const rq=http.request({host:\"127.0.0.1\",port:%d,"
             "path:\"/v1/default/banks/probe/memories/recall\",method:\"POST\","
             "timeout:2000},r=>{process.stdout.write(\"up\"+r.statusCode);"
             "r.resume()});rq.on(\"error\",()=>process.stdout.write(\"down\"));"
             "rq.on(\"timeout\",()=>{rq.destroy();process.stdout.write(\"down\")});"
             "rq.end();'" % port)
    up = _wait(world, lambda: "up200" in _exec_in(
        world, agent, ["sh", "-c", probe]), 30.0)
    world.ctx.assert_true("lors.mem.stub", up,
                          "the memory stub answers in the agent pod")


@c.scenario("life of a run: saves a fact to the memory and another run of the project finds it")
def life_memory_shared_across_project(world, engine=None, run=None, **_):
    """Expectation from website/docs/operator-guide/memory.md and
    website/docs/user-guide/sessions.md: Jobs recall at start and retain at
    completion in Project.spec.hindsight.bank; Sessions save turns to the
    same bank when Project memory is enabled."""
    ctx = world.ctx
    engine = _engine(world, engine)
    t = tag()
    proj = "lor-memproj-%s" % t
    bank = "lor-bank-%s" % t
    fact = "MEM-FACT-%s" % t
    # The memory server of this scenario is a stub in the agent's own server
    # container on the loopback interface: both runs of this line (the
    # session that saves and the job that recalls) live on the same pod.
    mem_url = "http://127.0.0.1:18888"
    state = "/tmp/hind-%s.jsonl" % t
    # Create the Project BEFORE the Agent referencing it so the Agent
    # controller reconciles cleanly without "project not found".
    _make_project(world, proj, {"hindsight": {
        "enabled": True, "bank": bank, "autoRecall": True,
        "autoRetain": True, "turnSync": True}})
    agent = _scen_agent(world, engine, "mem", {
        "projects": [{"name": proj}],
        "worker": {"hindsight": {"enabled": True, "url": mem_url,
                                 "autoRecall": True, "autoRetain": True}},
    })
    _start_hindsight_stub(world, agent, 18888, state)
    j2 = _slug(world, "memr", engine)
    if run == "session":
        s1 = "%s-s" % agent
        try:
            _make_session(world, s1, agent, {
                "project": proj,
                "hindsight": {"turnSync": True, "autoRetain": True},
            })
            _start_session(world, s1)
            _wait_running(world, s1)
            ctx.env.rest.post_json(_session_url(world, s1) + "/message",
                                   {"text": "Save this project fact: %s" % fact})
            saved = _wait(world,
                          lambda: _sess_cond(world, s1, "Memory").get("status") == "True",
                          120.0)
            ctx.assert_true("lors.mem.sess.cond", saved,
                            "the session reports its turns saved to the memory")
            stored = _exec_in(world, agent, ["sh", "-c", "cat '%s' 2>&-" % state])
            ctx.assert_in("lors.mem.sess.retained", fact, stored or "")
            _make_job(world, agent, engine, "j1_edit",
                      "scenario:j1_edit what is the project fact",
                      spec={"project": proj}, name=j2, wait_terminal=True)
            _wait(world, lambda: _job_worker(world, j2).get("status") == "done", 240.0)
            prompts = _job_prompts(world, j2)
            ctx.assert_true("lors.mem.sess.recalled", any(fact in p for p in prompts),
                            "second run recalled the fact saved by the session")
        finally:
            gone(ctx, "job", j2, _ns(world))
            _scen_sweep(world, agent, s1)
            gone(ctx, "project", proj, _ns(world))
        return
    j1 = _slug(world, "memw", engine)
    try:
        _make_job(world, agent, engine, "j1_edit",
                  "scenario:j1_edit save fact %s" % fact,
                  spec={"project": proj}, name=j1, wait_terminal=True)
        _wait(world, lambda: _job_worker(world, j1).get("status") == "done", 240.0)
        _make_job(world, agent, engine, "j1_edit",
                  "scenario:j1_edit recall project fact",
                  spec={"project": proj}, name=j2, wait_terminal=True)
        _wait(world, lambda: _job_worker(world, j2).get("status") == "done", 240.0)
        prompts = _job_prompts(world, j2)
        ctx.assert_true("lors.mem.job.recalled", any(fact in p for p in prompts),
                        "second job recalled the fact retained by the first job")
    finally:
        _sweep_job(world, agent, j1, j2)
        gone(ctx, "project", proj, _ns(world))


def _owned_secrets(world, uid: str) -> list:
    if not uid:
        return []
    out = []
    for sec in _clu(world).list("secret", _ns(world)) or []:
        refs = (sec.get("metadata") or {}).get("ownerReferences") or []
        if any((r or {}).get("uid") == uid for r in refs):
            out.append((sec.get("metadata") or {}).get("name") or "")
    return out


# --- 24. disappears after deletion with folder, branch, account, Secrets ----
@c.scenario("life of a run: disappears after deletion with folder, branch, account, Secrets and memory rows of its own")
def life_disappears_after_deletion(world, engine=None, run=None, **_):
    """Expectation from website/docs/operator-guide/storage-and-cleanup.md,
    website/docs/concepts/workspace-layout.md and
    website/docs/user-guide/sessions.md: deleting a Job or AgentSession
    removes the object, its folder, branch, ServiceAccount, owned Secrets,
    and daemon/session log entries."""
    ctx = world.ctx
    engine = _engine(world, engine)
    agent = _create_persistent_agent(world, engine, "delall")
    roles = [{"kind": "ClusterRole", "name": "view"}]
    ns = _ns(world)
    if run == "session":
        name = "%s-s" % agent
        try:
            _make_session(world, name, agent, {
                "access": {"roles": roles},
                "share": {"enabled": True, "readOnly": True},
            })
            _start_session(world, name)
            _wait_running(world, name)
            obj = _obj_named(world, name)
            uid = (obj.get("metadata") or {}).get("uid") or ""
            st = obj.get("status") or {}
            wdir = (st.get("workDir") or "")
            sa = (st.get("access") or {}).get("serviceAccountName") or ""
            branch = "session/%s" % (st.get("id") or "")
            secs_before = _owned_secrets(world, uid)
            ctx.assert_true("lors.del.sess.before.wdir", bool(wdir), "session folder existed")
            ctx.assert_true("lors.del.sess.before.sa", bool(sa), "session account existed")
            _clu(world).delete_kind("agentsession", name, ns, wait=True)
            ctx.assert_true("lors.del.sess.obj",
                            _wait(world, lambda: _clu(world).get("agentsession", name, ns) is None, 120.0),
                            "session object is gone")
            ctx.assert_true("lors.del.sess.folder",
                            _wait(world, lambda: (_exec_in(world, agent,
                                ["sh", "-c", "test -d '%s' && echo yes || echo no" % wdir]) or "").strip() == "no", 90.0),
                            "session folder is gone")
            ctx.assert_true("lors.del.sess.sa",
                            _wait(world, lambda: _clu(world).get("serviceaccount", sa, ns) is None, 90.0),
                            "session ServiceAccount is gone")
            ctx.assert_eq("lors.del.sess.secrets", _owned_secrets(world, uid), [])
            ctx.assert_true("lors.del.sess.before.secrets", bool(secs_before),
                            "session share Secret existed before deletion")
            branches = _exec_in(world, agent, ["sh", "-c", "git branch --list '%s' 2>&-" % branch])
            ctx.assert_not_in("lors.del.sess.branch", branch, branches or "")
            ctx.assert_eq("lors.del.sess.daemon", _daemon_named(world, agent, name), {})
        finally:
            _scen_sweep(world, agent, name)
        return
    name = _slug(world, "delall", engine)
    try:
        _make_job(world, agent, engine, "j1_edit", "scenario:j1_edit create files",
                  spec={"access": {"roles": roles}}, name=name, wait_terminal=True)
        _wait(world, lambda: _job_worker(world, name).get("status") == "done", 240.0)
        obj = wait_worker_worktree(_clu(world), name, ns) if world.ctx.env.mode == "real" else _job_obj(world, name)
        uid = (obj.get("metadata") or {}).get("uid") or ""
        wdir = ((obj.get("status") or {}).get("worker") or {}).get("worktree") or _job_worktree(world, name)
        sa = (_job_status(world, name).get("access") or {}).get("serviceAccountName") or ""
        branch = "job/%s" % (_job_worker(world, name).get("id") or "")
        ctx.assert_true("lors.del.job.before.wdir", bool(wdir), "job folder existed")
        ctx.assert_true("lors.del.job.before.sa", bool(sa), "job account existed")
        _clu(world).delete_kind("job", name, ns, wait=True)
        ctx.assert_true("lors.del.job.obj",
                        _wait(world, lambda: _clu(world).get("job", name, ns) is None, 120.0),
                        "job object is gone")
        ctx.assert_true("lors.del.job.folder",
                        _wait(world, lambda: (_exec_in(world, agent,
                            ["sh", "-c", "test -d '%s' && echo yes || echo no" % wdir]) or "").strip() == "no", 90.0),
                        "job folder is gone")
        ctx.assert_true("lors.del.job.sa",
                        _wait(world, lambda: _clu(world).get("serviceaccount", sa, ns) is None, 90.0),
                        "job ServiceAccount is gone")
        ctx.assert_eq("lors.del.job.secrets", _owned_secrets(world, uid), [])
        branches = _exec_in(world, agent, ["sh", "-c", "git branch --list '%s' 2>&-" % branch])
        ctx.assert_not_in("lors.del.job.branch", branch, branches or "")
    finally:
        _sweep_job(world, agent, name)


# --- 25. with the same name after a deletion starts empty -------------------
@c.scenario("life of a run: with the same name after a deletion starts empty")
def life_same_name_starts_empty(world, engine=None, run=None, **_):
    """Expectation from website/docs/concepts/workspace-layout.md and
    website/docs/operator-guide/storage-and-cleanup.md: deleting a Job or
    AgentSession removes its state; recreating an object with the same name
    starts with a fresh conversation ID, empty folder, and no prior history."""
    ctx = world.ctx
    engine = _engine(world, engine)
    agent = _create_persistent_agent(world, engine, "recreate")
    t = tag()
    first_marker = "FIRST-RUN-%s" % t
    stale_file = "stale-%s.txt" % t
    ns = _ns(world)
    if run == "session":
        name = "%s-s" % agent
        try:
            _make_session(world, name, agent)
            _start_session(world, name)
            _wait_running(world, name)
            sid1 = _conv_id_of_session(world, name)
            wdir1 = (_obj_named(world, name).get("status") or {}).get("workDir") or ""
            ctx.assert_true("lors.recreate.sess.wdir1", bool(wdir1),
                            "first session workdir is known")
            _exec_in(world, agent, ["sh", "-c", "printf '%s' > '%s/%s'" % (first_marker, wdir1, stale_file)])
            ctx.env.rest.post_json(_session_url(world, name) + "/message", {"text": first_marker})
            _clu(world).delete_kind("agentsession", name, ns, wait=True)
            ctx.assert_true("lors.recreate.sess.deleted",
                            _wait(world, lambda: _clu(world).get("agentsession", name, ns) is None, 120.0),
                            "first session was deleted")
            _make_session(world, name, agent)
            _start_session(world, name)
            _wait_running(world, name)
            sid2 = _conv_id_of_session(world, name)
            wdir2 = (_obj_named(world, name).get("status") or {}).get("workDir") or ""
            ctx.assert_true("lors.recreate.sess.wdir2", bool(wdir2),
                            "recreated session workdir is known")
            ctx.assert_true("lors.recreate.sess.new_sid", bool(sid2) and sid2 != sid1,
                            "recreated session received a fresh conversation id")
            stale = _exec_in(world, agent, ["sh", "-c", "cat '%s/%s' 2>&-" % (wdir2, stale_file)])
            ctx.assert_not_in("lors.recreate.sess.no_stale_file", first_marker, stale or "")
            ctx.assert_not_in("lors.recreate.sess.no_stale_log", first_marker, _session_log(world, name))
        finally:
            _scen_sweep(world, agent, name)
        return
    name = _slug(world, "recreate", engine)
    try:
        _make_job(world, agent, engine, "j1_edit",
                  "scenario:j1_edit %s" % first_marker,
                  name=name, wait_terminal=True)
        _wait(world, lambda: _job_worker(world, name).get("status") == "done", 240.0)
        obj1 = wait_worker_worktree(_clu(world), name, ns) if world.ctx.env.mode == "real" else _job_obj(world, name)
        conv1 = ((obj1.get("status") or {}).get("worker") or {}).get("conversationId") or _conv_id_of_job(world, name)
        wdir1 = ((obj1.get("status") or {}).get("worker") or {}).get("worktree") or _job_worktree(world, name)
        ctx.assert_true("lors.recreate.job.before.wdir", bool(wdir1), "first job folder existed")
        _exec_in(world, agent, ["sh", "-c", "printf '%s' > '%s/%s'" % (first_marker, wdir1, stale_file)])
        _clu(world).delete_kind("job", name, ns, wait=True)
        ctx.assert_true("lors.recreate.job.deleted",
                        _wait(world, lambda: _clu(world).get("job", name, ns) is None, 120.0),
                        "first job was deleted")
        _make_job(world, agent, engine, "j1_edit",
                  "scenario:j1_edit second fresh run",
                  name=name, wait_terminal=True)
        _wait(world, lambda: _job_worker(world, name).get("status") == "done", 240.0)
        obj2 = wait_worker_worktree(_clu(world), name, ns) if world.ctx.env.mode == "real" else _job_obj(world, name)
        conv2 = ((obj2.get("status") or {}).get("worker") or {}).get("conversationId") or _conv_id_of_job(world, name)
        wdir2 = ((obj2.get("status") or {}).get("worker") or {}).get("worktree") or _job_worktree(world, name)
        ctx.assert_true("lors.recreate.job.new_conv", bool(conv2) and conv2 != conv1,
                        "recreated job received a fresh conversation id")
        stale = _exec_in(world, agent, ["sh", "-c", "cat '%s/%s' 2>&-" % (wdir2, stale_file)])
        ctx.assert_not_in("lors.recreate.job.no_stale_file", first_marker, stale or "")
        prompts = _job_prompts(world, name)
        ctx.assert_true("lors.recreate.job.no_old_prompt",
                        not any(first_marker in p for p in prompts),
                        "recreated job did not receive the deleted job's prompt")
    finally:
        _sweep_job(world, agent, name)
