# Copyright Contributors to the kubeadp project
"""Where the operator delivers each live field's value to the running system.

For every CRD spec field this area owns, :func:`place_for` names the **place**
the product carries the value to when it applies the field, and how the value
is converted on the way.  A place is one of a small fixed set of kinds, each
with its own probe (see ``live_probes.py``) that reads the value back from
there -- in the running pod or in an object the controller made, never from the
object that was written.

The carriers come from the operator code: the agent server pod is built by
``server_builder.go`` / ``pod_builder.go`` / ``orchestrator.go``; the
orchestrator's ``config.json`` (mounted at ``/etc/agent-orchestrate/config.json``)
carries the supervisor and engine-terms fields; contexts, repos and skills are
delivered as mounts; credentials as secrets/volumes; the pod template carries
image, args, env, resources and runtime.

A field with no such place is **behaviour**: its value is acted on by the
controller (scheduling, quota, standby, compaction, A2A policy) rather than
carried to a static place, so it is proven by the area's scenarios instead of a
field probe.  AgentTemplate, KubeadpConfig and Project values arrive at the
AGENT (merged by ``template_merge.go`` / ``agentDefaults`` / the project
controller), and the Agent's own value wins.

This module is a data table only: it registers no rows or probes, so importing
it (via ``contract.load()``) is harmless.
"""
from __future__ import annotations

# place kinds -- each has exactly one probe in live_probes.py.
ENV = "env"                 # an environment variable of the running pod
ARG = "arg"                 # a container argument of the running pod
CONFIG_FILE = "config_file" # a key in a file mounted in the pod
MOUNT = "mount"             # a file / directory present in the pod
DEPLOYMENT = "deployment"   # a field of the agent Deployment
SECRET = "secret"           # a field of a Secret the controller made
CONFIGMAP = "configmap"     # a field of a ConfigMap the controller made
BINDING = "binding"         # a field of a Role/ClusterRoleBinding
EXTERNALSECRET = "externalsecret"  # a field of an ExternalSecret
DAEMON = "daemon_answer"    # a field of the agent daemon's REST answer
CA_BUNDLE = "ca_bundle"     # the env var path + the mounted certificate file
ADD_DIR = "add_dir"         # an --add-dir argument of the engine
MCP = "mcp"                 # an entry of the plugin-init container's packages
BEHAVIOUR = "behaviour"     # no static place; proven by scenarios

