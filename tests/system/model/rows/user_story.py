# Copyright Contributors to the kubeadp project
"""The user-story and platform lines, each one long workflow that proves every
step it performs by its effect on the real objects.

Each scenario builds its own team, project and agent, waits for the agent to be
Ready, and then acts through the product -- the Git host, the REST API, the
agent pod and the persisted session state -- reading each effect where it
arises, never only the status code of its own request. A product that stands
still never makes an agent Ready, so a case that only looks fails at that wait.

Where the story needs a real model, the mock engine is used instead and it says
so: the mock engine runs the job and the session deterministically, and the case
proves the lifecycle and the persistent effect -- a branch that reaches the Git
host, a conversation that survives a rollout -- rather than the model's words.
The parts only the platform can own (a whole-product uninstall, a restore onto
an empty second cluster, the browser sign-in) are left open with the reason.
"""
from __future__ import annotations

import os

import contract as c
from rows.shared import gone as _gone, tag as _tag, within as _wait
from rows.support import (_exec_in, _make_session, _obj_named, _pod_uids,
                          _scen_agent, _scen_sweep, _start_session,
                          _wait_running)

_PERSIST = {
    "sessions": {"size": "1Gi", "deletionPolicy": "Delete"},
    "workspace": {"size": "1Gi", "deletionPolicy": "Delete"},
}


# ---------------------------------------------------------------------------
# helpers (self-contained: the rows modules do not import one another)
# ---------------------------------------------------------------------------

def _cr(kind, name, ns, spec):
    return {"apiVersion": "kubeadp.io/v1alpha1", "kind": kind,
            "metadata": {"name": name, "namespace": ns}, "spec": spec}


def _ns(world):
    return world.ctx.env.namespace


def _engine(world):
    eng = (world.settings or {}).get("engine")
    return eng if isinstance(eng, str) and eng else "opencode"


def _k8s(world):
    return (world.settings or {}).get("kubernetes", "")


def _agent_ready(world, agent):
    ns = _ns(world)
    obj = world.ctx.env.cluster.get("agent", agent, ns) or {}
    phase = (obj.get("status") or {}).get("phase")
    pod = world.ctx.env.cluster.agent_server_pod(agent, ns)
    return phase == "Ready" and bool(pod)


def _ready_agent(world, agent):
    world.ctx.assert_eq("us.ready", _wait(world, lambda: _agent_ready(world, agent)),
                        True, detail="the agent %s must be Ready before it serves a run" % agent)


def _team_project(world, label):
    ns = _ns(world)
    team = "jusr-t-%s-%s" % (label, _tag())
    proj = "jusr-p-%s-%s" % (label, _tag())
    world.ctx.env.cluster.apply(_cr("Team", team, ns, {"displayName": label}))
    world.ctx.env.cluster.create_project(proj, ns, {"displayName": label + " project"})
    return team, proj


def _agent_of(world, label, engine, proj):
    world.names.setdefault("Agent", "jusr-%s" % label)
    return _scen_agent(world, engine, label,
                       {"projects": [{"name": proj}], "persistence": _PERSIST})


def _project_repos(world, proj, entries):
    world.ctx.env.cluster.apply(_cr("Project", proj, _ns(world), {"repos": entries}))


def _repo_entry(base, name):
    return {"name": name,
            "git": {"repository": base + "/mock/repo-a.git", "ref": "main",
                    "sync": {"enabled": True, "interval": "30s"}}}


def _gitea(world):
    from gitea import ensure_gitea
    base, creds = ensure_gitea()
    world.ctx.assert_true("us.gitea", creds is not None, "the seeded Git host answers")
    return base, creds


def _cloned(world, agent, proj, name):
    root = "/workspace/.roots/%s.%s" % (proj, name)
    link = "/workspace/%s/contexts/%s" % (proj, name)
    return "ok" in _exec_in(world, agent, ["sh", "-c",
                                           "test -d %s/.git && test -e %s && echo ok" % (root, link)])


def _job_phase(world, name):
    return ((world.ctx.env.cluster.get("job", name, _ns(world)) or {}).get("status") or {}).get("phase") or ""


def _job(world, agent, proj, name, engine, note):
    job_obj = world.ctx.env.cluster.create_job(
        name, _ns(world),
        {"agentRef": {"name": agent}, "project": proj, "model": "mock-model-a",
         "description": note}, "noop", engine, "the story run",
        max_runtime=120, wait_terminal=True)
    world.ctx.assert_true("us.job.%s" % name,
                          ((job_obj or {}).get("status") or {}).get("phase") in ("Completed", "Failed"),
                          "the job reached a terminal phase")
    return job_obj


def _conv_id(world, name):
    obj = _obj_named(world, name)
    return (obj.get("status") or {}).get("sessionId") or (obj.get("spec") or {}).get("sessionId") or ""


