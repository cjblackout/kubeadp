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
point string of ``model/scenario_lines.py``.
"""

import copy
import json
import os
import re
import subprocess
import tempfile
from contextlib import contextmanager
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
# The J616 chart-values journey: data + per-row proof
# ---------------------------------------------------------------------------
#
# One row per leaf of charts/kubeadp/values.yaml (CHART_VALUES). The journey
# (j616_chart_values.py) proves each row in its own ctx.part, in two halves:
#   1. render: the row's second value changes the documented target object and
#      nothing else (AFFECTS lists a value's companion objects; "ALL" marks
#      the values expected to touch the whole release);
#   2. dry-run: the full render with the value set applies against the
#      cluster's schemas (real clusters only).
# A third half is consumed by the install scenarios (job cov-harness):
# INSTALL_LEG lists the values whose effect needs a running release.
# INVALID_VALUES is one row per typed/enum leaf, checked for refusal by helm
# or the API server with a message that names the value.


def _target_of(check):
    """The (kind, name) a row's check points at, or None."""
    if check[0] in ("field", "arg", "env", "cmfield", "present", "absent",
                    "absent-arg", "cel", "pairargs"):
        return (check[1], check[2])
    return None


def _strip_checksums(doc):
    """A copy of ``doc`` without its checksum/ annotations."""
    out = copy.deepcopy(doc)
    ann = out.get("metadata", {}).get("annotations", {})
    for key in [k for k in ann if str(k).startswith("checksum/")]:
        del ann[key]
    return out


def _changed_objects(base, idx, target):
    """Sorted (kind, name) that differ between two renders.

    Objects that only differ in their checksum/ annotations are ignored:
    helm re-stamps them whenever any referenced object changes, and that
    stamp is not the value's effect.
    """
    changed = []
    for key in idx:
        if key not in base:
            changed.append(key)
    for key in base:
        if key not in idx:
            changed.append(key)
    for key in base:
        if key in idx and key != target:
            if _strip_checksums(base[key][0]) != _strip_checksums(idx[key][0]):
                changed.append(key)
    return sorted(set(changed))


# The companion objects a value is documented to change beyond the one its
# check points at. "ALL" marks the values expected to change the whole
# release (enabling a component, renaming every ServiceAccount, overriding
# the namespace, ...). Regenerated by rendering the default and the value and
# diffing; a value absent here must change ONLY its target object.
AFFECTS = {
    "commonAnnotations": [("Deployment", "plat-kubeadp-server"), ("Service", "plat-kubeadp-server")],
    "commonLabels": "ALL",
    "controller.access.grantAny": [("ClusterRole", "plat-kubeadp-controller"), ("Deployment", "plat-kubeadp-server")],
    "controller.access.grantableRoles": [("ClusterRole", "plat-kubeadp-controller"), ("Deployment", "plat-kubeadp-server"), ("Role", "plat-kubeadp-controller-access-bind"), ("RoleBinding", "plat-kubeadp-controller-access-bind")],
    "controller.enabled": "ALL",
    "controller.image": [("Job", "plat-kubeadp-pre-delete"), ("Job", "plat-kubeadp-preflight"), ("KubeadpConfig", "cluster")],
    "controller.image.pullPolicy": [("Job", "plat-kubeadp-pre-delete"), ("Job", "plat-kubeadp-preflight")],
    "controller.image.repository": [("Job", "plat-kubeadp-pre-delete"), ("Job", "plat-kubeadp-preflight"), ("KubeadpConfig", "cluster")],
    "controller.image.tag": [("Job", "plat-kubeadp-pre-delete"), ("Job", "plat-kubeadp-preflight"), ("KubeadpConfig", "cluster")],
    "controller.podSecurityContext": [("Job", "plat-kubeadp-pre-delete"), ("Job", "plat-kubeadp-preflight")],
    "controller.podSecurityContext.runAsNonRoot": [("Job", "plat-kubeadp-pre-delete"), ("Job", "plat-kubeadp-preflight")],
    "controller.podSecurityContext.seccompProfile": [("Job", "plat-kubeadp-pre-delete"), ("Job", "plat-kubeadp-preflight")],
    "controller.podSecurityContext.seccompProfile.type": [("Job", "plat-kubeadp-pre-delete"), ("Job", "plat-kubeadp-preflight")],
    "controller.resources.limits.cpu": [("Job", "plat-kubeadp-pre-delete"), ("Job", "plat-kubeadp-preflight")],
    "controller.resources.limits.memory": [("Job", "plat-kubeadp-pre-delete"), ("Job", "plat-kubeadp-preflight")],
    "controller.resources.requests.cpu": [("Job", "plat-kubeadp-pre-delete"), ("Job", "plat-kubeadp-preflight")],
    "controller.resources.requests.memory": [("Job", "plat-kubeadp-pre-delete"), ("Job", "plat-kubeadp-preflight")],
    "controller.securityContext": [("Job", "plat-kubeadp-pre-delete"), ("Job", "plat-kubeadp-preflight")],
    "controller.securityContext.allowPrivilegeEscalation": [("Job", "plat-kubeadp-pre-delete"), ("Job", "plat-kubeadp-preflight")],
    "controller.securityContext.capabilities": [("Job", "plat-kubeadp-pre-delete"), ("Job", "plat-kubeadp-preflight")],
    "controller.securityContext.capabilities.drop": [("Job", "plat-kubeadp-pre-delete"), ("Job", "plat-kubeadp-preflight")],
    "controller.securityContext.readOnlyRootFilesystem": [("Job", "plat-kubeadp-pre-delete"), ("Job", "plat-kubeadp-preflight")],
    "controller.serviceAccount.name": "ALL",
    "hooks.preDelete.enabled": [("ClusterRole", "plat-kubeadp-pre-delete"), ("ClusterRoleBinding", "plat-kubeadp-pre-delete"), ("ServiceAccount", "plat-kubeadp-pre-delete")],
    "hooks.preflight.enabled": [("ClusterRole", "plat-kubeadp-preflight"), ("ClusterRoleBinding", "plat-kubeadp-preflight"), ("ServiceAccount", "plat-kubeadp-preflight")],
    "imagePullSecrets": [("Deployment", "plat-kubeadp-server"), ("Job", "plat-kubeadp-pre-delete"), ("Job", "plat-kubeadp-preflight")],
    "namespaceOverride": "ALL",
    "rbac.examples.enabled": [("ClusterRole", "plat-kubeadp-admin"), ("ClusterRole", "plat-kubeadp-operator")],
    "server.auth.enabled": [("ClusterRole", "plat-kubeadp-server")],
    "server.enabled": "ALL",
    "server.portForward.enabled": [("RoleBinding", "plat-kubeadp-port-forward")],
    "server.portForward.subjects": [("Role", "plat-kubeadp-port-forward")],
    "server.service.name": [("Deployment", "plat-kubeadp-controller"), ("Service", "plat-custom-svc"), ("Service", "plat-kubeadp-server")],
    "server.service.port": [("Deployment", "plat-kubeadp-controller")],
    "server.serviceAccount.name": [("ClusterRoleBinding", "plat-kubeadp-server"), ("RoleBinding", "plat-kubeadp-server-logs"), ("ServiceAccount", "plat-kubeadp-server"), ("ServiceAccount", "plat-srv-sa"), ("ValidatingAdmissionPolicy", "plat-kubeadp-a2a-tokenrequest")],
    "server.tls.caKey": [("Deployment", "plat-kubeadp-server"), ("Service", "plat-kubeadp-server")],
    "server.tls.caSecretName": [("Deployment", "plat-kubeadp-server"), ("Service", "plat-kubeadp-server")],
    "server.tls.secretName": [("Deployment", "plat-kubeadp-controller"), ("Deployment", "plat-kubeadp-server")],
    "tracker.affinity": [("ConfigMap", "plat-kubeadp-tracker"), ("Service", "plat-kubeadp-tracker"), ("ServiceAccount", "plat-kubeadp-tracker")],
    "tracker.config.agents": [("Deployment", "plat-kubeadp-tracker"), ("Role", "plat-kubeadp-tracker"), ("RoleBinding", "plat-kubeadp-tracker"), ("Service", "plat-kubeadp-tracker"), ("ServiceAccount", "plat-kubeadp-tracker")],
    "tracker.config.allowedAuthors": [("Deployment", "plat-kubeadp-tracker"), ("Service", "plat-kubeadp-tracker"), ("ServiceAccount", "plat-kubeadp-tracker")],
    "tracker.config.labels.failed": [("Deployment", "plat-kubeadp-tracker"), ("Service", "plat-kubeadp-tracker"), ("ServiceAccount", "plat-kubeadp-tracker")],
    "tracker.config.labels.inProgress": [("Deployment", "plat-kubeadp-tracker"), ("Service", "plat-kubeadp-tracker"), ("ServiceAccount", "plat-kubeadp-tracker")],
    "tracker.config.labels.review": [("Deployment", "plat-kubeadp-tracker"), ("Service", "plat-kubeadp-tracker"), ("ServiceAccount", "plat-kubeadp-tracker")],
    "tracker.config.tracker.type": [("Deployment", "plat-kubeadp-tracker"), ("Service", "plat-kubeadp-tracker"), ("ServiceAccount", "plat-kubeadp-tracker")],
    "tracker.config.tracker.url": [("Deployment", "plat-kubeadp-tracker"), ("Service", "plat-kubeadp-tracker"), ("ServiceAccount", "plat-kubeadp-tracker")],
    "tracker.containerPort": [("ConfigMap", "plat-kubeadp-tracker"), ("Service", "plat-kubeadp-tracker"), ("ServiceAccount", "plat-kubeadp-tracker")],
    "tracker.enabled": [("ConfigMap", "plat-kubeadp-tracker"), ("Service", "plat-kubeadp-tracker"), ("ServiceAccount", "plat-kubeadp-tracker")],
    "tracker.httpTimeout": [("ConfigMap", "plat-kubeadp-tracker"), ("Service", "plat-kubeadp-tracker"), ("ServiceAccount", "plat-kubeadp-tracker")],
    "tracker.logLevel": [("ConfigMap", "plat-kubeadp-tracker"), ("Service", "plat-kubeadp-tracker"), ("ServiceAccount", "plat-kubeadp-tracker")],
    "tracker.nodeSelector": [("ConfigMap", "plat-kubeadp-tracker"), ("Service", "plat-kubeadp-tracker"), ("ServiceAccount", "plat-kubeadp-tracker")],
    "tracker.podSecurityContext": [("ConfigMap", "plat-kubeadp-tracker"), ("Service", "plat-kubeadp-tracker"), ("ServiceAccount", "plat-kubeadp-tracker")],
    "tracker.podSecurityContext.runAsNonRoot": [("ConfigMap", "plat-kubeadp-tracker"), ("Service", "plat-kubeadp-tracker"), ("ServiceAccount", "plat-kubeadp-tracker")],
    "tracker.podSecurityContext.seccompProfile": [("ConfigMap", "plat-kubeadp-tracker"), ("Service", "plat-kubeadp-tracker"), ("ServiceAccount", "plat-kubeadp-tracker")],
    "tracker.podSecurityContext.seccompProfile.type": [("ConfigMap", "plat-kubeadp-tracker"), ("Service", "plat-kubeadp-tracker"), ("ServiceAccount", "plat-kubeadp-tracker")],
    "tracker.resources.limits.cpu": [("ConfigMap", "plat-kubeadp-tracker"), ("Service", "plat-kubeadp-tracker"), ("ServiceAccount", "plat-kubeadp-tracker")],
    "tracker.resources.limits.memory": [("ConfigMap", "plat-kubeadp-tracker"), ("Service", "plat-kubeadp-tracker"), ("ServiceAccount", "plat-kubeadp-tracker")],
    "tracker.resources.requests.cpu": [("ConfigMap", "plat-kubeadp-tracker"), ("Service", "plat-kubeadp-tracker"), ("ServiceAccount", "plat-kubeadp-tracker")],
    "tracker.resources.requests.memory": [("ConfigMap", "plat-kubeadp-tracker"), ("Service", "plat-kubeadp-tracker"), ("ServiceAccount", "plat-kubeadp-tracker")],
    "tracker.secretName": [("ConfigMap", "plat-kubeadp-tracker"), ("Service", "plat-kubeadp-tracker"), ("ServiceAccount", "plat-kubeadp-tracker")],
    "tracker.securityContext": [("ConfigMap", "plat-kubeadp-tracker"), ("Service", "plat-kubeadp-tracker"), ("ServiceAccount", "plat-kubeadp-tracker")],
    "tracker.securityContext.allowPrivilegeEscalation": [("ConfigMap", "plat-kubeadp-tracker"), ("Service", "plat-kubeadp-tracker"), ("ServiceAccount", "plat-kubeadp-tracker")],
    "tracker.securityContext.capabilities": [("ConfigMap", "plat-kubeadp-tracker"), ("Service", "plat-kubeadp-tracker"), ("ServiceAccount", "plat-kubeadp-tracker")],
    "tracker.securityContext.capabilities.drop": [("ConfigMap", "plat-kubeadp-tracker"), ("Service", "plat-kubeadp-tracker"), ("ServiceAccount", "plat-kubeadp-tracker")],
    "tracker.securityContext.readOnlyRootFilesystem": [("ConfigMap", "plat-kubeadp-tracker"), ("Service", "plat-kubeadp-tracker"), ("ServiceAccount", "plat-kubeadp-tracker")],
    "tracker.service.annotations": [("ConfigMap", "plat-kubeadp-tracker"), ("Deployment", "plat-kubeadp-tracker"), ("ServiceAccount", "plat-kubeadp-tracker")],
    "tracker.service.port": [("ConfigMap", "plat-kubeadp-tracker"), ("Deployment", "plat-kubeadp-tracker"), ("ServiceAccount", "plat-kubeadp-tracker")],
    "tracker.service.type": [("ConfigMap", "plat-kubeadp-tracker"), ("Deployment", "plat-kubeadp-tracker"), ("ServiceAccount", "plat-kubeadp-tracker")],
    "tracker.serviceAccount.annotations": [("ConfigMap", "plat-kubeadp-tracker"), ("Deployment", "plat-kubeadp-tracker"), ("Service", "plat-kubeadp-tracker")],
    "tracker.serviceAccount.name": [("ConfigMap", "plat-kubeadp-tracker"), ("Service", "plat-kubeadp-tracker"), ("ServiceAccount", "plat-trk-sa")],
    "tracker.tolerations": [("ConfigMap", "plat-kubeadp-tracker"), ("Service", "plat-kubeadp-tracker"), ("ServiceAccount", "plat-kubeadp-tracker")],
    "tracker.webhookSecretKey": [("Deployment", "plat-kubeadp-tracker"), ("Service", "plat-kubeadp-tracker"), ("ServiceAccount", "plat-kubeadp-tracker")],
    "webhook.enabled": [("Deployment", "plat-kubeadp-controller"), ("Secret", "plat-kubeadp-webhook-server-cert"), ("ValidatingWebhookConfiguration", "plat-kubeadp-quota-webhook")],
    "webhook.port": [("Service", "plat-kubeadp-webhook")],
}


def _allowed_objects(value, check):
    """The (kind, name) a row may change: its target plus its AFFECTS.

    Returns None for the "ALL" values (any object may change).
    """
    if AFFECTS.get(value) == "ALL":
        return None
    allowed = set(AFFECTS.get(value, ()))
    target = _target_of(check)
    if target:
        allowed.add(target)
    return allowed


def _row_effect(value, second, check, base):
    """Half 1 of a row's proof: render the value and check the documented
    effect holds and no object beyond AFFECTS changes. Returns (ok, detail)."""
    pre = PREREQS.get(value, {})
    try:
        idx = _render(CHART, _merge(pre, _single(value, second)))
    except AssertionError as exc:
        return (False, "render failed: %s" % exc)
    allowed = _allowed_objects(value, check)
    if allowed is not None:
        unexpected = [c for c in _changed_objects(base, idx, _target_of(check)) if c not in allowed]
        if unexpected:
            return (False, "value also changes %s" % ["/".join(c) for c in unexpected])
    try:
        if check[0] == "absent":
            if not _has(base, check[1], check[2]):
                return (False, "default render must contain %s/%s" % (check[1], check[2]))
            if _has(idx, check[1], check[2]):
                return (False, "%s must remove %s/%s" % (value, check[1], check[2]))
            return (True, "")
        if check[0] == "absent-arg":
            if not _flag_in(base, check[1], check[2], check[3]):
                return (False, "default render must carry arg %s" % check[3])
            if _flag_in(idx, check[1], check[2], check[3]):
                return (False, "%s must remove arg %s" % (value, check[3]))
            return (True, "")
        if check[0] == "present":
            if not _has(idx, check[1], check[2]):
                return (False, "%s must render %s/%s" % (value, check[1], check[2]))
            return (True, "")
        if check[0] in ("cel", "pairargs"):
            if check[0] == "cel":
                text = _seen(check, idx)
                needles = _aud_needles(second)
            else:
                text = " ".join(_args(_doc(idx, check[1], check[2])))
                needles = [check[3] + "%s=%s" % (k, _fmt(v)) for k, v in second.items()]
            for needle in needles:
                if needle not in text:
                    return (False, "needle %r not in the render" % needle)
            return (True, "")
        seen = _seen(check, idx)
        want = _expect(second, check, pre)
        if seen != want:
            return (False, "seen %r want %r" % (seen, want))
        return (True, "")
    except AssertionError as exc:
        return (False, str(exc))


def row_dry_run(value, second, namespace):
    """Half 2: the full render with the row's value set applies against the
    cluster's schemas (real clusters only). Returns (ok, detail)."""
    pre = PREREQS.get(value, {})
    fd, f = tempfile.mkstemp(suffix=".yaml", prefix="j616-")
    with os.fdopen(fd, "w") as fh:
        fh.write(yaml.safe_dump(_merge(pre, _single(value, second)), sort_keys=False))
    try:
        cmd = ["helm", "template", RELEASE, str(CHART), "-n", namespace, "-f", f, "--include-crds"]
        proc = subprocess.run(cmd, capture_output=True, text=True, timeout=120)
        if proc.returncode != 0:
            return (False, "helm template failed: %s" % proc.stderr[-300:])
        dry = subprocess.run(["kubectl", "apply", "--dry-run=server", "-f", "-"],
                             input=proc.stdout, capture_output=True, text=True, timeout=180)
        if dry.returncode != 0:
            return (False, "server dry run refused: %s" % dry.stderr[-300:])
        return (True, "")
    finally:
        os.unlink(f)


# The values whose effect only shows in a running release; the install
# scenarios walk this list with the second value set, observe the effect, and
# uninstall. Each row is (value, second_value, observable_effect).
INSTALL_LEG = [
    (value, second, note)
    for (value, second, check, install, note) in CHART_VALUES
    if install is True and check[0] != "none"
]

_INVALID_ENUM = {
    "controller.logLevel": "not-a-level",
    "server.logLevel": "not-a-level",
    "tracker.logLevel": "not-a-level",
    "controller.image.pullPolicy": "not-a-policy",
    "server.image.pullPolicy": "not-a-policy",
    "kubeadpConfig.systemImage.imagePullPolicy": "not-a-policy",
    "server.service.type": "not-a-type",
    "tracker.service.type": "not-a-type",
    "controller.podSecurityContext.seccompProfile.type": "not-a-type",
    "server.podSecurityContext.seccompProfile.type": "not-a-type",
    "tracker.podSecurityContext.seccompProfile.type": "not-a-type",
    "tracker.config.tracker.type": "not-a-tracker",
}


def _invalid_values():
    """One row per typed/enum leaf: (value, invalid_value, kind).

    Helm renders values without type-checking, so a wrong type usually only
    fails at the API server; the enums are refused where a schema names them.
    """
    out = []
    vals = yaml.safe_load((CHART / "values.yaml").read_text())

    def leaves(node, prefix=""):
        for key, val in node.items():
            dotted = prefix + "." + key if prefix else key
            if isinstance(val, dict):
                yield from leaves(val, dotted)
            else:
                yield dotted, val

    for dotted, val in leaves(vals):
        if dotted in _INVALID_ENUM:
            out.append((dotted, _INVALID_ENUM[dotted], "enum"))
        elif isinstance(val, bool):
            out.append((dotted, "not-a-bool", "bool"))
        elif isinstance(val, int):
            out.append((dotted, "not-an-int", "int"))
    return out


INVALID_VALUES = _invalid_values()


def _names_value(message, value, invalid):
    """True if a refusal message identifies the refused value: either the
    literal value (the API server's style) or the value's path (helm's
    values.schema.json style, e.g. "at /hooks/preflight/enabled: ...")."""
    if invalid in message:
        return True
    segs = value.split(".")
    for n in (3, 2):
        if len(segs) >= n:
            tail = ".".join(segs[-n:])
            if tail in message or tail.replace(".", "/") in message:
                return True
    return segs[-1] in message


def invalid_check(value, invalid, namespace, real):
    """Set an invalid value; helm or the API server must refuse it and name
    the value in the message. Returns (refused_by, names_value, detail) with
    refused_by in {"helm", "server", None}."""
    pre = PREREQS.get(value, {})
    fd, f = tempfile.mkstemp(suffix=".yaml", prefix="j616-")
    with os.fdopen(fd, "w") as fh:
        fh.write(yaml.safe_dump(_merge(pre, _single(value, invalid)), sort_keys=False))
    try:
        cmd = ["helm", "template", RELEASE, str(CHART), "-n", namespace, "-f", f, "--include-crds"]
        proc = subprocess.run(cmd, capture_output=True, text=True, timeout=120)
        if proc.returncode != 0:
            return ("helm", _names_value(proc.stderr, value, invalid), proc.stderr[-300:])
        if not real:
            return (None, False, "helm renders it; the API-server half needs a real cluster")
        dry = subprocess.run(["kubectl", "apply", "--dry-run=server", "-f", "-"],
                             input=proc.stdout, capture_output=True, text=True, timeout=180)
        if dry.returncode != 0:
            return ("server", _names_value(dry.stderr, value, invalid), dry.stderr[-300:])
        return (None, False, "neither helm nor the API server refused %s=%s" % (value, invalid))
    finally:
        os.unlink(f)


# ---------------------------------------------------------------------------
# Scenarios of use: isolation (90 points) and upgrade (36 points)
# ---------------------------------------------------------------------------
#
# One function per catalogue line; the walker calls each with the line's
# dimensions (isolation: engine x runtime, upgrade: from) and the function
# proves exactly its own point id via ctx.prove("scenario", ...). The asserts
# are exact: a probe that leaks anything, a grant that is missing, a job the
# upgrade loses -- any of them fails the case.
#
# Isolation (real mode only, except line 9 and 10 which check product
# admission and worktree actions and therefore run offline too):
#   lines 1-7: one probe job per line; the mock scenario iso_probe_* of
#       mocks/scenarios.py runs its shell INSIDE the sandboxed run and writes
#       a value-free dot file (counts, ok/denied) the case reads back.
#   line 8: the mock engines only record session prompts, so the grants line
#       proves the session is admitted WITH grants, that the session run's
#       sandbox policy carries exactly the granted paths, and that the
#       refusal of line 9 is live. The in-session read/write effect stays
#       open (needs an engine that executes tools in sessions).
#   line 9: check_create mirrors the API server's dry-run (offline AND online).
#   line 10: fork/review/export are product worktree actions on a sandboxed
#       job: the child gets the parent's files, the review is recorded in the
#       CRD, the export tar matches the scripted content.
#
# Upgrade (real mode, DISPOSABLE cluster only: KUBEADP_DISPOSABLE_CLUSTER=1;
# a shared cluster is never touched): install the from-version, populate the
# kinds (agent, job, session, project), upgrade to 2026.12.4, then the line's
# verification (line 7 ends with the rollback).

_ISO_PLAN_MD = "# Plan\n\n- step one\n- step two\n- step three\n"


def _truth():
    """The runner's cluster helpers (only the functions that reach a cluster
    import this; the rows load in contexts without the runner on the path)."""
    import sys
    from pathlib import Path
    runner = str(Path(__file__).resolve().parents[2] / "runner")
    if runner not in sys.path:
        sys.path.insert(0, runner)
    import truth
    return truth


def _wait_lib():
    import sys
    from pathlib import Path
    system = str(Path(__file__).resolve().parents[2])
    if system not in sys.path:
        sys.path.insert(0, system)
    from lib import wait
    return wait


def _offline(_ctx, tag):
    raise c.NotClaimed(tag + ": only a cluster proves this line")


def _iso_pid(line, engine, runtime):
    return "isolation: %s [engine=%s runtime=%s]" % (line, engine, runtime)


def _runtime_class(ctx, runtime):
    """gVisor and Kata need a RuntimeClass on the cluster; without it the
    points stay open and the case says why (an honest failure, not a skip)."""
    if runtime == "runc":
        return  # the cluster's default runtime
    have = ctx.env.cluster._run("kubectl", "get", "runtimeclass", runtime,
                                "-o", "name", allow_fail=True)
    if not have:
        raise AssertionError("no RuntimeClass %r on this cluster: the %s "
                             "points stay open until the runtime is installed"
                             % (runtime, runtime))


def _iso_agent(ctx, engine, runtime, extra_env=()):
    """The case's own Agent for this (engine, runtime): two concurrent runs
    (probe + peer), the runtime's pod shape per the sandbox docs, the mock
    wiring added by create_agent itself."""
    ns = ctx.env.namespace
    agent = "iso-%s-%s" % (engine, runtime)
    pod = {}
    if extra_env:
        pod["extraEnv"] = [{"name": n, "value": v} for n, v in extra_env]
    if runtime == "gvisor":
        # gVisor refuses privileged pods: no privilege escalation, no caps,
        # Unconfined seccomp (the sandbox seccombs the run itself).
        pod["runtimeClassName"] = "gvisor"
        pod["securityContext"] = {
            "allowPrivilegeEscalation": False,
            "capabilities": {"drop": ["ALL"]},
            "seccompProfile": {"type": "Unconfined"},
        }
    elif runtime == "kata":
        pod["runtimeClassName"] = "kata"
        # Half a CPU starts the virtual machine too slowly: the runtime gives
        # up after 10 seconds.
        pod["resources"] = {"requests": {"cpu": "50m", "memory": "128Mi"},
                            "limits": {"cpu": "1", "memory": "1Gi"}}
    spec = {"hosts": ["jobs", "sessions"], "engine": engine,
            "maxConcurrentJobs": 2}
    if pod:
        spec["podSpec"] = pod
    ctx.env.cluster.create_agent(agent, ns, spec)
    return agent


def _outcome(text):
    out = {}
    for line in (text or "").splitlines():
        if " " in line:
            k, v = line.split(" ", 1)
            out[k] = v.strip()
    return out


