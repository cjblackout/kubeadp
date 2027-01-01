"""Dimensions and their values, read from the product schema at run time.

The settings of ONE run belong together: a run is a Job or AgentSession plus
the Agent it runs on, the AgentTemplate it may inherit from, and the Project
that carries the shared configuration. merge_run() builds that merged view;
the runner records the pair for the run, not for a single object.

- Every entry names the exact spec path it is read from.
- Where the CRD schema defines the values (an enum), the values are read
  from charts/kubeadp/crds at run time (never typed here); where there is
  only a Go type or constant, the literal value set cites the Go source.
- forbidden_pairs() lists pairs of two values of the list that the product
  refuses, each with the rule in the code that refuses it.

coverage.py derives the pair universe from all_values() (cross-dimension
pairs) minus forbidden_pairs(). record.py extracts the dimension values of
the objects a passing case created (extract / merge_run) and records each
allowed pair that the run really carried.
"""

from __future__ import annotations

import sys
from pathlib import Path

_REPO = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(_REPO / "tests" / "coverage"))


def _crd_enum(kind: str, path: str):
    """The enum values of '<Kind>.spec...' path straight from the CRD file."""
    import surfaces  # tests/coverage/surfaces.py

    for crd in surfaces.load_crds():
        if crd.get("kind") != kind:
            continue
        for epath, values in crd.get("enums") or []:
            if epath == path:
                return list(values)
    raise RuntimeError("no enum at %s %s in the CRD files" % (kind, path))


_ENG = _crd_enum("Agent", "spec.engine")
_HOSTS = _crd_enum("Agent", "spec.hosts[]")
_DELPOL = _crd_enum("Agent", "spec.persistence.sessions.deletionPolicy")
_QUOTA = _crd_enum("Agent", "spec.quota.provider.enforcement")
_CONCUR = _crd_enum("CronJob", "spec.concurrencyPolicy")

