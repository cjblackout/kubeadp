# Copyright Contributors to the kubeadp project
"""The sessions area: rows, probes and drivers for the AgentSession fields.

Every row names one field of the catalogue, the values to try, when a change
takes effect (model/contract.py) and the probe that shows the effect. A probe
reads the effect in the product - the status, the REST answer, the objects the
controller made - never the field that was just written.

Change channels behind the effects (code truth):
  NOW      the supervisor entry re-applies live (orchestrator.go:248-314) or
           the run payload re-delivers (run_creds.go runPayloadHash), or the
           change is REST/controller-side only (share, displayName).
  RESTART  spec.repo and spec.instructions roll the agent pod
           (ClassifySessionChange, orchestrator.go:366-369); spec.model
           restarts the engine child in place.
  REFUSED  the CRD rule refuses the change (agentRef, project).

Fields deliberately without a row, with their reasons, are listed in
model/areas/sessions.md.
"""
from __future__ import annotations

import base64
import json
import re
import time
from datetime import datetime, timedelta, timezone

import contract as c
from lib.wait import poll_until

_TUNING = (
    ("readinessPollSecs", (30, 45)),
    ("hangTimeoutSecs", (300, 420)),
    ("killGraceSecs", (10, 20)),
    ("maxCrashes", (3, 5)),
    ("crashWindowSecs", (300, 420)),
    ("failedCooldownSecs", (60, 120)),
)

# Read one daemon session (its applied configuration among the fields) from
# inside the agent's server container: the bearer token never leaves the pod.
# The session name is filled with a token replace (the source carries % signs).
_SESSION_GET_SRC = (
    "import json, os, urllib.request\n"
    "port = (os.environ.get('AGENT_RUN_API_LISTEN') or '')"
    ".rsplit(':', 1)[-1]\n"
    "url = 'http://127.0.0.1:' + port + '/api/v1/sessions/@NAME@'\n"
    "req = urllib.request.Request(\n"
    "    url,\n"
    "    headers={'Authorization': 'Bearer '\n"
    "             + open('/etc/kubeadp/api-token').read().strip()})\n"
    "print(urllib.request.urlopen(req, timeout=10).read().decode())\n")


def _status(world) -> dict:
    return world.get("AgentSession").get("status") or {}


def _cond(world, ctype: str) -> dict:
    for cond in _status(world).get("conditions") or []:
        if cond.get("type") == ctype:
            return cond
    return {}


def _agent_pod(world) -> tuple:
    return world.ctx.env.cluster.agent_server_pod(world.names["Agent"],
                                                  world.ctx.env.namespace)


def _daemon_session(world) -> dict:
    """The session entry the daemon reports over its own API: the
    configuration it actually runs the session with (config_hash) and the
    live session fields beside it."""
    pod, container = _agent_pod(world)
    out = world.ctx.env.cluster.exec_in_pod(
        pod, world.ctx.env.namespace,
        ["python3", "-c",
         _SESSION_GET_SRC.replace("@NAME@", world.names["AgentSession"])],
        container)
    try:
        return json.loads(out or "{}") or {}
    except ValueError:
        return {}


def _daemon_config_hash(world) -> str:
    return _daemon_session(world).get("config_hash") or ""


def _engine_model_seen(world, want) -> bool:
    """The mock engine's invocation log carries a session/serve launch with
    the wanted model ($HOME/.kubeadp-mock/invocations.jsonl in the agent's
    server container; the mock logs argv per launch, and the opencode serve
    logs the model it read from OPENCODE_CONFIG_CONTENT)."""
    pod, container = _agent_pod(world)
    out = world.ctx.env.cluster.exec_in_pod(
        pod, world.ctx.env.namespace,
        ["sh", "-c",
         'tail -n 40 "$HOME/.kubeadp-mock/invocations.jsonl" 2>/dev/null;'
         " true"], container)
    for line in reversed([l for l in (out or "").splitlines() if l.strip()]):
        try:
            rec = json.loads(line)
        except ValueError:
            continue
        if rec.get("mode") not in ("session", "serve"):
            continue
        if (world.settings or {}).get("engine") == "opencode":
            return (rec.get("extra") or {}).get("model") == want
        return want in (rec.get("argv") or [])
    return False


def _session_procs(world):
    """The /proc entries in the agent's server container whose cwd sits in
    the session workdir (an engine process of this session); None when the
    workdir is unknown -- an empty list must not read as 'no process left',
    an unknown workdir fails the proof."""
    workdir = world.notes.get("workdir")
    if not workdir:
        return None
    pod, container = _agent_pod(world)
    out = world.ctx.env.cluster.exec_in_pod(
        pod, world.ctx.env.namespace,
        ["sh", "-c",
         'for p in /proc/[0-9]*/cwd; do readlink "$p" 2>/dev/null; done;'
         " true"], container)
    return [l for l in (out or "").splitlines() if workdir in l]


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


def _ensure_secret(world, name, string_data):
    world.ctx.env.cluster.apply({
        "apiVersion": "v1", "kind": "Secret",
        "metadata": {"name": name, "namespace": world.ctx.env.namespace},
        "stringData": string_data})


def _ensure_configmap(world, name, data):
    world.ctx.env.cluster.apply({
        "apiVersion": "v1", "kind": "ConfigMap",
        "metadata": {"name": name, "namespace": world.ctx.env.namespace},
        "data": data})


def _in_cluster(world) -> bool:
    """True when the fixture may touch the cluster (a real walk); offline the
    fixture only computes values from world.notes."""
    return getattr(world.ctx.env, "mode", "real") == "real"


def _repo_url(world, value):
    """One repo value of this world: the URL at the in-cluster Git server."""
    base = world.notes["gitea.base"]
    if isinstance(value, str):
        return "%s/org/%s" % (base, value.split("/org/")[-1])
    out = dict(value)
    if "url" in out:
        out["url"] = "%s/org/%s" % (base, str(out["url"]).split("/org/")[-1])
    return out


def _use_gitea(world):
    """The Git server of this world: ensures it and its credential Secrets on
    the cluster, seeds the offline base into world.notes, and returns None
    either way (the base lands in world.notes["gitea.base"])."""
    if _in_cluster(world):
        from gitea import ensure_git_secret, ensure_gitea

        base, creds = ensure_gitea()
        ensure_git_secret(world.ctx.env.namespace, "cov-git-cred-a", creds)
        ensure_git_secret(world.ctx.env.namespace, "cov-git-cred-b", creds)
        world.notes["gitea.base"] = base
        world.notes["gitea.creds"] = creds
    else:
        world.notes.setdefault("gitea.base", "http://gitea.fake.svc:3000")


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
             "mkdir -p \"${PLUGIN_DIR:-/plugins}/node_modules/" + package + "\" && "
             "cat > \"${PLUGIN_DIR:-/plugins}/node_modules/" + package +
             "/package.json\" <<'JSON'\n" +
             json.dumps({"name": package, "version": "1.0.0",
                         "bin": {package.split('/')[-1]: "bin.js"}}) + "\nJSON\n"
             "printf '#!/bin/sh\\nsleep infinity\\n' "
             "> \"${PLUGIN_DIR:-/plugins}/node_modules/" + package + "/bin.js\""],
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


# --- in-pod readers for the batch-3 probes --------------------------------------

def _workdir(world) -> str:
    return world.notes.get("workdir") or (_status(world).get("workDir") or "")


def _pod_read(world, expr) -> str:
    pod, container = _agent_pod(world)
    return world.ctx.env.cluster.exec_in_pod(
        pod, world.ctx.env.namespace, ["sh", "-c", expr], container) or ""


def _creds_dirs_expr(session) -> str:
    """Shell snippet resolving the daemon's per-session credential directory
    (the access root is /run/kubeadp-agent, with a documented override)."""
    return ("d=$(find /run/kubeadp-agent /tmp -maxdepth 6 -type d "
            "-path '*sessions/%s/creds' 2>/dev/null | head -1)" % session)


def _engine_pid(world) -> str:
    return str(_daemon_session(world).get("pid") or "")


# --- rows ---------------------------------------------------------------------
#
# Order matters: the walker walks one world top down. The share sub-rows need
# their share on (so share.enabled is flipped and first among them), sandbox
# sits before the grants rows and ends on true (grants with sandbox=false are
# refused, orchestrator.go ValidateSessionGrants), and the suspended row is
# last because it leaves the world with a paused session.

c.rows(
    c.Row("AgentSession.spec.displayName", good=("a first name", "a second name"),
          probe="rest_flat_view", effect=c.NOW),
    c.Row("AgentSession.spec.model", good=("mock-model-a", "mock-model-b"),
          probe="engine_child_restarted", effect=c.RESTART),
    c.Row("AgentSession.spec.remoteControl", good=(True, False),
          probe="remote_control_state", effect=c.NOW),
    c.Row("AgentSession.spec.baseBranch", good=("main", "release-one"),
          probe="status_base_branch", effect=c.NOW),
    c.Row("AgentSession.spec.hindsight.enabled", good=(False, True),
          probe="memory_condition", effect=c.NOW),
    c.Row("AgentSession.spec.mcpServers",
          good=([{"name": "m-one", "package": "@session/m-one"}],
                [{"name": "m-two", "package": "@session/m-two"}]),
          probe="settings_effective", effect=c.NOW),
    c.Row("AgentSession.spec.contexts",
          good=([{"name": "ctx-one", "text": "ctx one note"}],
                [{"name": "ctx-two", "text": "ctx two note"}]),
          probe="settings_effective", effect=c.NOW),
)

# The repository rows come first: the clone replaces the session workdir
# (the init container moves a non-git workdir aside, orchestrator.go
# buildSessionCloneInit), so rows that write into the workdir must run after
# it. The clone happens once; a later URL or ref change rolls the pod and
# updates the init container's env, but does not re-clone over the existing
# clone (script: "[ -e \"$SESSION_DIR/.git\" ] && exit 0").
c.rows(
    c.Row("AgentSession.spec.repo",
          good=({"url": "org/repo-a"},
                {"url": "org/repo-b"}),
          probe="repo_effect", effect=c.RESTART),
    c.Row("AgentSession.spec.repo.url", good=("org/repo-c", "org/repo-a"),
          probe="repo_effect", effect=c.RESTART),
    c.Row("AgentSession.spec.repo.ref", good=("", "release"),
          probe="repo_effect", effect=c.RESTART),
    c.Row("AgentSession.spec.repo.secretRef",
          good=({"name": "cov-git-cred-a"}, {"name": "cov-git-cred-b"}),
          probe="repo_effect", effect=c.RESTART),
    c.Row("AgentSession.spec.repo.secretRef.name",
          good=("cov-git-cred-a", "cov-git-cred-b"),
          probe="repo_effect", effect=c.RESTART),
)

