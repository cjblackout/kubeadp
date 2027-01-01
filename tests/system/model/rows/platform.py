# Copyright Contributors to the kubeadp project
"""Platform area tables: chart values, isolation probes, upgrade.

Chart values (catalogue part "chart values", 228 entries)
----------------------------------------------------------
``CHART_VALUES`` is a table of ``(value, second, check, install, note)`` in
catalogue order:

- ``value``    the catalogue entry, e.g. ``controller.replicas``.
- ``second``   a second value, different from the default.
- ``check``    what the rendered chart object changes, as a machine spec
               interpreted by :func:`sweep` (see below).
- ``install``  True when the effect can only be seen on a live installation
               (the render proves only what the chart prints).
- ``note``     the human-readable effect: which object, what changes in it.

The check spec is a tuple; the first element names the kind:

- ``("field", kind, name, path, mode)``
  the rendered object of ``kind`` named ``name`` has the field at the dotted
  ``path`` (``[n]`` indexes supported) equal to ``f(value)``.
- ``("arg", kind, name, flag, mode)``
  the first container's arg starting with ``flag`` ends with ``f(value)``.
- ``("env", kind, name, var, mode)``
  the first container's env var ``var`` equals ``f(value)``.
- mode ``"lookup"`` takes a key after the mode: the field at ``path`` is a
  map and the row proves the named entry of it (the value's own entry).
- ``("cel", kind, name, path, "aud")``
  the string at ``path`` (a CEL expression) contains ``a == "value"``.
- ``("present", kind, name)`` / ``("absent", kind, name)``
  toggling the value renders (or removes) the object.
- ``("none",)``
  section or parent key: the effect is carried by the child rows; the
  coverage gate counts the parent from its covered children.

``mode`` maps the row's ``second`` onto the expected text:

- ``"echo"``   the value as-is (ints, bools and strings survive YAML).
- ``"str"``    helm-style ``str`` (``true``/``false`` for bools).
- ``"join"``   ``",".join(value)``.
- ``"concat"`` a list of parts following the row; ``{value}`` is the value,
  ``{value.a.b}`` a lookup into it, ``{app}`` the chart appVersion,
  ``{release}`` the sweep release name.

The sweep
---------
:func:`sweep` is the single program over the table.  It renders the chart
once with defaults and once per row with only that row's value set to its
second, extracts the documented effect from the rendered objects and records
it through ``ctx.prove("helm", value, seen, want)``.  A parent key is proven
by its children (the gate carries a parent from any covered descendant).

The rendered objects are not enough for every row: the rows with
``install=True`` need a live release to see the effect (for example the
replica count of a running Deployment).  The installation and upgrade
scenarios registered below (``@c.scenario``) perform those legs on a real
cluster; ``server_dry_run`` is their shared first step (apply the full
render with ``--dry-run=server``).

Isolation and upgrade
---------------------
The scenario lines of the areas ``isolation`` (90 points) and ``upgrade``
(36 points) are registered with ``@c.scenario`` in this same file (see the
functions below); each runs a world through the line and proves the exact
point string of ``model/scenarios.py``.
"""

import os
import re
import subprocess
import tempfile
from pathlib import Path

import yaml

import contract as c

REPO = Path(__file__).resolve().parents[4]
CHART = REPO / "charts" / "kubeadp"
RELEASE = "plat"
NAMESPACE = "plat-ns"
DEFAULT_AGENT_REPOSITORY = "ghcr.io/cjblackout/kubeadp-agent"
DEFAULT_AGENT_DIGEST = "sha256:212ebbad1e31a4c3eecc72a10c30c654bc502e04826ff1c5ce01b1626d659c68"
DEFAULT_CONTROLLER_REPOSITORY = "ghcr.io/cjblackout/kubeadp"


def app_version():
    return yaml.safe_load((CHART / "Chart.yaml").read_text())["appVersion"]


# ---------------------------------------------------------------------------
# The table (first 60 of 228, catalogue order)
# ---------------------------------------------------------------------------

