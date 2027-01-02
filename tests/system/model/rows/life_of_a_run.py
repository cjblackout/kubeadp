# Copyright Contributors to the kubeadp project
"""The 'life of a run' area of the contract, job and session lines.

For every line this file makes the situation of its line for real (an engine
from world.settings, a run against the product), does the action through the
product (REST, CLI) and compares the effect the product produces -- the worker
result, the job-log, the mock engine's own record of what it received, the
cluster process table -- never the status code of its own request.  On
runner/idle_product.py every line must fail, because that product only stores
and shows what a test wrote and creates nothing.

Each line has a JOB variant and a SESSION variant (run='job' and run='session').
The run is a dimension of the same functions: the session branch provisions
its own agent per engine (the engine lives on the Agent, never on the session)
and reads the effect from the session's own workdir on the agent volume -- a
message that carries 'RUN: <cmd>' makes the mock engine run the command inside
its turn, so a marker file names what was delivered and in which order.

The mocks (tests/system/mocks/*) LEARN to record what the product delivered:
- invocation log: each job launch records extra {model, effort} (opencode and
  claude-code already had model; antigravity now records model too), so a run
  can prove which model / effort the engine received.
- common.record_prompt(workdir, prompt): appends the FULL prompt the job
  engine received (a delivered message reaches a job engine folded into the
  resume prompt on stdin/argv) to <workdir>/.engine.messages.jsonl, so a run
  can prove what a job took byte-for-byte.
- a run's job-mode launches also record their worktree, so the model/effort
  proofs read only the launches of the run they belong to (another run on the
  same agent pod must not satisfy them).
"""
from __future__ import annotations

import json
import os
import shlex
import subprocess
import threading
import time

import contract as c
from rows.shared import tag, within as _wait
from rows.support import (
    _daemon_named,
    _exec_in,
    _log_events,
    _make_session,
    _obj_named,
    _patch_spec,
    _phase_of,
    _pod_of,
    _procs_named,
    _scen_agent,
    _scen_sweep,
    _session_log,
    _session_url,
    _start_session,
    _term_ws,
    _wait_running,
    _ws_read,
)
from truth import job_spec_agent


def _engine(world, engine: str | None = None) -> str:
    return engine or (world.settings or {}).get("engine") or ""


def _job_pod(world, name):
    """The (pod, container) of the server pod of the Agent the job ran on
    (the engine process of the run lives there; the pod_fs of the job uses
    the same agent). Resolved by the job's own spec.agentRef, never by the
    world's 'Agent' name -- the job may run on any provisioned agent."""
    job = _found(world, name)
    agent = job_spec_agent(job)
    if not agent:
        return None, None
    return _clu(world).agent_server_pod(agent, world.ctx.env.namespace)


def _clu(world):
    return world.ctx.env.cluster


def _job_path(world, name: str) -> str:
    return "/api/v1/namespaces/%s/jobs/%s" % (world.ctx.env.namespace, name)


def _found(world, name):
    return _clu(world).get("job", name, world.ctx.env.namespace) or {}


def _status(world, name):
    return _found(world, name).get("status") or {}


def _worker(world, name):
    return _status(world, name).get("worker") or {}


def _phase(world, name):
    return _status(world, name).get("phase")


def _cond_named(world, name, ctype):
    for cond in _status(world, name).get("conditions") or []:
        if (cond or {}).get("type") == ctype:
            return cond or {}
    return {}


def _succeeded(world, name):
    """(status, reason) of the Succeeded condition, else (None, None)."""
    cond = _cond_named(world, name, "Succeeded")
    return cond.get("status"), cond.get("reason")


def _job_result(world, name):
    return (_worker(world, name).get("result") or "").strip()


def _send_message(world, name, text: str):
    """POST a message to the job. The request body field is 'text' and it
    becomes the 'message' the run receives; a 202 means the controller queued
    it (wait for the recorded action), anything >= 500 is a fault."""
    code, body = world.ctx.env.rest.post_json(_job_path(world, name) + "/message",
                                              {"text": text})
    if code == 202:
        _wait(world, lambda: any(
            (a.get("type") or "") == "message" and bool(a.get("result") or a.get("error"))
            for a in (_status(world, name).get("actions") or [])), 120.0)
        return
    world.ctx.assert_true("lor.message.accepted", code < 500,
                          "the message request answered without a server error")
    if code >= 500:
        world.ctx.fail("lor.message.fatal", "message answered %s" % code)


def _message_requests(world, name):
    """THE PRODUCT'S OWN ordered record of the messages this run accepted:
    job.Spec.actionRequests of type 'message', in the order they were POSTed
    (the handler appends one per POST and never removes it). This is the
    engine-independent ledger of 'arrived once, in order' -- unlike the mock's
    .engine.messages.jsonl, where a resumed prompt may legitimately fold in
    earlier text (antigravity never folds the text at all)."""
    spec = _found(world, name).get("spec") or {}
    return [r.get("prompt") or "" for r in (spec.get("actionRequests") or [])
            if (r.get("type") or "") == "message"]


def _wait_message(world, name, text):
    """Wait until the product's own message record carries `text` (the effect
    of a delivered message is the record, not a running worker status)."""
    return _wait(world, lambda: any(text in p for p in _message_requests(world, name)), 120.0)


def _mock_messages(world, name):
    """The full prompts the mock engine of this run recorded, in launch order
    (read from <workdir>/.engine.messages.jsonl by the run's pod fs). This is
    where the mock learned what the product delivered, content in full."""
    fs = world.ctx.env.pod_fs(_found(world, name))
    raw = ""
    for _ in range(20):
        try:
            raw = fs.read(".engine.messages.jsonl")
        except Exception:
            raw = ""
        if raw.strip():
            break
        if not _wait(world, lambda: fs.exists(".engine.messages.jsonl"), 2.0):
            break
    out = []
    for line in (raw or "").splitlines():
        if not line.strip():
            continue
        try:
            rec = json.loads(line)
        except ValueError:
            continue
        out.append(rec.get("prompt") or "")
    return out


