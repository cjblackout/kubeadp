# Copyright Contributors to the kubeadp project
"""The sessions area: rows, probes and drivers for the AgentSession fields.

Every row names one field of the catalogue, the values to try, when a change
takes effect (model/contract.py) and the probe that shows the effect. A probe
reads the effect in the product - the status, the REST answer, the objects the
controller made - never the field that was just written.

Change channels behind the effects (code truth):
  NOW      the supervisor entry re-applies live (orchestrator.go:248-314) or
           the run payload re-delivers (run_creds.go runPayloadHash), or the
           change is REST/controller-side only (share, displayName).
  RESTART  spec.repo and spec.instructions roll the agent pod
           (ClassifySessionChange, orchestrator.go:366-369).
  REFUSED  the CRD rule refuses the change (agentRef, project).
"""
from __future__ import annotations

import json

import contract as c
from lib.wait import poll_until

_TUNING = (
    ("readinessPollSecs", (30, 45)),
    ("hangTimeoutSecs", (300, 420)),
    ("killGraceSecs", (10, 20)),
    ("maxCrashes", (3, 5)),
    ("crashWindowSecs", (300, 420)),
    ("failedCooldownSecs", (60, 120)),
)

# Read one daemon session (its applied configuration among the fields) from
# inside the agent's server container: the bearer token never leaves the pod.
# The session name is filled with a token replace (the source carries % signs).
_SESSION_GET_SRC = (
    "import json, os, urllib.request\n"
    "port = (os.environ.get('AGENT_RUN_API_LISTEN') or '')"
    ".rsplit(':', 1)[-1]\n"
    "url = 'http://127.0.0.1:' + port + '/api/v1/sessions/@NAME@'\n"
    "req = urllib.request.Request(\n"
    "    url,\n"
    "    headers={'Authorization': 'Bearer '\n"
    "             + open('/etc/kubeadp/api-token').read().strip()})\n"
    "print(urllib.request.urlopen(req, timeout=10).read().decode())\n")


def _status(world) -> dict:
    return world.get("AgentSession").get("status") or {}


def _cond(world, ctype: str) -> dict:
    for cond in _status(world).get("conditions") or []:
        if cond.get("type") == ctype:
            return cond
    return {}


def _agent_pod(world) -> tuple:
    return world.ctx.env.cluster.agent_server_pod(world.names["Agent"],
                                                  world.ctx.env.namespace)


def _daemon_config_hash(world) -> str:
    """The config_hash the daemon reports for the session over its own API:
    the hash of the configuration it actually runs the session with."""
    pod, container = _agent_pod(world)
    out = world.ctx.env.cluster.exec_in_pod(
        pod, world.ctx.env.namespace,
        ["python3", "-c",
         _SESSION_GET_SRC.replace("@NAME@", world.names["AgentSession"])],
        container)
    try:
        return (json.loads(out or "{}") or {}).get("config_hash") or ""
    except ValueError:
        return ""


def _engine_model_seen(world, want) -> bool:
    """The mock engine's invocation log carries a session/serve launch with
    the wanted model ($HOME/.kubeadp-mock/invocations.jsonl in the agent's
    server container; the mock logs argv per launch, and the opencode serve
    logs the model it read from OPENCODE_CONFIG_CONTENT)."""
    pod, container = _agent_pod(world)
    out = world.ctx.env.cluster.exec_in_pod(
        pod, world.ctx.env.namespace,
        ["sh", "-c",
         'tail -n 40 "$HOME/.kubeadp-mock/invocations.jsonl" 2>/dev/null;'
         " true"], container)
    for line in reversed([l for l in (out or "").splitlines() if l.strip()]):
        try:
            rec = json.loads(line)
        except ValueError:
            continue
        if rec.get("mode") not in ("session", "serve"):
            continue
        if (world.settings or {}).get("engine") == "opencode":
            return (rec.get("extra") or {}).get("model") == want
        return want in (rec.get("argv") or [])
    return False


def _session_procs(world) -> list:
    """The /proc entries in the agent's server container whose cwd sits in
    the session workdir (an engine process of this session)."""
    workdir = world.notes.get("workdir")
    if not workdir:
        return []
    pod, container = _agent_pod(world)
    out = world.ctx.env.cluster.exec_in_pod(
        pod, world.ctx.env.namespace,
        ["sh", "-c",
         'for p in /proc/[0-9]*/cwd; do readlink "$p" 2>/dev/null; done;'
         " true"], container)
    return [l for l in (out or "").splitlines() if workdir in l]


# --- rows ---------------------------------------------------------------------

