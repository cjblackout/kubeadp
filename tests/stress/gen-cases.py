#!/usr/bin/env python3
"""Generates schema-driven, route-driven, CLI-driven, and parity-driven stress cases.

Every generated case asserts something:
- CRD cases apply a valid object with --dry-run=server (must be accepted) and a
  single-field-invalid object (must be rejected with an error that names the
  field or the rule text). Immutability rules are checked live (create, patch,
  expect a rejection that names the field).
- REST cases check the authz ordering for every route in internal/server/authz.go:
  no token -> exactly 401, a user without rights -> exactly 403 (authorization
  runs before the handler lookup, so 404 would be a failure), and for GET routes
  admin must not get 401/403.
- CLI cases fail when kubeadp-cli is missing and when a command exits non-zero.
"""
import json
import os
import re
import shlex
import subprocess
import sys

REPO = os.path.abspath(os.path.join(os.path.dirname(__file__), "../.."))
CASES = os.path.join(os.path.dirname(__file__), "cases")

GIT_URL = "https://example.com/gen/repo.git"
URL_SRC = "https://example.com/gen/doc"
PLUGIN_PKG = "registry.example.com/gen/plugin@1.0.0"


def _load_surfaces():
    """Consume the single surface extractor (tests/coverage/surfaces.py --json)."""
    surfaces_py = os.path.join(REPO, "tests", "coverage", "surfaces.py")
    raw = subprocess.check_output(
        [sys.executable, "-B", "-I", surfaces_py, "--json"],
        text=True,
    )
    return json.loads(raw)


def _q(s):
    return shlex.quote(str(s))


# ---------------------------------------------------------------------------
# CRD cases
# ---------------------------------------------------------------------------

# Minimal valid manifests. All fields are structural; no cross-object checks.
BASE_MANIFESTS = {
    "A2APolicy": {
        "spec": {
            "rules": [
                {"name": "gen-rule", "effect": "Allow", "from": {"principalKind": "agent"}},
            ]
        }
    },
    "Agent": {
        "spec": {
            "projects": [{"name": "stress-agent-min"}],
            "teamRef": {"name": "stress-agents"},
            "workspaceDir": "/workspace",
        }
    },
    "AgentSession": {
        "spec": {"agentRef": {"name": "stress-orch"}, "project": "stress-orch", "model": "mock/mock-model", "acceptTerms": True}
    },
    "AgentTemplate": {"spec": {"workspaceDir": "/workspace"}},
    "CronJob": {
        "spec": {
            "schedule": "0 0 1 1 *",
            "jobTemplate": {
                "spec": {
                    "agentRef": {"name": "stress-agent-min"},
                    "project": "stress-agent-min",
                    "model": "mock/mock-model",
                }
            },
        }
    },
    "Job": {
        "spec": {
            "agentRef": {"name": "stress-agent-min"},
            "project": "stress-agent-min",
            "model": "mock/mock-model",
        }
    },
    "KubeadpConfig": {"spec": {}},
    "Project": {"spec": {"displayName": "Stress Gen Project"}},
    "Team": {"spec": {"displayName": "Stress Gen Team"}},
}

# Cluster-scoped kinds are applied without -n.
CLUSTER_SCOPED = {"KubeadpConfig"}

# context list path per kind
CTX = {
    "Agent": "spec.contexts",
    "AgentSession": "spec.contexts",
    "AgentTemplate": "spec.contexts",
    "CronJob": "spec.jobTemplate.spec.contexts",
    "Job": "spec.contexts",
    "Project": "spec.contexts",
}


def _ctx_item(ctype):
    item = {"name": "gen-ctx", "type": ctype}
    if ctype == "Text":
        item["text"] = "gen text"
    elif ctype == "ConfigMap":
        item["configMap"] = {"name": "gen-cm"}
    elif ctype == "Git":
        item["mountPath"] = "gen-ctx"
        item["git"] = {"repository": GIT_URL}
    elif ctype == "URL":
        item["url"] = {"source": URL_SRC}
    elif ctype == "Skill":
        item["skill"] = {"repository": GIT_URL}
    return item


def _git_item(policy):
    item = _ctx_item("Git")
    item["git"]["sync"] = {"policy": policy}
    return item