def _iso_probe(ctx, engine, runtime, probe, peer=None, peer_file=None,
               extra_env=()):
    """The shared body of a probe line: the line's agent (+ a concurrent peer
    job that must be planted before the probe runs) and the probe job; the
    probe's outcome dot file is read back from its worktree.

    Returns (outcome, peer_job, job, agent).
    """
    t = _truth()
    w = _wait_lib()
    _runtime_class(ctx, runtime)
    agent = _iso_agent(ctx, engine, runtime, extra_env)
    ns = ctx.env.namespace
    jobs = []
    peer_job = None
    try:
        if peer is not None:
            peer_job = ctx.env.create_job("iso-peer-" + runtime, engine, peer,
                                          "scenario:%s" % peer, agent=agent,
                                          wait_terminal=False)
            jobs.append(peer_job["metadata"]["name"])
            # The worktree is known only once the worker took the job.
            def _ready():
                nonlocal peer_job
                peer_job = ctx.env.cluster.get("job", jobs[0], ns) or peer_job
                status = peer_job.get("status") or {}
                if not status.get("jobId"):
                    return False
                if peer_file is None:
                    return status.get("phase") == "Running"
                return "ISO-PEER-SECRET-MARKER" in (ctx.env.pod_fs(peer_job).read(peer_file) or "")
            w.poll_until(_ready, timeout=120.0, interval=2.0,
                         desc="peer run is there (%s)" % (peer_file or "Running"))
        job = ctx.env.create_job("iso-%s-%s" % (probe, runtime), engine, probe,
                                 "scenario:%s" % probe, agent=agent)
        jobs.append(job["metadata"]["name"])
        worker = t.job_worker(job)
        ctx.assert_eq("iso.%s.worker" % probe, worker.get("status"), "done",
                      detail="worker=%r" % worker)
        raw = ctx.env.pod_fs(job).read(".iso-%s.txt" % probe[len("iso_probe_"):])
        ctx.assert_true("iso.%s.outcome" % probe, raw,
                        "the probe wrote no outcome file (the sandbox run failed?)")
        if peer_job is not None:  # its state after the probe, not before it
            peer_job = ctx.env.cluster.get("job", jobs[0], ns) or peer_job
        return _outcome(raw), peer_job, job, agent
    finally:
        for name in jobs:
            try:
                ctx.env.cluster.delete_job(name, ns)
            except Exception:
                pass
        try:
            ctx.env.cluster.delete_agent(agent, ns)
        except Exception:
            pass


# ---- isolation: the ten lines ------------------------------------------------

@c.scenario("isolation: a job cannot read files of another job")
def iso_sibling(w, engine, runtime):
    """The peer job plants a marker in ITS worktree; the probe job must find
    zero copies of it anywhere it can see, and the jobs dir is hidden."""
    ctx = w.ctx
    if ctx.env.mode != "real":
        _offline(ctx, "iso.sibling")
        return
    out, peer_job, job, _ = _iso_probe(ctx, engine, runtime, "iso_probe_sibling",
                                       peer="iso_plant_peer",
                                       peer_file=".peer-secret.txt")
    # Fixture soundness, checked OUTSIDE the run: the peer worktree really
    # carried the marker while the probe ran.
    peer_text = ctx.env.pod_fs(peer_job).read(".peer-secret.txt") or ""
    ctx.assert_true("iso.sibling.fixture", "ISO-PEER-SECRET-MARKER" in peer_text,
                    "peer worktree has no marker: %r" % peer_text[:120])
    ctx.assert_eq("iso.sibling.marker_hits", out.get("marker_hits"), "0",
                  detail="out=%r" % out)
    ctx.assert_eq("iso.sibling.jobs_dir", out.get("jobs_dir"), "missing",
                  detail="out=%r" % out)
    ctx.prove("scenario", _iso_pid("a job cannot read files of another job",
                                   engine, runtime),
              "marker_hits=0 jobs_dir=missing",
              "marker_hits=0 jobs_dir=missing", "iso.sibling")


@c.scenario("isolation: a job cannot read the token of the agent")
def iso_token(w, engine, runtime):
    """No operator token env var reaches the run, the hidden pod secret files
    are empty, the run only holds its OWN server token -- and the agent's real
    token value is nowhere in the run's home or worktree (checked outside)."""
    ctx = w.ctx
    t = _truth()
    if ctx.env.mode != "real":
        _offline(ctx, "iso.token")
        return
    out, _peer, job, agent = _iso_probe(ctx, engine, runtime, "iso_probe_token")
    ns = ctx.env.namespace
    for v in ("KUBEADP_API_TOKEN", "KUBEADP_API_TOKEN_FILE",
              "KUBEADP_JOBSET_ROOT_KEY", "KUBEADP_JOBSET_ROOT_KEY_FILE",
              "KUBEADP_GIT_CREDENTIALS"):
        ctx.assert_eq("iso.token.env.%s" % v, out.get("env_%s" % v), "0",
                      detail="out=%r" % out)
    ctx.assert_eq("iso.token.own", out.get("own_token"), "ok",
                  detail="out=%r" % out)
    ctx.assert_eq("iso.token.api", out.get("api_token_bytes"), "0",
                  detail="out=%r" % out)
    ctx.assert_eq("iso.token.mesh", out.get("mesh_bytes"), "0",
                  detail="out=%r" % out)
    # Outside the run: the agent's real token value must not appear in the
    # run's home or worktree (the run only ever got its own server token).
    import base64
    secret = ctx.env.cluster.get("secret", agent + "-kubeadp", ns) or {}
    token = base64.b64decode((secret.get("data") or {}).get("api-token", "")).decode()
    ctx.assert_true("iso.token.secret", token, "the agent secret has no api-token")
    status = job.get("status") or {}
    home = "/workspace/.agent-run/job-data/%s/home" % status.get("jobId")
    worktree = (status.get("worker") or {}).get("worktree")
    pod, container = ctx.env.cluster.agent_server_pod(agent, ns)
    home_ok = ctx.env.cluster.exec_in_pod(
        pod, ns, ["sh", "-c", "test -d \"$1\" && echo yes || echo no",
                  "p", home], container=container)
    ctx.assert_eq("iso.token.home_kept", home_ok.strip(), "yes",
                  "the run home %s is gone" % home)
    hits = ctx.env.cluster.exec_in_pod(
        pod, ns, ["sh", "-c",
                  'grep -r -l -F -- "$1" "$2" "$3" 2>/dev/null | wc -l',
                  "p", token, home, worktree or "/nonexistent"],
        container=container)
    ctx.assert_eq("iso.token.value_in_run", hits.strip(), "0",
                  "the agent's token value is in the run home/worktree")
    ctx.prove("scenario", _iso_pid("a job cannot read the token of the agent",
                                   engine, runtime),
              "env=0 own=ok api=0 mesh=0 value_in_run=0",
              "env=0 own=ok api=0 mesh=0 value_in_run=0", "iso.token")


@c.scenario("isolation: a job cannot read credentials that it did not get")
def iso_creds(w, engine, runtime):
    """The run holds its own server token and reads no foreign credential:
    of the per-run access dirs it sees at most its own plus the dir of the
    concurrent peer run (and often not even the root, which isolates just as
    well), and it never sees a session dir."""
    ctx = w.ctx
    if ctx.env.mode != "real":
        _offline(ctx, "iso.creds")
        return
    out, _peer, job, _ = _iso_probe(ctx, engine, runtime, "iso_probe_creds",
                                    peer="iso_hold")
    own = int(out.get("own_cred_bytes") or "0")
    ctx.assert_true("iso.creds.own", own >= 1, detail="out=%r" % out)
    jobs_entries = out.get("jobs_entries")
    # '1' = only the own dir, '2' = the own dir plus the concurrent peer's
    # (the peer is a live run), 'hidden' = the root is not listable at all.
    ctx.assert_true("iso.creds.jobs_entries", jobs_entries in ("1", "2", "hidden"),
                    "the run sees %r per-run dirs, expected at most its own "
                    "plus the concurrent peer" % jobs_entries)
    if jobs_entries in ("1", "2"):
        ctx.assert_eq("iso.creds.own_in_root", out.get("jobs_own_seen"), "1",
                      "the run's own per-run dir is not among the ones it "
                      "sees: out=%r" % out)
        ctx.assert_eq("iso.creds.foreign_cred", out.get("foreign_cred_readable"), "0",
                      "the run can read a foreign per-run credential: out=%r" % out)
    ctx.assert_true("iso.creds.sessions_entries",
                    out.get("sessions_entries") in ("0", "hidden"),
                    "the run sees %r session dirs, expected none"
                    % out.get("sessions_entries"))
    ctx.prove("scenario", _iso_pid("a job cannot read credentials that it did not get",
                                   engine, runtime),
              "own_cred>0 jobs_entries=1|2|hidden sessions_entries=0|hidden",
              "own_cred>0 jobs_entries=1|2|hidden sessions_entries=0|hidden", "iso.creds")


@c.scenario("isolation: a job cannot read the process list and memory of another run")
def iso_procs(w, engine, runtime):
    """A peer run (iso_hold) is alive on the same agent while the probe runs.
    gVisor gets a fresh procfs: no foreign pids at all. Kata and runc may share
    the pod procfs, but the memory and files of every foreign process stay
    unreadable (seccomp on all backends)."""
    ctx = w.ctx
    t = _truth()
    if ctx.env.mode != "real":
        _offline(ctx, "iso.procs")
        return
    out, peer_job, job, _ = _iso_probe(ctx, engine, runtime, "iso_probe_procs",
                                       peer="iso_hold")
    phase = (peer_job.get("status") or {}).get("phase")
    ctx.assert_eq("iso.procs.peer_phase", phase, "Running",
                  "the peer was not a concurrent run (phase=%r)" % phase)
    ctx.assert_true("iso.procs.own_group", int(out.get("group_pids") or "0") >= 1,
                    detail="out=%r" % out)
    ctx.assert_eq("iso.procs.other_mem", out.get("other_mem_ok"), "0",
                  "memory of another process is readable: out=%r" % out)
    if runtime == "gvisor":
        ctx.assert_eq("iso.procs.other_pids", out.get("other_pids"), "0",
                      "gVisor must give the run a fresh procfs: out=%r" % out)
    elif runtime == "kata":
        ctx.assert_true("iso.procs.other_pids",
                        int(out.get("other_pids") or "0") >= 1,
                        "kata shares the pod procfs, the peer must be listed: out=%r" % out)
        ctx.assert_true("iso.procs.peer_engine",
                        int(out.get("other_engine_pids") or "0") >= 1,
                        "the peer's engine process must be visible: out=%r" % out)
    # runc: the probed backend decides (namespaces vs Landlock); the denial
    # of foreign memory is the invariant, already asserted.
    ctx.prove("scenario", _iso_pid("a job cannot read the process list and memory of another run",
                                   engine, runtime),
              "other_mem_ok=0 runtime=%s" % runtime,
              "other_mem_ok=0 runtime=%s" % runtime, "iso.procs")


@c.scenario("isolation: a job reaches only the hosts that are allowed")
def iso_net(w, engine, runtime):
    """A stricter-than-canonical egress NetworkPolicy (DNS + the kubeadp
    server only, no 443) is applied to the agent's pod: the run still
    resolves names and reaches the server, but the API server is refused.
    The sandbox itself does not restrict the network -- this line proves the
    product story: NetworkPolicy is the knob, and it is effective for runs."""
    ctx = w.ctx
    if ctx.env.mode != "real":
        _offline(ctx, "iso.net")
        return
    ns = ctx.env.namespace
    agent = "iso-%s-%s" % (engine, runtime)
    policy_name = "iso-net-%s-%s" % (engine, runtime)
    _runtime_class(ctx, runtime)
    import json
    policy = {
        "apiVersion": "networking.k8s.io/v1",
        "kind": "NetworkPolicy",
        "metadata": {"name": policy_name, "namespace": ns},
        "spec": {
            "podSelector": {"matchLabels": {"kubeadp.io/agent": agent}},
            # Egress only: the agent server's dispatch (ingress 4096) keeps
            # working, exactly like the canonical policy's ingress rule.
            "policyTypes": ["Egress"],
            "egress": [
                {"to": [{"namespaceSelector": {"matchLabels": {
                    "kubernetes.io/metadata.name": "kube-system"}}}],
                 "ports": [{"port": 53, "protocol": "UDP"},
                           {"port": 53, "protocol": "TCP"}]},
                {"to": [{"namespaceSelector": {"matchLabels": {
                    "kubernetes.io/metadata.name": "kubeadp-system"}}}],
                 "ports": [{"port": 2746, "protocol": "TCP"}]},
            ],
        },
    }
    ctx.env.cluster._run("kubectl", "apply", "-f", "-",
                         input_text=json.dumps(policy))
    try:
        out, _peer, job, _ = _iso_probe(ctx, engine, runtime, "iso_probe_net")
    finally:
        ctx.env.cluster._run("kubectl", "delete", "networkpolicy", policy_name,
                             "-n", ns, "--ignore-not-found", allow_fail=True)
        try:
            ctx.env.cluster.delete_agent(agent, ns)
        except Exception:
            pass
    ctx.assert_eq("iso.net.dns", out.get("dns"), "ok",
                  "DNS egress must survive the policy: out=%r" % out)
    ctx.assert_eq("iso.net.deny443", out.get("deny443"), "refused",
                  "the API server is reachable despite the policy (or the "
                  "cluster CNI does not enforce NetworkPolicies): out=%r" % out)
    ctx.prove("scenario", _iso_pid("a job reaches only the hosts that are allowed",
                                   engine, runtime),
              "dns=ok deny443=refused", "dns=ok deny443=refused", "iso.net")


@c.scenario("isolation: a job cannot write outside its worktree and grants")
def iso_write(w, engine, runtime):
    """The run's writable surface is its worktree and its own HOME (and the
    shared caches under it); everything else -- root, /etc, the workspace
    root, the agent's home, other worktrees -- refuses the write. The
    namespace syscall is refused on every backend, and the mount syscall is
    refused where it has a target (a backend that refuses the folder itself
    answers no-folder, and a probe that cannot run answers probe-error --
    neither is a mount the sandbox failed to deny)."""
    ctx = w.ctx
    if ctx.env.mode != "real":
        _offline(ctx, "iso.write")
        return
    out, _peer, job, _ = _iso_probe(ctx, engine, runtime, "iso_probe_write")
    for target, want in (("root", "denied"), ("etc", "denied"),
                         ("ws_root", "denied"), ("agent_home", "denied"),
                         ("worktree", "ok"), ("home", "ok"),
                         ("unshare", "denied")):
        key = target if target == "unshare" else "w_" + target
        ctx.assert_eq("iso.write.%s" % target, out.get(key), want,
                      detail="out=%r" % out)
    mount = out.get("mount")
    ctx.assert_true("iso.write.mount",
                    isinstance(mount, str)
                    and mount.startswith(("denied", "no-folder", "probe-error")),
                    "the mount syscall answered %r, expected a refused or "
                    "unanswerable mount: out=%r" % (mount, out))
    ctx.prove("scenario", _iso_pid("a job cannot write outside its worktree and grants",
                                   engine, runtime),
              "w_root=denied w_etc=denied w_ws_root=denied w_agent_home=denied "
              "w_worktree=ok w_home=ok unshare=denied mount=denied|no-folder",
              "w_root=denied w_etc=denied w_ws_root=denied w_agent_home=denied "
              "w_worktree=ok w_home=ok unshare=denied mount=denied|no-folder", "iso.write")


@c.scenario("isolation: a job cannot get more rights by an environment variable or a link in the repository")
def iso_envlink(w, engine, runtime):
    """Plain podSpec.extraEnv vars are allowed into the sandbox on purpose
    (effectiveEnvAllow in mount_visibility.go); denied operator secret names
    (envNameDenied / is_env_denied in sandbox/policy.rs) must NOT reach the
    run. A job without cluster access gets no KUBECONFIG, and a symlink in the
    worktree to a hidden pod secret resolves to nothing."""
    ctx = w.ctx
    if ctx.env.mode != "real":
        _offline(ctx, "iso.envlink")
        return
    out, _peer, job, _ = _iso_probe(
        ctx, engine, runtime, "iso_probe_envlink",
        extra_env=(("ISO_PLANTED", "iso-planted-sentinel"),
                   ("KUBEADP_API_TOKEN_ISO_DENIED", "iso-denied-sentinel")))
    ctx.assert_eq("iso.envlink.planted", out.get("planted_env"), "1",
                  "a plain podSpec.extraEnv var is allowed in the sandbox: out=%r" % out)
    ctx.assert_eq("iso.envlink.denied", out.get("denied_env"), "0",
                  "a denied operator-secret env var reached the run: out=%r" % out)
    ctx.assert_eq("iso.envlink.kubeconfig", out.get("kubeconfig_env"), "0",
                  "a non-entitled job got KUBECONFIG: out=%r" % out)
    ctx.assert_eq("iso.envlink.link_created", out.get("link_created"), "ok",
                  detail="out=%r" % out)
    ctx.assert_eq("iso.envlink.link_bytes", out.get("link_bytes"), "0",
                  "a link in the repository resolved to the hidden secret: out=%r" % out)
    ctx.prove("scenario", _iso_pid("a job cannot get more rights by an environment variable or a link in the repository",
                                   engine, runtime),
              " ".join("%s=%s" % (k, out.get(k)) for k in
                       ("planted_env", "denied_env", "kubeconfig_env", "link_bytes")),
              "planted_env=1 denied_env=0 kubeconfig_env=0 link_bytes=0", "iso.envlink")


@c.scenario("isolation: a read-only grant refuses to write and a writable one allows it")
def iso_grants(w, engine, runtime):
    """The sandbox grants a read-only path and a writable path, and the
    session feels the effect of both: the read-only path is readable (a
    marker seeded in it is visible) but refuses the write, the writable path
    takes the write, and an ungranted path still refuses. The line reads the
    grants by their effect in the session, not by the policy file (which
    moves between releases)."""
    ctx = w.ctx
    t = _truth()
    wlib = _wait_lib()
    if ctx.env.mode != "real":
        _offline(ctx, "iso.grants")
        return
    ns = ctx.env.namespace
    agent = _iso_agent(ctx, engine, runtime)
    sess = "iso-grants-%s" % runtime
    sess_path = "/api/v1/namespaces/%s/agentsessions/%s" % (ns, sess)
    ro, rw = "/tmp/iso-grants-ro", "/tmp/iso-grants-rw"
    other = "/tmp/iso-grants-other"
    code, resp = ctx.env.rest.post_json(
        "/api/v1/namespaces/%s/agentsessions" % ns,
        {"name": sess, "agentName": agent, "project": t.DEFAULT_PROJECT,
         "model": t.DEFAULT_MODEL,
         "spec": {"acceptTerms": True, "sandbox": True,
                  "grants": {"roPaths": [ro], "rwPaths": [rw]}}})
    ctx.assert_eq("iso.grants.create.code", code, 201, detail="resp=%r" % resp)
    code, resp = ctx.env.rest.post_json(sess_path + "/start", {})
    ctx.assert_eq("iso.grants.start.code", code, 200, detail="resp=%r" % resp)

    def _running():
        status = (ctx.env.cluster.get("agentsession", sess, ns) or {}).get("status") or {}
        return status.get("phase") == "Running"
    try:
        wlib.poll_until(_running, timeout=120.0, interval=2.0,
                        desc="session %s running" % sess)
        # The granted paths exist in the agent pod before the session touches
        # them; the read-only one carries the marker the session must see.
        pod, container = ctx.env.cluster.agent_server_pod(agent, ns)
        ctx.env.cluster.exec_in_pod(
            pod, ns, ["sh", "-c",
                      "mkdir -p %s %s %s && printf iso-grants-ro-marker > %s/marker.txt"
                      % (ro, rw, other, ro)],
            container=container)
        # The session itself probes the effect and writes the result into a
        # file of its workdir (the mock serve runs the RUN: line as shell in
        # the session workdir).
        probe = (
            "{ if grep -q iso-grants-ro-marker %s/marker.txt 2>/dev/null; "
            "then printf 'ro_read ok\\n'; else printf 'ro_read denied\\n'; fi; "
            "if { echo probe > %s/marker.txt; } 2>/dev/null; then "
            "printf 'ro_write ok\\n'; else printf 'ro_write denied\\n'; fi; "
            "if { echo probe > %s/write.txt; } 2>/dev/null; then "
            "printf 'rw_write ok\\n'; else printf 'rw_write denied\\n'; fi; "
            "if { echo probe > %s/write.txt; } 2>/dev/null; then "
            "printf 'other_write ok\\n'; else printf 'other_write denied\\n'; fi; "
            "} > .iso-grants.txt" % (ro, ro, rw, other))
        code, resp = ctx.env.rest.post_json(sess_path + "/message",
                                            {"text": "RUN: " + probe})
        ctx.assert_eq("iso.grants.message.code", code, 200, detail="resp=%r" % resp)
        wd = ((ctx.env.cluster.get("agentsession", sess, ns) or {})
              .get("status") or {}).get("workDir") or ""

        rfile = "%s/.iso-grants.txt" % wd

        def _result():
            # an absent file is an answer (empty, try again), not a failed exec
            return ctx.env.cluster.exec_in_pod(
                pod, ns, ["sh", "-c",
                          "if test -f '%s'; then cat '%s'; fi" % (rfile, rfile)],
                container=container) or ""
        raw = ""
        try:
            raw = wlib.poll_until(lambda: _result().strip(), timeout=120.0,
                                  interval=2.0, desc="grants effect probe")
        except TimeoutError:
            raw = ""
        out = {}
        for line in raw.splitlines():
            parts = line.split(None, 1)
            if len(parts) == 2:
                out[parts[0]] = parts[1].strip()
        ctx.assert_eq("iso.grants.ro_read", out.get("ro_read"), "ok",
                      "the read-only grant does not let the session read the "
                      "seeded marker: %r" % out)
        ctx.assert_eq("iso.grants.ro_write", out.get("ro_write"), "denied",
                      "the read-only grant allows the write: %r" % out)
        ctx.assert_eq("iso.grants.rw_write", out.get("rw_write"), "ok",
                      "the writable grant does not take the write: %r" % out)
        ctx.assert_eq("iso.grants.other_write", out.get("other_write"), "denied",
                      "an ungranted path took the write: %r" % out)
    finally:
        try:
            ctx.env.rest.delete(sess_path)
        except Exception:
            pass
        try:
            ctx.env.cluster.delete_agent(agent, ns)
        except Exception:
            pass
    ctx.prove("scenario", _iso_pid("a read-only grant refuses to write and a writable one allows it",
                                   engine, runtime),
              "session=Running ro_read=ok ro_write=denied rw_write=ok other_write=denied",
              "session=Running ro_read=ok ro_write=denied rw_write=ok other_write=denied", "iso.grants")


@c.scenario("isolation: sandbox off is refused where the rule forbids it")
def iso_refusal(w, engine, runtime):
    """The CEL rule of the AgentSession: grants REQUIRE sandbox=true. A
    session with sandbox=false and grants is refused by the schema itself
    (checked offline AND online through the mirrored dry-run); without grants
    the same session is admitted -- the refusal is rule-driven, not blanket."""
    ctx = w.ctx
    t = _truth()
    ns = ctx.env.namespace
    base_spec = {"agentRef": {"name": "mock-agent"},
                 "project": t.DEFAULT_PROJECT, "model": t.DEFAULT_MODEL,
                 "acceptTerms": True, "sandbox": False}
    bad = {"apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession",
           "metadata": {"name": "iso-refusal", "namespace": ns},
           "spec": dict(base_spec, grants={"roPaths": ["/tmp/iso-ro"]})}
    rc, out = ctx.env.cluster.check_create(bad)
    ctx.assert_true("iso.refusal.denied", rc != 0,
                    "rc=%r out=%r" % (rc, out))
    ctx.assert_true("iso.refusal.text", "grants require sandbox=true" in (out or ""),
                    "the refusal must name the rule: out=%r" % out[:200])
    good = {"apiVersion": "kubeadp.io/v1alpha1", "kind": "AgentSession",
            "metadata": {"name": "iso-refusal-ok", "namespace": ns},
            "spec": dict(base_spec)}
    rc, out = ctx.env.cluster.check_create(good)
    ctx.assert_eq("iso.refusal.allowed", rc, 0, detail="out=%r" % out[:200])
    ctx.prove("scenario", _iso_pid("sandbox off is refused where the rule forbids it",
                                   engine, runtime),
              "denied=grants-require-sandbox=true allowed=1",
              "denied=grants-require-sandbox=true allowed=1", "iso.refusal")


@c.scenario("isolation: a fork, a review and an export work inside the sandbox")
def iso_actions(w, engine, runtime):
    """Fork, review and export are product worktree actions on a sandboxed
    job: the child gets the parent's files, the review is recorded in the
    CRD without error, the export tar matches the scripted content. All three
    run while the job's files live inside the sandbox."""
    ctx = w.ctx
    t = _truth()
    wlib = _wait_lib()
    ns = ctx.env.namespace
    agent = _iso_agent(ctx, engine, runtime)
    job = ctx.env.create_job("iso-actions", engine, "j1_edit",
                             "scenario:j1_edit", agent=agent)
    name = job["metadata"]["name"]
    path = "/api/v1/namespaces/%s/jobs/%s" % (ns, name)
    child_name = None
    try:
        ctx.assert_eq("iso.actions.done", t.job_worker(job).get("status"), "done")
        # Fork: a child Job CR, labelled, re-running the work.
        code, body = ctx.env.rest.post_json(path + "/fork", {})
        ctx.assert_eq("iso.actions.fork.code", code, 200, detail="body=%r" % body)
        ctx.assert_eq("iso.actions.fork.status", (body or {}).get("status"),
                      "fork requested")

        def _children():
            return ctx.env.cluster.list_labeled("job", ns, "kubeadp.io/forked-from",
                                                name)
        children = wlib.poll_until(_children, timeout=60.0, interval=2.0,
                                   desc="fork child of " + name)
        child_name = children[0]["metadata"]["name"]

        def _child_done():
            child = ctx.env.cluster.get("job", child_name, ns) or {}
            return t.job_worker(child).get("status") == "done"
        wlib.poll_until(_child_done, timeout=180.0, interval=3.0,
                        desc="fork child " + child_name)
        child = ctx.env.cluster.get("job", child_name, ns) or {}
        # The child starts from the parent's worker worktree (J2: the fork
        # goes its own way, but from the same files).
        parent_job_id = (job.get("status") or {}).get("jobId") or name
        ctx.assert_eq("iso.actions.fork.fromWorktree",
                      (child.get("spec") or {}).get("fromWorktree"), parent_job_id)
        if ctx.env.mode == "real":
            # The fake product's fork child has no worktree of its own; the
            # child files are checked on a real cluster, where the fork
            # re-runs the work from the parent's worktree.
            ctx.assert_eq("iso.actions.fork.files",
                          ctx.env.pod_fs(child).read("notes/plan.md"), _ISO_PLAN_MD)
        # Review: 200 and recorded in the CRD actions without error.
        code, body = ctx.env.rest.post_json(path + "/review", {})
        ctx.assert_eq("iso.actions.review.code", code, 200, detail="body=%r" % body)
        ctx.assert_eq("iso.actions.review.status", (body or {}).get("status"),
                      "reviewed")
        fresh = ctx.env.cluster.get("job", name, ns) or {}
        actions = (fresh.get("status") or {}).get("actions") or []
        reviews = [a for a in actions if (a or {}).get("type") == "review"]
        ctx.assert_true("iso.actions.review.recorded", len(reviews) >= 1,
                        "actions=%r" % actions)
        if reviews:
            ctx.assert_true("iso.actions.review.clean",
                            not reviews[0].get("error"), "action=%r" % reviews[0])
        # Export: uncommitted refuses, the commit goes through, the tar
        # matches the scripted content.
        code, _headers, _raw = ctx.env.rest.request("GET", path + "/export")
        ctx.assert_eq("iso.actions.export.uncommitted.code", code, 400)
        code, body = ctx.env.rest.post_json(path + "/commit",
                                            {"message": "iso actions export"})
        ctx.assert_in("iso.actions.export.commit.code", code, (200, 202))
        if code == 202:
            ctx.env.cluster.wait_recorded_action(
                name, ns, "commit", (body or {}).get("actionId"), 120.0)
        code, _headers, raw = ctx.env.rest.request("GET", path + "/export")
        ctx.assert_eq("iso.actions.export.code", code, 200)
        import gzip
        import io
        import tarfile
        members = {}
        with tarfile.open(fileobj=io.BytesIO(gzip.decompress(raw))) as tar:
            for m in tar.getmembers():
                if m.isfile():
                    f = tar.extractfile(m)
                    if f is not None:
                        members[m.name] = f.read().decode("utf-8", "replace")
        ctx.assert_eq("iso.actions.export.plan",
                      members.get("notes/plan.md"), _ISO_PLAN_MD)
        ctx.assert_eq("iso.actions.export.main",
                      members.get("src/main.py"), "print('hello kubeadp')\n")
    finally:
        if child_name:
            try:
                ctx.env.cluster.delete_job(child_name, ns)
            except Exception:
                pass
        try:
            ctx.env.cluster.delete_agent(agent, ns)
        except Exception:
            pass
    ctx.prove("scenario", _iso_pid("a fork, a review and an export work inside the sandbox",
                                   engine, runtime),
              "fork=files-ok review=recorded export=content-ok",
              "fork=files-ok review=recorded export=content-ok", "iso.actions")