c.rows(
    c.Row("AgentSession.spec.displayName", good=("a first name", "a second name"),
          probe="rest_flat_view", effect=c.NOW),
    c.Row("AgentSession.spec.model", good=("mock-model-a", "mock-model-b"),
          probe="engine_child_restarted", effect=c.RESTART),
    c.Row("AgentSession.spec.remoteControl", good=(True, False),
          probe="remote_control_state", effect=c.NOW),
    c.Row("AgentSession.spec.suspended", good=(False, True),
          probe="session_pause_state", effect=c.NOW),
    c.Row("AgentSession.spec.baseBranch", good=("main", "release-one"),
          probe="status_base_branch", effect=c.NOW),
    c.Row("AgentSession.spec.hindsight.enabled", good=(False, True),
          probe="memory_condition", effect=c.NOW),
    c.Row("AgentSession.spec.mcpServers",
          good=([{"name": "m-one", "package": "@session/m-one"}],
                [{"name": "m-two", "package": "@session/m-two"}]),
          probe="settings_effective", effect=c.NOW),
    c.Row("AgentSession.spec.contexts",
          good=([{"name": "ctx-one", "text": "ctx one note"}],
                [{"name": "ctx-two", "text": "ctx two note"}]),
          probe="settings_effective", effect=c.NOW),
    c.Row("AgentSession.spec.share.enabled", good=(True, False),
          probe="share_secret_lifecycle", effect=c.NOW),
    # The tuning fields sit in the supervisor entry: a change re-applies live.
    *[c.Row("AgentSession.spec.%s" % name, good=values,
            probe="config_reapplied", effect=c.NOW)
      for name, values in _TUNING],
    # The CRD refuses every change (deploy/crds/kubeadp.io_agentsessions.yaml
    # "agentRef is immutable", "project is immutable").
    c.Row("AgentSession.spec.agentRef",
          good=({"name": "first-agent"}, {"name": "second-agent"}),
          probe="refused_stays", effect=c.REFUSED),
    c.Row("AgentSession.spec.project", good=("first-project", "second-project"),
          probe="refused_stays", effect=c.REFUSED),
)


# --- probes -------------------------------------------------------------------

@c.probe("rest_flat_view")
def rest_flat_view(world, row, value):
    """What the console shows: the flat REST answer carries the name."""
    answer = world.ctx.env.rest.get_json(world.url("AgentSession"))
    return answer.get(row.path.split(".")[-1]), value


@c.probe("engine_child_restarted")
def engine_child_restarted(world, row, value):
    """A model change restarts the engine child in place: another pid in
    the status, the restartCount quiet (it counts crashes, a planned
    restart resets it), and the new model in the launch the mock engine
    recorded."""
    if value == row.good[0]:
        status = _status(world)
        world.notes.setdefault("engine.pid0", status.get("pid"))
        world.notes.setdefault("engine.rc0", status.get("restartCount") or 0)
        return (status.get("phase"), "Running")
    pid0 = world.notes.get("engine.pid0")
    rc0 = world.notes.get("engine.rc0")
    try:
        poll_until(lambda: (_status(world).get("pid")
                            and _status(world).get("pid") != pid0),
                   timeout=240, interval=2, desc="the engine child to restart")
    except TimeoutError:
        pass
    status = _status(world)
    pid_moved = bool(status.get("pid")) and status.get("pid") != pid0
    rc_quiet = (status.get("restartCount") or 0) == rc0
    model_there = _engine_model_seen(world, row.good[1])
    return ((pid_moved, rc_quiet, model_there), (True, True, True))


@c.probe("remote_control_state")
def remote_control_state(world, row, value):
    """The reported state follows the spec; opencode cannot do it at all."""
    engine = world.settings.get("engine")
    if engine == "opencode":
        try:
            poll_until(lambda: (_status(world).get("remoteControl") or {}).get("state") == "NotSupported",
                       timeout=120, interval=2, desc="remote control NotSupported")
        except TimeoutError:
            pass
        return ((_status(world).get("remoteControl") or {}).get("state"), "NotSupported")
    want = ("Pending", "On") if value else ("Off",)
    try:
        poll_until(lambda: ((_status(world).get("remoteControl") or {}).get("state") in want),
                   timeout=120, interval=2, desc="remote control state %s" % (want,))
    except TimeoutError:
        pass
    return (((_status(world).get("remoteControl") or {}).get("state") in want), True)


@c.probe("session_pause_state")
def session_pause_state(world, row, value):
    """A suspended session is paused (or stopped) with no engine process
    left in the agent pod; resuming runs it again."""
    if value:
        workdir = _status(world).get("workDir") or ""
        if workdir:
            world.notes["workdir"] = workdir
        try:
            poll_until(lambda: (bool(_status(world).get("paused"))
                                or _status(world).get("phase") == "Stopped"),
                       timeout=120, interval=2, desc="the session to pause")
        except TimeoutError:
            pass
        status = _status(world)
        paused = (bool(status.get("paused"))
                  or status.get("phase") == "Stopped")
        return ((paused, _session_procs(world) == []), (True, True))
    try:
        poll_until(lambda: (_status(world).get("phase") == "Running"
                            and not _status(world).get("paused")),
                   timeout=120, interval=2, desc="the session to run again")
    except TimeoutError:
        pass
    return (_status(world).get("phase"), "Running")