def _procs_by_worktree(world, name, worktree: str):
    """The /proc entries (the job's agent server container) whose cwd sits in
    the run worktree: the engine (and its tool) process of this run. [] means
    none; None means the worktree/pod could not be resolved (proves nothing)."""
    if not worktree:
        return None
    pod, container = _job_pod(world, name)
    if not pod:
        return None
    out = world.ctx.env.cluster.exec_in_pod(
        pod, world.ctx.env.namespace,
        ["sh", "-c",
         'for p in /proc/[0-9]*/cwd; do readlink "$p" 2>&-; done; echo done'],
        container)
    return [l for l in (out or "").splitlines() if worktree in l]


def _worktree(world, name):
    """The absolute worktree path of the run (status.worker.worktree); None
    when the product has not bound the job yet, so a process check cannot
    read 'no process' -- that would prove nothing."""
    return (_worker(world, name).get("worktree")
            or (_status(world, name).get("worktree")))


def _job_extras(world, name):
    """The {model, effort, worktree} extras of the job-mode launches of THIS
    run in the mock invocation log (matched by the run's worktree, so another
    run's launches on the same agent pod cannot satisfy the proof), oldest
    first. Empty when the pod or the run's worktree is unknown (the proof
    then cannot pass)."""
    wt = _worktree(world, name)
    pod, container = _job_pod(world, name)
    if not pod or not wt:
        return []
    out = world.ctx.env.cluster.exec_in_pod(
        pod, world.ctx.env.namespace,
        ["sh", "-c",
         'tail -n 80 "$HOME/.kubeadp-mock/invocations.jsonl" 2>&-; echo done'],
        container)
    recs = []
    for line in (out or "").splitlines():
        if not line.strip():
            continue
        try:
            r = json.loads(line)
        except ValueError:
            continue
        if r.get("mode") == "job":
            # common.invocation_log (mocks/common.py) flattens extra into
            # the top-level JSON entry, so the job-launch fields (model,
            # effort, worktree) sit at the top of the record. Keep only the
            # launches of THIS run (matched by its worktree), so another run
            # on the same agent pod cannot satisfy the proof.
            if r.get("worktree") == wt:
                recs.append(r)
    return recs


def _make(world, engine, scenario, prompt, spec=None, wait_terminal=True):
    """One run of this case against the product; returns its job name."""
    job = world.ctx.env.create_job(world.ctx.case.case_id, engine, scenario, prompt,
                                   agent="mock-agent", spec=spec,
                                   wait_terminal=wait_terminal)
    return job["metadata"]["name"]


def _server_args(world):
    rest = world.ctx.env.rest
    return ["--server", rest.base, "--token", rest.token, "-n", world.ctx.env.namespace]


def _job_cli(world, name, expected):
    """The command line shows the job's answer: kubeadp-cli job result prints
    the same answer body the worker result holds."""
    world.ctx.prove_cli("job result",
                        ["job", "result", name] + _server_args(world),
                        expected, 0)


# --- 1. starts, answers and shows the answer alike ---------------------------
@c.scenario("life of a run: starts, answers and shows the answer in console, command line and REST alike",
            unproven="the answer shown in console is proven by the browser walk (tests/system/ui), cov-console's")
def life_answer_shown_alike(world, engine=None, run=None, **_):
    if run == "session":
        _session_answer_alike(world, engine)
        return
    ctx = world.ctx
    engine = _engine(world, engine)
    name = _make(world, engine, "j1_edit", "scenario:j1_edit write a plan")
    _wait(world, lambda: (_worker(world, name).get("status")) == "done", 240.0)
    result = _job_result(world, name)
    # REST: the answer in the job's worker result.
    ctx.assert_true("lor.answer.rest", bool(result), "the worker result holds the answer")
    # Command line: the same answer body.
    _job_cli(world, name, result)
    # Status: the same answer rides the REST GET of the job object.
    ctx.assert_true("lor.answer.status", result
                    in json.dumps(_found(world, name), ensure_ascii=False),
                    "the answer rides the job object")


# --- 2. stops on request and leaves no process ------------------------------
@c.scenario("life of a run: stops on request and leaves no process behind")
def life_stop_leaves_no_process(world, engine=None, run=None, **_):
    if run == "session":
        _session_stop_no_proc(world, engine)
        return
    ctx = world.ctx
    engine = _engine(world, engine)
    name = _make(world, engine, "j2_stall", "scenario:j2_stall hold", wait_terminal=False)
    _wait(world, lambda: (_worker(world, name).get("status")) == "running", 180.0)
    worktree = _worktree(world, name)
    # The process of this run is SEEN in /proc before the stop (by its worktree).
    ctx.assert_true("lor.stop.proc.before",
                    worktree and _procs_by_worktree(world, name, worktree),
                    "the run's process is in /proc before the stop")
    code, _ = ctx.env.rest.post_json(_job_path(world, name) + "/stop", {})
    ctx.assert_true("lor.stop.accepted", 200 <= code < 300, "stop accepted")
    _wait(world, lambda: (_worker(world, name).get("status")) in
          ("killed", "self-terminated", "failed", "done"), 180.0)
    # Afterwards it is gone; the pod is still there.
    ctx.assert_true("lor.stop.proc.after",
                    not (_procs_by_worktree(world, name, worktree) or []),
                    "no run process is left after the stop")
    pod, _ = _job_pod(world, name)
    ctx.assert_true("lor.stop.pod.stays", bool(pod), "the agent server pod is still there")


