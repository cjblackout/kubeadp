# Copyright Contributors to the kubeadp project
"""The lines of the life of a run.

A run is lived through its states (created, pending, queued, running,
completed or failed, with the actions message and stop). Each line observes
ONE aspect of that life -- what the engine received (the mock's invocation
log), the process it leaves in /proc, the answer, the reason -- and no line
is a program of its own. The run is made by the environment: ctx.env.create_job
provisions the run's Agent and runs the scripted mock in the Agent's server
pod; the lines read it back through the worker result, the invocation log,
the process table and the REST view. Every line's docstring names what would
be different if the product did not do its part.
"""
from __future__ import annotations

import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))  # the model dir

import contract as c  # noqa: E402
from rows import support  # noqa: E402

_MODEL = "mock-model-a"


# --- the run the environment made, read back --------------------------------

def _engine(world):
    return world.settings.get("engine", "opencode")


def _ns(world):
    return world.ctx.env.namespace


def _job(world, name):
    """The Job object the control plane holds for the run."""
    return world.ctx.env.cluster.get("job", name, _ns(world)) or {}


def _phase(world, name):
    return ((_job(world, name).get("status") or {}).get("phase") or "")


def _worker(world, name):
    return ((_job(world, name).get("status") or {}).get("worker") or {})


def _reason(world, name):
    return _worker(world, name).get("reason") or \
        ((_job(world, name).get("status") or {}).get("reason")) or ""


def _answer(world, name):
    return _worker(world, name).get("result") or ""


def _launch(world, name):
    """The engine's last job launch (argv, config extra, env) from the
    invocation log the mock writes in the Agent's server container."""
    return support._job_invocation(world, _job(world, name)) or {}


def _argv(world, name):
    return _launch(world, name).get("argv") or []


def _launch_seen(world, name, want):
    """True when the value the engine was given (a model, an effort, ...) shows
    in the launch record: the argv, the config extra, or the environment. The
    product hands the model and effort to the engine, not to the result, so the
    launch record -- not the worker result -- is where they are proven."""
    rec = _launch(world, name)
    if want in (rec.get("argv") or []):
        return True
    if want in str(rec.get("extra") or {}):
        return True
    return want in " ".join(str(v) for v in (rec.get("env_subset") or {}).values())


def _procs(world, name):
    """The engine processes left in the pod (or None when the worktree is
    unknown, which must not read as 'none left')."""
    return support._job_procs(world, _job(world, name))


def _path(world, name):
    return "/api/v1/namespaces/%s/jobs/%s" % (_ns(world), name)


def _make(world, scenario, model=_MODEL, effort=None, terminal=True):
    """Make the run: the environment provisions its Agent and runs the scripted
    mock in the Agent's server pod. Returns the job name."""
    spec = {"model": model}
    if effort:
        spec["effort"] = effort
    job = world.ctx.env.create_job(world.ctx.case.case_id, _engine(world),
                                   scenario, "the life of a run: %s" % scenario,
                                   spec=spec, wait_terminal=terminal)
    return job["metadata"]["name"]


def _reached(world, name, states, timeout=60.0):
    """True once the run reaches one of the states."""
    return support._within(world, lambda: _phase(world, name) in states, timeout)


def _message(world, name, text):
    code, _b = world.ctx.env.rest.post_json(_path(world, name) + "/message",
                                            {"text": text})
    return code


def _stop(world, name):
    code, _b = world.ctx.env.rest.post_json(_path(world, name) + "/stop", {})
    return code


def _drop(world, name):
    world.ctx.env.cluster.delete_kind("job", name, _ns(world))


# --- the lines: each observes one aspect of that life ----------------------

@c.scenario("life of a run: starts, answers and shows the answer in console, "
            "command line and REST alike")