DIMENSIONS = [
    {
        "name": "engine",
        "path": "spec.engine",
        "kinds": ["Agent", "AgentTemplate"],
        "values": [{"value": v, "source": "charts/kubeadp/crds/kubeadp.io_agents.yaml spec.engine enum"} for v in _ENG],
        "source": "api/v1alpha1/agent_types.go AgentSpec.Engine (template merge: template_merge.go)",
    },
    {
        "name": "hosts",
        "path": "spec.hosts",
        "kinds": ["Agent"],
        "values": [{"value": v, "source": "charts/kubeadp/crds/kubeadp.io_agents.yaml spec.hosts items enum"} for v in _HOSTS]
        + [{"value": "both", "source": "internal/controller/agent_hosts.go resolveAgentHosts (list of both)"}],
        "source": "api/v1alpha1/agent_types.go AgentSpec.Hosts + internal/controller/agent_hosts.go:49",
    },
    {
        "name": "persistence",
        "path": "spec.persistence",
        "kinds": ["Agent"],
        "values": [
            {"value": "on", "source": "api/v1alpha1/agent_types.go AgentSpec.Persistence (*PersistenceConfig set)"},
            {"value": "off", "source": "api/v1alpha1/agent_types.go AgentSpec.Persistence (nil)"},
        ],
        "source": "api/v1alpha1/agent_types.go:38-175 AgentSpec.Persistence",
    },
    {
        "name": "deletion-policy",
        "path": "spec.persistence.{sessions,workspace}.deletionPolicy",
        "kinds": ["Agent"],
        "values": [{"value": v, "source": "charts/kubeadp/crds/kubeadp.io_agents.yaml spec.persistence.*.deletionPolicy enum"} for v in _DELPOL],
        "source": "api/v1alpha1/agent_types.go:180-220 PersistenceConfig (fallback policy deprecated)",
    },
    {
        "name": "suspend",
        "path": "spec.suspend",
        "kinds": ["Agent", "CronJob"],
        "values": [{"value": "true", "source": "internal/controller/agent_controller.go:1026 suspend message"},
                   {"value": "false", "source": "internal/controller/agent_controller.go:1797 standby auto-resume resets it"}],
        "source": "api/v1alpha1/agent_types.go AgentSpec.Suspend + cronjob_types.go CronJobSpec.Suspend",
    },
    {
        "name": "standby",
        "path": "spec.standby",
        "kinds": ["Agent"],
        "values": [{"value": "on", "source": "internal/controller/agent_controller.go:1785-1859 reconcileStandby"},
                   {"value": "off", "source": "internal/controller/agent_controller.go:1788 (standby nil clears the idle timer)"}],
        "source": "api/v1alpha1/agent_types.go AgentSpec.Standby",
    },
    {
        "name": "settings-source",
        "path": "spec.templateRef",
        "kinds": ["Agent"],
        "values": [{"value": "template", "source": "internal/controller/template_rules.go:34 TemplateValid check"},
                   {"value": "own", "source": "internal/controller/template_merge.go (agent wins over template)"}],
        "source": "api/v1alpha1/agenttemplate_types.go TemplateRef",
    },
    {
        "name": "sandbox",
        "path": "spec.sandbox",
        "kinds": ["Job", "AgentSession"],
        "values": [{"value": "on", "source": "worker sandbox hardening: src/kubeadp-agent/src/server (job start options)"},
                   {"value": "off", "source": "api/v1alpha1/job_types.go JobSpec.Sandbox boolean"}],
        "source": "api/v1alpha1/job_types.go JobSpec.Sandbox + agentsession spec.sandbox",
    },
    {
        "name": "repository",
        "path": "spec.repository",
        "kinds": ["Job", "AgentSession"],
        "values": [{"value": "named", "source": "internal/controller/job_project.go:47-49 (RepositoryRequired when ambiguous)"},
                   {"value": "project-default", "source": "internal/controller/job_project.go jobProject (sole repo wins)"}],
        "source": "api/v1alpha1/job_types.go JobSpec.Repository",
    },
    {
        "name": "repo-visibility",
        "path": "spec.repos[].secretRef (Project)",
        "kinds": ["Project"],
        "values": [{"value": "private", "source": "src/kubeadp-agent repo-sync reads credentials only when secretRef is set (repo_sync.go)"},
                   {"value": "public", "source": "charts/kubeadp/crds Project.spec.repos[].secretRef optional"}],
        "source": "api/v1alpha1/project_types.go ProjectSpec.Repos[].SecretRef",
    },
    {
        "name": "contexts-count",
        "path": "spec.contexts",
        "kinds": ["Job", "Project"],
        "values": [{"value": "none", "source": "api/v1alpha1/context_types.go (list optional)"},
                   {"value": "one", "source": "api/v1alpha1/context_types.go ContextItem"},
                   {"value": "several", "source": "api/v1alpha1/job_types.go JobSpec.Contexts list"}],
        "source": "api/v1alpha1/context_types.go",
    },
    {
        "name": "access-of-run",
        "path": "spec.access",
        "kinds": ["AgentSession"],
        "values": [{"value": "with", "source": "charts/kubeadp/crds/kubeadp.io_agentsessions.yaml spec.access.roles[].kind enum"},
                   {"value": "without", "source": "charts/kubeadp/crds/kubeadp.io_agentsessions.yaml spec.access optional"}],
        "source": "api/v1alpha1/agentsession types spec.access (session runs carry access; jobs do not)",
    },
    {
        "name": "caller-role",
        "path": "(caller permission, not a spec path)",
        "kinds": [],
        "values": [{"value": "none", "source": "internal/server/authz.go RouteAuthzTable (default-deny)"},
                   {"value": "viewer", "source": "internal/server/authz.go + tests/stress/lib/rest.sh ROLE_TOKENS"},
                   {"value": "operator", "source": "internal/server/authz.go + tests/stress/lib/rest.sh ROLE_TOKENS"},
                   {"value": "admin", "source": "internal/server/authz.go + tests/stress/lib/rest.sh ROLE_TOKENS"},
                   {"value": "namespace-scoped", "source": "internal/server/authz.go per-namespace Role rules"},
                   {"value": "custom-rules", "source": "api/v1alpha1/access_types.go AccessEntry custom verbs"}],
        "source": "internal/server/authz.go RouteAuthzTable + api/v1alpha1/access_types.go",
    },
    {
        "name": "quota-mode",
        "path": "spec.quota.provider.enforcement",
        "kinds": ["Agent", "KubeadpConfig", "AgentTemplate"],
        "values": [{"value": v, "source": "charts/kubeadp/crds/kubeadp.io_agents.yaml spec.quota.provider.enforcement enum (default Warn)"} for v in _QUOTA],
        "source": "internal/controller/quota_gate.go (strict/audit/warn behaviour)",
    },
    {
        "name": "remote-control",
        "path": "spec.suspended (AgentSession)",
        "kinds": ["AgentSession"],
        "values": [{"value": "on", "source": "charts/kubeadp/crds/kubeadp.io_agentsessions.yaml spec.suspended=false (remote terminal allowed)"},
                   {"value": "off", "source": "charts/kubeadp/crds/kubeadp.io_agentsessions.yaml spec.suspended=true (remote terminal suspended)"}],
        "source": "agentsession terminal subresource (agentsession_terminal_handler.go) gated by spec.suspended",
    },
    {
        "name": "session-share",
        "path": "spec.share.enabled (AgentSession)",
        "kinds": ["AgentSession"],
        "values": [{"value": "on", "source": "internal/server/handlers/agentsession_share_handler.go UpdateShare"},
                   {"value": "off", "source": "internal/server/handlers/agentsession_share_handler.go DELETE"}],
        "source": "internal/server/handlers/agentsession_share_handler.go",
    },
    {
        "name": "tools",
        "path": "spec.{mcpServers,skills,plugins} (Project) / spec.plugins (Agent)",
        "kinds": ["Project", "Agent"],
        "values": [{"value": "on", "source": "api/v1alpha1/project_types.go ProjectSpec lists non-empty"},
                   {"value": "off", "source": "api/v1alpha1/project_types.go ProjectSpec lists empty"}],
        "source": "api/v1alpha1/project_types.go ProjectSpec.MCPServers/Skills/Plugins + agent_types.go AgentSpec.Plugins",
    },
    {
        "name": "sandbox-access",
        "path": "spec.grants (sandbox file access)",
        "kinds": ["Job", "AgentSession", "Project"],
        "values": [{"value": "none", "source": "charts/kubeadp/crds grants optional (CEL: grants require sandbox=true)"},
                   {"value": "ro", "source": "charts/kubeadp/crds grants.roPaths"},
                   {"value": "rw", "source": "charts/kubeadp/crds grants.rwPaths"},
                   {"value": "grants", "source": "charts/kubeadp/crds spec.grants object"}],
        "source": "charts/kubeadp/crds spec.grants {roPaths,rwPaths} + CEL 'grants require sandbox=true'",
    },
    {
        "name": "compaction",
        "path": "spec.compaction",
        "kinds": ["Agent", "AgentTemplate", "KubeadpConfig"],
        "values": [{"value": "default", "source": "internal/controller/server_builder.go:316,336 (no compaction config rendered)"},
                   {"value": "custom", "source": "internal/controller/server_builder.go ServerCompactionConfigMapName (keepTokens/thresholdTokens rendered)"}],
        "source": "api/v1alpha1/worker_types.go WorkerConfig.Compaction",
    },
    {
        "name": "compaction-before-retry",
        "path": "spec.compaction.beforeRetry (Job)",
        "kinds": ["Job"],
        "values": [{"value": "on", "source": "src/kubeadp-agent/src/server/mod.rs:548-551 compact_before_retry (from Job compaction.beforeRetry)"},
                   {"value": "off", "source": "src/kubeadp-agent/src/server/mod.rs:551 (unset = agent default)"}],
        "source": "api/v1alpha1/job_types.go JobSpec compaction + src/kubeadp-agent/src/server/mod.rs:548",
    },
    {
        "name": "memory",
        "path": "spec.hindsight (Job) / Project spec",
        "kinds": ["Job", "AgentSession", "Project"],
        "values": [{"value": "on", "source": "api/v1alpha1/job_types.go JobSpec.Hindsight boolean (hindsight bank written)"},
                   {"value": "off", "source": "internal/controller hindsight off: status.hindsightBank empty (journeys j15)"}],
        "source": "api/v1alpha1/job_types.go JobSpec.Hindsight + config_types.go hindsight settings",
    },
    {
        "name": "jobs-per-agent",
        "path": "spec.maxConcurrentJobs",
        "kinds": ["Agent"],
        "values": [{"value": "one", "source": "api/v1alpha1/agent_types.go AgentSpec.MaxConcurrentJobs = 1"},
                   {"value": "several", "source": "api/v1alpha1/agent_types.go AgentSpec.MaxConcurrentJobs > 1 (capacity queue j4)"}],
        "source": "api/v1alpha1/agent_types.go AgentSpec.MaxConcurrentJobs + job_scheduling.go capacity",
    },
    {
        "name": "cron-concurrency",
        "path": "spec.concurrencyPolicy",
        "kinds": ["CronJob"],
        "values": [{"value": v, "source": "charts/kubeadp/crds/kubeadp.io_cronjobs.yaml spec.concurrencyPolicy enum"} for v in _CONCUR],
        "source": "internal/controller/cronjob_controller.go:387-435 effectiveConcurrencyPolicy (Forbid skips, Replace stops active Jobs first, Allow proceeds)",
    },
    {
        "name": "caller",
        "path": "(who started the run, not a spec path)",
        "kinds": [],
        "values": [{"value": "console", "source": "internal/server/handlers (dashboard REST caller)"},
                   {"value": "rest", "source": "internal/server/authz.go REST routes"},
                   {"value": "kubeadp-cli", "source": "src/kubeadp-agent/src/kubeadp-cli (cluster-plane job start)"},
                   {"value": "kubectl", "source": "api/v1alpha1 job_types.go (Job CR applied directly)"},
                   {"value": "agent-message", "source": "src/kubeadp-agent mcp-a2a (agent starts a job by message)"},
                   {"value": "cronjob", "source": "internal/controller/cronjob_controller.go:143-176 (trigger creates the Job)"}],
        "source": "run creation paths: server, CLI, kubectl, A2A message, CronJob trigger",
    },
    {
        "name": "runtime",
        "path": "spec.podSpec.runtimeClassName",
        "kinds": ["Agent", "AgentTemplate"],
        "values": [{"value": "default", "source": "website/docs/reference/resources/agent.md podSpec.runtimeClassName unset (cluster default runtime)"},
                   {"value": "gvisor", "source": "website/docs/operator-guide/sandbox-and-pod-security.md:57,73 (gvisor for stronger isolation); production stress suite sets STRESS_RUNTIME_CLASS=gvisor (tests/stress/lib/k8s.sh:359)"}],
        "source": "api/v1alpha1/agent_types.go AgentSpec.PodSpec.RuntimeClassName + internal/controller/server_builder.go:1263 (runs execute in the agent's server pod and inherit its runtime; precedence Agent > Template > KubeadpConfig, website/docs/operator-guide/sandbox-and-pod-security.md:83)",
    },
]