# (place_kind, place_name, conversion).  The prefixes below the spec are matched
# longest-first per kind.  A field not matched is BEHAVIOUR.
_A = (
    ("workspaceDir",                 ENV, "AGENT_RUN_WORKSPACE_ROOT", None),
    ("engine",                       ENV, "AGENT_RUN_DEFAULT_ENGINE", None),
    ("port",                         ENV, "AGENT_RUN_API_LISTEN", "0.0.0.0:<port>"),
    ("hosts",                        ENV, "HOSTS", "comma-joined"),
    ("stateRoot",                    ENV, "AGENT_RUN_STATE_ROOT", None),
    ("persistence",                  MOUNT, "session workspace", "mount when on"),
    ("hindsight.bank",               ENV, "AGENT_RUN_HINDSIGHT_BANK", None),
    ("hindsight.tag",                ENV, "AGENT_RUN_HINDSIGHT_TAG", None),
    ("hindsight.saveAtEnd",          ENV, "AGENT_RUN_HINDSIGHT_AUTO_RETAIN", "strconv(bool)"),
    ("hindsight.apiKey",             SECRET, "hindsight api key", "env AGENT_RUN_HINDSIGHT_API_KEY"),
    ("hindsight",                    ENV, "AGENT_RUN_HINDSIGHT_*", None),
    ("proxy.http",                   ENV, "HTTP_PROXY", None),
    ("proxy.https",                  ENV, "HTTPS_PROXY", None),
    ("proxy.noProxy",                ENV, "NO_PROXY", None),
    ("caBundle",                     CA_BUNDLE, "CUSTOM_CA_CERT_PATH", "env + volume mount"),
    ("otel.endpoint",                ENV, "OTEL_EXPORTER_OTLP_ENDPOINT", None),
    ("otel.headers",                 ENV, "OTEL_EXPORTER_OTLP_HEADERS", None),
    ("otel.resourceAttributes",      ENV, "OTEL_RESOURCE_ATTRIBUTES", "csv"),
    ("otel.recordContent",           ENV, "OTEL_INSTRUMENTATION_GENAI_CAPTURE_MESSAGE_CONTENT", "true/false"),
    ("image",                        DEPLOYMENT, "containers[0].image", None),
    ("kubeadpImage",                 DEPLOYMENT, "containers[0].image", "defaulted"),
    ("podSpec.resources",            DEPLOYMENT, "containers[0].resources", None),
    ("podSpec.securityContext",      DEPLOYMENT, "pod.spec.securityContext", None),
    ("podSpec.runtimeClassName",     DEPLOYMENT, "pod.spec.runtimeClassName", None),
    ("podSpec.initContainerOverrides", DEPLOYMENT, "pod.spec.initContainers", None),
    ("engineTerms.dataSharing",      CONFIG_FILE, "config.json#engineTerms.dataSharing", None),
    ("orchestrator.supervisor.heartbeatIntervalSecs", CONFIG_FILE, "config.json#heartbeatIntervalSecs", None),
    ("orchestrator.supervisor.staleHeartbeatSecs",    CONFIG_FILE, "config.json#staleHeartbeatSecs", None),
    ("orchestrator.supervisor.shutdownGraceSecs",     CONFIG_FILE, "config.json#shutdownGraceSecs", None),
    ("orchestrator.supervisor.defaultSandbox",        CONFIG_FILE, "config.json#defaultSandbox", None),
    ("credentials",                  SECRET, "credential secretRef", "env/volume buildCredentials"),
    ("credentials[]",                SECRET, "credential secretRef", "env/volume buildCredentials"),
    ("repos",                        MOUNT, "workspace contexts <repo>", "git clone"),
    ("repos[]",                      MOUNT, "workspace contexts <repo>", "git clone"),
    ("skills",                       MOUNT, "/skills/<name>", "git clone"),
    ("skills[]",                     MOUNT, "/skills/<name>", "git clone"),
    ("configRef",                    CONFIGMAP, "configRef configMap", None),
    ("config",                       CONFIGMAP, "inline config configMap", None),
    ("instructions",                 CONFIGMAP, "instructions configMap", None),
    ("externalSecrets",              EXTERNALSECRET, "ExternalSecret", None),
    ("externalSecrets[]",            EXTERNALSECRET, "ExternalSecret", None),
    ("access.roles",                 BINDING, "RoleBinding", None),
    ("plugins",                      MOUNT, "plugin dir", "plugin-init"),
    ("plugins[]",                    MOUNT, "plugin dir", "plugin-init"),
    ("extraPorts",                   DEPLOYMENT, "containers[0].ports", None),
    ("extraPorts[]",                 DEPLOYMENT, "containers[0].ports", None),
    ("imagePullSecrets",             DEPLOYMENT, "imagePullSecrets", None),
    ("imagePullSecrets[]",           DEPLOYMENT, "imagePullSecrets", None),
    ("podSpec",                      DEPLOYMENT, "pod.spec", None),
    ("podSpec.annotations",          DEPLOYMENT, "metadata.annotations", None),
    ("podSpec.labels",               DEPLOYMENT, "metadata.labels", None),
    ("podSpec.lifecycle",            DEPLOYMENT, "containers[0].lifecycle", None),
    ("podSpec.podSecurityContext",   DEPLOYMENT, "pod.spec.securityContext", None),
    ("podSpec.scheduling",           DEPLOYMENT, "pod.spec", None),
    ("podSpec.systemContainers",     DEPLOYMENT, "pod.spec.initContainers", None),
    ("podSpec.affinity",             DEPLOYMENT, "affinity", None),
    ("podSpec.tolerations",          DEPLOYMENT, "tolerations", None),
    ("podSpec.nodeSelector",         DEPLOYMENT, "nodeSelector", None),
    ("podSpec.extraEnv",             ENV, "extraEnv", None),
    ("podSpec.extraEnv[]",           ENV, "extraEnv", None),
    ("podSpec.extraVolumes",         DEPLOYMENT, "volumes", None),
    ("podSpec.extraVolumes[]",       DEPLOYMENT, "volumes", None),
    ("podSpec.extraVolumeMounts",    DEPLOYMENT, "containers[0].volumeMounts", None),
    ("podSpec.extraVolumeMounts[]",  DEPLOYMENT, "containers[0].volumeMounts", None),
    ("podSpec.extraContainers",      DEPLOYMENT, "containers", None),
    ("maxConcurrentJobs",            CONFIG_FILE, "config.json#maxConcurrentJobs", None),
    ("profile",                      ENV, "KUBEADP_PROFILE", None),
    ("quota",                        CONFIG_FILE, "config.json#quota", None),
    ("standby",                      CONFIG_FILE, "config.json#standby", None),
    ("updatePolicy",                 CONFIG_FILE, "config.json#updatePolicy", None),
    ("teamRef",                      ENV, "KUBEADP_TEAM", None),
    ("templateRef",                  DEPLOYMENT, "metadata.labels", None),
    ("projectRef",                   ENV, "KUBEADP_PROJECT", None),
    ("podSpec.serviceAccountName",   DEPLOYMENT, "serviceAccountName", None),
    ("podSpec.priorityClassName",    DEPLOYMENT, "priorityClassName", None),
    ("podSpec.dnsPolicy",            DEPLOYMENT, "dnsPolicy", None),
    ("podSpec.dnsConfig",            DEPLOYMENT, "dnsConfig", None),
    ("podSpec.hostAliases",          DEPLOYMENT, "hostAliases", None),
    ("podSpec.topologySpreadConstraints", DEPLOYMENT, "topologySpreadConstraints", None),
    ("podSpec.schedulerName",        DEPLOYMENT, "schedulerName", None),
    ("podSpec.terminationGracePeriodSeconds", DEPLOYMENT, "terminationGracePeriodSeconds", None),
    ("podSpec.podAnnotations",       DEPLOYMENT, "metadata.annotations", None),
    ("podSpec.podLabels",            DEPLOYMENT, "metadata.labels", None),
    ("orchestrator",                 CONFIG_FILE, "config.json#orchestrator", None),
    ("sessions",                     CONFIG_FILE, "config.json#sessions", None),
    ("worker",                       CONFIG_FILE, "config.json#worker", None),
    ("compaction",                   CONFIG_FILE, "config.json#compaction", None),
    ("engineTerms",                  CONFIG_FILE, "config.json#engineTerms", None),
    ("proxy",                        ENV, "HTTP_PROXY", None),
    ("hosts[]",                      ENV, "HOSTS", "comma-joined"),
    ("projects",                     MOUNT, "workspace/<project>", None),
    ("projects[]",                   MOUNT, "workspace/<project>", None),
    ("suspend",                      DEPLOYMENT, "spec.replicas", "0 when true"),
    ("replicas",                     DEPLOYMENT, "spec.replicas", None),
)