# --- 3. can be stopped while it starts --------------------------------------
@c.scenario("life of a run: can be stopped while it starts")
def life_stop_while_starting(world, engine=None, run=None, **_):
    if run == "session":
        _session_stop_while_starting(world, engine)
        return
    ctx = world.ctx
    engine = _engine(world, engine)
    clu = _clu(world)
    ns = ctx.env.namespace
    agent = "lor-sws-sc-%s" % engine[:2]
    clu.create_agent(agent, ns, {"engine": engine, "maxConcurrentJobs": 1})
    hold = None
    waitn = None
    try:
        # Hold the agent's single slot for sure: the first job runs (Running)
        # and its engine is launched; the second job therefore stays Queued /
        # not-running (the engine is not even started). That is a start that is
        # held for sure -- the 30s-not-running race cannot hide here.
        hold = _make(world, engine, "j4_busy", "scenario:j4_busy hold the slot",
                     spec={"agentRef": {"name": agent}}, wait_terminal=False)
        _wait(world, lambda: (_found(world, hold).get("status") or {}).get("phase")
              == "Running", 180.0)
        waitn = _make(world, engine, "j1_edit", "scenario:j1_edit queued behind the holder",
                      spec={"agentRef": {"name": agent}}, wait_terminal=False)
        _wait(world, lambda: (_found(world, waitn).get("status") or {}).get("phase")
              in ("Queued", "Pending"), 180.0)
        ctx.assert_true("lor.stopstart.before.notrunning",
                        (_worker(world, waitn).get("status") or "") not in ("running", "done"),
                        "the job was not running when it was stopped")
        code, _ = ctx.env.rest.post_json(_job_path(world, waitn) + "/stop", {})
        ctx.assert_true("lor.stopstart.accepted", 200 <= code < 300, "stop accepted")
        _wait(world, lambda: (_phase(world, waitn)) == "Completed", 180.0)
        ctx.assert_true("lor.stopstart.stopped",
                        _cond_named(world, waitn, "Stopped").get("status") == "True",
                        "the Stopped condition is set")
        ctx.assert_true("lor.stopstart.noresult", not _job_result(world, waitn),
                        "a stopped-while-starting job has no result")
    finally:
        for jn in (waitn, hold):
            if jn:
                clu.delete_kind("job", jn, ns)
        clu.delete_agent(agent, ns)


# --- 4. can be stopped twice without an error -------------------------------
@c.scenario("life of a run: can be stopped twice without an error")
def life_stop_twice(world, engine=None, run=None, **_):
    if run == "session":
        _session_stop_twice(world, engine)
        return
    ctx = world.ctx
    engine = _engine(world, engine)
    name = _make(world, engine, "j2_stall", "scenario:j2_stall hold", wait_terminal=False)
    _wait(world, lambda: (_worker(world, name).get("status")) == "running", 180.0)
    code1, _ = ctx.env.rest.post_json(_job_path(world, name) + "/stop", {})
    ctx.assert_true("lor.stop2.first", 200 <= code1 < 300, "the first stop answered 2xx")
    _wait(world, lambda: (_phase(world, name)) == "Completed"
          and (_worker(world, name).get("status") or "") not in ("", "running", "starting"), 180.0)
    def _snap(obj):
        data = dict(obj or {})
        meta = dict(data.get("metadata") or {})
        meta.pop("resourceVersion", None)
        meta.pop("managedFields", None)
        data["metadata"] = meta
        return json.dumps(data, sort_keys=True, ensure_ascii=False)

    after_first = _snap(_found(world, name))
    # The second call answers exactly what the handler (job_actions.go) says:
    # 400 {"error":"Job has ended","message":"Job phase is Completed"}.
    code2, body2 = ctx.env.rest.post_json(_job_path(world, name) + "/stop", {})
    body2 = body2 or {}
    ctx.assert_eq("lor.stop2.second.code", code2, 400)
    ctx.assert_eq("lor.stop2.second.error", body2.get("error"), "Job has ended")
    ctx.assert_eq("lor.stop2.second.message", body2.get("message"),
                  "Job phase is %s" % _phase(world, name))
    # The object is unchanged.
    after_second = _snap(_found(world, name))
    ctx.assert_eq("lor.stop2.object.unchanged", after_second, after_first)


# --- 5. takes a message while the model answers ------------------------------
@c.scenario("life of a run: takes a message while the model answers")
def life_message_while_model_answers(world, engine=None, run=None, **_):
    if run == "session":
        _session_message_while_answers(world, engine)
        return
    ctx = world.ctx
    engine = _engine(world, engine)
    name = _make(world, engine, "j4_busy", "scenario:j4_busy keep answering",
                 wait_terminal=False)
    _wait(world, lambda: (_worker(world, name).get("status")) == "running", 180.0)
    msg = "ping while you answer #5"
    _send_message(world, name, msg)
    # Wait for the effect (the message in the product's own record), not a
    # running status that is already true.
    ctx.assert_true("lor.msg.whileanswering", _wait_message(world, name, msg),
                    "the model received the message while it answered")


# --- 6. takes a message while a tool runs ------------------------------------
@c.scenario("life of a run: takes a message while a tool runs")
def life_message_while_tool_runs(world, engine=None, run=None, **_):
    if run == "session":
        _session_message_while_tool(world, engine)
        return
    ctx = world.ctx
    engine = _engine(world, engine)
    name = _make(world, engine, "j1_edit", "scenario:j1_edit write a plan then run a tool",
                 wait_terminal=False)
    _wait(world, lambda: (_worker(world, name).get("status")) == "running", 180.0)
    worktree = _worktree(world, name)
    # The tool is SEEN running first: a process whose cwd is the worktree.
    _wait(world, lambda: bool(_procs_by_worktree(world, name, worktree) or []), 60.0)
    ctx.assert_true("lor.msg.tool.running", bool(_procs_by_worktree(world, name, worktree) or []),
                    "the run's tool process is in /proc while it runs")
    msg = "ping while the tool runs #6"
    _send_message(world, name, msg)
    # Wait for the effect (the message in the product's own record).
    ctx.assert_true("lor.msg.whiletool", _wait_message(world, name, msg),
                    "the model received the message while a tool ran")


# --- 7. takes three messages in a row, in order, each once -------------------
@c.scenario("life of a run: takes three messages in a row, in their order, each once")
def life_three_messages_in_row(world, engine=None, run=None, **_):
    if run == "session":
        _session_three_messages(world, engine)
        return
    ctx = world.ctx
    engine = _engine(world, engine)
    msgs = ["first of three #7", "second of three #7", "third of three #7"]
    name = _make(world, engine, "j4_busy", "scenario:j4_busy keep answering",
                 wait_terminal=False)
    _wait(world, lambda: (_worker(world, name).get("status")) == "running", 180.0)
    for m in msgs:
        _send_message(world, name, m)
    # The PRODUCT'S OWN record is the honest one: the messages are queued and
    # delivered; a resumed prompt may legitimately fold earlier text and
    # antigravity never writes the text into the prompt, so count in the
    # product's own message record (each exactly once) and keep the mock's
    # folded text only as an order witness.
    _wait(world, lambda: all(any(x == m for x in _message_requests(world, name))
                             for m in msgs), 120.0)
    rec = _message_requests(world, name)
    for m in msgs:
        ctx.assert_eq("lor.msg3.%s.once" % m[0], sum(x == m for x in rec), 1,
                      "message %r arrived exactly once" % m)
    # Order: the product's own record appends in POST order.
    ctx.assert_eq("lor.msg3.order.product", rec[:3], msgs,
                  "the three messages arrived in their sent order")
    # Order witness in the mock's folded record: strictly increasing
    # (record index, position-within-prompt), not just record index, so a
    # first message in record 0 and two-folded-in-one-prompt still pass.
    folded = _mock_messages(world, name)
    positions = []
    for m in msgs:
        hits = [(i, prompt.find(m)) for i, prompt in enumerate(folded) if m in prompt]
        if hits:
            positions.append(hits[0])
    if positions:
        ctx.assert_true("lor.msg3.order.mock",
                        all((positions[k][0], positions[k][1]) <
                            (positions[k + 1][0], positions[k + 1][1])
                            for k in range(len(positions) - 1)),
                        "the messages appear in order in the engine record")