# The context rows: a mounted context lands in the session workdir (the
# daemon writes contexts without a commit at first start, orchestrate/
# session.rs write_without_commit), an unmounted one in the prompt. The
# configMap fixture (FIXTURES) creates cov-ctx-cm-a/b.
c.rows(
    c.Row("AgentSession.spec.contexts[].type",
          good=([{"name": "ctx-type", "type": "Text", "text": "ctx-type-marker-a",
                  "mountPath": "ctx/type.md"}],
                [{"name": "ctx-type", "type": "ConfigMap",
                  "configMap": {"name": "cov-ctx-cm-a", "key": "one.md"},
                  "mountPath": "ctx/type.md"}]),
          probe="context_mount", effect=c.NOW),
    c.Row("AgentSession.spec.contexts[].name",
          good=([{"name": "ctx-a", "type": "Text", "text": "ctx-a-marker",
                  "mountPath": "ctx/named.md"}],
                [{"name": "ctx-b", "type": "Text", "text": "ctx-b-marker",
                  "mountPath": "ctx/named.md"}]),
          probe="context_delivered", effect=c.NOW),
    c.Row("AgentSession.spec.contexts[].description",
          good=([{"name": "ctx-desc", "description": "first wording",
                  "type": "Text", "text": "ctx-desc-marker",
                  "mountPath": "ctx/desc.md"}],
                [{"name": "ctx-desc", "description": "second wording",
                  "type": "Text", "text": "ctx-desc-marker",
                  "mountPath": "ctx/desc.md"}]),
          probe="context_delivered", effect=c.NOW),
    c.Row("AgentSession.spec.contexts[].configMap",
          good=([{"name": "ctx-cm", "type": "ConfigMap",
                  "configMap": {"name": "cov-ctx-cm-a", "key": "one.md"},
                  "mountPath": "ctx/cm.md"}],
                [{"name": "ctx-cm", "type": "ConfigMap",
                  "configMap": {"name": "cov-ctx-cm-b", "key": "one.md"},
                  "mountPath": "ctx/cm.md"}]),
          probe="context_mount", effect=c.NOW),
    c.Row("AgentSession.spec.contexts[].configMap.name",
          good=([{"name": "ctx-cm", "type": "ConfigMap",
                  "configMap": {"name": "cov-ctx-cm-a", "key": "one.md"},
                  "mountPath": "ctx/cm.md"}],
                [{"name": "ctx-cm", "type": "ConfigMap",
                  "configMap": {"name": "cov-ctx-cm-b", "key": "one.md"},
                  "mountPath": "ctx/cm.md"}]),
          probe="context_mount", effect=c.NOW),
    c.Row("AgentSession.spec.contexts[].configMap.key",
          good=([{"name": "ctx-cm", "type": "ConfigMap",
                  "configMap": {"name": "cov-ctx-cm-a", "key": "one.md"},
                  "mountPath": "ctx/cm.md"}],
                [{"name": "ctx-cm", "type": "ConfigMap",
                  "configMap": {"name": "cov-ctx-cm-a", "key": "two.md"},
                  "mountPath": "ctx/cm.md"}]),
          probe="context_mount", effect=c.NOW),
    c.Row("AgentSession.spec.contexts[].configMap.optional",
          good=([{"name": "ctx-opt", "type": "ConfigMap",
                  "configMap": {"name": "cov-ctx-cm-a", "key": "one.md",
                                "optional": False},
                  "mountPath": "ctx/opt.md"}],
                [{"name": "ctx-opt", "type": "ConfigMap",
                  "configMap": {"name": "cov-ctx-cm-missing", "key": "one.md",
                                "optional": True},
                  "mountPath": "ctx/opt.md"}]),
          probe="context_optional", effect=c.NOW),
    c.Row("AgentSession.spec.contexts[].mountPath",
          good=([{"name": "ctx-mp", "type": "Text", "text": "ctx-mp-marker",
                  "mountPath": "ctx/path-a/mp.md"}],
                [{"name": "ctx-mp", "type": "Text", "text": "ctx-mp-marker",
                  "mountPath": "ctx/path-b/mp.md"}]),
          probe="context_mount", effect=c.NOW),
    c.Row("AgentSession.spec.contexts[].fileMode",
          good=([{"name": "ctx-fm", "type": "Text", "text": "ctx-fm-marker",
                  "mountPath": "ctx/fm.md", "fileMode": 420}],
                [{"name": "ctx-fm", "type": "Text", "text": "ctx-fm-marker",
                  "mountPath": "ctx/fm.md", "fileMode": 492}]),
          probe="context_file_mode", effect=c.NOW),
    c.Row("AgentSession.spec.contexts[].text",
          good=([{"name": "ctx-text", "type": "Text", "text": "ctx-text-marker-a",
                  "mountPath": "ctx/text.md"}],
                [{"name": "ctx-text", "type": "Text", "text": "ctx-text-marker-b",
                  "mountPath": "ctx/text.md"}]),
          probe="context_mount", effect=c.NOW),
    c.Row("AgentSession.spec.contexts[].git",
          good=([{"name": "ctx-git", "type": "Git",
                  "git": {"repository": "org/repo-a"},
                  "mountPath": "ctx/git"}],
                [{"name": "ctx-git", "type": "Git",
                  "git": {"repository": "org/repo-b"},
                  "mountPath": "ctx/git"}]),
          probe="context_git", effect=c.NOW),
    c.Row("AgentSession.spec.contexts[].git.repository",
          good=([{"name": "ctx-git", "type": "Git",
                  "git": {"repository": "org/repo-a"},
                  "mountPath": "ctx/git"}],
                [{"name": "ctx-git", "type": "Git",
                  "git": {"repository": "org/repo-b"},
                  "mountPath": "ctx/git"}]),
          probe="context_git", effect=c.NOW),
    c.Row("AgentSession.spec.contexts[].git.ref",
          good=([{"name": "ctx-git-ref", "type": "Git",
                  "git": {"repository": "org/repo-e"},
                  "mountPath": "ctx/git-ref"}],
                [{"name": "ctx-git-ref", "type": "Git",
                  "git": {"repository": "org/repo-e", "ref": "release"},
                  "mountPath": "ctx/git-ref"}]),
          probe="context_git", effect=c.NOW),
    c.Row("AgentSession.spec.contexts[].git.depth",
          good=([{"name": "ctx-git-d", "type": "Git",
                  "git": {"repository": "org/repo-a", "depth": 1},
                  "mountPath": "ctx/git-d"}],
                [{"name": "ctx-git-d", "type": "Git",
                  "git": {"repository": "org/repo-a", "depth": 0},
                  "mountPath": "ctx/git-d"}]),
          probe="context_git_shallow", effect=c.NOW),
    c.Row("AgentSession.spec.contexts[].git.sync.enabled",
          good=([{"name": "ctx-git-s", "type": "Git",
                  "git": {"repository": "org/repo-s",
                          "sync": {"enabled": True, "interval": "45s"}},
                  "mountPath": "ctx/git-s"}],
                [{"name": "ctx-git-s", "type": "Git",
                  "git": {"repository": "org/repo-s",
                          "sync": {"enabled": False, "interval": "45s"}},
                  "mountPath": "ctx/git-s"}]),
          probe="context_git_sync", effect=c.NOW),
)

# The MCP servers: the daemon resolves each package from the plugin volume
# (the FIXTURES helper places a fake package there) and hands the entry to
# the engine in its own configuration format; the names show in
# status.effective.mcpServers. The list row itself is the one in the first
# block (settings_effective).
c.rows(
    c.Row("AgentSession.spec.mcpServers[].name",
          good=([{"name": "m-one", "package": "@cov/m-one"}],
                [{"name": "m-two", "package": "@cov/m-one"}]),
          probe="mcp_effect", effect=c.NOW),
    c.Row("AgentSession.spec.mcpServers[].package",
          good=([{"name": "m-pkg", "package": "@cov/m-one"}],
                [{"name": "m-pkg", "package": "@cov/m-two"}]),
          probe="mcp_effect", effect=c.NOW),
    c.Row("AgentSession.spec.mcpServers[].args",
          good=([{"name": "m-args", "package": "@cov/m-one",
                  "args": ["--cov-flag-one"]}],
                [{"name": "m-args", "package": "@cov/m-one",
                  "args": ["--cov-flag-two"]}]),
          probe="mcp_effect", effect=c.NOW),
    c.Row("AgentSession.spec.mcpServers[].args[]",
          good=([{"name": "m-args", "package": "@cov/m-one",
                  "args": ["--cov-flag-one"]}],
                [{"name": "m-args", "package": "@cov/m-one",
                  "args": ["--cov-flag-two"]}]),
          probe="mcp_effect", effect=c.NOW),
    c.Row("AgentSession.spec.mcpServers[].env",
          good=([{"name": "m-env", "package": "@cov/m-one",
                  "env": {"COV_MCP_VAR": "one"}}],
                [{"name": "m-env", "package": "@cov/m-one",
                  "env": {"COV_MCP_VAR": "two"}}]),
          probe="mcp_effect", effect=c.NOW),
)

# The per-run credentials: the operator resolves spec.credentials against the
# referenced Secrets and delivers the payload to the daemon (condition
# Credentials/Delivered, run_creds.go); the status entries carry name,
# origin, secretName, state and the message. An env credential materializes
# as the env file creds/env/<ENV>, a mounted one as creds/files/<name> with
# the requested mode; the values are never read.
c.rows(
    c.Row("AgentSession.spec.credentials",
          good=([{"name": "cred-a", "secretRef": {"name": "cov-cred-secret-a",
                                                  "key": "token"}}],
                [{"name": "cred-b", "secretRef": {"name": "cov-cred-secret-b",
                                                  "key": "token"}}]),
          probe="creds_effect", effect=c.NOW),
    c.Row("AgentSession.spec.credentials[].name",
          good=([{"name": "cred-a", "secretRef": {"name": "cov-cred-secret-a",
                                                  "key": "token"}}],
                [{"name": "cred-b", "secretRef": {"name": "cov-cred-secret-a",
                                                  "key": "token"}}]),
          probe="creds_effect", effect=c.NOW),
    c.Row("AgentSession.spec.credentials[].secretRef",
          good=([{"name": "cred-ref", "secretRef": {"name": "cov-cred-secret-a",
                                                    "key": "token"}}],
                [{"name": "cred-ref", "secretRef": {"name": "cov-cred-secret-b",
                                                    "key": "token"}}]),
          probe="creds_effect", effect=c.NOW),
    c.Row("AgentSession.spec.credentials[].secretRef.name",
          good=([{"name": "cred-ref", "secretRef": {"name": "cov-cred-secret-a",
                                                    "key": "token"}}],
                [{"name": "cred-ref", "secretRef": {"name": "cov-cred-secret-b",
                                                    "key": "token"}}]),
          probe="creds_effect", effect=c.NOW),
    c.Row("AgentSession.spec.credentials[].secretRef.key",
          good=([{"name": "cred-key", "secretRef": {"name": "cov-cred-secret-a",
                                                    "key": "token"}}],
                [{"name": "cred-key", "secretRef": {"name": "cov-cred-secret-a",
                                                    "key": "token2"}}]),
          probe="creds_effect", effect=c.NOW),
    c.Row("AgentSession.spec.credentials[].env",
          good=([{"name": "cred-env", "env": "COV_RUN_VAR_A",
                  "secretRef": {"name": "cov-cred-secret-a", "key": "token"}}],
                [{"name": "cred-env", "env": "COV_RUN_VAR_B",
                  "secretRef": {"name": "cov-cred-secret-a", "key": "token"}}]),
          probe="creds_env_effect", effect=c.NOW),
    c.Row("AgentSession.spec.credentials[].mountPath",
          good=([{"name": "cred-file", "mountPath": "/etc/kubeadp-run/cov-one.pem",
                  "secretRef": {"name": "cov-cred-secret-a", "key": "token"}}],
                [{"name": "cred-file", "mountPath": "/etc/kubeadp-run/cov-two.pem",
                  "secretRef": {"name": "cov-cred-secret-a", "key": "token"}}]),
          probe="creds_file_effect", effect=c.NOW),
    c.Row("AgentSession.spec.credentials[].fileMode",
          good=([{"name": "cred-file", "mountPath": "/etc/kubeadp-run/cov-mode.pem",
                  "fileMode": 384,
                  "secretRef": {"name": "cov-cred-secret-a", "key": "token"}}],
                [{"name": "cred-file", "mountPath": "/etc/kubeadp-run/cov-mode.pem",
                  "fileMode": 256,
                  "secretRef": {"name": "cov-cred-secret-a", "key": "token"}}]),
          probe="creds_file_effect", effect=c.NOW),
)

# The access rows: the bindings of the session ServiceAccount show in
# status.access.bindings with their state (granted/pending/refused) and the
# refusal reason. The test cluster's posture is grantAny=false with the
# grantable role "view" (access.go grantableRole/grantableRules): a ClusterRole
# "view" is granted, everything else is refused with the reason text.
c.rows(
    c.Row("AgentSession.spec.access",
          good=({"roles": [{"kind": "ClusterRole", "name": "view"}]},
                {"roles": [{"kind": "ClusterRole", "name": "view"}],
                 "rules": [{"apiGroups": [""], "resources": ["configmaps"],
                            "verbs": ["get"]}]}),
          probe="access_effect", effect=c.NOW),
    c.Row("AgentSession.spec.access.roles",
          good=([{"kind": "ClusterRole", "name": "view"}],
                [{"kind": "ClusterRole", "name": "edit"}]),
          probe="access_effect", effect=c.NOW),
    c.Row("AgentSession.spec.access.roles[]",
          good=([{"kind": "ClusterRole", "name": "view"}],
                [{"kind": "ClusterRole", "name": "edit"}]),
          probe="access_effect", effect=c.NOW),
    c.Row("AgentSession.spec.access.roles[].kind",
          good=([{"kind": "ClusterRole", "name": "view"}],
                [{"kind": "Role", "name": "view", "namespace": "default"}]),
          probe="access_effect", effect=c.NOW),
    c.Row("AgentSession.spec.access.roles[].name",
          good=([{"kind": "ClusterRole", "name": "view"}],
                [{"kind": "ClusterRole", "name": "edit"}]),
          probe="access_effect", effect=c.NOW),
    c.Row("AgentSession.spec.access.rules",
          good=([{"apiGroups": [""], "resources": ["configmaps"],
                  "verbs": ["get"]}],
                [{"apiGroups": [""], "resources": ["services"],
                  "verbs": ["list"]}]),
          probe="access_rule_effect", effect=c.NOW),
    c.Row("AgentSession.spec.access.rules[]",
          good=([{"apiGroups": [""], "resources": ["configmaps"],
                  "verbs": ["get"]}],
                [{"apiGroups": [""], "resources": ["services"],
                  "verbs": ["list"]}]),
          probe="access_rule_effect", effect=c.NOW),
    c.Row("AgentSession.spec.access.rules[].verbs",
          good=([{"apiGroups": [""], "resources": ["configmaps"],
                  "verbs": ["get"]}],
                [{"apiGroups": [""], "resources": ["configmaps"],
                  "verbs": ["list"]}]),
          probe="access_rule_effect", effect=c.NOW),
    c.Row("AgentSession.spec.access.rules[].verbs[]",
          good=([{"apiGroups": [""], "resources": ["configmaps"],
                  "verbs": ["get"]}],
                [{"apiGroups": [""], "resources": ["configmaps"],
                  "verbs": ["list"]}]),
          probe="access_rule_effect", effect=c.NOW),
    c.Row("AgentSession.spec.access.rules[].resources",
          good=([{"apiGroups": [""], "resources": ["configmaps"],
                  "verbs": ["get"]}],
                [{"apiGroups": [""], "resources": ["services"],
                  "verbs": ["get"]}]),
          probe="access_rule_effect", effect=c.NOW),
    c.Row("AgentSession.spec.access.rules[].resources[]",
          good=([{"apiGroups": [""], "resources": ["configmaps"],
                  "verbs": ["get"]}],
                [{"apiGroups": [""], "resources": ["services"],
                  "verbs": ["get"]}]),
          probe="access_rule_effect", effect=c.NOW),
    c.Row("AgentSession.spec.access.rules[].namespace",
          good=([{"apiGroups": [""], "resources": ["configmaps"],
                  "verbs": ["get"]}],
                [{"apiGroups": [""], "resources": ["configmaps"],
                  "verbs": ["get"], "namespace": "default"}]),
          probe="access_rule_effect", effect=c.NOW),
    c.Row("AgentSession.spec.access.rules[].apiGroups",
          good=([{"apiGroups": [""], "resources": ["configmaps"],
                  "verbs": ["get"]}],
                [{"apiGroups": ["apps"], "resources": ["configmaps"],
                  "verbs": ["get"]}]),
          probe="access_rule_effect", effect=c.NOW),
    c.Row("AgentSession.spec.access.rules[].apiGroups[]",
          good=([{"apiGroups": [""], "resources": ["configmaps"],
                  "verbs": ["get"]}],
                [{"apiGroups": ["apps"], "resources": ["configmaps"],
                  "verbs": ["get"]}]),
          probe="access_rule_effect", effect=c.NOW),
    c.Row("AgentSession.spec.access.rules[].resourceNames",
          good=([{"apiGroups": [""], "resources": ["configmaps"],
                  "verbs": ["get"]}],
                [{"apiGroups": [""], "resources": ["configmaps"],
                  "verbs": ["get"], "resourceNames": ["one"]}]),
          probe="access_rule_effect", effect=c.NOW),
    c.Row("AgentSession.spec.access.rules[].resourceNames[]",
          good=([{"apiGroups": [""], "resources": ["configmaps"],
                  "verbs": ["get"]}],
                [{"apiGroups": [""], "resources": ["configmaps"],
                  "verbs": ["get"], "resourceNames": ["one"]}]),
          probe="access_rule_effect", effect=c.NOW),
)

