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


def _status(world) -> dict:
    return world.get("AgentSession").get("status") or {}


def _cond(world, ctype: str) -> dict:
    for cond in _status(world).get("conditions") or []:
        if cond.get("type") == ctype:
            return cond
    return {}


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
    """A model change restarts the engine child in place (restartCount)."""
    rc = _status(world).get("restartCount") or 0
    base = world.notes.setdefault("restartCount0", rc)
    if value == row.good[0]:
        return (_status(world).get("phase"), "Running")
    try:
        poll_until(lambda: ((_status(world).get("restartCount") or 0) > base),
                   timeout=240, interval=2, desc="the engine child to restart")
    except TimeoutError:
        pass
    return ((_status(world).get("restartCount") or 0) > base, True)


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
    """A suspended session is paused (or stopped); resuming runs it again."""
    if value:
        try:
            poll_until(lambda: (bool(_status(world).get("paused"))
                                or _status(world).get("phase") == "Stopped"),
                       timeout=120, interval=2, desc="the session to pause")
        except TimeoutError:
            pass
        return ((bool(_status(world).get("paused"))
                 or _status(world).get("phase") == "Stopped"), True)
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
    secret = "<missing>"
    try:
        poll_until(lambda: bool(cluster.get("secret", "%s-share" % world.names["AgentSession"],
                                            world.ctx.env.namespace)),
                   timeout=120, interval=2, desc="the share token Secret")
    except TimeoutError:
        pass
    if value:
        secret = cluster.get("secret", "%s-share" % world.names["AgentSession"],
                             world.ctx.env.namespace) or {}
        owned = any((ref.get("kind") == "AgentSession" and ref.get("name") == world.names["AgentSession"])
                    for ref in ((secret.get("metadata") or {}).get("ownerReferences") or []))
        return (owned, True)
    try:
        poll_until(lambda: not cluster.get("secret", "%s-share" % world.names["AgentSession"],
                                           world.ctx.env.namespace),
                   timeout=120, interval=2, desc="the share Secret to go")
    except TimeoutError:
        pass
    return (not cluster.get("secret", "%s-share" % world.names["AgentSession"],
                            world.ctx.env.namespace), True)


@c.probe("config_reapplied")
def config_reapplied(world, row, value):
    """A live field change re-applies: the applied-session annotation moves."""
    ann = ((world.get("AgentSession").get("metadata") or {}).get("annotations") or {}).get("kubeadp.io/applied-session", "")
    key = "applied0:" + row.point
    base = world.notes.setdefault(key, ann)
    if value == row.good[0]:
        cond = _cond(world, "Applied")
        return ((cond.get("status"), cond.get("reason")), ("True", "Applied"))
    try:
        poll_until(lambda: (((world.get("AgentSession").get("metadata") or {}).get("annotations") or {})
                            .get("kubeadp.io/applied-session", "") not in ("", base)),
                   timeout=180, interval=2, desc="the configuration to re-apply")
    except TimeoutError:
        pass
    ann = ((world.get("AgentSession").get("metadata") or {}).get("annotations") or {}).get("kubeadp.io/applied-session", "")
    return (ann not in ("", base), True)


@c.probe("refused_stays")
def refused_stays(world, row, value):
    """An immutable field never changes: the object generation stays put."""
    gen = (world.get("AgentSession").get("metadata") or {}).get("generation")
    key = "generation0:" + row.point
    base = world.notes.setdefault(key, gen)
    return (gen == base, True)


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