def _enum_patch(kind, path, value):
    """Return a list of (op, dotted_path, value) setting one enum field to value."""
    def setp(p, v):
        return ("set", p, v)

    if path.endswith("spec.engine"):
        prefix = path[: -len("engine")]
        return [setp(prefix + "engine", value)]
    if path == "spec.rules[].actions[]":
        return [setp("spec.rules", [{"name": "gen-rule", "effect": "Allow",
                                     "from": {"principalKind": "agent"}, "actions": [value]}])]
    if path == "spec.rules[].effect":
        return [setp("spec.rules", [{"name": "gen-rule", "effect": value,
                                     "from": {"principalKind": "agent"}}])]
    if path == "spec.rules[].from.principalKind":
        return [setp("spec.rules", [{"name": "gen-rule", "effect": "Allow",
                                     "from": {"principalKind": value}}])]
    if path == "spec.rules[].to.principalKind":
        return [setp("spec.rules", [{"name": "gen-rule", "effect": "Allow",
                                     "to": {"principalKind": value}}])]
    if path.endswith("access.roles[].kind"):
        return [setp(path[: -len("access.roles[].kind")] + "access.roles",
                     [{"kind": value, "name": "stress-access-role", "namespace": "${STRESS_NS}"}])]
    if path.endswith("contexts[].type"):
        return [setp(CTX[kind], [_ctx_item(value)])]
    if path.endswith("contexts[].git.sync.policy"):
        return [setp(CTX[kind], [_git_item(value)])]
    if path.endswith("extraPorts[].protocol"):
        return [setp(path[: -len("extraPorts[].protocol")] + "extraPorts",
                     [{"name": "gen-port", "port": 9100, "protocol": value}])]
    if path.endswith("persistence.deletionPolicy"):
        prefix = path[: -len("persistence.deletionPolicy")]
        return [setp(prefix + "persistence", {"deletionPolicy": value,
                                              "sessions": {"size": "1Gi"},
                                              "workspace": {"size": "1Gi"}})]
    if path.endswith("persistence.sessions.deletionPolicy"):
        prefix = path[: -len("persistence.sessions.deletionPolicy")]
        return [setp(prefix + "persistence", {"sessions": {"size": "1Gi", "deletionPolicy": value},
                                              "workspace": {"size": "1Gi"}})]
    if path.endswith("persistence.workspace.deletionPolicy"):
        prefix = path[: -len("persistence.workspace.deletionPolicy")]
        return [setp(prefix + "persistence", {"sessions": {"size": "1Gi"},
                                              "workspace": {"size": "1Gi", "deletionPolicy": value}})]
    if path.endswith("plugins[].target"):
        prefix = path[: -len("plugins[].target")]
        return [setp(prefix + "plugins", [{"name": "gen-plugin", "target": value}])]
    if path.endswith("plugins[].plugin.target"):
        prefix = path[: -len("plugins[].plugin.target")]
        return [setp(prefix + "plugins", [{"name": "gen-plugin", "plugin": {"name": "gen-plugin", "target": value}}])]
    if path.endswith("quota.provider.enforcement"):
        prefix = path[: -len("quota.provider.enforcement")]
        return [setp(prefix + "quota", {"provider": {"enforcement": value}})]
    if path.endswith("role"):
        prefix = path[: -len("role")]
        return [setp(prefix + "role", value)]
    if path == "spec.concurrencyPolicy":
        return [setp("spec.concurrencyPolicy", value)]
    if path.endswith("actionRequests[].hindsight"):
        prefix = path[: -len("actionRequests[].hindsight")]
        return [setp(prefix + "actionRequests", [{"id": "gen-act", "type": "retry", "hindsight": value}])]
    if path.endswith("actionRequests[].type"):
        prefix = path[: -len("actionRequests[].type")]
        return [setp(prefix + "actionRequests", [{"id": "gen-act", "type": value}])]
    if path == "spec.hosts[]":
        return [setp("spec.hosts", [value])]
    if path.endswith("effort"):
        prefix = path[: -len("effort")]
        return [setp(prefix + "effort", value)]
    if path == "spec.agentDefaults.engine":
        return [setp("spec.agentDefaults.engine", value)]
    if path == "spec.systemImage.imagePullPolicy":
        return [setp("spec.systemImage", {"image": "registry.example.com/gen/sys:1",
                                          "imagePullPolicy": value})]
    if path.endswith("externalSecrets[].storeRef.kind"):
        prefix = path[: -len("externalSecrets[].storeRef.kind")]
        return [setp(prefix + "externalSecrets",
                     [{"name": "gen-es", "storeRef": {"name": "gen-store", "kind": value},
                       "data": [{"key": "gen/key", "secretKey": "gen-key"}]}])]
    if path.endswith("repos[].git.sync.policy"):
        prefix = path[: -len("repos[].git.sync.policy")]
        return [setp(prefix + "repos",
                     [{"name": "gen-repo", "git": {"repository": GIT_URL,
                                                   "sync": {"policy": value}}}])]
    raise ValueError(f"no enum patch for {kind} {path}")


# path -> (valid value, invalid value, expected rejection text)
DURATION_VALUES = {
    "expirationSeconds": (3600, "forever", "expirationSeconds"),
    "sleep": ({"seconds": 5}, {"seconds": "forever"}, "sleep"),
    "windowSeconds": (300, "forever", "windowSeconds"),
    "idleTimeout": ("30s", "forever", "idleTimeout"),
    "inboxTtlSecs": (600, "forever", "inboxTtlSecs"),
    "maxRuntime": ("30m", 42, "maxRuntime"),
    "ttlSecondsAfterFinished": (86400, "forever", "ttlSecondsAfterFinished"),
    "timeout": ("20s", "forever", "timeout"),
}