CHART_VALUES = [
    ("agent",
     {"image": {"repository": DEFAULT_AGENT_REPOSITORY, "digest": DEFAULT_AGENT_DIGEST, "tag": "", "pullPolicy": "IfNotPresent"}},
     ("none",),
     False,
     "Section key of the default Agent image; the effect is carried by the agent.image children (the --default-agent-image= controller arg)."),
    ("agent.image",
     {"repository": "example.test/agent", "digest": "", "tag": "plat-agent-1", "pullPolicy": "IfNotPresent"},
     ("arg", "Deployment", "plat-kubeadp-controller", "--default-agent-image=", "concat", ["{value.repository}", ":", "{value.tag}"]),
     False,
     "Default image of every new Agent: repository@digest wins over repository:tag; an empty tag falls back to the chart appVersion; an explicit Agent.spec.kubeadpImage still overrides. Rendered into the controller --default-agent-image= arg."),
    ("agent.image.digest",
     "sha256:0000000000000000000000000000000000000000000000000000000000000000",
     ("arg", "Deployment", "plat-kubeadp-controller", "--default-agent-image=", "concat", [DEFAULT_AGENT_REPOSITORY, "@", "{value}"]),
     False,
     "Digest selection of the default Agent image; wins over the tag when both are set. Rendered into the controller --default-agent-image= arg."),
    ("agent.image.pullPolicy",
     "Never",
     ("none",),
     False,
     "No render site: the chart templates only read the pullPolicy of the controller, server, tracker and hook images, and no controller flag receives it. No observable effect in render or on an installed cluster; the Agent pod pull policy comes from Agent.spec.podSpec. Reported as a values entry without an effect."),
    ("agent.image.repository",
     "example.test/agent",
     ("arg", "Deployment", "plat-kubeadp-controller", "--default-agent-image=", "concat", ["{value}", "@", DEFAULT_AGENT_DIGEST]),
     False,
     "Repository of the default Agent image (the default digest stays selected). Rendered into the controller --default-agent-image= arg."),
    ("agent.image.tag",
     "plat-agent-1",
     ("arg", "Deployment", "plat-kubeadp-controller", "--default-agent-image=", "concat", [DEFAULT_AGENT_REPOSITORY, "@", DEFAULT_AGENT_DIGEST]),
     False,
     "Tag of the default Agent image; has no effect while a digest is set (the digest wins). The arg must stay the default digest reference."),
    ("commonAnnotations",
     {"plat.io/ann": "yes"},
     ("field", "Deployment", "plat-kubeadp-controller", "metadata.annotations", "echo"),
     False,
     "Annotations added to the metadata of every rendered object."),
    ("commonLabels",
     {"plat.io/lbl": "yes"},
     ("field", "Deployment", "plat-kubeadp-controller", "metadata.labels", "lookup", "plat.io/lbl"),
     False,
     "Labels added to the metadata of every rendered object (next to the chart's own labels)."),
    ("controller",
     {"enabled": True, "image": {"repository": DEFAULT_CONTROLLER_REPOSITORY, "pullPolicy": "IfNotPresent", "tag": ""}, "replicas": 1},
     ("none",),
     False,
     "Section key of the controller release; the effect is carried by the controller.* children."),
    ("controller.access",
     {"grantAny": False, "grantableRoles": [], "apiAudiences": []},
     ("none",),
     False,
     "Section key of the access-grant policy; the effect is carried by the controller.access.* children."),
    ("controller.access.apiAudiences",
     ["plat-issuer.example"],
     ("cel", "ValidatingAdmissionPolicy", "plat-kubeadp-a2a-tokenrequest", "spec.validations[1].expression", "aud"),
     False,
     "Extra audiences the controller may request Kubernetes API tokens for; each entry is allowed in the a2a-tokenrequest ValidatingAdmissionPolicy CEL (a == \"<audience>\"), rendered while server.enabled."),
    ("controller.access.grantAny",
     True,
     ("env", "Deployment", "plat-kubeadp-controller", "KUBEADP_ACCESS_GRANT_ANY", "str"),
     False,
     "When true the operator may bind any Role/ClusterRole and own any access rule; rendered into the controller env KUBEADP_ACCESS_GRANT_ANY."),
    ("controller.access.grantableRoles",
     ["plat-viewer", "plat-ns/plat-operator"],
     ("env", "Deployment", "plat-kubeadp-controller", "KUBEADP_ACCESS_GRANTABLE_ROLES", "join"),
     False,
     "Allow-list of roles the operator may bind when grantAny is false (plain name = ClusterRole, ns/name = Role of that namespace); rendered comma-joined into the controller env."),
    ("controller.affinity",
     {"nodeAffinity": {"requiredDuringSchedulingIgnoredDuringExecution": {"nodeSelectorTerms": [{"matchExpressions": [{"key": "plat.io/node", "operator": "In", "values": ["yes"]}]}]}}},
     ("field", "Deployment", "plat-kubeadp-controller", "spec.template.spec.affinity", "echo"),
     False,
     "Pod affinity of the controller pods."),
    ("controller.enabled",
     False,
     ("absent", "Deployment", "plat-kubeadp-controller"),
     False,
     "False removes the controller from the release (a server-only release, an extra dashboard next to the controller of another release)."),
    ("controller.image",
     {"repository": "example.test/kubeadp", "pullPolicy": "IfNotPresent", "tag": "plat-ctrl-1"},
     ("field", "Deployment", "plat-kubeadp-controller", "spec.template.spec.containers[0].image", "concat", ["{value.repository}", ":", "{value.tag}"]),
     False,
     "Image of the controller container (repository:tag, an empty tag falls back to the chart appVersion)."),
    ("controller.image.pullPolicy",
     "Never",
     ("field", "Deployment", "plat-kubeadp-controller", "spec.template.spec.containers[0].imagePullPolicy", "echo"),
     False,
     "Pull policy of the controller, tracker and hook containers (all of them read controller.image.pullPolicy)."),
    ("controller.image.repository",
     "example.test/kubeadp",
     ("field", "Deployment", "plat-kubeadp-controller", "spec.template.spec.containers[0].image", "concat", ["{value}", ":", "{app}"]),
     False,
     "Repository of the controller image; the default tag (the chart appVersion) stays selected."),
    ("controller.image.tag",
     "plat-ctrl-1",
     ("field", "Deployment", "plat-kubeadp-controller", "spec.template.spec.containers[0].image", "concat", [DEFAULT_CONTROLLER_REPOSITORY, ":", "{value}"]),
     False,
     "Tag of the controller image."),
    ("controller.leaderElection",
     {"leaseDuration": "120s", "renewDeadline": "90s", "retryPeriod": "10s"},
     ("none",),
     False,
     "Section key of the leader-election times; the effect is carried by the three children (one active controller per cluster)."),
    ("controller.leaderElection.leaseDuration",
     "120s",
     ("arg", "Deployment", "plat-kubeadp-controller", "--leader-elect-lease-duration=", "echo"),
     False,
     "Length of the controller leader lease; rendered into the controller args."),
    ("controller.leaderElection.renewDeadline",
     "90s",
     ("arg", "Deployment", "plat-kubeadp-controller", "--leader-elect-renew-deadline=", "echo"),
     False,
     "How long the leader may go without renewing before it stops; an API outage shorter than this is survived; rendered into the controller args."),
    ("controller.leaderElection.retryPeriod",
     "10s",
     ("arg", "Deployment", "plat-kubeadp-controller", "--leader-elect-retry-period=", "echo"),
     False,
     "How often the controller tries to renew or take the lease; rendered into the controller args."),
    ("controller.logLevel",
     "debug",
     ("arg", "Deployment", "plat-kubeadp-controller", "--log-level=", "echo"),
     False,
     "Minimum severity the controller emits (debug, info, warn, error); rendered into the controller args."),
    ("controller.nodeSelector",
     {"plat.io/node": "yes"},
     ("field", "Deployment", "plat-kubeadp-controller", "spec.template.spec.nodeSelector", "echo"),
     False,
     "Node selector of the controller pods."),
    ("controller.podSecurityContext",
     {"runAsNonRoot": False, "runAsUser": 1500, "seccompProfile": {"type": "RuntimeDefault"}},
     ("field", "Deployment", "plat-kubeadp-controller", "spec.template.spec.securityContext", "echo"),
     False,
     "Pod security context of the controller pods; rendered verbatim into spec.template.spec.securityContext."),
    ("controller.podSecurityContext.runAsNonRoot",
     False,
     ("field", "Deployment", "plat-kubeadp-controller", "spec.template.spec.securityContext.runAsNonRoot", "echo"),
     False,
     "Whether the controller pods must run as a non-root user."),
    ("controller.podSecurityContext.seccompProfile",
     {"type": "Localhost", "localhostProfile": "plat.json"},
     ("field", "Deployment", "plat-kubeadp-controller", "spec.template.spec.securityContext.seccompProfile", "echo"),
     False,
     "Seccomp profile of the controller pods."),
    ("controller.podSecurityContext.seccompProfile.type",
     "Localhost",
     ("field", "Deployment", "plat-kubeadp-controller", "spec.template.spec.securityContext.seccompProfile.type", "echo"),
     False,
     "Type of the controller pod seccomp profile (RuntimeDefault, Localhost, Unconfined)."),
    ("controller.quotaHeldRefreshInterval",
     "7m",
     ("arg", "Deployment", "plat-kubeadp-controller", "--quota-held-refresh-interval=", "echo"),
     False,
     "How often the provider quota is read again for held Jobs, per provider account; rendered into the controller args only when non-empty."),
    ("controller.replicas",
     2,
     ("field", "Deployment", "plat-kubeadp-controller", "spec.replicas", "echo"),
     True,
     "Replicas of the controller (only one active, via leader election). The rendered spec.replicas is proven by render; the live Deployment serving one active controller needs an installation."),
    ("controller.resources",
     {"limits": {"cpu": "900m", "memory": "1Gi"}, "requests": {"cpu": "200m", "memory": "256Mi"}},
     ("none",),
     False,
     "Section key of the controller resources; the effect is carried by the limits and requests children."),
    ("controller.resources.limits",
     {"cpu": "900m", "memory": "1Gi"},
     ("none",),
     False,
     "Section key; the effect is carried by limits.cpu and limits.memory."),
    ("controller.resources.limits.cpu",
     "900m",
     ("field", "Deployment", "plat-kubeadp-controller", "spec.template.spec.containers[0].resources.limits.cpu", "echo"),
     False,
     "CPU limit of the controller container."),
    ("controller.resources.limits.memory",
     "1Gi",
     ("field", "Deployment", "plat-kubeadp-controller", "spec.template.spec.containers[0].resources.limits.memory", "echo"),
     False,
     "Memory limit of the controller container."),
    ("controller.resources.requests",
     {"cpu": "200m", "memory": "256Mi"},
     ("none",),
     False,
     "Section key; the effect is carried by requests.cpu and requests.memory."),
    ("controller.resources.requests.cpu",
     "200m",
     ("field", "Deployment", "plat-kubeadp-controller", "spec.template.spec.containers[0].resources.requests.cpu", "echo"),
     False,
     "CPU request of the controller container."),
    ("controller.resources.requests.memory",
     "256Mi",
     ("field", "Deployment", "plat-kubeadp-controller", "spec.template.spec.containers[0].resources.requests.memory", "echo"),
     False,
     "Memory request of the controller container."),
    ("controller.securityContext",
     {"allowPrivilegeEscalation": True, "readOnlyRootFilesystem": False, "capabilities": {"drop": ["NET_RAW"]}},
     ("field", "Deployment", "plat-kubeadp-controller", "spec.template.spec.containers[0].securityContext", "echo"),
     False,
     "Container security context of the controller; rendered verbatim."),
    ("controller.securityContext.allowPrivilegeEscalation",
     True,
     ("field", "Deployment", "plat-kubeadp-controller", "spec.template.spec.containers[0].securityContext.allowPrivilegeEscalation", "echo"),
     False,
     "Whether the controller container may gain more privileges on exec."),
    ("controller.securityContext.capabilities",
     {"drop": ["NET_RAW"]},
     ("field", "Deployment", "plat-kubeadp-controller", "spec.template.spec.containers[0].securityContext.capabilities", "echo"),
     False,
     "Linux capabilities of the controller container."),
    ("controller.securityContext.capabilities.drop",
     ["NET_RAW"],
     ("field", "Deployment", "plat-kubeadp-controller", "spec.template.spec.containers[0].securityContext.capabilities.drop", "echo"),
     False,
     "Capabilities dropped from the controller container (default: ALL)."),
    ("controller.securityContext.readOnlyRootFilesystem",
     False,
     ("field", "Deployment", "plat-kubeadp-controller", "spec.template.spec.containers[0].securityContext.readOnlyRootFilesystem", "echo"),
     False,
     "Whether the controller container runs with a read-only root filesystem."),
    ("controller.serviceAccount",
     {"name": "plat-ctrl-sa", "annotations": {"plat.io/sa": "yes"}},
     ("none",),
     False,
     "Section key of the controller service account; the effect is carried by the two children."),
    ("controller.serviceAccount.annotations",
     {"plat.io/sa": "yes"},
     ("field", "ServiceAccount", "plat-kubeadp-controller", "metadata.annotations", "echo"),
     False,
     "Annotations of the controller ServiceAccount (named after serviceAccount.name when that is set, else <fullname>-controller)."),
    ("controller.serviceAccount.name",
     "plat-ctrl-sa",
     ("field", "Deployment", "plat-kubeadp-controller", "spec.template.spec.serviceAccountName", "echo"),
     False,
     "ServiceAccount of the controller pods; empty falls back to <fullname>-controller."),
    ("controller.tolerations",
     [{"key": "plat.io", "operator": "Exists"}],
     ("field", "Deployment", "plat-kubeadp-controller", "spec.template.spec.tolerations", "echo"),
     False,
     "Tolerations of the controller pods."),
    ("hooks",
     {"preflight": {"enabled": True, "activeDeadlineSeconds": 120, "backoffLimit": 1}, "preDelete": {"enabled": True, "activeDeadlineSeconds": 120, "backoffLimit": 1}},
     ("none",),
     False,
     "Section key of the Helm lifecycle hooks; the effect is carried by the preflight and preDelete children."),
    ("hooks.preDelete",
     {"enabled": True, "activeDeadlineSeconds": 61, "backoffLimit": 3},
     ("none",),
     False,
     "Section key of the pre-delete hook (removes worker jobs of the release before it is deleted); the effect is carried by its children."),
    ("hooks.preDelete.activeDeadlineSeconds",
     61,
     ("field", "Job", "plat-kubeadp-pre-delete", "spec.activeDeadlineSeconds", "echo"),
     False,
     "Deadline of the pre-delete hook Job."),
    ("hooks.preDelete.backoffLimit",
     3,
     ("field", "Job", "plat-kubeadp-pre-delete", "spec.backoffLimit", "echo"),
     False,
     "Backoff limit of the pre-delete hook Job."),
    ("hooks.preDelete.enabled",
     False,
     ("absent", "Job", "plat-kubeadp-pre-delete"),
     False,
     "False removes the pre-delete hook Job."),
    ("hooks.preflight",
     {"enabled": True, "activeDeadlineSeconds": 60, "backoffLimit": 2},
     ("none",),
     False,
     "Section key of the preflight hook (pre-install/pre-upgrade checks: CRD currency, Team+Project+teamRef, upgrade prerequisites); the effect is carried by its children."),
    ("hooks.preflight.activeDeadlineSeconds",
     60,
     ("field", "Job", "plat-kubeadp-preflight", "spec.activeDeadlineSeconds", "echo"),
     False,
     "Deadline of the preflight hook Job."),
    ("hooks.preflight.backoffLimit",
     2,
     ("field", "Job", "plat-kubeadp-preflight", "spec.backoffLimit", "echo"),
     False,
     "Backoff limit of the preflight hook Job."),
    ("hooks.preflight.enabled",
     False,
     ("absent", "Job", "plat-kubeadp-preflight"),
     False,
     "False disables the pre-install/pre-upgrade preflight."),
    ("imagePullSecrets",
     [{"name": "plat-pull"}],
     ("field", "Deployment", "plat-kubeadp-controller", "spec.template.spec.imagePullSecrets", "echo"),
     False,
     "Image pull secrets of the controller, server and tracker pods."),
    ("kubeadpConfig",
     {"a2a": {}, "agentDefaults": {}},
     ("none",),
     False,
     "Section key of the KubeadpConfig 'cluster' singleton (not release-prefixed); the effect is carried by the children."),
    ("kubeadpConfig.a2a",
     {"audit": {"enabled": True}},
     ("field", "KubeadpConfig", "cluster", "spec.a2a", "lookup", "audit"),
     False,
     "Cluster-wide A2A settings on the KubeadpConfig 'cluster' (audit.enabled records who sent or read what, without message content)."),
    ("kubeadpConfig.agentDefaults",
     {"workspaceDir": "/plat-ws"},
     ("field", "KubeadpConfig", "cluster", "spec.agentDefaults", "lookup", "workspaceDir"),
     False,
     "Defaults for every Agent that neither the Agent nor its template sets (workspaceDir, podSpec, caBundle, imagePullSecrets); on the KubeadpConfig 'cluster'."),
    ("kubeadpConfig.cleanup",
     {"ttlSecondsAfterFinished": 7200},
     ("field", "KubeadpConfig", "cluster", "spec.cleanup", "lookup", "ttlSecondsAfterFinished"),
     True,
     "Retention of finished Jobs by the cluster-scoped KubeadpConfig (the controller deletes them past the TTL; a CronJob never deletes Jobs)."),
    ("kubeadpConfig.clusterDomain",
     "plat.cluster",
     ("field", "KubeadpConfig", "cluster", "spec.clusterDomain", "echo"),
     True,
     "Cluster DNS domain the operator uses to build in-cluster service names."),
    ("kubeadpConfig.create",
     False,
     ("absent", "KubeadpConfig", "cluster"),
     False,
     "Whether the chart creates the KubeadpConfig 'cluster' singleton at all; off ships a release with no cluster defaults."),
    ("kubeadpConfig.jobDefaults",
     {"effort": "high"},
     ("field", "KubeadpConfig", "cluster", "spec.jobDefaults", "lookup", "effort"),
     True,
     "Cluster-wide defaults applied to Jobs that do not set them (the model stays per Job)."),
    ("kubeadpConfig.observability",
     {"openTelemetry": {"enabled": True}},
     ("none",),
     False,
     "Section key of the observability block; the effect is carried by the openTelemetry children."),
    ("kubeadpConfig.observability.openTelemetry",
     {"enabled": True},
     ("none",),
     False,
     "Section key of the OpenTelemetry exporter block; the effect is carried by the children."),
    ("kubeadpConfig.observability.openTelemetry.enableLLMTraces",
     True,
     ("field", "KubeadpConfig", "cluster", "spec.observability.openTelemetry.enableLLMTraces", "echo"),
     True,
     "Whether LLM spans are traced."),
    ("kubeadpConfig.observability.openTelemetry.enabled",
     True,
     ("field", "KubeadpConfig", "cluster", "spec.observability.openTelemetry.enabled", "echo"),
     True,
     "Whether the OpenTelemetry exporter is switched on at all."),
    ("kubeadpConfig.observability.openTelemetry.endpoint",
     "http://otel.plat:4318",
     ("field", "KubeadpConfig", "cluster", "spec.observability.openTelemetry.endpoint", "echo"),
     True,
     "OTLP endpoint of the exporter."),
    ("kubeadpConfig.observability.openTelemetry.headers",
     {"Auth": {"value": "plat-otlp-token"}},
     ("field", "KubeadpConfig", "cluster", "spec.observability.openTelemetry.headers", "echo"),
     True,
     "Extra headers of the OTLP export."),
    ("kubeadpConfig.observability.openTelemetry.recordContent",
     True,
     ("field", "KubeadpConfig", "cluster", "spec.observability.openTelemetry.recordContent", "echo"),
     True,
     "Whether span content is recorded."),
    ("kubeadpConfig.observability.openTelemetry.resourceAttributes",
     {"plat.io/svc": "kubeadp"},
     ("field", "KubeadpConfig", "cluster", "spec.observability.openTelemetry.resourceAttributes", "echo"),
     True,
     "Resource attributes of the exported spans."),
    ("kubeadpConfig.proxy",
     {"httpProxy": "http://proxy.plat:3128"},
     ("field", "KubeadpConfig", "cluster", "spec.proxy", "lookup", "httpProxy"),
     True,
     "HTTP proxy the control plane and runs use for outbound traffic."),
    ("kubeadpConfig.systemImage",
     {"image": "example.test/sys:plat-sys-1"},
     ("none",),
     True,
     "Section key of the system image block; the effect is carried by the children."),
    ("kubeadpConfig.systemImage.image",
     "example.test/sys:plat-sys-1",
     ("field", "KubeadpConfig", "cluster", "spec.systemImage.image", "echo"),
     True,
     "Image the operator uses for the system containers it starts (context init, url fetch, plugin init)."),
    ("kubeadpConfig.systemImage.imagePullPolicy",
     "Never",
     ("field", "KubeadpConfig", "cluster", "spec.systemImage.imagePullPolicy", "echo"),
     True,
     "Pull policy of the system image."),
    ("kubeadpConfig.workerDefaults",
     {"defaultEffort": "high"},
     ("none",),
     True,
     "Section key of the worker defaults block; the effect is carried by the children."),
    ("kubeadpConfig.workerDefaults.a2a",
     {"audit": {"enabled": True}},
     ("field", "KubeadpConfig", "cluster", "spec.workerDefaults.a2a", "lookup", "audit"),
     True,
     "A2A defaults of every run."),
    ("kubeadpConfig.workerDefaults.defaultEffort",
     "high",
     ("field", "KubeadpConfig", "cluster", "spec.workerDefaults.defaultEffort", "echo"),
     True,
     "Default effort of runs that do not set one."),
    ("kubeadpConfig.workerDefaults.gcMaxAgeDays",
     14,
     ("field", "KubeadpConfig", "cluster", "spec.workerDefaults.gcMaxAgeDays", "echo"),
     True,
     "How old worktree garbage may get before the worker garbage-collects it."),
    ("kubeadpConfig.workerDefaults.hindsight",
     {"enabled": True},
     ("field", "KubeadpConfig", "cluster", "spec.workerDefaults.hindsight", "lookup", "enabled"),
     True,
     "Hindsight defaults of runs."),
    ("kubeadpConfig.workerDefaults.launchTimeoutSecs",
     90,
     ("field", "KubeadpConfig", "cluster", "spec.workerDefaults.launchTimeoutSecs", "echo"),
     True,
     "How long a run may take to reach the engine before it is counted as a launch failure."),
    ("kubeadpConfig.workerDefaults.maxRuntime",
     "3h",
     ("field", "KubeadpConfig", "cluster", "spec.workerDefaults.maxRuntime", "echo"),
     True,
     "Default hard cap of a run's total runtime."),
    ("kubeadpConfig.workerDefaults.proxy",
     "http://proxy.plat:3128",
     ("field", "KubeadpConfig", "cluster", "spec.workerDefaults.proxy", "echo"),
     True,
     "Proxy runs use for outbound traffic."),
    ("kubeadpConfig.workerDefaults.shutdownGraceSecs",
     45,
     ("field", "KubeadpConfig", "cluster", "spec.workerDefaults.shutdownGraceSecs", "echo"),
     True,
     "Grace period the worker gets on shutdown."),
    ("kubeadpConfig.workerDefaults.stallMinutes",
     30,
     ("field", "KubeadpConfig", "cluster", "spec.workerDefaults.stallMinutes", "echo"),
     True,
     "How many quiet minutes count as a stall."),
    ("kubeadpConfig.workerDefaults.stallPolicy",
     {"enabled": True, "threshold": "20m", "maxRetries": 2},
     ("field", "KubeadpConfig", "cluster", "spec.workerDefaults.stallPolicy", "lookup", "enabled"),
     True,
     "Stall retry policy applied to runs that do not override it."),
    ("namespaceOverride",
     "plat-override",
     ("field", "Deployment", "plat-kubeadp-controller", "metadata.namespace", "echo"),
     False,
     "Namespace of every rendered object (overrides the -n of the install command)."),
    ("rbac",
     {"examples": {"enabled": True}},
     ("none",),
     False,
     "Section key of the RBAC block; the effect is carried by the children."),
    ("rbac.examples",
     {"enabled": True},
     ("none",),
     False,
     "Section key of the example roles; the effect is carried by the enabled child."),
    ("rbac.examples.enabled",
     True,
     ("present", "ClusterRole", "plat-kubeadp-viewer"),
     False,
     "Whether the chart ships the example ClusterRoles (viewer and operator) with the release; off by default."),
    ("server",
     {"replicas": 1},
     ("none",),
     False,
     "Section key of the UI server release; the effect is carried by the server.* children."),
    ("server.affinity",
     {"nodeAffinity": {"requiredDuringSchedulingIgnoredDuringExecution": {"nodeSelectorTerms": [{"matchExpressions": [{"key": "plat.io/node", "operator": "In", "values": ["yes"]}]}]}}},
     ("field", "Deployment", "plat-kubeadp-server", "spec.template.spec.affinity", "echo"),
     False,
     "Affinity of the server pods."),
    ("server.auth",
     {"allowAnonymous": False},
     ("none",),
     False,
     "Section key of the server auth block; the effect is carried by the children."),
    ("server.auth.allowAnonymous",
     True,
     ("arg", "Deployment", "plat-kubeadp-server", "--auth-allow-anonymous=", "str"),
     False,
     "Whether the server accepts requests without a login; off by default."),
    ("server.auth.enabled",
     False,
     ("absent-arg", "Deployment", "plat-kubeadp-server", "--auth-enabled="),
     False,
     "Whether login is on at all; off means every client that can reach the server acts with the server ServiceAccount's permissions."),
    ("server.auth.oidc",
     {"enabled": False},
     ("none",),
     False,
     "Section key of the OIDC block; the effect is carried by the children."),
    ("server.auth.oidc.allowUnverifiedEmail",
     True,
     ("arg", "Deployment", "plat-kubeadp-server", "--oidc-allow-unverified-email=", "const", "true"),
     False,
     "Whether OIDC users without a verified email may sign in."),
    ("server.auth.oidc.allowedGroups",
     ["plat-team"],
     ("arg", "Deployment", "plat-kubeadp-server", "--oidc-allowed-groups=", "join"),
     False,
     "Groups that may sign in (allow-list)."),
    ("server.auth.oidc.authParams",
     {"prompt": "login"},
     ("pairargs", "Deployment", "plat-kubeadp-server", "--oidc-auth-param="),
     False,
     "Extra authorization request parameters of the OIDC flow, one --oidc-auth-param=key=value flag each."),
    ("server.auth.oidc.caSecretName",
     "plat-oidc-ca",
     ("arg", "Deployment", "plat-kubeadp-server", "--oidc-ca-file=", "const", "/etc/oidc-ca/ca.crt"),
     False,
     "Secret holding the CA of the OIDC issuer; mounted read-only for the server (fixed path --oidc-ca-file)."),
    ("server.auth.oidc.clientId",
     "plat-client",
     ("arg", "Deployment", "plat-kubeadp-server", "--oidc-client-id=", "echo"),
     False,
     "OIDC client id used for the login flow."),
    ("server.auth.oidc.clientSecretKey",
     "plat-client-secret",
     ("env", "Deployment", "plat-kubeadp-server", "KUBEADP_OIDC_CLIENT_SECRET", "ref-key"),
     False,
     "Key in the OIDC secret that holds the client secret (referenced by the server env, never rendered)."),
    ("server.auth.oidc.cookieSecretKey",
     "plat-cookie",
     ("env", "Deployment", "plat-kubeadp-server", "KUBEADP_OIDC_COOKIE_SECRET", "ref-key"),
     False,
     "Key in the OIDC secret that holds the session cookie signing key."),
    ("server.auth.oidc.discoveryUrl",
     "https://idp.example/.well-known/openid-configuration",
     ("arg", "Deployment", "plat-kubeadp-server", "--oidc-discovery-url=", "echo"),
     False,
     "Discovery document of the OIDC issuer."),
    ("server.auth.oidc.enabled",
     True,
     ("arg", "Deployment", "plat-kubeadp-server", "--oidc-issuer=", "pre", "server.auth.oidc.issuer"),
     False,
     "Whether OIDC login is used; the chart requires issuer, client id and redirect URL, which the sweep supplies as prereqs."),
    ("server.auth.oidc.extraAudiences",
     ["plat-cli"],
     ("arg", "Deployment", "plat-kubeadp-server", "--oidc-extra-audiences=", "join"),
     False,
     "Extra audiences accepted on OIDC tokens."),
    ("server.auth.oidc.groupsClaim",
     "plat_groups",
     ("arg", "Deployment", "plat-kubeadp-server", "--oidc-groups-claim=", "echo"),
     False,
     "OIDC claim read for the user's groups."),
    ("server.auth.oidc.groupsPrefix",
     "plat:g:",
     ("arg", "Deployment", "plat-kubeadp-server", "--oidc-groups-prefix=", "echo"),
     False,
     "Prefix applied to group names before they reach the authorization layer."),
    ("server.auth.oidc.issuer",
     "https://idp.example/realms/plat",
     ("arg", "Deployment", "plat-kubeadp-server", "--oidc-issuer=", "echo"),
     False,
     "OIDC issuer used for the login flow."),
    ("server.auth.oidc.postLogoutRedirectUrl",
     "https://ui.example/signed-out",
     ("arg", "Deployment", "plat-kubeadp-server", "--oidc-post-logout-redirect-url=", "echo"),
     False,
     "Where the user is sent after signing out."),
    ("server.auth.oidc.redirectUrl",
     "https://ui.example/callback",
     ("arg", "Deployment", "plat-kubeadp-server", "--oidc-redirect-url=", "echo"),
     False,
     "Redirect URL the OIDC issuer is allowed to send the login answer to."),
    ("server.auth.oidc.requiredClaims",
     {"dept": "plat"},
     ("pairargs", "Deployment", "plat-kubeadp-server", "--oidc-required-claim="),
     False,
     "OIDC claims that must be present with the given value, one --oidc-required-claim=key=value flag each."),
    ("server.auth.oidc.requiredGroups",
     ["plat-core"],
     ("arg", "Deployment", "plat-kubeadp-server", "--oidc-required-groups=", "join"),
     False,
     "Groups the user must belong to in addition to the allowed list."),
    ("server.auth.oidc.scopes",
     ["openid", "email"],
     ("arg", "Deployment", "plat-kubeadp-server", "--oidc-scopes=", "join"),
     False,
     "OIDC scopes requested at sign-in."),
    ("server.auth.oidc.secretName",
     "plat-oidc",
     ("env", "Deployment", "plat-kubeadp-server", "KUBEADP_OIDC_COOKIE_SECRET", "ref-name"),
     False,
     "Secret holding the client secret and the cookie signing key; referenced by the server env, never rendered."),
    ("server.auth.oidc.sessionLifetime",
     "8h",
     ("arg", "Deployment", "plat-kubeadp-server", "--oidc-session-lifetime=", "echo"),
     False,
     "How long a signed-in session stays valid."),
    ("server.auth.oidc.usernameClaim",
     "preferred_username",
     ("arg", "Deployment", "plat-kubeadp-server", "--oidc-username-claim=", "echo"),
     False,
     "OIDC claim read for the user name."),
    ("server.auth.oidc.usernamePrefix",
     "plat:u:",
     ("arg", "Deployment", "plat-kubeadp-server", "--oidc-username-prefix=", "echo"),
     False,
     "Prefix applied to user names before they reach the authorization layer."),
    ("server.containerPort",
     2800,
     ("arg", "Deployment", "plat-kubeadp-server", "--address=:", "concat", ["{value}"]),
     False,
     "Port the server listens on inside the pod (the Service targets it by name)."),
    ("server.enabled",
     False,
     ("absent", "Deployment", "plat-kubeadp-server"),
     False,
     "Whether the UI server is part of the release at all (Deployment, Service, ServiceAccount, admission policy and every exposure object)."),
    ("server.image",
     {"repository": "example.test/srv", "pullPolicy": "IfNotPresent", "tag": "plat-srv-1"},
     ("field", "Deployment", "plat-kubeadp-server", "spec.template.spec.containers[0].image", "concat", ["{value.repository}", ":", "{value.tag}"]),
     False,
     "Image of the server pods (unified operator image, server subcommand)."),
    ("server.image.pullPolicy",
     "Always",
     ("field", "Deployment", "plat-kubeadp-server", "spec.template.spec.containers[0].imagePullPolicy", "echo"),
     False,
     "Pull policy of the server image."),
    ("server.image.repository",
     "example.test/srv",
     ("field", "Deployment", "plat-kubeadp-server", "spec.template.spec.containers[0].image", "concat", ["{value}", ":", "{app}"]),
     False,
     "Repository of the server image (the tag defaults to the chart appVersion)."),
    ("server.image.tag",
     "plat-srv-1",
     ("field", "Deployment", "plat-kubeadp-server", "spec.template.spec.containers[0].image", "concat", [DEFAULT_CONTROLLER_REPOSITORY, ":", "{value}"]),
     False,
     "Tag of the server image (defaults to the chart appVersion)."),
    ("server.ingress",
     {"enabled": False},
     ("none",),
     False,
     "Section key of the Ingress exposure; the effect is carried by the children."),
    ("server.ingress.annotations",
     {"plat.io/ing": "yes"},
     ("field", "Ingress", "plat-kubeadp-server", "metadata.annotations", "echo"),
     False,
     "Annotations of the Ingress."),
    ("server.ingress.className",
     "plat-nginx",
     ("field", "Ingress", "plat-kubeadp-server", "spec.ingressClassName", "echo"),
     False,
     "Ingress class of the Ingress."),
    ("server.ingress.enabled",
     True,
     ("present", "Ingress", "plat-kubeadp-server"),
     False,
     "Whether the chart creates an Ingress for the server."),
    ("server.ingress.hosts",
     [{"host": "ui.plat.example", "paths": [{"path": "/", "pathType": "Prefix"}]}],
     ("field", "Ingress", "plat-kubeadp-server", "spec.rules[0].host", "first-key", "host"),
     False,
     "Hosts and paths the Ingress routes to the server."),
    ("server.ingress.tls",
     [{"hosts": ["ui.plat.example"], "secretName": "plat-ui-tls"}],
     ("field", "Ingress", "plat-kubeadp-server", "spec.tls", "echo"),
     False,
     "TLS entries of the Ingress (hosts and secret name)."),
    ("server.logLevel",
     "debug",
     ("arg", "Deployment", "plat-kubeadp-server", "--log-level=", "echo"),
     True,
     "Minimum severity the server emits."),
    ("server.nodeSelector",
     {"plat.io/node": "yes"},
     ("field", "Deployment", "plat-kubeadp-server", "spec.template.spec.nodeSelector", "echo"),
     False,
     "Node selector of the server pods."),
    ("server.podSecurityContext",
     {"runAsNonRoot": True, "runAsUser": 1601, "seccompProfile": {"type": "RuntimeDefault"}},
     ("field", "Deployment", "plat-kubeadp-server", "spec.template.spec.securityContext", "lookup", "runAsUser"),
     False,
     "Pod security context of the server pods (the whole block is replaced)."),
    ("server.podSecurityContext.runAsNonRoot",
     False,
     ("field", "Deployment", "plat-kubeadp-server", "spec.template.spec.securityContext.runAsNonRoot", "echo"),
     False,
     "Whether server pods must run as non-root."),
    ("server.podSecurityContext.seccompProfile",
     {"type": "Localhost"},
     ("field", "Deployment", "plat-kubeadp-server", "spec.template.spec.securityContext.seccompProfile", "lookup", "type"),
     False,
     "Seccomp profile of the server pods."),
    ("server.podSecurityContext.seccompProfile.type",
     "Localhost",
     ("field", "Deployment", "plat-kubeadp-server", "spec.template.spec.securityContext.seccompProfile.type", "echo"),
     False,
     "Type of the server pod seccomp profile."),
    ("server.portForward",
     {"enabled": False},
     ("none",),
     False,
     "Section key of the port-forward rights; the effect is carried by the children."),
    ("server.portForward.enabled",
     True,
     ("present", "Role", "plat-kubeadp-port-forward"),
     False,
     "Whether named users may open a port-forward through the console (Role and RoleBinding)."),
    ("server.portForward.subjects",
     [{"kind": "User", "name": "dev@plat.example", "apiGroup": "rbac.authorization.k8s.io"}],
     ("field", "RoleBinding", "plat-kubeadp-port-forward", "subjects", "echo"),
     False,
     "Users and service accounts that get the port-forward rights."),
    ("server.replicas",
     2,
     ("field", "Deployment", "plat-kubeadp-server", "spec.replicas", "echo"),
     False,
     "Number of server replicas."),
    ("server.resources",
     {"limits": {"cpu": "600m"}},
     ("none",),
     False,
     "Section key of the server resources; the effect is carried by the children."),
    ("server.resources.limits",
     {"cpu": "600m"},
     ("none",),
     False,
     "Section key of the server limits; the effect is carried by the children."),
    ("server.resources.limits.cpu",
     "600m",
     ("field", "Deployment", "plat-kubeadp-server", "spec.template.spec.containers[0].resources.limits.cpu", "echo"),
     False,
     "CPU limit of the server container."),
    ("server.resources.limits.memory",
     "512Mi",
     ("field", "Deployment", "plat-kubeadp-server", "spec.template.spec.containers[0].resources.limits.memory", "echo"),
     False,
     "Memory limit of the server container."),
    ("server.resources.requests",
     {"cpu": "150m"},
     ("none",),
     False,
     "Section key of the server requests; the effect is carried by the children."),
    ("server.resources.requests.cpu",
     "150m",
     ("field", "Deployment", "plat-kubeadp-server", "spec.template.spec.containers[0].resources.requests.cpu", "echo"),
     False,
     "CPU request of the server container."),
    ("server.resources.requests.memory",
     "128Mi",
     ("field", "Deployment", "plat-kubeadp-server", "spec.template.spec.containers[0].resources.requests.memory", "echo"),
     False,
     "Memory request of the server container."),
    ("server.route",
     {"main": {"enabled": False}},
     ("none",),
     False,
     "Section key of the HTTPRoute exposures; the effect is carried by the route children."),
    ("server.route.main",
     {"enabled": False},
     ("none",),
     False,
     "Section key of the main HTTPRoute; the effect is carried by the children."),
    ("server.route.main.additionalRules",
     [{"backendRefs": [{"name": "plat-other", "port": 8080}]}],
     ("field", "HTTPRoute", "plat-kubeadp-server", "spec.rules[0]", "first"),
     False,
     "Extra rules prepended to the HTTPRoute, before the default backend rule."),
    ("server.route.main.annotations",
     {"plat.io/route": "yes"},
     ("field", "HTTPRoute", "plat-kubeadp-server", "metadata.annotations", "echo"),
     False,
     "Annotations of the main HTTPRoute."),
    ("server.route.main.apiVersion",
     "gateway.networking.k8s.io/v1beta1",
     ("field", "HTTPRoute", "plat-kubeadp-server", "apiVersion", "echo"),
     False,
     "apiVersion of the main route object."),
    ("server.route.main.enabled",
     True,
     ("present", "HTTPRoute", "plat-kubeadp-server"),
     False,
     "Whether the chart creates the main HTTPRoute for the server."),
    ("server.route.main.filters",
     [{"type": "RequestHeaderModifier", "requestHeaderModifier": {"set": [{"name": "x-plat", "value": "yes"}]}}],
     ("field", "HTTPRoute", "plat-kubeadp-server", "spec.rules[0].filters", "echo"),
     False,
     "Filters of the default backend rule of the main HTTPRoute."),
    ("server.route.main.hostnames",
     ["gw.plat.example"],
     ("field", "HTTPRoute", "plat-kubeadp-server", "spec.hostnames", "echo"),
     False,
     "Host names the main HTTPRoute answers for."),
    ("server.route.main.httpsRedirect",
     True,
     ("field", "HTTPRoute", "plat-kubeadp-server", "spec.rules[0].filters[0].requestRedirect.scheme", "const", "https"),
     False,
     "Whether the main HTTPRoute redirects to https instead of routing to the backend."),
    ("server.route.main.kind",
     "HTTPRoute",
     ("field", "HTTPRoute", "plat-kubeadp-server", "kind", "echo"),
     False,
     "Kind of the main route object (defaults to HTTPRoute)."),
    ("server.route.main.labels",
     {"plat.io/route-lbl": "yes"},
     ("field", "HTTPRoute", "plat-kubeadp-server", "metadata.labels", "lookup", "plat.io/route-lbl"),
     False,
     "Labels of the main HTTPRoute (next to the chart's own labels)."),
    ("server.route.main.matches",
     [{"path": {"type": "PathPrefix", "value": "/gw"}}],
     ("field", "HTTPRoute", "plat-kubeadp-server", "spec.rules[0].matches", "echo"),
     False,
     "Matches of the default backend rule of the main HTTPRoute."),
    ("server.route.main.parentRefs",
     [{"name": "plat-gateway"}],
     ("field", "HTTPRoute", "plat-kubeadp-server", "spec.parentRefs", "echo"),
     False,
     "Gateways the main HTTPRoute attaches to."),
    ("server.securityContext",
     {"allowPrivilegeEscalation": False, "readOnlyRootFilesystem": True, "runAsUser": 1602},
     ("field", "Deployment", "plat-kubeadp-server", "spec.template.spec.containers[0].securityContext", "lookup", "runAsUser"),
     False,
     "Container security context of the server (the whole block is replaced)."),
    ("server.securityContext.allowPrivilegeEscalation",
     True,
     ("field", "Deployment", "plat-kubeadp-server", "spec.template.spec.containers[0].securityContext.allowPrivilegeEscalation", "echo"),
     False,
     "Whether the server container may escalate privileges."),
    ("server.securityContext.capabilities",
     {"drop": ["NET_RAW"]},
     ("field", "Deployment", "plat-kubeadp-server", "spec.template.spec.containers[0].securityContext.capabilities", "echo"),
     False,
     "Capabilities of the server container (the whole block is replaced)."),
    ("server.securityContext.capabilities.drop",
     ["NET_RAW"],
     ("field", "Deployment", "plat-kubeadp-server", "spec.template.spec.containers[0].securityContext.capabilities.drop", "echo"),
     False,
     "Capabilities dropped from the server container."),
    ("server.securityContext.readOnlyRootFilesystem",
     False,
     ("field", "Deployment", "plat-kubeadp-server", "spec.template.spec.containers[0].securityContext.readOnlyRootFilesystem", "echo"),
     False,
     "Whether the server container root filesystem is read-only."),
    ("server.service",
     {"port": 2746},
     ("none",),
     False,
     "Section key of the server Service; the effect is carried by the children."),
    ("server.service.annotations",
     {"plat.io/svc-ann": "yes"},
     ("field", "Service", "plat-kubeadp-server", "metadata.annotations", "lookup", "plat.io/svc-ann"),
     False,
     "Annotations of the server Service (merged with commonAnnotations)."),
    ("server.service.name",
     "plat-custom-svc",
     ("field", "Ingress", "plat-kubeadp-server", "spec.rules[0].http.paths[0].backend.service.name", "echo"),
     False,
     "Name of the server Service (overrides the <release>-server default); the Ingress backend must follow the new name."),
    ("server.service.port",
     2801,
     ("field", "Service", "plat-kubeadp-server", "spec.ports[0].port", "echo"),
     False,
     "Port of the server Service (targets the container port by name)."),
    ("server.service.type",
     "NodePort",
     ("field", "Service", "plat-kubeadp-server", "spec.type", "echo"),
     False,
     "Type of the server Service."),
    ("server.serviceAccount",
     {"name": ""},
     ("none",),
     False,
     "Section key of the server ServiceAccount; the effect is carried by the children."),
    ("server.serviceAccount.annotations",
     {"plat.io/sa-ann": "yes"},
     ("field", "ServiceAccount", "plat-kubeadp-server", "metadata.annotations", "echo"),
     False,
     "Annotations of the server ServiceAccount."),
    ("server.serviceAccount.name",
     "plat-srv-sa",
     ("field", "Deployment", "plat-kubeadp-server", "spec.template.spec.serviceAccountName", "echo"),
     False,
     "Name of the server ServiceAccount (overrides the <release>-server default)."),
    ("server.tls",
     {"secretName": ""},
     ("none",),
     False,
     "Section key of the server TLS block; the effect is carried by the children."),
    ("server.tls.caKey",
     "plat-ca.crt",
     ("arg", "Deployment", "plat-kubeadp-controller", "--server-ca-secret-key=", "echo"),
     False,
     "Key of the CA certificate inside the CA secret, used by the controller to trust the https server."),
    ("server.tls.caSecretName",
     "plat-tls-ca",
     ("arg", "Deployment", "plat-kubeadp-controller", "--server-ca-secret=", "echo"),
     False,
     "Secret holding the CA that signed the server certificate (falls back to the tls secret)."),
    ("server.tls.secretName",
     "plat-tls",
     ("field", "Service", "plat-kubeadp-server", "spec.ports[0].targetPort", "const", "https"),
     False,
     "Secret with tls.crt and tls.key; switches the server, the Service port and the controller to https."),
    ("server.tolerations",
     [{"key": "plat.io", "operator": "Exists"}],
     ("field", "Deployment", "plat-kubeadp-server", "spec.template.spec.tolerations", "echo"),
     False,
     "Tolerations of the server pods."),
    ("server.trustedProxyCIDRs",
     ["10.0.0.0/8"],
     ("arg", "Deployment", "plat-kubeadp-server", "--trusted-proxy-cidrs=", "join"),
     True,
     "CIDRs of reverse proxies whose X-Forwarded-For is trusted for the client IP."),
    ("tracker",
     {"enabled": False},
     ("none",),
     False,
     "Section key of the tracker bridge; the effect is carried by the children."),
    ("tracker.affinity",
     {"nodeAffinity": {"requiredDuringSchedulingIgnoredDuringExecution": {"nodeSelectorTerms": [{"matchExpressions": [{"key": "plat.io/node", "operator": "In", "values": ["yes"]}]}]}}},
     ("field", "Deployment", "plat-kubeadp-tracker", "spec.template.spec.affinity", "echo"),
     False,
     "Affinity of the tracker bridge pods."),
    ("tracker.config",
     {"tracker": {"type": "vikunja"}},
     ("none",),
     False,
     "Section key of the tracker bridge YAML config; the effect is carried by the children."),
    ("tracker.config.agents",
     [{"user": "plat-bot", "namespace": "plat-ns", "agent": "plat-worker", "model": "plat/model", "project": "plat", "tokenKey": "plat-bot-token"}],
     ("cmfield", "ConfigMap", "plat-kubeadp-tracker", "agents", "agents"),
     True,
     "Per-agent entries of the tracker bridge config; the tokenKey becomes the mounted tokenFile path in the rendered config."),
    ("tracker.config.allowedAuthors",
     ["plat-alice"],
     ("cmfield", "ConfigMap", "plat-kubeadp-tracker", "allowedAuthors", "echo"),
     False,
     "Authors the tracker bridge accepts events from."),
    ("tracker.config.labels",
     {"inProgress": "plat-doing"},
     ("none",),
     False,
     "Section key of the tracker status labels; the effect is carried by the children."),
    ("tracker.config.labels.failed",
     "plat-broke",
     ("cmfield", "ConfigMap", "plat-kubeadp-tracker", "labels.failed", "echo"),
     False,
     "Tracker label applied to failed jobs."),
    ("tracker.config.labels.inProgress",
     "plat-doing",
     ("cmfield", "ConfigMap", "plat-kubeadp-tracker", "labels.inProgress", "echo"),
     False,
     "Tracker label applied to in-progress jobs."),
    ("tracker.config.labels.review",
     "plat-reviewing",
     ("cmfield", "ConfigMap", "plat-kubeadp-tracker", "labels.review", "echo"),
     False,
     "Tracker label applied to jobs in review."),
    ("tracker.config.tracker",
     {"type": "vikunja"},
     ("none",),
     False,
     "Section key of the tracker connection; the effect is carried by the children."),
    ("tracker.config.tracker.type",
     "github",
     ("cmfield", "ConfigMap", "plat-kubeadp-tracker", "tracker.type", "echo"),
     False,
     "Tracker system the bridge talks to."),
    ("tracker.config.tracker.url",
     "https://tracker.plat.example/api",
     ("cmfield", "ConfigMap", "plat-kubeadp-tracker", "tracker.url", "echo"),
     False,
     "URL of the tracker system."),
    ("tracker.containerPort",
     8100,
     ("arg", "Deployment", "plat-kubeadp-tracker", "--address=:", "concat", ["{value}"]),
     False,
     "Port the tracker bridge listens on inside the pod."),
    ("tracker.enabled",
     True,
     ("present", "Deployment", "plat-kubeadp-tracker"),
     False,
     "Whether the tracker-bridge Deployment, Service, ConfigMap, ServiceAccount and Role are installed at all; requires a secretName."),
    ("tracker.httpTimeout",
     "21s",
     ("arg", "Deployment", "plat-kubeadp-tracker", "--http-timeout=", "echo"),
     False,
     "Timeout of tracker API calls and webhook processing."),
    ("tracker.logLevel",
     "debug",
     ("arg", "Deployment", "plat-kubeadp-tracker", "--log-level=", "echo"),
     True,
     "Minimum severity the tracker bridge emits."),
    ("tracker.nodeSelector",
     {"plat.io/node": "yes"},
     ("field", "Deployment", "plat-kubeadp-tracker", "spec.template.spec.nodeSelector", "echo"),
     False,
     "Node selector of the tracker bridge pods."),
    ("tracker.podSecurityContext",
     {"runAsNonRoot": True, "runAsUser": 1603, "seccompProfile": {"type": "RuntimeDefault"}},
     ("field", "Deployment", "plat-kubeadp-tracker", "spec.template.spec.securityContext", "lookup", "runAsUser"),
     False,
     "Pod security context of the tracker bridge pods (the whole block is replaced)."),
    ("tracker.podSecurityContext.runAsNonRoot",
     False,
     ("field", "Deployment", "plat-kubeadp-tracker", "spec.template.spec.securityContext.runAsNonRoot", "echo"),
     False,
     "Whether tracker pods must run as non-root."),
    ("tracker.podSecurityContext.seccompProfile",
     {"type": "Localhost"},
     ("field", "Deployment", "plat-kubeadp-tracker", "spec.template.spec.securityContext.seccompProfile", "lookup", "type"),
     False,
     "Seccomp profile of the tracker bridge pods."),
    ("tracker.podSecurityContext.seccompProfile.type",
     "Localhost",
     ("field", "Deployment", "plat-kubeadp-tracker", "spec.template.spec.securityContext.seccompProfile.type", "echo"),
     False,
     "Type of the tracker pod seccomp profile."),
    ("tracker.resources",
     {"limits": {"cpu": "300m"}},
     ("none",),
     False,
     "Section key of the tracker resources; the effect is carried by the children."),
    ("tracker.resources.limits",
     {"cpu": "300m"},
     ("none",),
     False,
     "Section key of the tracker limits; the effect is carried by the children."),
    ("tracker.resources.limits.cpu",
     "300m",
     ("field", "Deployment", "plat-kubeadp-tracker", "spec.template.spec.containers[0].resources.limits.cpu", "echo"),
     False,
     "CPU limit of the tracker container."),
    ("tracker.resources.limits.memory",
     "256Mi",
     ("field", "Deployment", "plat-kubeadp-tracker", "spec.template.spec.containers[0].resources.limits.memory", "echo"),
     False,
     "Memory limit of the tracker container."),
    ("tracker.resources.requests",
     {"cpu": "75m"},
     ("none",),
     False,
     "Section key of the tracker requests; the effect is carried by the children."),
    ("tracker.resources.requests.cpu",
     "75m",
     ("field", "Deployment", "plat-kubeadp-tracker", "spec.template.spec.containers[0].resources.requests.cpu", "echo"),
     False,
     "CPU request of the tracker container."),
    ("tracker.resources.requests.memory",
     "64Mi",
     ("field", "Deployment", "plat-kubeadp-tracker", "spec.template.spec.containers[0].resources.requests.memory", "echo"),
     False,
     "Memory request of the tracker container."),
    ("tracker.secretName",
     "plat-trk-secrets",
     ("field", "Deployment", "plat-kubeadp-tracker", "spec.template.spec.volumes[1].secret.secretName", "echo"),
     False,
     "Secret with the webhook signing secret and the per-agent API tokens; mounted into the bridge pod."),
    ("tracker.securityContext",
     {"allowPrivilegeEscalation": False, "readOnlyRootFilesystem": True, "runAsUser": 1604},
     ("field", "Deployment", "plat-kubeadp-tracker", "spec.template.spec.containers[0].securityContext", "lookup", "runAsUser"),
     False,
     "Container security context of the tracker (the whole block is replaced)."),
    ("tracker.securityContext.allowPrivilegeEscalation",
     True,
     ("field", "Deployment", "plat-kubeadp-tracker", "spec.template.spec.containers[0].securityContext.allowPrivilegeEscalation", "echo"),
     False,
     "Whether the tracker container may escalate privileges."),
    ("tracker.securityContext.capabilities",
     {"drop": ["NET_RAW"]},
     ("field", "Deployment", "plat-kubeadp-tracker", "spec.template.spec.containers[0].securityContext.capabilities", "echo"),
     False,
     "Capabilities of the tracker container (the whole block is replaced)."),
    ("tracker.securityContext.capabilities.drop",
     ["NET_RAW"],
     ("field", "Deployment", "plat-kubeadp-tracker", "spec.template.spec.containers[0].securityContext.capabilities.drop", "echo"),
     False,
     "Capabilities dropped from the tracker container."),
    ("tracker.securityContext.readOnlyRootFilesystem",
     False,
     ("field", "Deployment", "plat-kubeadp-tracker", "spec.template.spec.containers[0].securityContext.readOnlyRootFilesystem", "echo"),
     False,
     "Whether the tracker container root filesystem is read-only."),
    ("tracker.service",
     {"port": 8090},
     ("none",),
     False,
     "Section key of the tracker Service; the effect is carried by the children."),
    ("tracker.service.annotations",
     {"plat.io/trk-ann": "yes"},
     ("field", "Service", "plat-kubeadp-tracker", "metadata.annotations", "echo"),
     False,
     "Annotations of the tracker Service."),
    ("tracker.service.port",
     8101,
     ("field", "Service", "plat-kubeadp-tracker", "spec.ports[0].port", "echo"),
     False,
     "Port of the tracker Service."),
    ("tracker.service.type",
     "LoadBalancer",
     ("field", "Service", "plat-kubeadp-tracker", "spec.type", "echo"),
     False,
     "Type of the tracker Service."),
    ("tracker.serviceAccount",
     {"name": ""},
     ("none",),
     False,
     "Section key of the tracker ServiceAccount; the effect is carried by the children."),
    ("tracker.serviceAccount.annotations",
     {"plat.io/trk-sa": "yes"},
     ("field", "ServiceAccount", "plat-kubeadp-tracker", "metadata.annotations", "echo"),
     False,
     "Annotations of the tracker ServiceAccount."),
    ("tracker.serviceAccount.name",
     "plat-trk-sa",
     ("field", "Deployment", "plat-kubeadp-tracker", "spec.template.spec.serviceAccountName", "echo"),
     False,
     "Name of the tracker ServiceAccount (overrides the <release>-tracker default)."),
    ("tracker.tolerations",
     [{"key": "plat.io", "operator": "Exists"}],
     ("field", "Deployment", "plat-kubeadp-tracker", "spec.template.spec.tolerations", "echo"),
     False,
     "Tolerations of the tracker bridge pods."),
    ("tracker.webhookSecretKey",
     "plat-wh-key",
     ("cmfield", "ConfigMap", "plat-kubeadp-tracker", "webhookSecretFile", "concat", ["/etc/kubeadp-tracker/secrets/", "{value}"]),
     False,
     "Key in the tracker secret holding the webhook signing secret; the config references it as a mounted file path."),
    ("webhook",
     {"port": 9443},
     ("none",),
     False,
     "Section key of the provider-quota admission webhook; the effect is carried by the children."),
    ("webhook.certDir",
     "/plat/webhook/certs",
     ("arg", "Deployment", "plat-kubeadp-controller", "--webhook-cert-dir=", "echo"),
     False,
     "Volume-mounted directory the webhook serves its certificate from (the rotator fills the pre-created Secret)."),
    ("webhook.enabled",
     False,
     ("absent", "Service", "plat-kubeadp-webhook"),
     False,
     "Whether the provider-quota admission webhook is installed (Service, ValidatingWebhookConfiguration, cert Secret and the controller --webhook-* flags)."),
    ("webhook.port",
     9444,
     ("arg", "Deployment", "plat-kubeadp-controller", "--webhook-port=", "str"),
     False,
     "Port the webhook server listens on inside the controller pod; also the targetPort of the webhook Service."),
    ("webhook.timeoutSeconds",
     7,
     ("field", "ValidatingWebhookConfiguration", "plat-kubeadp-quota-webhook", "webhooks[0].timeoutSeconds", "echo"),
     False,
     "API-server timeout of the quota webhook call; the controller bounds its agent call well below it."),
]


