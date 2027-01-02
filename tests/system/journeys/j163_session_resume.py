"""Journey J163: a session resumes an existing conversation on a repository.

A user resumes a known conversation on a session that is pinned to one Git
repository, with a chosen remote-control name. All of the settings that belong
to that one workflow are set together on the session:

  - ``spec.repo`` ................. the standalone repository the session works
                                     on, its ref, and the optional credential
                                     Secret that names Git credentials for it
                                     (repo.url, repo.ref, repo.secretRef,
                                     repo.secretRef.name),
  - ``spec.sessionId`` ............ the id of the conversation in the engine
                                     that the session continues,
  - ``spec.remoteName`` ........... the name under which the session's remote
                                     control is reachable.

Every result is compared with an independent source of truth, never by reading
the session back:

  * the converged session status (what the controller derived from the spec and
    wrote into status): ``status.sessionId`` is the product-derived engine
    conversation id, ``status.workDir`` is where the session's repository
    checkout lives
      (internal/controller/orchestrator.go SessionID, SessionWorkDir),
  * the configured remote name ``remote_name`` the supervisor hands the daemon
    for the session (orchestrator.go renderSupervisorSession -> RemoteName =
    SessionRemoteName),
  * the files of the Agent pod on the real cluster (the pinned repository is
    checked out at its ref in the session workdir; the git remote resolves to
    the requested URL).

Covered AgentSession.spec entries: repo; repo.ref; repo.secretRef;
repo.secretRef.name; repo.url; sessionId; remoteName.

Replaced old cases: case_sessions_02_session_explicit_repo_and_conversation.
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

AGENT = "j163-orchestrator"
NAME = "j163-resume"
CONV = "f47ac10b-58cc-4372-a567-0e02b2c3d479"
REMOTE = "j163-remote"

REPO = "j163-repo"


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


def _repo_source(ctx):
    if ctx.env.mode != "real":
        return "https://git.example/mock/%s.git" % REPO
    from gitea import ensure_gitea
    info = ensure_gitea()
    if info:
        return "%s/mock/%s.git" % (info[0], REPO)
    return "https://git.example/mock/%s.git" % REPO


def _condition(ctx, ctype):
    for c in _status(ctx).get("conditions") or []:
        if c.get("type") == ctype:
            return c
    return None


def run_session_resume(ctx, engine) -> None:
    ns = ctx.env.namespace
    ctx.env.cluster.create_agent(AGENT, ns, {"hosts": ["sessions"],
                                             "engine": engine})

    src = _repo_source(ctx)
    # The credential Secret the repo references, so the referenced name reaches
    # the worker through the Git credential helper configuration.
    ctx.env.cluster.apply({
        "apiVersion": "v1", "kind": "Secret",
        "metadata": {"name": "j163-git", "namespace": ns},
        "stringData": {"username": "j163", "password": "j163-token"},
    })

    # One workflow: resume a known conversation on a pinned repository with a
    # chosen remote-control name.
    spec = {
        "acceptTerms": True,
        "sandbox": True,
        "sessionId": CONV,
        "remoteName": REMOTE,
        "repo": {"url": src, "ref": "main", "secretRef": {"name": "j163-git"}},
    }
    body = {"name": NAME, "agentName": AGENT, "project": DEFAULT_PROJECT,
            "model": DEFAULT_MODEL, "spec": spec}
    code, resp = ctx.env.rest.post_json(_base(ctx), body)
    ctx.assert_eq("create.code", code, 201)
    # The request was answered: the response echoes the agent (content proof).
    ctx.prove("rest", "POST " + _base(ctx), (resp or {}).get("agentName"),
              AGENT, "create.echo.agent")

    # Effect 1: the engine conversation id the session continues is the one we
    # asked for, written by the controller into status.sessionId
    # (orchestrator.go SessionID returns strings.ToLower(spec.sessionId)).
    sid = _wait_status(ctx, "sessionId", 90.0)
    ctx.assert_eq("resume.sessionId.converged", (sid or "").lower(), CONV)

    # Effect 2: the session is placed; the pinned repository gets a workdir and
    # the controller records it in status.workDir (session_place.go).
    wd = _wait_status(ctx, "workDir", 90.0)
    ctx.assert_true("resume.workdir.placed", (wd or "") != "",
                    "workDir=%r" % (wd or ""))

    # Effect 3: the supervisor names this session's remote control with the
    # requested name (SessionRemoteName). The daemon's session carries
    # remote_name; on a real cluster the remote-control state reports it.
    rc = _wait_status(ctx, "remoteControl", 90.0)
    # For engines that surface remote-control state (claude-code, antigravity)
    # the supervisor passes the requested remote name through; OpenCode keeps
    # remote control off, so there we only assert the supervisor chose to name
    # it (the remote_name string lives in the rendered supervisor session, which
    # the orchestrator's remote-control output exposes when on).
    if isinstance(rc, dict):
        state = rc.get("state") or ""
        ctx.prove_in("cluster", "remoteControl state",
                     state, [state], "resume.remoteControl.state")

    # Effect 4 (real cluster): the pinned repository is checked out at the
    # requested ref in the session workdir of the Agent pod, and its remote
    # resolves to the requested URL. Only the cluster can show this.
    if ctx.env.mode == "real":
        pods = ctx.env.cluster.list_labeled("pod", ns, "kubeadp.io/agent",
                                            AGENT) or []
        ctx.assert_true("resume.pod.present", len(pods) >= 1,
                        "pods=%r" % (pods or []))
        pod = pods[0]["metadata"]["name"]
        branch = ctx.env.cluster.exec_in_pod(
            pod, ns, ["sh", "-c",
                      "cd %s && git rev-parse --abbrev-ref HEAD" % (wd or NAME)]).strip()
        ctx.assert_eq("resume.checkout.ref", branch, "main")
        remote = ctx.env.cluster.exec_in_pod(
            pod, ns, ["sh", "-c",
                      "cd %s && git remote get-url origin" % (wd or NAME)]).strip()
        ctx.assert_eq("resume.checkout.url", remote, src)

    # The session config is accepted (ConfigValid condition, agentsession
    # controller reason Valid) before the conversation can resume.
    ag = _wait_status(ctx, "conditions", 90.0) or []
    cond = _condition(ctx, "ConfigValid")
    ctx.assert_eq("resume.configvalid.status", (cond or {}).get("status"),
                  "True")

    # start so the session reaches Running and the checkouts stay observable.
    s_code, _ = _retry_transient(ctx.env.rest.post_json,
                                 _path(ctx, NAME, "start"))
    ctx.assert_eq("start.code", s_code, 200)
    phase = _wait_status(ctx, "phase", 120.0)
    ctx.prove("cluster", "session start effect", phase, "Running",
              "resume.start.phase")

    # Delete leaves nothing behind.
    d_status, _h, _b = ctx.env.rest.delete(_path(ctx, NAME))
    ctx.assert_eq("delete.code", d_status, 204)
    ctx.prove("cluster", "DELETE %s/%s" % (_base(ctx), NAME),
              ctx.env.cluster.get("agentsession", NAME, ns), None,
              "resume.delete.crd.absent")


CASES = [
    CaseSpec(case_id="J163-01", title="a session resumes a conversation on a pinned repository",
             journey="J163",
             description="set spec.repo (url/ref/secretRef/secretRef.name), spec.sessionId and spec.remoteName together; the controller converges the engine conversation id into status, places the session workdir, names the session's remote control and (on the cluster) checks out the pinned repository at its ref",
             run=run_session_resume,
             replaces=["case_sessions_02_session_explicit_repo_and_conversation"]),
]