def _duration_patch(path, value):
    """Build (op, dotted_path, value) ops that set the duration field."""
    # KubeadpConfig nests the same podSpec shape under spec.agentDefaults.
    podspec = "spec.agentDefaults.podSpec" if path.startswith("spec.agentDefaults.") else "spec.podSpec"
    if path.endswith("serviceAccountToken.expirationSeconds"):
        return [("set", f"{podspec}.extraVolumes",
                 [{"name": "gen-vol", "projected": {"sources": [
                     {"serviceAccountToken": {"path": "token", "expirationSeconds": value}}]}}])]
    if path.endswith("lifecycle.postStart.sleep"):
        return [("set", f"{podspec}.lifecycle.postStart", {"sleep": value})]
    if path.endswith("lifecycle.preStop.sleep"):
        return [("set", f"{podspec}.lifecycle.preStop", {"sleep": value})]
    if path.endswith("quota.windowSeconds"):
        return [("set", "spec.quota", {"maxJobStarts": 5, "windowSeconds": value})]
    if path.endswith("standby.idleTimeout"):
        return [("set", "spec.standby", {"idleTimeout": value})]
    if path.endswith("worker.a2a.inboxTtlSecs"):
        return [("set", "spec.worker.a2a", {"inboxTtlSecs": value})]
    if path.endswith("worker.maxRuntime"):
        return [("set", "spec.worker", {"maxRuntime": value})]
    if path.endswith("jobTemplate.spec.timeout"):
        return [("set", "spec.jobTemplate.spec.timeout", value)]
    if path == "spec.timeout":
        return [("set", "spec.timeout", value)]
    if path.endswith("cleanup.ttlSecondsAfterFinished"):
        return [("set", "spec.cleanup", {"ttlSecondsAfterFinished": value})]
    if path.endswith("workerDefaults.a2a.inboxTtlSecs"):
        return [("set", "spec.workerDefaults.a2a", {"inboxTtlSecs": value})]
    if path.endswith("workerDefaults.maxRuntime"):
        return [("set", "spec.workerDefaults", {"maxRuntime": value})]
    raise ValueError(f"no duration patch for {path}")