# ---------------------------------------------------------------------------
# The sweep: one program over the table
# ---------------------------------------------------------------------------

def _render(chart_dir, values):
    """Render the chart with the given values dict; return the doc index."""
    cmd = ["helm", "template", RELEASE, str(chart_dir), "-n", NAMESPACE]
    values_file = None
    try:
        if values:
            values_file = tempfile.NamedTemporaryFile(
                mode="w", suffix=".yaml", prefix="plat-", delete=False)
            yaml.safe_dump(values, values_file, sort_keys=False)
            values_file.close()
            cmd += ["-f", values_file.name]
        proc = subprocess.run(cmd, capture_output=True, text=True, timeout=120)
    finally:
        if values_file is not None:
            os.unlink(values_file.name)
    if proc.returncode != 0:
        raise AssertionError("helm template failed: %s" % proc.stderr[-500:])
    docs = [d for d in yaml.safe_load_all(proc.stdout) if d]
    idx = {}
    for doc in docs:
        idx.setdefault((doc["kind"], doc["metadata"]["name"]), []).append(doc)
    return idx


def _doc(idx, kind, name):
    for doc in idx.get((kind, name), []):
        return doc
    raise AssertionError("rendered object %s/%s missing" % (kind, name))


def _has(idx, kind, name):
    return (kind, name) in idx


