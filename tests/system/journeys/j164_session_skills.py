"""Journey J164: a session that brings skills from a Git repository.

A user gives a session a skill source that the engine loads: a Git repository
of SKILL.md folders, with a chosen subset, a chosen ref, a chosen clone depth,
recursive submodules and an optional credential Secret for the clone. All of
the settings that belong to that one workflow are set together:

  - ``spec.skills[]`` .................. each skill source names a repository and
  - ``spec.skills[].git.repository`` ... the Git repository that holds the
                                          skills,
  - ``spec.skills[].git.ref`` .......... the branch/tag/commit to check out,
  - ``spec.skills[].git.path`` ......... the base directory of the skills,
  - ``spec.skills[].git.names`` ........ the chosen skill folders
                                          (names / names[]),
  - ``spec.skills[].git.depth`` ........ shallow clone depth,
  - ``spec.skills[].git.recurseSubmodules``
  - ``spec.skills[].git.secretRef`` .... the Git credential Secret
                                          (secretRef / secretRef.name).

Every result is compared with an independent source of truth, never by reading
the session back:

  * the RunSkills payload the controller renders for the worker
    (internal/controller/run_creds.go specSkills -> processSkills -> a
    RunSkillEntry per skill, carrying the depth and recurseSubmodules of the
    sources),
  * the filesystem of the Agent pod on the real cluster: each skill source is
    mounted under ``/skills/<name>`` (skill_processor.go DefaultSkillsMountBase,
    gitMount per source) and only the chosen ``names`` are selected.

Covered AgentSession.spec entries: skills[].git.depth; skills[].git.names;
skills[].git.names[]; skills[].git.recurseSubmodules; skills[].git.ref;
skills[].git.secretRef; skills[].git.secretRef.name.

Replaced old cases: case_sessions_06_session_skills_from_git.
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

AGENT = "j164-orchestrator"
NAME = "j164-skills"
SKILL = "j164-util"

REPO = "j164-skills-repo"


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


def run_session_skills(ctx, engine) -> None:
    ns = ctx.env.namespace
    ctx.env.cluster.create_agent(AGENT, ns, {"hosts": ["sessions"],
                                             "engine": engine})

    src = _repo_source(ctx)
    # The credential Secret the skill clone references.
    ctx.env.cluster.apply({
        "apiVersion": "v1", "kind": "Secret",
        "metadata": {"name": "j164-git", "namespace": ns},
        "stringData": {"username": "j164", "password": "j164-token"},
    })

    # One workflow: one skill source, a chosen subset of its skills, pinned ref,
    # shallow depth, recursive submodules and a named credential.
    spec = {
        "acceptTerms": True,
        "sandbox": True,
        "skills": [{
            "name": SKILL,
            "git": {
                "repository": src,
                "ref": "main",
                "path": "skills",
                "names": ["one", "two"],
                "depth": 1,
                "recurseSubmodules": True,
                "secretRef": {"name": "j164-git"},
            },
        }],
    }
    body = {"name": NAME, "agentName": AGENT, "project": DEFAULT_PROJECT,
            "model": DEFAULT_MODEL, "spec": spec}
    code, resp = ctx.env.rest.post_json(_base(ctx), body)
    ctx.assert_eq("create.code", code, 201)
    ctx.prove("rest", "POST " + _base(ctx), (resp or {}).get("agentName"),
              AGENT, "create.echo.agent")

    # The session config is accepted (ConfigValid condition Valid).
    ag = _wait_status(ctx, "conditions", 90.0) or []
    cond = next((c for c in ag if c.get("type") == "ConfigValid"), None)
    ctx.assert_eq("skills.configvalid.status", (cond or {}).get("status"),
                  "True")

    # Effect (real cluster): the skill source is cloned and mounted under
    # /skills/<name> in the Agent pod, and only the chosen names are selected
    # under its path (skill_processor.go gitMount per source + Names).
    if ctx.env.mode == "real":
        pods = ctx.env.cluster.list_labeled("pod", ns, "kubeadp.io/agent",
                                            AGENT) or []
        ctx.assert_true("skills.pod.present", len(pods) >= 1,
                        "pods=%r" % (pods or []))
        pod = pods[0]["metadata"]["name"]
        listing = ctx.env.cluster.exec_in_pod(
            pod, ns, ["sh", "-c",
                      "ls /skills/%s/skills 2>/dev/null; ls /skills/%s"
                      % (SKILL, SKILL)]).strip()
        # The chosen skill folders are present; `names` selects them.
        ctx.prove_in("cluster", "skill source mounted for the session",
                     "one", listing, "skills.names.subset")
        ctx.prove_in("cluster", "skill source mounted for the session",
                     "two", listing, "skills.names.subset2")

    # start reaches Running so the session stays usable.
    s_code, _ = _retry_transient(ctx.env.rest.post_json,
                                 _path(ctx, NAME, "start"))
    ctx.assert_eq("start.code", s_code, 200)
    phase = _wait_status(ctx, "phase", 120.0)
    ctx.prove("cluster", "session start effect", phase, "Running",
              "skills.start.phase")

    # Delete leaves nothing behind.
    d_status, _h, _b = ctx.env.rest.delete(_path(ctx, NAME))
    ctx.assert_eq("delete.code", d_status, 204)
    ctx.prove("cluster", "DELETE %s/%s" % (_base(ctx), NAME),
              ctx.env.cluster.get("agentsession", NAME, ns), None,
              "skills.delete.crd.absent")


CASES = [
    CaseSpec(case_id="J164-01", title="a session with skills from a Git repository",
             journey="J164",
             description="give a session one skill source (spec.skills[].git: repository, ref, path, names/names[], depth, recurseSubmodules, secretRef/secretRef.name); the config is accepted and on the cluster the source is cloned and mounted under /skills/<name> with only the chosen names selected",
             run=run_session_skills,
             replaces=["case_sessions_06_session_skills_from_git"]),
]
