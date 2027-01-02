# Copyright Contributors to the kubeadp project
"""J445 - the Project's shared plugins, external stores and repositories
reach an attached Agent.

A user declares on a Project configuration that every attached Agent must
carry: plugin entries (before its own), a controller-created ExternalSecret
per externalSecrets[] entry carrying the SecretStore kind, and the Project's
git repositories wired into the Agent's repo-sync config with their git ref.
Each check reads a controller-rendered artifact (the executor container env of
the Agent deployment, the ExternalSecret object, the <agent>-repo-sync
ConfigMap) -- never what the case wrote.

A plugin's target decides the OpenCode runtime it is loaded into: a server
plugin puts OPENCODE_CONFIG on the executor, a TUI plugin puts
OPENCODE_TUI_CONFIG there (server_builder.go, splitPluginsByTarget). The
externalSecrets[].storeRef.kind is copied into the created ExternalSecret's
spec.secretStoreRef.kind (project_external.go:46). The repositories' git ref
is rendered into the repo-sync TOML (repo_sync.go:177).
"""

from __future__ import annotations

import pathlib
import sys

_SYSTEM_DIR = str(pathlib.Path(__file__).resolve().parents[1])
if _SYSTEM_DIR not in sys.path:
    sys.path.insert(0, _SYSTEM_DIR)

from framework import CaseSpec  # noqa: E402
from lib.wait import poll_until  # noqa: E402

EXECUTOR = "kubeadp-agent"


def _wait_deploy(ctx, agent, timeout_s=240.0):
    if getattr(ctx.env, "mode", "") == "stub":
        timeout_s = min(timeout_s, 1.0)
    last = [ctx.env.cluster.get("deployment", agent + "-server", ctx.env.namespace) or {}]

    def _check():
        d = ctx.env.cluster.get("deployment", agent + "-server", ctx.env.namespace) or {}
        last[0] = d
        tpl = (d.get("spec") or {}).get("template") or {}
        return d if tpl.get("spec") else None

    try:
        poll_until(_check, timeout=timeout_s, interval=2.0, desc="deploy %s" % agent)
    except TimeoutError:
        return last[0]
    return last[0]


def _executor_env(deploy):
    """Return the executor container's env as name->value map."""
    pspec = (((deploy.get("spec") or {}).get("template") or {}).get("spec") or {})
    env = {}
    for c in (pspec.get("containers") or []):
        if c.get("name") == EXECUTOR:
            for e in (c.get("env") or []):
                env[e.get("name")] = e.get("value", "")
    return env


def _wait_object(ctx, kind, name, timeout_s=240.0):
    """Poll for a controller-created object; returns {} (last) on timeout."""
    if getattr(ctx.env, "mode", "") == "stub":
        timeout_s = min(timeout_s, 1.0)
    last = [{}]

    def _check():
        o = ctx.env.cluster.get(kind, name, ctx.env.namespace) or {}
        last[0] = o
        return o if o else None

    try:
        poll_until(_check, timeout=timeout_s, interval=2.0, desc="%s %s" % (kind, name))
    except TimeoutError:
        return last[0]
    return last[0]


def _wait_reposync(ctx, agent, timeout_s=240.0):
    name = agent + "-repo-sync"
    last = [""]

    def _check():
        cm = ctx.env.cluster.get("configmap", name, ctx.env.namespace) or {}
        data = cm.get("data") or {}
        last[0] = data.get("repo-sync.toml") or ""
        return last[0] if last[0] else None

    try:
        if getattr(ctx.env, "mode", "") == "stub":
            timeout_s = min(timeout_s, 1.0)
        poll_until(_check, timeout=timeout_s, interval=2.0, desc="reposync %s" % name)
    except TimeoutError:
        return last[0]
    return last[0]