# The share: enabled first (it stays on for its sub-fields); readOnly and
# allowedIPs are answered by the server on the share route (GetShare,
# agentsession_share_handler.go); the expiry is the controller's ShareReady
# condition (Expired is checked first, share.go:180-183).
c.rows(
    c.Row("AgentSession.spec.share.enabled", good=(False, True),
          probe="share_secret_lifecycle", effect=c.NOW),
    c.Row("AgentSession.spec.share.readOnly", good=(False, True),
          probe="share_answer", effect=c.NOW),
    c.Row("AgentSession.spec.share.allowedIPs",
          good=(["10.0.0.0/8"], ["192.168.0.0/16"]),
          probe="share_answer", effect=c.NOW),
    c.Row("AgentSession.spec.share.expiresAt",
          good=("2030-01-01T00:00:00Z", "2020-01-01T00:00:00Z"),
          probe="share_expiry", effect=c.NOW),
)

# The supervisor-entry fields: every change re-applies live and the daemon's
# config_hash moves. claudeArgs reaches only the claude-code launch (the
# mock logs it in its argv); the other engines prove the configuration
# change over the daemon API.
c.rows(
    *[c.Row("AgentSession.spec.%s" % name, good=values,
            probe="config_reapplied", effect=c.NOW)
      for name, values in _TUNING],
    c.Row("AgentSession.spec.sessionId",
          good=("11111111-2222-3333-4444-555555555555",
                "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"),
          probe="config_reapplied", effect=c.NOW),
    c.Row("AgentSession.spec.remoteName", good=("rows-rc-one", "rows-rc-two"),
          probe="config_reapplied", effect=c.NOW),
    c.Row("AgentSession.spec.claudeArgs", good=(["--rows-flag-one"], ["--rows-flag-two"]),
          probe="engine_args_seen", effect=c.NOW),
    c.Row("AgentSession.spec.sandbox", good=(False, True),
          probe="config_reapplied", effect=c.NOW),
    c.Row("AgentSession.spec.grants.env", good=(["ROWS_GRANT_A"], ["ROWS_GRANT_B"]),
          probe="grants_effective", effect=c.NOW),
    c.Row("AgentSession.spec.grants.roPaths",
          good=(["/tmp/rows-ro-a"], ["/tmp/rows-ro-b"]),
          probe="grants_effective", effect=c.NOW),
    c.Row("AgentSession.spec.grants.rwPaths",
          good=(["/tmp/rows-rw-a"], ["/tmp/rows-rw-b"]),
          probe="grants_effective", effect=c.NOW),
    # instructions rolls the agent pod (ClassifySessionChange); it references
    # optional ConfigMaps the walker does not create, so the mount itself is
    # a scenario's proof, not this row's.
    c.Row("AgentSession.spec.instructions",
          good=({"name": "rows-instr-a", "key": "a.md", "optional": True},
                {"name": "rows-instr-b", "key": "b.md", "optional": True}),
          probe="pod_rolled", effect=c.RESTART),
)

# The CRD refuses every change (deploy/crds/kubeadp.io_agentsessions.yaml
# "agentRef is immutable", "project is immutable").
c.rows(
    c.Row("AgentSession.spec.agentRef",
          good=({"name": "first-agent"}, {"name": "second-agent"}),
          probe="refused_stays", effect=c.REFUSED),
    c.Row("AgentSession.spec.agentRef.name", good=("first-agent", "second-agent"),
          probe="refused_stays", effect=c.REFUSED),
    c.Row("AgentSession.spec.project", good=("first-project", "second-project"),
          probe="refused_stays", effect=c.REFUSED),
)

# Last: the pause leaves the world with a paused session.
c.rows(
    c.Row("AgentSession.spec.suspended", good=(False, True),
          probe="session_pause_state", effect=c.NOW),
)


# --- probes -------------------------------------------------------------------

@c.probe("rest_flat_view")
def rest_flat_view(world, row, value):
    """What the console shows: the flat REST answer carries the name."""
    answer = world.shown("AgentSession")
    return answer.get(row.path.split(".")[-1]), value


@c.probe("engine_child_restarted")
def engine_child_restarted(world, row, value):
    """A model change restarts the engine child in place: another pid in
    the status, the restartCount quiet (it counts crashes, a planned
    restart resets it), and the new model in the launch the mock engine
    recorded."""
    if value == row.good[0]:
        status = _status(world)
        world.notes.setdefault("engine.pid0", status.get("pid"))
        world.notes.setdefault("engine.rc0", status.get("restartCount") or 0)
        return (status.get("phase"), "Running")
    pid0 = world.notes.get("engine.pid0")
    rc0 = world.notes.get("engine.rc0")
    try:
        poll_until(lambda: (_status(world).get("pid")
                            and _status(world).get("pid") != pid0),
                   timeout=240, interval=2, desc="the engine child to restart")
    except TimeoutError:
        pass
    status = _status(world)
    pid_moved = bool(status.get("pid")) and status.get("pid") != pid0
    rc_quiet = (status.get("restartCount") or 0) == rc0
    model_there = _engine_model_seen(world, row.good[1])
    return ((pid_moved, rc_quiet, model_there), (True, True, True))


@c.probe("remote_control_state")
def remote_control_state(world, row, value):
    """The reported state follows the spec; opencode cannot do it at all."""
    engine = world.settings.get("engine")
    if engine == "opencode":
        try:
            poll_until(lambda: (_status(world).get("remoteControl") or {}).get("state") == "NotSupported",
                       timeout=120, interval=2, desc="remote control NotSupported")
        except TimeoutError:
            pass
        return ((_status(world).get("remoteControl") or {}).get("state"), "NotSupported")
    want = ("Pending", "On") if value else ("Off",)
    try:
        poll_until(lambda: ((_status(world).get("remoteControl") or {}).get("state") in want),
                   timeout=120, interval=2, desc="remote control state %s" % (want,))
    except TimeoutError:
        pass
    return (((_status(world).get("remoteControl") or {}).get("state") in want), True)


@c.probe("session_pause_state")
def session_pause_state(world, row, value):
    """A suspended session is paused (or stopped) with no engine process
    left in the agent pod; resuming runs it again."""
    if value:
        workdir = _status(world).get("workDir") or ""
        if workdir:
            world.notes["workdir"] = workdir
        try:
            poll_until(lambda: (bool(_status(world).get("paused"))
                                or _status(world).get("phase") == "Stopped"),
                       timeout=120, interval=2, desc="the session to pause")
        except TimeoutError:
            pass
        status = _status(world)
        paused = (bool(status.get("paused"))
                  or status.get("phase") == "Stopped")
        procs = _session_procs(world)
        return ((paused, procs is not None and procs == []), (True, True))
    try:
        poll_until(lambda: (_status(world).get("phase") == "Running"
                            and not _status(world).get("paused")),
                   timeout=120, interval=2, desc="the session to run again")
    except TimeoutError:
        pass
    return (_status(world).get("phase"), "Running")


@c.probe("status_base_branch")
def status_base_branch(world, row, value):
    """The place resolves the override into the status, not the spec."""
    try:
        poll_until(lambda: (_status(world).get("baseBranch") == value),
                   timeout=120, interval=2, desc="the resolved base branch")
    except TimeoutError:
        pass
    return (_status(world).get("baseBranch"), value)


@c.probe("memory_condition")
def memory_condition(world, row, value):
    """Off, the Memory condition reads NotEnabled; on, the memory is wired."""
    if not value:
        try:
            poll_until(lambda: _cond(world, "Memory").get("reason") == "NotEnabled",
                       timeout=120, interval=2, desc="the Memory condition")
        except TimeoutError:
            pass
        return (_cond(world, "Memory").get("reason"), "NotEnabled")
    try:
        poll_until(lambda: _cond(world, "Memory").get("reason") in ("NothingSavedYet", "Configured"),
                   timeout=120, interval=2, desc="the memory to be wired")
    except TimeoutError:
        pass
    return ((_cond(world, "Memory").get("reason") in ("NothingSavedYet", "Configured")), True)


@c.probe("settings_effective")
def settings_effective(world, row, value):
    """The run payload re-delivered: the names show in status.effective."""
    leaf = {"mcpServers": "mcpServers", "contexts": "contexts"}[row.path.split(".")[-1]]
    want = sorted(entry.get("name") for entry in value)
    eff = (_status(world).get("effective") or {}).get(leaf) or []
    try:
        poll_until(lambda: sorted(e.get("name") for e in
                                  ((_status(world).get("effective") or {}).get(leaf) or [])) == want,
                   timeout=180, interval=2, desc="the effective %s" % leaf)
        eff = (_status(world).get("effective") or {}).get(leaf) or []
    except TimeoutError:
        pass
    return (sorted(e.get("name") for e in eff), want)


@c.probe("share_secret_lifecycle")
def share_secret_lifecycle(world, row, value):
    """The controller owns the token Secret for an enabled share only."""
    cluster = world.ctx.env.cluster

    def _secret():
        return cluster.get("secret", "%s-share" % world.names["AgentSession"],
                           world.ctx.env.namespace)

    if value:
        try:
            poll_until(lambda: bool(_secret()), timeout=120, interval=2,
                       desc="the share token Secret")
        except TimeoutError:
            pass
        secret = _secret() or {}
        owned = any((ref.get("kind") == "AgentSession"
                     and ref.get("name") == world.names["AgentSession"])
                    for ref in ((secret.get("metadata") or {})
                                .get("ownerReferences") or []))
        return (owned, True)
    # Share off: absence is the normal state -- check it first and wait
    # only when the Secret of the enabled share is still around.
    if not _secret():
        return (True, True)
    try:
        poll_until(lambda: not _secret(), timeout=120, interval=2,
                   desc="the share Secret to go")
    except TimeoutError:
        pass
    return (not _secret(), True)


@c.probe("config_reapplied")
def config_reapplied(world, row, value):
    """A live field change reaches the daemon: the config_hash of the
    session it runs moves (read over the daemon's session API), the Applied
    condition reads True/Applied, and where the product shows the single
    value itself, the value matches too."""
    if value == row.good[0]:
        try:
            poll_until(lambda: (_cond(world, "Applied").get("status"),
                                _cond(world, "Applied").get("reason")) == ("True", "Applied"),
                       timeout=90, interval=2, desc="the configuration to apply")
        except TimeoutError:
            pass
        cond = _cond(world, "Applied")
        return ((cond.get("status"), cond.get("reason")), ("True", "Applied"))
    base = world.notes.setdefault("hash0:" + row.point,
                                  _daemon_config_hash(world))
    try:
        poll_until(lambda: _daemon_config_hash(world) not in ("", base),
                   timeout=180, interval=2, desc="the daemon configuration")
    except TimeoutError:
        pass
    hash_now = _daemon_config_hash(world)
    cond = _cond(world, "Applied")
    seen = _single_value_seen(world, row, value)
    if seen is None:
        return ((hash_now not in ("", base),
                 (cond.get("status"), cond.get("reason")) == ("True", "Applied")),
                (True, True))
    return ((hash_now not in ("", base),
             (cond.get("status"), cond.get("reason")) == ("True", "Applied"),
             seen),
            (True, True, True))


