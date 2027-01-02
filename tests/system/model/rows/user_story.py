# Copyright Contributors to the kubeadp project
"""The user-story lines: one long workflow each, and every step is proven by
its effect on the real objects, not by the status code of the request that
asked for it.

Each scenario builds its own team, project and agent the way the console
writes them (the REST API and the Agent object), waits for the agent to be
Ready, and then acts only through the product's own ways -- the job actions,
the Git host, the agent pod -- reading each effect where it arises. A
product that stands still never makes an agent Ready, so a case that only
looks fails at that wait.

Where the story needs a model, the mock engine stands in: it runs the job
deterministically and records the conversation it received, so the case
proves the lifecycle and the persistent effect -- a branch that reaches the
Git host, a review that read the diff -- rather than the model's words.
"""
from __future__ import annotations

import base64
import json
import os

import contract as c
from rows.shared import gone as _gone, tag as _tag, within as _wait
from rows.support import _exec_in, _pod_uids, _scen_sweep, _use_gitea

_PERSIST = {
    "sessions": {"size": "1Gi", "deletionPolicy": "Delete"},
    "workspace": {"size": "1Gi", "deletionPolicy": "Delete"},
}


def _ns(world):
    return world.ctx.env.namespace


def _engine(world, engine=None):
    return engine or (world.settings or {}).get("engine") or "opencode"


def _agent_ready(world, agent):
    """The agent is Ready and its server pod exists; a missing pod raises and
    the poll treats it as 'not yet'."""
    cluster = world.ctx.env.cluster
    ns = _ns(world)
    obj = cluster.get("agent", agent, ns) or {}
    phase = (obj.get("status") or {}).get("phase")
    pod = cluster.agent_server_pod(agent, ns)
    return phase == "Ready" and bool(pod)


def _job_path(world, name):
    return "/api/v1/namespaces/%s/jobs/%s" % (_ns(world), name)


def _phase(cluster, name, ns):
    return ((cluster.get("job", name, ns) or {}).get("status") or {}).get("phase") or ""


# ---------------------------------------------------------------------------
# install, sign in, connect a repository, run a job, review it and push its
# branch, all in the console
# ---------------------------------------------------------------------------

LINE_ONE = ("user story: install, sign in, connect a repository, run a job, "
            "review it and push its branch, all in the console")

_PLAN = "# Plan\n\n- step one\n- step two\n- step three\n"


def _install(ctx, world, eng, team, project, agent):
    """The team, the project with its repository and its push credential, and
    the agent, written the way the console writes them."""
    ns, cluster, rest = _ns(world), world.ctx.env.cluster, world.ctx.env.rest
    code, _body = rest.post_json("/api/v1/namespaces/%s/teams" % ns,
                                 {"name": team, "displayName": "Story one"})
    ctx.assert_true("install.team", code in (200, 201), "code=%r" % code)
    got = cluster.get("team", team, ns) or {}
    ctx.prove("Team", "spec", (got.get("spec") or {}).get("displayName"), "Story one",
              label="install.team.name")
    repo = {"name": "main",
            "git": {"repository": world.notes["gitea.base"] + "/mock/repo-a.git",
                    "ref": "main", "sync": {"enabled": True, "interval": "30s"}}}
    code, _body = rest.post_json("/api/v1/namespaces/%s/projects" % ns,
                                 {"name": project,
                                  "spec": {"displayName": "Story one", "repos": [repo],
                                           "credentials": [
                                               {"name": "push-user", "env": "PUSH_USER",
                                                "secretRef": {"name": "cov-git-cred-a",
                                                              "key": "username"}},
                                               {"name": "push-pass", "env": "PUSH_TOKEN",
                                                "secretRef": {"name": "cov-git-cred-a",
                                                              "key": "password"}}]}})
    ctx.assert_true("install.project", code in (200, 201), "code=%r" % code)
    spec = (cluster.get("project", project, ns) or {}).get("spec") or {}
    entry = (spec.get("repos") or [{}])[0]
    ctx.prove("Project", "spec", (entry.get("git") or {}).get("repository"),
              world.notes["gitea.base"] + "/mock/repo-a.git", label="install.repo")
    cluster.create_agent(agent, ns, {"engine": eng, "teamRef": {"name": team},
                                     "projects": [{"name": project}],
                                     "persistence": _PERSIST})
    ctx.assert_true("install.agent",
                    _wait(world, lambda: _agent_ready(world, agent)),
                    "the agent never became Ready")