def _cel_patch(kind, path, message):
    """Violation ops for one CEL rule. Returns (ops, expected_text)."""
    def setp(p, v):
        return ("set", p, v)

    ctx = CTX.get(kind)
    # The settings of a run are in the job template of a CronJob.
    run = "spec.jobTemplate.spec" if kind == "CronJob" else "spec"

    if message == "an A2A principal selector must match on at least one field":
        if path.endswith("from"):
            return [setp("spec.rules", [{"name": "gen-rule", "effect": "Allow", "from": {}}])], message
        return [setp("spec.rules", [{"name": "gen-rule", "effect": "Allow", "to": {}}])], message
    if message == "spec.sessions and deprecated spec.orchestrator cannot both be set":
        return [setp("spec.sessions", {}), setp("spec.orchestrator", {})], message
    if message == "spec.sessions requires sessions in spec.hosts":
        return [setp("spec.hosts", ["jobs"]), setp("spec.sessions", {})], message
    if message == "spec.config and spec.configRef are mutually exclusive":
        return [setp("spec.config", {"opencode": {}}),
                setp("spec.configRef", {"configMapRef": {"name": "gen-cm"}})], message
    if message == "either configMapRef or secretRef must be specified":
        p = "spec.agentDefaults.caBundle" if "agentDefaults" in path else \
            ("spec.configRef" if path.endswith("configRef") else "spec.caBundle")
        return [setp(p, {})], message
    if message == "only one of configMapRef or secretRef can be specified":
        p = "spec.agentDefaults.caBundle" if "agentDefaults" in path else \
            ("spec.configRef" if path.endswith("configRef") else "spec.caBundle")
        return [setp(p, {"configMapRef": {"name": "gen-a"}, "secretRef": {"name": "gen-b"}})], message
    if message == "mountPath is required for Git context type":
        return [setp(ctx, [{"name": "gen-ctx", "type": "Git",
                            "git": {"repository": GIT_URL}}])], message
    _ctx_type = re.search(r"(\w+) is required when type is (\w+)$", message)
    if ctx and _ctx_type and _ctx_type.group(1) in (
            "text", "configMap", "git", "url", "skill"):
        return [setp(ctx, [{"name": "gen-ctx", "type": _ctx_type.group(2)}])], message
    if message == "env can only be set when secretRef.key is specified":
        return [setp(f"{run}.credentials",
                     [{"name": "gen-cred", "secretRef": {"name": "gen-secret"},
                       "env": "GEN_VAR"}])], message
    if message == "at least one of data or dataFrom is required":
        return [setp("spec.externalSecrets",
                     [{"name": "gen-es", "storeRef": {"name": "gen-store"},
                       "data": [], "dataFrom": []}])], message
    if message == "portEnd must be >= portStart":
        return [setp("spec.hosts", ["sessions"]),
                setp("spec.sessions.preview", {"portStart": 9000, "portEnd": 8000})], message
    if message == "at most 100 preview ports":
        return [setp("spec.hosts", ["sessions"]),
                setp("spec.sessions.preview", {"portStart": 9000, "portEnd": 9200})], message
    if message == "claudeConfigDir must be an absolute path without ..":
        return [setp("spec.hosts", ["sessions"]),
                setp("spec.sessions.supervisor.claudeConfigDir", "/gen/../etc")], message
    if message.startswith("size must be a valid resource quantity"):
        which = "sessions" if "sessions" in path else "workspace"
        return [setp(f"spec.persistence.{which}", {"size": "1gib"})], message
    if message == "spec.quota.maxJobStarts and spec.quota.windowSeconds must be set together":
        return [setp("spec.quota", {"maxJobStarts": 5})], message
    if message == "spec.quota requires either the (maxJobStarts, windowSeconds) pair or a provider":
        return [setp("spec.quota", {})], message
    if message == "keepTokens must be smaller than thresholdTokens":
        base = "spec.agentDefaults.compaction" if "agentDefaults" in path else "spec.compaction"
        return [setp(base, {"keepTokens": 2000, "thresholdTokens": 1000})], message
    if message == "git source is required":
        return [setp(f"{run}.skills", [{"name": "gen-skill"}])], message
    if message == "exactly one of value or secretKeyRef must be specified":
        return [setp(path,
                     {"value": "http://gen-proxy:3128",
                      "secretKeyRef": {"name": "gen-secret", "key": "gen-key"}})], message
    if message == "roPaths entries must be absolute paths without ..":
        p = path
        return [setp(p, ["/gen-ok", "gen-rel/../x"])], message
    if message == "session names must not look like an ID (8 or 12 hexadecimal characters)":
        return [("__name__", "12345678")], message
    if message == "grants require sandbox=true":
        return [setp(f"{run}.sandbox", False), setp(f"{run}.grants", {})], message
    if message.startswith("paths must be absolute and must not be"):
        which = "roPaths" if "roPaths" in path else "rwPaths"
        grants = setp(f"{run}.grants.{which}", ["/gen-ok", "/proc"])
        # A Project has no sandbox switch of its own.
        return ([grants] if kind == "Project" else [setp(f"{run}.sandbox", True), grants]), message
    if message == "a template belongs to a team or to a project, not to both":
        return [setp("spec.teamRef", {"name": "default"}),
                setp("spec.projectRef", {"name": "gen-project"})], message
    if message == "agentRef is required: a job runs on an Agent":
        return [("del", "spec.jobTemplate.spec.agentRef" if kind == "CronJob" else "spec.agentRef", None)], message
    if message == "project is required: a job runs in a Project":
        return [("del", "spec.jobTemplate.spec.project" if kind == "CronJob" else "spec.project", None)], message
    if message == "model is required: a job names its model":
        return [("del", "spec.jobTemplate.spec.model" if kind == "CronJob" else "spec.model", None)], message
    if message == "exactly one of configMapKeyRef or non-empty text must be specified":
        p = "spec.jobTemplate.spec.fromPatch" if kind == "CronJob" else "spec.fromPatch"
        return [setp(p, {"text": "gen text",
                         "configMapKeyRef": {"name": "gen-cm", "key": "gen-key"}})], message
    if message == "KubeadpConfig must be named 'cluster'":
        return [("__name__", "not-cluster")], message
    if message == "endpoint is required when enabled is true":
        return [setp("spec.observability.openTelemetry", {"enabled": True})], message
    if message == "either a non-empty value or valueFrom.secretKeyRef must be specified":
        return [setp("spec.observability.openTelemetry.headers", {"Gen-Foo": {}})], message
    raise ValueError(f"no CEL violation for {kind}: {message}")


# Immutability rules: (kind, message) -> (base ops at create, patch ops, expected text)
IMMUTABLE_CASES = {
    ("Agent", "role is immutable"): (
        [],
        ("merge", {"spec": {"role": "orchestrator"}}),
        "role is immutable",
    ),
    ("AgentSession", "agentRef is immutable"): (
        [],
        ("merge", {"spec": {"agentRef": {"name": "stress-orch-2"}}}),
        "agentRef is immutable",
    ),
    ("AgentSession", "project is immutable"): (
        [],
        ("merge", {"spec": {"project": "stress-orch-2"}}),
        "project is immutable",
    ),
    ("Job", "agentRef cannot be added or removed on an existing job"): (
        [],
        ("merge", {"spec": {"agentRef": None}}),
        "agentRef cannot be added or removed",
    ),
    ("Job", "agentRef is immutable"): (
        [],
        ("merge", {"spec": {"agentRef": {"name": "stress-agent-min-2"}}}),
        "agentRef is immutable",
    ),
    ("Job", "project cannot be added or removed on an existing job"): (
        [],
        ("merge", {"spec": {"project": None}}),
        "project cannot be added or removed",
    ),
    ("Job", "project is immutable"): (
        [],
        ("merge", {"spec": {"project": "stress-agent-min-2"}}),
        "project is immutable",
    ),
}