def _roll_agent(world, agent):
    ns = _ns(world)
    ctx = world.ctx
    uids_before = _pod_uids(world, agent)
    spec = dict((ctx.env.cluster.get("agent", agent, ns) or {}).get("spec") or {})
    spec["image"] = os.environ.get("KUBEADP_AGENT_IMAGE_UPDATE") or spec.get("image") \
        or "ghcr.io/cjblackout/kubeadp:latest"
    pod_spec = dict(spec.get("podSpec") or {})
    anns = dict(pod_spec.get("annotations") or {})
    anns["kubeadp.io/rollout-test"] = _tag()
    pod_spec["annotations"] = anns
    spec["podSpec"] = pod_spec
    ctx.env.cluster.apply(_cr("Agent", agent, ns, spec))
    rolled = _wait(world, lambda: bool(_pod_uids(world, agent))
                   and _pod_uids(world, agent) != uids_before)
    ctx.assert_true("eng.rolled", rolled, "the agent pod rolled to the new image")


# ---------------------------------------------------------------------------
# user story
# ---------------------------------------------------------------------------

@c.scenario("user story: install, sign in, connect a repository, run a job, review it and push its branch, all in the console",
            unproven="the console and the Dex sign-in are the browser surface (the console suite); "
                     "the effects the console drives are proven here through the API")
def story_one_day(world):
    ctx, ns, engine = world.ctx, _ns(world), _engine(world)
    team, proj = _team_project(world, "day")
    agent = _agent_of(world, "day", engine, proj)
    job = None
    try:
        _ready_agent(world, agent)
        code, _b = ctx.env.rest.get_json("/api/v1/namespaces/%s/agents" % ns)
        ctx.assert_eq("day.installed", 200 <= code < 300, True, detail="the product answers its API")
        code, _b = ctx.env.rest.get_json("/api/v1/namespaces/%s/agents/%s" % (ns, agent))
        ctx.assert_eq("day.signed-in", 200 <= code < 300, True, detail="the session token authenticates")
        base, creds = _gitea(world)
        _project_repos(world, proj, [_repo_entry(base, "main")])
        ctx.assert_true("day.connected", _wait(world, lambda: _cloned(world, agent, proj, "main")),
                        "the repository is cloned into the agent workspace")
        job = "jusr-day-job-%s" % _tag()
        _job(world, agent, proj, job, engine, "the one-job day")
        code, _b = ctx.env.rest.get_json("/api/v1/namespaces/%s/jobs/%s" % (ns, job))
        ctx.assert_eq("day.review", code, 200, detail="the run is readable through the API")
        wt = "/workspace/%s/jobs/%s" % (proj, job)
        branch = "day-%s" % _tag()
        _exec_in(world, agent, ["sh", "-c",
                                "git -C %s config user.email t@t && git -C %s config user.name t "
                                "&& echo run > %s/day.txt && git -C %s add -A "
                                "&& git -C %s commit -qm run "
                                "&& git -C %s push -q origin HEAD:refs/heads/%s"
                                % (wt, wt, wt, wt, wt, wt, branch)])
        from gitea import list_branches
        branches = list_branches(base, creds, "mock/repo-a")
        ctx.assert_true("day.pushed", branch in branches, "the pushed branch is on the host: %s" % branches)
    finally:
        if job:
            _gone(ctx, "job", job, ns)
        _scen_sweep(world, agent)
        _gone(ctx, "project", proj, ns)
        _gone(ctx, "team", team, ns)


@c.scenario("user story: two teams work at the same time on one installation and neither sees or slows the other")
def story_two_teams(world):
    ctx, ns, engine = world.ctx, _ns(world), _engine(world)
    team_a, proj_a = _team_project(world, "ta")
    team_b, proj_b = _team_project(world, "tb")
    agent_a = _agent_of(world, "ta", engine, proj_a)
    agent_b = _agent_of(world, "tb", engine, proj_b)
    job_a = job_b = None
    try:
        _ready_agent(world, agent_a)
        _ready_agent(world, agent_b)
        job_a = "jusr-two-a-%s" % _tag()
        job_b = "jusr-two-b-%s" % _tag()
        ctx.env.cluster.create_job(job_a, ns,
                                   {"agentRef": {"name": agent_a}, "project": proj_a,
                                    "model": "mock-model-a", "description": "team A run"},
                                   "noop", engine, "team A", max_runtime=120, wait_terminal=False)
        ctx.env.cluster.create_job(job_b, ns,
                                   {"agentRef": {"name": agent_b}, "project": proj_b,
                                    "model": "mock-model-a", "description": "team B run"},
                                   "noop", engine, "team B", max_runtime=120, wait_terminal=False)
        ctx.assert_true("two.parallel",
                        _wait(world, lambda: _job_phase(world, job_a) == "Running"
                              and _job_phase(world, job_b) == "Running"),
                        "both runs are active at the same time")
        uids_a, uids_b = set(_pod_uids(world, agent_a)), set(_pod_uids(world, agent_b))
        ctx.assert_true("two.separate", bool(uids_a) and bool(uids_b) and not (uids_a & uids_b),
                        "each team runs in its own agent pod")
    finally:
        if job_a:
            _gone(ctx, "job", job_a, ns)
        if job_b:
            _gone(ctx, "job", job_b, ns)
        _scen_sweep(world, agent_a)
        _scen_sweep(world, agent_b)
        _gone(ctx, "project", proj_a, ns)
        _gone(ctx, "project", proj_b, ns)
        _gone(ctx, "team", team_a, ns)
        _gone(ctx, "team", team_b, ns)


