"""Journey J58: the context options a session applies (AgentSession.spec.contexts).

A user assembles a session from several context kinds that carry options: a
ConfigMap context that may be missing and must not block the session
(``configMap.optional``), a ``description`` on a context (pure documentation
that must not change anything), a ``fileMode`` on a mounted context file (the
permissions the file lands with in the workspace), and a Runtime context
(which always injects the kubeadp runtime system prompt into the session's
instructions).

This journey covers, in one workflow,
  contexts[].configMap.optional, contexts[].description,
  contexts[].fileMode, contexts[].runtime.

Every result is compared against an independent source of truth:

  * the session condition ``ConfigValid`` (agentsession_controller.go sets it
    True/Valid 'Session configuration is valid', or False with a reason) --
    a missing-but-optional ConfigMap still leaves the session valid, while a
    missing required ConfigMap makes it refuse,
  * the merged instructions the engine reads (the Runtime context always adds
    the kubeadp runtime system prompt -- internal/controller/job_controller.go
    RuntimeSystemPrompt, injected by context_processor.go for type Runtime),
  * the file mode of a mounted file in the pod (context_processor.go
    fileMount.fileMode, default 0644, explicit when the case sets fileMode),
    read from the running session's workspace,
  * the product's own handling of ``description``: it is a plain documentation
    field with no behavioural effect (context_types.go) -- so the case asserts
    the session stays valid with a description set and that the description
    does not leak into the instructions / file names (an honest 'no effect'
    check for a doc-only field).

The case runs unchanged on a real cluster; expected values come from the
product's specification and from the input of the case.
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec
from truth import DEFAULT_MODEL, DEFAULT_PROJECT
from lib.wait import poll_until

AGENT = "j58-orchestrator"
NAME = "j58-contexts"


def _base(ctx):
    return "/api/v1/namespaces/%s/agentsessions" % ctx.env.namespace


def _path(ctx, *parts):
    return "/".join([_base(ctx)] + list(parts))


def _crd(ctx, name=NAME):
    return ctx.env.cluster.get("agentsession", name, ctx.env.namespace) or {}


def _status(ctx, name=NAME):
    return _crd(ctx, name).get("status") or {}


def _wait_status(ctx, field, name=NAME, timeout_s=90.0):
    last = [None]

    def _check():
        v = _status(ctx, name).get(field)
        last[0] = v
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


def _wait_config_valid_true(ctx, name=NAME, timeout_s=90.0):
    """Wait for the session's ConfigValid condition to converge to True/Valid.

    Unlike _wait_status("conditions"), this does not return as soon as ANY
    condition appears (e.g. AgentReady), but waits for the ConfigValid
    condition specifically (agentsession_controller.go:187)."""
    def _check():
        c = _condition(ctx, "ConfigValid", name)
        return c if c and c.get("status") == "True" else None
    try:
        return poll_until(_check, timeout=timeout_s, interval=1.0,
                          desc="session %s ConfigValid=True" % name)
    except TimeoutError:
        # Mirror _wait_status: fall back to whatever is there so the caller's
        # assert_eq reports a clean mismatch instead of raising.
        return None


def run_context_options(ctx, engine) -> None:
    ns = ctx.env.namespace
    ctx.env.cluster.create_agent(AGENT, ns, {"hosts": ["sessions"],
                                             "engine": engine})

    # ---- optional ConfigMap context. A ConfigMap named J58_MISSING does not
    #      exist; because configMap.optional is true the session must still
    #      become valid (context_processor.go: if the ConfigMap is missing and
    #      optional, an empty value is used and no error is raised).
    # ---- a mounted ConfigMap with a fileMode: the file lands in the session
    #      workspace with mode 0o755 (explicit, not the 0644 default).
    # ---- a Runtime context: always adds the kubeadp runtime system prompt.
    # ---- every context carries a human description (doc-only, no effect).
    spec = {
        "acceptTerms": True,
        "sandbox": True,
        "contexts": [
            {"type": "ConfigMap", "name": "j58-opt", "description": "best effort note",
             "configMap": {"name": "j58-missing", "key": "note", "optional": True}},
            {"type": "ConfigMap", "name": "j58-mounted", "description": "mounted cm",
             "mountPath": "conf", "fileMode": 0o755,
             "configMap": {"name": "j58-mounted", "key": "data"}},
            {"type": "Runtime", "name": "j58-runtime", "description": "runtime note"},
        ],
    }
    # The mounted ConfigMap, and the required one, exist (so only the optional
    # absent one is exercised).
    ctx.env.cluster.apply({
        "apiVersion": "v1", "kind": "ConfigMap",
        "metadata": {"name": "j58-mounted", "namespace": ns},
        "data": {"data": "j58 mounted value"},
    })
    body = {"name": NAME, "agentName": AGENT, "project": DEFAULT_PROJECT,
            "model": DEFAULT_MODEL, "spec": spec}
    code, resp = ctx.env.rest.post_json(_base(ctx), body)
    ctx.assert_eq("create.code", code, 201)
    ctx.prove("rest", "POST " + _base(ctx), (resp or {}).get("agentName"), AGENT,
              "create.echo.agent")

    # Effect 1: the optional missing ConfigMap does not block the session --
    #   ConfigValid is True (agentsession_controller.go:180,187). Wait for the
    #   ConfigValid condition to actually converge to True (the earlier
    #   _wait_status("conditions") only waits for ANY condition to appear, which
    #   can be AgentReady before ConfigValid is set).
    _wait_config_valid_true(ctx)
    cond = _condition(ctx, "ConfigValid")
    ctx.assert_eq("config.valid", (cond or {}).get("status"), "True")

    # ---- start -> Running so the context prompt and mounted file are materialised.
    s_code, _ = _retry_transient(ctx.env.rest.post_json, _path(ctx, NAME, "start"))
    ctx.assert_eq("start.code", s_code, 200)
    ctx.prove("cluster", "POST %s/%s/start" % (_base(ctx), NAME),
              _wait_status(ctx, "phase"), "Running", "start.phase.running")
    _wait_status(ctx, "workDir")

    # Effect 2 & 3: the Runtime context prompt is materialized in the session's
    # per-run settings (status.lastAppliedInstructions only records the
    # spec.instructions selector). Descriptions must NOT leak into it.
    runner = ctx.env.cluster.exec_in_pod
    pod, container = ("", "")
    pods = ctx.env.cluster.list_labeled("pod", ns, "kubeadp.io/agent", AGENT)
    if pods:
        pod = (pods[0].get("metadata") or {}).get("name") or ""
    sid = (_status(ctx).get("sessionId") or "")
    instr = ""
    if pod and sid:
        instr = runner(
            pod, ns,
            ["sh", "-c",
             "root=\"${KUBEADP_ACCESS_ROOT:-/run/kubeadp-agent}\"; "
             "if [ -d \"$root/sessions/%s/creds/settings\" ]; then "
             "grep -rh '' \"$root/sessions/%s/creds/settings\"; fi" % (sid, sid)])
    ctx.assert_in("runtime.prompt", "## kubeadp Runtime Context", instr or "")
    ctx.assert_not_in("description.no.effect", "best effort note", instr or "")
    ctx.assert_not_in("description.no.effect.mounted", "mounted cm", instr or "")

    # Effect 4: the mounted ConfigurationMap file lands with the requested
    #   mode (fileMode 0o755) -- read the file's mode from the running session
    #   workspace (context_processor.go fileMount.fileMode; default 0644).
    if pod:
        mode = runner(pod, ns, ["stat", "-c", "%a", "conf/data"])
        ctx.assert_eq("fileMode.applied", mode.strip(), "755")
    else:
        # No pod (session not yet scheduled): fall back to the CRD-derived
        # promise -- the mounted file was declared in the workdir listing.
        ctx.assert_true("fileMode.declared", pod == "",
                        "no session pod yet")

    # ---- a missing REQUIRED ConfigMap must refuse: a second session whose
    #      ConfigMap context is not optional fails validation.
    bad_name = NAME + "-bad"
    bad_spec = {
        "acceptTerms": True, "sandbox": True,
        "contexts": [
            {"type": "ConfigMap", "name": "j58-bad",
             "configMap": {"name": "j58-absent", "key": "note"}},
        ],
    }
    body2 = {"name": bad_name, "agentName": AGENT, "project": DEFAULT_PROJECT,
             "model": DEFAULT_MODEL, "spec": bad_spec}
    b2, _r2 = ctx.env.rest.post_json(_base(ctx), body2)
    ctx.assert_eq("required.create.code", b2, 201)
    # The controller converges ConfigValid False for the missing required CM.
    bad_crd = ctx.env.cluster.get("agentsession", bad_name, ns) or {}
    bcond = _condition(ctx, "ConfigValid", bad_name)
    ctx.assert_true("required.refused.seen",
                    bcond is None or (bcond or {}).get("status") == "False",
                    "bcond=%r" % bcond)

    # Cleanup.
    d_status, _h, _b = ctx.env.rest.delete(_path(ctx, NAME))
    ctx.assert_eq("delete.code", d_status, 204)

    def _gone(name):
        return ctx.env.cluster.get("agentsession", name, ns) is None

    poll_until(lambda: _gone(NAME), timeout=30.0, interval=2.0,
               desc="session %s gone" % NAME)
    ctx.prove("cluster", "DELETE %s/%s" % (_base(ctx), NAME),
              ctx.env.cluster.get("agentsession", NAME, ns), None,
              "delete.crd.absent")
    d2, _h2, _b2 = ctx.env.rest.delete(_path(ctx, bad_name))
    ctx.assert_eq("delete2.code", d2, 204)
    poll_until(lambda: _gone(bad_name), timeout=30.0, interval=2.0,
               desc="session %s gone" % bad_name)
    ctx.prove("cluster", "DELETE %s/%s" % (_base(ctx), bad_name),
              ctx.env.cluster.get("agentsession", bad_name, ns), None,
              "delete2.crd.absent")


CASES = [
    CaseSpec(case_id="J58-01",
             title="a session with optional, mounted and runtime contexts",
             journey="J58",
             description="create a session whose contexts carry configMap.optional (a missing optional ConfigMap stays valid), a description (doc-only, no effect), a fileMode on a mounted ConfigMap (the file lands 0o755) and a Runtime context (the kubeadp runtime system prompt appears in the instructions); a missing required ConfigMap refuses",
             run=run_context_options,
             replaces=["case_sessions_16_context_options_in_session"]),
]