# --- 8. takes a message of 100 KB and one with umlauts, quotes, line breaks --
@c.scenario("life of a run: takes a message of 100 KB and one with umlauts, quotes and line breaks")
def life_message_large_and_unicode(world, engine=None, run=None, **_):
    if run == "session":
        _session_message_volume(world, engine)
        return
    ctx = world.ctx
    engine = _engine(world, engine)
    big = "z" * 1024 * 100
    unicode_msg = "grüße \"quotes\" äöü und\nline\nbreaks #8"
    name = _make(world, engine, "j4_busy", "scenario:j4_busy keep answering",
                 wait_terminal=False)
    _wait(world, lambda: (_worker(world, name).get("status")) == "running", 180.0)
    _send_message(world, name, big)
    _send_message(world, name, unicode_msg)
    # Wait for the effect (the message in the product's own record).
    ctx.assert_true("lor.msg.big.full", _wait_message(world, name, big),
                    "the 100 KB message arrived in full")
    ctx.assert_true("lor.msg.unicode.full", _wait_message(world, name, unicode_msg),
                    "the umlaut/quotes/linebreak message arrived in full")


# --- 9/10/11. reports the reason (refused key / unknown model / quota) -------
def _reason_line(world, engine, scenario, spec, worker, reason, cause):
    ctx = world.ctx
    name = _make(world, engine, scenario, "scenario:%s run it" % scenario, spec=spec)
    _wait(world, lambda: (_phase(world, name)) == "Completed", 240.0)
    # worker status
    ctx.assert_eq("lor.reason.worker", _worker(world, name).get("status"), worker)
    # Succeeded=False with its documented reason
    succ, why = _succeeded(world, name)
    ctx.assert_eq("lor.reason.succeeded", succ, "False")
    ctx.assert_eq("lor.reason.reason", why, reason)
    # status.worker.reason contains the text of the mock
    ctx.assert_true("lor.reason.cause",
                    cause.lower() in (_worker(world, name).get("reason") or "").lower(),
                    "the worker reason names %r" % cause)
    return name


@c.scenario("life of a run: reports the reason when the model refuses the key")
def life_reason_refused_key(world, engine=None, run=None, **_):
    if run == "session":
        _session_reason(world, engine, "f_401",
                        "provider error (status 401", "rk")
        return
    _reason_line(world, _engine(world, engine), "f_401", None,
                 "failed", "Failed", "invalid API key")


@c.scenario("life of a run: reports the reason when the model is unknown")
def life_reason_unknown_model(world, engine=None, run=None, **_):
    if run == "session":
        _session_reason(world, engine, "f_unknown_model",
                        "provider error (status 404", "rm")
        return
    _reason_line(world, _engine(world, engine), "f_unknown_model",
                 {"model": "mock-model-zzz"},
                 "failed", "Failed", "mock-model-zzz")


@c.scenario("life of a run: reports the reason when the quota is used up")
def life_reason_quota(world, engine=None, run=None, **_):
    if run == "session":
        _session_reason(world, engine, "f_429",
                        "usage limit reached", "rq")
        return
    _reason_line(world, _engine(world, engine), "f_429", None,
                 "quota-exhausted", "QuotaExhausted", "Too Many Requests")


# --- 12. uses exactly the model that its spec names --------------------------
@c.scenario("life of a run: uses exactly the model that its spec names")
def life_uses_model(world, engine=None, run=None, **_):
    if run == "session":
        _session_uses_model(world, engine)
        return
    ctx = world.ctx
    engine = _engine(world, engine)
    # two different values one after the other, so a constant does not pass
    a = _make(world, engine, "j1_edit", "scenario:j1_edit one",
              spec={"model": "mock-model-a"})
    _wait(world, lambda: _worker(world, a).get("status") == "done", 240.0)
    b = _make(world, engine, "j1_edit", "scenario:j1_edit two",
              spec={"model": "mock-model-b"})
    _wait(world, lambda: _worker(world, b).get("status") == "done", 240.0)
    models_a = [e.get("model") or "" for e in _job_extras(world, a)]
    models_b = [e.get("model") or "" for e in _job_extras(world, b)]
    ctx.assert_true("lor.model.a", "mock-model-a" in models_a,
                    "the engine received the spec's first model")
    ctx.assert_true("lor.model.b", "mock-model-b" in models_b,
                    "the engine received the spec's second model")
    # the two distinct values followed one another
    ctx.assert_true("lor.model.distinct", len(set(models_a + models_b)) >= 2,
                    "the engine received two different models")


# --- 13. uses the effort that its spec names ---------------------------------
@c.scenario("life of a run: uses the effort that its spec names")
def life_uses_effort(world, engine=None, run=None, **_):
    if run == "session":
        raise c.NotClaimed(
            "the session spec names no effort (AgentSessionSpec has no effort"
            " field, the docs name the model only) - the engine receives"
            " none, the line stays the job side's")
    ctx = world.ctx
    engine = _engine(world, engine)
    name = _make(world, engine, "j1_edit", "scenario:j1_edit with effort",
                 spec={"effort": "high"})
    _wait(world, lambda: _worker(world, name).get("status") == "done", 240.0)
    extras = _job_extras(world, name)
    efforts = [e.get("effort") for e in extras]
    ctx.assert_true("lor.effort.high", "high" in efforts,
                    "the engine received the spec's effort")