def _sign_in(ctx, world):
    code, body = world.ctx.env.rest.get_json("/api/v1/namespaces/%s/access/roles" % _ns(world))
    ctx.assert_eq("sign-in.status", code, 200)
    ctx.assert_true("sign-in.roles", bool((body or {}).get("roles")),
                    "the signed-in token lists no role")


def _connect(ctx, world, agent, project):
    cmd = ("test -d /workspace/.roots/%s.main/.git && "
           "test -e /workspace/%s/contexts/main && echo cloned" % (project, project))
    ctx.assert_true("connect.repo",
                    _wait(world, lambda: "cloned" in _exec_in(world, agent, ["sh", "-c", cmd])),
                    "the repository never reached the agent")


def _run(ctx, world, agent, eng, marker):
    job1 = world.ctx.env.create_job("jusr1", eng, "j1_edit", "", agent=agent,
                                    description="scenario:j1_edit %s" % marker,
                                    max_runtime=180, wait_terminal=True)
    name1 = (job1.get("metadata") or {}).get("name") or ""
    status = job1.get("status") or {}
    ctx.assert_eq("run.phase", status.get("phase"), "Completed")
    ctx.prove("job", "files",
              world.ctx.env.pod_fs(job1).read("notes/plan.md") or "", _PLAN,
              label="run.files")
    return job1, name1


def _review(ctx, world, job1, name1, marker):
    cluster = world.ctx.env.cluster
    ns = _ns(world)
    code, _body = world.ctx.env.rest.post_json(_job_path(world, name1) + "/review", {})
    ctx.assert_true("review.requested", code in (200, 201, 202), "code=%r" % code)
    rec = _wait(world, lambda: _review_record(cluster, name1, ns) or None)
    ctx.assert_true("review.recorded", bool(rec), "no review action on the job")
    child = rec["result"].split("review: ", 1)[1].strip()
    ctx.assert_true("review.job",
                    _wait(world, lambda: _phase(cluster, child, ns) in ("Completed", "Failed")),
                    "the review job never finished")
    cjob = cluster.get("job", child, ns) or {}
    rst = cjob.get("status") or {}
    ctx.assert_eq("review.phase", rst.get("phase"), "Completed")
    ctx.prove("Job", "labels",
              (cjob.get("metadata") or {}).get("labels", {}).get("kubeadp.io/reviewed-from"),
              name1, label="review.tag")
    result = rst.get("result") or ""
    ctx.prove_in("job", "result", "Review of job changes (read-only mock review):", result,
                 label="review.read-only")
    ctx.prove_in("job", "result", "step one", result, label="review.content")
    transcript = world.ctx.env.pod_fs(job1).read(".engine.messages.jsonl") or ""
    rline = next((l for l in transcript.splitlines()
                  if "You are reviewing changes produced by kubeadp-agent" in l), "")
    ctx.prove_in("job", "transcript", marker, rline, label="review.saw-prompt")
    ctx.prove_in("job", "transcript", "+# Plan", rline, label="review.saw-diff")
    return child


def _commit(ctx, world, name1):
    cluster = world.ctx.env.cluster
    code, _body = world.ctx.env.rest.post_json(
        _job_path(world, name1) + "/commit", {"message": "story one"})
    ctx.assert_true("commit.requested", code in (200, 201, 202), "code=%r" % code)

    def _done():
        w = ((cluster.get("job", name1, _ns(world)) or {}).get("status") or {}) \
            .get("worker") or {}
        return w.get("branch") and w.get("commit")
    ctx.assert_true("commit.done", _wait(world, _done), "the commit action never landed")
    job = cluster.get("job", name1, _ns(world)) or {}
    w = (job.get("status") or {}).get("worker") or {}
    ctx.prove("worker", "branch", w.get("branch"),
              "job/" + ((job.get("status") or {}).get("jobId") or ""), label="commit.branch")
    ctx.assert_true("commit.commit", bool(w.get("commit")), "no commit named by the product")
    return w.get("branch") or "", w.get("commit") or ""