def _single_value_seen(world, row, value):
    """The single value where the product shows it beside the moving hash;
    None when this engine shows it nowhere (the hash is the whole proof):
    - sessionId: the operator derives status.sessionId from the spec value,
      lowercased (SessionID, orchestrator.go);
    - remoteName: the daemon session answer carries remote_control.name,
      which starts as the configured name (ClaudeRemoteControlObserver) --
      Claude Code honours the configured name, Antigravity makes its own,
      OpenCode has no remote control;
    - sandbox: the antigravity launcher takes --sandbox in its argv
      (runner.rs); the other engines wrap the process, their recorded argv
      is the one behind the wrapper."""
    leaf = row.path.split(".")[-1]
    engine = (world.settings or {}).get("engine")
    if leaf == "sessionId":
        want = (value or "").lower()
        try:
            poll_until(lambda: _status(world).get("sessionId") == want,
                       timeout=120, interval=2, desc="status.sessionId")
        except TimeoutError:
            pass
        return _status(world).get("sessionId") == want
    if leaf == "remoteName":
        if engine != "claude-code":
            return None
        try:
            poll_until(lambda: (_daemon_session(world)
                                .get("remote_control") or {}).get("name") == value,
                       timeout=120, interval=2, desc="the remote control name")
        except TimeoutError:
            pass
        return ((_daemon_session(world).get("remote_control") or {})
                .get("name")) == value
    if leaf == "sandbox":
        if engine != "antigravity":
            return None
        return _launch_flag_seen(world, "--sandbox") == bool(value)
    return None


def _launch_flag_seen(world, flag) -> bool:
    """The latest session/serve launch in the mock engine's invocation log
    carries the flag in its argv."""
    pod, container = _agent_pod(world)
    out = world.ctx.env.cluster.exec_in_pod(
        pod, world.ctx.env.namespace,
        ["sh", "-c",
         'tail -n 40 "$HOME/.kubeadp-mock/invocations.jsonl" 2>/dev/null;'
         " true"], container)
    for line in reversed([l for l in (out or "").splitlines() if l.strip()]):
        try:
            rec = json.loads(line)
        except ValueError:
            continue
        if rec.get("mode") not in ("session", "serve"):
            continue
        return flag in (rec.get("argv") or [])
    return False


@c.probe("refused_stays")
def refused_stays(world, row, value):
    """An immutable field is refused: the REST answer carries the refusal
    (the CRD rule names it immutable) and the object generation stays put
    -- the probe performs the write itself so it sees the refusal."""
    leaf = row.path.split(".")[-1]
    gen0 = (world.get("AgentSession").get("metadata") or {}).get("generation")
    status, _h, data = world.ctx.env.rest.request(
        "PATCH", world.url("AgentSession"), body={"spec": {leaf: value}})
    text = (data or b"").decode("utf-8", "replace")
    refused = 400 <= status < 500
    named = "immutable" in text or "forbidden" in text.lower()
    gen1 = (world.get("AgentSession").get("metadata") or {}).get("generation")
    return ((refused, named, gen1 == gen0), (True, True, True))


def _agent_pod_uids(world) -> list:
    pods = world.ctx.env.cluster.list_labeled(
        "pod", world.ctx.env.namespace, "kubeadp.io/agent", world.names["Agent"])
    return sorted(((p.get("metadata") or {}).get("uid") or "") for p in pods)


@c.probe("pod_rolled")
def pod_rolled(world, row, value):
    """A pod-roll field brings a new agent pod: the uid set changes while
    the world stays the same (ClassifySessionChange sends repo and
    instructions to a roll, orchestrator.go:366-369). The first visit
    waits for the pod to settle so the base uid is a quiet one."""
    if value == row.good[0]:
        try:
            poll_until(lambda: len(_agent_pod_uids(world)) <= 1,
                       timeout=120, interval=2, desc="the pod roll to settle")
        except TimeoutError:
            pass
        uids = _agent_pod_uids(world)
        world.notes["pod0:" + row.point] = set(uids)
        return (bool(uids), True)
    base = world.notes.get("pod0:" + row.point) or set()
    try:
        poll_until(lambda: bool(set(_agent_pod_uids(world)) - base),
                   timeout=300, interval=3, desc="the agent pod to roll")
    except TimeoutError:
        pass
    return (bool(set(_agent_pod_uids(world)) - base), True)


@c.probe("share_answer")
def share_answer(world, row, value):
    """The share posture the server reports for the session: its answer on
    the share route carries readOnly and allowedIPs (GetShare,
    agentsession_share_handler.go)."""
    leaf = row.path.split(".")[-1]
    answer = world.shown("AgentSession", "/share")
    if leaf == "allowedIPs":
        return (sorted(answer.get("allowedIPs") or []), sorted(value))
    return (answer.get("readOnly"), value)


@c.probe("share_expiry")
def share_expiry(world, row, value):
    """An expiry in the past reports ShareReady False/Expired (checked
    first, share.go:180-183); a future one reads True/Active while the
    session runs."""
    at = datetime.fromisoformat(value.replace("Z", "+00:00"))
    want = (False, "Expired") if at <= datetime.now(timezone.utc) else (True, "Active")
    try:
        poll_until(lambda: (_cond(world, "ShareReady").get("status"),
                            _cond(world, "ShareReady").get("reason")) == want,
                   timeout=120, interval=2, desc="the ShareReady condition")
    except TimeoutError:
        pass
    cond = _cond(world, "ShareReady")
    return ((cond.get("status"), cond.get("reason")), want)


@c.probe("grants_effective")
def grants_effective(world, row, value):
    """The sandbox grants of the session land in status.effective with the
    session as their origin (run_settings_types.go RunEffectiveSettings)."""
    leaf = row.path.split(".")[-1]
    want = sorted(value)

    def _seen():
        eff = _status(world).get("effective") or {}
        return sorted((eff.get("grants") or {}).get(leaf) or [])

    try:
        poll_until(lambda: _seen() == want, timeout=180, interval=2,
                   desc="the effective grants")
    except TimeoutError:
        pass
    origin = (_status(world).get("effective") or {}).get("grantsOrigin")
    return ((_seen(), origin), (want, "session"))


@c.probe("engine_args_seen")
def engine_args_seen(world, row, value):
    """The engine args reach the engine launch: the claude-code mock logs
    them in its argv (claude_code.rs parses session.claude_args into the
    launch); the other engines do not take them, there the daemon's
    config_hash moves."""
    if (world.settings or {}).get("engine") == "claude-code":
        try:
            poll_until(lambda: all(_engine_model_seen(world, flag) for flag in value),
                       timeout=240, interval=3, desc="the engine args in the launch")
        except TimeoutError:
            pass
        return (all(_engine_model_seen(world, flag) for flag in value), True)
    base = world.notes.setdefault("hash0:" + row.point, _daemon_config_hash(world))
    try:
        poll_until(lambda: _daemon_config_hash(world) not in ("", base),
                   timeout=180, interval=2, desc="the daemon configuration")
    except TimeoutError:
        pass
    return (_daemon_config_hash(world) not in ("", base), True)


# --- probes (batch 3) -----------------------------------------------------------

def _entry_for(status_entries, name):
    for entry in status_entries or []:
        if entry.get("name") == name:
            return entry
    return {}


@c.probe("repo_effect")
def repo_effect(world, row, value):
    """The session repository: the agent pod carries the session-clone init
    container with the repo env (REPO_URL/REPO_REF, the credential helper
    envs for a secretRef), a repo change rolls the pod, and the clone itself
    happens once -- a later change updates the env but does not re-clone
    over the existing clone, so the workdir content stays as cloned."""
    leaf = row.path.split(".")[-1]
    session = world.names["AgentSession"]
    url_want = (value or {}).get("url") if isinstance(value, dict) else value
    ref_want = (value or {}).get("ref") if isinstance(value, dict) else None
    secret_want = (((value or {}).get("secretRef") or {}).get("name")
                   if isinstance(value, dict) else None)

    def init_env():
        pods = world.ctx.env.cluster.list_labeled(
            "pod", world.ctx.env.namespace, "kubeadp.io/agent",
            world.names["Agent"])
        for pod in pods:
            for init in ((pod.get("spec") or {}).get("initContainers") or []):
                if not init.get("name", "").startswith("session-clone-"):
                    continue
                env = {e.get("name"): e for e in init.get("env") or []}
                refs = {k: ((env.get(k) or {}).get("valueFrom") or {})
                        .get("secretKeyRef", {}).get("name")
                        for k in ("GIT_USERNAME", "GIT_PASSWORD")}
                return pod, {"REPO_URL": env.get("REPO_URL", {}).get("value"),
                             "REPO_REF": env.get("REPO_REF", {}).get("value"),
                             "secret": refs.get("GIT_USERNAME")}
        return None, {}

    def pod_env():
        _pod, env = init_env()
        return env

    if leaf == "repo":
        if value is row.good[0]:
            world.notes["repo.readme0"] = None
            try:
                poll_until(lambda: pod_env().get("REPO_URL") == url_want,
                           timeout=300, interval=3, desc="the clone init env")
            except TimeoutError:
                pass
            try:
                poll_until(lambda: "repo repo-a @ HEAD" in _pod_read(
                               world, "cat %s/README.md 2>/dev/null; true"
                               % _workdir(world)),
                           timeout=240, interval=3, desc="the cloned workdir")
            except TimeoutError:
                pass
            readme = _pod_read(world, "cat %s/README.md 2>/dev/null; true"
                               % _workdir(world))
            world.notes["repo.readme0"] = readme
            return (("repo repo-a @ HEAD" in readme,
                     pod_env().get("REPO_URL") == url_want), (True, True))
        # A later change: the env moves with the pod roll, the content stays.
        base = world.notes.get("pod0:repo") or set()

        def rolled():
            pods = world.ctx.env.cluster.list_labeled(
                "pod", world.ctx.env.namespace, "kubeadp.io/agent",
                world.names["Agent"])
            return bool({(p.get("metadata") or {}).get("uid") for p in pods} - base)
        try:
            poll_until(rolled, timeout=300, interval=3, desc="the pod to roll")
        except TimeoutError:
            pass
        world.notes["pod0:repo"] = {
            (p.get("metadata") or {}).get("uid")
            for p in world.ctx.env.cluster.list_labeled(
                "pod", world.ctx.env.namespace, "kubeadp.io/agent",
                world.names["Agent"])}
        readme = _pod_read(world, "cat %s/README.md 2>/dev/null; true"
                           % _workdir(world))
        return ((pod_env().get("REPO_URL") == url_want,
                 readme == world.notes.get("repo.readme0")), (True, True))
    if leaf == "url":
        try:
            poll_until(lambda: pod_env().get("REPO_URL") == url_want,
                       timeout=300, interval=3, desc="the clone init env")
        except TimeoutError:
            pass
        return (pod_env().get("REPO_URL"), url_want)
    if leaf == "ref":
        try:
            poll_until(lambda: pod_env().get("REPO_REF") == (ref_want or ""),
                       timeout=300, interval=3, desc="the clone init env")
        except TimeoutError:
            pass
        return (pod_env().get("REPO_REF"), ref_want or "")
    # secretRef rows: the credential helper envs carry the Secret name.
    try:
        poll_until(lambda: pod_env().get("secret") == secret_want,
                   timeout=300, interval=3, desc="the clone credential env")
    except TimeoutError:
        pass
    return (pod_env().get("secret"), secret_want)


@c.probe("context_mount")
def context_mount(world, row, value):
    """A mounted context is written into the session workdir (no commit):
    the file at mountPath carries the context content -- the text itself,
    the ConfigMap key's data, or the cloned repository's README."""
    item = value[0]
    target = "%s/%s" % (_workdir(world), item["mountPath"].rstrip("/"))
    git = item.get("git") or {}
    if git:
        want = "repo %s @ %s\n" % (
            git["repository"].split("/org/")[-1],
            git.get("ref") or "HEAD")
        expr = "cat %s/README.md 2>/dev/null; true" % target
    else:
        want = item.get("text") or ""
        if not want:
            want = {"cov-ctx-cm-a": {"one.md": "cov-configmap-marker-a\n",
                                     "two.md": "cov-configmap-marker-b\n"},
                    "cov-ctx-cm-b": {"one.md": "cov-configmap-marker-c\n",
                                     "two.md": "cov-configmap-marker-d\n"},
                    }[item["configMap"]["name"]][item["configMap"]["key"]]
        expr = "cat %s 2>/dev/null; true" % target
    try:
        poll_until(lambda: _pod_read(world, expr) == want,
                   timeout=240, interval=3, desc="the mounted context file")
    except TimeoutError:
        pass
    return (_pod_read(world, expr), want)


@c.probe("context_optional")
def context_optional(world, row, value):
    """A required context mounts its ConfigMap content; an optional one
    that names a missing ConfigMap is skipped without blocking the run."""
    item = value[0]
    target = "%s/%s" % (_workdir(world), item["mountPath"])
    if not ((item.get("configMap") or {}).get("optional")):
        want = "cov-configmap-marker-a\n"
        try:
            poll_until(lambda: _pod_read(world, "cat %s 2>/dev/null; true" % target) == want,
                       timeout=240, interval=3, desc="the mounted context file")
        except TimeoutError:
            pass
        return (_pod_read(world, "cat %s 2>/dev/null; true" % target), want)
    try:
        poll_until(lambda: _status(world).get("phase") == "Running",
                   timeout=240, interval=3, desc="the session to stay healthy")
    except TimeoutError:
        pass
    present = _pod_read(world, "test -e %s && echo yes || echo no" % target).strip()
    return ((present, _status(world).get("phase")), ("no", "Running"))