def run_project(ctx, engine):
    ns = ctx.env.namespace
    esuf = engine.lower().replace("-", "")
    proj = "j445-proj-%s" % esuf
    agent = "j445-agent-%s" % esuf
    ctx.env.cluster.apply({
        "apiVersion": "kubeadp.io/v1alpha1",
        "kind": "Project",
        "metadata": {"name": proj, "namespace": ns},
        "spec": {
            "displayName": proj,
            # Two plugins, one per OpenCode runtime: target splits them.
            "plugins": [
                {"name": "@j445/p-srv", "target": "server"},
                {"name": "@j445/p-tui", "target": "tui"},
            ],
            "externalSecrets": [{
                "name": "j445-ext",
                "storeRef": {"name": "j445-store", "kind": "ClusterSecretStore"},
                # The Project entry maps store key to Secret key flat
                # (ExternalSecretData); the controller renders remoteRef
                # into the created ExternalSecret (project_external.go:59).
                "data": [{"secretKey": "tok", "key": "tok"}],
            }],
            "repos": [{
                "name": "j445-repo",
                "git": {"repository": "https://example.test/r.git",
                        "ref": "main", "depth": 2},
            }],
        },
    })
    try:
        ctx.env.cluster.create_agent(agent, ns, {
            "engine": engine,
            "workspaceDir": "/ws",
            "projects": [{"name": proj}],
        }, wait_ready=False)

        # plugins[].target -> the executor env gets one config per runtime.
        deploy = _wait_deploy(ctx, agent)
        env = _executor_env(deploy)
        ctx.prove("crd_field", "Project.spec.plugins",
                  env.get("OPENCODE_CONFIG") or "",
                  "/tools/opencode.json",
                  "server-targeted project plugin turns on the executor config")
        ctx.prove("crd_field", "Project.spec.plugins[].target",
                  env.get("OPENCODE_TUI_CONFIG") or "",
                  "/tools/tui.json",
                  "tui-targeted project plugin turns on the executor TUI config")

        # externalSecrets[].storeRef.kind -> ExternalSecret secretStoreRef.kind.
        ex_sec = _wait_object(ctx, "externalsecret", proj + "-j445-ext")
        sref = ((ex_sec.get("spec") or {}).get("secretStoreRef") or {})
        ctx.prove("crd_field", "Project.spec.externalSecrets",
                  sref.get("name"), "j445-store",
                  "an ExternalSecret is created for the project's external store")
        ctx.prove("crd_field", "Project.spec.externalSecrets[].storeRef",
                  sref.get("kind"), "ClusterSecretStore",
                  "the ExternalSecret carries the SecretStore kind")
        ctx.prove("crd_field", "Project.spec.externalSecrets[].storeRef.kind",
                  sref.get("kind"), "ClusterSecretStore",
                  "field.project.externalSecrets.storeRef.kind")

        # repos[].git.ref -> repo-sync TOML carries the ref.
        toml = _wait_reposync(ctx, agent)
        ctx.prove_in("crd_field", "Project.spec.repos",
                     "[[repo_sync.repos]]", toml,
                     "the project's repository is wired into repo-sync")
        ctx.prove_in("crd_field", "Project.spec.repos[].git.ref",
                     'ref = "main"', toml,
                     "the repository's git ref is rendered into repo-sync")
    finally:
        ctx.env.cluster.delete_agent(agent, ns)
        ctx.env.cluster.delete_kind("project", proj, ns)
        ctx.env.cluster.delete_kind("externalsecret", proj + "-j445-ext", ns)


CASES = [
    CaseSpec(case_id="J445-A",
             title="the Project's shared plugins, stores and repositories",
             journey="J445",
             description="a Project's plugins (split by target into the "
                         "executor's server and TUI config), externalSecrets "
                         "(the controller-created ExternalSecret carries the "
                         "SecretStore kind) and git repositories (their ref "
                         "rendered into the Agent's repo-sync config) reach "
                         "an attached Agent",
             run=run_project,
             replaces=["case_project_plugins_target",
                       "case_project_external_secret_store",
                       "case_project_repo_git_ref"]),
]