def _push(ctx, world, agent, eng, project, branch, commit):
    """A run pushes the branch with the credential of the project; the host
    then carries it, at the commit the product named, with the file the run
    wrote -- read from the git host, not from this case."""
    from gitea import _api_request, _auth
    env, base, creds = world.ctx.env, world.notes["gitea.base"], world.notes["gitea.creds"]
    host = base.split("://", 1)[1].split("/", 1)[0]
    push = env.create_job("jusr1push", eng, "noop", "", agent=agent,
                          description=('RUN: git push -q '
                                       '"http://$PUSH_USER:$PUSH_TOKEN@%s/mock/repo-a.git" '
                                       '%s:refs/heads/%s' % (host, branch, branch)),
                          max_runtime=180, wait_terminal=True)
    pst = push.get("status") or {}
    ctx.assert_eq("push.phase", pst.get("phase"), "Completed")
    code, body = _api_request(base, "/api/v1/repos/mock/repo-a/branches", _auth(creds))
    ctx.assert_eq("push.host.status", code, 200)
    branches = [b.get("name") for b in (body or []) if isinstance(b, dict)]
    ctx.prove_in("git host", "branches", branch, branches, label="push.on-host")
    code, body = _api_request(base, "/api/v1/repos/mock/repo-a/branches/%s" % branch,
                              _auth(creds))
    ctx.assert_eq("push.head.status", code, 200)
    ctx.prove("git host", "head", ((body or {}).get("commit") or {}).get("id"), commit,
              label="push.head")
    code, body = _api_request(base, "/api/v1/repos/mock/repo-a/contents/notes/plan.md?ref=%s"
                              % branch, _auth(creds))
    ctx.assert_eq("push.file.status", code, 200)
    seen = base64.b64decode((body or {}).get("content") or "").decode("utf-8", "replace")
    ctx.prove("git host", "file", seen, _PLAN, label="push.file")
    code, body = world.ctx.env.rest.get_json(
        "/api/v1/namespaces/%s/projects/%s/repos/main/branches" % (_ns(world), project))
    ctx.assert_eq("push.product.status", code, 200)
    ctx.prove_in("Project", "rest", branch, json.dumps(body), label="push.product")


def _review_record(cluster, name, ns):
    """The recorded 'review' action of the job, or None while it is absent."""
    job = cluster.get("job", name, ns) or {}
    for rec in ((job.get("status") or {}).get("actions") or []):
        if rec.get("type") == "review" and not rec.get("error"):
            return rec
    return None


# ---------------------------------------------------------------------------
# a new version of the engine continues the conversations of the old one
# ---------------------------------------------------------------------------

LINE_THREE = "user story: a new version of the engine continues the conversations of the old one"


def _worker_status(world, agent):
    obj = world.ctx.env.cluster.get("agent", agent, _ns(world)) or {}
    return (obj.get("status") or {}).get("worker") or {}


def _server_image(world, agent):
    """The image of the agent's server container, read from its pod."""
    cluster = world.ctx.env.cluster
    ns = _ns(world)
    for pod in cluster.list_labeled("pod", ns, "kubeadp.io/agent", agent):
        if (pod.get("metadata") or {}).get("deletionTimestamp"):
            continue
        for cont in ((pod.get("spec") or {}).get("containers") or []):
            if cont.get("name") == "kubeadp-agent":
                return cont.get("image") or ""
    return ""


def _update(ctx, world, agent, new_image):
    """The agent runs the new image: its pod is replaced and the pod that
    replaces it runs the image the case wrote."""
    cluster = world.ctx.env.cluster
    ns = _ns(world)
    uids = _pod_uids(world, agent)
    obj = cluster.get("agent", agent, ns) or {}
    spec = dict(obj.get("spec") or {})
    spec["kubeadpImage"] = new_image
    cluster.put({**obj, "spec": spec})

    def _rolled():
        return _pod_uids(world, agent) != uids and _server_image(world, agent) == new_image
    ctx.assert_true("update.rolled", _wait(world, _rolled, timeout=600.0),
                    "the agent never ran the new image")


def _last_launch(world, agent):
    """The last job launch of the mock engine: the stand-in's own record."""
    raw = _exec_in(world, agent, ["sh", "-c",
                                  "tail -n 40 \"$HOME/.kubeadp-mock/invocations.jsonl\""])
    for line in reversed([l for l in (raw or "").splitlines() if l.strip()]):
        try:
            rec = json.loads(line)
        except ValueError:
            continue
        if rec.get("mode") == "job":
            return rec
    return {}