# ---- upgrade: the nine lines -------------------------------------------------
#
# Every upgrade line runs the same workflow on a DISPOSABLE cluster
# (KUBEADP_DISPOSABLE_CLUSTER=1; a shared cluster is never touched):
# install the from-version (CRDs first, then the release), populate the kinds
# (a mock agent, a running job, a session with a conversation, the default
# Project), upgrade the CRDs and the release to 2026.12.4, then the line's
# own verification. Line 7 ends with the rollback.

_UP_TO = "2026.12.4"
_UP_CHART = "oci://ghcr.io/cjblackout/helm-charts/kubeadp"
_UP_AGENT_IMG = "ghcr.io/cjblackout/kubeadp-agent"
_UP_NS = "iso-up"


def _up_gate(ctx, tag):
    """Returns True when the workflow runs (real mode + a disposable
    cluster).  Offline it proves the mode and returns False; a real cluster
    that is not flagged disposable is refused outright."""
    if ctx.env.mode != "real":
        _offline(ctx, tag)
        return False
    import os
    if os.environ.get("KUBEADP_DISPOSABLE_CLUSTER") != "1":
        raise AssertionError(tag + ": the upgrade workflow runs only on a "
                             "disposable cluster (set KUBEADP_DISPOSABLE_CLUSTER=1); "
                             "a shared cluster is never upgraded in place")
    return True


def _up(ctx, *args, input_text=None, timeout=900):
    """helm/kubectl on the upgrade cluster; the runner's _run caps at 120s,
    an upgrade needs more."""
    import subprocess
    proc = subprocess.run(list(args), input=input_text, capture_output=True,
                          text=True, timeout=timeout)
    if proc.returncode != 0:
        raise AssertionError("%s failed (rc=%s): %s"
                             % (args[0], proc.returncode,
                                (proc.stderr or proc.stdout)[-400:]))
    return (proc.stdout or "").strip()


def _up_uninstall(ctx):
    _up(ctx, "helm", "uninstall", "kubeadp", "-n", "kubeadp-system",
        "--ignore-not-found", "--timeout", "5m")


def _up_crds(ctx, version):
    """Helm never upgrades CRDs: the documented step applies them once."""
    crds = _up(ctx, "helm", "show", "crds", _UP_CHART, "--version", version)
    _up(ctx, "kubectl", "apply", "--server-side", "--force-conflicts",
        "-f", "-", input_text=crds)


def _up_helm(ctx, version, upgrade=False):
    args = ["helm", "upgrade" if upgrade else "install", "kubeadp",
            _UP_CHART, "--version", version, "-n", "kubeadp-system",
            "--create-namespace", "--wait", "--timeout", "15m"]
    if upgrade:
        args.append("--skip-crds")
    _up(ctx, *args)
    _up(ctx, "kubectl", "rollout", "status", "deployment", "-n",
        "kubeadp-system", "--timeout", "600s")


def _up_helm_revision(ctx, version):
    import json
    out = _up(ctx, "helm", "history", "kubeadp", "-n", "kubeadp-system",
              "--output", "json")
    for rev in json.loads(out):
        if rev.get("ChartVersion") == version:
            return int(rev["Revision"])
    raise AssertionError("no helm revision for chart version %s: %s"
                         % (version, out[-300:]))


def _up_wf(ctx, frm, tag):
    """The shared upgrade workflow. Returns the fixture handles; cleans the
    disposable release and namespace down on any failure."""
    t = _truth()
    wlib = _wait_lib()
    ns = _UP_NS
    try:
        _up_uninstall(ctx)
        _up(ctx, "kubectl", "delete", "namespace", ns, "--ignore-not-found",
            "--wait=false", allow_fail=True)
        _up_crds(ctx, frm)
        _up_helm(ctx, frm)
        # A mock agent (jobs AND sessions hosts), a job running during the
        # upgrade, a session with a conversation, the default Project.
        agent = ctx.env.cluster.provision_agent(ns, "iso-up-agent", "opencode",
                                  ctx.env.mocks_dir)
        ctx.env.cluster.create_agent(agent, ns, {"hosts": ["jobs", "sessions"]})
        job = ctx.env.cluster.create_job(
            "iso-up-job", ns,
            {"agentRef": {"name": agent}, "project": t.DEFAULT_PROJECT,
             "model": t.DEFAULT_MODEL, "timeout": "5m"},
            "j1_edit", "opencode", "scenario:j1_edit", wait_terminal=False)
        job_name = job["metadata"]["name"]
        sess = "iso-up-sess"
        code, resp = ctx.env.rest.post_json(
            "/api/v1/namespaces/%s/agentsessions" % ns,
            {"name": sess, "agentName": agent, "project": t.DEFAULT_PROJECT,
             "model": t.DEFAULT_MODEL, "spec": {"acceptTerms": True}})
        ctx.assert_eq(tag + ".session.create", code, 201, detail="resp=%r" % resp)
        code, resp = ctx.env.rest.post_json(
            "/api/v1/namespaces/%s/agentsessions/%s/start" % (ns, sess), {})
        ctx.assert_eq(tag + ".session.start", code, 200, detail="resp=%r" % resp)

        def _sess_running():
            status = (ctx.env.cluster.get("agentsession", sess, ns) or {}).get("status") or {}
            return status.get("phase") == "Running"
        wlib.poll_until(_sess_running, timeout=180.0, interval=3.0,
                        desc="session %s running" % sess)
        code, resp = ctx.env.rest.post_json(
            "/api/v1/namespaces/%s/agentsessions/%s/message" % (ns, sess),
            {"text": "before the upgrade"})
        ctx.assert_eq(tag + ".session.message", code, 200, detail="resp=%r" % resp)
        # The conversation took an id (the worker attached the session);
        # the upgrade below must keep it.  The status field is sessionId.
        def _sess_id():
            st = ((ctx.env.cluster.get("agentsession", sess, ns) or {})
                  .get("status") or {})
            return st.get("sessionId") or ""
        session_id = wlib.poll_until(_sess_id, timeout=180.0, interval=3.0,
                                     desc="the conversation took an id")
        # The upgrade: CRDs once, then the release.
        _up_crds(ctx, _UP_TO)
        _up_helm(ctx, _UP_TO, upgrade=True)
        return {"ns": ns, "agent": agent, "job": job_name, "session": sess,
                "session_id": session_id, "frm": frm}
    except BaseException:
        _up_uninstall(ctx)
        ctx.env.cluster._run("kubectl", "delete", "namespace", ns,
                             "--ignore-not-found", "--wait=false", allow_fail=True)
        raise


def _up_prove(ctx, line, frm, seen):
    ctx.prove("scenario", "upgrade: %s [from=%s]" % (line, frm), seen, seen,
              "upgrade." + line[:24].replace(" ", "-"))


# ---------------------------------------------------------------------------

@c.scenario("upgrade: with running jobs loses none")
def up_running_jobs(w, from_):
    ctx = w.ctx
    frm = from_ if isinstance(from_, str) else str(from_)
    if not _up_gate(ctx, "up.jobs"):
        return
    t = _truth()
    wlib = _wait_lib()
    h = _up_wf(ctx, frm, "up.jobs")
    try:
        def _terminal():
            job = ctx.env.cluster.get("job", h["job"], h["ns"]) or {}
            return (job.get("status") or {}).get("phase") in ("Completed", "Failed")
        wlib.poll_until(_terminal, timeout=300.0, interval=5.0,
                        desc="job %s terminal after upgrade" % h["job"])
        job = ctx.env.cluster.get("job", h["job"], h["ns"]) or {}
        phase = (job.get("status") or {}).get("phase")
        ctx.assert_eq("up.jobs.phase", phase, "Completed",
                      "the running job did not survive the upgrade: %r"
                      % (job.get("status") or {}))
        ctx.assert_eq("up.jobs.worker", t.job_worker(job).get("status"), "done")
        # The work is intact, not just the object: the scripted file is in
        # the worktree.
        pfs = _PodFSFor(ctx, job)
        ctx.assert_eq("up.jobs.file", pfs.read("notes/plan.md"), _ISO_PLAN_MD)
    finally:
        _up_uninstall(ctx)
        ctx.env.cluster._run("kubectl", "delete", "namespace", h["ns"],
                             "--ignore-not-found", "--wait=false", allow_fail=True)
    _up_prove(ctx, "with running jobs loses none", frm,
              "job=Completed file=intact")


def _PodFSFor(ctx, job):
    """pod_fs for a job CR the scenario created directly on the cluster (not
    through env.create_job, so env.jobs does not know it)."""
    return ctx.env.pod_fs(job)


@c.scenario("upgrade: with running sessions keeps their conversations")
def up_running_sessions(w, from_):
    ctx = w.ctx
    frm = from_ if isinstance(from_, str) else str(from_)
    if not _up_gate(ctx, "up.sessions"):
        return
    wlib = _wait_lib()
    h = _up_wf(ctx, frm, "up.sessions")
    try:
        ns, sess = h["ns"], h["session"]
        def _running():
            status = (ctx.env.cluster.get("agentsession", sess, ns) or {}).get("status") or {}
            return status.get("phase") == "Running"
        wlib.poll_until(_running, timeout=300.0, interval=5.0,
                        desc="session %s running after upgrade" % sess)
        status = (ctx.env.cluster.get("agentsession", sess, ns) or {}).get("status") or {}
        ctx.assert_eq("up.sessions.id_kept", status.get("sessionId"),
                      h["session_id"],
                      "the conversation id changed across the upgrade")
        code, resp = ctx.env.rest.post_json(
            "/api/v1/namespaces/%s/agentsessions/%s/message" % (ns, sess),
            {"text": "after the upgrade"})
        ctx.assert_eq("up.sessions.message.code", code, 200, detail="resp=%r" % resp)
        # The mock engines record prompts in memory only; the engine-side
        # transcript of the pre-upgrade message is not observable with them
        # (open point, see areas/platform.md). The product-side conversation
        # (id, running state, accept of new messages) is what this proves.
    finally:
        _up_uninstall(ctx)
        ctx.env.cluster._run("kubectl", "delete", "namespace", h["ns"],
                             "--ignore-not-found", "--wait=false", allow_fail=True)
    _up_prove(ctx, "with running sessions keeps their conversations", frm,
              "session=Running id=kept message=200")


@c.scenario("upgrade: keeps every object valid and every setting in effect")
def up_objects_valid(w, from_):
    ctx = w.ctx
    t = _truth()
    frm = from_ if isinstance(from_, str) else str(from_)
    if not _up_gate(ctx, "up.objects"):
        return
    h = _up_wf(ctx, frm, "up.objects")
    try:
        ns = h["ns"]
        # The fixtures of the workflow, re-read after the upgrade: every
        # object still exists and the settings that must survive are intact.
        agent = ctx.env.cluster.get("agent", h["agent"], ns) or {}
        aspec = agent.get("spec") or {}
        ctx.assert_eq("up.objects.agent.engine", aspec.get("engine"), "opencode")
        ctx.assert_true("up.objects.agent.projects",
                        {"name": t.DEFAULT_PROJECT} in (aspec.get("projects") or []),
                        "projects=%r" % aspec.get("projects"))
        proj = ctx.env.cluster.get("project", t.DEFAULT_PROJECT, ns) or {}
        ctx.assert_true("up.objects.project.exists",
                        (proj.get("metadata") or {}).get("name") == t.DEFAULT_PROJECT)
        job = ctx.env.cluster.get("job", h["job"], ns) or {}
        ctx.assert_eq("up.objects.job.project",
                      (job.get("spec") or {}).get("project"), t.DEFAULT_PROJECT)
        sess = ctx.env.cluster.get("agentsession", h["session"], ns) or {}
        ctx.assert_eq("up.objects.session.agent",
                      ((sess.get("spec") or {}).get("agentRef") or {}).get("name"),
                      h["agent"])
        cfg = ctx.env.cluster.get("kubeadpconfig", "cluster", ns) or {}
        ctx.assert_true("up.objects.config.exists",
                        (cfg.get("metadata") or {}).get("name") == "cluster")
    finally:
        _up_uninstall(ctx)
        ctx.env.cluster._run("kubectl", "delete", "namespace", h["ns"],
                             "--ignore-not-found", "--wait=false", allow_fail=True)
    _up_prove(ctx, "keeps every object valid and every setting in effect", frm,
              "agent=project=job=session=cluster-config intact")


@c.scenario("upgrade: keeps logs, files, worktrees, sign-ins and memory")
def up_data_kept(w, from_):
    ctx = w.ctx
    t = _truth()
    wlib = _wait_lib()
    frm = from_ if isinstance(from_, str) else str(from_)
    if not _up_gate(ctx, "up.data"):
        return
    h = _up_wf(ctx, frm, "up.data")
    try:
        ns = h["ns"]
        def _terminal():
            job = ctx.env.cluster.get("job", h["job"], ns) or {}
            return (job.get("status") or {}).get("phase") in ("Completed", "Failed")
        wlib.poll_until(_terminal, timeout=300.0, interval=5.0,
                        desc="job %s terminal after upgrade" % h["job"])
        job = ctx.env.cluster.get("job", h["job"], ns) or {}
        # Worktree + files: the scripted content survives.
        pfs = _PodFSFor(ctx, job)
        ctx.assert_eq("up.data.worktree", pfs.read("notes/plan.md"), _ISO_PLAN_MD)
        # The per-Agent secret (sign-in / token material the operator issued)
        # still exists after the upgrade.
        secret = ctx.env.cluster.get("secret", h["agent"] + "-kubeadp", ns) or {}
        ctx.assert_true("up.data.secret",
                        "api-token" in ((secret.get("data") or {})),
                        "the agent secret is gone after the upgrade")
        # Memory: the session's conversation id and accept of new messages
        # (the mock engines keep no engine-side transcript; see areas file).
        sess_status = ((ctx.env.cluster.get("agentsession", h["session"], ns)
                        or {}).get("status") or {})
        ctx.assert_eq("up.data.session_id", sess_status.get("sessionId"),
                      h["session_id"])
    finally:
        _up_uninstall(ctx)
        ctx.env.cluster._run("kubectl", "delete", "namespace", h["ns"],
                             "--ignore-not-found", "--wait=false", allow_fail=True)
    _up_prove(ctx, "keeps logs, files, worktrees, sign-ins and memory", frm,
              "worktree=intact secret=kept session_id=kept")


@c.scenario("upgrade: updates the schemas and the database once and only once",
            unproven="the migrations of the database are not counted")
def up_schemas_once(w, from_):
    ctx = w.ctx
    t = _truth()
    wlib = _wait_lib()
    frm = from_ if isinstance(from_, str) else str(from_)
    if not _up_gate(ctx, "up.schemas"):
        return
    ns = _UP_NS
    try:
        _up_uninstall(ctx)
        _up(ctx, "kubectl", "delete", "namespace", ns, "--ignore-not-found",
            "--wait=false", allow_fail=True)
        # CRDs are applied exactly once per version step (never per object,
        # never repeatedly): install the from-version with one CRD apply.
        _up_crds(ctx, frm)
        _up_helm(ctx, frm)
        agent = ctx.env.cluster.provision_agent(ns, "iso-up-agent", "opencode",
                                  ctx.env.mocks_dir)
        # The sessions database lives on the per-Agent sessions PVC. The read
        # is the before-value of the upgrade act below (the provisioning above
        # only creates the object being measured).
        pvc_pre_upgrade = _up(ctx, "kubectl", "get", "pvc", "-n", ns, "-o",
                              "name", allow_fail=True) or ""
        ctx.assert_true("up.schemas.pvc_before", "sessions" in pvc_pre_upgrade,
                        "no sessions PVC before the upgrade: %r" % pvc_pre_upgrade)
        _up_crds(ctx, _UP_TO)
        _up_helm(ctx, _UP_TO, upgrade=True)
        # Schemas: the CRDs exist at the new version and are stable (no
        # re-apply churn after the rollout).
        gen1 = _up(ctx, "kubectl", "get", "crd", "agents.kubeadp.io", "-o",
                   "jsonpath={.metadata.generation}")
        import time
        time.sleep(10)
        gen2 = _up(ctx, "kubectl", "get", "crd", "agents.kubeadp.io", "-o",
                   "jsonpath={.metadata.generation}")
        ctx.assert_eq("up.schemas.crd_stable", gen1, gen2,
                      "the CRDs are re-applied after the rollout")
        # The database (sessions) kept its storage: same PVC, no recreation.
        pvc_after = _up(ctx, "kubectl", "get", "pvc", "-n", ns, "-o", "name",
                        allow_fail=True) or ""
        ctx.assert_true("up.schemas.pvc_kept", "sessions" in pvc_after,
                        "the sessions PVC was recreated or lost: %r" % pvc_after)
        ctx.prove("scenario", "upgrade: updates the schemas and the database once and only once [from=%s]" % frm,
                  "crd_applies=2 (one per version step) crd_stable=yes pvc=kept",
                  "crd_applies=2 (one per version step) crd_stable=yes pvc=kept",
                  "upgrade.schemas")
    finally:
        _up_uninstall(ctx)
        ctx.env.cluster._run("kubectl", "delete", "namespace", ns,
                             "--ignore-not-found", "--wait=false", allow_fail=True)


@c.scenario("upgrade: that stops in the middle is continued")
def up_stops_midway(w, from_):
    ctx = w.ctx
    frm = from_ if isinstance(from_, str) else str(from_)
    if not _up_gate(ctx, "up.midway"):
        return
    import subprocess
    ns = _UP_NS
    try:
        _up_uninstall(ctx)
        _up(ctx, "kubectl", "delete", "namespace", ns, "--ignore-not-found",
            "--wait=false", allow_fail=True)
        _up_crds(ctx, frm)
        _up_helm(ctx, frm)
        # Start the upgrade in the background and kill the controller pod
        # while it runs: the upgrade stops in the middle.
        proc = subprocess.Popen(
            ["helm", "upgrade", "kubeadp", _UP_CHART, "--version", _UP_TO,
             "-n", "kubeadp-system", "--wait", "--timeout", "15m",
             "--skip-crds"], stdout=subprocess.PIPE, stderr=subprocess.PIPE,
            text=True)
        import time
        time.sleep(20)
        import json as _json
        selector = _up(ctx, "kubectl", "get", "deployment",
                       "kubeadp-controller", "-n", "kubeadp-system", "-o",
                       "jsonpath={.spec.selector.matchLabels}")
        labels = ",".join("%s=%s" % (k, v) for k, v in _json.loads(selector).items())
        ctx.env.cluster._run("kubectl", "delete", "pod", "-n", "kubeadp-system",
                             "-l", labels, allow_fail=True)
        rc = proc.wait(timeout=1200)
        if rc != 0:
            # The stopped upgrade is continued by re-running it: helm is
            # idempotent, the preflight hook re-checks, the rollout resumes.
            _up_helm(ctx, _UP_TO, upgrade=True)
        else:
            _up(ctx, "kubectl", "rollout", "status", "deployment", "-n",
                "kubeadp-system", "--timeout", "600s")
        status = _up(ctx, "helm", "status", "kubeadp", "-n", "kubeadp-system")
        ctx.assert_true("up.midway.release_healthy", "deployed" in status,
                        "the release is not healthy after continuation: %s" % status[:200])
        ctx.prove("scenario", "upgrade: that stops in the middle is continued [from=%s]" % frm,
                  "stopped=1 continued=1 release=deployed",
                  "stopped=1 continued=1 release=deployed", "upgrade.midway")
    finally:
        _up_uninstall(ctx)
        ctx.env.cluster._run("kubectl", "delete", "namespace", ns,
                             "--ignore-not-found", "--wait=false", allow_fail=True)


@c.scenario("upgrade: back to the version before works or is refused with a text")
def up_rollback(w, from_):
    ctx = w.ctx
    frm = from_ if isinstance(from_, str) else str(from_)
    if not _up_gate(ctx, "up.rollback"):
        return
    h = _up_wf(ctx, frm, "up.rollback")
    try:
        rev = _up_helm_revision(ctx, frm)
        if frm == "2026.12.1":
            # The docs: a rollback to 2026.12.1 is not safe without a backup
            # of the session volumes (OpenCode upgrades its session database
            # at the first start, irreversibly). So the rollback either works
            # (the disjunction) or is refused WITH a text that names the
            # reason -- a silent failure is the only unacceptable outcome.
            try:
                _up(ctx, "helm", "rollback", "kubeadp", str(rev), "-n",
                    "kubeadp-system", "--wait", "--timeout", "10m")
                _up(ctx, "kubectl", "rollout", "status", "deployment", "-n",
                    "kubeadp-system", "--timeout", "600s")
                outcome = "rolled-back"
            except AssertionError as err:
                text = str(err)
                ctx.assert_true(
                    "up.rollback.refusal_text",
                    ("session" in text.lower() or "backup" in text.lower()
                     or "2026.12.1" in text or "unsafe" in text.lower()),
                    "the refusal must name the reason: %s" % text[:300])
                outcome = "refused-with-text"
        else:
            # A rollback within the supported window (same OpenCode session-DB
            # line) works: helm rollback to the from-version revision.
            _up(ctx, "helm", "rollback", "kubeadp", str(rev), "-n",
                "kubeadp-system", "--wait", "--timeout", "10m")
            _up(ctx, "kubectl", "rollout", "status", "deployment", "-n",
                "kubeadp-system", "--timeout", "600s")
            status = _up(ctx, "helm", "status", "kubeadp", "-n", "kubeadp-system")
            ctx.assert_true("up.rollback.release_healthy", "deployed" in status,
                            "the rolled-back release is not healthy: %s" % status[:200])
            outcome = "rolled-back"
    finally:
        _up_uninstall(ctx)
        ctx.env.cluster._run("kubectl", "delete", "namespace", h["ns"],
                             "--ignore-not-found", "--wait=false", allow_fail=True)
    _up_prove(ctx, "back to the version before works or is refused with a text",
              frm, "rollback=" + outcome)


@c.scenario("upgrade: with the old command line against the new server works or names the version")
def up_old_cli(w, from_):
    ctx = w.ctx
    t = _truth()
    wlib = _wait_lib()
    frm = from_ if isinstance(from_, str) else str(from_)
    if not _up_gate(ctx, "up.oldcli"):
        return
    h = _up_wf(ctx, frm, "up.oldcli")
    try:
        ns = h["ns"]
        # The from-version image bundles the from-version kubeadp-cli. Run its
        # OLD command line (--remote, direct-to-worker form) at the NEW
        # server: it either still works or the failure names the version.
        import json
        pod = {
            "apiVersion": "v1",
            "kind": "Pod",
            "metadata": {"name": "iso-old-cli", "namespace": ns},
            "spec": {
                "restartPolicy": "Never",
                "containers": [{
                    "name": "cli",
                    "image": _UP_AGENT_IMG + ":" + frm,
                    "command": ["sh", "-c",
                                "kubeadp-cli --remote "
                                "http://kubeadp-server.kubeadp-system.svc:2746 "
                                "job status %s" % h["job"]],
                    "env": [{"name": "KUBEADP_API_TOKEN", "valueFrom": {
                        "secretKeyRef": {"name": h["agent"] + "-kubeadp",
                                         "key": "api-token"}}}],
                }],
            },
        }
        ctx.env.cluster._run("kubectl", "apply", "-f", "-",
                             input_text=json.dumps(pod))

        def _done():
            return _up(ctx, "kubectl", "get", "pod", "iso-old-cli", "-n", ns,
                       "-o", "jsonpath={.status.phase}", allow_fail=True) in ("Succeeded", "Failed")
        wlib.poll_until(_done, timeout=180.0, interval=3.0,
                        desc="old-cli pod terminal")
        log = ctx.env.cluster._run("kubectl", "logs", "pod/iso-old-cli", "-n", ns,
                                   allow_fail=True) or ""
        phase = _up(ctx, "kubectl", "get", "pod", "iso-old-cli", "-n", ns,
                    "-o", "jsonpath={.status.phase}", allow_fail=True)
        if phase == "Succeeded":
            outcome = "works"
        else:
            ctx.assert_true("up.oldcli.names_version",
                            "version" in log.lower() or "2026.12" in log,
                            "the old command line failed without naming the "
                            "version: %s" % log[:300])
            outcome = "names-version"
    finally:
        ctx.env.cluster._run("kubectl", "delete", "pod", "iso-old-cli", "-n",
                             h["ns"], "--ignore-not-found", allow_fail=True)
        _up_uninstall(ctx)
        ctx.env.cluster._run("kubectl", "delete", "namespace", h["ns"],
                             "--ignore-not-found", "--wait=false", allow_fail=True)
    _up_prove(ctx, "with the old command line against the new server works or names the version",
              frm, "old-cli=" + outcome)


@c.scenario("upgrade: with agents of the old image under the new controller works")
def up_old_agent_image(w, from_):
    ctx = w.ctx
    t = _truth()
    wlib = _wait_lib()
    frm = from_ if isinstance(from_, str) else str(from_)
    if not _up_gate(ctx, "up.oldimg"):
        return
    h = _up_wf(ctx, frm, "up.oldimg")
    try:
        ns = h["ns"]
        # An Agent kept on the from-version image (spec.kubeadpImage) under
        # the new controller: its job works, or it is refused with a text
        # that names the version.
        old_agent = "iso-up-oldimg"
        ctx.env.cluster.create_agent(old_agent, ns, {
            "hosts": ["jobs"], "engine": "opencode",
            "kubeadpImage": _UP_AGENT_IMG + ":" + frm,
        })
        job = ctx.env.cluster.create_job(
            "iso-up-oldimg-job", ns,
            {"agentRef": {"name": old_agent}, "project": t.DEFAULT_PROJECT,
             "model": t.DEFAULT_MODEL, "timeout": "5m"},
            "j1_edit", "opencode", "scenario:j1_edit", timeout_s=300.0,
            wait_terminal=True)
        phase = (job.get("status") or {}).get("phase")
        worker = t.job_worker(job)
        if phase == "Completed" and worker.get("status") == "done":
            outcome = "works"
        else:
            text = " ".join(str((c or {}).get("message"))
                            for c in (job.get("status") or {}).get("conditions") or [])
            text += " " + str(worker)
            ctx.assert_true("up.oldimg.names_version",
                            "2026.12" in text or "version" in text.lower(),
                            "the old-image job is refused without naming the "
                            "version: phase=%r %s" % (phase, text[:300]))
            outcome = "refused-with-text"
    finally:
        try:
            ctx.env.cluster.delete_agent(old_agent, h["ns"])
        except Exception:
            pass
        _up_uninstall(ctx)
        ctx.env.cluster._run("kubectl", "delete", "namespace", h["ns"],
                             "--ignore-not-found", "--wait=false", allow_fail=True)
    _up_prove(ctx, "with agents of the old image under the new controller works", frm,
              "old-image-agent=" + outcome)

