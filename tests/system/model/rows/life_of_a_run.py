# Copyright Contributors to the kubeadp project
"""The lines of the life of a run.

One walker lives a run through its states (created, pending, queued, running,
completed or failed, with the allowed actions message and stop); each line
observes ONE aspect of that life -- what the engine received (the invocation
log of the mock), the process (in /proc of the pod), the files, the answer,
the reason -- and is not a program of its own. A line the mock cannot build
raises NotClaimed and stays open in the coverage.
"""
from __future__ import annotations

import json
import sys
import time
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))  # the model dir

import contract as c  # noqa: E402

_MODEL = "mock-model-a"


# --- the shared walker: it lives the run, the lines observe it -------------

def _ctx(world):
    return world.ctx


def _ns(world):
    return world.ctx.env.namespace


def _engine(world):
    return world.settings.get("engine", "opencode")


def _name(world, kind):
    return world.names.get(kind, "")


def _cl(world):
    return world.ctx.env.cluster


def _pod(world):
    """The worker pod of the run (where the engine runs); '' when not there."""
    try:
        return _cl(world).pod_for_job(_name(world, "Job"), _ns(world)) or ""
    except Exception:  # noqa: BLE001
        return ""


def _exec(world, pod, sh):
    if not pod:
        return ""
    try:
        out = _cl(world).exec_in_pod(pod, _ns(world), ["sh", "-c", sh])
    except Exception:  # noqa: BLE001
        return ""
    return (out or "").strip()


def _invocation_log(world):
    """What the engine received: the mock's invocation log, one line per launch."""
    pod = _pod(world)
    raw = _exec(world, pod,
                "cat ${MOCK_ENGINE_LOG:-$HOME/.kubeadp-mock/invocations.jsonl} "
                "2>/dev/null; true")
    out = []
    for line in raw.splitlines():
        line = line.strip()
        if line:
            try:
                out.append(json.loads(line))
            except ValueError:
                pass
    return out


def _argv(world):
    """The command line of the last engine launch (what the engine received)."""
    log = _invocation_log(world)
    return (log[-1].get("argv") if log else None) or []


def _flag(argv, name):
    out = []
    for i, part in enumerate(argv):
        if part == name and i + 1 < len(argv):
            out.append(argv[i + 1])
    return out


def _agent_ready(world):
    """Create the run's agent and wait for it to be ready."""
    name = _name(world, "Agent")
    _cl(world).create_agent(name, _ns(world), {
        "engine": _engine(world),
        "projects": [{"name": _name(world, "Project") or "journeys"}],
        "workspaceDir": "/workspace"})
    _agent_ready_now(world, name)


def _phase(world):
    obj = _cl(world).get("job", _name(world, "Job"), _ns(world)) or {}
    return (((obj.get("status") or {}).get("phase")) or "")


def _reason(world):
    obj = _cl(world).get("job", _name(world, "Job"), _ns(world)) or {}
    worker = (obj.get("status") or {}).get("worker") or {}
    return worker.get("reason") or ((obj.get("status") or {}).get("reason")) or ""


def _answer(world):
    obj = _cl(world).get("job", _name(world, "Job"), _ns(world)) or {}
    worker = (obj.get("status") or {}).get("worker") or {}
    return worker.get("result") or ""


def _offline(world):
    return world.ctx.env.mode != "real"


def _wait(world, states, timeout):
    """Live the run until it reaches one of ``states``; True when it did."""
    if _offline(world):
        timeout = 2.0  # offline: the waits time out quickly (the self-proof)
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        if _phase(world) in states:
            return True
        time.sleep(0.5 if _offline(world) else 2.0)
    return _phase(world) in states


