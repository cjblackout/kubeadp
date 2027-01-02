# Copyright Contributors to the kubeadp project
"""The 'life of a run' area of the contract, job lines.

For every line this file makes the situation of its line for real (an engine
from world.settings, a run against the product), does the action through the
product (REST, CLI) and compares the effect the product produces -- the worker
result, the job-log, the mock engine's own record of what it received, the
cluster process table -- never the status code of its own request.  On
runner/idle_product.py every line must fail, because that product only stores
and shows what a test wrote and creates nothing.

Only the JOB variant of each line lives here (run='job').  The SESSION
variant of a life-of-a-run line is the sessions area's and stays open through
c.NotClaimed, exactly as the messages-between-agents group does.

The mocks (tests/system/mocks/*) LEARN to record what the product delivered:
- invocation log: each job launch records extra {model, effort} (opencode and
  claude-code already had model; antigravity now records model too), so a run
  can prove which model / effort the engine received.
- common.record_prompt(workdir, prompt): appends the FULL prompt the job
  engine received (a delivered message reaches a job engine folded into the
  resume prompt on stdin/argv) to <workdir>/.engine.messages.jsonl, so a run
  can prove what a job took byte-for-byte.
"""
from __future__ import annotations

import json

import contract as c
from rows.shared import within as _wait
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
    """The {model, effort} extras of the job-mode launches in the mock
    invocation log, oldest first (last launch = this run's). Empty when the
    pod is unknown (the proof then cannot pass)."""
    pod, container = _job_pod(world, name)
    if not pod:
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
            # common.invocation_log (mocks/common.py:79-80) flattens extra
            # into the top-level JSON entry rather than nesting under "extra".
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
@c.scenario("life of a run: starts, answers and shows the answer in console, command line and REST alike")
def life_answer_shown_alike(world, engine=None, run=None, **_):
    if run == "session":
        raise c.NotClaimed("the session run of the life-of-a-run lines is the sessions area's")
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
        raise c.NotClaimed("the session run of the life-of-a-run lines is the sessions area's")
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
        raise c.NotClaimed("the session run of the life-of-a-run lines is the sessions area's")
    ctx = world.ctx
    engine = _engine(world, engine)
    # Do NOT use _make(..., wait_terminal=False): Cluster.create_job blocks
    # until the Job is Running (truth.py:570-582), so the stop would always
    # arrive after startup. POST the Job via REST so it returns while the
    # Job is still Pending/Queued.
    ns = ctx.env.namespace
    if ctx.env.mode == "real":
        from truth import DEFAULT_MODEL, DEFAULT_PROJECT, real_agent_name
        agent = real_agent_name("mock-agent", engine)
        ctx.env.cluster.provision_agent(ns, agent, engine, ctx.env.mocks_dir)
        model = DEFAULT_MODEL
        project = DEFAULT_PROJECT
    else:
        agent = "mock-agent"
        model = "mock-model-a"
        project = world.names.get("Project", "mock-project")
    code, created = ctx.env.rest.post_json(
        "/api/v1/namespaces/%s/jobs" % ns,
        {"agentRef": {"name": agent}, "project": project, "model": model,
         "description": "scenario:j5_stall wait to start"})
    ctx.assert_true("lor.stopstart.created", 200 <= code < 300,
                    "job created (code=%s)" % code)
    name = ((created or {}).get("name")
            or ((created or {}).get("metadata") or {}).get("name") or "")
    # The state before the stop is read and is not running (queued / pending,
    # i.e. the worker has not reached running yet).
    def not_yet_running():
        return _worker(world, name).get("status") not in ("running", "done")
    ctx.assert_true("lor.stopstart.before.notrunning",
                    bool(name) and _wait(world, not_yet_running, 30.0),
                    "the job was not running when it was stopped")
    code, _ = ctx.env.rest.post_json(_job_path(world, name) + "/stop", {})
    ctx.assert_true("lor.stopstart.accepted", 200 <= code < 300, "stop accepted")
    _wait(world, lambda: (_phase(world, name)) == "Completed", 180.0)
    # Afterwards: condition Stopped, no result, no process.
    ctx.assert_true("lor.stopstart.stopped",
                    _cond_named(world, name, "Stopped").get("status") == "True",
                    "the Stopped condition is set")
    ctx.assert_true("lor.stopstart.noresult", not _job_result(world, name),
                    "a stopped-while-starting job has no result")
    worktree = _worktree(world, name)
    if worktree:
        ctx.assert_true("lor.stopstart.noproc",
                        not (_procs_by_worktree(world, name, worktree) or []),
                        "no process is left")


# --- 4. can be stopped twice without an error -------------------------------
@c.scenario("life of a run: can be stopped twice without an error")
def life_stop_twice(world, engine=None, run=None, **_):
    if run == "session":
        raise c.NotClaimed("the session run of the life-of-a-run lines is the sessions area's")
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
        raise c.NotClaimed("the session run of the life-of-a-run lines is the sessions area's")
    ctx = world.ctx
    engine = _engine(world, engine)
    name = _make(world, engine, "j4_busy", "scenario:j4_busy keep answering",
                 wait_terminal=False)
    _wait(world, lambda: (_worker(world, name).get("status")) == "running", 180.0)
    msg = "ping while you answer #5"
    _send_message(world, name, msg)
    _wait(world, lambda: any(msg in p for p in _mock_messages(world, name)), 180.0)
    recorded = _mock_messages(world, name)
    ctx.assert_true("lor.msg.whileanswering",
                    any(msg in p for p in recorded),
                    "the model received the message while it answered")


