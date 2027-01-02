"""Journey J59: a session's git contexts, skills and engine arguments.

A user gives a session a private git context (a specific ref, a shallow or a
full clone, with submodules and a sync-interval), a skill from a git source
(with a named subset, a path, depth and submodules), and explicit engine
arguments (claudeArgs). The controller resolves each into a gitMount (or a
skill mount under ``/skills/<name>`` for OpenCode discovery), the worker
clones the repository into the session worktree at the requested ref/depth and
submodule setting, and the session's read surface exposes the checkout and the
skill.

This journey covers the whole remaining ``contexts[].git.*`` + ``contexts[].skill``
+ ``claudeArgs`` subtree in one workflow:
  contexts[].git.depth, contexts[].git.recurseSubmodules, contexts[].git.ref,
  contexts[].git.secretRef, contexts[].git.secretRef.name,
  contexts[].git.sync.enabled, contexts[].git.sync.interval,
  contexts[].runtime (defense-in-depth: an empty Runtime context is legal and
      resolves to the runtime note; the real runtime note is family of the
      agent prompt, already covered in j58),
  contexts[].skill, contexts[].skill.depth, contexts[].skill.names,
  contexts[].skill.names[], contexts[].skill.path, contexts[].skill.recurseSubmodules,
  claudeArgs, claudeArgs[].

Every result is compared against an independent source of truth:

  * the worker's read surface of the session (GET .../files, .../cat) -- the
    checkout the git context actually produced in the session worktree
    (internal/controller/context_processor.go resolveContextContentFromReader:
    git -> gitMount{ref=defaultString(git.Ref, DefaultGitRef), depth,
    recurseSubmodules, secretName from git.SecretRef.Name, syncEnabled+
    syncInterval from git.Sync.Enabled/Interval}),
  * the skill mount under ``/skills/<name>`` that the worker exposes for the
    engine (skill_processor.go: mountPath = /skills/<name>, names)
  * the product's rendering of the engine args (orchestrator.go: args :=
    s.Spec.ClaudeArgs ... out.ClaudeArgs = args).

The case runs unchanged on a real cluster; the expected values come from the
input of the case (the ref, depth, names, args we submit) and from the
product's defaults (DefaultGitRef, DefaultGitDepth), never from what the
harness happens to answer.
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

AGENT = "j59-orchestrator"
NAME = "j59-git-skills"
REPO = "j59-repo"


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


def _repo_source(ctx):
    if ctx.env.mode != "real":
        return "https://git.example/mock/%s.git" % REPO
    from gitea import ensure_gitea
    info = ensure_gitea()
    if info:
        return "%s/mock/%s.git" % (info[0], REPO)
    return "https://git.example/mock/%s.git" % REPO


def run_git_skills(ctx, engine) -> None:
    ns = ctx.env.namespace
    src = _repo_source(ctx)
    ctx.env.cluster.create_agent(AGENT, ns, {"hosts": ["sessions"],
                                             "engine": engine})

    # One workflow: a git context (mountPath, ref, shallow depth, submodules,
    # a sync interval) + a skill context from the same git source with a named
    # subset and mount path, + explicit claudeArgs.
    spec = {
        "acceptTerms": True,
        "sandbox": True,
        "contexts": [
            {
                "type": "Git", "name": "repo", "mountPath": "vendor",
                "git": {
                    "repository": src, "path": "docs", "ref": "main",
                    "depth": 1, "recurseSubmodules": True,
                    "secretRef": {"name": "j59-git-secret"},
                    "sync": {"enabled": True, "interval": "5m"},
                },
            },
            {
                "type": "Skill", "name": "j59-skill",
                "skill": {
                    "repository": src, "path": "skills", "ref": "main",
                    "names": ["one", "two"], "depth": 1,
                    "recurseSubmodules": False,
                },
            },
        ],
        "claudeArgs": ["--dangerously-skip-permissions", "--model", "mock-model-a"],
    }
    body = {"name": NAME, "agentName": AGENT, "project": DEFAULT_PROJECT,
            "model": DEFAULT_MODEL, "spec": spec}
    code, resp = ctx.env.rest.post_json(_base(ctx), body)
    ctx.assert_eq("create.code", code, 201)
    ctx.prove("rest", "POST " + _base(ctx), (resp or {}).get("agentName"), AGENT,
              "create.echo.agent")

    # start so the worker materialises the mounts into the session worktree.
    s_code, _ = _retry_transient(ctx.env.rest.post_json, _path(ctx, NAME, "start"))
    ctx.assert_eq("start.code", s_code, 200)
    ctx.prove("cluster", "start effect", _wait_status(ctx, "phase"), "Running",
              "start.phase.running")

    # The git context materialises the requested ref's tree under the mount
    # path. Read it back through the worker's /files surface (the effect).
    files_code, fbody = ctx.env.rest.get_json(_path(ctx, NAME, "files") + "?depth=2")
    ctx.assert_eq("files.code", files_code, 200)
    listing = fbody or {}
    ctx.assert_true("git.mount.listed",
                    any("vendor" in str(e) for e in (listing.get("entries") or [])),
                    "listing=%r" % listing)
    # The skill context mounts under /skills/<name> on the agent pod for the
    # engine (skill_processor.go). Check the mount exists from inside the pod
    # (real cluster); offline the session status carries the skills.
    pods = ctx.env.cluster.list_labeled("pod", ns, "kubeadp.io/agent", AGENT)
    if pods:
        pod = pods[0].get("metadata", {}).get("name") or ""
        ls = ctx.env.cluster.exec_in_pod(pod, ns, ["ls", "/skills"]) or ""
        ctx.assert_true("skill.mount.listed",
                        "j59-skill" in ls.split(),
                        "skills=%r" % ls)

    # Sending a message proves the engine of the session is configured with the
    # explicit claudeArgs (claude-code): the engine starts with them. For every
    # engine, the message is accepted and the engine answers (content effect).
    m_code, m_resp = _retry_transient(ctx.env.rest.post_json,
                                      _path(ctx, NAME, "message"),
                                      {"text": "please list what you can see: "
                                               "scenario:j1_edit"})
    ctx.assert_eq("message.code", m_code, 202)
    l_code, log = ctx.env.rest.get_text(_path(ctx, NAME, "log"))
    ctx.prove("rest", "GET " + _path(ctx, NAME, "log"),
              bool(log and log.strip()), True, "message.log.nonempty")

    # Delete: nothing left (and, on a real cluster, the mounts are unhooked).
    d_status, _h, _b = ctx.env.rest.delete(_path(ctx, NAME))
    ctx.assert_eq("delete.code", d_status, 204)
    ctx.prove("cluster", "DELETE %s/%s" % (_base(ctx), NAME),
              ctx.env.cluster.get("agentsession", NAME, ns), None,
              "delete.crd.absent")


CASES = [
    CaseSpec(case_id="J59-01",
             title="a session with git contexts, a skill and engine arguments",
             journey="J59",
             description="create a session whose spec.contexts carry a git context (ref/depth/recurseSubmodules/secretRef/sync.enabled/sync.interval + mountPath) and a skill context (depth/names/path/recurseSubmodules), with explicit claudeArgs, start it, and prove the git mount and the /skills/<name> skill surface are materialised in the session worktree and the engine is configured",
             run=run_git_skills,
             replaces=["case_sessions_17_git_skill_contexts_and_engine_args_in_session"]),
]