# Pairs of two values of the list above that the product refuses, each with
# the rule in the code that refuses it. A case must show the refusal.
FORBIDDEN_PAIRS = [
    {
        "pair": ["hosts=jobs", "remote-control=on"],
        "rule": "an agent that hosts only jobs has no sessions to control: session create is refused",
        "source": "internal/controller/agent_hosts.go EffectiveHosts + agentsession create host check",
    },
    {
        "pair": ["hosts=jobs", "session-share=on"],
        "rule": "a share link opens a session; the agent must host sessions first",
        "source": "internal/controller/agent_hosts.go EffectiveHosts + agentsession create host check",
    },
    {
        "pair": ["persistence=off", "deletion-policy=Delete"],
        "rule": "a deletion policy only exists on a persisted agent; without persistence the CRD carries none",
        "source": "charts/kubeadp/crds/kubeadp.io_agents.yaml persistence.sessions/workspace.deletionPolicy (nested under persistence)",
    },
    {
        "pair": ["persistence=off", "deletion-policy=Retain"],
        "rule": "a deletion policy only exists on a persisted agent; without persistence the CRD carries none",
        "source": "charts/kubeadp/crds/kubeadp.io_agents.yaml persistence.sessions/workspace.deletionPolicy (nested under persistence)",
    },
    {
        "pair": ["persistence=off", "deletion-policy=Orphan"],
        "rule": "a deletion policy only exists on a persisted agent; without persistence the CRD carries none",
        "source": "charts/kubeadp/crds/kubeadp.io_agents.yaml persistence.sessions/workspace.deletionPolicy (nested under persistence)",
    },
    {
        "pair": ["sandbox=off", "sandbox-access=ro"],
        "rule": "grants require sandbox=true; read-only paths without a sandbox are refused",
        "source": "charts/kubeadp/crds/kubeadp.io_jobs.yaml CEL grants-require-sandbox",
    },
    {
        "pair": ["sandbox=off", "sandbox-access=rw"],
        "rule": "grants require sandbox=true; writable paths without a sandbox are refused",
        "source": "charts/kubeadp/crds/kubeadp.io_jobs.yaml CEL grants-require-sandbox",
    },
    {
        "pair": ["sandbox=off", "sandbox-access=grants"],
        "rule": "grants require sandbox=true; path grants without a sandbox are refused",
        "source": "charts/kubeadp/crds/kubeadp.io_jobs.yaml CEL grants-require-sandbox",
    },
]