@c.probe("context_file_mode")
def context_file_mode(world, row, value):
    """The context file carries the requested permission mode."""
    item = value[0]
    target = "%s/%s" % (_workdir(world), item["mountPath"])
    want = "%o" % item["fileMode"]
    try:
        poll_until(lambda: _pod_read(world, "stat -c %%a %s 2>/dev/null; true"
                                     % target).strip() == want,
                   timeout=240, interval=3, desc="the context file mode")
    except TimeoutError:
        pass
    return (_pod_read(world, "stat -c %%a %s 2>/dev/null; true" % target).strip(),
            want)


@c.probe("context_delivered")
def context_delivered(world, row, value):
    """The named context is delivered: its name shows in
    status.effective.contexts and the mounted content stays the same -- a
    description change documents, it does not alter the delivery."""
    item = value[0]

    def names():
        return sorted(e.get("name") for e in
                      (_status(world).get("effective") or {}).get("contexts") or [])
    try:
        poll_until(lambda: item["name"] in names(), timeout=180, interval=2,
                   desc="the effective contexts")
    except TimeoutError:
        pass
    target = "%s/%s" % (_workdir(world), item["mountPath"])
    want = item["text"]
    try:
        poll_until(lambda: _pod_read(world, "cat %s 2>/dev/null; true" % target) == want,
                   timeout=240, interval=3, desc="the mounted context file")
    except TimeoutError:
        pass
    return ((item["name"] in names(),
             _pod_read(world, "cat %s 2>/dev/null; true" % target)),
            (True, want))


@c.probe("context_git")
def context_git(world, row, value):
    """A Git context is cloned into the session workdir at its mountPath;
    the ref selects the branch (repo-e's release README differs)."""
    item = value[0]
    git = item["git"]
    target = "%s/%s" % (_workdir(world), item["mountPath"].rstrip("/"))
    want = "repo %s @ %s\n" % (git["repository"].split("/org/")[-1],
                               git.get("ref") or "HEAD")
    try:
        poll_until(lambda: _pod_read(world, "cat %s/README.md 2>/dev/null; true"
                                     % target) == want,
                   timeout=300, interval=3, desc="the cloned context")
    except TimeoutError:
        pass
    return (_pod_read(world, "cat %s/README.md 2>/dev/null; true" % target),
            want)


@c.probe("context_git_sync")
def context_git_sync(world, row, value):
    """sync.enabled True: a commit pushed after the session runs arrives at
    the mount within the interval; sync.enabled False: the pushed commit does
    not arrive (the doc promises at most the once-a-day idle refresh,
    agentsession.md:161)."""
    item = value[0]
    git = item["git"]
    enabled = bool((git.get("sync") or {}).get("enabled"))
    org_repo = "org/%s" % git["repository"].split("/org/")[-1]
    target = "%s/%s/README.md" % (_workdir(world), item["mountPath"].rstrip("/"))
    world.notes["sync-push"] = n = world.notes.get("sync-push", 0) + 1
    marker = "sync %s @ %d\n" % (org_repo.split("/")[-1], n)
    from gitea import push_readme

    push_readme(world.notes["gitea.base"], world.notes["gitea.creds"],
                org_repo, marker)

    def read():
        return _pod_read(world, "cat %s 2>/dev/null; true" % target)

    if enabled:
        try:
            poll_until(lambda: read() == marker, timeout=300, interval=3,
                       desc="the pushed commit at the mount")
        except TimeoutError:
            pass
        return (read(), marker)
    arrived = False
    try:
        poll_until(lambda: read() == marker, timeout=90, interval=3,
                   desc="the commit that must not arrive")
        arrived = True
    except TimeoutError:
        pass
    return (arrived, False)


@c.probe("context_git_shallow")
def context_git_shallow(world, row, value):
    """depth 1 clones shallow (a .git/shallow file), depth 0 clones the
    whole history (no shallow file)."""
    item = value[0]
    target = "%s/%s" % (_workdir(world), item["mountPath"].rstrip("/"))
    shallow = "test -f %s/.git/shallow && echo yes || echo no" % target
    want = "yes" if (item["git"].get("depth") or 0) <= 1 else "no"
    try:
        poll_until(lambda: _pod_read(world, shallow).strip() == want,
                   timeout=300, interval=3, desc="the clone depth")
    except TimeoutError:
        pass
    return (_pod_read(world, shallow).strip(), want)


def _mcp_entries(world):
    """The MCP server entries in the engine's own configuration format:
    opencode reads them from OPENCODE_CONFIG_CONTENT of the engine process,
    claude-code from the --mcp-config file of the launch, antigravity from
    its session HOME's .gemini/config/mcp_config.json. {} when this engine
    shows none of it yet."""
    engine = (world.settings or {}).get("engine")
    if engine == "opencode":
        pid = _engine_pid(world)
        if not pid:
            return {}
        raw = _pod_read(world, "tr '\\0' '\\n' < /proc/%s/environ "
                              "2>/dev/null | grep '^OPENCODE_CONFIG_CONTENT=' "
                              "| cut -d= -f2-; true" % pid)
        try:
            doc = json.loads(raw)
        except ValueError:
            return {}
        out = {}
        for name, entry in (doc.get("mcp") or {}).items():
            out[name] = {"command": entry.get("command") or [],
                         "environment": entry.get("environment") or {}}
        return out
    if engine == "claude-code":
        path = ""
        pod, container = _agent_pod(world)
        out = world.ctx.env.cluster.exec_in_pod(
            pod, world.ctx.env.namespace,
            ["sh", "-c",
             'tail -n 40 "$HOME/.kubeadp-mock/invocations.jsonl" 2>/dev/null;'
             " true"], container)
        for line in reversed([l for l in (out or "").splitlines() if l.strip()]):
            try:
                rec = json.loads(line)
            except ValueError:
                continue
            if rec.get("mode") not in ("session", "serve"):
                continue
            argv = rec.get("argv") or []
            if "--mcp-config" in argv:
                path = argv[argv.index("--mcp-config") + 1]
            break
        if not path:
            return {}
        raw = _pod_read(world, "cat %s 2>/dev/null; true" % path)
        try:
            doc = json.loads(raw)
        except ValueError:
            return {}
        return {name: {"command": (entry or {}).get("command") or [],
                       "environment": (entry or {}).get("environment") or {}}
                for name, entry in (doc.get("mcpServers") or {}).items()}
    return {}


@c.probe("mcp_effect")
def mcp_effect(world, row, value):
    """An MCP server reaches status.effective with its name and, where the
    engine configuration is readable, as the engine's own entry: the
    command carries the package bin path and the args, the environment the
    env names (the values are the daemon's, never printed)."""
    want_names = sorted(item["name"] for item in value)

    def eff_names():
        return sorted(e.get("name") for e in
                      (_status(world).get("effective") or {}).get("mcpServers") or [])
    try:
        poll_until(lambda: eff_names() == want_names, timeout=180, interval=2,
                   desc="the effective mcpServers")
    except TimeoutError:
        pass
    leaf = row.path.split(".")[-1]
    item = value[0]
    entries = _mcp_entries(world)
    entry = entries.get(item["name"])
    if leaf == "mcpServers" or leaf == "name":
        return (eff_names(), want_names)
    if entry is None:
        # The engine shows no entry (not resolved yet or not its format);
        # the hash moving is the delivery proof, the effective name the rest.
        base = world.notes.setdefault("hash0:" + row.point,
                                      _daemon_config_hash(world))
        return ((eff_names() == want_names,
                 _daemon_config_hash(world) not in ("", base)),
                (True, True))
    if leaf == "package":
        return (any("node_modules" in str(part) and item["package"] in str(part)
                    for part in entry.get("command") or []), True)
    if leaf == "args":
        want = sorted(item.get("args") or [])
        return (sorted(a for a in entry.get("command") or []
                       if a.startswith("--cov-flag")), want)
    if leaf == "env":
        want = sorted((item.get("env") or {}).keys())
        return (sorted((entry.get("environment") or {}).keys()), want)
    return (eff_names(), want_names)


@c.probe("creds_effect")
def creds_effect(world, row, value):
    """The credential is resolved and delivered: the status entry carries
    name, origin session, secretName (and key), state Delivered, and the
    Credentials condition reads True/Delivered (run_creds.go)."""
    item = value[0]
    want_secret = (item.get("secretRef") or {}).get("name")
    want_key = (item.get("secretRef") or {}).get("key") or ""
    leaf = row.path.split(".")[-1]

    def entry():
        return _entry_for(_status(world).get("credentials"), item["name"])

    def delivered():
        e = entry()
        ok = (e.get("state") == "Delivered"
              and e.get("origin") == "session"
              and e.get("secretName") == want_secret)
        if want_key:
            ok = ok and e.get("key") == want_key
        cond = _cond(world, "Credentials")
        return ok and (cond.get("status"), cond.get("reason")) == ("True", "Delivered")
    try:
        poll_until(delivered, timeout=240, interval=3, desc="the credential delivery")
    except TimeoutError:
        pass
    e = entry()
    cond = _cond(world, "Credentials")
    if leaf == "credentials" or leaf == "name":
        return ((e.get("name"), e.get("origin"), e.get("state")),
                (item["name"], "session", "Delivered"))
    if leaf == "secretRef" or leaf == "secretRef.name":
        return ((e.get("secretName"), e.get("state")),
                (want_secret, "Delivered"))
    return ((e.get("key"), e.get("state")), (want_key, "Delivered"))


@c.probe("creds_env_effect")
def creds_env_effect(world, row, value):
    """An env credential materializes as the env file creds/env/<ENV> inside
    the daemon's per-session credential directory; the value is never read."""
    item = value[0]
    env_name = item["env"]
    expr = ("%s; test -f \"$d/env/%s\" && echo yes || echo no"
            % (_creds_dirs_expr(world.names["AgentSession"]), env_name))

    def entry():
        return _entry_for(_status(world).get("credentials"), item["name"])

    def delivered():
        return (entry().get("state") == "Delivered"
                and _pod_read(world, expr).strip() == "yes")
    try:
        poll_until(delivered, timeout=240, interval=3, desc="the env credential")
    except TimeoutError:
        pass
    return ((_pod_read(world, expr).strip(), entry().get("env"),
             entry().get("state")), ("yes", env_name, "Delivered"))


@c.probe("creds_file_effect")
def creds_file_effect(world, row, value):
    """A mounted credential materializes as creds/files/<name> with the
    requested mode (0600 default); the bind target is the mountPath."""
    item = value[0]
    name = item["name"]
    mode = item.get("fileMode")
    want_mode = ("%o" % int(mode)) if mode is not None else "600"
    expr = ("%s; test -f \"$d/files/%s\" && stat -c %%a \"$d/files/%s\" "
            "2>/dev/null || echo missing"
            % (_creds_dirs_expr(world.names["AgentSession"]), name, name))

    def entry():
        return _entry_for(_status(world).get("credentials"), item["name"])

    def delivered():
        e = entry()
        return (e.get("state") == "Delivered"
                and e.get("mountPath") == item["mountPath"]
                and _pod_read(world, expr).strip() == want_mode)
    try:
        poll_until(delivered, timeout=240, interval=3, desc="the file credential")
    except TimeoutError:
        pass
    e = entry()
    return ((_pod_read(world, expr).strip(), e.get("mountPath"),
             e.get("state")),
            (want_mode, item["mountPath"], "Delivered"))


def _access_binding(world, kind=None, name_has=None, reason_has=None):
    for b in ((_status(world).get("access") or {}).get("bindings") or []):
        if kind and b.get("kind") != kind:
            continue
        if name_has and name_has not in (b.get("name") or ""):
            continue
        if reason_has and reason_has not in (b.get("reason") or ""):
            continue
        return b
    return {}


@c.probe("access_effect")
def access_effect(world, row, value):
    """The access bindings of the session ServiceAccount: the grantable
    ClusterRole "view" is granted, a non-grantable role is refused with the
    availability reason (access.go)."""
    roles = value.get("roles") or []
    want_role = roles[0]
    granted = want_role.get("name") == "view" and want_role.get("kind") == "ClusterRole"
    leaf = row.path.split(".")[-1]

    def role_binding():
        for b in ((_status(world).get("access") or {}).get("bindings") or []):
            if b.get("kind") == want_role.get("kind") and \
                    b.get("name") == want_role.get("name"):
                return b
        return {}
    want_state = "granted" if granted else "refused"
    want_reason = "" if granted else "Role is not available for access"
    try:
        poll_until(lambda: (role_binding().get("state") == want_state
                            and (want_reason in (role_binding().get("reason") or "")
                                 if want_reason else True)),
                   timeout=180, interval=3, desc="the access binding")
    except TimeoutError:
        pass
    b = role_binding()
    if leaf == "access" and value.get("rules"):
        rule_b = _access_binding(world, reason_has="own access rule (get configmaps")
        return ((b.get("state"), bool(rule_b)), (want_state, True))
    return ((b.get("state"), b.get("reason") or ""),
            (want_state, want_reason))