def _dig(doc, path):
    """Walk the dotted path; ``[n]`` indexes a list. A key may itself contain
    dots (a label or annotation name): the longest token run that names a key
    wins, so ``metadata.annotations.plat.io/ann`` finds the key plat.io/ann."""
    tokens = re.findall(r"[^\.\[\]]+|\[\d+\]", path)
    node = doc
    pos = 0
    while pos < len(tokens):
        if tokens[pos].startswith("["):
            node = node[int(tokens[pos][1:-1])]
            pos += 1
            continue
        found = False
        for width in range(len(tokens) - pos, 0, -1):
            key = ".".join(tokens[pos:pos + width])
            if key in node:
                node = node[key]
                pos += width
                found = True
                break
        if not found:
            raise AssertionError("path %r lost at token %r" % (path, tokens[pos]))
    return node


def _args(doc):
    return doc["spec"]["template"]["spec"]["containers"][0].get("args", [])


def _env(doc):
    out = {}
    for entry in doc["spec"]["template"]["spec"]["containers"][0].get("env", []):
        out[entry["name"]] = entry
    return out


def _fmt(text):
    if text is True:
        return "true"
    if text is False:
        return "false"
    return str(text)


def _expect(value, check, pre):
    kind = check[0]
    if kind in ("field", "env", "arg", "cel", "cmfield"):
        mode = check[4]
    else:
        mode = None
    if mode == "lookup":
        return value[check[5]]
    if mode == "echo":
        return value
    if mode == "const":
        return check[5]
    if mode == "first":
        return value[0]
    if mode == "first-key":
        return value[0][check[5]]
    if mode == "pre":
        return _dig(pre, check[5])
    if mode == "agents":
        out = []
        for entry in value:
            entry = dict(entry)
            if "tokenKey" in entry:
                entry["tokenFile"] = "/etc/kubeadp-tracker/secrets/" + entry.pop("tokenKey")
            out.append(entry)
        return out
    if mode in ("ref-key", "ref-name"):
        return value
    if mode == "str":
        return _fmt(value)
    if mode == "join":
        return ",".join(value)
    if mode == "concat":
        out = []
        for part in check[5]:
            text = part
            if text == "{value}":
                text = _fmt(value)
            elif text.startswith("{value.") and text.endswith("}"):
                node = value
                for key in text[len("{value."):-1].split("."):
                    node = node[key]
                text = _fmt(node)
            elif text.startswith("{pre.") and text.endswith("}"):
                node = pre
                for key in text[len("{pre."):-1].split("."):
                    node = node[key]
                text = _fmt(node)
            elif text == "{app}":
                text = _fmt(app_version())
            elif text == "{release}":
                text = RELEASE
            out.append(text)
        return "".join(out)
    raise AssertionError("unknown mode %r" % mode)


