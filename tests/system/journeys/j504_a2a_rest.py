"""Journey J504: the A2A mesh routes served by the operator.

Two routes of the A2A rest surface -- POST /api/v1/a2a/v1/messages and
POST /api/v1/a2a/v1/read -- are mounted outside the /api/v1 auth chain and
authenticate an Agent by its own pod-bound ``kubeadp-mesh`` ServiceAccount
token (a2a_mesh_auth.go → resolveMeshAgent), never the operator token. A
user therefore proves them by acting as the Agent: the case reads the Agent
daemon pod's mesh token (from the ``KUBEADP_A2A_SA_TOKEN_FILE`` secret file)
and calls both routes with it.

Effect 1 (messages): an Agent messages its own live job run over the mesh.
The server always applies the A2A policy to the send (a2a_messages_handler.go:
no self-delivery exemption), so the case first creates the minimal A2APolicy
that allows the agent to message itself. The body carries the job RUN as
from/to (kind "job"); the sender is never in the body -- the server derives
it from the mesh token -- and the messageId is the id the duplicate guard
keeps. The server answers with the delivery verdict ``{delivered, delivery}``.
Effect 2 (read): a live job of that Agent reads its own worktree over the
mesh read route (cat) and the server returns the file's content -- the
READ-proven text "repo repo-e @ HEAD" from the seeded repository.

Covered REST routes: POST /api/v1/a2a/v1/messages; POST /api/v1/a2a/v1/read.

Real-only: the offline product has no mesh token, no worker and no worktree,
so the offline path records one honest marker.
"""
from __future__ import annotations

import sys

sys.path.insert(0, "/tests/system/runner")

from framework import CaseSpec          # noqa: E402
from gitea import ensure_gitea          # noqa: E402
from lib.wait import poll_until         # noqa: E402


def _offline_marker(ctx) -> None:
    # The self-proof stub runs with mode "stub", not "real", so this case
    # fails there (required); the offline run runs with mode "fake".
    ctx.assert_eq("a2a-rest.real-only", ctx.env.mode, "fake")


def _worker_status(ctx, name):
    job = ctx.env.cluster.get("job", name, ctx.env.namespace) or {}
    worker = (job.get("status") or {}).get("worker") or {}
    return worker.get("status") or ""


def _wait_worker_live(ctx, name, timeout_s=120.0):
    last = [""]

    def _check():
        ws = _worker_status(ctx, name)
        last[0] = ws
        return ws if ws else None

    try:
        poll_until(_check, timeout=timeout_s, interval=1.0,
                   desc="job worker live")
    except TimeoutError:
        return last[0]
    return last[0]


def _mesh_token(ctx, agent) -> str:
    pods = ctx.env.cluster.list_labeled("pod", ctx.env.namespace,
                                        "kubeadp.io/agent", agent)
    if not pods:
        return ""
    pod = (pods[0].get("metadata") or {}).get("name") or ""
    return (ctx.env.cluster.exec_in_pod(
        pod, ctx.env.namespace,
        ["sh", "-c", 'cat "$KUBEADP_A2A_SA_TOKEN_FILE"']) or "").strip()


def run_a2a_rest(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    c = ctx
    ns = c.env.namespace
    proj = "j504-%s-proj" % engine
    ag = "j504-%s-agent" % engine
    job = "j504-%s-job" % engine
    base, _creds = ensure_gitea()
    try:
        c.env.cluster.create_project(proj, ns, {
            "displayName": "j504 a2a mesh",
            "repositories": [{"name": "repo-e",
                              "git": {"repository": "%s/mock/repo-e.git" % base}}],
        })
        c.env.cluster.create_agent(ag, ns, {"hosts": ["jobs", "sessions"],
                                            "engine": engine,
                                            "workspaceDir": "/workspace",
                                            "projects": [{"name": proj}]})
        # A live job of the agent gives the mesh store a running from-run and
        # a worktree to read; it stays up long enough for the read test.
        c.env.cluster.create_job(
            job, ns, {
                "agentRef": {"name": ag},
                "project": proj,
                "model": "mock-model-a",
                "description": "RUN: sleep 60",
            },
            "noop", engine, "a2a read target",
            max_runtime=120, wait_terminal=False)
        _wait_worker_live(c, job, 120.0)
        tok = _mesh_token(c, ag)
        hdrs = {"Authorization": "Bearer " + tok}

        # The policy always applies to a send (no self-delivery exemption):
        # the minimal rule that allows this agent to message itself.
        pol = "j504-%s-policy" % engine
        c.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1", "kind": "A2APolicy",
            "metadata": {"name": pol, "namespace": ns},
            "spec": {"rules": [{"name": "j504-allow", "effect": "Allow",
                                "from": {"agent": ag}, "to": {"agent": ag}}]},
        })
        try:
            # Effect 1: the agent's live job run messages itself over the
            # mesh; the sender is the mesh token, never a body field.
            code, resp = c.env.rest.post_json(
                "/api/v1/a2a/v1/messages",
                {"messageId": "j504-%s-1" % engine, "text": "self", "hop": 0,
                 "from": {"kind": "job", "name": job},
                 "to": {"namespace": ns, "agent": ag, "kind": "job",
                        "name": job}},
                headers=hdrs)
            c.assert_eq("j504.messages.code", code, 200)
            c.prove("rest", "POST /api/v1/a2a/v1/messages",
                    sorted((resp or {}).keys()), ["delivered", "delivery"],
                    "the messages route answers with a delivery verdict")

            # Effect 2: the live job reads its own worktree over the read
            # route.
            def _poll_read():
                state = [0, {}]

                def _chk():
                    code2, resp2 = c.env.rest.post_json(
                        "/api/v1/a2a/v1/read",
                        {"from": {"kind": "job", "name": job},
                         "target": {"namespace": ns, "kind": "job",
                                    "name": job, "agent": ag},
                         "operation": "cat", "path": "README.md"},
                        headers=hdrs)
                    state[0], state[1] = code2, resp2 or {}
                    return True if code2 == 200 else None

                try:
                    poll_until(_chk, timeout=90.0, interval=3.0, desc="a2a read")
                except TimeoutError:
                    return state
                return state

            code, resp = _poll_read()
            c.assert_eq("j504.read.code", code, 200)
            content = ((resp.get("content") or {}).get("content")) or ""
            c.prove("rest", "POST /api/v1/a2a/v1/read",
                    content.strip(), "repo repo-e @ HEAD",
                    "a job reads its own worktree file over the mesh read route")
        finally:
            c.env.cluster.delete_kind("a2apolicy", pol, ns)
    finally:
        c.env.cluster.delete_kind("job", job, ns)
        c.env.cluster.delete_agent(ag, ns)
        c.env.cluster.delete_kind("project", proj, ns)


CASES = [
    CaseSpec(
        "J504-01",
        title="the A2A mesh routes served by the operator",
        journey="J504",
        description=(
            "call POST /api/v1/a2a/v1/messages as an Agent with its own "
            "pod-bound mesh token and a minimal allow policy (the sender is "
            "the token; the body carries the job run), then POST "
            "/api/v1/a2a/v1/read from a live job of that Agent reading its "
            "own worktree (file content)"),
        run=run_a2a_rest,
        replaces=["case_jobs_08_job_tooling_and_ref"]),
]