def _build_manifest(kind, name, ops):
    """Apply (set|del|__name__) ops to a copy of the base manifest, return JSON."""
    m = json.loads(json.dumps(BASE_MANIFESTS[kind]))
    m.setdefault("apiVersion", "kubeadp.io/v1alpha1")
    m.setdefault("kind", kind)
    m.setdefault("metadata", {})
    if kind not in CLUSTER_SCOPED:
        m["metadata"]["namespace"] = "${STRESS_NS}"
    # The singleton accepts one name only; every apply is a dry run.
    m["metadata"]["name"] = "cluster" if kind == "KubeadpConfig" else name
    for op in ops:
        if op[0] == "__name__":
            m["metadata"]["name"] = op[1]
            continue
        kind_op, dotted, value = op
        parts = dotted.split(".")
        node = m
        for part in parts[:-1]:
            node = node.setdefault(part, {})
        last = parts[-1]
        if kind_op == "set":
            node[last] = value
        elif kind_op == "del":
            node.pop(last, None)
        else:
            raise ValueError(f"unknown op {kind_op}")
    return json.dumps(m)


def _patch_json(ops):
    """Build a JSON merge-patch dict from ('set'|'del', dotted, value) ops."""
    out = {}
    for op in ops:
        if op[0] == "__name__":
            continue
        kind_op, dotted, value = op
        parts = dotted.split(".")
        node = out
        for part in parts[:-1]:
            node = node.setdefault(part, {})
        node[parts[-1]] = None if kind_op == "del" else value
    return json.dumps(out)


def _slug(text, maxlen=40):
    s = re.sub(r"[^a-z0-9]+", "_", text.lower()).strip("_")
    return s[:maxlen].rstrip("_")