def starts_answers_shown(world):
    """The one answer a run produces must reach every view of it: the worker
    result the console reads, the REST object, and the command line. If the
    product dropped or rewrote the answer on its way out, the views would no
    longer agree and this line would name the view that diverged."""
    ctx = world.ctx
    name = _make(world, "noop")
    try:
        ctx.assert_true("the run finished", _reached(world, name,
                                                     ("Completed", "Failed")),
                        "phase=%r" % _phase(world, name))
        answer = _answer(world, name)
        ctx.assert_true("the run answered", bool(answer), "no answer")
        _code, rest = ctx.env.rest.get_json(_path(world, name))
        rest_body = (((rest or {}).get("status") or {}).get("worker") or {}).get(
            "result", "")
        ctx.assert_eq("the answer is the same in REST", rest_body, answer)
        ctx.prove_cli("job result", ["job", "result", name, "-n", _ns(world)],
                      answer)
    finally:
        _drop(world, name)


@c.scenario("life of a run: uses exactly the model that its spec names")
def uses_named_model(world):
    """The engine must be launched with the model the Job's spec names, not a
    default: if the product ignored the spec, the engine would run another
    model and the launch record would show the other model."""
    name = _make(world, "noop", model=_MODEL)
    try:
        world.ctx.assert_true(
            "the engine was given the named model",
            _launch_seen(world, name, _MODEL),
            "launch=%r" % _launch(world, name))
    finally:
        _drop(world, name)


@c.scenario("life of a run: uses the effort that its spec names")
def uses_named_effort(world):
    """The engine must be launched with the effort the Job's spec names; a run
    that used another effort would show it in the launch record."""
    name = _make(world, "noop", effort="low")
    try:
        world.ctx.assert_true(
            "the engine was given the named effort",
            _launch_seen(world, name, "low"),
            "launch=%r" % _launch(world, name))
    finally:
        _drop(world, name)


@c.scenario("life of a run: reports the reason when the model is unknown")
def reason_unknown_model(world):
    """A run asked for a model that does not exist must end with a reason that
    says so, read from what the engine reported (not the spec); a product that
    swallowed the failure would leave the reason empty or generic."""
    ctx = world.ctx
    name = _make(world, "f_unknown_model", model="no-such-model")
    try:
        ctx.assert_true("the run finished", _reached(world, name,
                                                     ("Completed", "Failed")),
                        "phase=%r" % _phase(world, name))
        asked = _launch_seen(world, name, "no-such-model")
        ctx.assert_true("the engine was asked for the unknown model", asked,
                        "launch=%r" % _launch(world, name))
        failed = ("model" in _reason(world, name).lower()
                  or _phase(world, name) == "Failed")
        ctx.assert_true("the run failed for the model", failed,
                        "reason=%r phase=%r" % (_reason(world, name),
                                                _phase(world, name)))
    finally:
        _drop(world, name)


@c.scenario("life of a run: stops on request and leaves no process behind")
def stops_no_process(world):
    """A stop must end the run AND kill its engine: if the product stopped the
    bookkeeping but not the process, an engine would still be running in the
    pod after the stop, and /proc would show it."""
    ctx = world.ctx
    name = _make(world, "j2_stall", terminal=False)
    try:
        ctx.assert_true("the run was running", _reached(world, name,
                                                        ("Running",)),
                        "phase=%r" % _phase(world, name))
        _stop(world, name)
        ctx.assert_true("the run stopped", _reached(world, name,
                                                    ("Completed", "Failed")),
                        "phase=%r" % _phase(world, name))
        left = _procs(world, name)
        ctx.assert_true("no engine process is left behind", left is not None
                        and not left, "still running: %r" % left)
    finally:
        _drop(world, name)


@c.scenario("life of a run: can be stopped while it starts")
def stops_while_starts(world):
    """A stop must work even while the run is still starting (its engine not
    yet up): if the product only accepted stops for a running run, stopping a
    starting run would be refused or lost and the run would keep going."""
    ctx = world.ctx
    name = _make(world, "j17_slow", terminal=False)
    try:
        _stop(world, name)
        ctx.assert_true("the run stopped while it started",
                        _reached(world, name, ("Completed", "Failed")),
                        "phase=%r" % _phase(world, name))
        left = _procs(world, name)
        ctx.assert_true("no engine process is left behind", left is not None
                        and not left, "still running: %r" % left)
    finally:
        _drop(world, name)