def _aud_needles(value):
    if isinstance(value, (list, tuple)):
        return ['a == "%s"' % v for v in value]
    return ['a == "%s"' % value]


def _seen(check, idx):
    kind, name = check[1], check[2]
    if check[0] in ("field", "env", "arg", "cel", "cmfield"):
        doc = _doc(idx, kind, name)
    elif check[0] == "present":
        return "present"
    else:
        return "absent"
    if check[0] == "cmfield":
        node = _dig(yaml.safe_load(doc["data"]["config.yaml"]), check[3])
        if check[4] == "lookup":
            return node[check[5]]
        return node
    if check[0] == "field":
        node = _dig(doc, check[3])
        if check[4] == "lookup":
            return node[check[5]]
        return node
    if check[0] == "arg":
        flag = check[3]
        for arg in _args(doc):
            if arg.startswith(flag):
                return arg[len(flag):]
        raise AssertionError("arg %s missing from %s/%s" % (flag, kind, name))
    if check[0] == "env":
        entry = _env(doc).get(check[3])
        if entry is None:
            raise AssertionError("env %s missing from %s/%s" % (check[3], kind, name))
        if check[4] in ("ref-key", "ref-name"):
            ref = entry["valueFrom"]["secretKeyRef"]
            return ref["key"] if check[4] == "ref-key" else ref["name"]
        return entry.get("value")
    if check[0] == "cel":
        return _dig(doc, check[3])
    raise AssertionError("unreachable")


