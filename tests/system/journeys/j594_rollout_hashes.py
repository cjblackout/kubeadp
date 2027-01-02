"""Journey J594: the Agent's rollout hashes are recorded on the Deployment.

The controller records the hash of the rendered Deployment spec
(``kubeadp.io/deployment-spec-hash``, agent_controller.go) so it can skip an
unnecessary update, and the hash of the instruction files, the set of the
Agent's Projects without repositories and the server CA on the pod template
(``kubeadp.io/instructions-hash`` orchestrator.go,
``kubeadp.io/empty-projects-hash`` agent_controller.go,
``kubeadp.io/server-ca-hash`` server_builder.go) so a change to any of them
rolls the server Pod.

This case attaches an Agent to a Project that has no repositories (an empty
Project, so the empty-projects hash is non-trivial), gives it a global
instruction, and proves the workflow by the state the controller records on
the Agent's server Deployment: the spec hash on the Deployment, and the
instruction, empty-projects and server-CA hashes on the pod template. The
hashes are the state the controller tracks to decide whether to roll the Pod;
reading them is the effect, not a read-back of a spec field.

Real-only: the offline product has no controller to render the Deployment, so
the offline path records one honest marker.
"""
from __future__ import annotations

import os
import sys

_SYSTEM_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from lib.wait import poll_until  # noqa: E402


def _offline_marker(ctx) -> None:
    ctx.assert_eq("rollout-hashes.real-only", ctx.env.mode, "fake")


def _dep(ctx, agent):
    name = "%s-server" % agent
    return ctx.env.cluster.get("deployment", name, ctx.env.namespace) or {}


def _server_serves_tls(c, ag):
    """Whether the operator serves the agent's server over TLS.

    The server-CA hash is recorded only when the operator serves TLS: the
    controller writes it from sysCfg.serverCA (set only when a
    --server-ca-secret is configured) and at the same time mounts the CA and
    points KUBEADP_SERVER_CA_FILE at it (server_builder.go:820-843). So the
    env var on the rendered server container is the signal for the hash."""
    dep = _dep(c, ag)
    for _c in ((dep.get("spec") or {}).get("template") or {}).get("spec", {}) \
            .get("containers") or []:
        for e in (_c.get("env") or []):
            if (e.get("name") or "") == "KUBEADP_SERVER_CA_FILE":
                return True
    return False


def _run_rollout(ctx, engine) -> None:
    if ctx.env.mode != "real":
        _offline_marker(ctx)
        return
    c = ctx
    ns = ctx.env.namespace
    team = "j594-team-%s" % engine
    proj = "j594-proj-%s" % engine
    ag = "j594-agent-%s" % engine

    c.env.cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1", "kind": "Team",
        "metadata": {"name": team, "namespace": ns},
        "spec": {"displayName": "J594 team"},
    })
    # A Project with no repositories: an empty Project, so the empty-projects
    # hash (the set of the Agent's Projects without repositories) is non-trivial.
    c.env.cluster.create_project(proj, ns, {"displayName": "J594"})
    # A global instruction: the instruction files hash is recorded on the
    # pod template.
    instr_cm = "j594-global-%s" % engine
    # A global instruction: the instruction files hash is recorded on the
    # pod template. spec.instructions.global is a ConfigMapKeySelector (the
    # Global key mounts as /etc/kubeadp-agent/instructions/global.md).
    c.env.cluster.apply({
        "apiVersion": "v1", "kind": "ConfigMap",
        "metadata": {"name": instr_cm, "namespace": ns},
        "data": {"global.md": "# j594 global instruction\n"}})
    c.env.cluster.create_agent(ag, ns, {
        "engine": engine, "workspaceDir": "/workspace",
        "teamRef": {"name": team}, "projects": [{"name": proj}],
        "hosts": ["jobs"],
        "instructions": {"global": {"name": instr_cm, "key": "global.md"}},
    })

    def _hashes():
        dep = _dep(c, ag)
        meta = dep.get("metadata") or {}
        tpl = (dep.get("spec") or {}).get("template") or {}
        tmeta = tpl.get("metadata") or {}
        return (meta.get("annotations") or {},
                tmeta.get("annotations") or {})

    try:
        poll_until(lambda: (_hashes()[0].get("kubeadp.io/deployment-spec-hash")),
                   timeout=240.0, interval=3.0,
                   desc="the Agent's server Deployment is rendered with the spec hash")
        d_ann, t_ann = _hashes()
        # The spec hash is on the Deployment; the instruction, empty-projects
        # and server-CA hashes are on the pod template.
        c.prove_pattern("kubeadp_io", "kubeadp.io/deployment-spec-hash",
                        d_ann.get("kubeadp.io/deployment-spec-hash", ""),
                        r"^[0-9a-f]{8,}$", "the controller records the spec hash")
        c.prove_pattern("kubeadp_io", "kubeadp.io/instructions-hash",
                        t_ann.get("kubeadp.io/instructions-hash", ""),
                        r"^[0-9a-f]{8,}$", "the controller records the instruction files hash")
        c.prove_pattern("kubeadp_io", "kubeadp.io/empty-projects-hash",
                        t_ann.get("kubeadp.io/empty-projects-hash", ""),
                        r"^[0-9a-f]{8,}$", "the controller records the empty-projects hash")
        # The server-CA hash is engine-independent and exists only when the
        # operator serves TLS (there is no CA to hash on a plain-HTTP
        # operator). Prove that the presence of the hash matches the TLS state,
        # not that it is always present.
        server_tls = _server_serves_tls(c, ag)
        ca_hash = t_ann.get("kubeadp.io/server-ca-hash", "")
        if server_tls:
            c.prove_pattern("kubeadp_io", "kubeadp.io/server-ca-hash",
                            ca_hash, r"^[0-9a-f]{8,}$",
                            "the controller records the server CA hash when the operator serves TLS")
        else:
            c.assert_eq("the server-CA hash is absent without TLS",
                        ca_hash, "",
                        detail="server-ca-hash must be empty on a plain-HTTP operator")
    finally:
        c.env.cluster.delete_kind("Agent", ag, ns)
        c.env.cluster.delete_kind("Project", proj, ns)
        c.env.cluster.delete_kind("Team", team, ns)
        c.env.cluster.delete_kind("ConfigMap", instr_cm, ns)


CASES = [
    CaseSpec(case_id="J594-01",
             title="The Agent's rollout hashes are recorded on the Deployment",
             journey="J594",
             description="An Agent attached to an empty Project with a global "
                         "instruction; the case proves the Deployment carries "
                         "the spec hash and the pod template carries the "
                         "instruction, empty-projects and server-CA hashes.",
             run=_run_rollout),
]