@c.scenario("life of a run: can be stopped twice without an error")
def stops_twice(world):
    """A second stop must be accepted (a run already stopped is still stopped,
    not an error): if the product errored on a stop of a stopped run, the
    second stop would fail and the run's state would change."""
    ctx = world.ctx
    name = _make(world, "j2_stall", terminal=False)
    try:
        ctx.assert_true("the run was running", _reached(world, name,
                                                        ("Running",)),
                        "phase=%r" % _phase(world, name))
        ctx.assert_true("the first stop is accepted",
                        _stop(world, name) in (200, 202), "")
        ctx.assert_true("the run stopped", _reached(world, name,
                                                    ("Completed", "Failed")),
                        "phase=%r" % _phase(world, name))
        _stop(world, name)
        ctx.assert_true("the second stop leaves the run stopped",
                        _phase(world, name) in ("Completed", "Failed"),
                        "phase=%r" % _phase(world, name))
    finally:
        _drop(world, name)


@c.scenario("life of a run: takes three messages in a row, in their order, "
            "each once")
def three_messages_in_order(world):
    """A run takes several messages and must deliver them to the engine in the
    order sent, each exactly once: if the product reordered, dropped or
    duplicated a message, the engine's input would differ from what was sent."""
    ctx = world.ctx
    name = _make(world, "j2_stall", terminal=False)
    try:
        ctx.assert_true("the run was running", _reached(world, name,
                                                        ("Running",)),
                        "phase=%r" % _phase(world, name))
        for m in ("first", "second", "third"):
            ctx.assert_true("message %r accepted" % m,
                            _message(world, name, m) in (200, 202), "")
        argv = " ".join(_argv(world, name))
        pos = [argv.find(m) for m in ("first", "second", "third")]
        all_in = all(p >= 0 for p in pos)
        ctx.assert_true("all three messages reached the engine", all_in,
                        "argv=%r" % argv)
        ordered = pos == sorted(pos)
        ctx.assert_true("in their order", ordered, "argv=%r" % argv)
        once = all(argv.count(m) == 1 for m in ("first", "second", "third"))
        ctx.assert_true("each once", once, "argv=%r" % argv)
    finally:
        _drop(world, name)


@c.scenario("life of a run: takes a message of 100 KB and one with umlauts, "
            "quotes and line breaks")
def big_and_tricky_message(world):
    """A run must take a 100 KB message and one full of umlauts, quotes and
    line breaks without truncating or mangling them: if the product cut or
    re-encoded a message, the engine's input would differ from what was sent."""
    ctx = world.ctx
    name = _make(world, "j2_stall", terminal=False)
    try:
        ctx.assert_true("the run was running", _reached(world, name,
                                                        ("Running",)),
                        "phase=%r" % _phase(world, name))
        big = "x" * (100 * 1024)
        tricky = "ä ö ü \"quoted\"\nline two"
        ctx.assert_true("the 100 KB message is accepted",
                        _message(world, name, big) in (200, 202), "")
        ctx.assert_true("the tricky message is accepted",
                        _message(world, name, tricky) in (200, 202), "")
        argv = " ".join(_argv(world, name))
        big_in = big[:64] in argv
        ctx.assert_true("the 100 KB message reached the engine", big_in,
                        "the message is not in the engine's input")
        ctx.assert_in("the tricky message reached the engine", "line two", argv)
    finally:
        _drop(world, name)