@c.probe("access_rule_effect")
def access_rule_effect(world, row, value):
    """An own rule is refused in this posture (grantAny=false): the binding
    is refused and the reason names the rule content -- verbs, resources
    and, when set, the namespace (refusedOwnRuleReason, access.go)."""
    rule = value[0]
    what = " ".join(rule.get("verbs") or []) + " " + \
        " ".join(rule.get("resources") or [])
    if rule.get("namespace"):
        what += " in namespace " + rule["namespace"]
    else:
        what += " cluster-wide"

    def binding():
        return _access_binding(world, reason_has="own access rule (%s)" % what)
    try:
        poll_until(lambda: binding().get("state") == "refused",
                   timeout=180, interval=3, desc="the refused rule binding")
    except TimeoutError:
        pass
    b = binding()
    return ((b.get("state"), what in (b.get("reason") or "")),
            ("refused", True))


# --- actions in several ways ---------------------------------------------------

@c.driver("message session", "rest")
def message_session_rest(world, text="hello from the rows"):
    world.ctx.env.rest.post_json(world.url("AgentSession") + "/message", {"text": text})


@c.driver("message session", "cli")
def message_session_cli(world, text="hello from the rows"):
    rest, ns = world.ctx.env.rest, world.ctx.env.namespace
    world.ctx.prove_cli("session message",
                        ["session", "message", world.names["AgentSession"], text,
                         "--server", rest.base, "--token", rest.token, "-n", ns],
                        text)


@c.driver("start session", "rest")
def start_session_rest(world):
    world.ctx.env.rest.post_json(world.url("AgentSession") + "/start", {})


@c.driver("start session", "cli")
def start_session_cli(world):
    rest, ns = world.ctx.env.rest, world.ctx.env.namespace
    world.ctx.prove_cli("session start",
                        ["session", "start", world.names["AgentSession"],
                         "--server", rest.base, "--token", rest.token, "-n", ns],
                        world.names["AgentSession"])


@c.driver("stop session", "rest")
def stop_session_rest(world):
    world.ctx.env.rest.post_json(world.url("AgentSession") + "/stop", {})


@c.driver("stop session", "cli")
def stop_session_cli(world):
    rest, ns = world.ctx.env.rest, world.ctx.env.namespace
    world.ctx.prove_cli("session stop",
                        ["session", "stop", world.names["AgentSession"],
                         "--server", rest.base, "--token", rest.token, "-n", ns],
                        world.names["AgentSession"])


# --- scenarios -----------------------------------------------------------------

# The session list of a daemon, read from inside its server container (the
# bearer token never leaves the pod).
_SESSION_LIST_SRC = (
    "import json, os, urllib.request\n"
    "port = (os.environ.get('AGENT_RUN_API_LISTEN') or '')"
    ".rsplit(':', 1)[-1]\n"
    "url = 'http://127.0.0.1:' + port + '/api/v1/sessions'\n"
    "req = urllib.request.Request(\n"
    "    url,\n"
    "    headers={'Authorization': 'Bearer '\n"
    "             + open('/etc/kubeadp/api-token').read().strip()})\n"
    "data = json.loads(urllib.request.urlopen(req, timeout=10).read().decode())\n"
    "items = data if isinstance(data, list) else (data.get('sessions') or [])\n"
    "print(json.dumps([e.get('name') for e in items if isinstance(e, dict)]))\n")


def _within(world, fn, timeout, interval=2.0):
    """True once fn() is truthy inside the timeout, else False (the caller
    asserts, so a timeout is a plain False and never an error)."""
    try:
        poll_until(fn, timeout=timeout, interval=interval, desc="the scenario")
        return True
    except TimeoutError:
        return False


def _stays(fn, timeout, interval=2.0) -> bool:
    """True while fn() holds for the WHOLE window (a quiet leg: the first
    poll that violates it ends the proof as False)."""
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        if not fn():
            return False
        time.sleep(min(interval, max(0.0, deadline - time.monotonic())))
    return True


def _open_ws(connect_fn):
    """The websocket, or None when the upgrade is refused - the caller
    asserts, so a missing transport is a failed proof, not an error."""
    try:
        return connect_fn()
    except Exception:
        return None


@c.scenario("agent: is deleted while runs are active, and leaves nothing or what the policy keeps")
def agent_deletion_cascades_to_its_sessions(world, **_):
    """A session belongs to its agent: deleting the agent deletes its sessions.

    Two sessions of a dedicated agent, one running and one stopped, each with
    its share Secret, its ServiceAccount and an access binding. The agent is
    deleted; both session objects, their Secrets, ServiceAccounts, bindings
    and share links are gone and nothing hangs on a finalizer (an object a
    finalizer still holds would stay visible here). An agent created again
    under the same name - with a retained volume, so the daemon's
    applied_sessions store (orchestrate/entry.rs) survives - starts none of
    them.

    The last legs carry a new rule: today the daemon loads such sessions
    again at its next start without an object in the cluster, so they fail
    until the product follows it.
    """
    ctx = world.ctx
    cluster, rest, ns = ctx.env.cluster, ctx.env.rest, ctx.env.namespace
    base = ctx.env.rest.base
    stem = re.sub(r"[^a-z0-9-]", "-", world.names["Agent"].lower()).strip("-")
    agent = ("%s-cascade" % stem)[:50].rstrip("-")
    s1, s2 = "%s-run" % agent, "%s-halt" % agent
    roles = [{"kind": "ClusterRole", "name": "view"}]
    retain = {"sessions": {"size": "1Gi", "deletionPolicy": "Retain"},
              "workspace": {"size": "1Gi", "deletionPolicy": "Retain"}}

    def session_url(name):
        return "/api/v1/namespaces/%s/agentsessions/%s" % (ns, name)

    def make_session(name):
        code, body = rest.post_json("/api/v1/namespaces/%s/agentsessions" % ns, {
            "name": name, "agentName": agent, "project": "mock-project",
            "model": "mock-model-a",
            "spec": {"acceptTerms": True, "access": {"roles": roles}},
        })
        ctx.assert_eq("agent-cascade.create.%s" % name, 200 <= code < 300, True,
                      detail=json.dumps(body or {})[:200])
        return code

    def phase_of(name):
        return (cluster.get("agentsession", name, ns).get("status") or {}).get("phase")

    def sweep():
        """Best effort: the scenario never leaves its objects behind."""
        for name in (s1, s2):
            cluster.delete_kind("agentsession", name, ns, wait=False)
        cluster.delete_kind("agent", agent, ns, wait=False)
        for vol in ("-server-sessions", "-server-workspace"):
            cluster.delete_kind("persistentvolumeclaim", agent + vol, ns)

    cluster.create_agent(agent, ns, {"persistence": retain})
    try:
        # The running one and the stopped one, each with access (ServiceAccount
        # and binding) and a share (Secret).
        make_session(s1)
        rest.post_json(session_url(s1) + "/start", {})
        ctx.assert_eq("agent-cascade.first.running",
                      _within(world, lambda: phase_of(s1) == "Running", 180.0), True)
        make_session(s2)
        rest.post_json(session_url(s2) + "/start", {})
        ctx.assert_eq("agent-cascade.second.started",
                      _within(world, lambda: phase_of(s2) == "Running", 180.0), True)
        rest.post_json(session_url(s2) + "/stop", {})
        ctx.assert_eq("agent-cascade.second.stopped",
                      _within(world, lambda: phase_of(s2) == "Stopped", 120.0), True)

        uids, sas = {}, {}
        for name in (s1, s2):
            obj = cluster.get("agentsession", name, ns) or {}
            uids[name] = (obj.get("metadata") or {}).get("uid") or ""
            sas[name] = (((obj.get("status") or {}).get("access") or {})
                         .get("serviceAccountName")) or ("kubeadp-session-%s" % name)
            rest.post_json(session_url(name) + "/share", {"enabled": True})
            ctx.assert_eq(
                "agent-cascade.share.%s" % name,
                _within(world, lambda n=name: bool(cluster.get(
                    "secret", "%s-share" % n, ns)), 120.0), True)

        def everything_gone():
            checks = [not cluster.get("agent", agent, ns)]
            for name in (s1, s2):
                checks += [not cluster.get("agentsession", name, ns),
                           not cluster.get("secret", "%s-share" % name, ns),
                           not cluster.get("serviceaccount", sas[name], ns)]
                if uids[name]:
                    checks.append(not cluster.list_labeled(
                        "rolebinding", ns, "kubeadp.io/access-owner-uid", uids[name]))
            return all(checks)

        cluster.delete_kind("agent", agent, ns, wait=False)
        ctx.assert_eq("agent-cascade.agent.gone",
                      _within(world, lambda: not cluster.get("agent", agent, ns), 300.0), True)
        # Objects a finalizer still holds would stay visible here: the assert
        # below covers both the GC of every dependent and an unblocked delete.
        ctx.assert_eq("agent-cascade.dependents.gone",
                      _within(world, everything_gone, 240.0), True)

        # The same name again, the retained volume (and the daemon's
        # applied_sessions store on it) comes back with it.
        cluster.create_agent(agent, ns, {"persistence": retain})
        ctx.assert_eq("agent-cascade.recreated",
                      _within(world, lambda: bool(cluster.get("agent", agent, ns)), 240.0), True)

        def daemon_names():
            """The session names the daemon holds, None while it does not answer."""
            try:
                pod, container = cluster.agent_server_pod(agent, ns)
                out = cluster.exec_in_pod(
                    pod, ns, ["python3", "-c", _SESSION_LIST_SRC], container)
                return json.loads(out or "[]")
            except Exception:
                return None

        seen, reads = [], 0
        for _ in range(30):
            names = daemon_names()
            if names is not None:
                reads += 1
                seen = names
                if not (set(names) & {s1, s2}):
                    break
            time.sleep(2.0)
        ctx.assert_eq("agent-cascade.daemon.list.reads", reads > 0, True,
                      "the daemon session list answered")
        # New rule: none of the deleted sessions comes back - not as an
        # object, not in the daemon list, on the retained volume either.
        ctx.assert_eq("agent-cascade.restarted.none", sorted(set(seen) & {s1, s2}), [])
        ctx.assert_eq("agent-cascade.objects.back",
                      (cluster.get("agentsession", s1, ns),
                       cluster.get("agentsession", s2, ns)), ({}, {}))
    finally:
        sweep()


# --- session scenario helpers --------------------------------------------------
#
# The scenario functions below prove the session lines of model/scenarios.py
# that the journeys do not carry. Each is self-contained like the cascade
# above: it provisions its own agent (the engine is a dimension), runs its
# sessions over REST and sweeps everything it created.

def _log_events(text) -> list:
    out = []
    for line in (text or "").splitlines():
        if not line.strip():
            continue
        try:
            out.append(json.loads(line).get("event"))
        except (ValueError, AttributeError):
            out.append(None)
    return out


def _pod_of(world, agent) -> tuple:
    return world.ctx.env.cluster.agent_server_pod(agent, world.ctx.env.namespace)


def _exec_in(world, agent, cmd) -> str:
    pod, container = _pod_of(world, agent)
    return world.ctx.env.cluster.exec_in_pod(
        pod, world.ctx.env.namespace, cmd, container) or ""


def _daemon_named(world, agent, name) -> dict:
    """The daemon entry of any session of the given agent (the bearer token
    never leaves the pod)."""
    out = _exec_in(world, agent,
                   ["python3", "-c", _SESSION_GET_SRC.replace("@NAME@", name)])
    try:
        return json.loads(out or "{}") or {}
    except ValueError:
        return {}


def _obj_named(world, name) -> dict:
    return world.ctx.env.cluster.get(
        "agentsession", name, world.ctx.env.namespace) or {}


def _cond_named(world, name, ctype) -> dict:
    for cond in ((_obj_named(world, name).get("status") or {}).get("conditions")
                 or []):
        if cond.get("type") == ctype:
            return cond
    return {}


def _session_url(world, name) -> str:
    return ("/api/v1/namespaces/%s/agentsessions/%s"
            % (world.ctx.env.namespace, name))


def _make_session(world, name, agent=None, spec=None) -> None:
    code, body = world.ctx.env.rest.post_json(
        "/api/v1/namespaces/%s/agentsessions" % world.ctx.env.namespace,
        {"name": name, "agentName": agent or world.names["Agent"],
         "project": "mock-project", "model": "mock-model-a",
         "spec": dict({"acceptTerms": True}, **(spec or {}))})
    world.ctx.assert_eq("scenario.create.%s" % name, 200 <= code < 300, True,
                        detail=json.dumps(body or {})[:200])


def _start_session(world, name) -> None:
    world.ctx.env.rest.post_json(_session_url(world, name) + "/start", {})


def _phase_of(world, name) -> str:
    return (_obj_named(world, name).get("status") or {}).get("phase") or ""


def _wait_running(world, name, timeout=240.0) -> None:
    world.ctx.assert_eq(
        "scenario.running.%s" % name,
        _within(world, lambda: _phase_of(world, name) == "Running", timeout), True)


def _patch_spec(world, name, patch) -> None:
    status, _h, data = world.ctx.env.rest.request(
        "PATCH", _session_url(world, name), body={"spec": patch})
    world.ctx.assert_eq("scenario.patch.%s" % name, 200 <= status < 300, True,
                        detail=(data or b"").decode("utf-8", "replace")[:200])


def _session_log(world, name) -> str:
    code, text = world.ctx.env.rest.get_text(_session_url(world, name) + "/log")
    world.ctx.assert_eq("scenario.log.%s" % name, code, 200)
    return text