_J = (
    ("model",         DAEMON, "run model", None),
    ("effort",        DAEMON, "run effort", None),
    ("contexts",      MOUNT, "context mount", "context-init"),
    ("contexts[]",    MOUNT, "context mount", "context-init"),
    ("skills",        MOUNT, "/skills/<name>", "git clone"),
    ("skills[]",      MOUNT, "/skills/<name>", "git clone"),
    ("addDirs",       ADD_DIR, "engine --add-dir", None),
    ("addDirs[]",     ADD_DIR, "engine --add-dir", None),
    ("credentials",   SECRET, "credential secretRef", "env/volume"),
    ("credentials[]", SECRET, "credential secretRef", "env/volume"),
    ("grants",        ENV, "KUBEADP_SANDBOX_RO_PATHS", "roPaths"),
    ("hindsight",     ENV, "AGENT_RUN_HINDSIGHT_*", None),
    ("proxy",         ENV, "HTTP_PROXY", None),
    ("instructions",  CONFIGMAP, "instructions configMap", None),
    ("mcpServers",    MCP, "plugin-init PLUGIN_PACKAGES", "delivered to the run"),
    ("mcpServers[]",  MCP, "plugin-init PLUGIN_PACKAGES", "delivered to the run"),
    ("access.roles",  BINDING, "RoleBinding", None),
    ("gitRef",        MOUNT, "job worktree", "git checkout"),
    ("repository",    MOUNT, "job worktree", "git checkout"),
    ("fromPatch",     MOUNT, "job worktree", "git apply"),
    ("fromWorktree",  MOUNT, "job worktree", "git worktree"),
    ("sandbox",       CONFIG_FILE, "config.json#sandbox", None),
    ("compaction",    CONFIG_FILE, "config.json#compaction", None),
    ("plan",          CONFIG_FILE, "config.json#plan", None),
    ("stallPolicy",   CONFIG_FILE, "config.json#stallPolicy", None),
    ("timeout",       CONFIG_FILE, "config.json#timeout", None),
    ("maxRuntime",    CONFIG_FILE, "config.json#maxRuntime", None),
    ("access",          BINDING, "RoleBinding", None),
    ("actionRequests",  DAEMON, "job actions", None),
    ("actionRequests[]", DAEMON, "job actions", None),
    ("agentRef",        ENV, "KUBEADP_AGENT_NAME", None),
    ("description",     MOUNT, "job worktree", "job.md"),
    ("displayName",     DAEMON, "job displayName", None),
    ("project",         MOUNT, "workspace/<project>", None),
    ("printTimeout",    CONFIG_FILE, "config.json#printTimeout", None),
)

