"""Journey J506: creating and updating an Agent and the cluster config over REST.

A user drives the operator's mutation routes for cluster-scoped object
management: POST /api/v1/namespaces/{namespace}/agents/ (create an Agent),
PUT /api/v1/namespaces/{namespace}/agents/{name} (replace an Agent's spec)
and PUT /api/v1/config (update the cluster-scoped KubeadpConfig singleton).
Each route applies the submitted manifest/configuration and answers with the
resulting object, which the case proves by its content -- never by a status
code.

- POST /agents/ (agent_handler.go:403) requires spec.projects (>=1) and a
  name; it returns agentToResponse(agent), so the created Agent's name in the
  answer is the submitted one.
- PUT /agents/{name} (agent_handler.go:472) replaces the Agent's spec; the
  answer's workspaceDir is the newly submitted value.
- PUT /api/v1/config (config_handler.go:48) replaces the singleton's whole
  spec with the submitted one. To be non-destructive the case first reads the
  current spec (GET /api/v1/config -> rawSpec) and round-trips it back; the
  answer still names the singleton "cluster".

Covered REST routes: POST /api/v1/namespaces/{namespace}/agents/;
PUT /api/v1/namespaces/{namespace}/agents/{name}; PUT /api/v1/config.

Real-only: the offline product has no live server to persist these, so the
offline path records one honest marker.
"""
from __future__ import annotations

import json
import sys

sys.path.insert(0, "/tests/system/runner")

from framework import CaseSpec   # noqa: E402


def _offline_marker(ctx) -> None:
    # The self-proof stub runs with mode "stub", not "real", so this case
    # fails there (required); the offline run runs with mode "fake".
    ctx.assert_eq("agent-config.real-only", ctx.env.mode, "fake")


def _agent_manifest(name: str, ns: str, engine: str, proj: str,
                    team: str, workspace_dir: str) -> dict:
    return {
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Agent",
        "metadata": {"name": name, "namespace": ns},
        "spec": {
            "engine": engine,
            "workspaceDir": workspace_dir,
            "projects": [{"name": proj}],
            "teamRef": {"name": team},
        },
    }


def run_agent_config(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    c = ctx
    ns = c.env.namespace
    proj = "j506-%s-proj" % engine
    team = "j506-%s-team" % engine
    ag = "j506-%s-agent" % engine
    try:
        # A Project and a Team must exist for the POSTed Agent to be valid on
        # the controller (an Agent with an unknown project goes no further).
        c.env.cluster.create_project(proj, ns, {"displayName": "j506"})
        c.env.cluster.apply({
            "apiVersion": "kubeadp.io/v1alpha1", "kind": "Team",
            "metadata": {"name": team, "namespace": ns}, "spec": {},
        })

        # POST /agents/: create the Agent; the answer echoes the applied name.
        path = "/api/v1/namespaces/%s/agents/" % ns
        name = "j506-ag-%s" % engine
        code, resp = c.env.rest.post_json(
            path, _agent_manifest(name, ns, engine, proj, team, "/workspace"))
        c.assert_eq("j506.agent.create.code", code, 201)
        c.prove("rest", path, (resp or {}).get("name"), name,
                "the created Agent's name is the submitted one")

        # PUT /agents/{name}: replace the spec; the answer's workspaceDir is
        # the newly submitted value, proven from the answer not the resource.
        put_path = "/api/v1/namespaces/%s/agents/%s" % (ns, name)
        new_wd = "/workspace-alt"
        status, _h, data = c.env.rest.put(
            put_path, _agent_manifest(name, ns, engine, proj, team, new_wd))
        resp = json.loads(data.decode("utf-8", "replace") or "{}")
        c.assert_eq("j506.agent.update.code", status, 200)
        c.prove("rest", put_path, resp.get("workspaceDir"), new_wd,
                "the updated Agent answers with the new workspaceDir")

        # PUT /config: round-trip the current spec (non-destructive), the
        # answer still names the cluster singleton.
        code, cfg = c.env.rest.get_json("/api/v1/config")
        c.assert_eq("j506.config.get.code", code, 200)
        raw = (cfg or {}).get("rawSpec") or (cfg or {}).get("spec") or {}
        status, _h, data = c.env.rest.put("/api/v1/config", {"spec": raw})
        resp = json.loads(data.decode("utf-8", "replace") or "{}")
        c.assert_eq("j506.config.put.code", status, 200)
        c.prove("rest", "PUT /api/v1/config", resp.get("name"), "cluster",
                "the config route answers naming the cluster singleton")
    finally:
        c.env.cluster.delete_agent(ag, ns)
        c.env.cluster.delete_kind("project", proj, ns)
        c.env.cluster.delete_kind("team", team, ns)


CASES = [
    CaseSpec(
        "J506-01",
        title="creating and updating an Agent and the cluster config over REST",
        journey="J506",
        description=(
            "POST an Agent (answer names it), PUT the Agent's spec (answer "
            "carries the new workspaceDir), and PUT /api/v1/config (answer "
            "names the cluster singleton) -- each proven by the answer's "
            "content"),
        run=run_agent_config,
        replaces=["case_jobs_08_job_tooling_and_ref"]),
]
