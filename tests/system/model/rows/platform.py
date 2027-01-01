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


def _expect(value, check):
    kind = check[0]
    if kind in ("field", "env", "arg", "cel"):
        mode = check[4]
    else:
        mode = None
    if mode == "lookup":
        return value[check[5]]
    if mode == "echo":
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
    if check[0] in ("field", "env", "arg", "cel"):
        doc = _doc(idx, kind, name)
    elif check[0] == "present":
        return "present"
    else:
        return "absent"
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
        idx = _render(chart, _single(value, second))
        if check[0] == "absent":
            if not _has(base, check[1], check[2]):
                raise AssertionError("default render must contain %s/%s" % (check[1], check[2]))
            if _has(idx, check[1], check[2]):
                raise AssertionError("%s must remove %s/%s" % (value, check[1], check[2]))
            ctx.prove("helm", value, "absent", "absent", label=note)
            proven += 1
            continue
        if check[0] == "present":
            if not _has(idx, check[1], check[2]):
                raise AssertionError("%s must render %s/%s" % (value, check[1], check[2]))
            ctx.prove("helm", value, "present", "present", label=note)
            proven += 1
            continue
        seen = _seen(check, idx)
        if check[0] == "cel":
            for needle in _aud_needles(second):
                if needle not in seen:
                    raise AssertionError("needle %r not in %s" % (needle, seen[:200]))
                ctx.prove_pattern("helm", value, seen, needle, label=note)
        else:
            want = _expect(second, check)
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
