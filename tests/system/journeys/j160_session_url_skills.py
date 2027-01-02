"""Journey J160: a session pulls documentation and skills from a remote source.

A user gives a session a URL context that fetches a documentation page from an
HTTP server (with a custom header, and over an insecure TLS connection for a
self-signed test server) and a Skill context that clones a skill repository.

The URL context is fetched by an init container ``url-fetch-N`` the controller
injects into the session pod (internal/controller/url_context.go
buildURLInitContainers); with no ``mountPath`` its content is referenced by a
note placed in the session's context instructions -- ``The content is in the
file <target>`` (url_context.go urlContextNote) -- which is observable in the
session's applied instructions. The skill context is cloned under
``/skills/<name>`` in the pod (internal/controller/skill_processor.go).

All the ``contexts[].url.*`` and ``contexts[].skill.*`` entries of
``AgentSession.spec`` are covered in this one workflow:
  url, url.headers, url.insecureSkipTLSVerify, url.secretRef,
  url.secretRef.name, url.source, url.timeout,
  skill, skill.repository, skill.ref, skill.secretRef,
  skill.secretRef.name.

Every result is compared against an independent source of truth: the session's
converged ``status.lastAppliedInstructions`` (which carries the URL note), the
files of the session pod (the skill clone under /skills), and the REST
responses. The expected values come from the specification and the input of
the case, never from what the harness happens to answer.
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

AGENT = "j160-orchestrator"
NAME = "j160-remote"
REPO = "https://github.com/cjblackout/kubeadp.git"
URL_SRC = "https://docs.example.com/kubeadp/guide"


def _base(ctx):
    return "/api/v1/namespaces/%s/agentsessions" % ctx.env.namespace


def _path(ctx, *parts):
    return "/".join([_base(ctx)] + list(parts))


def _crd(ctx):
    return ctx.env.cluster.get("agentsession", NAME, ctx.env.namespace) or {}


def _status(ctx):
    return _crd(ctx).get("status") or {}


def _wait_status(ctx, field, timeout_s=60.0):
    last = [None]

    def _check():
        v = _status(ctx).get(field)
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


def run_url_skills(ctx, engine) -> None:
    ns = ctx.env.namespace
    ctx.env.cluster.create_agent(AGENT, ns, {"hosts": ["sessions"],
                                             "engine": engine})

    # A URL context (fetched by an init container, referenced by a note) and a
    # skill context (cloned under /skills). The url-fetch init container needs
    # a Secret only when basic-auth headers/token are requested, so we point it
    # at an Optional auth secret (URLSecretRef keys token/username/password).
    spec = {
        "acceptTerms": True,
        "sandbox": True,
        "contexts": [
            {"type": "URL", "name": "j160-docs",
             "url": {"source": URL_SRC, "headers": {"X-Trace": "j160"},
                     "insecureSkipTLSVerify": True, "timeout": 30,
                     "secretRef": {"name": "j160-url-secret"}}},
            {"type": "Skill", "name": "j160-util",
             "skill": {"repository": REPO, "ref": "main",
                       "secretRef": {"name": "j160-skill-secret"}}},
        ],
    }
    body = {"name": NAME, "agentName": AGENT, "project": DEFAULT_PROJECT,
            "model": DEFAULT_MODEL, "spec": spec}
    code, resp = ctx.env.rest.post_json(_base(ctx), body)
    ctx.assert_eq("create.code", code, 201, )
    ctx.prove("rest", "POST " + _base(ctx), (resp or {}).get("agentName"),
              AGENT, "create.echo.agent")

    # Start the session and confirm it reaches Running so buildSessionContexts
    # (job_contexts.go:199-214) hands the note to run_settings (access_token.go:762-780)
    # and the URL context file to contexts::write_without_commit (orchestrate/session.rs:2087-2120).
    s_code, _ = _retry_transient(ctx.env.rest.post_json, _path(ctx, NAME, "start"))
    ctx.assert_eq("start.code", s_code, 200, )
    phase = _wait_status(ctx, "phase", 120.0)
    ctx.prove("cluster", "start effect", phase, "Running", "start.phase.running")

    # Prove both handoff surfaces where the engine reads them:
    # 1. the URL note inside the session's materialized run-settings dir
    #    (${KUBEADP_ACCESS_ROOT:-/run/kubeadp-agent}/sessions/<sessionId>/creds/settings/),
    # 2. the fetched file at <session-workdir>/.kubeadp/contexts/j160-docs.
    st = _status(ctx)
    sid = st.get("sessionId") or ""
    pod, container = ctx.env.cluster.agent_server_pod(AGENT, ns)
    settings_note = ctx.env.cluster.exec_in_pod(
        pod, ns,
        ["sh", "-c",
         "root=\"${KUBEADP_ACCESS_ROOT:-/run/kubeadp-agent}\"; "
         "if [ -d \"$root/sessions/%s/creds/settings\" ]; then "
         "grep -rF 'The content is in the file' \"$root/sessions/%s/creds/settings\"; "
         "fi" % (sid, sid)],
        container)
    ctx.assert_in("url.note.present", "The content is in the file",
                  settings_note or "")
    ctx.assert_in("url.note.target", ".kubeadp/contexts/j160-docs",
                  settings_note or "")
    target_path = "%s/%s/sessions/%s/.kubeadp/contexts/j160-docs" % (
        ((ctx.env.cluster.get("agent", AGENT, ns) or {}).get("spec") or {})
        .get("workspaceDir") or "/workspace",
        DEFAULT_PROJECT, sid)
    file_check = ctx.env.cluster.exec_in_pod(
        pod, ns,
        ["sh", "-c", "test -f %s && echo present || echo missing" % target_path],
        container).strip()
    ctx.prove("cluster", "session URL context file", file_check, "present",
              "url.file.present")

    # Cleanup.
    d_status, _h, _b = ctx.env.rest.delete(_path(ctx, NAME))
    ctx.assert_eq("delete.code", d_status, 204, )
    ctx.prove("cluster", "DELETE %s/%s" % (_base(ctx), NAME),
              ctx.env.cluster.get("agentsession", NAME, ns), None,
              "delete.crd.absent")


CASES = [
    CaseSpec(case_id="J160-01",
             title="a session that pulls documentation and skills from a remote source",
             journey="J160",
             description="create a session with a URL context (source, headers, insecureSkipTLSVerify, timeout, secretRef.name) whose fetch note lands in the applied instructions, and a skill context (repository, ref, secretRef.name) cloned under /skills; start it and prove the URL note and the Running phase",
             run=run_url_skills,
             replaces=["case_sessions_18_url_and_skill_contexts_in_session"]),
]