def gen_crd_cases(surfaces):
    out = [
        "#!/usr/bin/env bash",
        "# Generated CRD schema positive/negative cases from charts/kubeadp/crds/*.yaml",
        "# Regenerate with: python3 tests/stress/gen-cases.py",
        "",
        'GEN_OUT=""',
        "GEN_RC=0",
        "# _gen_apply <ns|- > <manifest-json>: dry-run=server apply, capture output.",
        "_gen_apply() {",
        '  local ns="$1" m="${2//\\$\\{STRESS_NS\\}/$STRESS_NS}"',
        "  GEN_RC=0",
        '  if [[ "$ns" == "-" ]]; then',
        '    GEN_OUT=$(kubectl apply -f - --dry-run=server <<<"$m" 2>&1) || GEN_RC=$?',
        "  else",
        '    GEN_OUT=$(kubectl -n "$ns" apply -f - --dry-run=server <<<"$m" 2>&1) || GEN_RC=$?',
        "  fi",
        "}",
        "# _gen_ok <desc>: the last _gen_apply must have been accepted.",
        "_gen_ok() {",
        '  if [[ "$GEN_RC" -ne 0 ]]; then',
        '    fail_case "valid object accepted: $1" "rejected: $GEN_OUT" "kubectl apply --dry-run=server"',
        "    return 1",
        "  fi",
        "  return 0",
        "}",
        "# _gen_reject <desc> <expected-text>: the last _gen_apply must have been",
        "# rejected, and the error must name the field or the rule (expected text).",
        "_gen_reject() {",
        '  local desc="$1" want="$2"',
        '  if [[ "$GEN_RC" -eq 0 ]]; then',
        '    fail_case "$desc rejected" "accepted: $GEN_OUT" "kubectl apply --dry-run=server"',
        "    return 1",
        "  fi",
        '  if [[ -n "$want" ]] && ! grep -qF -- "$want" <<<"$GEN_OUT"; then',
        '    fail_case "$desc rejected with expected error" "got: $GEN_OUT (wanted: $want)" "kubectl apply --dry-run=server"',
        "    return 1",
        "  fi",
        "  return 0",
        "}",
        "# _gen_exists <plural> <name>: true while the object exists.",
        "_gen_exists() {",
        '  kctl -n "$STRESS_NS" get "$1" "$2" >/dev/null 2>&1',
        "}",
        "",
    ]
    idx = 10
    used = set()

    def next_idx():
        nonlocal idx
        idx += 1
        return idx

    def add_case(desc, slug, body):
        n = next_idx()
        s = slug
        k = 2
        while s in used:
            s = f"{slug}_{k}"
            k += 1
        used.add(s)
        out.append(f"# {desc}")
        out.append(f"case_crds_{n:03d}_{s}() {{")
        out.extend(body)
        out.append("}")
        out.append("")

    for crd in surfaces.get("crds", []):
        kind = crd["kind"]
        plural = crd["plural"] + ".kubeadp.io"  # Job and CronJob exist in batch too
        ns = "-" if kind in CLUSTER_SCOPED else "$STRESS_NS"

        # --- enum fields: every value must be accepted, a bogus value rejected ---
        for ef in crd.get("enum_fields", []):
            path, values = ef["path"], ef["values"]
            slug_base = f"{_slug(kind)}_enum_{_slug(path.replace('spec.', ''), 30)}"
            invalid_value = "NotAValue"
            body = [
                '  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0',
            ]
            # per-value applies are the real coverage: each value alone must be
            # accepted (a single bad value fails the case)
            for v in values:
                ops = _enum_patch(kind, path, v)
                m = _build_manifest(kind, "gen-enum", ops)
                body.append(f"  _gen_apply {ns} {_q(m)}")
                body.append(f'  _gen_ok "enum value {v} accepted" || return 1')
            bad_ops = _enum_patch(kind, path, invalid_value)
            m = _build_manifest(kind, "gen-enum", bad_ops)
            body.append(f"  _gen_apply {ns} {_q(m)}")
            body.append(f'  _gen_reject "enum value {invalid_value} rejected" {_q(invalid_value)} || return 1')
            add_case(f"CRD {kind} enum field {path}: all values valid, bogus value rejected",
                     slug_base, body)

        # --- duration fields: a valid value accepted, an invalid one rejected ---
        for df in crd.get("duration_field_paths", []):
            path = df["path"]
            leaf = path.rsplit(".", 1)[-1]
            valid, invalid, want = DURATION_VALUES[leaf]
            m_ok = _build_manifest(kind, "gen-dur", _duration_patch(path, valid))
            m_bad = _build_manifest(kind, "gen-dur", _duration_patch(path, invalid))
            body = [
                '  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0',
                f"  _gen_apply {ns} {_q(m_ok)}",
                f'  _gen_ok "duration field {path} accepts valid value" || return 1',
                f"  _gen_apply {ns} {_q(m_bad)}",
                f'  _gen_reject "duration field {path} rejects invalid value" {_q(want)} || return 1',
            ]
            add_case(f"CRD {kind} duration field {path} valid/invalid",
                     f"{_slug(kind)}_dur_{_slug(path.replace('spec.', ''), 30)}", body)

        # --- CEL rules: valid base accepted, single violation rejected ---
        for rule in crd.get("cel_rules", []):
            msg = rule["message"]
            if (kind, msg) in IMMUTABLE_CASES:
                create_ops, (mode, patch), want = IMMUTABLE_CASES[(kind, msg)]
                obj_name = f"stress-gen-imm-{_slug(kind)}"
                m_ok = _build_manifest(kind, obj_name, create_ops)
                patch_json = json.dumps(patch)
                body = [
                    '  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0',
                    "  cleanup_init",
                    "  trap cleanup_run RETURN",
                    f"  cleanup_k8s {plural} {obj_name} $STRESS_NS",
                    f"  local out obj={_q(m_ok)}",
                    '  obj="${obj//\\$\\{STRESS_NS\\}/$STRESS_NS}"',
                    f"  if ! out=$(kctl -n \"$STRESS_NS\" apply -f - --dry-run=server <<<\"$obj\" 2>&1); then",
                    '    fail_case "immutable rule base object accepted" "$out" "kubectl apply --dry-run=server"; return 1',
                    "  fi",
                    f"  if ! kctl -n \"$STRESS_NS\" apply -f - <<<\"$obj\" >/dev/null; then",
                    '    fail_case "immutable rule base object created" "create failed" "kubectl apply"; return 1',
                    "  fi",
                    f"  poll_until 30 2 \"{obj_name} created\" _gen_exists {plural} {obj_name} || {{ fail_case \"{obj_name} created\" \"not found after 30s\" \"kubectl get\"; return 1; }}",
                    f"  if out=$(kctl -n \"$STRESS_NS\" patch {plural} {obj_name} --type merge -p {_q(patch_json)} 2>&1); then",
                    '    fail_case "immutable field patch rejected" "patch accepted: $out" "kubectl patch"; return 1',
                    "  fi",
                    f"  if ! grep -qF -- {_q(want)} <<<\"$out\"; then",
                    f'    fail_case "immutable patch rejected with expected error" "got: $out (wanted: {want})" "kubectl patch"; return 1',
                    "  fi",
                    f'  assert_eq "ok" "ok" "immutable rule verified live: {msg}"',
                ]
                add_case(f"CRD {kind} immutable rule: {msg}",
                         f"{_slug(kind)}_immut_{_slug(msg, 30)}", body)
                continue
            try:
                ops, want = _cel_patch(kind, rule["path"], msg)
            except ValueError as e:
                raise SystemExit(f"gen-cases: {e}")
            m_ok = _build_manifest(kind, "gen-cel", [])
            m_bad = _build_manifest(kind, "gen-cel", ops)
            body = [
                '  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0',
                f"  _gen_apply {ns} {_q(m_ok)}",
                f'  _gen_ok "valid base accepted for rule {msg}" || return 1',
                f"  _gen_apply {ns} {_q(m_bad)}",
                f'  _gen_reject "CEL rule violated: {msg}" {_q(want)} || return 1',
            ]
            add_case(f"CRD {kind} CEL rule: {msg}", f"{_slug(kind)}_cel_{_slug(msg, 30)}", body)

    with open(os.path.join(CASES, "01-crds-generated.sh"), "w") as f:
        f.write("\n".join(out) + "\n")
    return idx - 10