@c.probe("status_base_branch")
def status_base_branch(world, row, value):
    """The place resolves the override into the status, not the spec."""
    try:
        poll_until(lambda: (_status(world).get("baseBranch") == value),
                   timeout=120, interval=2, desc="the resolved base branch")
    except TimeoutError:
        pass
    return (_status(world).get("baseBranch"), value)


@c.probe("memory_condition")
def memory_condition(world, row, value):
    """Off, the Memory condition reads NotEnabled; on, the memory is wired."""
    if not value:
        try:
            poll_until(lambda: _cond(world, "Memory").get("reason") == "NotEnabled",
                       timeout=120, interval=2, desc="the Memory condition")
        except TimeoutError:
            pass
        return (_cond(world, "Memory").get("reason"), "NotEnabled")
    try:
        poll_until(lambda: _cond(world, "Memory").get("reason") in ("NothingSavedYet", "Configured"),
                   timeout=120, interval=2, desc="the memory to be wired")
    except TimeoutError:
        pass
    return ((_cond(world, "Memory").get("reason") in ("NothingSavedYet", "Configured")), True)


@c.probe("settings_effective")
def settings_effective(world, row, value):
    """The run payload re-delivered: the names show in status.effective."""
    leaf = {"mcpServers": "mcpServers", "contexts": "contexts"}[row.path.split(".")[-1]]
    want = sorted(entry.get("name") for entry in value)
    eff = (_status(world).get("effective") or {}).get(leaf) or []
    try:
        poll_until(lambda: sorted(e.get("name") for e in
                                  ((_status(world).get("effective") or {}).get(leaf) or [])) == want,
                   timeout=180, interval=2, desc="the effective %s" % leaf)
        eff = (_status(world).get("effective") or {}).get(leaf) or []
    except TimeoutError:
        pass
    return (sorted(e.get("name") for e in eff), want)


@c.probe("share_secret_lifecycle")
def share_secret_lifecycle(world, row, value):
    """The controller owns the token Secret for an enabled share only."""
    cluster = world.ctx.env.cluster

    def _secret():
        return cluster.get("secret", "%s-share" % world.names["AgentSession"],
                           world.ctx.env.namespace)

    if value:
        try:
            poll_until(lambda: bool(_secret()), timeout=120, interval=2,
                       desc="the share token Secret")
        except TimeoutError:
            pass
        secret = _secret() or {}
        owned = any((ref.get("kind") == "AgentSession"
                     and ref.get("name") == world.names["AgentSession"])
                    for ref in ((secret.get("metadata") or {})
                                .get("ownerReferences") or []))
        return (owned, True)
    # Share off: absence is the normal state -- check it first and wait
    # only when the Secret of the enabled share is still around.
    if not _secret():
        return (True, True)
    try:
        poll_until(lambda: not _secret(), timeout=120, interval=2,
                   desc="the share Secret to go")
    except TimeoutError:
        pass
    return (not _secret(), True)


@c.probe("config_reapplied")
def config_reapplied(world, row, value):
    """A live field change reaches the daemon: the config_hash of the
    session it runs moves (read over the daemon's session API), and the
    Applied condition reads True/Applied."""
    cond = _cond(world, "Applied")
    if value == row.good[0]:
        return ((cond.get("status"), cond.get("reason")), ("True", "Applied"))
    base = world.notes.setdefault("hash0:" + row.point,
                                  _daemon_config_hash(world))
    try:
        poll_until(lambda: _daemon_config_hash(world) not in ("", base),
                   timeout=180, interval=2, desc="the daemon configuration")
    except TimeoutError:
        pass
    hash_now = _daemon_config_hash(world)
    return ((hash_now not in ("", base),
             (cond.get("status"), cond.get("reason")) == ("True", "Applied")),
            (True, True))


@c.probe("refused_stays")
def refused_stays(world, row, value):
    """An immutable field is refused: the REST answer carries the refusal
    (the CRD rule names it immutable) and the object generation stays put
    -- the probe performs the write itself so it sees the refusal."""
    leaf = row.path.split(".")[-1]
    gen0 = (world.get("AgentSession").get("metadata") or {}).get("generation")
    status, _h, data = world.ctx.env.rest.request(
        "PATCH", world.url("AgentSession"), body={"spec": {leaf: value}})
    text = (data or b"").decode("utf-8", "replace")
    refused = 400 <= status < 500
    named = "immutable" in text or "forbidden" in text.lower()
    gen1 = (world.get("AgentSession").get("metadata") or {}).get("generation")
    return ((refused, named, gen1 == gen0), (True, True, True))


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