def all_values():
    """'<dim>=<value>' for every dimension value of the list."""
    out = []
    for d in DIMENSIONS:
        for v in d["values"]:
            out.append("%s=%s" % (d["name"], v["value"]))
    return sorted(out)


def forbidden_pairs():
    """Frozen sets of the refused pairs (value ids as in all_values())."""
    return {frozenset(p["pair"]) for p in FORBIDDEN_PAIRS}


def allowed_pairs():
    """Every cross-dimension pair of values the list allows (a < b)."""
    vals = all_values()
    forb = forbidden_pairs()
    out = []
    for i, a in enumerate(vals):
        da = a.split("=", 1)[0]
        for b in vals[i + 1:]:
            db = b.split("=", 1)[0]
            if da == db or frozenset((a, b)) in forb:
                continue
            out.append(a + "+" + b)
    return sorted(out)


def _get_path(spec, path):
    cur = spec
    for part in path.split("."):
        if not isinstance(cur, dict) or part not in cur:
            return None
        cur = cur[part]
    return cur


def _normalize(name, value):
    if value is None:
        return None
    if name == "engine":
        return value
    if name == "hosts":
        items = [h for h in (value or []) if h in ("jobs", "sessions")]
        if len(items) == 2:
            return "both"
        return items[0] if items else None
    if name in ("persistence", "standby", "sandbox"):
        return "on" if value else "off"
    if name == "suspend":
        return "true" if value else "false"
    if name == "settings-source":
        return "template" if isinstance(value, dict) and value else "own"
    if name == "repository":
        return "named" if value else "project-default"
    if name == "contexts-count":
        n = len(value or [])
        return "none" if n == 0 else ("one" if n == 1 else "several")
    if name == "quota-mode":
        return value if isinstance(value, str) else None
    if name == "remote-control":
        return "off" if value else "on"
    if name in ("session-share", "memory", "compaction-before-retry"):
        if isinstance(value, dict):
            return "on" if value.get("enabled", True) else "off"
        return "on" if value else "off"
    if name == "access-of-run":
        return "with" if value else "without"
    if name == "tools":
        return "on" if any(value.get(k) for k in ("mcpServers", "skills", "plugins")) else "off"
    if name == "sandbox-access":
        if not value:
            return "none"
        if isinstance(value, dict):
            ro = bool(value.get("roPaths"))
            rw = bool(value.get("rwPaths"))
            if ro and rw:
                return "grants"
            if ro:
                return "ro"
            if rw:
                return "rw"
            return "grants"
        return "grants"
    if name == "jobs-per-agent":
        try:
            return "one" if int(value) <= 1 else "several"
        except (TypeError, ValueError):
            return None
    if name == "repo-visibility":
        return "private" if value else "public"
    if name == "compaction":
        # A custom worker.compaction is a non-empty object; a default one
        # (field absent) is not recorded - defaults are proven by the
        # crd_default surfaces instead.
        return "custom" if isinstance(value, dict) and value else None
    if name in ("cron-concurrency", "deletion-policy", "caller", "caller-role", "runtime"):
        return value if isinstance(value, str) else None
    return None