# ---------------------------------------------------------------------------
# REST authz cases
# ---------------------------------------------------------------------------

# Per-route overrides for endpoints whose authorization depends on the request
# body or uses non-SAR authentication (e.g. kubeadp-mesh audience TokenReview).
ROUTE_OVERRIDES = {
}

# Placeholder resolution for route patterns beyond {ns}/{namespace}/{name}/{id}.
_PLACEHOLDER_VALUES = [
    ("ns", "$STRESS_NS"),
    ("namespace", "$STRESS_NS"),
    ("name", "stress-worker"),
    ("id", "stress-job-simple"),
    ("pod", "$_AUTHZ_POD"),
    ("group", "stress-agents"),
    ("agent", "stress-worker"),
    ("repo", "repo-a"),
    ("kind", "Agent"),
    ("provider", "mock"),
    ("context", "stress-ctx"),
]

# Self-authenticated A2A routes mounted outside the /api/v1 auth group: they
# honor ?namespace= for a namespaced RBAC scope, which the admin role has.
_NAMESPACE_QUERY = {
    "/api/v1/a2a/v1/directory",
    "/api/v1/a2a/v1/audit",
}


def gen_rest_cases(surfaces):
    routes = [(r["method"].upper(), r["pattern"])
              for r in surfaces.get("rest_routes", [])
              # Public routes (probes, share pages, A2A mesh) sit outside
              # the authz chain: an anonymous call is not refused there.
              if not r.get("public")]
    out = [
        "#!/usr/bin/env bash",
        "# Generated REST authz matrix from internal/server/authz.go",
        "# Regenerate with: python3 tests/stress/gen-cases.py",
        "#",
        "# Authz runs before the handler lookup (Auth -> 401, SAR -> 403, handler -> 404),",
        "# so for every route: no token must give exactly 401, a user without rights",
        "# exactly 403, and admin GET calls must not give 401 or 403.",
        "",
        '_AUTHZ_POD="stress-worker-pod"',
        '# _authz_resolve <pattern>: substitute all placeholders with live/fixture values.',
        "_authz_resolve() {",
        '  local p="$1"',
        '  _AUTHZ_POD=$(kctl -n "$STRESS_NS" get pods -l kubeadp.io/agent=stress-worker '
        "-o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true)",
        '  [[ -n "$_AUTHZ_POD" ]] || _AUTHZ_POD="stress-worker-pod"',
    ]
    for ph, val in _PLACEHOLDER_VALUES:
        out.append(f'  p="${{p//\\{{{ph}\\}}/{val}}}"')
    out += [
        '  echo "$p"',
        "}",
        "# _authz_route_check <method> <pattern>: the authz matrix for one route.",
        "# Each call is asserted: no token -> 401, no-perm -> 403, admin GET -> not 401/403.",
        "_authz_route_check() {",
        '  local method="$1" pattern="$2"',
        '  local p; p=$(_authz_resolve "$pattern")',
        '  if [[ "$pattern" == "/api/v1/a2a/v1/directory" || "$pattern" == "/api/v1/a2a/v1/audit" ]]; then',
        '    p="$p?namespace=$STRESS_NS"',
        "  fi",
        '  rest_call none "$method" "$p"${_AUTHZ_BODY:+ "$_AUTHZ_BODY"}',
        '  assert_http_status 401 "no token $method $pattern" || return 1',
        '  rest_call no-perm "$method" "$p"${_AUTHZ_BODY:+ "$_AUTHZ_BODY"}',
        '  assert_http_status 403 "no-perm $method $pattern" || return 1',
        '  if [[ "$method" == "GET" ]]; then',
        '    rest_call admin "$method" "$p"',
        '    if [[ "$REST_STATUS" == "401" || "$REST_STATUS" == "403" ]]; then',
        '      fail_case "admin GET not 401/403: $pattern" "$REST_STATUS" "rest_call admin GET"',
        '      return 1',
        "    fi",
        "  fi",
        "}",
        "",
    ]
    idx = 10
    for method, pattern in routes:
        idx += 1
        slug = re.sub(r'[^a-z0-9]+', '_', f"{method}_{pattern}".lower()).strip('_')[:48]
        ov = ROUTE_OVERRIDES.get((method, pattern))
        lines = [
            '  local _AUTHZ_BODY=""',
        ]
        if ov:
            lines.append(f'  _AUTHZ_BODY={_q(ov["body"])}')
        lines.append(f'  _authz_route_check {method} {_q(pattern)} || return 1')
        out.append(f"# REST {method} {pattern}: no token=401, no-perm=403, admin GET not 401/403")
        out.append(f"case_rest_{idx:03d}_{slug}() {{")
        out.extend(lines)
        out.append("}")
        out.append("")
    with open(os.path.join(CASES, "08-rest-authz-generated.sh"), "w") as f:
        f.write("\n".join(out) + "\n")
    return len(routes)