_K = (  # KubeadpConfig: cluster-wide defaults and runtime configuration
    ("agentDefaults",  ENV, "agent defaults", "merged into the Agent"),
    ("workerDefaults", CONFIG_FILE, "config.json#worker", None),
    ("jobDefaults",    CONFIG_FILE, "config.json#jobDefaults", None),
    ("proxy",          ENV, "HTTP_PROXY", None),
    ("observability",  ENV, "OTEL_EXPORTER_OTLP_ENDPOINT", None),
    ("a2a",            CONFIG_FILE, "config.json#a2a", None),
    ("cleanup",        CONFIG_FILE, "config.json#cleanup", None),
    ("clusterDomain",  ENV, "KUBEADP_CLUSTER_DOMAIN", None),
    ("systemImage",    DEPLOYMENT, "containers[0].image", None),
)

_P = (  # Project: repos/skills/contexts/secrets/plugins/grants/hindsight delivered to attached agents
    ("repos",             MOUNT, "workspace contexts <repo>", "git clone"),
    ("repos[]",           MOUNT, "workspace contexts <repo>", "git clone"),
    ("skills",            MOUNT, "/skills/<name>", "git clone"),
    ("skills[]",          MOUNT, "/skills/<name>", "git clone"),
    ("contexts",          MOUNT, "context mount", "context-init"),
    ("contexts[]",        MOUNT, "context mount", "context-init"),
    ("mcpServers",        MCP, "plugin-init PLUGIN_PACKAGES", "delivered to the run"),
    ("mcpServers[]",      MCP, "plugin-init PLUGIN_PACKAGES", "delivered to the run"),
    ("credentials",       SECRET, "credential secretRef", "env/volume buildCredentials"),
    ("credentials[]",     SECRET, "credential secretRef", "env/volume buildCredentials"),
    ("externalSecrets",   EXTERNALSECRET, "ExternalSecret", None),
    ("externalSecrets[]", EXTERNALSECRET, "ExternalSecret", None),
    ("plugins",           MOUNT, "plugin dir", "plugin-init"),
    ("plugins[]",         MOUNT, "plugin dir", "plugin-init"),
    ("instructions",      CONFIGMAP, "instructions configMap", None),
    ("grants",            ENV, "KUBEADP_SANDBOX_RO_PATHS", "roPaths"),
    ("hindsight",         ENV, "AGENT_RUN_HINDSIGHT_*", None),
    ("description",       CONFIGMAP, "project description", None),
    ("displayName",       CONFIGMAP, "project displayName", None),
)

_T = (  # A2APolicy: the daemon enforces the rules
    ("rules", DAEMON, "a2a policy rules", None),
    ("rules[]", DAEMON, "a2a policy rules", None),
)