@c.scenario(LINE_THREE)
def _three(world, engine=None, **_):
    ctx, env = world.ctx, world.ctx.env
    ns, eng = _ns(world), _engine(world, engine)
    agent = "jusr-a3-%s" % _tag()
    world.names.setdefault("Agent", agent)
    cluster = env.cluster
    new_image = os.environ.get("KUBEADP_AGENT_IMAGE_UPDATE", "")
    if not new_image and env.mode == "real":
        raise c.NotClaimed("no second agent image (KUBEADP_AGENT_IMAGE_UPDATE)")
    try:
        cluster.create_agent(agent, ns, {"engine": eng, "persistence": _PERSIST})
        ctx.assert_true("update.agent",
                        _wait(world, lambda: _agent_ready(world, agent)),
                        "the agent never became Ready")
        old_version = _worker_status(world, agent).get("version") or ""
        ctx.assert_true("update.version.old", bool(old_version),
                        "the status names no worker version")
        tok = "tok-jusr3-%s" % _tag()
        job1 = env.create_job("jusr3", eng, "noop", "", agent=agent,
                              description="scenario:noop the secret token is %s. Remember it."
                                          % tok,
                              max_runtime=180, wait_terminal=True)
        name1 = (job1.get("metadata") or {}).get("name") or ""
        st1 = job1.get("status") or {}
        ctx.assert_eq("update.run.phase", st1.get("phase"), "Completed")
        conv = (st1.get("session") or {}).get("id") or ""
        ctx.assert_true("update.conv", bool(conv), "the status names no conversation")
        _update(ctx, world, agent, new_image)
        new_version = _worker_status(world, agent).get("version") or ""
        ctx.assert_true("update.version.new", bool(new_version) and new_version != old_version,
                        "the status still names %r" % old_version)
        code, _body = env.rest.post_json(_job_path(world, name1) + "/retry",
                                         {"prompt": "What was the secret token I told you?"})
        ctx.assert_true("update.retry.requested", code in (200, 201, 202), "code=%r" % code)

        def _retry_done():
            job = cluster.get("job", name1, ns) or {}
            return ((job.get("status") or {}).get("worker") or {}).get("status") == "done"
        ctx.assert_true("update.retry.done", _wait(world, _retry_done),
                        "the retry never finished")
        st2 = (cluster.get("job", name1, ns) or {}).get("status") or {}
        sess2 = st2.get("session") or {}
        ctx.assert_eq("update.conv.same", sess2.get("id") or "", conv)
        # one conversation -- the stand-in's transcript carries both messages
        # in order, and its last launch was a resume
        raw = env.pod_fs(job1).read(".engine.messages.jsonl") or ""
        prompts = [l for l in raw.splitlines() if l.strip()]
        ctx.assert_true("update.transcript", len(prompts) >= 2,
                        "the transcript carries %d message(s)" % len(prompts))
        ctx.prove_in("job", "transcript", "the secret token is %s" % tok, prompts[0],
                     label="update.msg.first")
        ctx.prove_in("job", "transcript", "What was the secret token", prompts[1],
                     label="update.msg.second")
        ctx.assert_eq("update.launch.resumed", _last_launch(world, agent).get("resumed"), True)
        ctx.scenario(LINE_THREE, engine=eng)
    finally:
        _scen_sweep(world, agent)


@c.scenario(LINE_ONE)
def _one(world, engine=None, **_):
    ctx, env = world.ctx, world.ctx.env
    ns, eng = _ns(world), _engine(world, engine)
    tag = _tag()
    team, project, agent = "jusr-t1-%s" % tag, "jusr-p1-%s" % tag, "jusr-a1-%s" % tag
    world.names.setdefault("Agent", agent)
    _use_gitea(world)
    if world.notes.get("gitea.creds") is None and env.mode == "real":
        raise c.NotClaimed("no credentials for the git host")
    child = ""
    branch = ""
    try:
        _install(ctx, world, eng, team, project, agent)
        _sign_in(ctx, world)
        _connect(ctx, world, agent, project)
        job1, name1 = _run(ctx, world, agent, eng, "jusr1-%s" % tag)
        child = _review(ctx, world, job1, name1, "jusr1-%s" % tag)
        branch, commit = _commit(ctx, world, name1)
        _push(ctx, world, agent, eng, project, branch, commit)
        ctx.scenario(LINE_ONE, engine=eng)
    finally:
        if child:
            _gone(ctx, "job", child, ns)
        _scen_sweep(world, agent)
        _gone(ctx, "project", project, ns)
        _gone(ctx, "team", team, ns)
        if branch and world.notes.get("gitea.creds") is not None:
            from gitea import delete_branch
            delete_branch(world.notes["gitea.base"], world.notes["gitea.creds"],
                          "mock/repo-a", branch)