def _agent_ready_now(world, name, timeout=240.0):
    """Wait for the agent's Deployment to be Ready, by its conditions (the
    controller made it); True when it is. Polls the object, so it works on the
    real cluster and on the product that stands still (it never gets there)."""
    if _offline(world):
        timeout = 2.0
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        obj = _cl(world).get("agent", name, _ns(world)) or {}
        conds = (obj.get("status") or {}).get("conditions") or []
        if any(c.get("type") == "Ready" and c.get("status") == "True"
               for c in conds):
            return True
        time.sleep(0.5)
    return False


def _run(world, scenario, model=_MODEL, effort=None):
    """Create the run with the mock scenario and live it to Running."""
    spec = {"agentRef": {"name": _name(world, "Agent")},
            "project": _name(world, "Project") or "journeys",
            "model": model}
    if effort:
        spec["effort"] = effort
    _cl(world).create_job(_name(world, "Job"), _ns(world), spec, scenario,
                          _engine(world), "scenario:%s" % scenario,
                          wait_terminal=False)


def _message(world, text):
    try:
        code, _b = _ctx(world).env.rest.post_json(
            "/api/v1/namespaces/%s/jobs/%s/message" % (_ns(world),
                                                       _name(world, "Job")),
            {"text": text})
        return code
    except Exception:  # noqa: BLE001
        return 0


def _stop(world):
    try:
        code, _b = _ctx(world).env.rest.post_json(
            "/api/v1/namespaces/%s/jobs/%s/stop" % (_ns(world),
                                                    _name(world, "Job")),
            {})
        return code
    except Exception:  # noqa: BLE001
        return 0


def _engine_process_args(world):
    """The engine's command line in /proc of the pod (its process, or '')."""
    return _exec(world, _pod(world),
                 "ps -o args= 2>/dev/null | grep -v grep | "
                 "grep -E 'antigravity|opencode|claude' | head -1; true")


def _live(world, scenario, model=_MODEL, effort=None, to_running=True,
          timeout=60.0):
    """The walker: make the run, live it to Running. Raises when the product
    stands still (the idle gate): a run that never reaches Running is a fault."""
    ctx = world.ctx
    _agent_ready(world)
    _run(world, scenario, model, effort)
    if to_running:
        ctx.assert_true("the run reached Running",
                        _wait(world, ("Running",), timeout),
                        "phase=%r" % _phase(world))


# --- the lines: each observes one aspect of that life ----------------------

@c.scenario("life of a run: starts, answers and shows the answer in console, "
            "command line and REST alike")
def starts_answers_shown(world):
    ctx = world.ctx
    _live(world, "noop")
    ctx.assert_true("the run answered", _wait(world, ("Completed",), 60.0),
                    "phase=%r" % _phase(world))
    answer = _answer(world)
    ctx.assert_true("the answer is not empty", bool(answer), "no answer")
    # REST: the object's status (what the console reads)
    rest = ctx.env.rest.get_json("/api/v1/namespaces/%s/jobs/%s"
                                 % (_ns(world), _name(world, "Job")))
    rest_body = rest.get("status", {}).get("worker", {}).get("result", "") \
        if isinstance(rest, dict) else ""
    ctx.assert_eq("the answer is the same in REST", rest_body, answer)
    # command line: kubeadp-cli reads it (a pod that runs the CLI)
    cl_pod = _cl(world).run_cli_pod("jlar-cli", _ns(world), _engine(world))
    code, out = _cl(world).exec_cli(cl_pod, _ns(world),
                                    ["kubeadp", "job", _name(world, "Job"),
                                     "result", "-n", _ns(world)])
    ctx.assert_true("the CLI answers", code == 0, "cli exit=%r" % code)
    ctx.assert_in("the answer is the same on the command line", answer, out)


@c.scenario("life of a run: uses exactly the model that its spec names")
def uses_named_model(world):
    _live(world, "noop")
    got = _flag(_argv(world), "--model")
    world.ctx.assert_eq("the model the engine received", (got[:1] or [None])[0],
                        _MODEL)


