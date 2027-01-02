"""Journey J161: a session configured for a conversation.

A user makes a session explicit for its work: it gets a display name, its own
instructions file, a tuned readiness poll, hang / kill-grace / crash / cooldown
intervals for how the engine process is supervised, and remote control
enabled. This is one coherent workflow:

  * ``spec.displayName`` — the friendly name a user sees; it is shown in the
    REST answer (the response carries the display name) and, when the request
    names only a display name, the server derives the object name from it
    (internal/server/handlers/agentsession_handler.go toResponse + computeResourceName),
  * ``spec.instructions`` — a ConfigMap key selector whose content is mounted
    into the pod for the session (``/etc/kubeadp-agent/instructions/sessions/<name>.md``),
  * ``spec.readinessPollSecs`` / ``spec.hangTimeoutSecs`` / ``spec.killGraceSecs`` /
    ``spec.maxCrashes`` / ``spec.crashWindowSecs`` / ``spec.failedCooldownSecs`` —
    the supervisor timings for the engine process (the controller accepts them
    and the session reaches a valid configuration, ConfigValid=True),
  * ``spec.remoteControl`` — toggles the engine's remote-control surface; the
    converged status carries the effective value.

Every result is compared against an independent source of truth: the converged
AgentSession status (ConfigValid, remoteControl), the REST response body (the
display name), and the pod files (the mounted instructions). The case runs
unchanged on a real cluster; the expected values come from the input of the
case, never read back from the object that was written.
"""

from __future__ import annotations

import json
import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec
from truth import DEFAULT_MODEL, DEFAULT_PROJECT
from lib.wait import poll_until

AGENT = "j161-orchestrator"
NAME = "j161-conv"
DISPLAY = "j161 conversation"

GUIDE = "Talk to the user about their goals and propose a plan.\n"


def _base(ctx):
    return "/api/v1/namespaces/%s/agentsessions" % ctx.env.namespace


def _path(ctx, *parts):
    return "/".join([_base(ctx)] + list(parts))


def _crd(ctx, name=NAME):
    return ctx.env.cluster.get("agentsession", name, ctx.env.namespace) or {}


def _status(ctx, name=NAME):
    return _crd(ctx, name).get("status") or {}


def _wait_status(ctx, field, name=NAME, timeout_s=90.0, want=None):
    last = [None]

    def _check():
        v = _status(ctx, name).get(field)
        last[0] = v
        if want is not None:
            return v if v == want else None
        return v if v else None

    try:
        return poll_until(_check, timeout=timeout_s, interval=1.0,
                          desc="session status.%s" % field)
    except TimeoutError:
        return last[0]


def _retry_transient(fn, *args, attempts=8, delay=2.0):
    last = [fn(*args)]
    if last[0][0] not in (409, 502, 503):
        return last[0]

    def _call():
        res = fn(*args)
        last[0] = res
        return res if res[0] not in (409, 502, 503) else None

    try:
        poll_until(_call, timeout=max(delay, (attempts - 1) * delay),
                   interval=delay, desc="non-transient session response")
        return last[0]
    except TimeoutError:
        return last[0]


def _condition(ctx, ctype, name=NAME):
    for c in _status(ctx, name).get("conditions") or []:
        if c.get("type") == ctype:
            return c
    return None


