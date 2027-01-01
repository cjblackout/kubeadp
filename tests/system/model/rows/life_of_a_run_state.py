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
    _exec_in,
    _log_events,
    _make_session,
    _obj_named,
    _patch_spec,
    _phase_of,
    _pod_uids,
    _scen_agent,
    _scen_sweep,
    _session_log,
    _session_url,
    _start_session,
    _wait_running,
)
from truth import agent_sa_name, job_spec_agent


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
    jspec = {"agentRef": {"name": agent}, "project": world.names.get("Project", "mock-project"),
             "description": prompt}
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
            wdir = _daemon_named(world, agent, name).get("workdir") or ""
            ctx.assert_true("lors.filerst.sess.wdir", bool(wdir),
                            "session workdir is known before restart")
            _exec_in(world, agent, ["sh", "-c",
                                    "printf '%s' > '%s/keep.txt'" % (marker, wdir)])
            _restart_agent_pod(world, agent)
            _wait_running(world, name)
            got = _exec_in(world, agent, ["sh", "-c", "cat '%s/keep.txt' 2>&-" % wdir])
            ctx.assert_eq("lors.filerst.sess.content", (got or "").strip(), marker)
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
        patch = {"spec": {"image": next_img,
                          "podSpec": {"annotations": {"kubeadp.io/rollout-test": roll_tag}}}}
        _clu(world).apply({"apiVersion": "kubeadp.io/v1alpha1", "kind": "Agent",
                           "metadata": {"name": agent, "namespace": _ns(world)},
                           "spec": patch["spec"]})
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
