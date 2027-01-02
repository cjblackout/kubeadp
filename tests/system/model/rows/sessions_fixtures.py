# Copyright Contributors to the kubeadp project
"""The fixture helpers of the sessions area: world-side preparation the
walker runs before a row. A helper is idempotent and RETURNS the values of
this world (contract.values_of hands them to the probe); offline it only
seeds world.notes and computes the values.
"""

from __future__ import annotations

import base64
import json
import re
import time
from datetime import datetime, timedelta, timezone

import contract as c
from lib.wait import poll_until

from rows.support import (
    _agent_pod,
    _ensure_configmap,
    _ensure_secret,
    _in_cluster,
    _repo_url,
    _use_gitea,
)



# --- fixtures -------------------------------------------------------------------
#
# The walker calls a fixture helper before the row that needs it (the fixture
# belongs into the world, not into the row). A helper is idempotent and RETURNS
# the values of this world (None keeps the row's own); the caller keeps them in
# world.notes["fixture_values"] under the row's point and contract.values_of
# hands them out. A helper never writes a row: Row is frozen and every world
# shares it. Offline (env.mode != "real") a helper only seeds world.notes and
# computes values, so the table test can run every fixture without a cluster.
#
# Whole-list rule: every point whose path contains "[]" (a list item or a leaf
# under one) carries whole-list payloads in good, and the walker applies the
# parent field. Scalar leaves under a struct (repo.url) carry the leaf value.

FIXTURES = c.FIXTURES  # the walker's registry; defined by contract.fixture

@c.fixture("AgentSession.spec.repo")
def _fix_repo(world, row):
    """The Git server and its credential Secrets. Returns the repo values of
    this world: the URLs rewritten to the in-cluster address the agent pod
    clones from."""
    _use_gitea(world)
    return tuple(_repo_url(world, v) for v in row.good)

@c.fixture("AgentSession.spec.contexts[].git")
def _fix_git_context(world, row):
    """The Git server for Git contexts; returns the context values of this
    world with the repository URLs rewritten."""
    _use_gitea(world)

    def with_urls(value):
        out = json.loads(json.dumps(value))
        for item in (out if isinstance(out, list) else [out]):
            repo = ((item.get("git") or {}).get("repository") or "")
            if repo:
                item["git"]["repository"] = _repo_url(world, repo)
        return out

    return tuple(with_urls(v) for v in row.good)

@c.fixture("AgentSession.spec.contexts[].configMap",
           "AgentSession.spec.contexts[].type",
           "AgentSession.spec.contexts[].fileMode",
           "AgentSession.spec.contexts[].mountPath",
           "AgentSession.spec.contexts[].text",
           "AgentSession.spec.contexts[].name",
           "AgentSession.spec.contexts[].description")
def _fix_context_configmaps(world, row):
    _ensure_configmap(world, "cov-ctx-cm-a", {"one.md": "cov-configmap-marker-a\n",
                                              "two.md": "cov-configmap-marker-b\n"})
    _ensure_configmap(world, "cov-ctx-cm-b", {"one.md": "cov-configmap-marker-c\n",
                                              "two.md": "cov-configmap-marker-d\n"})

@c.fixture("AgentSession.spec.mcpServers")
def _fix_mcp_packages(world, row):
    """A fake npm package per server package name, placed where the daemon
    resolves MCP servers from (the plugin-init volume): package.json with a
    bin entry and a bin script, so the daemon can build a launch."""
    if not _in_cluster(world):
        return None
    pod, container = _agent_pod(world)

    def install(package):
        world.ctx.env.cluster.exec_in_pod(
            pod, world.ctx.env.namespace,
            ["sh", "-c",
             "pdir=\"${PLUGIN_DIR:-/plugins}\"; "
             "if [ ! -d \"$pdir\" ] || [ ! -w \"$pdir\" ]; then pdir=\"$HOME/.local/plugins\"; fi; "
             "mkdir -p \"$pdir/node_modules/" + package + "\" && "
             "cat > \"$pdir/node_modules/" + package +
             "/package.json\" <<'JSON'\n" +
             json.dumps({"name": package, "version": "1.0.0",
                         "bin": {package.split('/')[-1]: "bin.js"}}) + "\nJSON\n"
             "printf '#!/bin/sh\\nsleep infinity\\n' "
             "> \"$pdir/node_modules/" + package + "/bin.js\""],
            container)

    names = set()
    for value in row.good:
        for item in value:
            names.add(item["package"])
    for package in sorted(names):
        install(package)
    return None

@c.fixture("AgentSession.spec.credentials")
def _fix_credentials(world, row):
    if not _in_cluster(world):
        return None
    _ensure_secret(world, "cov-cred-secret-a", {"token": "cov-cred-value-a",
                                                "token2": "cov-cred-value-a2"})
    _ensure_secret(world, "cov-cred-secret-b", {"token": "cov-cred-value-b"})
    return None