def sweep(ctx, chart_dir=None):
    """Prove every chart-value row of CHART_VALUES by rendering the chart.

    ``ctx`` needs ``prove(kind, surface, actual, expected, label=...)`` and
    ``prove_pattern(kind, surface, actual, pattern, label=...)``.  Returns
    the number of proven rows.
    """
    chart = Path(chart_dir) if chart_dir else CHART
    base = _render(chart, {})
    proven = 0
    for value, second, check, _install, note in CHART_VALUES:
        if check[0] == "none":
            continue
        pre = PREREQS.get(value, {})
        idx = _render(chart, _merge(pre, _single(value, second)))
        if check[0] == "absent":
            if not _has(base, check[1], check[2]):
                raise AssertionError("default render must contain %s/%s" % (check[1], check[2]))
            if _has(idx, check[1], check[2]):
                raise AssertionError("%s must remove %s/%s" % (value, check[1], check[2]))
            ctx.prove("helm", value, "absent", "absent", label=note)
            proven += 1
            continue
        if check[0] == "absent-arg":
            if not _flag_in(base, check[1], check[2], check[3]):
                raise AssertionError("default render must carry arg %s" % check[3])
            if _flag_in(idx, check[1], check[2], check[3]):
                raise AssertionError("%s must remove arg %s" % (value, check[3]))
            ctx.prove("helm", value, "absent", "absent", label=note)
            proven += 1
            continue
        if check[0] == "present":
            if not _has(idx, check[1], check[2]):
                raise AssertionError("%s must render %s/%s" % (value, check[1], check[2]))
            ctx.prove("helm", value, "present", "present", label=note)
            proven += 1
            continue
        if check[0] in ("cel", "pairargs"):
            if check[0] == "cel":
                text = _seen(check, idx)
                needles = _aud_needles(second)
            else:
                args = _args(_doc(idx, check[1], check[2]))
                text = " ".join(args)
                needles = [check[3] + "%s=%s" % (k, _fmt(v)) for k, v in second.items()]
            for needle in needles:
                if needle not in text:
                    raise AssertionError("needle %r not in %s" % (needle, text[:200]))
                ctx.prove_pattern("helm", value, text, re.escape(needle), label=note)
            proven += 1
            continue
        seen = _seen(check, idx)
        want = _expect(second, check, pre)
        ctx.prove("helm", value, seen, want, label=note)
        proven += 1
    return proven


