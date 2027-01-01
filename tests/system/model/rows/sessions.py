# Copyright Contributors to the kubeadp project
"""The sessions area: the rows for the AgentSession fields.

Every row names one field of the catalogue, the values to try, when a change
takes effect (model/contract.py) and the probe that shows the effect. A probe
reads the effect in the product - the status, the REST answer, the objects the
controller made - never the field that was just written.

The file holds the rows only: the probes live in sessions_probes.py, the
fixture helpers in sessions_fixtures.py, the drivers/scenarios/observer/
invariant in sessions_scenarios.py, and the shared helpers in support.py.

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

from rows.support import (
    _TUNING,
)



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
# it. The docs promise the clone of the current address after every url or
# ref change (agentsession.md:272) -- today the clone happens once
# (script: "[ -e \"$SESSION_DIR/.git\" ] && exit 0"), so the second-value
# legs of repo, repo.url and repo.ref are deliberate expected fails
# (product defect, reported with file:line).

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