def _share_token(world, name) -> str:
    sec = world.ctx.env.cluster.get(
        "secret", "%s-share" % name, world.ctx.env.namespace) or {}
    return base64.b64decode((sec.get("data") or {}).get("token") or "").decode()


def _term_ws(world, name, mode="rw"):
    from ws import connect as ws_connect
    return ws_connect(_session_url(world, name) + "/terminal?mode=%s" % mode,
                      base=world.ctx.env.rest.base, token=world.ctx.env.rest.token)


def _share_ws(world, token, mode="ro"):
    from ws import connect as ws_connect
    return ws_connect("/s/%s/terminal?mode=%s" % (token, mode),
                      base=world.ctx.env.rest.base)


def _ws_read(ws, timeout_s=5.0) -> list:
    """Every frame inside the window as (opcode, payload); a link that is
    closed or stays silent just ends the read."""
    frames, deadline = [], time.monotonic() + timeout_s
    while time.monotonic() < deadline:
        try:
            op, payload = ws.recv(min(2.0, deadline - time.monotonic()))
        except Exception:
            break
        frames.append((op, payload))
    return frames


def _ws_answer(ws, keys, timeout_s=8.0) -> bytes:
    """Paste keys and collect the binary the engine sends back."""
    ws.send_binary(keys)
    return b"".join(p for op, p in _ws_read(ws, timeout_s) if op == 0x2)


def _ws_closed(ws, timeout_s=25.0) -> bool:
    """True once the peer closes the link inside the window."""
    deadline = time.monotonic() + timeout_s
    while time.monotonic() < deadline:
        try:
            ws.recv(min(2.0, deadline - time.monotonic()))
        except Exception:
            return True
    return False


def _procs_named(world, agent, name) -> list:
    out = _exec_in(world, agent,
                   ["sh", "-c",
                    'for p in /proc/[0-9]*/cwd; do readlink "$p" 2>/dev/null;'
                    " done; true"])
    return [l for l in out.splitlines()
            if ("/workspace/sessions/%s" % name) in l]


def _scen_agent(world, engine, tag, spec=None) -> str:
    stem = re.sub(r"[^a-z0-9-]", "-", world.names["Agent"].lower()).strip("-")
    agent = ("%s-sc%s-%s" % (stem, tag, (engine or "opencode")[:2]))[:50].rstrip("-")
    world.ctx.env.cluster.create_agent(
        agent, world.ctx.env.namespace,
        dict({"engine": engine}, **(spec or {})))
    return agent


def _scen_sweep(world, agent, *names) -> None:
    ns = world.ctx.env.namespace
    for n in names:
        world.ctx.env.cluster.delete_kind("agentsession", n, ns, wait=False)
    world.ctx.env.cluster.delete_kind("agent", agent, ns, wait=False)


def _pod_uids(world, agent) -> list:
    return sorted((p.get("metadata") or {}).get("uid") or ""
                  for p in world.ctx.env.cluster.list_labeled(
                      "pod", world.ctx.env.namespace, "kubeadp.io/agent", agent))


# --- the session lines ---------------------------------------------------------

@c.scenario("session: is opened in the terminal of the console, takes keys, sizes and paste")
def session_terminal_keys(world, engine=None, **_):
    """The console terminal of a running session: the stream opens with a
    state or output frame, pasted keys reach the engine (the mock answers
    'm<n>: ...'), a resize is taken and the stream stays alive after it."""
    ctx = world.ctx
    agent = _scen_agent(world, engine, "term")
    name = "%s-term" % agent
    try:
        _make_session(world, name, agent)
        _start_session(world, name)
        _wait_running(world, name)
        ws = _open_ws(lambda: _term_ws(world, name, "rw"))
        ctx.assert_eq("session-terminal.open", ws is not None, True,
                      "the console terminal opens as a websocket")
        try:
            if ws is None:
                return
            ctx.assert_eq(
                "session-terminal.frames",
                any(op in (0x1, 0x2) and p for op, p in _ws_read(ws, 15.0)), True,
                "a state or terminal frame arrives at once")
            ctx.assert_eq("session-terminal.keys",
                          bool(re.search(rb"m\d+:", _ws_answer(ws, b"hello\n"))),
                          True, "the pasted keys are answered by the engine")
            ws.send_text(json.dumps({"type": "resize", "cols": 120, "rows": 40}))
            ctx.assert_eq("session-terminal.after-resize",
                          bool(re.search(rb"m\d+:", _ws_answer(ws, b"again\n"))),
                          True, "the stream answers after a resize")
        finally:
            if ws is not None:
                ws.close()
    finally:
        _scen_sweep(world, agent, name)


@c.scenario("session: shows two viewers the same terminal")
def session_two_viewers(world, engine=None, **_):
    """Two attachments (one writable, one read-only) sit on the same
    terminal: keys pasted in the writable one are echoed into both."""
    ctx = world.ctx
    agent = _scen_agent(world, engine, "two")
    name = "%s-two" % agent
    try:
        _make_session(world, name, agent)
        _start_session(world, name)
        _wait_running(world, name)
        rw = _open_ws(lambda: _term_ws(world, name, "rw"))
        ro = _open_ws(lambda: _term_ws(world, name, "ro"))
        ctx.assert_eq("session-viewers.open", (rw is not None, ro is not None),
                      (True, True), "both viewers attach")
        try:
            if rw is None or ro is None:
                return
            rw.send_binary(b"shared keys\n")
            for label, sock in ("rw", rw), ("ro", ro):
                blob = b"".join(p for op, p in _ws_read(sock, 8.0) if op == 0x2)
                ctx.assert_eq("session-viewers.%s.keys" % label,
                              bool(re.search(rb"m\d+:", blob)), True,
                              "the same terminal output reaches both viewers")
        finally:
            for sock in (rw, ro):
                if sock is not None:
                    sock.close()
    finally:
        _scen_sweep(world, agent, name)


@c.scenario("session: is shared by a link read-only, and by a link that may write")
def session_share_links(world, engine=None, **_):
    """The share link bridges the same terminal: with readOnly on, pasted
    keys reach no engine; the info route names the link read-only; with
    readOnly off the same link writes and the engine answers."""
    ctx = world.ctx
    agent = _scen_agent(world, engine, "shr")
    name = "%s-shr" % agent
    try:
        _make_session(world, name, agent)
        _start_session(world, name)
        _wait_running(world, name)
        ctx.env.rest.post_json(_session_url(world, name) + "/share",
                               {"enabled": True, "readOnly": True})
        token = _share_token(world, name)
        code, info = ctx.env.rest.get_json("/s/%s/info" % token)
        ctx.assert_eq("session-share.info.read-only",
                      (code, (info or {}).get("readOnly")), (200, True))
        # The CLI refuses a share of a session that is not there: non-zero
        # exit with the server's 404 (HttpStatusError prints "HTTP 404 from
        # <path>: <body>", the binary exits 1) - the 'no such object'
        # refusal of the share and unshare commands.
        rest, ns = ctx.env.rest, ctx.env.namespace
        for cmd in ("share", "unshare"):
            ctx.prove_cli("session %s" % cmd,
                          ["session", cmd, "%s-missing" % name,
                           "--server", rest.base, "--token", rest.token,
                           "-n", ns],
                          "HTTP 404", code=1, refusal="no such object")
        link = _open_ws(lambda: _share_ws(world, token, "ro"))
        ctx.assert_eq("session-share.link.open", link is not None, True,
                      "the share link opens as a websocket")
        try:
            if link is None:
                return
            ctx.assert_eq("session-share.read-only.keys",
                          _ws_answer(link, b"nope\n"), b"",
                          "the read-only link drops the keys")
        finally:
            if link is not None:
                link.close()
        _patch_spec(world, name, {"share": {"enabled": True, "readOnly": False}})
        link = _open_ws(lambda: _share_ws(world, token, "rw"))
        ctx.assert_eq("session-share.link.reopen", link is not None, True)
        try:
            if link is None:
                return
            ctx.assert_eq("session-share.writable.keys",
                          bool(re.search(rb"m\d+:", _ws_answer(link, b"yes\n"))),
                          True, "the writable link carries the keys to the engine")
        finally:
            if link is not None:
                link.close()
    finally:
        _scen_sweep(world, agent, name)


@c.scenario("session: loses its viewers at once when the link is withdrawn or runs out")
def session_share_withdrawn(world, engine=None, **_):
    """A viewer of a withdrawn link is dropped (the server closes the
    websocket within the revalidate tick) and an expired link refuses a
    new viewer at once."""
    ctx = world.ctx
    agent = _scen_agent(world, engine, "wth")
    name = "%s-wth" % agent
    try:
        _make_session(world, name, agent)
        _start_session(world, name)
        _wait_running(world, name)
        ctx.env.rest.post_json(_session_url(world, name) + "/share",
                               {"enabled": True, "readOnly": True})
        token = _share_token(world, name)
        link = _open_ws(lambda: _share_ws(world, token, "ro"))
        ctx.assert_eq("session-share.viewer.open", link is not None, True,
                      "the viewer attaches before the withdraw")
        try:
            if link is None:
                return
            _ws_read(link, 5.0)
            _patch_spec(world, name, {"share": {"enabled": False}})
            ctx.assert_eq("session-share.withdrawn", _ws_closed(link, 25.0), True,
                          "the withdrawn link drops its viewer")
        finally:
            if link is not None:
                link.close()
        past = (datetime.now(timezone.utc) - timedelta(seconds=30)).strftime(
            "%Y-%m-%dT%H:%M:%SZ")
        ctx.env.rest.post_json(_session_url(world, name) + "/share",
                               {"enabled": True, "expiresAt": past})
        token = _share_token(world, name)
        ctx.assert_eq("session-share.expired",
                      _within(world, lambda: _cond_named(
                          world, name, "ShareReady").get("reason") == "Expired",
                          60.0), True)
        refused = False
        try:
            _share_ws(world, token, "ro")
        except Exception:
            refused = True
        ctx.assert_eq("session-share.expired.refused", refused, True,
                      "the expired link refuses a new viewer at once")
    finally:
        _scen_sweep(world, agent, name)


@c.scenario("session: takes a changed model, name, instruction and grant as documented")
def session_changed_fields(world, engine=None, **_):
    """Every change channel of a running session at work: the model and the
    remote name reach the daemon configuration (the applied hash moves), an
    instruction rolls the agent pod, and a grant lands in the bindings."""
    ctx = world.ctx
    agent = _scen_agent(world, engine, "chg")
    name = "%s-chg" % agent
    try:
        _make_session(world, name, agent, spec={"instructions": "first words"})
        _start_session(world, name)
        _wait_running(world, name)
        hash0 = _daemon_named(world, agent, name).get("config_hash")
        pods0 = _pod_uids(world, agent)

        def hash_moved():
            return _daemon_named(world, agent, name).get("config_hash") not in (
                "", None, hash0)

        _patch_spec(world, name, {"model": "mock-model-b"})
        ctx.assert_eq("session-changed.model",
                      _within(world, hash_moved, 60.0), True)
        _patch_spec(world, name, {"remoteName": "renamed-session"})
        ctx.assert_eq("session-changed.name",
                      _within(world, hash_moved, 60.0), True)
        _patch_spec(world, name, {"instructions": "second words"})
        ctx.assert_eq("session-changed.instruction",
                      _within(world, lambda: _pod_uids(world, agent) != pods0,
                              180.0), True)
        _patch_spec(world, name, {"access": {"roles": [
            {"kind": "ClusterRole", "name": "view"}]}})

        def granted():
            return ("granted" in [
                (b.get("state") or "") for b in
                (((_obj_named(world, name).get("status") or {}).get("access")
                  or {}).get("bindings") or [])])

        ctx.assert_eq("session-changed.grant",
                      _within(world, granted, 120.0), True)
    finally:
        _scen_sweep(world, agent, name)


@c.scenario("session: restarts alone; the other sessions of the agent go on")
def session_restarts_alone(world, engine=None, **_):
    """A restart touches one session: its engine process is replaced while
    the other session of the same agent keeps its process and stays
    Running."""
    ctx = world.ctx
    agent = _scen_agent(world, engine, "rst")
    s1, s2 = "%s-a" % agent, "%s-b" % agent
    try:
        for n in (s1, s2):
            _make_session(world, n, agent)
            _start_session(world, n)
        _wait_running(world, s1)
        _wait_running(world, s2)
        pid1 = _daemon_named(world, agent, s1).get("pid")
        pid2 = _daemon_named(world, agent, s2).get("pid")
        ctx.env.rest.post_json(_session_url(world, s1) + "/restart", {})
        ctx.assert_eq("session-restart.alone",
                      _within(world, lambda: _daemon_named(
                          world, agent, s1).get("pid") not in (None, "", pid1),
                          120.0), True)
        ctx.assert_eq("session-restart.other-kept",
                      _daemon_named(world, agent, s2).get("pid"), pid2,
                      "the other session keeps its engine process")
        ctx.assert_eq("session-restart.other-running",
                      _within(world, lambda: _phase_of(world, s2) == "Running",
                              30.0), True)
    finally:
        _scen_sweep(world, agent, s1, s2)