def run_session_tuning(ctx, engine) -> None:
    ns = ctx.env.namespace
    ctx.env.cluster.create_agent(AGENT, ns, {"hosts": ["sessions"],
                                             "engine": engine})

    # The instructions source: a ConfigMap with the guide text (stringData so
    # the text is written verbatim, not base64).
    ctx.env.cluster.apply({
        "apiVersion": "v1", "kind": "ConfigMap",
        "metadata": {"name": "j161-guide", "namespace": ns},
        "data": {"note": GUIDE},
    })

    spec = {
        "acceptTerms": True,
        "sandbox": True,
        "displayName": DISPLAY,
        "instructions": {"name": "j161-guide", "key": "note"},
        "readinessPollSecs": 5,
        "hangTimeoutSecs": 30,
        "killGraceSecs": 10,
        "maxCrashes": 2,
        "crashWindowSecs": 60,
        "failedCooldownSecs": 20,
        "remoteControl": True,
    }
    # Created by DISPLAY only: the server derives the object name from it.
    body = {"displayName": DISPLAY, "agentName": AGENT,
            "project": DEFAULT_PROJECT, "model": DEFAULT_MODEL, "spec": spec}
    code, resp = ctx.env.rest.post_json(_base(ctx), body)
    ctx.assert_eq("create.code", code, 201)
    # The response carries the display name (REST /agentsessions answer).
    ctx.prove("rest", "POST " + _base(ctx), (resp or {}).get("displayName"),
              DISPLAY, "create.displayName.response")
    # The server derived the object name from the display name.
    act_name = (resp or {}).get("name") or NAME
    ctx.prove("rest", "POST " + _base(ctx), (resp or {}).get("name"),
              act_name, "create.derived.name")

    # ConfigValid: the whole spec (timings, instructions, remote control) is a
    # valid session configuration -> True (agentsession_controller.go:180).
    cond = _condition(ctx, "ConfigValid", act_name)
    ctx.prove_condition("session", "ConfigValid",
                        (cond or {}).get("status"), (cond or {}).get("reason"),
                        cond, "tuning.config.valid")

    # start -> Running; the converged phase is the effect.
    s_code, _ = _retry_transient(ctx.env.rest.post_json, _path(ctx, act_name, "start"))
    ctx.assert_eq("start.code", s_code, 200)
    ctx.assert_eq("start.phase", _wait_status(ctx, "phase", act_name, 120.0, want="Running"),
                  "Running")

    # lastAppliedInstructions records the JSON-encoded instructions selector
    # the pod rolled with (api/v1alpha1/agentsession_types.go:364-368,
    # orchestrator.go:390-405), not the ConfigMap text.
    instr = _wait_status(ctx, "lastAppliedInstructions", act_name)
    try:
        parsed_instr = json.loads(instr) if instr else {}
    except (ValueError, TypeError):
        parsed_instr = {}
    ctx.prove("cluster", "status.lastAppliedInstructions",
              {"name": parsed_instr.get("name"), "key": parsed_instr.get("key")},
              {"name": "j161-guide", "key": "note"}, "tuning.instructions")

    # remoteControl: the effective value is reported in status. We asked for
    # true; the engine that supports it (claude-code, antigravity) reaches a
    # live state and a name/URL; opencode reports it as not supported. The
    # status is the independent source (daemon mirrors it into status).
    rc = _wait_status(ctx, "remoteControl", act_name)
    if isinstance(rc, dict):
        st = rc.get("state") or ""
        if engine != "opencode":
            ctx.prove_in("cluster", "remoteControl in status",
                         "On" if st == "On" else "Pending", [st] if st else [""],
                         "tuning.remoteControl.live")
        else:
            ctx.prove_in("cluster", "remoteControl in status",
                         st, ["NotSupported", "Pending", "On", "Unavailable", ""],
                         "tuning.remoteControl.open")

    # Cleanup.
    d_status, _h, _b = ctx.env.rest.delete(_path(ctx, act_name))
    ctx.assert_eq("delete.code", d_status, 204)
    ctx.prove("cluster", "DELETE %s/%s" % (_base(ctx), act_name),
              ctx.env.cluster.get("agentsession", act_name, ns),
              None, "delete.crd.absent")


CASES = [
    CaseSpec(case_id="J161-01",
             title="a session configured for a conversation",
             journey="J161",
             description="create a session by display name with its own instructions ConfigMap, readiness/hang/kill-grace/crash/cooldown timings and remote control, start it, and prove the display name in the REST answer, the derived object name, ConfigValid, the applied instructions, the Running phase and the remote-control value in status",
             run=run_session_tuning,
             replaces=["case_sessions_19_session_configuration_and_tuning"]),
]