def _single(value, second):
    """Build a values dict with only the dotted ``value`` set to ``second``."""
    root = {}
    node = root
    keys = value.split(".")
    for key in keys[:-1]:
        node = node.setdefault(key, {})
    node[keys[-1]] = second
    return root


def _merge(base, extra):
    """Deep-merge ``extra`` into a copy of ``base`` (extra wins)."""
    out = dict(base)
    for key, val in extra.items():
        if key in out and isinstance(out[key], dict) and isinstance(val, dict):
            out[key] = _merge(out[key], val)
        else:
            out[key] = val
    return out


def _flag_in(idx, kind, name, flag):
    return any(arg.startswith(flag) for arg in _args(_doc(idx, kind, name)))


def server_dry_run(ctx):
    """Apply the full default render with --dry-run=server (real clusters only).

    First leg of the installation scenarios: it proves the chart output
    validates against the cluster's schemas before anything is installed.
    """
    if not hasattr(ctx.env, "mode") or ctx.env.mode != "real":
        return
    fd, values_file = os.mkstemp(suffix=".yaml", prefix="plat-")
    with os.fdopen(fd, "w") as fh:
        fh.write(yaml.safe_dump(_full_values(), sort_keys=False))
    try:
        cmd = ["helm", "template", RELEASE, str(CHART), "-n", NAMESPACE, "-f", values_file, "--include-crds"]
        proc = subprocess.run(cmd, capture_output=True, text=True, timeout=120)
        if proc.returncode != 0:
            raise AssertionError("helm template failed: %s" % proc.stderr[-500:])
        dry = subprocess.run(["kubectl", "apply", "--dry-run=server", "-f", "-"],
                             input=proc.stdout, capture_output=True, text=True, timeout=120)
        if dry.returncode != 0:
            raise AssertionError("server dry run refused: %s" % dry.stderr[-500:])
        ctx.prove("helm", "server.dry-run", dry.returncode, 0, label="the full render applies cleanly against the cluster schemas")
    finally:
        os.unlink(values_file)