# spec path (relative to spec) per dimension for single-object extraction.
_EXTRACT_PATHS = {
    "engine": "engine",
    "hosts": "hosts",
    "persistence": "persistence",
    "suspend": "suspend",
    "standby": "standby",
    "settings-source": "templateRef",
    "sandbox": "sandbox",
    "repository": "repository",
    "contexts-count": "contexts",
    "access-of-run": "access",
    "quota-mode": "quota.provider.enforcement",
    "remote-control": "suspended",
    "session-share": "share.enabled",
    "tools": None,  # checked over several keys
    "sandbox-access": "grants",
    "compaction": "compaction",
    "compaction-before-retry": "compaction.beforeRetry",
    "memory": "hindsight",
    "jobs-per-agent": "maxConcurrentJobs",
    "cron-concurrency": "concurrencyPolicy",
    "runtime": "podSpec.runtimeClassName",
}


# Effective values of an ABSENT field: a run whose object does not name the
# field still runs with the product's default for it, so the pair recording
# must see that value (the crd_default surfaces prove the schema defaults
# themselves; this is about the run's effective configuration).
ABSENT_DEFAULTS = {
    # agent_controller.go:1788 (standby nil clears the idle timer)
    "standby": "off",
    # template_merge.go (no templateRef: the Agent's own settings)
    "settings-source": "own",
    # job_project.go (no spec.repository: the project default repository)
    "repository": "project-default",
    # no spec.contexts: no context items
    "contexts-count": "none",
    # no spec.access: the run carries no extra roles
    "access-of-run": "without",
    # agentsession spec.suspended absent: remote control stays on
    "remote-control": "on",
    # no spec.share: sharing disabled
    "session-share": "off",
    # server_builder.go:316,336 (no compaction config rendered)
    "compaction": "default",
    # charts/kubeadp/crds spec.quota.provider.enforcement default Warn
    "quota-mode": "Warn",
    # no spec.grants: no sandbox paths or grants
    "sandbox-access": "none",
    # no fault scenario: the run is fault-free (the common world)
    "fault": "none",
    # no spec.podSpec.runtimeClassName: the cluster default runtime runs the pod
    "runtime": "default",
}