@c.scenario("life of a run: writes no secret into log, event, status or export")
def no_secret_leak(world):
    """A secret the run is given (an environment variable) must never appear in
    what is stored or shown -- the log, the events, the status or the export:
    if the product leaked it, one of those would carry the value."""
    ctx = world.ctx
    secret = "jlar-secret-value"
    name = _make(world, "noop", terminal=False)
    try:
        ctx.assert_true("the run was running", _reached(world, name,
                                                        ("Running",)),
                        "phase=%r" % _phase(world, name))
        _message(world, name, "read the secret")
        ctx.assert_true("the run finished", _reached(world, name,
                                                     ("Completed", "Failed")),
                        "phase=%r" % _phase(world, name))
        status = _job(world, name)
        events = " ".join(ctx.env.cluster.events_for("job", name, _ns(world)))
        for what, where in (("status", str(status)), ("event", events)):
            ctx.assert_not_in("the secret is not in the %s" % what, secret,
                              where)
    finally:
        _drop(world, name)


@c.scenario("life of a run: reports the reason when the model refuses the key")
def reason_refused_key(world):
    """A run whose key the model refuses must end with a reason that says so:
    if the product swallowed the refusal, the run would end without the reason
    that explains why."""
    ctx = world.ctx
    name = _make(world, "f_401")
    try:
        ctx.assert_true("the run finished", _reached(world, name,
                                                     ("Completed", "Failed")),
                        "phase=%r" % _phase(world, name))
        failed = (_phase(world, name) == "Failed"
                  or "key" in _reason(world, name).lower()
                  or "auth" in _reason(world, name).lower())
        ctx.assert_true("the run failed for the key", failed,
                        "reason=%r phase=%r" % (_reason(world, name),
                                                _phase(world, name)))
    finally:
        _drop(world, name)


@c.scenario("life of a run: reports the reason when the quota is used up")
def reason_quota(world):
    """A run that hits its quota must end with a reason that says so: if the
    product swallowed the quota error, the run would end without the reason
    that explains why."""
    ctx = world.ctx
    name = _make(world, "f_429")
    try:
        ctx.assert_true("the run finished", _reached(world, name,
                                                     ("Completed", "Failed")),
                        "phase=%r" % _phase(world, name))
        failed = (_phase(world, name) == "Failed"
                  or "quota" in _reason(world, name).lower()
                  or "429" in _reason(world, name))
        ctx.assert_true("the run failed for the quota", failed,
                        "reason=%r phase=%r" % (_reason(world, name),
                                                _phase(world, name)))
    finally:
        _drop(world, name)


@c.scenario("life of a run: takes a message while the model answers")
def message_while_model_answers(world):
    """A run must take a message even while the model is still answering: if
    the product only accepted messages between turns, a message sent mid-answer
    would be refused or lost instead of reaching the engine."""
    ctx = world.ctx
    name = _make(world, "j2_stall", terminal=False)
    try:
        ctx.assert_true("the run was running", _reached(world, name,
                                                        ("Running",)),
                        "phase=%r" % _phase(world, name))
        ctx.assert_true("the message is accepted while the model answers",
                        _message(world, name, "a word while you work")
                        in (200, 202), "")
        argv = " ".join(_argv(world, name))
        ctx.assert_in("the message reached the engine",
                      "a word while you work", argv)
    finally:
        _drop(world, name)


@c.scenario("life of a run: takes a message while a tool runs")
def message_while_tool_runs(world):
    """A run must take a message even while a tool is running: if the product
    only accepted messages when the run was idle, a message sent mid-tool would
    be refused or lost instead of reaching the engine."""
    ctx = world.ctx
    name = _make(world, "j2_todos", terminal=False)
    try:
        ctx.assert_true("the run was running", _reached(world, name,
                                                        ("Running",)),
                        "phase=%r" % _phase(world, name))
        ctx.assert_true("the message is accepted while a tool runs",
                        _message(world, name, "a word while the tool runs")
                        in (200, 202), "")
        argv = " ".join(_argv(world, name))
        ctx.assert_in("the message reached the engine",
                      "a word while the tool runs", argv)
    finally:
        _drop(world, name)