def _full_values():
    """One values dict that switches every group of values (installation profiles)."""
    return {
        "controller": {
            "replicas": 1,
            "image": {"repository": "example.test/kubeadp", "tag": "plat-ctrl-1", "pullPolicy": "IfNotPresent"},
            "access": {"grantAny": True, "grantableRoles": ["plat-viewer"]},
        },
        "webhook": {"enabled": True, "port": 9444},
        "kubeadpConfig": {"agentDefaults": {"workspaceDir": "/plat-ws"}, "a2a": {"audit": {"enabled": True}}},
        "server": {
            "replicas": 1,
            "containerPort": 2746,
            "auth": {"enabled": True, "oidc": {"enabled": False}},
        },
        "tracker": {"enabled": True, "containerPort": 8100},
        "rbac": {"examples": {"enabled": True}},
        "hooks": {"preflight": {"enabled": True}, "preDelete": {"enabled": True}},
        "imagePullSecrets": [],
    }


# ---------------------------------------------------------------------------
# Scenarios of use: isolation (90 points) and upgrade (36 points)
# ---------------------------------------------------------------------------
#
# The scenario lines are registered as @c.scenario below once their probes
# are in place (mock scenario keys in mocks/scenarios.py, RuntimeClass
# discovery for gVisor and Kata, and the disposable-cluster workflow for
# upgrade).  Until then the lines simply stay open in the coverage gate,
# which is the honest state: no passing run proved them yet.


# (placeholder section — see areas/platform.md for the per-line plan)

# ---------------------------------------------------------------------------
# Prereq values per row
#
# Some values only take effect when another value switches a block on, or
# when the chart's required() fields are filled.  PREREQS maps such a row to
# the values that must be set alongside it so the effect is visible in the
# render; the sweep renders the row's value on top of these.
# ---------------------------------------------------------------------------

_OIDC_BASE = {
    "enabled": True,
    "issuer": "https://idp.example/realms/plat",
    "clientId": "plat-client",
    "redirectUrl": "https://ui.example/callback",
    "secretName": "plat-oidc",
}


def _oidc_pre(*exclude):
    data = dict(_OIDC_BASE)
    for key in exclude:
        data.pop(key, None)
    return {"server": {"auth": {"oidc": data}}}


_TRACKER_BASE = {
    "enabled": True,
    "secretName": "plat-trk",
    "config": {"tracker": {"url": "https://tracker.plat.example/api"}},
}

PREREQS = {}
for _key in (
    "allowUnverifiedEmail", "allowedGroups", "authParams", "caSecretName",
    "clientSecretKey", "cookieSecretKey", "discoveryUrl", "extraAudiences",
    "groupsClaim", "groupsPrefix", "postLogoutRedirectUrl", "requiredClaims",
    "requiredGroups", "scopes", "secretName", "sessionLifetime",
    "usernameClaim", "usernamePrefix",
):
    PREREQS["server.auth.oidc." + _key] = _oidc_pre()
PREREQS["server.auth.oidc.enabled"] = _oidc_pre("enabled")
PREREQS["server.auth.oidc.issuer"] = _oidc_pre("issuer")
PREREQS["server.auth.oidc.clientId"] = _oidc_pre("clientId")
PREREQS["server.auth.oidc.redirectUrl"] = _oidc_pre("redirectUrl")
PREREQS["server.tls.caKey"] = {"server": {"tls": {"secretName": "plat-tls"}}}
PREREQS["server.tls.caSecretName"] = {"server": {"tls": {"secretName": "plat-tls"}}}
for _key in ("annotations", "className", "hosts", "tls"):
    PREREQS["server.ingress." + _key] = {"server": {"ingress": {"enabled": True}}}
PREREQS["server.service.name"] = {"server": {"ingress": {"enabled": True, "hosts": [{"host": "ui.plat.example", "paths": [{"path": "/", "pathType": "Prefix"}]}]}}}
for _key in (
    "additionalRules", "annotations", "apiVersion", "filters", "hostnames",
    "httpsRedirect", "kind", "labels", "matches", "parentRefs",
):
    PREREQS["server.route.main." + _key] = {"server": {"route": {"main": {"enabled": True}}}}
PREREQS["server.portForward.subjects"] = {"server": {"portForward": {"enabled": True}}}
for _key in (
    "affinity", "config", "config.agents", "config.allowedAuthors",
    "config.labels", "config.labels.failed", "config.labels.inProgress",
    "config.labels.review", "config.tracker", "config.tracker.type",
    "config.tracker.url", "containerPort", "httpTimeout", "logLevel",
    "nodeSelector", "podSecurityContext", "podSecurityContext.runAsNonRoot",
    "podSecurityContext.seccompProfile",
    "podSecurityContext.seccompProfile.type", "resources", "resources.limits",
    "resources.limits.cpu", "resources.limits.memory", "resources.requests",
    "resources.requests.cpu", "resources.requests.memory", "securityContext",
    "securityContext.allowPrivilegeEscalation", "securityContext.capabilities",
    "securityContext.capabilities.drop", "securityContext.readOnlyRootFilesystem",
    "service", "service.annotations", "service.port", "service.type",
    "serviceAccount", "serviceAccount.annotations", "serviceAccount.name",
    "tolerations", "webhookSecretKey",
):
    PREREQS["tracker." + _key] = {"tracker": dict(_TRACKER_BASE)}
PREREQS["tracker.enabled"] = {
    "tracker": {k: v for k, v in _TRACKER_BASE.items() if k != "enabled"},
}
PREREQS["tracker.secretName"] = {
    "tracker": {k: v for k, v in _TRACKER_BASE.items() if k != "secretName"},
}