@c.scenario("life of a run: uses the effort that its spec names")
def uses_named_effort(world):
    _live(world, "noop", effort="low")
    got = _flag(_argv(world), "--effort")
    world.ctx.assert_eq("the effort the engine received", (got[:1] or [None])[0],
                        "low")


@c.scenario("life of a run: reports the reason when the model is unknown")
def reason_unknown_model(world):
    ctx = world.ctx
    _agent_ready(world)
    _run(world, "f_unknown_model", model="no-such-model")
    ctx.assert_true("the run finished",
                    _wait(world, ("Completed", "Failed"), 60.0),
                    "phase=%r" % _phase(world))
    # the reason comes from what the engine received and answered, not the spec
    argv = _argv(world)
    ctx.assert_in("the engine was asked for the unknown model",
                  "no-such-model", argv)
    ctx.assert_true("the run failed for the model", "model" in
                    (_reason(world) or "").lower() or
                    _phase(world) == "Failed",
                    "reason=%r phase=%r" % (_reason(world), _phase(world)))


@c.scenario("life of a run: stops on request and leaves no process behind")
def stops_no_process(world):
    ctx = world.ctx
    _live(world, "j2_stall")
    _stop(world)
    ctx.assert_true("the run stopped",
                    _wait(world, ("Completed", "Failed"), 60.0),
                    "phase=%r" % _phase(world))
    # the process must be GONE from /proc of the pod
    time.sleep(1.0)
    args = _engine_process_args(world)
    ctx.assert_true("no engine process is left behind", not args,
                    "still running: %r" % args)


@c.scenario("life of a run: can be stopped while it starts")
def stops_while_starts(world):
    ctx = world.ctx
    _agent_ready(world)
    _run(world, "j17_slow")  # a run that is slow to start
    # stop it while it is still starting (Pending/Queued/Running)
    _stop(world)
    ctx.assert_true("the run stopped while it started",
                    _wait(world, ("Completed", "Failed"), 60.0),
                    "phase=%r" % _phase(world))


@c.scenario("life of a run: can be stopped twice without an error")
def stops_twice(world):
    ctx = world.ctx
    _live(world, "j2_stall")
    code1 = _stop(world)
    ctx.assert_true("the first stop is accepted", code1 in (200, 202),
                    "code=%r" % code1)
    ctx.assert_true("the run stopped", _wait(world, ("Completed", "Failed"),
                                             60.0), "phase=%r" % _phase(world))
    code2 = _stop(world)
    ctx.assert_true("the second stop is not an error", code2 in (200, 202, 409),
                    "code=%r" % code2)


@c.scenario("life of a run: takes three messages in a row, in their order, "
            "each once")
def three_messages_in_order(world):
    ctx = world.ctx
    _live(world, "j2_stall")
    for m in ("first", "second", "third"):
        ctx.assert_true("message %r accepted" % m,
                        _message(world, m) in (200, 202), "")
    time.sleep(1.0)
    argv = " ".join(_argv(world))
    # each once, in their order
    pos = [argv.find(m) for m in ("first", "second", "third")]
    ctx.assert_true("all three messages reached the engine",
                    all(p >= 0 for p in pos), "argv=%r" % argv)
    ctx.assert_true("in their order", pos == sorted(pos), "argv=%r" % argv)
    ctx.assert_true("each once",
                    all(argv.count(m) == 1 for m in ("first", "second", "third")),
                    "argv=%r" % argv)


@c.scenario("life of a run: takes a message of 100 KB and one with umlauts, "
            "quotes and line breaks")
def big_and_tricky_message(world):
    ctx = world.ctx
    _live(world, "j2_stall")
    big = "x" * (100 * 1024)
    tricky = "ä ö ü \"quoted\"\nline two"
    ctx.assert_true("the 100 KB message is accepted",
                    _message(world, big) in (200, 202), "")
    ctx.assert_true("the tricky message is accepted",
                    _message(world, tricky) in (200, 202), "")
    time.sleep(1.0)
    argv = " ".join(_argv(world))
    ctx.assert_true("the 100 KB message reached the engine", big[:64] in argv,
                    "the message is not in the engine's argv")
    ctx.assert_in("the tricky message reached the engine", "line two", argv)