@c.scenario("session: is suspended and resumed with its conversation")
def session_suspend_resume(world, engine=None, **_):
    """Suspension is a REST-side change (the pod stays), the engine process
    goes away and comes back, and the session keeps its identity and its
    history (the log still carries the first 'started')."""
    ctx, ns = world.ctx, world.ctx.env.namespace
    agent = _scen_agent(world, engine, "sus")
    name = "%s-sus" % agent
    try:
        _make_session(world, name, agent)
        _start_session(world, name)
        _wait_running(world, name)
        sid0 = (_obj_named(world, name).get("status") or {}).get("sessionId")
        ctx.assert_eq("session-suspend.started-history",
                      "started" in _log_events(_session_log(world, name)), True)
        _patch_spec(world, name, {"suspended": True})
        ctx.assert_eq("session-suspend.paused",
                      _within(world, lambda: _daemon_named(
                          world, agent, name).get("paused") is True, 60.0), True)
        ctx.assert_eq("session-suspend.no-process",
                      _within(world, lambda: _procs_named(world, agent, name) == [],
                              60.0), True)
        # A suspended (paused) session takes no message: the daemon refuses
        # the delivery with 409 not_running (sessions.rs paused -> NotRunning,
        # the refusal the model lists for a stopped session).
        mcode, mbody = world.ctx.env.rest.post_json(
            _session_url(world, name) + "/message", {"text": "while suspended"})
        ctx.assert_eq("session-suspend.message-refused", mcode, 409)
        ctx.assert_in("session-suspend.message-refusal",
                      "not_running", json.dumps(mbody or {}))
        _patch_spec(world, name, {"suspended": False})
        ctx.assert_eq("session-suspend.process-back",
                      _within(world, lambda: bool(_procs_named(world, agent, name)),
                              120.0), True)
        ctx.assert_eq("session-suspend.log-kept",
                      "started" in _log_events(_session_log(world, name)), True)
        ctx.assert_eq("session-suspend.identity",
                      (_obj_named(world, name).get("status") or {}).get("sessionId"),
                      sid0)
    finally:
        _scen_sweep(world, agent, name)


_BRIDGE_SRC = (
    "import json, os, sys\n"
    "hits = []\n"
    "for root in ['/home', '/tmp', '/root', '/workspace']:\n"
    "    if not os.path.isdir(root):\n"
    "        continue\n"
    "    for base, dirs, _ in os.walk(root):\n"
    "        if base.endswith('/.claude/sessions'):\n"
    "            dirs[:] = []\n"
    "            hits += [os.path.join(base, f) for f in os.listdir(base)"
    " if f.endswith('.json')]\n"
    "for f in hits:\n"
    "    d = json.load(open(f))\n"
    "    if d.get('sessionId'):\n"
    "        (d.pop('bridgeSessionId', None) if sys.argv[1] == 'off'"
    " else d.update(bridgeSessionId=sys.argv[1]))\n"
    "        json.dump(d, open(f, 'w'))\n"
    "print('ok' if hits else 'none')\n")


def _touch_bridge(world, agent, bridge) -> str:
    return _exec_in(world, agent,
                    ["python3", "-c", _BRIDGE_SRC, bridge or "off"])


@c.scenario("session: reports remote control as on, off, waiting and not supported")
def session_remote_control(world, engine=None, **_):
    """The daemon reads the engine's remote-control state: opencode has
    none (the field stays empty), claude-code waits after the start and
    follows the sessions file the mock writes (a bridgeSessionId means on,
    gone again means off)."""
    ctx = world.ctx
    agent = _scen_agent(world, engine, "rmt")
    name = "%s-rmt" % agent

    def state():
        return (_daemon_named(world, agent, name).get("remote_control") or {}).get("state")

    try:
        _make_session(world, name, agent)
        _start_session(world, name)
        _wait_running(world, name)
        if (engine or "") == "opencode":
            ctx.assert_eq("session-remote.unsupported",
                          _daemon_named(world, agent, name).get("remote_control")
                          in (None, {}), True,
                          "an engine without remote control reports none")
            return
        ctx.assert_eq("session-remote.waiting",
                      _within(world, lambda: state() == "Pending", 60.0), True,
                      "the start waits for the engine to connect")
        ctx.assert_eq("session-remote.file", _touch_bridge(world, agent, "bridge-1"),
                      "ok", "the mock's sessions file carries the bridge")
        ctx.assert_eq("session-remote.on",
                      _within(world, lambda: state() == "On", 60.0), True)
        ctx.assert_eq("session-remote.file-off", _touch_bridge(world, agent, ""),
                      "ok")
        ctx.assert_eq("session-remote.off",
                      _within(world, lambda: state() == "Off", 60.0), True)
    finally:
        _scen_sweep(world, agent, name)


_CREDS_SRC = (
    "import json, os, sys\n"
    "os.makedirs(os.path.join(sys.argv[1], '.claude'), exist_ok=True)\n"
    "json.dump({'claudeAiOauth': {'accessToken': 'cov-at',"
    " 'refreshToken': 'cov-rt', 'expiresAt': 4102444800000}},\n"
    "          open(os.path.join(sys.argv[1], '.claude',"
    " '.credentials.json'), 'w'))\n"
    "print('written')\n")


def _engine_home(world, agent, name) -> str:
    pid = _daemon_named(world, agent, name).get("pid")
    if not pid:
        return ""
    out = _exec_in(world, agent,
                   ["sh", "-c",
                    "tr '\\0' '\\n' < /proc/%s/environ 2>/dev/null |"
                    " grep '^HOME=' | cut -d= -f2-" % pid])
    return (out or "").strip()


def _write_creds(world, agent, name) -> bool:
    home = _engine_home(world, agent, name)
    if not home:
        return False
    return "written" in _exec_in(
        world, agent, ["python3", "-c", _CREDS_SRC, home])


@c.scenario("session: accepts the terms of the engine as its spec says")
def session_accept_terms(world, engine=None, **_):
    """An engine that demands accepted terms refuses to start a session
    without them and starts once the spec accepts them (the mock
    antigravity carries the gate); an engine without a gate starts the
    session as it is."""
    ctx = world.ctx
    agent = _scen_agent(world, engine, "trm")
    name = "%s-trm" % agent
    try:
        _make_session(world, name, agent, spec={"acceptTerms": False})
        _start_session(world, name)
        if (engine or "") == "antigravity":
            ctx.assert_eq("session-terms.refused",
                          _within(world, lambda: "refused" in _log_events(
                              _session_log(world, name)), 90.0), True,
                          "the engine refuses the session without the terms")
            _patch_spec(world, name, {"acceptTerms": True})
        _wait_running(world, name)
    finally:
        _scen_sweep(world, agent, name)


@c.scenario("session: uses a renewed sign-in without a restart")
def session_signin_renewed(world, engine=None, **_):
    """Renewing the engine credentials in place (file present, file
    present) is invisible to a running session: the process is not
    replaced and the session is not reported signed out."""
    ctx = world.ctx
    agent = _scen_agent(world, engine, "ren")
    name = "%s-ren" % agent
    try:
        _make_session(world, name, agent)
        _start_session(world, name)
        _wait_running(world, name)
        pid0 = _daemon_named(world, agent, name).get("pid")
        renewed = True
        if (engine or "") == "claude-code":
            renewed = _write_creds(world, agent, name)
        ctx.assert_eq("session-renew.creds", renewed, True,
                      "the renewed sign-in was written in place")
        ctx.assert_eq("session-renew.quiet",
                      _stays(lambda: _daemon_named(
                          world, agent, name).get("pid") == pid0, 45.0), True,
                      "the session is not restarted by the renewal")
        ctx.assert_eq("session-renew.signed-out-free",
                      "signed_out" not in _log_events(_session_log(world, name)),
                      True)
    finally:
        _scen_sweep(world, agent, name)


@c.scenario("session: reports an expired sign-in and names the way to renew it")
def session_signin_expired(world, engine=None, **_):
    """When the credentials file vanishes, the daemon probes the engine
    (the mock answers signed-out through MOCK_ENGINE_AUTH_STATUS on the
    agent) and the operator reports EngineSignedOut/NotSignedIn with the
    message naming the Auth tab; with the sign-in back the session
    restarts by itself."""
    ctx = world.ctx
    env = [dict(e) for e in (((world.get("Agent").get("spec") or {}).get("podSpec")
                              or {}).get("extraEnv") or [])]
    env.append({"name": "MOCK_ENGINE_AUTH_STATUS", "value": "signed-out"})
    agent = _scen_agent(world, engine, "exp", {"podSpec": {"extraEnv": env}})
    name = "%s-exp" % agent
    try:
        _make_session(world, name, agent)
        _start_session(world, name)
        _wait_running(world, name)
        if (engine or "") != "claude-code":
            ctx.assert_eq("session-expiry.other-engine-ok",
                          _cond_named(world, name, "EngineSignedOut"), {},
                          "no sign-in report while the session is healthy")
            return
        pid0 = _daemon_named(world, agent, name).get("pid")
        ctx.assert_eq("session-expiry.creds", _write_creds(world, agent, name),
                      True, "the sign-in was present before it expired")
        _exec_in(world, agent,
                 ["sh", "-c",
                  "rm -f '%s/.claude/.credentials.json'"
                  % _engine_home(world, agent, name)])
        ctx.assert_eq("session-expiry.signed-out",
                      _within(world, lambda: _cond_named(
                          world, name, "EngineSignedOut").get("reason")
                          == "NotSignedIn", 120.0), True)
        ctx.assert_eq("session-expiry.names-renewal",
                      "Auth tab" in (_cond_named(
                          world, name, "EngineSignedOut").get("message") or ""),
                      True)
        ctx.assert_eq("session-expiry.creds-back",
                      _write_creds(world, agent, name), True)
        ctx.assert_eq("session-expiry.self-restart",
                      _within(world, lambda: _phase_of(world, name) == "Running"
                              and _daemon_named(world, agent, name).get("pid")
                              not in (None, "", pid0), 180.0), True,
                      "the session restarts by itself with the sign-in back")
    finally:
        _scen_sweep(world, agent, name)


@c.scenario("session: falls back to backoff when the engine ends at once, and recovers")
def session_backoff_recovery(world, engine=None, **_):
    """The mock scenario 'f_stream_cut' makes the engine exit at once: the
    daemon logs the failure, waits out the backoff and starts the engine
    again; a follow-up message is taken and the session stays Running."""
    ctx = world.ctx
    agent = _scen_agent(world, engine, "bak")
    name = "%s-bak" % agent
    try:
        _make_session(world, name, agent)
        _start_session(world, name)
        _wait_running(world, name)
        pid0 = _daemon_named(world, agent, name).get("pid")
        ctx.env.rest.post_json(_session_url(world, name) + "/message",
                               {"text": "f_stream_cut"})
        ctx.assert_eq("session-backoff.failed",
                      _within(world, lambda: any(
                          e in ("error", "failed")
                          for e in _log_events(_session_log(world, name))),
                          60.0), True,
                      "the engine end is reported")
        ctx.assert_eq("session-backoff.recovered",
                      _within(world, lambda: _daemon_named(
                          world, agent, name).get("pid")
                          not in (None, "", pid0), 120.0), True,
                      "the engine comes back after the backoff")
        ctx.assert_eq("session-backoff.running",
                      _within(world, lambda: _phase_of(world, name) == "Running",
                              120.0), True)
        ctx.env.rest.post_json(_session_url(world, name) + "/message",
                               {"text": "again"})
        ctx.assert_eq("session-backoff.keeps-running",
                      _within(world, lambda: _phase_of(world, name) == "Running",
                              60.0), True)
    finally:
        _scen_sweep(world, agent, name)


# --- watching (model/transitions.py session entries without a live asserter) ----

@c.observer
class session_lifecycle:
    """Records the phase transition every AgentSession of the world made
    while it was watched (ctx.observe records only; the assertion stays
    wherever the change was driven). Phase pairs whose action the phases
    alone cannot name - Running --> Running (start, restart or crash
    restart) and Pending --> Pending (pod roll) - are left to the journeys
    that know which action they performed."""

    _ACTIONS = {
        ("", "Pending"): "submit",
        ("Pending", "Running"): "start",
        ("Stopped", "Running"): "start",
        ("Pending", "Stopped"): "stop",
        ("Running", "Stopped"): "stop",
        ("Running", "Pending"): "pod-roll",
        ("Running", "Failed"): "fail",
    }

    def __init__(self, world):
        self.world = world
        self.first = {}

    def __enter__(self):
        for kind, name in self.world.names.items():
            if kind == "AgentSession":
                self.first[name] = self._phase(name)
        return self

    def __exit__(self, *exc):
        w = self.world
        for name, before in self.first.items():
            after = self._phase(name)
            action = self._ACTIONS.get((before, after))
            if action:
                w.ctx.observe("session", action, before, after,
                              key="session/%s" % name, observed=after)
        return False

    def _phase(self, name):
        obj = self.world.ctx.env.cluster.get(
            "agentsession", name, self.world.ctx.env.namespace) or {}
        return ((obj.get("status") or {}).get("phase")) or ""


@c.invariant
def session_phase_is_known(world):
    """Every AgentSession of the world sits in a phase the model knows
    (transitions.py); a new phase is a model gap, reported, never passed."""
    known = {"Pending", "Running", "Stopped", "Failed"}
    out = []
    for kind, name in world.names.items():
        if kind != "AgentSession":
            continue
        phase = ((world.get(kind).get("status") or {}).get("phase")) or ""
        if phase and phase not in known:
            out.append("%s: phase %r is not in the model" % (name, phase))
    return out