# --- 14. writes no secret into log, event, status or export ------------------
@c.scenario("life of a run: writes no secret into log, event, status or export")
def life_no_secret(world, engine=None, run=None, **_):
    if run == "session":
        _session_no_secret(world, engine)
        return
    ctx = world.ctx
    engine = _engine(world, engine)
    clu = _clu(world)
    ns = ctx.env.namespace
    secret = "lor-secret-%s" % engine
    val = "gahB8m-%s-7Qp" % engine  # random-ish; a real random per engine
    clu.apply({
        "apiVersion": "v1", "kind": "Secret",
        "metadata": {"name": secret, "namespace": ns},
        "stringData": {"token": val}})
    try:
        name = _make(world, engine, "lor_env_echo", "scenario:lor_env_echo",
                     spec={"credentials": [
                         {"name": "lorcred",
                          "secretRef": {"name": secret, "key": "token"},
                          "env": "LOR_SECRET"}]})
        _wait(world, lambda: _worker(world, name).get("status") == "done", 240.0)
        # The value arrived in the environment of the run and the mock
        # recorded it (the run writes it to a private file outside the
        # exportable worktree, then the case reads it back from the pod).
        pod, container = _job_pod(world, name)
        ctx.assert_true("lor.secret.pod", bool(pod), "the run's agent pod is known")
        probe = ""
        if pod:
            probe = clu.exec_in_pod(pod, ns,
                                    ["sh", "-c",
                                     'cat "$HOME/.kubeadp-mock/lor-env.txt" 2>&-; echo done'],
                                    container)
        ctx.assert_true("lor.secret.arrived", val in (probe or ""),
                        "the secret value reached the run's environment")
        # ... and none of the product's surfaces carry it.
        log = ctx.env.rest.get_text(_job_path(world, name) + "/job-log")
        for surface, hay in (
                ("joblog", (log or "") if isinstance(log, str) else json.dumps(log)),
                ("events", "\n".join(clu.events_for("job", name, ns) or [])),
                ("object", json.dumps(_found(world, name), ensure_ascii=False)),
                ("export", (ctx.env.rest.get_text(_job_path(world, name) + "/export")
                            or "") if callable(getattr(ctx.env.rest, "get_text", None)) else "")):
            ctx.assert_not_in("lor.secret.no.%s" % surface, val, hay)
    finally:
        clu.delete_kind("Secret", secret, ns)


# --- session variants -----------------------------------------------------------
#
# The session run of a life-of-a-run line. The engine lives on the Agent
# (never on the session), so the session variant provisions one agent per
# engine and sweeps it with the session. The observable is the session's own
# workdir on the agent volume: a message that carries 'RUN: <cmd>' makes the
# mock engine run the command inside its turn (mocks/scenarios.py run:), so a
# marker file in the workdir names what was delivered and in which order --
# read back from the pod, never from the status of the request that drove it.


def _sess_up(world, agent, name):
    """Create, start and wait for the session of the just-provisioned agent."""
    _make_session(world, name, agent)
    _start_session(world, name)
    _wait_running(world, name)


def _sess_wd(world, name):
    return ((_obj_named(world, name).get("status") or {}).get("workDir")) or ""


def _sess_send(world, name, text):
    return world.ctx.env.rest.post_json(
        _session_url(world, name) + "/message", {"text": text})


def _sess_stop(world, name):
    return world.ctx.env.rest.post_json(_session_url(world, name) + "/stop", {})


def _sess_cat(world, agent, path):
    return _exec_in(world, agent,
                    ["sh", "-c", "cat %s 2>&-" % shlex.quote(path)]).strip()


def _sess_turn(world, agent, path, marker, timeout=120.0):
    """One turn is over when its marker stands in the workdir file (the mock
    runs the command inside the turn); the marker is asserted present once
    the wait is over."""
    _wait(world, lambda: marker in _sess_cat(world, agent, path), timeout)
    world.ctx.assert_in("lor.session.turn.%s" % marker, marker,
                        _sess_cat(world, agent, path),
                        "the turn's marker landed in the workdir")


def _sess_cmdline(world, agent, quoted_needle) -> bool:
    """A process of the agent server container whose command line carries the
    needle. The needle is assembled inside the shell (slee"p 15"), so the
    reader's own sh -c command line can never match it."""
    out = _exec_in(world, agent, ["sh", "-c",
        'nd=%s; for f in /proc/[0-9]*/cmdline; do '
        'if [ -r "$f" ]; then c=$(tr "\\0" " " < "$f" 2>&-) || continue; '
        'case "$c" in *"$nd"*) echo hit;; esac; fi; done; exit 0' % quoted_needle])
    return "hit" in (out or "")