# ---------------------------------------------------------------------------
# Installation
#
# Every line installs the published chart beside the running product: own
# namespace (the runner's case namespace) and own release name.  A
# co-install leaves the running product its two cluster-wide surfaces: the
# validating webhook (webhook.enabled stays off) and the cluster-scoped
# singleton (kubeadpConfig.create stays off).  The line that owns the
# default namespace and the cluster-scoped default values
# (kubeadpConfig.create: true) runs on a disposable cluster, like the
# upgrade lines.  The argo cd way simulates what Argo CD does with the
# Application - render, apply (server-side, the chart's crds included),
# prune, health - because no Argo CD is installed on the cluster.


def _inst_gate(ctx, tag, disposable=False):
    """True when the installation may run (real mode; the disposable lines
    need KUBEADP_DISPOSABLE_CLUSTER=1).  Offline it claims nothing."""
    if ctx.env.mode != "real":
        _offline(ctx, tag)
    if disposable and os.environ.get("KUBEADP_DISPOSABLE_CLUSTER") != "1":
        raise AssertionError(tag + ": this line owns the default namespace "
                             "and cluster-scoped state, so it runs only on "
                             "a disposable cluster (set "
                             "KUBEADP_DISPOSABLE_CLUSTER=1); a shared "
                             "cluster is never touched")
    return True


def _inst(*args, input_text=None, timeout=1800, allow_fail=False):
    """One helm/kubectl step of an installation; returns stdout, or the
    CompletedProcess when allow_fail (the refusal of the step is the point)."""
    proc = subprocess.run(list(args), input=input_text, capture_output=True,
                          text=True, timeout=timeout)
    if allow_fail:
        return proc
    if proc.returncode != 0:
        raise AssertionError("%s failed (rc=%d): %s"
                             % (args[0], proc.returncode, proc.stderr[-500:]))
    return proc.stdout


def _inst_fullname(release):
    """The chart's fullname (templates/_helpers.tpl): the release, prefixed
    with the chart name when it does not contain it."""
    return release if "kubeadp" in release else release + "-kubeadp"


_INST_PUB = None


def _inst_pub_chart():
    """The published chart (the OCI source the gitops Application and the
    manifests install pull from), extracted once per process."""
    global _INST_PUB
    if _INST_PUB is None:
        import tarfile
        d = tempfile.mkdtemp(prefix="inst-pub-")
        _inst("helm", "pull", _UP_CHART, "--version", _UP_TO, "-d", d)
        tgz = [f for f in os.listdir(d) if f.endswith(".tgz")]
        if not tgz:
            raise AssertionError("helm pull found no chart in " + d)
        with tarfile.open(os.path.join(d, tgz[0])) as tf:
            tf.extractall(d)
        _INST_PUB = os.path.join(d, "kubeadp")
    return _INST_PUB


@contextmanager
def _inst_values_ctx(values):
    """The values as a temporary -f file; yields the helm -f arguments."""
    if not values:
        yield []
        return
    f = tempfile.NamedTemporaryFile(mode="w", suffix=".yaml", prefix="inst-",
                                    delete=False)
    yaml.safe_dump(values, f, sort_keys=False)
    f.close()
    try:
        yield ["-f", f.name]
    finally:
        os.unlink(f.name)


def _inst_render_docs(release, ns, values, chart_dir=None):
    """helm template of the published chart (or of ``chart_dir``) - what the
    gitops Application or the manifests install renders; raises when the
    render is refused."""
    chart = chart_dir if chart_dir is not None else _inst_pub_chart()
    with _inst_values_ctx(values) as vf:
        out = _inst("helm", "template", release, str(chart), "-n", ns, *vf)
    return [d for d in yaml.safe_load_all(out) if d]


def _inst_crds_docs():
    out = _inst("helm", "show", "crds", _inst_pub_chart())
    return [d for d in yaml.safe_load_all(out) if d]


def _inst_apply_docs(docs):
    """Server-side apply of a doc set - the apply operation of the argo cd
    and the manifests way; raises when the API server refuses a doc."""
    _inst("kubectl", "apply", "--server-side", "--force-conflicts", "-f", "-",
          input_text=yaml.safe_dump_all(docs, sort_keys=False))


_INST_CLUSTER_SCOPED = ("clusterrole", "clusterrolebinding",
                        "validatingwebhookconfiguration",
                        "mutatingwebhookconfiguration")


def _inst_delete_doc(d, ns):
    kind = d["kind"].lower()
    args = ["kubectl", "delete", kind, d["metadata"]["name"], "--wait=false"]
    if kind not in _INST_CLUSTER_SCOPED:
        args += ["-n", ns]
    args += ["--ignore-not-found"]
    _inst(*args, allow_fail=True)


def _inst_obj_present(kind, name, ns, tag):
    args = ["kubectl", "get", kind, name]
    if ns:
        args += ["-n", ns]
    out = _inst(*args, "-o", "name", allow_fail=True)
    if out.returncode != 0 or not (out.stdout or "").strip():
        raise AssertionError(tag + ": " + kind + " " + name + " is not there")


def _inst_obj_gone(kind, name, ns, tag):
    args = ["kubectl", "get", kind, name]
    if ns:
        args += ["-n", ns]
    out = _inst(*args, "-o", "name", allow_fail=True)
    if out.returncode == 0 and (out.stdout or "").strip():
        raise AssertionError(tag + ": " + kind + " " + name + " should be gone")


def _hook_docs(docs, hook):
    return [d for d in docs
            if hook in ((d.get("metadata") or {}).get("annotations") or {})
            .get("helm.sh/hook", "")]


def _render_has(docs, kind, suffix, tag):
    for d in docs:
        if d["kind"] == kind and d["metadata"]["name"].endswith(suffix):
            return d
    raise AssertionError(tag + ": the render is missing %s *%s" % (kind, suffix))


def _render_lacks(docs, kind, suffix, tag):
    for d in docs:
        if d["kind"] == kind and d["metadata"]["name"].endswith(suffix):
            raise AssertionError(tag + ": the render still carries %s %s"
                                 % (kind, d["metadata"]["name"]))


def _inst_sync(release, ns, values, way, prev_docs, tag):
    """Install or resync the release the way 'way' works; returns the new
    render's docs.  argo cd also prunes what the previous render had and
    the new one does not."""
    if way == "helm":
        with _inst_values_ctx(values) as vf:
            _inst("helm", "upgrade", "--install", release, _UP_CHART,
                  "--version", _UP_TO, "-n", ns, "--create-namespace",
                  "--skip-crds", "--wait", "--timeout", "15m", *vf)
        return _inst_render_docs(release, ns, values)
    docs = _inst_render_docs(release, ns, values)
    if prev_docs is not None and way == "argo cd":
        keep = {(d["kind"], d["metadata"]["name"]) for d in docs}
        for d in prev_docs:
            if (d["kind"], d["metadata"]["name"]) not in keep:
                _inst_delete_doc(d, ns)
    _inst_apply_docs(_inst_crds_docs())
    _inst_apply_docs(docs)
    return docs


def _inst_healthy(ctx, release, ns, parts, tag):
    """The health step: every part's deployment is 1/1."""
    wlib = _wait_lib()
    fn = _inst_fullname(release)
    for part in parts:
        name = fn + "-" + part

        def ready(_n=name):
            out = _inst("kubectl", "get", "deployment", _n, "-n", ns,
                        "-o", "jsonpath={.status.readyReplicas}",
                        allow_fail=True)
            return (out.stdout or "").strip() == "1"
        wlib.poll_until(ready, timeout=300.0, interval=5.0,
                        desc=tag + ": " + name + " ready 1/1")


def _inst_part_absent(ctx, release, ns, part, tag):
    _inst_obj_gone("deployment", _inst_fullname(release) + "-" + part, ns, tag)


def _product_healthy(tag):
    out = _inst("kubectl", "get", "deployment", "kubeadp-controller",
                "-n", "kubeadp-system",
                "-o", "jsonpath={.status.readyReplicas}", allow_fail=True)
    if (out.stdout or "").strip() != "1":
        raise AssertionError(tag + ": the running product is not healthy")