def extract(obj):
    """Dimension values visible on ONE object (single-object view)."""
    kind = (obj or {}).get("kind", "")
    spec = (obj or {}).get("spec") or {}
    out = {}
    for d in DIMENSIONS:
        if d["kinds"] and kind not in d["kinds"]:
            continue
        name = d["name"]
        if name in ("caller", "caller-role"):
            continue
        if name == "repo-visibility":
            repos = spec.get("repos") or []
            val = _normalize(name, any(
                ((r or {}).get("git") or {}).get("secretRef") for r in repos))
        elif name == "tools":
            raw = {k: spec.get(k) for k in ("mcpServers", "skills", "plugins")}
            val = _normalize(name, raw)
        elif name == "deletion-policy":
            pol = _get_path(spec, "persistence.sessions.deletionPolicy") or _get_path(spec, "persistence.workspace.deletionPolicy") or _get_path(spec, "persistence.deletionPolicy")
            val = pol
        else:
            p = _EXTRACT_PATHS.get(name)
            if p is None:
                continue
            val = _normalize(name, _get_path(spec, p))
        if val is None and name in ABSENT_DEFAULTS:
            val = ABSENT_DEFAULTS[name]
        if val is not None:
            out[name] = val
    return out


def merge_run(workload, agent=None, project=None):
    """Merged dimension view of ONE run: the Job/AgentSession plus its Agent
    and the Project. The run's own settings win; agent and project fill in."""
    merged = {}
    for obj in (project, agent, workload):
        if not obj:
            continue
        merged.update(extract(obj))
    # Defaults only the whole run resolves (no single object carries them):
    # memory falls back to the worker's built-in off when neither the job,
    # the project nor the agent pins hindsight (internal/controller/
    # hindsight.go:82-88, src/kubeadp-agent/src/core/config.rs:616); the
    # concurrency default is the worker's built-in 3 (config.rs:33) while
    # the controller itself treats an absent maxConcurrentJobs as
    # unlimited (internal/controller/job_scheduling.go:160-167).
    for name, value in MERGE_DEFAULTS.items():
        merged.setdefault(name, value)
    return {k: v for k, v in merged.items() if v is not None}