def _cli_attach_lines(world, name, needle, limit_s=90.0):
    """kubeadp-cli session attach prints the session's terminal stream; the
    stdin pipe is held open so the attach stays alive until the needle is
    seen, then stdin is closed and the attach ends."""
    rest = world.ctx.env.rest
    proc = subprocess.Popen(
        [os.environ.get("KUBEADP_CLI", "kubeadp-cli"), "session", "attach",
         name, "--server", rest.base, "--token", rest.token,
         "-n", world.ctx.env.namespace],
        stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
    lines = []

    def _read_out():
        for raw in proc.stdout:
            lines.append(raw.decode("utf-8", "replace"))
            if needle in lines[-1]:
                break

    th = threading.Thread(target=_read_out, daemon=True)
    th.start()
    th.join(limit_s)
    proc.stdin.close()
    try:
        proc.wait(timeout=30.0)
    except subprocess.TimeoutExpired:
        proc.kill()
        proc.wait(timeout=10.0)
    return lines


def _sess_models_seen(world, agent) -> list:
    """The models of this agent's session launches, oldest first: opencode
    reports the model in the invocation extra, the other engines take
    --model on the launch argv."""
    pod, container = _pod_of(world, agent)
    out = world.ctx.env.cluster.exec_in_pod(
        pod, world.ctx.env.namespace,
        ["sh", "-c",
         'tail -n 80 "$HOME/.kubeadp-mock/invocations.jsonl" 2>&-'], container)
    models = []
    for line in (out or "").splitlines():
        try:
            rec = json.loads(line)
        except ValueError:
            continue
        if rec.get("mode") not in ("session", "serve"):
            continue
        model = (rec.get("extra") or {}).get("model") or ""
        if not model:
            argv = rec.get("argv") or []
            if "--model" in argv:
                model = argv[argv.index("--model") + 1]
        if model:
            models.append(model)
    return models


def _term_ws_ready(world, name, mode="rw", timeout_s=120.0):
    """A terminal websocket whose handshake is retried while the daemon
    answers its documented, retryable 503 (a server-backed engine that is
    still warming up); any other refused handshake is raised at once."""
    from ws import WsError
    deadline = time.monotonic() + timeout_s
    while True:
        try:
            return _term_ws(world, name, mode=mode)
        except WsError as e:
            if "503" not in str(e) or time.monotonic() >= deadline:
                raise
            time.sleep(2.0)


def _session_answer_alike(world, engine):
    """The session run of the answer line: the same turn's answer reaches the
    console (the terminal websocket the console tab reads), the command line
    (kubeadp-cli session attach, the same stream) and the REST log (the turn
    is recorded), and the turn's work lands in the workdir."""
    ctx = world.ctx
    agent = _scen_agent(world, engine, "aa")
    name = "%s-alike" % agent
    try:
        _sess_up(world, agent, name)
        marker = "alike-%s" % tag()
        term = _term_ws_ready(world, name, mode="rw")
        try:
            _ws_read(term, 4.0)  # the engine's start screen, drained
            _sess_send(world, name, "RUN: echo %s > alike.txt" % marker)
            text = ""
            deadline = time.monotonic() + 90.0
            while "m0:" not in text and time.monotonic() < deadline:
                for op, payload in _ws_read(term, 3.0):
                    if op == 0x2:
                        text += payload.decode("utf-8", "replace")
            ctx.assert_in("lor.alike.console", "m0:", text,
                          "the answer arrived on the console stream")
            lines = _cli_attach_lines(world, name, "m0:")
            ctx.assert_true("lor.alike.cli",
                            any("m0:" in l for l in lines),
                            "the command line shows the same answer")
        finally:
            term.close()
        ctx.assert_in("lor.alike.rest", "turn_finished",
                      _log_events(_session_log(world, name)),
                      "the REST log records the turn")
        wd = _sess_wd(world, name)
        ctx.assert_eq("lor.alike.effect",
                      _wait(world, lambda: marker in _sess_cat(
                          world, agent, "%s/alike.txt" % wd), 120.0),
                      True, "the turn's command ran in the workdir")
    finally:
        _scen_sweep(world, agent, name)


def _session_stop_no_proc(world, engine):
    """The session run of the stop line: the engine process is in /proc while
    the session runs, the stop is accepted, the phase ends Stopped, the
    daemon holds the session paused and no process is left."""
    ctx = world.ctx
    agent = _scen_agent(world, engine, "an")
    name = "%s-stop" % agent
    try:
        _sess_up(world, agent, name)
        ctx.assert_true("lor.stop.proc.before",
                        bool(_procs_named(world, agent, name)),
                        "the engine process is in /proc before the stop")
        code, _b = _sess_stop(world, name)
        ctx.assert_true("lor.stop.accepted", 200 <= code < 300, "stop accepted")
        ctx.assert_eq("lor.stop.stopped",
                      _wait(world, lambda: _phase_of(world, name) == "Stopped", 120.0),
                      True, "the phase ends Stopped")
        ctx.assert_eq("lor.stop.paused",
                      _wait(world, lambda: _daemon_named(world, agent, name).get("paused") is True, 60.0),
                      True, "the daemon holds the session paused")
        ctx.assert_eq("lor.stop.noproc",
                      _wait(world, lambda: not _procs_named(world, agent, name), 60.0),
                      True, "no engine process is left")
    finally:
        _scen_sweep(world, agent, name)


def _session_reason(world, engine, scen, label, tag3):
    """The session run of a reason line: the mock engine takes the scenario,
    answers with the provider error and ends itself; after the crash the
    session reports the classified reason in its log and in the daemon's
    last-exit record (the worker-style reason text of the job side)."""
    ctx = world.ctx
    agent = _scen_agent(world, engine, tag3)
    name = "%s-%s" % (agent, scen.replace("_", ""))
    try:
        _make_session(world, name, agent,
                      spec={"maxCrashes": 1, "crashWindowSecs": 120})
        _start_session(world, name)
        _wait_running(world, name)
        _sess_send(world, name, "scenario:%s run it" % scen)
        ctx.assert_eq("lor.reason.phase",
                      _wait(world, lambda: _phase_of(world, name) == "Failed", 240.0),
                      True, "the session phase ends Failed")
        ctx.assert_in("lor.reason.log", label, _session_log(world, name),
                      "the session log names the reason")
        daemon = json.dumps(_daemon_named(world, agent, name), ensure_ascii=False)
        ctx.assert_in("lor.reason.exit", label, daemon,
                      "the daemon's last-exit record names the reason")
    finally:
        _scen_sweep(world, agent, name)


def _session_uses_model(world, engine):
    """The session run of the model line: the engine launches with the spec's
    model, and a changed spec.model relaunches it with the new one (two
    distinct values, in their order)."""
    ctx = world.ctx
    agent = _scen_agent(world, engine, "um")
    name = "%s-model" % agent
    try:
        _make_session(world, name, agent, spec={"model": "mock-model-a"})
        _start_session(world, name)
        _wait_running(world, name)
        ctx.assert_eq("lor.model.a",
                      _wait(world, lambda: "mock-model-a" in _sess_models_seen(world, agent), 120.0),
                      True, "the engine launched with the spec's model")
        _patch_spec(world, name, {"model": "mock-model-b"})
        _wait_running(world, name)
        ctx.assert_eq("lor.model.b",
                      _wait(world, lambda: "mock-model-b" in _sess_models_seen(world, agent), 180.0),
                      True, "the engine relaunched with the new model")
        models = _sess_models_seen(world, agent)
        ctx.assert_true("lor.model.distinct",
                        "mock-model-a" in models and "mock-model-b" in models
                        and models.index("mock-model-a") < models.index("mock-model-b"),
                        "the two distinct models followed one another")
    finally:
        _scen_sweep(world, agent, name)


def _session_no_secret(world, engine):
    """The session run of the secret line: the spec's credential reaches the
    engine's environment (the mock records it to a file outside the
    exportable workdir) and none of the session's surfaces carry the value."""
    ctx = world.ctx
    clu = world.ctx.env.cluster
    ns = world.ctx.env.namespace
    secret = "lor-ss-%s" % engine
    val = "gahB8m-%s-7Qp" % engine
    clu.apply({
        "apiVersion": "v1", "kind": "Secret",
        "metadata": {"name": secret, "namespace": ns},
        "stringData": {"token": val}})
    agent = _scen_agent(world, engine, "sn")
    name = "%s-sec" % agent
    try:
        _make_session(world, name, agent, spec={"credentials": [
            {"name": "lorcred", "secretRef": {"name": secret, "key": "token"},
             "env": "LOR_SECRET"}]})
        _start_session(world, name)
        _wait_running(world, name)
        _sess_send(world, name,
                   'RUN: echo "$LOR_SECRET" > "$HOME/.kubeadp-mock/lor-env.txt"')
        pod, container = _pod_of(world, agent)
        arrived = _wait(world, lambda: val in clu.exec_in_pod(
            pod, ns, ["sh", "-c",
                      'cat "$HOME/.kubeadp-mock/lor-env.txt" 2>&-; echo done'],
            container) or "", 120.0)
        ctx.assert_eq("lor.secret.arrived", arrived, True,
                      "the secret value reached the engine's environment")
        log = _session_log(world, name)
        events = "\n".join(clu.events_for("agentsession", name, ns) or [])
        ctx.assert_not_in("lor.secret.no.log", val, log)
        ctx.assert_not_in("lor.secret.no.events", val, events)
        ctx.assert_not_in("lor.secret.no.object", val,
                          json.dumps(_obj_named(world, name), ensure_ascii=False))
    finally:
        _scen_sweep(world, agent, name)
        clu.delete_kind("Secret", secret, ns, wait=False)


def _session_stop_while_starting(world, engine):
    """Stopped while it starts: the stop lands before the session ever ran,
    the phase ends Stopped, no engine process appears, and the stopped
    session takes no message."""
    ctx = world.ctx
    agent = _scen_agent(world, engine, "s20")
    name = "%s-s20" % agent
    try:
        _make_session(world, name, agent)
        _start_session(world, name)
        # The state before the stop is read and is not running: the phase is
        # not Running yet (queued / pending).
        ctx.assert_eq("lor.sstopstart.before.notrunning",
                      _wait(world, lambda: _phase_of(world, name) != "Running", 30.0),
                      True, "the session was not Running when it was stopped")
        code, b = _sess_stop(world, name)
        ctx.assert_eq("lor.sstopstart.accepted", 200 <= code < 300, True,
                      "the stop of the starting session answered 2xx (code=%s body=%r)" % (code, b))
        ctx.assert_eq("lor.sstopstart.stopped",
                      _wait(world, lambda: _phase_of(world, name) == "Stopped", 120.0),
                      True, "the session ends Stopped, never Running")
        ctx.assert_eq("lor.sstopstart.noproc",
                      _wait(world, lambda: _procs_named(world, agent, name) == [], 60.0),
                      True, "no engine process is left")
        mcode, mbody = _sess_send(world, name, "RUN: echo late")
        mbody = mbody or {}
        ctx.assert_eq("lor.sstopstart.message-refused", mcode, 409)
        ctx.assert_in("lor.sstopstart.message-refusal", "not_running",
                      json.dumps(mbody),
                      "the stopped session takes no message")
    finally:
        _scen_sweep(world, agent, name)


def _session_stop_twice(world, engine):
    """The second stop of a stopped session answers 2xx again (the stop is
    the spec's suspended flag plus the daemon stop, both idempotent), the
    object is unchanged by it, and the session stays stopped for real."""
    ctx = world.ctx
    agent = _scen_agent(world, engine, "s21")
    name = "%s-s21" % agent
    try:
        _sess_up(world, agent, name)
        code1, _b1 = _sess_stop(world, name)
        ctx.assert_eq("lor.sstop2.first", 200 <= code1 < 300, True,
                      "the first stop answered 2xx")
        ctx.assert_eq("lor.sstop2.stopped",
                      _wait(world, lambda: _phase_of(world, name) == "Stopped", 120.0),
                      True, "the session ends Stopped")
        ctx.assert_eq("lor.sstop2.paused",
                      _wait(world, lambda: _daemon_named(
                          world, agent, name).get("paused") is True, 60.0),
                      True, "the daemon holds the session paused")
        ctx.assert_eq("lor.sstop2.noproc",
                      _wait(world, lambda: _procs_named(world, agent, name) == [], 60.0),
                      True, "no engine process is left")

        def _snap(obj):
            data = dict(obj or {})
            meta = dict(data.get("metadata") or {})
            meta.pop("resourceVersion", None)
            meta.pop("managedFields", None)
            data["metadata"] = meta
            return json.dumps(data, sort_keys=True, ensure_ascii=False)

        after_first = _snap(_obj_named(world, name))
        code2, _b2 = _sess_stop(world, name)
        ctx.assert_eq("lor.sstop2.second", 200 <= code2 < 300, True,
                      "the second stop answered 2xx again")
        after_second = _snap(_obj_named(world, name))
        ctx.assert_eq("lor.sstop2.object.unchanged", after_second, after_first)
        mcode, mbody = _sess_send(world, name, "RUN: echo late")
        mbody = mbody or {}
        ctx.assert_eq("lor.sstop2.message-refused", mcode, 409)
        ctx.assert_in("lor.sstop2.message-refusal", "not_running",
                      json.dumps(mbody),
                      "the stopped session still takes no message")
    finally:
        _scen_sweep(world, agent, name)


def _session_message_while_answers(world, engine):
    """The message lands while the first turn still runs: the daemon queues
    it and the engine answers it after the running turn, in order, each
    once."""
    ctx = world.ctx
    agent = _scen_agent(world, engine, "s22")
    name = "%s-s22" % agent
    try:
        _sess_up(world, agent, name)
        path = "%s/conv.txt" % _sess_wd(world, name)
        code1, _b = _sess_send(world, name,
                               "RUN: sleep 15 && echo c1 >> %s" % path)
        ctx.assert_eq("lor.smsg.first.taken", 200 <= code1 < 300, True,
                      "the first message is taken")
        # Before-value, read before the act: the first turn is in flight --
        # its command runs and its marker has not landed yet.
        ctx.assert_eq("lor.smsg.inflight",
                      _wait(world, lambda: _sess_cmdline(world, agent, 'slee"p 15"'), 30.0),
                      True, "the first turn is running")
        code2, _b = _sess_send(world, name, "RUN: echo c2 >> %s" % path)
        ctx.assert_eq("lor.smsg.second.taken", 200 <= code2 < 300, True,
                      "the message is taken while the model answers")
        _sess_turn(world, agent, path, "c1")
        _sess_turn(world, agent, path, "c2")
        out = _sess_cat(world, agent, path)
        ctx.assert_eq("lor.smsg.each.once.c1", out.count("c1"), 1)
        ctx.assert_eq("lor.smsg.each.once.c2", out.count("c2"), 1)
        ctx.assert_eq("lor.smsg.order", out.index("c1") < out.index("c2"), True,
                      "the queued message is answered after the running turn")
    finally:
        _scen_sweep(world, agent, name)


def _session_message_while_tool(world, engine):
    """The message lands while the turn's tool runs: the tool process is
    seen in /proc, the message is taken during it, and it is answered after
    the tool's turn, in order."""
    ctx = world.ctx
    agent = _scen_agent(world, engine, "s23")
    name = "%s-s23" % agent
    try:
        _sess_up(world, agent, name)
        path = "%s/tool.txt" % _sess_wd(world, name)
        code1, _b = _sess_send(world, name,
                               "RUN: sleep 20 && echo t1 >> %s" % path)
        ctx.assert_eq("lor.stool.first.taken", 200 <= code1 < 300, True,
                      "the first message is taken")
        # Before-value: the tool process of the first turn is in /proc.
        ctx.assert_eq("lor.stool.running",
                      _wait(world, lambda: _sess_cmdline(world, agent, 'slee"p 20"'), 30.0),
                      True, "the tool process of the turn is in /proc")
        code2, _b = _sess_send(world, name, "RUN: echo t2 >> %s" % path)
        ctx.assert_eq("lor.stool.second.taken", 200 <= code2 < 300, True,
                      "the message is taken while the tool runs")
        _sess_turn(world, agent, path, "t1", 180.0)
        _sess_turn(world, agent, path, "t2")
        out = _sess_cat(world, agent, path)
        ctx.assert_eq("lor.stool.each.once.t1", out.count("t1"), 1)
        ctx.assert_eq("lor.stool.each.once.t2", out.count("t2"), 1)
        ctx.assert_eq("lor.stool.order", out.index("t1") < out.index("t2"), True,
                      "the message waited for the tool's turn to end")
    finally:
        _scen_sweep(world, agent, name)


def _session_three_messages(world, engine):
    """Three messages sent in a row land in their order, each exactly once:
    the workdir file the three RUN commands append to reads m1, m2, m3."""
    ctx = world.ctx
    agent = _scen_agent(world, engine, "s24")
    name = "%s-s24" % agent
    try:
        _sess_up(world, agent, name)
        path = "%s/order.txt" % _sess_wd(world, name)
        for i in (1, 2, 3):
            code, b = _sess_send(world, name, "RUN: echo m%d >> %s" % (i, path))
            ctx.assert_eq("lor.smsg3.%d.taken" % i, 200 <= code < 300, True,
                          "message %d is taken (code=%s body=%r)" % (i, code, b))
        _sess_turn(world, agent, path, "m3", 240.0)
        out = _sess_cat(world, agent, path)
        ctx.assert_eq("lor.smsg3.file", out, "m1\nm2\nm3",
                      "the three messages were delivered in their order, "
                      "each exactly once")
    finally:
        _scen_sweep(world, agent, name)


def _session_message_volume(world, engine):
    """A message with umlauts, quotes and line breaks arrives in full; a
    100 KB message is refused with a clean client error that names the size,
    and the session goes on answering afterwards."""
    ctx = world.ctx
    agent = _scen_agent(world, engine, "s25")
    name = "%s-s25" % agent
    try:
        _sess_up(world, agent, name)
        wd = _sess_wd(world, name)
        # Umlauts and quotes, one line, byte-exact through the daemon, the
        # engine's stdin and the shell into the workdir file.
        upath = "%s/u.txt" % wd
        code, _b = _sess_send(world, name,
                              "RUN: echo grüße-'\"q\"'-äöü > %s" % upath)
        ctx.assert_eq("lor.suni.taken", 200 <= code < 300, True,
                      "the umlauts message is taken")
        _wait(world, lambda: "grüße" in _sess_cat(world, agent, upath), 120.0)
        ctx.assert_in("lor.suni.full", 'grüße-"q"-äöü',
                      _sess_cat(world, agent, upath),
                      "the umlauts and quotes arrived in full")
        # Line breaks: one message of two lines becomes two turns in order.
        npath = "%s/nl.txt" % wd
        code, _b = _sess_send(world, name,
                              "RUN: echo one > %s\nRUN: echo two >> %s" % (npath, npath))
        ctx.assert_eq("lor.snl.taken", 200 <= code < 300, True,
                      "the message with the line break is taken")
        _wait(world, lambda: "two" in _sess_cat(world, agent, npath), 120.0)
        ctx.assert_eq("lor.snl.full", _sess_cat(world, agent, npath), "one\ntwo",
                      "the line break of the message kept its lines in order")
        # 100 KB: the daemon refuses the text with a clean client error that
        # names the size (MESSAGE_MAX_BYTES, server/sessions.rs), and the
        # session goes on answering afterwards.
        code, body = _sess_send(world, name, "z" * 1024 * 100)
        body = body or {}
        ctx.assert_eq("lor.sbig.refused", code, 413)
        ctx.assert_in("lor.sbig.named", "too_large", json.dumps(body),
                      "the refusal names the size")
        fpath = "%s/after.txt" % wd
        code, _b = _sess_send(world, name, "RUN: echo after > %s" % fpath)
        ctx.assert_eq("lor.sbig.after.taken", 200 <= code < 300, True,
                      "the session still takes a message after the refusal")
        _sess_turn(world, agent, fpath, "after")
    finally:
        _scen_sweep(world, agent, name)