_S = (  # AgentSession: run settings delivered to orchestrator config/mounts/env
    ("model",               DAEMON, "session model", None),
    ("contexts",            MOUNT, "session context mount", None),
    ("contexts[]",          MOUNT, "session context mount", None),
    ("skills",              MOUNT, "/skills/<name>", "git clone"),
    ("skills[]",            MOUNT, "/skills/<name>", "git clone"),
    ("credentials",         SECRET, "credential secretRef", None),
    ("credentials[]",       SECRET, "credential secretRef", None),
    ("grants",              ENV, "KUBEADP_SANDBOX_RO_PATHS", "roPaths"),
    ("hindsight",           ENV, "AGENT_RUN_HINDSIGHT_*", None),
    ("instructions",        CONFIGMAP, "instructions configMap", None),
    ("mcpServers",          MCP, "plugin-init PLUGIN_PACKAGES", "delivered to the run"),
    ("mcpServers[]",        MCP, "plugin-init PLUGIN_PACKAGES", "delivered to the run"),
    ("access.roles",        BINDING, "RoleBinding", None),
    ("repo",                MOUNT, "session workdir repo", "git clone"),
    ("repository",          MOUNT, "session workdir repo", "git clone"),
    ("baseBranch",          MOUNT, "session workdir repo", "git clone"),
    ("sandbox",             CONFIG_FILE, "config.json#sessions.sandbox", None),
    ("claudeArgs",          CONFIG_FILE, "config.json#sessions.claudeArgs", None),
    ("claudeArgs[]",        CONFIG_FILE, "config.json#sessions.claudeArgs", None),
    ("remoteControl",       CONFIG_FILE, "config.json#sessions.remoteControl", None),
    ("remoteName",          CONFIG_FILE, "config.json#sessions.remoteName", None),
    ("sessionId",           CONFIG_FILE, "config.json#sessions.sessionId", None),
    ("acceptTerms",         CONFIG_FILE, "config.json#sessions.acceptTerms", None),
    ("maxCrashes",          CONFIG_FILE, "config.json#sessions.maxCrashes", None),
    ("crashWindowSecs",     CONFIG_FILE, "config.json#sessions.crashWindowSecs", None),
    ("failedCooldownSecs",  CONFIG_FILE, "config.json#sessions.failedCooldownSecs", None),
    ("hangTimeoutSecs",     CONFIG_FILE, "config.json#sessions.hangTimeoutSecs", None),
    ("killGraceSecs",       CONFIG_FILE, "config.json#sessions.killGraceSecs", None),
    ("access",              BINDING, "RoleBinding", None),
    ("agentRef",            ENV, "KUBEADP_AGENT_NAME", None),
    ("displayName",         DAEMON, "session displayName", None),
    ("project",             MOUNT, "workspace/<project>", None),
    ("share",               CONFIG_FILE, "config.json#sessions.share", None),
    ("suspended",           CONFIG_FILE, "config.json#sessions.suspended", None),
    ("readinessPollSecs",   CONFIG_FILE, "config.json#sessions.readinessPollSecs", None),
)

_TEAM = (  # Team: metadata and A2A toggle reflected on the team REST surface
    ("displayName", DAEMON, "team displayName", "now"),
    ("description", DAEMON, "team description", "now"),
    ("a2a", DAEMON, "team a2a.enabled", "now"),
)

_TABLES = {
    "Agent": _A,
    "AgentTemplate": _A,
    "Job": _J,
    "KubeadpConfig": _K,
    "Project": _P,
    "A2APolicy": _T,
    "AgentSession": _S,
    "Team": _TEAM,
    "CronJob": (
        ("concurrencyPolicy",       CONFIG_FILE, "config.json#cronjob.concurrencyPolicy", None),
        ("jobTemplate",             DAEMON, "CronJob jobTemplate", "becomes a Job"),
        ("maxRetainedJobs",         CONFIG_FILE, "config.json#cronjob.maxRetainedJobs", None),
        ("schedule",                CONFIG_FILE, "config.json#cronjob.schedule", None),
        ("skipOnFailure",           CONFIG_FILE, "config.json#cronjob.skipOnFailure", None),
        ("startingDeadlineSeconds", CONFIG_FILE, "config.json#cronjob.startingDeadlineSeconds", None),
        ("suspend",                 CONFIG_FILE, "config.json#cronjob.suspend", None),
        ("timeZone",                CONFIG_FILE, "config.json#cronjob.timeZone", None),
    ),
}


def _prefix_of(point):
    ps = point.split(".")
    if not ps or ps[0] != "spec":
        return point
    if len(ps) < 2:
        return ""
    return ".".join(ps[1:])


def place_for(kind, point):
    """(place_kind, place_name, conversion) for a spec field point.

    Falls back to ``("behaviour", "", None)`` when no carrier is known.
    """
    tables = _TABLES.get(kind, ())
    body = _prefix_of(point)
    # a CronJob jobTemplate point behaves like a Job point below it, and a
    # KubeadpConfig agentDefaults point like the matching Agent point
    if kind == "CronJob" and body.startswith("jobTemplate.spec."):
        body = body[len("jobTemplate.spec."):]
        kind, tables = "Job", _J
    elif kind == "KubeadpConfig" and body.startswith("agentDefaults."):
        body = body[len("agentDefaults."):]
        kind, tables = "Agent", _A
    best = None
    for prefix, kind_p, name, conv in tables:
        if body == prefix or body.startswith(prefix + "."):
            if best is None or len(prefix) > len(best[0]):
                best = (prefix, kind_p, name, conv)
    if best is None:
        return (BEHAVIOUR, "", None)
    return (best[1], best[2], best[3])


def place_kind_for(kind, point):
    return place_for(kind, point)[0]


def with_place(kind, point):
    return place_kind_for(kind, point) != BEHAVIOUR