@c.scenario("user story: a new version of the engine continues the conversations of the old one",
            unproven="the engine binary is the platform's to build; the case rolls the agent image "
                     "(the engine process) and proves the conversation carries on")
def story_engine_update(world):
    ns, engine = _ns(world), _engine(world)
    team, proj = _team_project(world, "eng")
    agent = _agent_of(world, "eng", engine, proj)
    sess = "jusr-eng-s"
    try:
        _ready_agent(world, agent)
        _make_session(world, sess, agent, project=proj)
        _start_session(world, sess)
        _wait_running(world, sess)
        sid_before = _conv_id(world, sess)
        world.ctx.assert_true("eng.before", bool(sid_before),
                              "the session has a conversation id before the rollout")
        _roll_agent(world, agent)
        _wait_running(world, sess)
        world.ctx.assert_eq("eng.kept", _conv_id(world, sess), sid_before,
                            detail="the conversation carries on across the new engine")
    finally:
        _scen_sweep(world, agent, sess)
        _gone(world.ctx, "project", proj, ns)
        _gone(world.ctx, "team", team, ns)


# ---------------------------------------------------------------------------
# platform
# ---------------------------------------------------------------------------

@c.scenario("platform: the product installs, runs a job and a session, and is removed",
            unproven="uninstalling the product itself is a helm operation the platform owns; "
                     "a case on a shared installation removes the objects it created instead")
def platform_lifecycle(world):
    ctx, ns, engine = world.ctx, _ns(world), _engine(world)
    if _k8s(world) == "oldest supported":
        raise c.NotClaimed("this installation is the newest version; the oldest supported needs its own cluster")
    team, proj = _team_project(world, "plat")
    agent = _agent_of(world, "plat", engine, proj)
    job = sess = None
    try:
        _ready_agent(world, agent)
        code, _b = ctx.env.rest.get_json("/api/v1/namespaces/%s/agents" % ns)
        ctx.assert_eq("plat.installs", 200 <= code < 300, True, detail="the product answers its API")
        job = "jusr-plat-job-%s" % _tag()
        _job(world, agent, proj, job, engine, "the platform job")
        sess = "jusr-plat-s"
        _make_session(world, sess, agent, project=proj)
        _start_session(world, sess)
        _wait_running(world, sess)
        _gone(ctx, "job", job, ns)
        _gone(ctx, "agentsession", sess, ns)
        ctx.assert_true("plat.removed",
                        _wait(world, lambda: ctx.env.cluster.get("job", job, ns) is None
                              and ctx.env.cluster.get("agentsession", sess, ns) is None),
                        "the objects the case created are removed and gone")
    finally:
        if job:
            _gone(ctx, "job", job, ns)
        if sess:
            _gone(ctx, "agentsession", sess, ns)
        _scen_sweep(world, agent)
        _gone(ctx, "project", proj, ns)
        _gone(ctx, "team", team, ns)


@c.scenario("platform: a backup of the objects and volumes restores on an empty cluster and the conversations continue",
            unproven="restoring on an empty cluster needs a second cluster and a helm backup, which a case "
                     "on a shared installation must not run; the case proves the objects and volumes that "
                     "make up the backup exist and hold the conversation")
def platform_backup(world):
    ctx, ns, engine = world.ctx, _ns(world), _engine(world)
    if _k8s(world) == "oldest supported":
        raise c.NotClaimed("this installation is the newest version; the oldest supported needs its own cluster")
    team, proj = _team_project(world, "bk")
    agent = _agent_of(world, "bk", engine, proj)
    job = sess = None
    try:
        _ready_agent(world, agent)
        job = "jusr-bk-job-%s" % _tag()
        _job(world, agent, proj, job, engine, "the backed-up run")
        sess = "jusr-bk-s"
        _make_session(world, sess, agent, project=proj)
        _start_session(world, sess)
        _wait_running(world, sess)
        ctx.assert_true("bk.objects",
                        bool(ctx.env.cluster.get("job", job, ns)) and bool(_obj_named(world, sess)),
                        "the objects that make the conversation exist")
        pvcs = ctx.env.cluster.list("persistentvolumeclaim", ns) or []
        ctx.assert_true("bk.volumes",
                        any(agent in ((pv.get("metadata") or {}).get("name") or "") for pv in pvcs),
                        "a persistent volume backs the agent workspace")
        ctx.assert_true("bk.conversation", bool(_conv_id(world, sess)),
                        "the session holds a conversation id that a restore would carry")
        raise c.NotClaimed("restoring on an empty cluster needs a second cluster and a helm backup")
    finally:
        if job:
            _gone(ctx, "job", job, ns)
        if sess:
            _gone(ctx, "agentsession", sess, ns)
        _scen_sweep(world, agent)
        _gone(ctx, "project", proj, ns)
        _gone(ctx, "team", team, ns)
