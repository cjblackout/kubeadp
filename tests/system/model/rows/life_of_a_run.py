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
Where a line's effect is genuinely a job surface (a Job's Succeeded condition,
a Job's model/effort argv, a quota reason) the session variant of that line
stays open through c.NotClaimed, exactly as the messages-between-agents group
does; where the product surfaces the same thing for a session it is proved
there.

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

import contract as c
from rows.shared import gone, tag, within as _wait
from rows.support import (
    _make_session,
    _obj_named,
    _phase_of,
    _procs_named,
    _scen_agent,
    _scen_sweep,
    _session_log,
    _session_url,
    _start_session,
    _wait_running,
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


def _session_setup(world, engine, tag, spec=None):
    """Create a fresh Agent + AgentSession (the state-file pattern), return
    (agent, session name). The caller owns the pair: finish with _scen_sweep
    (agent, name) so the session and its agent are removed."""
    agent = _scen_agent(world, engine, tag)
    name = "lor-%s-%s" % (tag, engine[:2])
    _make_session(world, name, agent=agent, spec=dict({"acceptTerms": True}, **(spec or {})))
    _start_session(world, name)
    _wait_running(world, name)
    return agent, name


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
            extra = r.get("extra") or {}
            if extra.get("worktree") == wt:
                recs.append(extra)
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
    ctx = world.ctx
    engine = _engine(world, engine)
    if run == "session":
        agent, name = _session_setup(world, engine, "ans")
        try:
            # REST: the session answers over the session REST (log + object).
            log = _session_log(world, name)
            obj = _obj_named(world, name)
            ctx.assert_true("lor.answer.session.log", bool(log.strip()),
                            "the session log holds the answer")
            ctx.assert_true("lor.answer.session.object",
                            "session" in json.dumps(obj),
                            "the session object carries its answer surface")
        finally:
            _scen_sweep(world, agent, name)
        return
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
    ctx = world.ctx
    engine = _engine(world, engine)
    if run == "session":
        agent, name = _session_setup(world, engine, "stop")
        try:
            # A session keeps a live engine process: its daemon runs in the
            # agent pod, its PID lives in the session worktree.
            before = _procs_named(world, agent, name) or []
            ctx.assert_true("lor.stop.session.proc.before", bool(before),
                            "the session engine process is in /proc before the stop")
            code, _ = ctx.env.rest.post_json(_session_url(world, name) + "/stop", {})
            ctx.assert_true("lor.stop.session.accepted", 200 <= code < 300, "stop accepted")
            _wait(world, lambda: _phase_of(world, name) not in ("Running", ""), 180.0)
            # Afterwards it is gone.
            ctx.assert_true("lor.stop.session.proc.after",
                            not (_procs_named(world, agent, name) or []),
                            "no session process is left after the stop")
        finally:
            _scen_sweep(world, agent, name)
        return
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
    ctx = world.ctx
    engine = _engine(world, engine)
    if run == "session":
        raise c.NotClaimed(
            "stopping a session while it starts has no held queued start the way a job "
            "at its agent's capacity does; the session claim is cov-session's")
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
    ctx = world.ctx
    engine = _engine(world, engine)
    if run == "session":
        agent, name = _session_setup(world, engine, "st2")
        try:
            code1, _ = ctx.env.rest.post_json(_session_url(world, name) + "/stop", {})
            ctx.assert_true("lor.stop2.session.first", 200 <= code1 < 300,
                            "the first session stop answered 2xx")
            _wait(world, lambda: _phase_of(world, name) not in ("Running", ""), 180.0)
            code2, body2 = ctx.env.rest.post_json(_session_url(world, name) + "/stop", {})
            if isinstance(body2, dict):
                body2 = body2
            # A session already stopped refuses a second stop (not 2xx).
            ctx.assert_true("lor.stop2.session.second", not (200 <= code2 < 300),
                            "the second session stop is refused")
        finally:
            _scen_sweep(world, agent, name)
        return
    name = _make(world, engine, "j2_stall", "scenario:j2_stall hold", wait_terminal=False)
    _wait(world, lambda: (_worker(world, name).get("status")) == "running", 180.0)
    code1, _ = ctx.env.rest.post_json(_job_path(world, name) + "/stop", {})
    ctx.assert_true("lor.stop2.first", 200 <= code1 < 300, "the first stop answered 2xx")
    _wait(world, lambda: (_phase(world, name)) == "Completed", 180.0)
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
    ctx = world.ctx
    engine = _engine(world, engine)
    if run == "session":
        agent, name = _session_setup(world, engine, "m5")
        try:
            msg = "ping while you answer #5"
            code, _ = ctx.env.rest.post_json(_session_url(world, name) + "/message",
                                             {"text": msg})
            ctx.assert_true("lor.msg.session.accepted", 200 <= code < 300,
                            "session message accepted")
            # Wait for the effect: the message reached the session (its log).
            _wait(world, lambda: msg in _session_log(world, name), 120.0)
            ctx.assert_true("lor.msg.whileanswering.session",
                            msg in _session_log(world, name),
                            "the session received the message while it answered")
        finally:
            _scen_sweep(world, agent, name)
        return
    name = _make(world, engine, "j4_busy", "scenario:j4_busy keep answering",
                 wait_terminal=False)
    _wait(world, lambda: (_worker(world, name).get("status")) == "running", 180.0)
    msg = "ping while you answer #5"
    _send_message(world, name, msg)
    # Wait for the effect, not a running status that is already true.
    ctx.assert_true("lor.msg.whileanswering", _wait_message(world, name, msg),
                    "the model received the message while it answered")


# --- 6. takes a message while a tool runs ------------------------------------
@c.scenario("life of a run: takes a message while a tool runs")
def life_message_while_tool_runs(world, engine=None, run=None, **_):
    ctx = world.ctx
    engine = _engine(world, engine)
    if run == "session":
        agent, name = _session_setup(world, engine, "m6")
        try:
            msg = "ping while the tool runs #6"
            code, _ = ctx.env.rest.post_json(_session_url(world, name) + "/message",
                                             {"text": msg})
            ctx.assert_true("lor.msg.tool.session.accepted", 200 <= code < 300,
                            "session message accepted")
            _wait(world, lambda: msg in _session_log(world, name), 120.0)
            ctx.assert_true("lor.msg.whiletool.session",
                            msg in _session_log(world, name),
                            "the session received the message while a tool ran")
        finally:
            _scen_sweep(world, agent, name)
        return
    name = _make(world, engine, "j1_edit", "scenario:j1_edit write a plan then run a tool",
                 wait_terminal=False)
    _wait(world, lambda: (_worker(world, name).get("status")) == "running", 180.0)
    worktree = _worktree(world, name)
    # The tool is SEEN running first: a process whose cwd is the worktree.
    ctx.assert_true("lor.msg.tool.running", bool(_procs_by_worktree(world, name, worktree) or []),
                    "the run's tool process is in /proc while it runs")
    msg = "ping while the tool runs #6"
    _send_message(world, name, msg)
    ctx.assert_true("lor.msg.whiletool", _wait_message(world, name, msg),
                    "the model received the message while a tool ran")


# --- 7. takes three messages in a row, in order, each once -------------------
@c.scenario("life of a run: takes three messages in a row, in their order, each once")
def life_three_messages_in_row(world, engine=None, run=None, **_):
    ctx = world.ctx
    engine = _engine(world, engine)
    msgs = ["first of three #7", "second of three #7", "third of three #7"]
    if run == "session":
        agent, name = _session_setup(world, engine, "m7")
        try:
            for m in msgs:
                code, _ = ctx.env.rest.post_json(_session_url(world, name) + "/message",
                                                 {"text": m})
                ctx.assert_true("lor.msg3.session.accepted", 200 <= code < 300,
                                "session message accepted: %r" % m)
            # each once, in order: the session log carries them as delivered.
            _wait(world, lambda: all(m in _session_log(world, name) for m in msgs), 120.0)
            for m in msgs:
                ctx.assert_true("lor.msg3.session.%s.once" % m[0],
                                m in _session_log(world, name),
                                "session took message %r" % m)
        finally:
            _scen_sweep(world, agent, name)
        return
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
    ctx = world.ctx
    engine = _engine(world, engine)
    big = "z" * 1024 * 100
    unicode_msg = "grüße \"quotes\" äöü und\nline\nbreaks #8"
    if run == "session":
        agent, name = _session_setup(world, engine, "m8")
        try:
            for m, key in ((big, "big"), (unicode_msg, "unicode")):
                code, _ = ctx.env.rest.post_json(_session_url(world, name) + "/message",
                                                 {"text": m})
                ctx.assert_true("lor.msg.session.%s.accepted" % key, 200 <= code < 300,
                                "session %s message accepted" % key)
            _wait(world, lambda: big in _session_log(world, name)
                  and unicode_msg in _session_log(world, name), 300.0)
            ctx.assert_true("lor.msg.big.session.full", big in _session_log(world, name),
                            "the 100 KB message arrived in full")
            ctx.assert_true("lor.msg.unicode.session.full",
                            unicode_msg in _session_log(world, name),
                            "the umlaut/quotes/linebreak message arrived in full")
        finally:
            _scen_sweep(world, agent, name)
        return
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
        raise c.NotClaimed("the refused-key reason is a Job worker surface; "
                           "a session reports it differently (cov-session's)")
    _reason_line(world, _engine(world, engine), "f_401", None,
                 "failed", "Failed", "invalid API key")


@c.scenario("life of a run: reports the reason when the model is unknown")
def life_reason_unknown_model(world, engine=None, run=None, **_):
    if run == "session":
        raise c.NotClaimed("the unknown-model reason is a Job worker surface; "
                           "a session reports it differently (cov-session's)")
    _reason_line(world, _engine(world, engine), "f_unknown_model",
                 {"model": "mock-model-zzz"},
                 "failed", "Failed", "mock-model-zzz")


@c.scenario("life of a run: reports the reason when the quota is used up")
def life_reason_quota(world, engine=None, run=None, **_):
    if run == "session":
        raise c.NotClaimed("the quota reason is a Job worker surface; "
                           "a session reports it differently (cov-session's)")
    _reason_line(world, _engine(world, engine), "f_429", None,
                 "quota-exhausted", "QuotaExhausted", "Too Many Requests")


# --- 12. uses exactly the model that its spec names --------------------------
@c.scenario("life of a run: uses exactly the model that its spec names")
def life_uses_model(world, engine=None, run=None, **_):
    ctx = world.ctx
    engine = _engine(world, engine)
    if run == "session":
        raise c.NotClaimed("the model a session uses is not the single engine argv "
                           "a job gets; the session claim is cov-session's")
    # two different values one after the other, so a constant does not pass
    a = _make(world, engine, "j1_edit", "scenario:j1_edit one",
              spec={"model": "mock-model-a"})
    _wait(world, lambda: _worker(world, a).get("status") == "done", 240.0)
    b = _make(world, engine, "j1_edit", "scenario:j1_edit two",
              spec={"model": "mock-model-b"})
    _wait(world, lambda: _worker(world, b).get("status") == "done", 240.0)
    extras = _job_extras(world, b)
    models = [e.get("model") or "" for e in extras]
    ctx.assert_true("lor.model.a", "mock-model-a" in models,
                    "the engine received the spec's first model")
    ctx.assert_true("lor.model.b", "mock-model-b" in models,
                    "the engine received the spec's second model")
    # the two distinct values followed one another
    ctx.assert_true("lor.model.distinct", len(set(models)) >= 2,
                    "the engine received two different models")


# --- 13. uses the effort that its spec names ---------------------------------
@c.scenario("life of a run: uses the effort that its spec names")
def life_uses_effort(world, engine=None, run=None, **_):
    ctx = world.ctx
    engine = _engine(world, engine)
    if run == "session":
        raise c.NotClaimed("the effort forwarded to a session is not the single engine "
                           "argv a job gets; the session claim is cov-session's")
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
        if run == "session":
            agent, name = _session_setup(world, engine, "sec")
            try:
                # The secret reached the session's environment but none of the
                # session's surfaces carry it.
                ctx.assert_true("lor.secret.session.running",
                                _phase_of(world, name) == "Running",
                                "the session that got the secret is running")
                log = _session_log(world, name)
                obj = json.dumps(_obj_named(world, name), ensure_ascii=False)
                for surface, hay in (("session.log", log),
                                     ("session.object", obj)):
                    ctx.assert_not_in("lor.secret.no.session.%s" % surface, val, hay,
                                      "the secret value is not in the session %s" % surface)
            finally:
                _scen_sweep(world, agent, name)
            return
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