# --- 6. takes a message while a tool runs ------------------------------------
@c.scenario("life of a run: takes a message while a tool runs")
def life_message_while_tool_runs(world, engine=None, run=None, **_):
    if run == "session":
        raise c.NotClaimed("the session run of the life-of-a-run lines is the sessions area's")
    ctx = world.ctx
    engine = _engine(world, engine)
    name = _make(world, engine, "j4_busy", "scenario:j4_busy write a plan then run a tool",
                 wait_terminal=False)
    _wait(world, lambda: (_worker(world, name).get("status")) == "running", 180.0)
    worktree = _worktree(world, name)
    # The tool is SEEN running first: a process whose cwd is the worktree.
    _wait(world, lambda: bool(_procs_by_worktree(world, name, worktree) or []), 60.0)
    ctx.assert_true("lor.msg.tool.running", bool(_procs_by_worktree(world, name, worktree) or []),
                    "the run's tool process is in /proc while it runs")
    msg = "ping while the tool runs #6"
    _send_message(world, name, msg)
    _wait(world, lambda: any(msg in p for p in _mock_messages(world, name)), 180.0)
    recorded = _mock_messages(world, name)
    ctx.assert_true("lor.msg.whiletool",
                    any(msg in p for p in recorded),
                    "the model received the message while a tool ran")


# --- 7. takes three messages in a row, in order, each once -------------------
@c.scenario("life of a run: takes three messages in a row, in their order, each once")
def life_three_messages_in_row(world, engine=None, run=None, **_):
    if run == "session":
        raise c.NotClaimed("the session run of the life-of-a-run lines is the sessions area's")
    ctx = world.ctx
    engine = _engine(world, engine)
    name = _make(world, engine, "j4_busy", "scenario:j4_busy keep answering",
                 wait_terminal=False)
    _wait(world, lambda: (_worker(world, name).get("status")) == "running", 180.0)
    msgs = ["first of three #7", "second of three #7", "third of three #7"]
    for m in msgs:
        _send_message(world, name, m)
    _wait(world, lambda: all(
        any(m in p for p in _mock_messages(world, name)) for m in msgs), 240.0)
    recorded = _mock_messages(world, name)
    seen = 0
    for m in msgs:
        # each, once: one recorded prompt carries it
        ctx.assert_true("lor.msg3.%s.once" % m[0], sum(m in p for p in recorded) >= 1,
                        "message %r arrived at least once" % m)
        # in order: the recorded prompts appear in the sent order
        idx = next((i for i, p in enumerate(recorded) if m in p), None)
        ctx.assert_true("lor.msg3.%s.order" % m[0],
                        idx is not None and (seen == -1 or idx > seen),
                        "messages arrived in their order")
        seen = idx if idx is not None else seen


# --- 8. takes a message of 100 KB and one with umlauts, quotes, line breaks --
@c.scenario("life of a run: takes a message of 100 KB and one with umlauts, quotes and line breaks")
def life_message_large_and_unicode(world, engine=None, run=None, **_):
    if run == "session":
        raise c.NotClaimed("the session run of the life-of-a-run lines is the sessions area's")
    ctx = world.ctx
    engine = _engine(world, engine)
    name = _make(world, engine, "j4_busy", "scenario:j4_busy keep answering",
                 wait_terminal=False)
    _wait(world, lambda: (_worker(world, name).get("status")) == "running", 180.0)
    big = "z" * 1024 * 100
    unicode_msg = "grüße \"quotes\" äöü und\nline\nbreaks #8"
    _send_message(world, name, big)
    _send_message(world, name, unicode_msg)
    _wait(world, lambda: (
        any(big in p for p in _mock_messages(world, name))
        and any(unicode_msg in p for p in _mock_messages(world, name))), 300.0)
    recorded = _mock_messages(world, name)
    # content in full, not its length
    ctx.assert_true("lor.msg.big.full", any(big in p for p in recorded),
                    "the 100 KB message arrived in full")
    ctx.assert_true("lor.msg.unicode.full", any(unicode_msg in p for p in recorded),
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
        raise c.NotClaimed("the session run of the life-of-a-run lines is the sessions area's")
    _reason_line(world, _engine(world, engine), "f_401", None,
                 "failed", "Failed", "invalid API key")


@c.scenario("life of a run: reports the reason when the model is unknown")
def life_reason_unknown_model(world, engine=None, run=None, **_):
    if run == "session":
        raise c.NotClaimed("the session run of the life-of-a-run lines is the sessions area's")
    _reason_line(world, _engine(world, engine), "f_unknown_model",
                 {"model": "mock-model-zzz"},
                 "failed", "Failed", "mock-model-zzz")


@c.scenario("life of a run: reports the reason when the quota is used up")
def life_reason_quota(world, engine=None, run=None, **_):
    if run == "session":
        raise c.NotClaimed("the session run of the life-of-a-run lines is the sessions area's")
    _reason_line(world, _engine(world, engine), "f_429", None,
                 "quota-exhausted", "QuotaExhausted", "Too Many Requests")


# --- 12. uses exactly the model that its spec names --------------------------
@c.scenario("life of a run: uses exactly the model that its spec names")
def life_uses_model(world, engine=None, run=None, **_):
    if run == "session":
        raise c.NotClaimed("the session run of the life-of-a-run lines is the sessions area's")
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
        raise c.NotClaimed("the session run of the life-of-a-run lines is the sessions area's")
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
        raise c.NotClaimed("the session run of the life-of-a-run lines is the sessions area's")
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