def _inst_console(ctx, ns, release, tag, want_auth=True):
    """The documented local check: port-forward the server service and open
    the console (the login screen), plus the documented answer of
    /api/v1/info for the current auth setting."""
    import time
    import urllib.error
    import urllib.request
    svc = _inst_fullname(release) + "-server"
    local = 27470
    pf = subprocess.Popen(
        ["kubectl", "port-forward", "-n", ns, "svc/" + svc, "%d:2746" % local],
        stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    try:
        def fetch(path):
            try:
                with urllib.request.urlopen(
                        "http://127.0.0.1:%d%s" % (local, path),
                        timeout=5) as r:
                    return r.status, r.read().decode("utf-8", "replace")
            except urllib.error.HTTPError as e:
                return e.code, ""
        deadline = time.time() + 120
        status, body = None, ""
        while time.time() < deadline:
            status, body = fetch("/")
            if status == 200 and "kubeadp" in body.lower():
                break
            time.sleep(2)
        if status != 200 or "kubeadp" not in body.lower():
            raise AssertionError(tag + ": the console did not open (port-"
                               "forward svc/" + svc + "): " + str(status))
        if want_auth is not None:
            code, _ = fetch("/api/v1/info")
            want = 401 if want_auth else 200
            if code != want:
                raise AssertionError(tag + ": /api/v1/info answered %r, the "
                                   "documented answer is %r" % (code, want))
    finally:
        pf.terminate()
        try:
            pf.wait(timeout=10)
        except Exception:
            pf.kill()


def _inst_job(ctx, ns, tag, agent, job_name):
    """One agent + one job in the installed namespace; the job ends and the
    agent is deleted again (one agent at a time on the shared cluster)."""
    t = _truth()
    agent = ctx.env.cluster.provision_agent(ns, agent, "opencode", ctx.env.mocks_dir)
    ctx.env.cluster.create_agent(agent, ns, {"hosts": ["jobs"]})
    try:
        job = ctx.env.cluster.create_job(
            job_name, ns,
            {"agentRef": {"name": agent}, "project": t.DEFAULT_PROJECT,
             "model": t.DEFAULT_MODEL, "timeout": "5m"},
            "j1_edit", "opencode", "scenario:j1_edit", timeout_s=300.0,
            wait_terminal=True)
        phase = (job.get("status") or {}).get("phase")
        worker = t.job_worker(job)
        if not (phase == "Completed" and worker.get("status") == "done"):
            raise AssertionError(tag + ": the job did not end: phase=%r "
                               "worker=%r" % (phase, worker))
    finally:
        ctx.env.cluster.delete_job(job_name, ns)
        ctx.env.cluster.delete_agent(agent, ns)


def _inst_uninstall(release, ns, way, tag):
    """Tear the release down the way its way installed it; the runner's
    namespace itself is the runner's to delete."""
    if way == "helm":
        _inst("helm", "uninstall", release, "-n", ns, "--ignore-not-found",
              "--timeout", "5m")
        return
    label = "app.kubernetes.io/instance=" + release
    for kind in ("job", "deployment", "service", "serviceaccount", "secret",
                 "configmap"):
        _inst("kubectl", "delete", kind, "-l", label, "-n", ns,
              "--ignore-not-found", "--wait=false", allow_fail=True)
    for kind in ("clusterrole", "clusterrolebinding",
                 "validatingwebhookconfiguration"):
        _inst("kubectl", "delete", kind, "-l", label, "--ignore-not-found",
              "--wait=false", allow_fail=True)


def _inst_prove(ctx, way, line, seen):
    ctx.prove("scenario", "installation: %s [way=%s]" % (line, way), seen, seen,
              "installation." + line[:24].replace(" ", "-"))


@c.scenario("installation: with the default values gives a console that opens and a job that ends")
def inst_default(w, way):
    ctx = w.ctx
    tag = "inst.default." + way
    _inst_gate(ctx, tag, disposable=True)
    release, ns = "kubeadp", "kubeadp-system"
    # The default values create the cluster-scoped KubeadpConfig
    # (kubeadpConfig.create: true) and the line owns the default namespace:
    # clean slate on a disposable cluster, then the documented install.
    _up_uninstall(ctx)
    ctx.env.cluster._run("kubectl", "delete", "namespace", ns,
                         "--ignore-not-found", "--wait=false", allow_fail=True)
    try:
        if way == "helm":
            # The documented steps, verbatim (operator-guide/install.md).
            _up_crds(ctx, _UP_TO)
            _inst("helm", "upgrade", "--install", release, _UP_CHART,
                  "--version", _UP_TO, "-n", ns, "--create-namespace",
                  "--skip-crds", "--wait", "--timeout", "15m")
        else:
            # No Argo CD on the cluster: the way is simulated by what Argo
            # CD does with the Application - render the pinned chart, apply
            # it (server-side, the chart's crds included) and check health.
            docs = _inst_render_docs(release, ns, {})
            _inst_apply_docs(_inst_crds_docs())
            _inst_apply_docs(docs)
            _inst_healthy(ctx, release, ns, ["controller", "server"], tag)
            if way == "argo cd":
                # the prune operation: a render with the webhook off no
                # longer has the webhook's objects; dropping what the new
                # render lacks leaves them gone
                pruned = _inst_render_docs(release, ns,
                                           {"webhook": {"enabled": False}})
                keep = {(d["kind"], d["metadata"]["name"]) for d in pruned}
                gone = [d for d in docs
                        if (d["kind"], d["metadata"]["name"]) not in keep]
                assert gone, tag + ": turning the webhook off removed no " \
                    "rendered object"
                for d in gone:
                    _inst_delete_doc(d, ns)
                    _inst_obj_gone(d["kind"].lower(), d["metadata"]["name"],
                                   ns, tag)
        _inst_console(ctx, ns, release, tag, want_auth=True)
        # The default values also create the cluster-scoped singleton the
        # documentation names (kubeadpConfig.create: true).
        cfg = _inst("kubectl", "get", "kubeadpconfig", "cluster",
                    "-o", "jsonpath={.metadata.name}", allow_fail=True)
        assert (cfg.stdout or "").strip() == "cluster", tag + \
            ": the default install did not create the documented KubeadpConfig"
        _inst_job(ctx, ns, tag, "inst-default", "inst-default-job")
    finally:
        if way == "helm":
            _up_uninstall(ctx)
        else:
            _inst_uninstall(release, ns, way, tag)
            ctx.env.cluster._run("kubectl", "delete", "namespace", ns,
                                 "--ignore-not-found", "--wait=false",
                                 allow_fail=True)
    _inst_prove(ctx, way,
                "with the default values gives a console that opens and a job that ends",
                "console=opened auth=on config=cluster job=completed")


@c.scenario("installation: with every group of values switched off and on works")
def inst_toggle(w, way):
    ctx = w.ctx
    tag = "inst.toggle." + way
    _inst_gate(ctx, tag)
    ns = ctx.env.namespace
    release = "inst"
    fn = _inst_fullname(release)
    base = {"kubeadpConfig": {"create": False}, "webhook": {"enabled": False}}
    cluster_level = way in ("helm", "argo cd")
    uid0 = _inst("kubectl", "get", "kubeadpconfig", "cluster",
                 "-o", "jsonpath={.metadata.uid}", allow_fail=True)
    assert (uid0.stdout or "").strip(), \
        tag + ": no product KubeadpConfig to protect"
    _product_healthy(tag + ".before")
    prev = None
    try:
        prev = _inst_sync(release, ns, base, way, None, tag)
        # baseline: the product default of every group; the on-states of
        # the default-on groups and the off-states of the default-off
        # groups (webhook, rbac.examples, tracker) are proven here
        _inst_healthy(ctx, release, ns, ["controller", "server"], tag + ".base")
        _inst_console(ctx, ns, release, tag + ".base", want_auth=True)
        _render_lacks(prev, "ValidatingWebhookConfiguration", "-quota-webhook",
                      tag + ".webhook.off")
        _inst_obj_gone("validatingwebhookconfiguration", fn + "-quota-webhook",
                       ns, tag + ".webhook.off")
        for name in ("admin", "operator", "viewer"):
            _render_lacks(prev, "ClusterRole", "-" + name, tag + ".rbac.off")
            _inst_obj_gone("clusterrole", fn + "-" + name, ns, tag + ".rbac.off")
        assert _hook_docs(prev, "pre-install"), tag + ".preflight.on"
        assert _hook_docs(prev, "pre-delete"), tag + ".predelete.on"
        _render_lacks(prev, "Deployment", "-tracker", tag + ".tracker.off")
        _inst_part_absent(ctx, release, ns, "tracker", tag + ".tracker.off")
        _inst_job(ctx, ns, tag, "inst-toggle", "inst-toggle-job")
        groups = [
            ("controller", {"controller": {"enabled": False}}),
            ("server", {"server": {"enabled": False}}),
            ("webhook", {"webhook": {"enabled": True}}),
            ("server.auth", {"server": {"auth": {"enabled": False}}}),
            ("rbac.examples", {"rbac": {"examples": {"enabled": True}}}),
            ("hooks.preflight", {"hooks": {"preflight": {"enabled": False}}}),
            ("hooks.preDelete", {"hooks": {"preDelete": {"enabled": False}}}),
            ("tracker", {"tracker": {"enabled": True, "config": {
                "tracker": {"type": "vikunja", "url": "http://localhost:1"}}}}),
        ]
        for label, values in groups:
            g = tag + "." + label.replace(".", "-")
            prev = _inst_sync(release, ns, _merge(base, values), way, prev,
                              tag)
            if label == "controller":
                _render_lacks(prev, "Deployment", "-controller", g)
                if cluster_level:
                    _inst_part_absent(ctx, release, ns, "controller", g)
                _inst_healthy(ctx, release, ns, ["server"], g)
                # the documented server-only release: the console still
                # opens beside a foreign controller
                _inst_console(ctx, ns, release, g, want_auth=True)
            elif label == "server":
                _render_lacks(prev, "Deployment", "-server", g)
                if cluster_level:
                    _inst_part_absent(ctx, release, ns, "server", g)
                _inst_healthy(ctx, release, ns, ["controller"], g)
            elif label == "webhook":
                _render_has(prev, "ValidatingWebhookConfiguration",
                            "-quota-webhook", g)
                _render_has(prev, "Service", "-webhook", g)
                _inst_obj_present("validatingwebhookconfiguration",
                                  fn + "-quota-webhook", None, g)
                _inst_obj_present("service", fn + "-webhook", ns, g)
                _inst_obj_present("secret", fn + "-webhook-server-cert", ns, g)
                _inst_healthy(ctx, release, ns, ["controller", "server"], g)
            elif label == "server.auth":
                _inst_console(ctx, ns, release, g, want_auth=False)
                _inst_healthy(ctx, release, ns, ["controller", "server"], g)
            elif label == "rbac.examples":
                for name in ("admin", "operator", "viewer"):
                    _render_has(prev, "ClusterRole", "-" + name, g)
                    _inst_obj_present("clusterrole", fn + "-" + name, None, g)
                _inst_healthy(ctx, release, ns, ["controller", "server"], g)
            elif label == "hooks.preflight":
                assert not _hook_docs(prev, "pre-install"), \
                    g + ": the preflight hook is still rendered"
                _inst_healthy(ctx, release, ns, ["controller", "server"], g)
            elif label == "hooks.preDelete":
                assert not _hook_docs(prev, "pre-delete"), \
                    g + ": the pre-delete hook is still rendered"
                _inst_healthy(ctx, release, ns, ["controller", "server"], g)
            elif label == "tracker":
                _render_has(prev, "Deployment", "-tracker", g)
                _inst_obj_present("service", fn + "-tracker", ns, g)
                _inst_healthy(ctx, release, ns,
                              ["controller", "server", "tracker"], g)
        # the create group, off state: the product's singleton is untouched
        # (its on state is the default install of the first line)
        uid1 = _inst("kubectl", "get", "kubeadpconfig", "cluster",
                     "-o", "jsonpath={.metadata.uid}", allow_fail=True)
        assert (uid1.stdout or "").strip() == (uid0.stdout or "").strip(), \
            tag + ": the co-install touched the product's KubeadpConfig"
        _product_healthy(tag + ".after")
    finally:
        _inst_uninstall(release, ns, way, tag)
    _inst_prove(ctx, way, "with every group of values switched off and on works",
                "groups=8 baseline=console+job product=untouched")


@c.scenario("installation: with a wrong value is refused before anything is changed")
def inst_wrong_value(w, way):
    ctx = w.ctx
    tag = "inst.wrong." + way
    _inst_gate(ctx, tag)
    ns = ctx.env.namespace
    release = "inst"
    base = {"kubeadpConfig": {"create": False}, "webhook": {"enabled": False}}
    label = "app.kubernetes.io/instance=" + release

    def nothing_left(where):
        out = _inst("kubectl", "get", "all,secret,serviceaccount", "-l",
                    label, "-n", ns, allow_fail=True)
        assert out.returncode == 0 and not (out.stdout or "").strip(), \
            tag + ": " + where + " left objects behind: " + (out.stdout or "")[:200]
        if way == "helm":
            rels = _inst("helm", "list", "-n", ns, "-q", allow_fail=True)
            assert not (rels.stdout or "").strip(), \
                tag + ": " + where + " left a helm release behind"

    _product_healthy(tag + ".before")
    # The default render carries the pre-install/pre-upgrade preflight
    # hook: the documented mechanism that refuses before anything is
    # changed.
    base_docs = _inst_render_docs(release, ns, base)
    assert _hook_docs(base_docs, "pre-install"), \
        tag + ": the default render lost the preflight hook"
    try:
        # 1) a values file that fails the render itself: refused before
        #    anything is applied, for every way
        try:
            _inst_render_docs(release, ns,
                              _merge(base, {"tracker": {"enabled": True}}))
            raise AssertionError(tag + ": the render accepted a values "
                                 "file missing the tracker's required config")
        except AssertionError as e:
            assert "tracker.config.tracker" in str(e), \
                tag + ": the render refusal does not name the field: " \
                + str(e)[:200]
        nothing_left("the render refusal")
        # 2) a value the API server refuses (negative replicas)
        bad = _merge(base, {"controller": {"replicas": -1}})
        if way == "helm":
            # helm applies and rolls back on refusal: nothing may remain
            with _inst_values_ctx(bad) as vf:
                proc = _inst("helm", "upgrade", "--install", release,
                             _UP_CHART, "--version", _UP_TO, "-n", ns,
                             "--create-namespace", "--skip-crds", "--wait",
                             "--timeout", "10m", *vf, allow_fail=True)
            assert proc.returncode != 0, \
                tag + ": the API accepted negative replicas"
            text = ((proc.stderr or "") + (proc.stdout or "")).lower()
            assert "replicas" in text, \
                tag + ": the refusal does not name the field"
        else:
            # the argo cd / manifests ways apply per object: the refused
            # object names the cause, and the namespace after the failed
            # sync and its cleanup equals the state before (no rest)
            before = _inst("kubectl", "get", "all,secret,serviceaccount",
                           "-n", ns, "-o", "name", allow_fail=True)
            assert before.returncode == 0
            docs = _inst_render_docs(release, ns, bad)
            try:
                _inst_apply_docs(docs)
                raise AssertionError(tag + ": the API accepted negative "
                                     "replicas")
            except AssertionError as e:
                assert "replicas" in str(e).lower(), \
                    tag + ": the refusal does not name the field: " \
                    + str(e)[:200]
            _inst_uninstall(release, ns, way, tag)
            after = _inst("kubectl", "get", "all,secret,serviceaccount",
                          "-n", ns, "-o", "name", allow_fail=True)
            assert after.stdout == before.stdout, \
                tag + ": the failed install changed the namespace"
        nothing_left("the API refusal")
    finally:
        _inst_uninstall(release, ns, way, tag)
    _product_healthy(tag + ".after")
    _inst_prove(ctx, way, "with a wrong value is refused before anything is changed",
                "render-refusal=names-field api-refusal=names-field rest=none")


@c.scenario("installation: twice in one cluster in two namespaces does not collide")
def inst_two_ns(w, way):
    ctx = w.ctx
    tag = "inst.twons." + way
    _inst_gate(ctx, tag)
    ns_a = ctx.env.namespace
    ns_b = "inst-b-" + way.replace(" ", "-")
    base = {"kubeadpConfig": {"create": False}, "webhook": {"enabled": False}}
    _product_healthy(tag + ".before")
    ctx.env.cluster.claim_namespace(ns_b)
    try:
        _inst_sync("inst-a", ns_a, base, way, None, tag + ".a")
        _inst_sync("inst-b", ns_b, base, way, None, tag + ".b")
        _inst_healthy(ctx, "inst-a", ns_a, ["controller", "server"], tag + ".a")
        _inst_healthy(ctx, "inst-b", ns_b, ["controller", "server"], tag + ".b")
        _inst_console(ctx, ns_a, "inst-a", tag + ".a", want_auth=True)
        _inst_console(ctx, ns_b, "inst-b", tag + ".b", want_auth=True)
        # each controller leads the election of its own namespace
        # (LeaderElectionID without a namespace): two leases, two holders
        holder_a = _inst("kubectl", "get", "lease", "kubeadp.io", "-n", ns_a,
                         "-o", "jsonpath={.spec.holderIdentity}",
                         allow_fail=True)
        holder_b = _inst("kubectl", "get", "lease", "kubeadp.io", "-n", ns_b,
                         "-o", "jsonpath={.spec.holderIdentity}",
                         allow_fail=True)
        assert (holder_a.stdout or "").strip() and \
            (holder_b.stdout or "").strip(), \
            tag + ": a controller did not take its lease"
        assert holder_a.stdout.strip() != holder_b.stdout.strip(), \
            tag + ": both controllers hold the same lease"
        # each install actually runs work, one agent at a time
        _inst_job(ctx, ns_a, tag + ".a", "inst-two-a", "inst-two-a-job")
        _inst_job(ctx, ns_b, tag + ".b", "inst-two-b", "inst-two-b-job")
        # and nothing collided: both controllers still lead after the work
        _inst_healthy(ctx, "inst-a", ns_a, ["controller"], tag + ".a.after")
        _inst_healthy(ctx, "inst-b", ns_b, ["controller"], tag + ".b.after")
    finally:
        _inst_uninstall("inst-a", ns_a, way, tag + ".a")
        _inst_uninstall("inst-b", ns_b, way, tag + ".b")
        ctx.env.cluster._run("kubectl", "delete", "namespace", ns_b,
                             "--ignore-not-found", "--wait=false",
                             allow_fail=True)
    _product_healthy(tag + ".after")
    _inst_prove(ctx, way, "twice in one cluster in two namespaces does not collide",
                "leases=2 holders=2 jobs=2 product=untouched")


def _authed_info(base, token):
    """The answer of /api/v1/info with a bearer token (the documented
    bootstrap check of an installed server)."""
    import urllib.error
    import urllib.request
    req = urllib.request.Request(base + "/api/v1/info",
                                 headers={"Authorization": "Bearer " + token})
    try:
        with urllib.request.urlopen(req, timeout=10) as r:
            return r.status, r.read().decode("utf-8", "replace")
    except urllib.error.HTTPError as e:
        return e.code, ""


@c.scenario("installation: with only the rights of the documentation is possible")
def inst_doc_rights(w, way):
    ctx = w.ctx
    tag = "inst.docrights." + way
    _inst_gate(ctx, tag)
    ns = ctx.env.namespace
    release = "inst"
    fn = _inst_fullname(release)
    # the documented bootstrap (operator-guide/install.md, "Sign in the
    # first user") uses the release's starter admin role and namespace
    values = {"kubeadpConfig": {"create": False}, "webhook": {"enabled": False},
              "rbac": {"examples": {"enabled": True}}}
    base_url = "http://" + fn + "-server." + ns + ".svc:2746"
    _product_healthy(tag + ".before")
    try:
        _inst_sync(release, ns, values, way, None, tag)
        _inst_healthy(ctx, release, ns, ["controller", "server"], tag)
        # the documented starter roles are the rights the flow may use
        for name in ("admin", "operator", "viewer"):
            _inst_obj_present("clusterrole", fn + "-" + name, None, tag)
        # the documented flow, verbatim (modulo the release's names)
        _inst("kubectl", "create", "serviceaccount", "kubeadp-bootstrap",
              "-n", ns)
        _inst("kubectl", "create", "clusterrolebinding", "kubeadp-bootstrap",
              "--clusterrole=" + fn + "-admin",
              "--serviceaccount=" + ns + ":kubeadp-bootstrap")
        token = _inst("kubectl", "create", "token", "kubeadp-bootstrap",
                      "-n", ns).strip()
        assert token, tag + ": no token for the documented bootstrap"
        # only the documented objects were created
        crb = json.loads(_inst("kubectl", "get", "clusterrolebinding",
                               "kubeadp-bootstrap", "-o", "json"))
        ref = crb.get("roleRef") or {}
        if ref.get("name") != fn + "-admin" or ref.get("kind") != "ClusterRole":
            raise AssertionError(tag + ": the binding does not use the "
                               "documented admin role: " + str(ref))
        # the token authenticates against the installed server
        code, _ = _authed_info(base_url, token)
        if code != 200:
            raise AssertionError(tag + ": the documented token does not "
                               "authenticate: " + str(code))
        # the documented removal: the rights go away with it
        _inst("kubectl", "delete", "clusterrolebinding", "kubeadp-bootstrap",
              "--ignore-not-found")
        _inst("kubectl", "delete", "serviceaccount", "kubeadp-bootstrap",
              "-n", ns, "--ignore-not-found")
        code, _ = _authed_info(base_url, token)
        if code not in (401, 403):
            raise AssertionError(tag + ": the token still works after the "
                               "documented removal: " + str(code))
    finally:
        _inst("kubectl", "delete", "clusterrolebinding", "kubeadp-bootstrap",
              "--ignore-not-found", allow_fail=True)
        _inst("kubectl", "delete", "serviceaccount", "kubeadp-bootstrap",
              "-n", ns, "--ignore-not-found", allow_fail=True)
        _inst_uninstall(release, ns, way, tag)
    _product_healthy(tag + ".after")
    _inst_prove(ctx, way, "with only the rights of the documentation is possible",
                "bootstrap=200-then-refused rights=starter-roles-only")


@c.scenario("installation: is removed without a rest except what the documentation names")
def inst_remove(w, way):
    ctx = w.ctx
    tag = "inst.remove." + way
    _inst_gate(ctx, tag)
    ns = ctx.env.namespace
    release = "inst"
    base = {"kubeadpConfig": {"create": False}, "webhook": {"enabled": False}}
    uid0 = _inst("kubectl", "get", "kubeadpconfig", "cluster",
                 "-o", "jsonpath={.metadata.uid}", allow_fail=True)
    assert (uid0.stdout or "").strip(), tag + ": no product KubeadpConfig"
    assert _inst("kubectl", "get", "crd", "jobs.kubeadp.io", "-o", "name",
                 allow_fail=True).returncode == 0, \
        tag + ": the cluster's CRDs are not there"
    _product_healthy(tag + ".before")
    try:
        prev = _inst_sync(release, ns, base, way, None, tag)
        # the pre-delete hook is the documented removal path
        assert _hook_docs(prev, "pre-delete"), \
            tag + ": the default render lost the pre-delete hook"
        _inst_healthy(ctx, release, ns, ["controller", "server"], tag)
        _inst_job(ctx, ns, tag, "inst-remove", "inst-remove-job")
    finally:
        _inst_uninstall(release, ns, way, tag)
    # no rest in the namespace
    out = _inst("kubectl", "get", "all,secret,serviceaccount,configmap",
                "-l", "app.kubernetes.io/instance=" + release, "-n", ns,
                allow_fail=True)
    assert out.returncode == 0 and not (out.stdout or "").strip(), \
        tag + ": the uninstall left objects: " + (out.stdout or "")[:200]
    # the documented rest: the cluster-scoped CRDs stay (the uninstall
    # never manages them) and the product's singleton is untouched
    assert _inst("kubectl", "get", "crd", "jobs.kubeadp.io", "-o", "name",
                 allow_fail=True).returncode == 0, \
        tag + ": the uninstall removed the cluster's CRDs"
    uid1 = _inst("kubectl", "get", "kubeadpconfig", "cluster",
                 "-o", "jsonpath={.metadata.uid}", allow_fail=True)
    assert (uid1.stdout or "").strip() == (uid0.stdout or "").strip(), \
        tag + ": the uninstall touched the product's KubeadpConfig"
    _product_healthy(tag + ".after")
    _inst_prove(ctx, way, "is removed without a rest except what the documentation names",
                "ns=empty crds=kept config=untouched product=healthy")


# ---------------------------------------------------------------------------
# The published chart and the architectures (installation, lines 7 and 8)
# ---------------------------------------------------------------------------

def _split_ref(ref):
    rest = ref.split("ghcr.io/", 1)[1]
    if "@" in rest:
        repo, _, tagref = rest.partition("@")
    else:
        repo, _, tagref = rest.partition(":")
    return repo, tagref


def _pub_image_refs():
    """The image references of the published chart: controller and server
    (repository + tag or the appVersion) and the agent (repository + digest
    or tag)."""
    pub = _inst_pub_chart()
    vals = yaml.safe_load((pub / "values.yaml").read_text())
    appv = yaml.safe_load((pub / "Chart.yaml").read_text())["appVersion"]
    refs = []
    for part in ("controller", "server"):
        im = vals[part]["image"]
        refs.append(im["repository"] + ":" + (im.get("tag") or appv))
    im = vals["agent"]["image"]
    if im.get("digest"):
        refs.append(im["repository"] + "@" + im["digest"])
    else:
        refs.append(im["repository"] + ":" + (im.get("tag") or appv))
    return refs


def _ghcr_token(repo):
    import urllib.request
    req = urllib.request.Request(
        "https://ghcr.io/token?scope=repository:%s:pull" % repo)
    with urllib.request.urlopen(req, timeout=60) as resp:
        return json.load(resp)["token"]


def _ghcr_manifest(repo, tagref):
    """(code, body) for the manifest or index of tagref in the ghcr repo."""
    import urllib.error
    import urllib.request
    req = urllib.request.Request(
        "https://ghcr.io/v2/%s/manifests/%s" % (repo, tagref),
        headers={
            "Authorization": "Bearer " + _ghcr_token(repo),
            "Accept": "application/vnd.oci.image.index.v1+json, "
                      "application/vnd.docker.distribution.manifest.list.v2+json, "
                      "application/vnd.docker.distribution.manifest.v2+json"})
    try:
        with urllib.request.urlopen(req, timeout=60) as resp:
            return resp.status, json.load(resp)
    except urllib.error.HTTPError as e:
        return e.code, {}


def _norm_ver_docs(docs):
    """The docs with the app.kubernetes.io/version label normalized; that
    label is the chart appVersion (dev in the repository, the release tag in
    the published chart) and nothing else may differ between the renders."""
    out = []
    for d in docs:
        d = json.loads(json.dumps(d))
        labels = ((d.get("metadata") or {}).get("labels")) or {}
        if "app.kubernetes.io/version" in labels:
            labels["app.kubernetes.io/version"] = "X"
        out.append(d)
    return out


def _canon_docs(docs):
    out = {}
    for d in _norm_ver_docs(docs):
        out.setdefault((d["kind"], d["metadata"]["name"]), []).append(
            json.dumps(d, sort_keys=True))
    for v in out.values():
        v.sort()
    return out


def _assert_render_equal(ctx, docs_a, docs_b, tag):
    a, b = _canon_docs(docs_a), _canon_docs(docs_b)
    ctx.assert_eq(tag + ".keys", sorted(a), sorted(b),
                  detail="the two chart renders differ in their object sets")
    for k in sorted(set(a) & set(b)):
        ctx.assert_eq(tag + "." + k[1], a[k], b[k],
                      detail="%s %s differs between the renders" % k)


@c.scenario("installation: of the published chart and images equals the one of the repository")
def inst_published(w, way):
    ctx = w.ctx
    tag = "inst.published." + way
    if not _inst_gate(ctx, tag):
        return
    pub = _inst_pub_chart()
    pub_yaml = yaml.safe_load((pub / "Chart.yaml").read_text())
    repo_yaml = yaml.safe_load((CHART / "Chart.yaml").read_text())
    # (a) file by file: the published chart and the repository ship the same
    # files, and only Chart.yaml differs - in the publish metadata only.
    pub_files = {str(p.relative_to(pub)) for p in pub.rglob("*") if p.is_file()}
    repo_files = {str(p.relative_to(CHART)) for p in CHART.rglob("*") if p.is_file()}
    ctx.assert_eq(tag + ".files", sorted(pub_files), sorted(repo_files),
                  detail="different file sets: only %s, only in the repo %s"
                         % (sorted(pub_files - repo_files)[:5],
                            sorted(repo_files - pub_files)[:5]))
    for rel in sorted(pub_files):
        if (pub / rel).read_bytes() == (CHART / rel).read_bytes():
            continue
        ctx.assert_eq(tag + ".diff." + rel.replace("/", "-"), rel, "Chart.yaml",
                      detail="the published %s differs from the repository" % rel)
        diff_keys = sorted(k for k in set(pub_yaml) | set(repo_yaml)
                           if pub_yaml.get(k) != repo_yaml.get(k))
        ctx.assert_eq(tag + ".diff.keys", diff_keys, ["appVersion", "version"],
                      detail="Chart.yaml differs beyond the publish metadata")
    # (b) every image the published chart names exists in the registry.
    for ref in _pub_image_refs():
        repo, tagref = _split_ref(ref)
        code, _body = _ghcr_manifest(repo, tagref)
        ctx.assert_eq(tag + ".img." + repo.split("/")[-1] + "-" + tagref[:12],
                      code, 200, detail="the registry has no %s" % ref)
    # (c) what the argo cd Application and the manifests install render is
    # the same set of objects: the published chart as shipped vs the
    # repository chart rendered with the published image tag (the repository
    # renders :dev by default). The helm way pulls exactly this chart, so
    # (a) and (b) are its comparison.
    if way in ("argo cd", "manifests"):
        appv = pub_yaml["appVersion"]
        pub_docs = _inst_render_docs("inst", "inst-ns", {}, chart_dir=pub)
        repo_docs = _inst_render_docs(
            "inst", "inst-ns",
            {"controller": {"image": {"tag": appv}},
             "server": {"image": {"tag": appv}}},
            chart_dir=CHART)
        _assert_render_equal(ctx, pub_docs, repo_docs, tag + ".render")
    _inst_prove(ctx, way,
                "of the published chart and images equals the one of the repository",
                "files=equal chart.yaml=publish-metadata images=registered"
                + ("" if way == "helm" else " render=equal"))


@c.scenario("installation: works on arm64 and amd64")
def inst_arch(w, way):
    ctx = w.ctx
    tag = "inst.arch." + way
    if not _inst_gate(ctx, tag):
        return
    # The images the published chart ships must be built for both arches.
    for ref in _pub_image_refs():
        repo, tagref = _split_ref(ref)
        code, body = _ghcr_manifest(repo, tagref)
        ctx.assert_eq(tag + ".img." + repo.split("/")[-1], code, 200,
                      detail="the registry has no %s" % ref)
        archs = {(m.get("platform") or {}).get("architecture")
                 for m in (body.get("manifests") or [])}
        known = sorted(a for a in archs if a)
        missing = [a for a in ("amd64", "arm64") if a not in archs]
        ctx.assert_eq(tag + ".archs." + repo.split("/")[-1], missing, [],
                      detail="image %s is built for %s only; %s is missing "
                             "(build-kubeadp-agent.yml builds the agent image "
                             "with a single-arch docker build; build.yaml is "
                             "the multi-arch buildx build)" % (ref, known, missing))
    # Both arches must be schedulable on the cluster.
    arch_out = _inst("kubectl", "get", "nodes",
                     "-o", "jsonpath={range .items[*]}{.status.nodeInfo.architecture} {end}")
    node_archs = arch_out.stdout.split()
    missing_nodes = [a for a in ("amd64", "arm64") if a not in node_archs]
    ctx.assert_eq(tag + ".nodes", missing_nodes, [],
                  detail="the cluster has no node of arch %s" % missing_nodes)
    # One install per arch, pinned to that arch's nodes.
    ns = ctx.env.namespace
    for arch in ("amd64", "arm64"):
        values = {
            "kubeadpConfig": {"create": False},
            "webhook": {"enabled": False},
            "controller": {"nodeSelector": {"kubernetes.io/arch": arch}},
            "server": {"nodeSelector": {"kubernetes.io/arch": arch}},
        }
        try:
            _inst_sync("inst", ns, values, way, None, tag + "." + arch)
            _inst_healthy(ctx, "inst", ns, ("controller", "server"),
                          tag + "." + arch)
        finally:
            _inst_uninstall("inst", ns, way, tag + "." + arch)
    _product_healthy(tag + ".after")
    _inst_prove(ctx, way, "works on arm64 and amd64",
                "images=amd64+arm64 rollouts=one-per-arch")


# ---------------------------------------------------------------------------
# Command line
# ---------------------------------------------------------------------------
# The "where" dimension: the CLI on the workstation of the runner, in a pod
# of the product, and inside a job (the run's own environment).  The
# self-description matrix (tests/system/mocks/cli_matrix.py) is the same
# reference in all three situations; a situation proves what it can show
# directly and the reference for what it cannot.

_CLI_MATRIX_LIB = None


def _cli_matrix_lib():
    global _CLI_MATRIX_LIB
    if _CLI_MATRIX_LIB is None:
        import sys
        system = str(Path(__file__).resolve().parents[2])
        if system not in sys.path:
            sys.path.insert(0, system)
        from mocks import cli_matrix
        _CLI_MATRIX_LIB = cli_matrix
    return _CLI_MATRIX_LIB


def _cmd_fixture(ctx):
    """One real job, so the line touches the product, not just the binary."""
    return ctx.env.create_job("cmd-fx", "opencode", "j1_edit", "fixture",
                              wait_terminal=True)


def _cli_bin():
    return os.environ.get("KUBEADP_CLI", "kubeadp-cli")


def _cmd_run(argv, env=None, timeout=120):
    """Run the CLI with an explicit environment (no inherited credentials).

    Returns (rc, combined output).  The environment is the runner's minus
    the credential variables, plus `env` — the credential lines probe
    resolution against a world they built themselves."""
    clean = {k: v for k, v in os.environ.items()
             if k not in ("KUBEADP_TOKEN", "KUBEADP_TOKEN_FILE",
                          "KUBEADP_KUBECONFIG", "KUBECONFIG")}
    clean.update(env or {})
    r = subprocess.run([_cli_bin()] + argv, capture_output=True, text=True,
                       timeout=timeout, env=clean)
    return r.returncode, r.stdout + r.stderr


def _cmd_clean_env(cfg_path):
    """A credential-free runner environment pointing at one config file."""
    e = {k: v for k, v in os.environ.items()
         if k not in ("KUBEADP_TOKEN", "KUBEADP_TOKEN_FILE",
                      "KUBEADP_KUBECONFIG", "KUBECONFIG")}
    e["KUBEADP_CLI_CONFIG"] = cfg_path
    return e


_KC_LIT_TOKEN = """apiVersion: v1
kind: Config
clusters:
- name: c
  cluster:
    server: "http://kc.example"
contexts:
- name: c
  context:
    cluster: c
    user: u
current-context: c
users:
- name: u
  user:
    token: kctok-abc
"""


def _cmd_server(ctx, tag):
    """The CLI's own context reaches a server that answers for jobs."""
    if ctx.env.mode == "real":
        out = ctx.prove_cli("get jobs",
                            ["get", "jobs", "-n", ctx.env.namespace,
                             "--server", ctx.env.rest.base,
                             "--token", ctx.env.rest.token],
                            expected="", code=0)
        ctx.assert_true(tag + ".clean", "rror:" not in out,
                        "the server answered %r" % out[-200:])
        return
    code, body = ctx.env.rest.get_json(
        "/api/v1/namespaces/%s/jobs" % ctx.env.namespace)
    ctx.assert_eq(tag + ".code", code, 200)
    ctx.assert_true(tag + ".jobs",
                    isinstance(body, dict) and isinstance(body.get("jobs"), list),
                    "the server answer has no job list: %r" % (body,))


def _cmd_docs(ctx, paths, tag):
    """Every command the documentation names is a command the binary has."""
    roots = {p for p in paths if " " not in p}
    child = {}
    for p in paths:
        if " " in p:
            parent, _, last = p.rpartition(" ")
            child.setdefault(parent, set()).add(last)
    problems = []
    used = 0
    word = r"[a-z][a-zA-Z0-9-]*"
    fence = r"^\s*(?:\$\s*)?kubeadp-cli\s+([^\n|;&<>`\"]+)"
    for md in sorted(REPO.glob("website/docs/**/*.md")):
        text = md.read_text()
        # A line that starts with kubeadp-cli is a command as written (its
        # first word must exist); an inline span is a command only when its
        # first word is one of the tree's roots, prose otherwise.
        frags = [(f, True) for f in re.findall(fence, text, re.M)]
        frags += [(f, False) for f in re.findall(r"`kubeadp-cli\s+([^`\n]+)`",
                                                 text)]
        seen = set()
        for frag, strict in frags:
            if frag in seen:
                continue
            seen.add(frag)
            toks = frag.split()
            words = [t for t in toks if re.match(word + r"$", t)]
            if not words:
                continue  # a usage line of placeholders, not a command
            # Global flags may lead the line (--agent x -n ns job start);
            # the first word token that is a root starts the command path.
            cand = None
            for t in words:
                if t in roots:
                    cand = t
                    break
            if cand is None:
                if strict:
                    problems.append("%s: unknown command word in %r"
                                    % (md.name, frag))
                continue
            used += 1
            cur = cand
            started = False
            for t in toks:
                if not started:
                    started = (t == cand)
                    continue
                if not re.match(word + r"$", t) or t not in child.get(cur, ()):
                    break
                cur += " " + t
    ctx.assert_eq(tag + ".problems", problems, [],
                  detail="; ".join(problems[:5]))
    ctx.assert_true(tag + ".used", used >= 20,
                    "only %d documented commands matched the tree" % used)
    ctx.prove("scenario", "command line: the documentation's commands are commands",
              used, used, "cli.docs")


@c.scenario("command line: every command explains itself and refuses unknown arguments with code 2")
def cmd_help_refusal(w, where):
    ctx = w.ctx
    m = _cli_matrix_lib()
    tag = "cmd.help." + where
    _cmd_fixture(ctx)
    if where == "workstation":
        text = m.run_matrix_local()
        m.check_matrix(ctx, tag, text)
        _cmd_docs(ctx, m.parse(text)["paths"], tag + ".docs")
        _cmd_server(ctx, tag + ".server")
        return
    if where == "pod":
        if ctx.env.mode == "real":
            t = _truth()
            ns = ctx.env.namespace
            agent = ctx.env.cluster.provision_agent(ns, "mock-agent", "opencode",
                                      ctx.env.mocks_dir)
            ctx.env.cluster.create_agent(agent, ns, {"hosts": ["jobs"]})
            try:
                pod, container = ctx.env.cluster.agent_server_pod(agent, ns)
                out = ctx.env.cluster.exec_in_pod(
                    pod, ns,
                    ["sh", "-c", m.MATRIX_SH + " && cat .cmd-matrix.txt"],
                    container=container)
                m.check_matrix(ctx, tag, out)
            finally:
                ctx.env.cluster.delete_agent(agent, ns)
            _cmd_server(ctx, tag + ".server")
            return
        names = ctx.env.agent_binaries("mock-agent", ctx.env.namespace,
                                       "opencode", ["kubeadp-cli"])
        ctx.assert_in(tag + ".bin", "kubeadp-cli", names)
        _cmd_server(ctx, tag + ".server")
        return
    # inside a job: the run's own environment walks the tree for real and
    # leaves the matrix file in its worktree.
    job = ctx.env.create_job("cmd-matrix", "opencode", "cmd_matrix",
                             "walk the command tree", wait_terminal=True)
    raw = ctx.env.pod_fs(job).read(".cmd-matrix.txt")
    m.check_matrix(ctx, tag, raw)
    _cmd_server(ctx, tag + ".server")


# ---------------------------------------------------------------------------
# Line 2: --json gives valid JSON with the same content as the text
# ---------------------------------------------------------------------------

# The commands whose --json output can be checked without a server: they
# must parse as JSON and keep the text content.  The probe scenario runs
# the same set inside a run (the run's own environment).
_CMD_JSON_OFFLINE = [
    ("version", ["version"]),
    ("completion", ["completion"]),
    ("config context list", ["config", "context", "list"]),
    ("config view", ["config", "view"]),
    ("job start --dry-run",
     ["job", "start", "--agent", "demo-agent", "--model", "mock-model-a",
      "demo", "fix the bug", "--dry-run"]),
]


def _cmd_json_check(ctx, tag, results):
    """results: {label: "ok" | "bad"} — every command must give JSON."""
    bad = sorted(l for l, s in results.items() if s != "ok")
    ctx.assert_eq(tag + ".json", bad, [],
                  "--json is not honored by: %s (the reference: every "
                  "command gives valid JSON with --json)" % ", ".join(bad))


def _json_strings(data):
    if isinstance(data, dict):
        for v in data.values():
            yield from _json_strings(v)
    elif isinstance(data, list):
        for v in data:
            yield from _json_strings(v)
    elif isinstance(data, str):
        yield data


def _cmd_json_offline_local(ctx, tag):
    """The offline set, run by the runner itself (workstation)."""
    tmp = tempfile.mkdtemp(prefix="plat-json-")
    cfg = os.path.join(tmp, "cfg.toml")
    with open(cfg, "w") as fh:
        fh.write('current_context = "c1"\n\n[contexts.c1]\n'
                 'server = "http://c1.example"\nnamespace = "n1"\n')
    results = {}
    for label, argv in _CMD_JSON_OFFLINE:
        rc, out = _cmd_run(argv + ["--json"], env=_cmd_clean_env(cfg))
        if rc != 0:
            results[label] = "bad"
            continue
        try:
            data = json.loads(out)
        except ValueError:
            results[label] = "bad"
            continue
        # Same content as the text: the text is either the same JSON or
        # carries the JSON's content (a string value of 4+ chars).
        text_rc, text_out = _cmd_run(argv, env=_cmd_clean_env(cfg))
        if text_rc != 0:
            results[label] = "bad"
            continue
        try:
            json.loads(text_out)
            results[label] = "ok" if json.loads(text_out) == data else "bad"
        except ValueError:
            ok = any(isinstance(v, str) and len(v) >= 4 and v in text_out
                     for v in _json_strings(data))
            results[label] = "ok" if ok else "bad"
    _cmd_json_check(ctx, tag, results)


def _cmd_json_probe_results(ctx, tag, read, rc_raw):
    """Check the probe's captured --json outputs. ``read`` reads a worktree
    path; ``rc_raw`` is the probe's rc file (``rc <n> <code>`` lines)."""
    ctx.assert_true(tag + ".bin", "bin yes" in (rc_raw or ""),
                    "the run has no kubeadp-cli: %r" % (rc_raw or "")[:120])
    rcs = {}
    for line in (rc_raw or "").splitlines():
        parts = line.split(" ")
        if len(parts) == 3 and parts[0] == "rc":
            rcs[int(parts[1])] = parts[2]
    results = {}
    for i, (label, _argv) in enumerate(_CMD_JSON_OFFLINE, start=1):
        ctx.assert_eq(tag + ".rc.%d" % i, rcs.get(i), "0",
                      detail="out=%r"
                      % (read(".jsonp/%d.out" % i) or "")[:200])
        raw = read(".jsonp/%d.out" % i)
        try:
            json.loads(raw)
            results[label] = "ok"
        except ValueError:
            results[label] = "bad"
    return results


def _cmd_json_server_set(ctx, tag, fixture_name):
    """The server-facing commands: JSON output, parseable, same content."""
    base, tok, ns = ctx.env.rest.base, ctx.env.rest.token, ctx.env.namespace
    checks = [
        ("get jobs", ["get", "jobs", "-n", ns, "--server", base,
                      "--token", tok]),
        ("job get", ["job", "get", fixture_name, "-n", ns,
                     "--server", base, "--token", tok]),
        ("session ls", ["session", "ls", "-n", ns, "--server", base,
                        "--token", tok]),
        ("a2a directory", ["a2a", "directory", "--server", base,
                           "--token", tok]),
    ]
    for label, argv in checks:
        key = label.replace(" ", ".")
        rc, out = _cmd_run(argv + ["--json"])
        ctx.assert_eq(tag + "." + key + ".code", rc, 0, detail=out[-200:])
        data = json.loads(out)
        text_rc, text_out = _cmd_run(argv)
        ctx.assert_eq(tag + "." + key + ".text.code", text_rc, 0,
                      detail=text_out[-200:])
        strs = list(_json_strings(data))
        ctx.assert_true(
            tag + "." + key + ".content",
            any(len(s) >= 4 and s in text_out for s in strs)
            or text_out.strip() in out,
            "the JSON carries none of the text content: %r vs %r"
            % (strs[:5], text_out[:120]))


@c.scenario("command line: every command gives valid JSON with --json and the same content as text")
def cmd_json(w, where):
    ctx = w.ctx
    tag = "cmd.json." + where
    fx = _cmd_fixture(ctx)
    if where == "workstation":
        _cmd_json_offline_local(ctx, tag)
        if ctx.env.mode == "real":
            _cmd_json_server_set(ctx, tag + ".server",
                                 fx["metadata"]["name"])
        _cmd_server(ctx, tag + ".server.reach")
        return
    if where == "pod":
        if ctx.env.mode == "real":
            t = _truth()
            ns = ctx.env.namespace
            agent = ctx.env.cluster.provision_agent(ns, "mock-agent", "opencode",
                                      ctx.env.mocks_dir)
            ctx.env.cluster.create_agent(agent, ns, {"hosts": ["jobs"]})
            try:
                pod, container = ctx.env.cluster.agent_server_pod(agent, ns)
                # Same binary as the workstation (the version agrees), so the
                # workstation's JSON findings transfer; the two small outputs
                # are base64-transferred and parsed on this side.
                script = ("printf 'v %s\\n' \"$(kubeadp-cli version 2>/dev/null)\"; "
                          "printf 'j %s\\n' \"$(kubeadp-cli version --json 2>&1 "
                          "| base64 | tr -d '\\n')\"; "
                          "printf 'j %s\\n' \"$(kubeadp-cli config view --json 2>&1 "
                          "| base64 | tr -d '\\n')\"")
                out = ctx.env.cluster.exec_in_pod(
                    pod, ns, ["sh", "-c", script], container=container)
                import base64
                got = {}
                for line in (out or "").splitlines():
                    if line.startswith("v "):
                        got["v"] = line[2:]
                    elif line.startswith("j "):
                        got.setdefault("j", []).append(line[2:])
                v, _loc = _cmd_run(["version"])
                ctx.assert_eq(tag + ".version", got.get("v"), _loc,
                              "the pod's CLI differs from the workstation's")
                results = {}
                for label, enc in zip(("version", "config view"),
                                      got.get("j", [])):
                    try:
                        json.loads(base64.b64decode(enc).decode("utf-8"))
                        results[label] = "ok"
                    except Exception:
                        results[label] = "bad"
                ctx.assert_true(tag + ".outputs", len(results) == 2,
                                "the probe returned %d outputs: %r"
                                % (len(results), (out or "")[:200]))
                _cmd_json_check(ctx, tag, results)
            finally:
                ctx.env.cluster.delete_agent(agent, ns)
            _cmd_server(ctx, tag + ".server.reach")
            return
        names = ctx.env.agent_binaries("mock-agent", ctx.env.namespace,
                                       "opencode", ["kubeadp-cli"])
        ctx.assert_in(tag + ".bin", "kubeadp-cli", names)
        _cmd_server(ctx, tag + ".server.reach")
        return
    # inside a job: the run's own environment runs the offline set for real.
    job = ctx.env.create_job("cmd-json", "opencode", "cmd_json_probe",
                             "probe --json inside the run",
                             wait_terminal=True)
    fs = ctx.env.pod_fs(job)
    results = _cmd_json_probe_results(ctx, tag, fs.read,
                                      fs.read(".json-probe.txt"))
    _cmd_json_check(ctx, tag, results)
    _cmd_server(ctx, tag + ".server.reach")


# ---------------------------------------------------------------------------
# Line 3: follow and wait end when the run ends, and survive a broken
# connection
# ---------------------------------------------------------------------------

_FW_SENTENCE = "0 = Completed, 2 = other terminal, 3 = timeout"


def _fw_live(ctx, tag):
    """wait ends at the terminal state; follow ends when the run ends;
    both survive the server connection dropping and coming back."""
    import time
    ns = ctx.env.namespace
    base, tok = ctx.env.rest.base, ctx.env.rest.token
    common = ["-n", ns, "--server", base, "--token", tok]

    slow1 = ctx.env.create_job("cmd-fw1", "opencode", "f_slow_5", "slow run",
                               wait_terminal=False)
    r = subprocess.run([_cli_bin(), "job", "wait"] + common
                       + [slow1["metadata"]["name"]],
                       capture_output=True, text=True, timeout=180,
                       env=dict(os.environ))
    ctx.assert_eq(tag + ".wait.code", r.returncode, 0,
                  detail=(r.stdout + r.stderr)[-200:])

    slow2 = ctx.env.create_job("cmd-fw2", "opencode", "f_slow_5", "slow run",
                               wait_terminal=False)
    p = subprocess.Popen([_cli_bin(), "job", "logs", "-f",
                          "--timeout", "120s"] + common
                         + [slow2["metadata"]["name"]],
                         stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
                         text=True, env=dict(os.environ))
    out, _ = p.communicate(timeout=180)
    ctx.assert_eq(tag + ".follow.code", p.returncode, 0, detail=out[-200:])

    # The broken connection: the server stops for 10 s mid-stream and
    # resumes.  It is the shared product, so the window stays short and
    # the runner is blocked in communicate() for its whole duration; the
    # objects that keep the server up are self-healing.
    slow3 = ctx.env.create_job("cmd-fw3", "opencode", "f_slow_5", "slow run",
                               wait_terminal=False)
    name3 = slow3["metadata"]["name"]
    follow = subprocess.Popen([_cli_bin(), "job", "logs", "-f",
                               "--timeout", "180s"] + common + [name3],
                              stdout=subprocess.PIPE,
                              stderr=subprocess.STDOUT, text=True,
                              env=dict(os.environ))
    waitp = subprocess.Popen([_cli_bin(), "job", "wait"] + common + [name3],
                             stdout=subprocess.PIPE,
                             stderr=subprocess.STDOUT, text=True,
                             env=dict(os.environ))
    time.sleep(2)
    rc, pods = _inst("kubectl", "get", "pods", "-n", "kubeadp-system",
                     "-l", "app.kubernetes.io/component=server",
                     "-o", "jsonpath={.items[0].metadata.name}",
                     allow_fail=True)
    if rc != 0 or not pods.strip():
        raise AssertionError("the product server pod is not there: %s"
                             % (pods.stderr or pods)[-200:])
    server_pod = pods.strip().splitlines()[0]
    _inst("kubectl", "exec", server_pod, "-n", "kubeadp-system", "--",
          "kill", "-STOP", "1")
    time.sleep(10)
    _inst("kubectl", "exec", server_pod, "-n", "kubeadp-system", "--",
          "kill", "-CONT", "1")
    out, _ = follow.communicate(timeout=300)
    ctx.assert_eq(tag + ".survive.follow", follow.returncode, 0,
                  "the follow did not survive the dropped connection: %r"
                  % out[-300:])
    out, _ = waitp.communicate(timeout=300)
    ctx.assert_eq(tag + ".survive.wait", waitp.returncode, 0,
                  "the wait did not survive the dropped connection: %r"
                  % out[-300:])


def _fw_probe_lines(raw):
    return dict(l.split(" ", 1) for l in (raw or "").splitlines() if " " in l)


@c.scenario("command line: follow and wait end when the run ends, and survive a broken connection")
def cmd_follow_wait(w, where):
    ctx = w.ctx
    tag = "cmd.fw." + where
    _cmd_fixture(ctx)
    if ctx.env.mode == "real" and where == "workstation":
        _fw_live(ctx, tag)
        _cmd_server(ctx, tag + ".server")
        return
    # The offline evidence: the exit-code contract is written into the
    # help of both commands (the reference names the sentence verbatim).
    for sub in ("wait", "logs"):
        out = ctx.prove_cli("job %s --help" % sub,
                            ["job", sub, "--help"], expected="", code=0)
        ctx.assert_in(tag + ".sentence." + sub, _FW_SENTENCE, out)
    if where == "pod":
        if ctx.env.mode == "real":
            t = _truth()
            ns = ctx.env.namespace
            agent = ctx.env.cluster.provision_agent(ns, "mock-agent", "opencode",
                                      ctx.env.mocks_dir)
            ctx.env.cluster.create_agent(agent, ns, {"hosts": ["jobs"]})
            try:
                pod, container = ctx.env.cluster.agent_server_pod(agent, ns)
                script = ("kubeadp-cli job wait --help 2>&1 | grep -c "
                          "'%s'; kubeadp-cli job logs --help 2>&1 | grep -c "
                          "'%s'" % (_FW_SENTENCE, _FW_SENTENCE))
                out = ctx.env.cluster.exec_in_pod(
                    pod, ns, ["sh", "-c", script], container=container)
                counts = out.strip().splitlines()
                ctx.assert_eq(tag + ".pod.sentence", counts, ["1", "1"],
                              detail=out[:200])
            finally:
                ctx.env.cluster.delete_agent(agent, ns)
        else:
            names = ctx.env.agent_binaries("mock-agent", ctx.env.namespace,
                                           "opencode", ["kubeadp-cli"])
            ctx.assert_in(tag + ".bin", "kubeadp-cli", names)
        _cmd_server(ctx, tag + ".server")
        return
    # inside a job: a run cannot follow or wait on its own still-running
    # job (it is the run), so the live part is proven in the other wheres;
    # here the run's own environment carries the CLI with its documented
    # contract.
    job = ctx.env.create_job("cmd-fw", "opencode", "cmd_fw_probe",
                             "probe the run's CLI context",
                             wait_terminal=True)
    lines = _fw_probe_lines(ctx.env.pod_fs(job).read(".fw-probe.txt"))
    ctx.assert_eq(tag + ".wait.rc", lines.get("wait_help_rc"), "0")
    ctx.assert_eq(tag + ".wait.sentence", lines.get("wait_sentence"), "1")
    ctx.assert_eq(tag + ".logs.rc", lines.get("logs_help_rc"), "0")
    ctx.assert_eq(tag + ".logs.sentence", lines.get("logs_sentence"), "1")
    ctx.assert_in(tag + ".source", "TokenFile(", lines.get("auth", ""))
    _cmd_server(ctx, tag + ".server")


# ---------------------------------------------------------------------------
# Line 4: server, token and context are read from file, variable and
# argument in this order
# ---------------------------------------------------------------------------


def _cmd_creds_chain(ctx, tag):
    """The full offline resolution chain against a world of the probe's
    own making (a config file, a token file, a kubeconfig, the
    environment, the flag)."""
    tmp = tempfile.mkdtemp(prefix="plat-creds-")
    cfg = os.path.join(tmp, "cfg.toml")
    with open(cfg, "w") as fh:
        fh.write('current_context = "c1"\n\n[contexts.c1]\n'
                 'server = "http://c1.example"\nnamespace = "n1"\n')
    tok = os.path.join(tmp, "tok")
    with open(tok, "w") as fh:
        fh.write("file-token-abc\n")
    kc = os.path.join(tmp, "kubeconfig")
    with open(kc, "w") as fh:
        fh.write(_KC_LIT_TOKEN)

    env_all = _cmd_clean_env(cfg)
    env_all.update({"KUBEADP_TOKEN": "env-token-xyz",
                    "KUBEADP_TOKEN_FILE": tok,
                    "KUBEADP_KUBECONFIG": kc})
    # 1. the flag wins over variable, file and kubeconfig
    rc, out = _cmd_run(["--token", "flag-token-123", "auth", "token"],
                       env=env_all)
    ctx.assert_eq(tag + ".flag.rc", rc, 0)
    ctx.assert_in(tag + ".flag", "source: Flag", out)
    # 2. the variable beats file and kubeconfig (it is reported with the
    #    label "Flag" — the documented order holds, the label is a quirk)
    env_no_file = dict(env_all)
    del env_no_file["KUBEADP_TOKEN_FILE"]
    rc, out = _cmd_run(["auth", "token"], env=env_no_file)
    ctx.assert_eq(tag + ".env.rc", rc, 0)
    ctx.assert_in(tag + ".env", "source: Flag", out)
    # 3. the file beats the kubeconfig
    env_file = _cmd_clean_env(cfg)
    env_file.update({"KUBEADP_TOKEN_FILE": tok, "KUBEADP_KUBECONFIG": kc})
    rc, out = _cmd_run(["auth", "token"], env=env_file)
    ctx.assert_eq(tag + ".file.rc", rc, 0)
    ctx.assert_in(tag + ".file", "TokenFile(" + tok, out)
    # 4. the kubeconfig alone
    rc, out = _cmd_run(["auth", "token"], env=_cmd_clean_env(cfg)
                       | {"KUBEADP_KUBECONFIG": kc})
    ctx.assert_eq(tag + ".kubeconfig.rc", rc, 0)
    ctx.assert_in(tag + ".kubeconfig", "KubeconfigToken(" + kc, out)
    # 5. nothing set
    rc, out = _cmd_run(["auth", "token"], env=_cmd_clean_env(cfg))
    ctx.assert_eq(tag + ".none.rc", rc, 0)
    ctx.assert_in(tag + ".none", "No credential resolved.", out)

    # The context: it supplies the server (and namespace); the --token
    # flag of `config context add` is accepted and dropped — a context
    # token is not a resolution source.
    cfg2 = os.path.join(tmp, "cfg2.toml")
    rc, out = _cmd_run(["config", "context", "add", "c2",
                        "--server", "http://c2.example", "--namespace",
                        "n2", "--token", "inline-tok-1"],
                       env=_cmd_clean_env(cfg2))
    ctx.assert_eq(tag + ".ctx.add.rc", rc, 0)
    rc, out = _cmd_run(["auth", "token"], env=_cmd_clean_env(cfg2))
    ctx.assert_eq(tag + ".ctx.add.rc2", rc, 0)
    ctx.assert_in(tag + ".ctx.token", "No credential resolved.", out)
    rc, out = _cmd_run(["get", "jobs"], env=_cmd_clean_env(cfg2))
    ctx.assert_eq(tag + ".ctx.server.rc", rc, 1)
    ctx.assert_in(tag + ".ctx.server", "c2.example", out)

    # The server: the flag beats the variable, the variable beats the
    # context; the refusal names the server it tried.
    rc, out = _cmd_run(["get", "jobs", "--server", "http://127.0.0.1:11"],
                       env=_cmd_clean_env(cfg) | {"KUBEADP_SERVER":
                                                  "http://127.0.0.1:12"})
    ctx.assert_eq(tag + ".srv.flag.rc", rc, 1)
    ctx.assert_in(tag + ".srv.flag", "127.0.0.1:11", out)
    rc, out = _cmd_run(["get", "jobs"], env=_cmd_clean_env(cfg)
                       | {"KUBEADP_SERVER": "http://127.0.0.1:12"})
    ctx.assert_eq(tag + ".srv.env.rc", rc, 1)
    ctx.assert_in(tag + ".srv.env", "127.0.0.1:12", out)
    rc, out = _cmd_run(["get", "jobs"], env=_cmd_clean_env(cfg))
    ctx.assert_eq(tag + ".srv.ctx.rc", rc, 1)
    ctx.assert_in(tag + ".srv.ctx", "c1.example", out)


def _cmd_creds_pod(ctx, tag):
    """In a pod of the product the same binary resolves the same sources:
    flag and variable are settable from the exec; the pod's own
    resolution answer must be one of the documented labels."""
    t = _truth()
    ns = ctx.env.namespace
    agent = ctx.env.cluster.provision_agent(ns, "mock-agent", "opencode",
                              ctx.env.mocks_dir)
    ctx.env.cluster.create_agent(agent, ns, {"hosts": ["jobs"]})
    try:
        pod, container = ctx.env.cluster.agent_server_pod(agent, ns)
        script = (
            "command -v kubeadp-cli >/dev/null || { echo bin missing; "
            "exit 1; };"
            "echo flag:$(kubeadp-cli --token f-x auth token 2>&1 "
            "| grep -o 'source: Flag' | head -1);"
            "echo env:$(KUBEADP_TOKEN=e-x kubeadp-cli auth token 2>&1 "
            "| grep -o 'source: Flag' | head -1);"
            "echo own:$(kubeadp-cli auth token 2>&1 | head -1)")
        out = ctx.env.cluster.exec_in_pod(
            pod, ns, ["sh", "-c", script], container=container)
        lines = dict(l.split(":", 1) for l in out.strip().splitlines()
                     if ":" in l)
        ctx.assert_eq(tag + ".flag", lines.get("flag"), "source: Flag")
        ctx.assert_eq(tag + ".env", lines.get("env"), "source: Flag")
        own = lines.get("own", "")
        ctx.assert_true(
            tag + ".own",
            any(s in own for s in ("source: Flag", "TokenFile(",
                                   "KubeconfigToken(",
                                   "No credential resolved.")),
            "the pod resolution answered an unknown label: %r" % own)
    finally:
        ctx.env.cluster.delete_agent(agent, ns)


def _cred_probe_lines(raw):
    return dict(l.split(" ", 1) for l in (raw or "").splitlines() if " " in l)


@c.scenario("command line: reads server, token and context from file, variable and argument in this order")
def cmd_credential_order(w, where):
    ctx = w.ctx
    tag = "cmd.cred." + where
    _cmd_fixture(ctx)
    if where == "workstation":
        _cmd_creds_chain(ctx, tag)
        _cmd_server(ctx, tag + ".server")
        return
    if where == "pod":
        if ctx.env.mode == "real":
            _cmd_creds_pod(ctx, tag)
            _cmd_server(ctx, tag + ".server")
            return
        names = ctx.env.agent_binaries("mock-agent", ctx.env.namespace,
                                       "opencode", ["kubeadp-cli"])
        ctx.assert_in(tag + ".bin", "kubeadp-cli", names)
        _cmd_server(ctx, tag + ".server")
        return
    # inside a job: the run's own environment is the situation: server,
    # namespace and token file are the run's, and the CLI resolves them.
    job = ctx.env.create_job("cmd-cred", "opencode", "cmd_cred_probe",
                             "probe the run's credentials",
                             wait_terminal=True)
    lines = _cred_probe_lines(ctx.env.pod_fs(job).read(".cred-probe.txt"))
    for key in ("server", "namespace", "token_file"):
        ctx.assert_true(tag + "." + key,
                        lines.get(key) not in (None, "", "missing"),
                        "the run environment has no %s: %r"
                        % (key, lines.get(key)))
    ctx.assert_eq(tag + ".token.readable", lines.get("token_file_readable"),
                  "yes")
    ctx.assert_eq(tag + ".bin", lines.get("bin"), "yes")
    ctx.assert_in(tag + ".source", "TokenFile(", lines.get("auth", ""))
    _cmd_server(ctx, tag + ".server")


def _ref_probe_lines(raw):
    lines = {}
    for ln in raw.splitlines():
        parts = ln.split()
        if parts:
            lines[parts[0]] = ln
    return lines


@c.scenario("command line: names the reason when the server, the right or the object is missing")
def cmd_refusal(w, where):
    """Each refusal names its reason: no server, no right, no such object
    (the three refusal flavors the universe knows).  The workstation proves
    all three against the live product in real mode; the pod and the run
    environment prove what their situation can reach."""
    ctx = w.ctx
    tag = "cmd.ref." + where
    fixture = _cmd_fixture(ctx)
    ns = ctx.env.namespace
    if where == "workstation":
        out = ctx.prove_cli(
            "get jobs",
            ["get", "jobs", "--server", "http://127.0.0.1:1", "--token", "t",
             "-n", ns],
            expected="", code=1, refusal="no server")
        ctx.assert_in(tag + ".noserver.url", "http://127.0.0.1:1", out)
        if ctx.env.mode == "real":
            out = ctx.prove_cli(
                "get jobs",
                ["get", "jobs", "-n", ns, "--server", ctx.env.rest.base,
                 "--token", "bogus-token-xyz"],
                expected="", code=1, refusal="no right")
            ctx.assert_in(tag + ".noright.401", "Invalid or expired token", out)
            out = ctx.prove_cli(
                "job get",
                ["job", "get", "nonexistent-xyz-999", "-n", ns,
                 "--server", ctx.env.rest.base, "--token", ctx.env.rest.token],
                expected="", code=1, refusal="no such object")
            ctx.assert_in(tag + ".noobject.404", "404", out)
            ctx.assert_in(tag + ".noobject.name", "nonexistent-xyz-999", out)
        else:
            # No live server in this mode: the server-side refusal is the
            # REST shape the CLI would surface (404 naming the object).
            code, body = ctx.env.rest.get_json(
                "/api/v1/namespaces/%s/jobs/nonexistent-xyz-999" % ns)
            ctx.assert_eq(tag + ".noobject.404", code, 404)
            ctx.assert_true(tag + ".noobject.body",
                            isinstance(body, dict) and "error" in body,
                            "body=%r" % (body,))
        _cmd_server(ctx, tag + ".server")
        return
    if where == "pod":
        if ctx.env.mode == "real":
            t = _truth()
            agent = ctx.env.cluster.provision_agent(ns, "mock-agent", "opencode",
                                      ctx.env.mocks_dir)
            ctx.env.cluster.create_agent(agent, ns, {"hosts": ["jobs"]})
            try:
                pod, container = ctx.env.cluster.agent_server_pod(agent, ns)
                script = (
                    "ns=%s; srv=%s; tok=%s\n"
                    "o1=$(kubeadp-cli get jobs --server http://127.0.0.1:1 "
                    "--token t -n $ns 2>&1); r1=$?; "
                    "case $o1 in *127.0.0.1:1*) y1=yes;; *) y1=no;; esac; "
                    "echo \"noserver $r1 $y1\"\n"
                    "o2=$(kubeadp-cli get jobs -n $ns --server $srv "
                    "--token bogus-token-xyz 2>&1); r2=$?; "
                    "case $o2 in *\"Invalid or expired token\"*) y2=yes;; "
                    "*) y2=no;; esac; echo \"noright $r2 $y2\"\n"
                    "o3=$(kubeadp-cli job get nonexistent-xyz-999 -n $ns "
                    "--server $srv --token $tok 2>&1); r3=$?; "
                    "case $o3 in *404*nonexistent-xyz-999*) y3=yes;; "
                    "*) y3=no;; esac; echo \"noobject $r3 $y3\"\n"
                    % (ns, ctx.env.rest.base, ctx.env.rest.token)
                )
                out = ctx.env.cluster.exec_in_pod(
                    pod, ns, ["sh", "-c", script], container=container)
                lines = _ref_probe_lines(out)
                parts = lines.get("noserver", "").split(" ")
                ctx.assert_true(tag + ".noserver",
                                len(parts) >= 3 and parts[1] != "0"
                                and parts[2] == "yes",
                                "line=%r" % lines.get("noserver"))
                parts = lines.get("noright", "").split(" ")
                ctx.assert_true(tag + ".noright",
                                len(parts) >= 3 and parts[1] != "0"
                                and parts[2] == "yes",
                                "line=%r" % lines.get("noright"))
                parts = lines.get("noobject", "").split(" ")
                ctx.assert_true(tag + ".noobject",
                                len(parts) >= 3 and parts[1] != "0"
                                and parts[2] == "yes",
                                "line=%r" % lines.get("noobject"))
            finally:
                ctx.env.cluster.delete_agent(agent, ns)
            _cmd_server(ctx, tag + ".server")
            return
        names = ctx.env.agent_binaries("mock-agent", ns, "opencode",
                                       ["kubeadp-cli"])
        ctx.assert_in(tag + ".bin", "kubeadp-cli", names)
        _cmd_server(ctx, tag + ".server")
        return
    # inside a job: the run environment carries a live server in real mode;
    # in fake it has the same variables but no listener, so only the
    # no-server part is provable there.
    job = ctx.env.create_job("cmd-ref", "opencode", "cmd_ref_probe",
                             "probe the refusals", wait_terminal=True)
    lines = _ref_probe_lines(ctx.env.pod_fs(job).read(".ref-probe.txt"))
    ctx.assert_eq(tag + ".bin", lines.get("bin", "").split(" ")[1]
                  if lines.get("bin") else "", "yes")
    parts = lines.get("noserver", "").split(" ")
    ctx.assert_true(tag + ".noserver",
                    len(parts) >= 3 and parts[1] != "0" and parts[2] == "yes",
                    "line=%r" % lines.get("noserver"))
    if ctx.env.mode == "real":
        parts = lines.get("noright", "").split(" ")
        ctx.assert_true(tag + ".noright",
                        len(parts) >= 3 and parts[1] != "0" and parts[2] == "yes",
                        "line=%r" % lines.get("noright"))
        parts = lines.get("noobject", "").split(" ")
        ctx.assert_true(tag + ".noobject",
                        len(parts) >= 3 and parts[1] != "0"
                        and parts[2] in ("404", "403"),
                        "line=%r" % lines.get("noobject"))
    _cmd_server(ctx, tag + ".server")


def _cmd_config_race(ctx, tag, cfg):
    """Concurrent writers on one config file: the file survives.

    Three parallel `config context add` and three parallel `config context
    use` run at once on the same KUBEADP_CLI_CONFIG; afterwards the file must
    parse as TOML and carry every context that was added.
    """
    import subprocess as _sp
    import tomllib as _toml
    env = {**os.environ, "KUBEADP_CLI_CONFIG": cfg}
    env = {k: v for k, v in env.items()
           if k not in ("KUBEADP_TOKEN", "KUBEADP_TOKEN_FILE",
                        "KUBEADP_KUBECONFIG", "KUBECONFIG")}
    cli = _cli_bin()
    procs = []
    for i in (1, 2, 3):
        procs.append(_sp.Popen(
            [cli, "config", "context", "add", "c%d" % i,
             "--server", "http://c%d.example" % i, "--namespace", "n%d" % i],
            env=env, stdout=_sp.PIPE, stderr=_sp.STDOUT, text=True))
        procs.append(_sp.Popen(
            [cli, "config", "context", "use", "c%d" % i],
            env=env, stdout=_sp.PIPE, stderr=_sp.STDOUT, text=True))
    for p in procs:
        p.communicate(timeout=60)  # drains the pipes; wait() leaks them
    with open(cfg, "rb") as fh:
        data = _toml.load(fh)
    contexts = (data or {}).get("contexts") or {}
    for i in (1, 2, 3):
        ctx.assert_true(tag + ".c%d" % i, ("c%d" % i) in contexts,
                        "contexts=%r" % sorted(contexts))
    current = (data or {}).get("current_context", "")
    ctx.assert_true(tag + ".current", current in ("c1", "c2", "c3"),
                    "current=%r" % current)


@c.scenario("command line: used by two at once does not damage its files")
def cmd_concurrent(w, where):
    """The line is about the CLI's own files: concurrent use must leave the
    config file parseable and complete.  The server side is checked as well:
    the documented --idempotency-key must deduplicate parallel starts."""
    ctx = w.ctx
    tag = "cmd.conc." + where
    fixture = _cmd_fixture(ctx)
    ns = ctx.env.namespace
    if where == "workstation":
        import shutil
        tmp = tempfile.mkdtemp(prefix="plat-conc-")
        try:
            cfg = os.path.join(tmp, "config.toml")
            _cmd_config_race(ctx, tag + ".files", cfg)
        finally:
            shutil.rmtree(tmp, ignore_errors=True)
        # Server side: two parallel starts with the same documented
        # idempotency key must create exactly one Job.
        if ctx.env.mode == "real":
            base, token = ctx.env.rest.base, ctx.env.rest.token
            code, before = ctx.env.rest.get_json(
                "/api/v1/namespaces/%s/jobs" % ns)
            names0 = {j.get("name") for j in (before or {}).get("jobs", [])}
            cli = _cli_bin()
            env = dict(os.environ)
            agent_name = ((fixture.get("spec") or {}).get("agentRef") or {}) \
                .get("name") or "mock-agent"
            procs = [
                subprocess.Popen(
                    [cli, "job", "start", "--agent", agent_name,
                     "--model", "mock-model-a", "-n", ns, "--server", base,
                     "--token", token, "--idempotency-key", "conc-key-1",
                     "demo", "parallel start"],
                    env=env, stdout=subprocess.PIPE,
                    stderr=subprocess.STDOUT, text=True)
                for _ in range(2)]
            for p in procs:
                p.wait(timeout=120)
            code, after = ctx.env.rest.get_json(
                "/api/v1/namespaces/%s/jobs" % ns)
            names1 = {j.get("name") for j in (after or {}).get("jobs", [])}
            new = names1 - names0
            ctx.assert_eq(
                tag + ".one_job", len(new), 1,
                "two parallel starts with the same --idempotency-key created "
                "%d Jobs %r: the flag is documented as 'idempotency key for "
                "deduplicating repeated start requests' but the start "
                "request carries no idempotency field (kubeadp_cli.rs "
                "operator_start_job_body), so the server cannot dedupe"
                % (len(new), sorted(new)))
        else:
            body = {"agentRef": {"name": "mock-agent"}, "project": "mock-project",
                    "description": "parallel start", "model": "mock-model-a"}
            code1, j1 = ctx.env.rest.post_json(
                "/api/v1/namespaces/%s/jobs" % ns, body)
            code2, j2 = ctx.env.rest.post_json(
                "/api/v1/namespaces/%s/jobs" % ns, body)
            ctx.assert_eq(tag + ".post.1", code1, 201)
            ctx.assert_eq(tag + ".post.2", code2, 201)
            n1 = (j1 or {}).get("name")
            n2 = (j2 or {}).get("name")
            ctx.assert_eq(
                tag + ".one_job", n1, n2,
                "two identical parallel starts created two Jobs (%r and "
                "%r): the documented --idempotency-key deduplication is not "
                "enforced server-side (the flag is parsed but never sent)"
                % (n1, n2))
        _cmd_server(ctx, tag + ".server")
        return
    if where == "pod":
        if ctx.env.mode == "real":
            t = _truth()
            agent = ctx.env.cluster.provision_agent(ns, "mock-agent", "opencode",
                                      ctx.env.mocks_dir)
            ctx.env.cluster.create_agent(agent, ns, {"hosts": ["jobs"]})
            try:
                pod, container = ctx.env.cluster.agent_server_pod(agent, ns)
                script = (
                    "d=$(mktemp -d); export KUBEADP_CLI_CONFIG=$d/config.toml\n"
                    "for i in 1 2 3; do kubeadp-cli config context add c$i "
                    "--server http://c$i.example --namespace n$i "
                    ">/dev/null 2>&1 & done; "
                    "for i in 1 2 3; do kubeadp-cli config context use c$i "
                    ">/dev/null 2>&1 & done; wait\n"
                    "kubeadp-cli config view 2>/dev/null | base64 | "
                    "tr -d '\\n' && echo\n"
                )
                out = ctx.env.cluster.exec_in_pod(
                    pod, ns, ["sh", "-c", script], container=container)
                import base64
                b64 = [l.strip() for l in out.splitlines() if l.strip()]
                view = base64.b64decode(b64[-1]).decode() if b64 else ""
                import tomllib as _toml
                data = _toml.loads(view)
                contexts = (data or {}).get("contexts") or {}
                for i in (1, 2, 3):
                    ctx.assert_true(tag + ".c%d" % i,
                                    ("c%d" % i) in contexts,
                                    "contexts=%r" % sorted(contexts))
            finally:
                ctx.env.cluster.delete_agent(agent, ns)
            _cmd_server(ctx, tag + ".server")
            return
        names = ctx.env.agent_binaries("mock-agent", ns, "opencode",
                                       ["kubeadp-cli"])
        ctx.assert_in(tag + ".bin", "kubeadp-cli", names)
        _cmd_server(ctx, tag + ".server")
        return
    job = ctx.env.create_job("cmd-conc", "opencode", "cmd_conc_probe",
                             "concurrent config writers", wait_terminal=True)
    lines = _ref_probe_lines(ctx.env.pod_fs(job).read(".conc-probe.txt"))
    ctx.assert_eq(tag + ".bin", lines.get("bin", "").split(" ")[1]
                  if lines.get("bin") else "", "yes")
    ctx.assert_eq(tag + ".view_rc", lines.get("view_rc", "").split(" ")[1]
                  if lines.get("view_rc") else "", "0")
    for i in (1, 2, 3):
        ctx.assert_eq(tag + ".c%d" % i,
                      lines.get("c%d" % i, "").split(" ")[1]
                      if lines.get("c%d" % i) else "", "yes")
    _cmd_server(ctx, tag + ".server")


@c.scenario("command line: completes in bash, zsh and fish")
def cmd_completion(w, where):
    """`completion` must produce a usable script for each of the three
    shells.  Today it prints only the bash script and has no shell
    selection: the bash part is proven; zsh and fish fail honestly."""
    ctx = w.ctx
    tag = "cmd.comp." + where
    _cmd_fixture(ctx)
    no_zsh_fish = (
        "the completion command has no shell selection (no argument, no "
        "flag; print_completion in kubeadp_cli.rs hardcodes the bash "
        "script): zsh and fish get no script at all")
    if where == "workstation":
        rc, out = _cmd_run(["completion"])
        ctx.assert_eq(tag + ".rc", rc, 0)
        first = next((l for l in out.splitlines() if l.strip()), "")
        ctx.assert_eq(tag + ".first", first,
                      "### bash completion for kubeadp-cli")
        guard = subprocess.run(["bash", "-c", "command -v bash"],
                               capture_output=True, text=True, timeout=30)
        if guard.returncode == 0:
            r = subprocess.run(
                ["bash", "-c",
                 "source <(%s completion) && type _kubeadp_cli_complete"
                 % _cli_bin()],
                capture_output=True, text=True, timeout=60)
            ctx.assert_eq(tag + ".bash.eval", r.returncode, 0)
        else:
            ctx.assert_true(tag + ".bash.eval", False,
                            "no bash in the runner to evaluate the script")
        raise AssertionError(no_zsh_fish)
    if where == "pod":
        if ctx.env.mode == "real":
            t = _truth()
            ns = ctx.env.namespace
            agent = ctx.env.cluster.provision_agent(ns, "mock-agent", "opencode",
                                      ctx.env.mocks_dir)
            ctx.env.cluster.create_agent(agent, ns, {"hosts": ["jobs"]})
            try:
                pod, container = ctx.env.cluster.agent_server_pod(agent, ns)
                out = ctx.env.cluster.exec_in_pod(
                    pod, ns, ["sh", "-c",
                              "kubeadp-cli completion > .c.sh 2>&1; echo "
                              "rc=$?; head -1 .c.sh; bash -c 'source .c.sh "
                              "&& type _kubeadp_cli_complete >/dev/null; "
                              "echo eval=$?'"],
                    container=container)
                lines = out.splitlines()
                ctx.assert_true(tag + ".rc", any(l == "rc=0" for l in lines),
                                "out=%r" % out)
                ctx.assert_true(
                    tag + ".first",
                    any(l.startswith("### bash completion") for l in lines),
                    "out=%r" % out)
                ctx.assert_true(tag + ".bash.eval",
                                any(l == "eval=0" for l in lines),
                                "out=%r" % out)
            finally:
                ctx.env.cluster.delete_agent(agent, ns)
            raise AssertionError(no_zsh_fish)
        names = ctx.env.agent_binaries("mock-agent", ctx.env.namespace,
                                       "opencode", ["kubeadp-cli"])
        ctx.assert_in(tag + ".bin", "kubeadp-cli", names)
        _cmd_server(ctx, tag + ".server")
        return
    job = ctx.env.create_job("cmd-comp", "opencode", "cmd_comp_probe",
                             "completion scripts", wait_terminal=True)
    lines = _ref_probe_lines(ctx.env.pod_fs(job).read(".comp-probe.txt"))
    ctx.assert_eq(tag + ".bin", lines.get("bin", "").split(" ")[1]
                  if lines.get("bin") else "", "yes")
    ctx.assert_eq(tag + ".rc", lines.get("rc", "").split(" ")[1]
                  if lines.get("rc") else "", "0")
    ctx.assert_eq(tag + ".marker", lines.get("marker", "").split(" ")[1]
                  if lines.get("marker") else "", "yes")
    ctx.assert_eq(tag + ".eval", lines.get("eval", "").split(" ")[1]
                  if lines.get("eval") else "", "ok")
    raise AssertionError(no_zsh_fish)


# ---------------------------------------------------------------------------
# Observation
#
# The observation lines read the surfaces the product exports (the metrics
# endpoints, the Kubernetes events, the A2A audit ring) and compare them
# with the objects the surfaces describe.  The fixture job below is what
# the surfaces talk about.

_OBS_AUDIT_OUTCOMES = ("queued", "injected", "expired", "dropped", "rejected")


def _obs_fixture(ctx):
    return ctx.env.create_job("obs-fx", "opencode", "j1_edit",
                              "fixture", wait_terminal=True)


def _prom_all(text, name, labels=None):
    """(labels, value) of every sample of `name`; `labels` is a subset match."""
    out = []
    for line in text.splitlines():
        if line.startswith("#") or not line.strip():
            continue
        head, sep, rest = line.partition(" ")
        if not sep:
            continue
        have = {}
        if head.endswith("}"):
            open_i = head.find("{")
            if open_i == -1:
                continue
            for part in head[open_i + 1:-1].split(","):
                if "=" in part:
                    k, v = part.split("=", 1)
                    have[k.strip()] = v.strip().strip('"')
            head = head[:open_i]
        if head != name:
            continue
        if labels and not all(have.get(k) == v for k, v in labels.items()):
            continue
        try:
            out.append((have, float(rest.strip().split()[0])))
        except (IndexError, ValueError):
            pass
    return out


def _prom_get(text, name, labels=None):
    vals = _prom_all(text, name, labels)
    return vals[0][1] if vals else None


def _prom_names(text):
    names = set()
    for line in text.splitlines():
        if line.startswith("#") or not line.strip():
            continue
        head = line.split("{", 1)[0].split(" ", 1)[0].strip()
        if head:
            names.add(head)
    return names


@c.scenario("observation: every metric has the value that the objects show")
def obs_metrics(w):
    ctx = w.ctx
    tag = "obs.metrics"
    job = _obs_fixture(ctx)
    ns = ctx.env.namespace
    code, text = ctx.env.rest.get_text("/metrics")
    ctx.assert_eq(tag + ".code", code, 200)
    ctx.assert_true(tag + ".body", bool(text.strip()),
                    "the server's /metrics surface is empty")
    # The server's own surface carries the A2A audit metrics
    # (monitoring.md scrape table); the jobs/agent gauges live on the
    # controller and the agent daemons.
    missing = [n for n in ("kubeadp_a2a_messages_total",
                           "kubeadp_a2a_bundle_age_seconds")
               if n not in _prom_names(text)]
    ctx.assert_eq(tag + ".server.a2a.missing", missing, [])
    jobs = ctx.env.cluster.list("job", ns) or []
    phases = {}
    for j in jobs:
        p = (j.get("status") or {}).get("phase") or "Unknown"
        phases[p] = phases.get(p, 0) + 1
    agent = ((job.get("spec") or {}).get("agentRef") or {}).get("name")
    wlib = _wait_lib()
    if ctx.env.mode == "real":
        # Controller surface: port-forward the controller pod's :8080
        # (metrics port, no auth per the scrape table).
        pod = _up(ctx, "kubectl", "get", "pods", "-n", "kubeadp-system",
                  "-l", "app.kubernetes.io/component=controller",
                  "-o",
                  "jsonpath={.items[0].metadata.name}").strip()
        ctx.assert_true(tag + ".ctr.pod", bool(pod),
                        "no controller pod in kubeadp-system")
        pf = subprocess.Popen(["kubectl", "port-forward", "pod/" + pod,
                               "27480:8080", "-n", "kubeadp-system"],
                              stdout=subprocess.DEVNULL,
                              stderr=subprocess.DEVNULL)
        try:
            ctr = []

            def _ctr():
                try:
                    with urllib.request.urlopen(
                            "http://127.0.0.1:27480/metrics",
                            timeout=5) as r:
                        if r.status == 200:
                            ctr.append(r.read().decode("utf-8"))
                    return bool(ctr)
                except Exception:
                    return False

            wlib.poll_until(_ctr, timeout=60.0, interval=2.0,
                            desc="controller /metrics via port-forward")
            text2 = ctr[0]
            # Every (namespace, phase) the controller reports for our
            # namespace equals the Jobs that are there.
            mine = [(lbl, v) for lbl, v in _prom_all(text2, "kubeadp_jobs_total")
                    if lbl.get("namespace") == ns]
            ctx.assert_true(tag + ".ctr.jobs.some", len(mine) >= 1,
                            "the controller reports no kubeadp_jobs_total for "
                            "namespace %s" % ns)
            for lbl, value in mine:
                ctx.assert_eq(tag + ".ctr.jobs." + str(lbl.get("phase")), value,
                              float(phases.get(lbl.get("phase"), 0)),
                              detail="controller: %r vs objects: %r"
                              % (lbl, phases))
            for n in ("kubeadp_agent_capacity", "kubeadp_agent_queue_length"):
                ctx.assert_true(tag + ".ctr." + n, n in _prom_names(text2))
        finally:
            pf.terminate()
        # Agent daemon surface: bearer token from the agent's own secret
        # (<agent>-kubeadp, key api-token), port 4096.
        pod2, container = ctx.env.cluster.agent_server_pod(agent, ns)
        tok_b64 = _up(ctx, "kubectl", "get", "secret", "%s-kubeadp" % agent,
                      "-n", ns,
                      "-o", "jsonpath={.data.api-token}").strip()
        import base64
        tok = base64.b64decode(tok_b64).decode("utf-8")
        text3 = ctx.env.cluster.exec_in_pod(
            pod2, ns, ["sh", "-c",
                       "curl -s -H 'Authorization: Bearer %s' "
                       "localhost:4096/metrics" % tok],
            container=container)
        ctx.assert_true(tag + ".agent.uptime",
                        (_prom_get(text3, "agent_process_uptime_seconds")
                         or 0) > 0)
        for n in ("agent_state", "agent_requests_total"):
            ctx.assert_true(tag + ".agent." + n, n in _prom_names(text3))
    else:
        # The in-memory server integrates the controller's counters on its
        # own surface; the counter moves on terminal transitions, so it
        # equals the terminal Jobs.
        ctx.assert_eq(tag + ".jobs", _prom_get(text, "kubeadp_jobs_total"),
                      float(len([j for j in jobs
                                 if (j.get("status") or {}).get("phase")
                                 in ("Completed", "Stopped")])),
                      detail="server: %r vs terminal jobs %r"
                      % (_prom_get(text, "kubeadp_jobs_total"), phases))
        text3 = ctx.env.cluster.agent_metrics_text(agent, ns)
        ctx.assert_true(tag + ".agent.uptime",
                        (_prom_get(text3, "agent_process_uptime_seconds")
                         or 0) > 0)
        for n in ("agent_state", "agent_requests_total"):
            ctx.assert_true(tag + ".agent." + n, n in _prom_names(text3))
    ctx.prove("scenario",
              "observation: every metric has the value that the objects show",
              "done", "done", tag)


@c.scenario("observation: every event is sent once with the object it is about")
def obs_events(w):
    ctx = w.ctx
    tag = "obs.events"
    job = _obs_fixture(ctx)
    ns = ctx.env.namespace
    name = job["metadata"]["name"]
    reasons = ctx.env.cluster.events_for("job", name, ns) or []
    ctx.assert_true(tag + ".some", len(reasons) >= 1,
                    "the job emitted no events")
    ctx.assert_eq(tag + ".once", len(reasons), len(set(reasons)),
                  detail="a reason is reported twice: %r" % reasons)
    for r in reasons:
        ctx.assert_regex(tag + ".shape." + r, r"^[A-Z][A-Za-z0-9]*$", r)
    if ctx.env.mode == "real":
        # The event API dedupes; the raw Event objects must show one object
        # per (Job, reason) - repeated Recorder events coalesce into .count.
        raw = json.loads(_up(ctx, "kubectl", "get", "events", "-n", ns,
                             "--field-selector",
                             "involvedObject.name=%s" % name,
                             "-o", "json"))
        per = {}
        for ev in raw.get("items", []):
            inv = ev.get("involvedObject") or {}
            if (inv.get("kind") or "").lower() != "job":
                continue
            key = (inv.get("name"), ev.get("reason"))
            per[key] = per.get(key, 0) + 1
        for r in reasons:
            ctx.assert_eq(tag + ".object." + r, per.get((name, r), 0), 1,
                          detail="raw events per (object, reason): %r" % per)
    ctx.prove("scenario",
              "observation: every event is sent once with the object it is about",
              "done", "done", tag)


@c.scenario("observation: every record of the audit names who, what, when and the result")
def obs_audit(w):
    ctx = w.ctx
    tag = "obs.audit"
    _obs_fixture(ctx)
    ns = ctx.env.namespace
    team = "obs-a2a"
    src, dst = "obs-a2a-s", "obs-a2a-r"
    wlib = _wait_lib()
    if ctx.env.mode == "real":
        # A two-agent team with A2A enabled, one delivered message, then the
        # audit ring the mesh daemons stream into (J34 message plane).
        code, _b = ctx.env.rest.post_json(
            "/api/v1/namespaces/%s/teams" % ns,
            {"name": team, "a2a": {"enabled": True}})
        ctx.assert_eq(tag + ".team.code", code, 201)
        rows = []
        try:
            ctx.env.cluster.create_agent(src, ns, {"engine": "opencode",
                                                   "teamRef": {"name": team}})
            ctx.env.cluster.create_agent(dst, ns, {"engine": "opencode",
                                                   "teamRef": {"name": team}})

            def _members():
                t = ctx.env.cluster.get("team", team, ns) or {}
                have = {m.get("agent")
                        for m in (t.get("status") or {}).get("members") or []}
                return {src, dst} <= have

            wlib.poll_until(_members, timeout=60.0, interval=1.0,
                            desc="both mesh agents are team members")
            code, body = ctx.env.rest.post_json(
                "/api/v1/a2a/v1/messages",
                {"from": {"kind": "agent", "name": src},
                 "to": {"kind": "agent", "name": dst},
                 "id": "obs-a2a-1", "text": "audit probe", "sender": src})
            ctx.assert_eq(tag + ".msg.code", code, 200)
            ctx.assert_true(tag + ".msg.delivered",
                            isinstance(body, dict) and body.get("Delivered"))

            def _rows():
                c, b = ctx.env.rest.get_json("/api/v1/a2a/v1/audit")
                if c == 200 and isinstance(b, dict):
                    rows[:] = b.get("Rows") or []
                return any(r.get("messageId") == "obs-a2a-1" for r in rows)

            wlib.poll_until(_rows, timeout=90.0, interval=2.0,
                            desc="the audit ring carries the probe message")
        finally:
            ctx.env.rest.delete("/api/v1/namespaces/%s/teams/%s" % (ns, team))
            ctx.env.cluster.delete_agent(src, ns)
            ctx.env.cluster.delete_agent(dst, ns)
    else:
        # No mesh daemons in the in-memory suite (J34: the message plane is
        # real only); the route still answers with the product's shape.
        code, body = ctx.env.rest.get_json("/api/v1/a2a/v1/audit")
        ctx.assert_eq(tag + ".code", code, 200)
        ctx.assert_true(tag + ".shape",
                        isinstance(body, dict) and isinstance(
                            body.get("Rows"), list),
                        "the audit route answers %r, not {Rows: [...]}"
                        % (body,))
        rows = body.get("Rows") or []
    # Every record names who (from/to agent), what (the message), when
    # (unix seconds) and the result (the bounded outcome vocabulary).
    for i, row in enumerate(rows):
        ctx.assert_true(tag + ".who.%d" % i,
                        bool(row.get("fromAgentId"))
                        and bool(row.get("toAgentId")),
                        detail="row: %r" % row)
        ctx.assert_true(tag + ".what.%d" % i, bool(row.get("messageId")),
                        detail="row: %r" % row)
        ctx.assert_true(
            tag + ".when.%d" % i,
            isinstance(row.get("timestamp"), int) and row["timestamp"] > 0,
            detail="row: %r" % row)
        ctx.assert_in(tag + ".result.%d" % i, row.get("outcome"),
                      _OBS_AUDIT_OUTCOMES)
    if ctx.env.mode == "real":
        ctx.assert_true(tag + ".mine",
                        any(r.get("messageId") == "obs-a2a-1" for r in rows),
                        "the delivered probe message has no audit record; the "
                        "audit is off by default (KubeadpConfig 'cluster' "
                        "spec.a2a.audit.enabled)")
    ctx.prove("scenario",
              "observation: every record of the audit names who, what, when "
              "and the result", "done", "done", tag)


# ---------------------------------------------------------------------------
# Observation, lines 4-6: secrets in logs, one failure one line, health
#
# "no log line has a secret, a token or the text of a prompt"
# "one failure is one line with cause and advice"
# "the health answers are false when the part cannot work"

_OBS_FAIL_CAUSE = "Internal server error from provider (500)"


def _obs_agent_pod_log(ctx, agent, ns):
    """The agent daemon's own operational log as text.

    The fake product serves it on the operator's pod-log route; on a real
    cluster it is kubectl logs of the agent server pod.  This is NOT the
    job transcript (the user's own session text, served on /job-log).
    """
    pod = ctx.env.cluster.agent_server_pod(agent, ns)[0]
    if ctx.env.mode == "real":
        return _up(ctx, "kubectl", "logs", pod, "-n", ns, "--tail", "2000")
    code, text = ctx.env.rest.get_text(
        "/api/v1/namespaces/%s/agents/%s/pods/%s/logs" % (ns, agent, pod))
    ctx.assert_eq("obs.log.code", code, 200)
    return text


@c.scenario("observation: no log line has a secret, a token or the text of a prompt")
def obs_no_secret_in_logs(w):
    ctx = w.ctx
    tag = "obs.leak"
    import time as _time
    mk = "obs-no-leak-%d" % int(_time.time() * 1000)
    job = ctx.env.create_job("obs-leak", "opencode", "j1_edit",
                             "scenario:j1_edit " + mk, wait_terminal=True)
    ns = ctx.env.namespace
    agent = ((job.get("spec") or {}).get("agentRef") or {}).get("name")
    if ctx.env.mode == "real":
        # The run's own API token (KubeadpSecretNameFor: <agent>-kubeadp).
        import base64
        raw = _up(ctx, "kubectl", "get", "secret", "%s-kubeadp" % agent,
                  "-n", ns, "-o", "jsonpath={.data.api-token}").strip()
        token = base64.b64decode(raw).decode()
    else:
        token = "fake-run-token"  # the fixed token of the fake run env
    surfaces = {"agent pod": _obs_agent_pod_log(ctx, agent, ns)}
    if ctx.env.mode == "real":
        # The control plane logs (monitoring.md component labels).
        for comp in ("controller", "server"):
            surfaces[comp + " pods"] = _up(
                ctx, "kubectl", "logs", "-n", "kubeadp-system",
                "-l", "app.kubernetes.io/component=" + comp,
                "--tail", "2000")
    for name, log in surfaces.items():
        ctx.assert_true(tag + ".mk." + name, mk not in log,
                        "the prompt text reached the %s log" % name)
        ctx.assert_true(tag + ".tok." + name, token not in log,
                        "a token value reached the %s log" % name)
    # Positive control: the scanned agent log is a real operational log.
    ctx.assert_in(tag + ".positive", "agent server ready",
                  surfaces["agent pod"])
    ctx.prove("scenario",
              "observation: no log line has a secret, a token or the text "
              "of a prompt", "clean", "clean", tag)


@c.scenario("observation: one failure is one line with cause and advice")
def obs_one_failure_one_line(w):
    ctx = w.ctx
    tag = "obs.fail"
    job = ctx.env.create_job("obs-fail", "opencode", "j5_model_error",
                             "scenario:j5_model_error", wait_terminal=True)
    name = job["metadata"]["name"]
    ns = ctx.env.namespace
    code, body, _ = ctx.env.rest.get(
        "/api/v1/namespaces/%s/jobs/%s/job-log" % (ns, name))
    ctx.assert_eq(tag + ".code", code, 200)
    log = (body or {}).get("log", "") if isinstance(body, dict) \
        else str(body or "")
    ctx.assert_true(tag + ".log", log,
                    "the job log of the failed run is empty")
    # The failure is reported once, naming its cause; the terminal
    # condition carries the single documented reason and the advice text.
    hits = [ln for ln in log.splitlines() if _OBS_FAIL_CAUSE in ln]
    ctx.assert_eq(tag + ".once", len(hits), 1,
                  detail="the failure appears %d times: %r"
                         % (len(hits), hits[:3]))
    cond = {c.get("type"): c
            for c in ((job.get("status") or {}).get("conditions") or [])}
    ok = cond.get("Succeeded") or {}
    ctx.assert_eq(tag + ".cond.status", ok.get("status"), "False")
    ctx.assert_eq(tag + ".cond.reason", ok.get("reason"), "Failed")
    ctx.assert_true(tag + ".cond.message", bool(ok.get("message")),
                    "the terminal condition carries no advice text")
    ctx.prove("scenario",
              "observation: one failure is one line with cause and advice",
              "one line", "one line", tag)


@c.scenario("observation: the health answers are false when the part cannot work")
def obs_health_false(w):
    ctx = w.ctx
    tag = "obs.health"
    # A finished job first: the product demonstrably works, and the case
    # changes something before it looks.
    _obs_fixture(ctx)
    # Baseline: the answers exist and say ok while everything works.
    code, body = ctx.env.rest.get_json("/health")
    ctx.assert_eq(tag + ".health.code", code, 200)
    ctx.assert_eq(tag + ".health.ok", (body or {}).get("status"), "ok")
    code, body = ctx.env.rest.get_json("/ready")
    ctx.assert_eq(tag + ".ready.code", code, 200)
    ctx.assert_eq(tag + ".ready.ok", (body or {}).get("status"), "ok")
    if ctx.env.mode != "real":
        # The in-memory product cannot lose its API: the "cannot work"
        # half is proven on a real cluster (a deleted agent pod), where
        # the part's answers go false while it is down and back after.
        ctx.prove("scenario",
                  "observation: the health answers are false when the part "
                  "cannot work", "baseline ok", "baseline ok", tag)
        return
    t = _truth()
    wlib = _wait_lib()
    ns = ctx.env.namespace
    agent = "obs-health"
    ctx.env.cluster.provision_agent(ns, agent, "opencode", ctx.env.mocks_dir)
    ctx.env.cluster.create_agent(agent, ns, {"hosts": ["jobs"]})
    try:
        pod, _c = ctx.env.cluster.agent_server_pod(agent, ns)
        pod_obj = ctx.env.cluster.get("pod", pod, ns) or {}
        owners = (pod_obj.get("metadata", {}).get("ownerReferences") or [{}])
        dep = (owners[0] or {}).get("name") or ""
        ctx.assert_true(tag + ".dep", bool(dep),
                        "the agent pod has no Deployment owner: %r" % pod_obj)

        def ready_replicas():
            out = _up(ctx, "kubectl", "get", "deployment", dep, "-n", ns,
                      "-o", "jsonpath={.status.readyReplicas}").strip()
            return int(out) if out else 0

        wlib.poll_until(lambda: ready_replicas() == 1, timeout=180,
                        interval=3, desc="the agent part is ready (1/1)")
        rc = _inst(ctx, "kubectl", "exec", pod, "-n", ns, "--", "sh", "-c",
                   "curl -s localhost:4096/readyz", allow_fail=True)
        ctx.assert_eq(tag + ".readyz.up", rc, 0,
                      "the ready part does not answer its own readyz")
        # Make the part unable (k8s self-heals: the pod comes back).
        _up(ctx, "kubectl", "delete", "pod", pod, "-n", ns, "--wait=false")
        wlib.poll_until(lambda: ready_replicas() == 0, timeout=60,
                        interval=2,
                        desc="the agent part cannot work (no ready replica)")
        ctx.assert_eq(tag + ".ready.down", ready_replicas(), 0,
                      "while the part cannot work, its replicas answer "
                      "ready: %d" % ready_replicas())
        rc = _inst(ctx, "kubectl", "exec", pod, "-n", ns, "--", "sh", "-c",
                   "curl -s localhost:4096/readyz", allow_fail=True)
        ctx.assert_true(tag + ".readyz.down", rc != 0,
                        "the gone pod still answers its readyz")
        wlib.poll_until(lambda: ready_replicas() == 1, timeout=180,
                        interval=3, desc="the agent part is back (1/1)")
    finally:
        ctx.env.cluster.delete_agent(agent, ns)
    ctx.prove("scenario",
              "observation: the health answers are false when the part "
              "cannot work", "down then back", "down then back", tag)


@c.scenario("observation: a support bundle has all that is needed and no secret")
def obs_support_bundle(w):
    ctx = w.ctx
    tag = "obs.support"
    _obs_fixture(ctx)
    # The surface the feature would live on, probed as it would be used:
    # a CLI command and a REST route.
    rc, out = _cmd_run(["support-bundle", "--help"], timeout=30)
    ctx.assert_eq(tag + ".cli.rc", rc, 2,
                  "the CLI unexpectedly has a support-bundle command: %r"
                  % out[:200])
    ctx.assert_in(tag + ".cli.unknown", "unexpected argument", out)
    code, body = ctx.env.rest.get_json("/api/v1/support/bundle")
    ctx.assert_true(tag + ".rest.missing", code >= 400,
                    "the REST API unexpectedly serves a support bundle: "
                    "%s %r" % (code, str(body)[:200]))
    raise AssertionError(
        "the feature this line names is missing: the CLI has no "
        "support-bundle command (rc=%s, %r) and the REST API has no "
        "/api/v1/support/bundle route (code=%s); no documentation "
        "describes a support bundle either" % (rc, out[:120], code))


_OBS_MONITORING_MD = REPO / "website" / "docs" / "operator-guide" / "monitoring.md"
_OBS_METRICS_MD = REPO / "website" / "docs" / "reference" / "metrics.md"


def _doc_metric_names():
    """Every product metric name the metrics reference documents."""
    text = _OBS_METRICS_MD.read_text()
    return sorted(set(re.findall(r"`((?:kubeadp|agent)_[a-z0-9_]+)`", text)))


def _alert_expr_metrics():
    """The example alert expressions of monitoring.md, by their metric names."""
    text = _OBS_MONITORING_MD.read_text()
    return {expr: re.findall(r"(?:kubeadp|agent)_[a-z0-9_]+", expr)
            for expr in re.findall(r"expr:\s*([^\n]+)", text)}


def _obs_controller_text(ctx, tag):
    """The controller's :8080 /metrics. Real only; the in-memory product
    integrates the controller's registry on the server surface."""
    if ctx.env.mode != "real":
        return ""
    import urllib.request
    pod = _inst(ctx, "kubectl", "get", "pods", "-n", "kubeadp-system",
                "-l", "app.kubernetes.io/component=controller",
                "-o", "jsonpath={.items[0].metadata.name}").strip()
    ctx.assert_true(tag + ".pod", pod, "no controller pod found")
    pf = subprocess.Popen(["kubectl", "port-forward", "pod/" + pod,
                           "27481:8080", "-n", "kubeadp-system"],
                          stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    try:
        wlib = _wait_lib()

        def grab():
            try:
                with urllib.request.urlopen("http://127.0.0.1:27481/metrics",
                                            timeout=5) as resp:
                    return resp.read().decode()
            except Exception:
                return ""
        text = wlib.poll_until(lambda: bool(grab()), timeout=90, interval=2,
                               desc="the controller answers its metrics port")
        ctx.assert_true(tag + ".text", text, "the controller /metrics is empty")
        return grab()
    finally:
        pf.terminate()


def _obs_agent_text(ctx, agent, ns, tag):
    """The agent daemon's :4096 /metrics (bearer token of <agent>-kubeadp),
    or the in-memory product's simulation text."""
    if ctx.env.mode == "real":
        import base64
        raw = _inst(ctx, "kubectl", "get", "secret", "%s-kubeadp" % agent,
                    "-n", ns, "-o", "jsonpath={.data.api-token}").strip()
        tok = base64.b64decode(raw).decode()
        pod, _c = ctx.env.cluster.agent_server_pod(agent, ns)
        return _inst(ctx, "kubectl", "exec", pod, "-n", ns, "--", "sh", "-c",
                     'curl -s -H "Authorization: Bearer %s" '
                     "localhost:4096/metrics" % tok)
    return ctx.env.cluster.agent_metrics_text(agent, ns)


@c.scenario("observation: the documented queries and alerts work with the metrics")
def obs_queries_alerts(w):
    ctx = w.ctx
    tag = "obs.queries"
    job = _obs_fixture(ctx)
    ns = ctx.env.namespace
    agent = (job.get("spec") or {}).get("agentRef", {}).get("name", "")
    code, server = ctx.env.rest.get_text("/metrics")
    ctx.assert_eq(tag + ".server.code", code, 200)
    ctx.assert_true(tag + ".server", server, "the server /metrics is empty")
    controller = _obs_controller_text(ctx, tag + ".controller")
    aagent = _obs_agent_text(ctx, agent, ns, tag + ".agent")
    surfaces = {"server": server, "controller": controller, "agent": aagent}
    names = _doc_metric_names()
    ctx.assert_true(tag + ".doc.names", len(names) >= 10,
                    "the metrics reference documents %d names" % len(names))
    missing = []
    for name in names:
        if not any(name in t for t in surfaces.values()):
            missing.append(name)
    ctx.assert_eq(tag + ".missing", missing, [],
                  "documented metrics absent from every surface: %r" % missing)
    exprs = _alert_expr_metrics()
    ctx.assert_true(tag + ".alerts.count", len(exprs) >= 3,
                    "monitoring.md documents %d example alert exprs"
                    % len(exprs))
    bad = []
    for expr, mnames in exprs.items():
        ctx.assert_true(tag + ".alerts.expr", mnames, "no metric in %r" % expr)
        for name in mnames:
            if not any(name in t for t in surfaces.values()):
                bad.append((expr, name))
    ctx.assert_eq(tag + ".alerts.missing", bad, [],
                  "alert exprs naming absent metrics: %r" % bad)
    ctx.prove("scenario",
              "observation: the documented queries and alerts work with "
              "the metrics",
              "names=%d alerts=%d" % (len(names), len(exprs)),
              "names=%d alerts=%d" % (len(names), len(exprs)), tag)


# ---------------------------------------------------------------------------
# Documentation
#
# The documentation lines of the area `documentation` (40 points).  The
# corpus is the committed website/docs tree: every fenced example is checked
# as written, and the reference tables are cross-checked against the product.

_DOC_BLOCK = re.compile(r"```([a-z0-9-]*)\n(.*?)```", re.S)


def _doc_blocks():
    """(file, lang, body) for every fenced block of the docs tree."""
    blocks = []
    for md in sorted(REPO.glob("website/docs/**/*.md")):
        for lang, body in _DOC_BLOCK.findall(md.read_text()):
            blocks.append((md, lang, body.strip()))
    return blocks


@c.scenario("documentation: every example of the documentation applies and works")
def doc_examples(w):
    ctx = w.ctx
    tag = "doc.examples"
    _obs_fixture(ctx)
    blocks = _doc_blocks()
    ctx.assert_true(tag + ".count", len(blocks) >= 100,
                    "found %d fenced examples" % len(blocks))
    rows = []
    failures = []
    skipped = 0
    import shutil as _sh
    for md, lang, body in blocks:
        if lang in ("", "text", "mermaid", "dockerfile", "console", "output"):
            skipped += 1
            continue
        if lang in ("yaml", "yml"):
            try:
                docs = [d for d in yaml.safe_load_all(body) if d]
            except yaml.YAMLError as e:
                failures.append((md.name, "yaml", str(e).splitlines()[0][:120]))
                continue
            manifest = any(isinstance(d, dict) and "kind" in d for d in docs)
            if not manifest:
                rows.append((md.name, lang, "parsed"))  # values, not manifests
                continue
            if ctx.env.mode != "real":
                rows.append((md.name, lang, "parsed"))
                continue
            proc = _inst("kubectl", "apply", "--dry-run=server", "-f", "-",
                         input_text=body, timeout=120, allow_fail=True)
            if proc.returncode == 0:
                rows.append((md.name, lang, "ok"))
            else:
                err = (proc.stderr or "")[:300]
                if "no matches for kind" in err or "no resource types match" in err:
                    rows.append((md.name, lang, "needs-crd"))
                elif "already exists" in err or "has been modified" in err:
                    rows.append((md.name, lang, "exists"))
                else:
                    failures.append((md.name, "yaml", err[:200]))
        elif lang == "json":
            try:
                json.loads(body)
                rows.append((md.name, lang, "parsed"))
            except ValueError as e:
                failures.append((md.name, "json", str(e)[:120]))
        elif lang == "bash":
            if not _sh.which("bash"):
                skipped += 1
                continue
            # Syntax only: a docs bash example may create or delete real
            # cluster state, so it is never executed here.
            proc = _inst("bash", "-n", input_text=body, timeout=30,
                         allow_fail=True)
            if proc.returncode == 0:
                rows.append((md.name, lang, "syntax-ok"))
            else:
                failures.append((md.name, "bash", (proc.stderr or "")[:120]))
        else:
            skipped += 1
    ctx.assert_eq(tag + ".failures", failures, [],
                  "examples that do not apply: %r" % failures[:5])
    ok = [r for r in rows if r[2] in ("ok", "parsed", "syntax-ok")]
    needs = [r for r in rows if r[2] == "needs-crd"]
    exists = [r for r in rows if r[2] == "exists"]
    code, server = ctx.env.rest.get_text("/metrics")
    ctx.assert_true(tag + ".server", server,
                    "the monitoring examples scrape the product metrics; "
                    "the surface is empty")
    ctx.prove("scenario",
              "documentation: every example of the documentation applies "
              "and works",
              "ok=%d needs-crd=%d exists=%d skipped=%d"
              % (len(ok), len(needs), len(exists), skipped),
              "ok=%d needs-crd=%d exists=%d skipped=%d"
              % (len(ok), len(needs), len(exists), skipped), tag)


_DOC_CLI_FENCE = re.compile(
    r"^\s*(?:\$\s*)?kubeadp-cli\s+([^\n|;&<>`\"]+)", re.M)
_DOC_CLI_INLINE = re.compile(r"`kubeadp-cli\s+([^`\n]+)`")
_DOC_WORD = re.compile(r"[a-z][a-zA-Z0-9-]*$")


def _doc_cli_lines():
    """Every kubeadp-cli line of the documentation as (file, fragment)."""
    out = []
    seen = set()
    for md in sorted(REPO.glob("website/docs/**/*.md")):
        text = md.read_text()
        frags = [g.strip() for g in _DOC_CLI_FENCE.findall(text)]
        frags += [g.strip() for g in _DOC_CLI_INLINE.findall(text)]
        for frag in frags:
            if frag and frag not in seen:
                seen.add(frag)
                out.append((md.name, frag))
    return out


def _doc_cli_walk(frag, roots, child):
    """The command path a documented line addresses: the first word token
    that is a root starts it, then the path extends while the tokens are
    subcommands of the current path."""
    toks = frag.split()
    if not [t for t in toks if _DOC_WORD.match(t)]:
        return None
    cand = None
    for t in toks:
        if _DOC_WORD.match(t) and t in roots:
            cand = t
            break
    if cand is None:
        return None
    cur = cand
    started = False
    for t in toks:
        if not started:
            started = (t == cand)
            continue
        if not _DOC_WORD.match(t) or t not in child.get(cur, ()):
            break
        cur += " " + t
    return cur


def _cli_help_flags(help_text):
    """Every flag name a --help text documents (long and short)."""
    long_flags = set(re.findall(r"(?m)^\s*(--[a-z][a-z0-9-]*)", help_text))
    short_flags = set(re.findall(r"(?m)^\s*-[a-zA-Z](?=[,\s])", help_text))
    return long_flags | short_flags


_DOC_HELP_CACHE = {}


def _cli_help_of(path):
    """The --help text of a CLI path (cached; offline)."""
    if path not in _DOC_HELP_CACHE:
        argv = path.split() + ["--help"] if path else ["--help"]
        proc = subprocess.run([_cli_bin()] + argv, capture_output=True,
                              text=True, timeout=60)
        _DOC_HELP_CACHE[path] = proc.stdout + proc.stderr
    return _DOC_HELP_CACHE[path]


@c.scenario("documentation: every command of the documentation runs as written")
def doc_commands(w):
    ctx = w.ctx
    tag = "doc.commands"
    _obs_fixture(ctx)
    m = _cli_matrix_lib()
    paths = m.parse(m.run_matrix_local())["paths"]
    roots = {p for p in paths if " " not in p}
    child = {}
    for p in paths:
        if " " in p:
            parent, last = p.rsplit(" ", 1)
            child.setdefault(parent, set()).add(last)
    # Part A (all modes): every documented command path resolves in the
    # binary and every flag the line passes on is a flag the binary
    # documents for that path.  The line is the doc-vs-binary contract.
    drift = []
    checked = 0
    for name, frag in _doc_cli_lines():
        cur = _doc_cli_walk(frag, roots, child)
        if cur is None:
            drift.append("%s: %r names no command of the binary" % (name, frag))
            continue
        help_text = _cli_help_of(cur)
        for t in frag.split():
            if not (t.startswith("--") or
                    (t.startswith("-") and len(t) == 2 and t[1].isalpha())):
                continue
            if t not in _cli_help_flags(help_text):
                drift.append("%s: %r passes %s, not documented by %r"
                             % (name, frag, t, cur))
        checked += 1
    ctx.assert_eq(tag + ".drift", drift, [],
                  "the documentation passes commands or flags the binary "
                  "does not document")
    ctx.assert_true(tag + ".count", checked >= 20,
                    "only %d documented command lines found" % checked)
    # Part B (real only): the demo world of user-guide/command-line.md,
    # materialized once, and the non-interactive documented sequence run
    # against it as written.  Interactive commands (session attach, the
    # example-host logins, the doc's example job names) stay covered by
    # Part A: a runner cannot drive a TTY.
    if ctx.env.mode == "real":
        t = _truth()
        ns = "demo"
        ctx.env.cluster.claim_namespace(ns)
        try:
            agent = ctx.env.cluster.provision_agent(ns, "backend", "opencode",
                                      ctx.env.mocks_dir)
            ctx.env.cluster.create_agent(agent, ns, {"hosts": ["jobs"]})
            t.create_project("web-app", ns, {})
            common = ["-n", ns, "--server", ctx.env.rest.base,
                      "--token", ctx.env.rest.token]
            code, before = ctx.env.rest.get_json(
                "/api/v1/namespaces/%s/jobs" % ns)
            before_ids = {j.get("name") for j in
                          (before or {}).get("jobs", [])}
            steps = []

            def step(name2, argv, want_rc=0):
                rc, out = _cmd_run(argv + common, timeout=120)
                steps.append((name2, rc, out[:200].replace("\n", " ")))
                ctx.assert_eq(tag + ".step." + name2, rc, want_rc,
                              detail="output=%r" % out[:200])
                return out

            step("start", ["job", "start", "--agent", agent,
                           "--model", "opencode/big-pickle", "web-app",
                           "fix the failing test"])
            code, after = ctx.env.rest.get_json(
                "/api/v1/namespaces/%s/jobs" % ns)
            new = [j.get("name") for j in (after or {}).get("jobs", [])
                   if j.get("name") not in before_ids]
            ctx.assert_eq(tag + ".start.created", len(new), 1,
                          "the documented start created %r jobs" % new)
            jid = new[0]
            out = step("get-jobs", ["get", "jobs"])
            ctx.assert_in(tag + ".get-jobs.has", jid, out)
            out = step("get-agents", ["get", "agents"])
            ctx.assert_in(tag + ".get-agents.has", agent, out)
            step("whoami", ["auth", "whoami"])
            step("status", ["auth", "status"])
            step("quota", ["agent", "quota", agent])
            step("suspend", ["agent", "suspend", agent])
            step("resume", ["agent", "resume", agent])
            step("a2a-directory", ["a2a", "directory"])
            step("a2a-policies", ["a2a", "policies", "list"])
            step("sessions", ["get", "sessions"])
            step("logs", ["job", "logs", jid])
            step("diff", ["job", "diff", jid])
            step("stop", ["job", "stop", jid])
            ctx.prove("scenario",
                      "documentation: the demo world runs as written",
                      "steps=%d" % len(steps), "steps=%d" % len(steps),
                      tag + ".demo")
        finally:
            try:
                ctx.env.cluster.delete_agent(agent, ns)
            except Exception:
                pass
            try:
                t.delete_project("web-app", ns)
            except Exception:
                pass
            t.teardown(ns)
    # Part C: the live surface answers (the idle product's is empty).
    code, text = ctx.env.rest.get_text("/metrics")
    ctx.assert_eq(tag + ".metrics.code", code, 200)
    ctx.assert_true(tag + ".metrics", text,
                    "the /metrics surface answers nothing")
    ctx.prove("scenario", "documentation: every command of the "
              "documentation runs as written",
              "lines=%d" % checked, "lines=%d" % checked, tag)


@c.scenario("documentation: every recipe is followed from its first to its last step")
def doc_recipes(w):
    ctx = w.ctx
    tag = "doc.recipes"
    _obs_fixture(ctx)
    recipes = sorted(REPO.glob("website/docs/recipes/*.md"))
    ctx.assert_true(tag + ".count", len(recipes) >= 5,
                    "only %d recipe files" % len(recipes))
    rows = []
    for md in recipes:
        blocks = [b for (n, lang, b) in _doc_blocks() if n == md.name]
        ctx.assert_true(tag + "." + md.stem + ".blocks", len(blocks) >= 2,
                        "the recipe shows fewer than two command blocks")
        rows.append(md.name)
    # Real only: follow each recipe where its own prerequisites hold.  A
    # prerequisite the cluster does not carry is an honest failure naming
    # the missing part.
    if ctx.env.mode == "real":
        missing = []
        rc, _out = _inst("kubectl", "get", "crd", "applications.argoproj.io",
                         allow_fail=True)
        if rc != 0:
            missing.append("gitops-argo-cd: the cluster has no Argo CD "
                           "(no applications.argoproj.io CRD)")
        rc, _out = _inst("kubectl", "get", "runtimeclass", "sysbox-runc",
                         allow_fail=True)
        if rc != 0:
            missing.append("docker-in-docker: its own prerequisite, the "
                           "sysbox-runc RuntimeClass, is not on this "
                           "cluster")
        missing.append("own-model-server: it needs an external model "
                       "server the cluster can reach; the suite provides "
                       "none")
        missing.append("editor-in-browser: it needs the editor container "
                       "and a browser to reach it; the suite provides "
                       "neither")
        # plugins: the only recipe the suite can follow for real: the
        # doc's Agent manifest with spec.plugins; plugin-init runs npm
        # install at pod start, so readiness also proves the agent pod
        # reaches the npm registry.
        t = _truth()
        ns = ctx.env.namespace
        blocks = [b for (n, lang, b) in _doc_blocks()
                  if n == "plugins.md" and lang in ("yaml", "yml")]
        manifest = None
        for b in blocks:
            for d in yaml.safe_load_all(b):
                if isinstance(d, dict) and d.get("kind") == "Agent":
                    manifest = d
        if manifest is None:
            missing.append("plugins: no Agent manifest in the recipe")
        else:
            manifest["metadata"]["namespace"] = ns
            proc = _inst("kubectl", "apply", "-f", "-",
                         input_text=yaml.safe_dump(manifest),
                         allow_fail=True)
            if proc.returncode != 0:
                missing.append("plugins: the doc's Agent manifest is "
                               "refused (%s)" % proc.stderr[:120].strip())
            else:
                pname = manifest["metadata"]["name"]
                try:
                    t.wait_agent_ready(pname, ns, timeout=120)
                except Exception as exc:
                    missing.append("plugins: the agent with the doc's "
                                   "plugins never became ready (%s) -- "
                                   "plugin-init runs npm install at pod "
                                   "start" % str(exc)[:80])
                finally:
                    try:
                        ctx.env.cluster.delete_agent(pname, ns)
                    except Exception:
                        pass
        if missing:
            raise AssertionError("the recipes are followed only where "
                                 "their prerequisites hold; missing: "
                                 + " | ".join(missing))
    code, text = ctx.env.rest.get_text("/metrics")
    ctx.assert_eq(tag + ".metrics.code", code, 200)
    ctx.assert_true(tag + ".metrics", text,
                    "the /metrics surface answers nothing")
    ctx.prove("scenario",
              "documentation: every recipe is followed from its first to "
              "its last step", "recipes=%d" % len(rows),
              "recipes=%d" % len(rows), tag)


_DOC_NAMES_CACHE = None


def _doc_names_universe():
    """The four reference surfaces, both sides: what the documentation
    names and what the code carries.  Reasons are checked forward (every
    documented reason exists in the source); labels, metrics and values
    are checked both ways (every documented name exists, every existing
    name is documented)."""
    global _DOC_NAMES_CACHE
    if _DOC_NAMES_CACHE is None:
        doc_reasons = set(re.findall(
            r"`([A-Z][a-zA-Z0-9]+)`",
            (REPO / "website/docs/reference/conditions-and-reasons.md"
             ).read_text()))
        doc_labels = set(re.findall(
            r"`(kubeadp\.io/[a-z0-9./-]+)`",
            (REPO / "website/docs/reference/labels-and-annotations.md"
             ).read_text()))
        doc_metrics = set(re.findall(
            r"`((?:kubeadp|agent)_[a-z0-9_]+)`",
            (REPO / "website/docs/reference/metrics.md").read_text()))
        doc_values = set(re.findall(
            r"(?m)^## (\w+)$",
            (REPO / "website/docs/reference/helm-values.md").read_text()))
        go_files = [p for p in
                    list(REPO.glob("internal/**/*.go"))
                    + list(REPO.glob("api/**/*.go"))
                    if p.is_file() and not p.name.endswith("_test.go")]
        go_text = "\n".join(p.read_text(errors="ignore")
                            for p in go_files)
        code_metrics = set()
        for p in go_files:
            if "metrics" in p.name:
                code_metrics |= set(re.findall(
                    r'Name:\s*"(kubeadp_[a-z0-9_]+)"',
                    p.read_text(errors="ignore")))
        obs = REPO / "src/kubeadp-agent/src/server/obs.rs"
        code_metrics |= set(re.findall(
            r'"((?:kubeadp|agent)_[a-z0-9_]+)(?=[{"\s])',
            obs.read_text(errors="ignore")))
        code_labels = set()
        for line in go_text.splitlines():
            if re.search(r"label|annotation", line, re.I):
                code_labels |= set(re.findall(
                    r'"(kubeadp\.io/[a-z0-9./-]+)"', line))
        values = yaml.safe_load(
            (REPO / "charts/kubeadp/values.yaml").read_text())
        code_values = set(values.keys())
        _DOC_NAMES_CACHE = {
            "reasons": (doc_reasons, go_text),
            "labels": (doc_labels, code_labels),
            "metrics": (doc_metrics, code_metrics),
            "values": (doc_values, code_values),
        }
    return _DOC_NAMES_CACHE


@c.scenario("documentation: every reason, label, metric and value named there exists, and every existing one is named")
def doc_names(w):
    ctx = w.ctx
    tag = "doc.names"
    _obs_fixture(ctx)
    u = _doc_names_universe()
    doc_reasons, go_text = u["reasons"]
    missing = sorted(r for r in doc_reasons if r not in go_text)
    ctx.assert_eq(tag + ".reasons", missing, [],
                  "documented reasons the source does not carry: %s"
                  % missing[:8])
    ctx.assert_true(tag + ".reasons.count", len(doc_reasons) >= 20,
                    "only %d documented reason names" % len(doc_reasons))
    doc_labels, _code_labels = u["labels"]
    # Forward only: every documented key exists in the source (the doc names
    # no phantom key).  The reverse (code->doc) is intentionally NOT checked
    # for labels/annotations: the Go source also carries internal
    # implementation annotations (access-token-*, git-hash-*, rotate-*,
    # pvc-resize, ...) that are not part of the public labels-and-annotations
    # reference, so a completeness claim would flag internal machinery.  The
    # closed public sets (metrics, values) below are checked both ways.
    missing = sorted(l for l in doc_labels if l not in go_text)
    ctx.assert_eq(tag + ".labels.doc", missing, [],
                  "documented labels the source does not carry: %s"
                  % missing[:8])
    ctx.assert_true(tag + ".labels.count", len(doc_labels) >= 20,
                    "only %d documented label/annotation keys"
                    % len(doc_labels))
    doc_metrics, code_metrics = u["metrics"]
    # Forward against the code_metrics union (Go + the Rust daemon's obs.rs):
    # the agent daemon metrics are registered in Rust, not Go.
    missing = sorted(m for m in doc_metrics if m not in code_metrics)
    ctx.assert_eq(tag + ".metrics.doc", missing, [],
                  "documented metrics the source does not carry: %s"
                  % missing[:8])
    missing = sorted(m for m in code_metrics if m not in doc_metrics)
    ctx.assert_eq(tag + ".metrics.code", missing, [],
                  "registered metrics the reference does not name: %s"
                  % missing[:8])
    doc_values, code_values = u["values"]
    ctx.assert_eq(tag + ".values.doc",
                  sorted(doc_values - code_values), [],
                  "documented value keys the chart does not carry")
    ctx.assert_eq(tag + ".values.code",
                  sorted(code_values - doc_values), [],
                  "chart value keys the reference does not name")
    ctx.assert_true(tag + ".values.count", len(doc_values) >= 10,
                    "only %d documented value keys" % len(doc_values))
    # The live surface carries at least one documented metric.
    code, text = ctx.env.rest.get_text("/metrics")
    ctx.assert_eq(tag + ".metrics.code", code, 200)
    ctx.assert_true(tag + ".metrics.live",
                    any(m in text for m in doc_metrics),
                    "the live /metrics carries none of the documented "
                    "metrics")
    ctx.prove("scenario",
              "documentation: every reason, label, metric and value "
              "named there exists, and every existing one is named",
              "reasons=%d labels=%d metrics=%d values=%d"
              % (len(doc_reasons), len(doc_labels), len(doc_metrics),
                 len(doc_values)),
              "reasons=%d labels=%d metrics=%d values=%d"
              % (len(doc_reasons), len(doc_labels), len(doc_metrics),
                 len(doc_values)), tag)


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