MERGE_DEFAULTS = {
    "memory": "off",
    "jobs-per-agent": "several",
}


# Values the settings sweep can actually put on a stored object (an absent
# field still yields its effective default through ABSENT_DEFAULTS above, so
# the "off"/default values are recorded from real runs, not drawn as explicit
# slots where the schema has no distinct empty value).
SETTABLE = {
    "engine": ("opencode", "claude-code", "antigravity"),
    "hosts": ("jobs", "sessions", "both"),
    "persistence": ("on", "off"),
    "deletion-policy": ("Delete", "Retain", "Orphan"),
    "suspend": ("true", "false"),
    "standby": ("on",),
    "settings-source": ("template",),
    "sandbox": ("on", "off"),
    "repository": ("named",),
    "repo-visibility": ("private", "public"),
    "contexts-count": ("none", "one", "several"),
    "access-of-run": ("with", "without"),
    "quota-mode": ("Strict", "Warn", "Audit", "Off"),
    "remote-control": ("on", "off"),
    "session-share": ("on", "off"),
    "tools": ("on", "off"),
    "sandbox-access": ("none", "ro", "rw", "grants"),
    "compaction": ("custom",),
    "compaction-before-retry": ("on", "off"),
    "memory": ("on", "off"),
    "jobs-per-agent": ("one", "several"),
    "cron-concurrency": ("Allow", "Forbid", "Replace"),
    "caller": ("rest",),
    "caller-role": ("admin", "operator", "namespace-scoped", "custom-rules"),
    # The fault dimension: the world's run executes a fault scenario of the
    # mock's scenario table (model/rows/agents.py FAULTS); the table entry
    # is the world's expected outcome. Absent = "none" = the run is
    # fault-free.
    "fault": ("f_slow_5", "f_slow_20", "f_slow_40", "f_large_answer",
              "f_empty_answer", "f_500", "f_503", "f_401",
              "f_unknown_model", "f_429", "f_429_retryafter",
              "f_stream_cut", "f_broken_json"),
    # The plan may draw runtime=gvisor slots, but spec_patch has no runtime
    # field: the runner strips "runtime" from plan slots, and the pass runtime
    # reaches the object through the harness (the default pass leaves the
    # field absent, the gvisor pass injects it into every applied Agent), so
    # every other dimension of every slot is proven on both runtimes.
    "runtime": ("gvisor",),
}

# The settings that change how a run is built; the catalogue takes all
# allowed triples of their values (the "triples of core settings" points).
# One place: the universe (coverage.py) and the recorder (a run proves the
# triples it carried) both build on this tuple.
CORE = ("engine", "hosts", "persistence", "sandbox", "sandbox-access",
        "access-of-run", "settings-source", "memory", "repository")


def triples_of(dims):
    """The core-setting triples a set of dimension values carries: every
    three of CORE that are present, 'name=value' joined by ' + ' in CORE
    order -- the same strings the catalogue's 'triples of core settings'
    universe is built from, so a run proves exactly the points it carried.
    """
    from itertools import combinations

    return [" + ".join("%s=%s" % (n, dims[n]) for n in names)
            for names in combinations(CORE, 3) if all(n in dims for n in names)]


_TEMPLATE_NAME = "__TEMPLATE__"