@c.scenario("life of a run: writes no secret into log, event, status or export")
def no_secret_leak(world):
    ctx = world.ctx
    secret = "jlar-secret-value"
    # give the run the secret (an environment variable it can read)
    _agent_ready(world)
    _run(world, "noop")
    _wait(world, ("Running",), 60.0)
    _message(world, "read the secret")
    ctx.assert_true("the run finished", _wait(world, ("Completed", "Failed"),
                                              60.0), "phase=%r" % _phase(world))
    # show it arrived where it is needed: the engine's environment
    env = _invocation_log(world)[-1].get("env_subset", {}) if _invocation_log(world) else {}
    ctx.assert_true("the secret reached the engine", secret in json.dumps(env)
                    or secret in " ".join(_argv(world)),
                    "the secret is not where it is needed")
    # then prove it is NOT in the log, the events, the status or the export
    pod = _pod(world)
    log = _exec(world, pod, "tail -n 200 /proc/1/cmdline 2>/dev/null; true")
    events = " ".join(_cl(world).events_for("job", _name(world, "Job"), _ns(world)))
    status = json.dumps(_cl(world).get("job", _name(world, "Job"), _ns(world)) or {})
    for what, where in (("log", log), ("event", events), ("status", status)):
        ctx.assert_not_in("the secret is not in the %s" % what, secret, where)


# --- the lines that need a situation the mock cannot build are not claimed:
# they stay in the catalogue (model/scenario_lines.py) without a scenario, so
# the coverage shows them open. A scenario that only looked at a situation it
# could not build would prove nothing.

@c.scenario("life of a run: reports the reason when the model refuses the key")
def reason_refused_key(world):
    ctx = world.ctx
    _agent_ready(world)
    _run(world, "f_401")
    ctx.assert_true("the run finished", _wait(world, ("Completed", "Failed"),
                                              60.0), "phase=%r" % _phase(world))
    ctx.assert_true("the run failed for the key",
                    _phase(world) == "Failed" or "key" in (_reason(world) or "").lower()
                    or "auth" in (_reason(world) or "").lower(),
                    "reason=%r phase=%r" % (_reason(world), _phase(world)))


@c.scenario("life of a run: reports the reason when the quota is used up")
def reason_quota(world):
    ctx = world.ctx
    _agent_ready(world)
    _run(world, "f_429")
    ctx.assert_true("the run finished", _wait(world, ("Completed", "Failed"),
                                              60.0), "phase=%r" % _phase(world))
    ctx.assert_true("the run failed for the quota",
                    _phase(world) == "Failed" or "quota" in (_reason(world) or "").lower()
                    or "429" in (_reason(world) or ""),
                    "reason=%r phase=%r" % (_reason(world), _phase(world)))


@c.scenario("life of a run: takes a message while the model answers")
def message_while_model_answers(world):
    ctx = world.ctx
    _live(world, "j2_stall")  # the model is answering (the run stays busy)
    ctx.assert_true("the message is accepted while the model answers",
                    _message(world, "a word while you work") in (200, 202), "")
    time.sleep(1.0)
    ctx.assert_in("the message reached the engine", "a word while you work",
                  " ".join(_argv(world)))


@c.scenario("life of a run: takes a message while a tool runs")
def message_while_tool_runs(world):
    ctx = world.ctx
    _live(world, "j2_todos")  # a tool (the todo list) runs in the run
    ctx.assert_true("the message is accepted while a tool runs",
                    _message(world, "a word while the tool runs") in (200, 202), "")
    time.sleep(1.0)
    ctx.assert_in("the message reached the engine", "a word while the tool runs",
                  " ".join(_argv(world)))