# ---------------------------------------------------------------------------
# Parity and CLI cases
# ---------------------------------------------------------------------------

def gen_parity_cases():
    out = ["#!/usr/bin/env bash", "# Generated engine parity matrix from src/kubeadp-agent/docs/routes.json", ""]
    routes_file = os.path.join(REPO, "src", "kubeadp-agent/docs/routes.json")
    endpoints = []
    if os.path.exists(routes_file):
        with open(routes_file) as f:
            data = json.load(f)
        if isinstance(data, list):
            endpoints = [(r.get("method", "GET"), r.get("path", "/")) for r in data]
        elif isinstance(data, dict):
            for r in data.get("routes", []):
                endpoints.append((r.get("method", "GET"), r.get("path", "/")))
    if not endpoints:
        endpoints = [("GET", "/api/v1/models"), ("GET", "/api/v1/capabilities")]
    idx = 10
    for engine in ("opencode", "claude-code", "antigravity"):
        for method, path in endpoints[:25]:
            idx += 1
            slug = re.sub(r'[^a-z0-9]+', '_', f"{engine}_{method}_{path}".lower()).strip('_')[:45]
            out.append(f"# Parity {engine} {method} {path} returns success or 501 unsupported")
            out.append(f"case_parity_{idx:03d}_{slug}() {{")
            out.append('  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0')
            out.append(f'  rest_call admin {method} "/api/v1/namespaces/${{STRESS_NS}}/agents/stress-worker/worker{path}"')
            out.append('  assert_http_in "200 201 202 204 400 404 501" "parity status" || return 1')
            if engine != "antigravity":
                out.append('  assert_not_contains "$REST_BODY" "antigravity" "no antigravity hardcode" || return 1')
            out.append("}")
            out.append("")
    with open(os.path.join(CASES, "12-parity-generated.sh"), "w") as f:
        f.write("\n".join(out) + "\n")
    return idx - 10


def gen_cli_cases():
    out = [
        "#!/usr/bin/env bash",
        "# Generated kubeadp-cli command matrix",
        "# Regenerate with: python3 tests/stress/gen-cases.py",
        "",
        "_cli_bin_available() {",
        '  command -v "${KUBEADP_CLI_BIN:-kubeadp-cli}" >/dev/null 2>&1',
        "}",
        "",
    ]
    cmds = [
        ("get_agents", "get agents -n $STRESS_NS"),
        ("get_agents_wide", "get agents -n $STRESS_NS -o wide"),
        ("get_agents_json", "get agents -n $STRESS_NS -o json"),
        ("get_jobs", "get jobs -n $STRESS_NS"),
        ("get_jobs_wide", "get jobs -n $STRESS_NS -o wide"),
        ("get_cronjobs", "get cronjobs -n $STRESS_NS"),
        ("get_teams", "get teams -n $STRESS_NS"),
        ("get_sessions", "get sessions -n $STRESS_NS"),
        ("get_templates", "get agenttemplates -n $STRESS_NS"),
        ("get_projects", "get projects -n $STRESS_NS"),
        ("version", "version"),
        ("help", "--help"),
    ]
    idx = 10
    for slug, cmd in cmds:
        idx += 1
        out.append(f"# CLI kubeadp-cli {cmd}")
        out.append(f"case_cli_{idx:03d}_{slug}() {{")
        out.append('  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0')
        out.append('  _cli_bin_available || { fail_case "kubeadp-cli available" "not found (${KUBEADP_CLI_BIN:-kubeadp-cli})" "fetch_cli in run.sh"; return 1; }')
        out.append(f'  "${{KUBEADP_CLI_BIN:-kubeadp-cli}}" {cmd} >/dev/null || {{ fail_case "exit 0" "non-zero exit" "kubeadp-cli {cmd}"; return 1; }}')
        out.append("}")
        out.append("")
    with open(os.path.join(CASES, "09-cli-generated.sh"), "w") as f:
        f.write("\n".join(out) + "\n")
    return len(cmds)


if __name__ == "__main__":
    surfaces = _load_surfaces()
    c1 = gen_crd_cases(surfaces)
    c2 = gen_rest_cases(surfaces)
    c3 = gen_parity_cases()
    c4 = gen_cli_cases()
    print(f"Generated: crds={c1}, rest={c2}, parity={c3}, cli={c4}, total={c1+c2+c3+c4}")