def spec_patch(kind: str, slot: dict) -> dict:
    """Spec fields that put the slot's dimension values onto ONE object.

    The sweep journey applies these patches to the Project, AgentTemplate,
    Agent, Job, AgentSession and CronJob it creates, so the stored objects
    carry the drawn values and the recorder pairs them.
    """
    patch: dict = {}

    def put(path, value):
        cur = patch
        parts = path.split(".")
        for part in parts[:-1]:
            cur = cur.setdefault(part, {})
        cur[parts[-1]] = value

    if kind == "Agent":
        if "engine" in slot:
            put("engine", slot["engine"])
        if "hosts" in slot:
            h = slot["hosts"]
            put("hosts", ["jobs", "sessions"] if h == "both" else [h])
        if "persistence" in slot:
            d = slot.get("deletion-policy", "Delete")
            if slot["persistence"] == "on":
                put("persistence.sessions.deletionPolicy", d)
                put("persistence.workspace.deletionPolicy", d)
            else:
                put("persistence", {})
        elif "deletion-policy" in slot:
            put("persistence.sessions.deletionPolicy", slot["deletion-policy"])
        if "standby" in slot and slot["standby"] == "on":
            put("standby.idleTimeout", "8h")
        if "suspend" in slot:
            put("suspend", slot["suspend"] == "true")
        if "settings-source" in slot and slot["settings-source"] == "template":
            put("templateRef.name", _TEMPLATE_NAME)
        if "quota-mode" in slot:
            put("quota.provider.enforcement", slot["quota-mode"])
        if "compaction" in slot and slot["compaction"] == "custom":
            put("compaction.keepTokens", 1000)
            put("compaction.thresholdTokens", 2000)
        if "jobs-per-agent" in slot:
            put("maxConcurrentJobs",
                1 if slot["jobs-per-agent"] == "one" else 2)
        if "tools" in slot and slot["tools"] == "on":
            put("plugins", [{"name": "plan-plugin",
                             "target": "server"}])
    if kind == "Project":
        if "repo-visibility" in slot:
            git = {"repository": "https://git.example/org/repo-a.git"}
            if slot["repo-visibility"] == "private":
                git["secretRef"] = {"name": "sys-plan-repo-sec"}
            patch["repos"] = [{"name": "repo-a", "git": git}]
        if "tools" in slot:
            patch["mcpServers"] = ([{"name": "m1",
                                     "package": "example/plan-mcp"}]
                                   if slot["tools"] == "on" else [])
    if kind in ("Job", "AgentSession"):
        if "sandbox" in slot:
            put("sandbox", slot["sandbox"] == "on")
        if "repository" in slot and slot["repository"] == "named":
            patch["repository"] = "repo-a"
        if kind == "Job" and "contexts-count" in slot:
            n = {"none": 0, "one": 1, "several": 2}[slot["contexts-count"]]
            patch["contexts"] = [{"type": "Text", "name": "c%d" % (i + 1),
                                  "text": "ctx %d" % i} for i in range(n)]
        if kind in ("Job", "AgentSession") and "memory" in slot:
            put("hindsight.enabled", slot["memory"] == "on")
        if kind == "Job" and "compaction-before-retry" in slot:
            put("compaction.beforeRetry",
                slot["compaction-before-retry"] == "on")
        if "sandbox-access" in slot and slot.get("sandbox", "off") == "on":
            sa = slot["sandbox-access"]
            g = {}
            if sa in ("ro", "grants"):
                g["roPaths"] = ["/data"]
            if sa in ("rw", "grants"):
                g["rwPaths"] = ["/work"]
            patch["grants"] = g
        if kind == "AgentSession":
            if "access-of-run" in slot:
                patch["access"] = ({"roles": [{"kind": "Role",
                                               "name": "view"}]}
                                   if slot["access-of-run"] == "with" else {})
            if "remote-control" in slot:
                put("suspended", slot["remote-control"] == "off")
            if "session-share" in slot:
                put("share.enabled", slot["session-share"] == "on")
    if kind == "CronJob":
        if "cron-concurrency" in slot:
            patch["concurrencyPolicy"] = slot["cron-concurrency"]
        if "suspend" in slot:
            put("suspend", slot["suspend"] == "true")
    return patch
