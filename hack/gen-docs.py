#!/usr/bin/env python3
# Copyright Contributors to the kubeadp project
"""Generates the reference documentation of the kubeadp website.

Generates, from the source of truth in this repository:

  website/docs/reference/resources/<kind>.md  from deploy/crds/*.yaml
  website/docs/reference/helm-values.md       from charts/kubeadp/values.yaml
  website/docs/reference/rest-api.md          from internal/server/authz.go
  website/docs/reference/command-line.md      from the clap definitions in src/kubeadp-agent
  website/static/docs/<old-path>/index.html   redirects from the old documentation layout

The generated files are committed. Run with --check to verify that the committed
files match what the sources produce (used by the docs workflow); it exits 1 on
any difference.

Only the Python standard library and PyYAML are required.
"""

import glob
import json
import os
import re
import sys
import yaml

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))

DOCS_REF = os.path.join(ROOT, "website", "docs", "reference")
STATIC = os.path.join(ROOT, "website", "static")


def rel(p):
    return os.path.relpath(p, ROOT)


# ---------------------------------------------------------------------------
# Markdown helpers
# ---------------------------------------------------------------------------

def mdx_escape(text):
    """Escape braces and angle brackets for MDX, keeping code spans intact."""
    if not text:
        return text
    parts = re.split(r"(`[^`]*`)", text)
    for i, part in enumerate(parts):
        if part.startswith("`") and part.endswith("`") and len(part) > 1:
            continue
        part = part.replace("{", "\\{").replace("}", "\\}")
        # MDX treats every < as the start of a tag or expression: escape all
        # angle brackets in prose, code spans are kept intact above.
        part = part.replace("<", "&lt;").replace(">", "&gt;")
        parts[i] = part
    return "".join(parts)


def table_text(text):
    """A pipe ends the cell, also inside a code span."""
    return re.sub(r"(?<!\\)\|", r"\\|", text)


def clean_description(desc):
    """Shorten a schema description: drop Go identifiers, keep the sentences.

    Returns (cleaned, flags) where flags lists the stripped identifiers and
    internal function references (for the final report only).
    """
    if not desc:
        return "", []
    flags = []
    text = desc

    def drop(m):
        flags.append(m.group(1))
        return ""

    # backticked Go identifiers: pkg.Type, pkg.sub.Type, receiver.method()
    text = re.sub(r"`([a-z][a-z0-9]*(\.[a-z][a-z0-9]*)*\.[A-Z][A-Za-z0-9]*)`", drop, text)
    text = re.sub(r"`([a-z][A-Za-z0-9_]*\(\))`", drop, text)
    # unbackticked call-style references to internal functions
    text = re.sub(r"\b([a-z][a-zA-Z0-9_]*\(\))\b", drop, text)

    text = re.sub(r"[ \t]+", " ", text)
    text = re.sub(r" +([.,;:!?])", r"\1", text)
    text = re.sub(r"\n{2,}", "\n", text)
    text = re.sub(r"^\s*([a-z])", lambda m: m.group(1).upper(), text)
    text = " ".join(line.strip() for line in text.split("\n")).strip()
    # wiring notes and YAML samples: the page has its own example
    text = re.sub(r"\s*\(?[Mm]aps to (POST|GET|PUT|PATCH|DELETE|\[)[^.]*?(\.(?=\s|$)|$)", "", text)
    text = re.sub(r"\s*(For example|Example|Examples|Usage):\s.*$", "", text).strip()
    text = re.sub(r"\s*The rules live here and not on[^.]*\.", "", text).strip()
    if text and text[-1] not in ".!?:)":
        text += "."
    return text, flags


def slugify(heading):
    """GitHub/Docusaurus anchor slug for a heading."""
    s = heading.strip().lower()
    s = re.sub(r"`", "", s)
    s = re.sub(r"[^\w\s-]", "", s)
    s = re.sub(r"\s+", "-", s)
    return s


def render_default(value):
    if value is None:
        return ""
    if isinstance(value, bool):
        return "`true`" if value else "`false`"
    if isinstance(value, (int, float)):
        return "`{}`".format(value)
    if isinstance(value, str):
        return "`{}`".format(value)
    if isinstance(value, list):
        if all(isinstance(v, (str, int, float, bool)) for v in value):
            items = ", ".join("`{}`".format(v) for v in value)
            return "[{}]".format(items)
        return "list of objects"
    if isinstance(value, dict):
        s = json.dumps(value, separators=(",", ":"))
        if len(s) > 60:
            s = s[:57] + "..."
        return "`{}`".format(s)
    return str(value)


# ---------------------------------------------------------------------------
# Corev1 types: linked to the Kubernetes API reference instead of unrolled
# ---------------------------------------------------------------------------

COREV1_LINKS = {
    "EnvVar": "https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/env-var/",
    "Volume": "https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/volume/",
    "VolumeMount": "https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/volume-mount/",
    "PodSecurityContext": "https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/pod-security-context/",
    "SecurityContext": "https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/security-context/",
    "Toleration": "https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/toleration/",
    "Affinity": "https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/affinity/",
    "ResourceRequirements": "https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/resource-requirements/",
    "Lifecycle": "https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/lifecycle/",
    "Capabilities": "https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/capabilities/",
    "LocalObjectReference": "https://kubernetes.io/docs/reference/kubernetes-api/common/v1/#localobjectreference-v1-core",
    "ObjectFieldSelector": "https://kubernetes.io/docs/reference/kubernetes-api/common/v1/#objectfieldselector-v1-core",
    "ConfigMapKeySelector": "https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/config-map-key-selector/",
    "SecretKeySelector": "https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/secret-key-selector/",
    "DownwardAPIVolumeFile": "https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/downward-api-volume-file/",
    "ResourceClaim": "https://kubernetes.io/docs/reference/kubernetes-api/pod-api/v1/resource-claim/",
}

# Fingerprint -> canonical corev1 type name. The CRD schema carries the
# property sets inline (no $refs), so a type is recognised by its exact
# property set, required set and description prefix (the schema generator
# rewrites some descriptions, so only the opening phrase is reliable).
COREV1_FINGERPRINTS = {
    "EnvVar": (
        frozenset(["name", "value", "valueFrom"]),
        frozenset(["name"]),
        ("EnvVar represents",),
    ),
    "Volume": (
        frozenset(
            [
                "awsElasticBlockStore",
                "azureDisk",
                "azureFile",
                "cephfs",
                "cinder",
                "configMap",
                "csi",
                "downwardAPI",
                "emptyDir",
                "ephemeral",
                "fc",
                "flexVolume",
                "flocker",
                "gcePersistentDisk",
                "gitRepo",
                "glusterfs",
                "hostPath",
                "image",
                "iscsi",
                "name",
                "nfs",
                "persistentVolumeClaim",
                "photonPersistentDisk",
                "portworxVolume",
                "projected",
                "quobyte",
                "rbd",
                "scaleIO",
                "secret",
                "storageos",
                "vsphereVolume",
            ]
        ),
        frozenset(["name"]),
        ("Volume represents",),
    ),
    "VolumeMount": (
        frozenset(
            [
                "mountPath",
                "mountPropagation",
                "name",
                "readOnly",
                "recursiveReadOnly",
                "subPath",
                "subPathExpr",
            ]
        ),
        frozenset(["mountPath", "name"]),
        ("VolumeMount describes",),
    ),
    "PodSecurityContext": (
        frozenset(
            [
                "appArmorProfile",
                "fsGroup",
                "fsGroupChangePolicy",
                "runAsGroup",
                "runAsNonRoot",
                "runAsUser",
                "seLinuxChangePolicy",
                "seLinuxOptions",
                "seccompProfile",
                "supplementalGroups",
                "supplementalGroupsPolicy",
                "sysctls",
                "windowsOptions",
            ]
        ),
        frozenset(),
        ("PodSecurityContext defines",),
    ),
    "SecurityContext": (
        frozenset(
            [
                "allowPrivilegeEscalation",
                "appArmorProfile",
                "capabilities",
                "privileged",
                "procMount",
                "readOnlyRootFilesystem",
                "runAsGroup",
                "runAsNonRoot",
                "runAsUser",
                "seLinuxOptions",
                "seccompProfile",
                "windowsOptions",
            ]
        ),
        frozenset(),
        ("SecurityContext defines",),
    ),
    "Toleration": (
        frozenset(["effect", "key", "operator", "tolerationSeconds", "value"]),
        frozenset(),
        ("The pod this Toleration",),
    ),
    "Affinity": (
        frozenset(["nodeAffinity", "podAffinity", "podAntiAffinity"]),
        frozenset(),
        ("Affinity",),
    ),
    "ResourceRequirements": (
        frozenset(["limits", "requests"]),
        frozenset(),
        ("ResourceRequirements describes",),
    ),
    "Lifecycle": (
        frozenset(["postStart", "preStop", "stopSignal"]),
        frozenset(),
        ("Lifecycle describes",),
    ),
    "Capabilities": (
        frozenset(["add", "drop"]),
        frozenset(),
        ("The capabilities to add/drop", "Adds and removes Linux"),
    ),
    "LocalObjectReference": (
        frozenset(["name"]),
        frozenset(),
        ("LocalObjectReference contains",),
    ),
    "ObjectFieldSelector": (
        frozenset(["apiVersion", "fieldPath"]),
        frozenset(["fieldPath"]),
        ("Selects a field of the pod", "Required: Selects a field of the pod"),
    ),
    "ConfigMapKeySelector": (
        frozenset(["key", "name", "optional"]),
        frozenset(["key"]),
        ("Selects a key of a ConfigMap",),
    ),
    "SecretKeySelector": (
        frozenset(["key", "name", "optional"]),
        frozenset(["key"]),
        ("Selects a key of a secret in the pod's namespace",),
    ),
    "DownwardAPIVolumeFile": (
        frozenset(["fieldRef", "mode", "path", "resourceFieldRef"]),
        frozenset(["path"]),
        ("DownwardAPIVolumeFile",),
    ),
    "ResourceClaim": (
        frozenset(["name", "request"]),
        frozenset(["name"]),
        ("ResourceClaim",),
    ),
}


def corev1_type(node):
    """Return the canonical corev1 type name if this schema node is a known
    embedded Kubernetes type, else None."""
    if not isinstance(node, dict) or not node.get("properties"):
        return None
    node_props = frozenset(node.get("properties", {}).keys())
    node_reqs = frozenset(node.get("required", []))
    desc = (node.get("description") or "").strip()
    for name, (props, reqs, prefixes) in COREV1_FINGERPRINTS.items():
        if node_props != props or node_reqs != reqs:
            continue
        if any(desc.startswith(p) for p in prefixes):
            return name
    return None


def _item_descriptor(node, path):
    """Descriptor for an element type: (display_text, is_link)."""
    if not isinstance(node, dict):
        return "", False
    ctype = corev1_type(node)
    if ctype:
        link = COREV1_LINKS.get(ctype)
        if link:
            return "[{}]({})".format(ctype, link), True
        return ctype, False
    t = node.get("type")
    if t == "array":
        text, link = _item_descriptor(node.get("items", {}), path)
        if link:
            return "array of " + text, True
        return "array of `{}`".format(text), False
    if t == "object" or (t is None and node.get("properties")):
        if node.get("properties"):
            return "[{}](#{})".format(path, slugify(path)), True
        ap = node.get("additionalProperties")
        if isinstance(ap, dict) and ap.get("type"):
            return "map[string]`{}`".format(ap.get("type")), False
        return "object", False
    return (t or ""), False


def type_cell(node, path):
    """Render the type column for a schema node; return (cell, is_nested)."""
    if not isinstance(node, dict):
        return "", False
    ctype = corev1_type(node)
    if ctype:
        link = COREV1_LINKS.get(ctype)
        if link:
            return "[{}]({})".format(ctype, link), False
        return "`{}`".format(ctype), False
    t = node.get("type")
    if t == "array":
        text, link = _item_descriptor(node.get("items", {}), path)
        if link:
            return "array of " + text, True
        return "array of `{}`".format(text), False
    if t == "object" or (t is None and node.get("properties")):
        if node.get("properties"):
            return "[{}](#{})".format(path, slugify(path)), True
        ap = node.get("additionalProperties")
        if isinstance(ap, dict) and ap.get("type"):
            return "map[string]`{}`".format(ap.get("type")), False
        return "object", False
    return ("`{}`".format(t) if t else ""), False


# ---------------------------------------------------------------------------
# CRD reference pages
# ---------------------------------------------------------------------------

KIND_FILES = {}
for f in sorted(glob.glob(os.path.join(ROOT, "deploy", "crds", "*.yaml"))):
    with open(f) as fh:
        doc = yaml.safe_load(fh)
    if doc:
        KIND_FILES[doc["spec"]["names"]["kind"]] = f


KIND_PAGE = {
    "A2APolicy": "a2apolicy",
    "Agent": "agent",
    "AgentSession": "agentsession",
    "AgentTemplate": "agenttemplate",
    "CronJob": "cronjob",
    "Job": "job",
    "KubeadpConfig": "kubeadpconfig",
    "Project": "project",
    "Team": "team",
}

# See-also links to the hand-written pages (names agreed for the reorg).
SEE_ALSO = {
    "Agent": [("Agent configuration", "../../operator-guide/agents.md")],
    "AgentSession": [("Sessions", "../../user-guide/sessions.md")],
    "A2APolicy": [("Messaging policies", "../../operator-guide/messaging-policies.md")],
    "AgentTemplate": [("Templates and defaults", "../../operator-guide/templates-and-defaults.md")],
    "CronJob": [("Cron jobs", "../../user-guide/cron-jobs.md")],
    "Job": [("Jobs", "../../user-guide/jobs.md")],
    "KubeadpConfig": [("Templates and defaults", "../../operator-guide/templates-and-defaults.md")],
    "Project": [("Projects and teams", "../../operator-guide/projects-and-teams.md")],
    "Team": [("Projects and teams", "../../operator-guide/projects-and-teams.md")],
}

# Built-in example for kinds that have none in the documentation yet.
BUILTIN_EXAMPLES = {
    "A2APolicy": """\
apiVersion: kubeadp.io/v1alpha1
kind: A2APolicy
metadata:
  name: allow-team-mates
spec:
  rules:
  - name: allow-intra-team
    effect: Allow
    to:
      team: platform
""",
}


def pick_example(kind):
    """Shortest fenced yaml doc block in the documentation that contains
    `kind: <kind>`. Returns (yaml_text, source_file) or (None, None)."""
    best = None
    docs = os.path.join(ROOT, "website", "docs")
    for f in sorted(glob.glob(os.path.join(docs, "**", "*.md"), recursive=True)):
        if os.path.sep + "reference" + os.path.sep in f:
            continue
        with open(f) as fh:
            text = fh.read()
        for block in re.findall(r"```yaml\n(.*?)```", text, flags=re.S):
            for chunk in re.split(r"\n---\n", block):
                if re.search(r"^kind:\s*{}\s*$".format(kind), chunk, flags=re.M):
                    lines = chunk.strip().splitlines()
                    if best is None or len(lines) < len(best[0].strip().splitlines()):
                        best = (chunk.strip(), f)
    if best:
        return best
    if kind in BUILTIN_EXAMPLES:
        return BUILTIN_EXAMPLES[kind], "<built-in>"
    return None, None


def note_flags(report, kind, path, flags):
    if flags:
        report.append("{} spec.{}: description names internal identifiers: {}".format(kind, path, ", ".join(flags)))


def gen_crd_page(kind, report):
    with open(KIND_FILES[kind]) as fh:
        crd = yaml.safe_load(fh)
    spec_names = crd["spec"]["names"]
    version = crd["spec"]["versions"][0]
    schema = version["schema"]["openAPIV3Schema"]
    scope = crd["spec"]["scope"]

    root_desc, root_flags = clean_description(schema.get("description", ""))
    if root_flags:
        report.append("{}: root description names internal identifiers: {}".format(kind, ", ".join(root_flags)))

    out = []
    out.append("# {}\n".format(kind))
    if root_desc:
        out.append(mdx_escape(root_desc) + "\n")
    out.append("- **Group/Version:** `kubeadp.io/{}".format(version["name"]) + "`")
    out.append("- **Scope:** {}".format("Cluster-scoped" if scope == "Cluster" else "Namespaced"))
    if spec_names.get("shortNames"):
        out.append("- **Short names:** {}\n".format(", ".join("`{}`".format(s) for s in spec_names["shortNames"])))
    out.append("")

    example, _src = pick_example(kind)
    if example:
        out.append("## Example\n")
        out.append("```yaml\n{}\n```".format(example))
        out.append("")

    if kind in SEE_ALSO:
        for label, link in SEE_ALSO[kind]:
            out.append("See also: [{}]({})".format(label, link))
        out.append("")

    out.append("## Spec\n")
    spec_node = schema.get("properties", {}).get("spec", {})
    spec_desc, spec_flags = clean_description(spec_node.get("description", ""))
    note_flags(report, kind, "spec", spec_flags)
    if spec_desc:
        out.append("")
        out.append(mdx_escape(spec_desc))
    out.append("")
    gen_object_table(out, spec_node, "spec", kind, report)
    gen_nested_sections(out, spec_node, "spec", kind, report)

    status_node = schema.get("properties", {}).get("status", {})
    if status_node:
        out.append("## Status\n")
        st_desc, st_flags = clean_description(status_node.get("description", ""))
        note_flags(report, kind, "status", st_flags)
        if st_desc:
            out.append("")
            out.append(mdx_escape(st_desc))
        out.append("")
        gen_object_table(out, status_node, "status", kind, report)
        gen_nested_sections(out, status_node, "status", kind, report)

    return "\n".join(out) + "\n"


def gen_object_table(out, node, path, kind, report):
    """Emit the field table for one object schema node."""
    out.append("| Field | Type | Required | Default | Allowed values or limits | Description |")
    out.append("|---|---|---|---|---|---|")
    props = node.get("properties", {})
    required = set(node.get("required", []))
    for rule in node.get("x-kubernetes-validations") or []:
        m = re.match(r"(\w+) is required", rule.get("message") or "")
        if m:
            required.add(m.group(1))
    if not props:
        out.append("| — | — | — | — | — | no fields |")
        out.append("")
        return
    for name in props:
        child = props[name]
        cpath = path + "." + name
        cell, _nested = type_cell(child, cpath)
        if not cell:
            cell = "object"
        req = "yes" if name in required else "no"
        default = render_default(child.get("default"))
        allowed = []
        if child.get("enum"):
            allowed.append(", ".join("`{}`".format(v) for v in child["enum"]))
        limits = []
        for k, label in (("minimum", "min"), ("maximum", "max"),
                         ("minLength", "min length"), ("maxLength", "max length"),
                         ("maxItems", "max items")):
            if k in child:
                limits.append("{} {}".format(label, child[k]))
        desc, flags = clean_description(child.get("description", ""))
        note_flags(report, kind, cpath, flags)
        if not child.get("description"):
            report.append("{} spec.{}: no description".format(kind, cpath))
        out.append("| `{}` | {} | {} | {} | {} | {} |".format(
            name,
            cell,
            req,
            default or "—",
            "; ".join(allowed + limits) or "—",
            table_text(mdx_escape(desc)) or "—",
        ))
    out.append("")


def gen_nested_sections(out, node, path, kind, report):
    """Emit a heading + table for every nested object under node."""
    props = node.get("properties", {})
    for name, child in props.items():
        cpath = path + "." + name
        if not isinstance(child, dict):
            continue
        if corev1_type(child):
            continue
        if child.get("type") == "array":
            item = child.get("items", {})
            if isinstance(item, dict) and not corev1_type(item) and (item.get("properties") or item.get("type") == "object"):
                heading = cpath + "[]"
                out.append("## {}\n".format(heading))
                item_desc, item_flags = clean_description(item.get("description", ""))
                note_flags(report, kind, cpath, item_flags)
                if not item.get("description"):
                    report.append("{} spec.{}[]: no description".format(kind, cpath))
                if item_desc:
                    out.append(mdx_escape(item_desc))
                    out.append("")
                gen_object_table(out, item, cpath, kind, report)
                gen_nested_sections(out, item, cpath, kind, report)
        elif child.get("properties"):
            out.append("## {}\n".format(cpath))
            child_desc, child_flags = clean_description(child.get("description", ""))
            note_flags(report, kind, cpath, child_flags)
            if not child.get("description"):
                report.append("{} spec.{}: no description".format(kind, cpath))
            if child_desc:
                out.append(mdx_escape(child_desc))
                out.append("")
            gen_object_table(out, child, cpath, kind, report)
            gen_nested_sections(out, child, cpath, kind, report)


# ---------------------------------------------------------------------------
# Helm values
# ---------------------------------------------------------------------------

def is_commented_yaml(line):
    """A comment line that is a commented-out YAML key (an example, not a
    description), e.g. `# runAsUser: 65532`."""
    m = re.match(r"^([A-Za-z_][\w.-]*):(?:\s+(.*))?$", line)
    if not m:
        return False
    value = (m.group(2) or "").strip()
    return " " not in value


def parse_values(path):
    """Line-based parser of values.yaml: rows of (path, value, comment, idx).

    path is the list of key names (list items add a "[*]" entry); idx is the
    1-based position of the list item for rows that belong to one (else 0).
    """
    rows = []
    pending = []  # comment lines accumulated
    stack = []  # (indent, key, item_index)
    item_counters = {}
    with open(path) as fh:
        lines = fh.readlines()
    i = 0
    while i < len(lines):
        raw = lines[i].rstrip("\n")
        if not raw.strip():
            pending = []
            i += 1
            continue
        indent = len(raw) - len(raw.lstrip(" "))
        stripped = raw.strip()
        if stripped.startswith("#"):
            line = stripped.lstrip("#").strip()
            if is_commented_yaml(line):
                pending = []
            else:
                pending.append(line)
            i += 1
            continue
        if stripped == "-" or stripped.startswith("- "):
            rest = stripped[1:].strip()
            while stack and stack[-1][0] >= indent:
                stack.pop()
            parent = tuple((k, idx) for _i, k, idx in stack)
            item_counters[parent] = item_counters.get(parent, 0) + 1
            idx = item_counters[parent]
            stack.append((indent, "[*]", idx))
            if rest:
                km = re.match(r"^([A-Za-z_][\w-]*):(?:\s+(.*))?$", rest)
                if km:
                    stack.append((indent + 2, km.group(1), 0))
                    rows.append((list(stack), (km.group(2) or "").strip(), pending[:], idx))
                else:
                    rows.append((list(stack), rest, pending[:], idx))
            else:
                rows.append((list(stack), "", pending[:], idx))
            pending = []
            i += 1
            continue
        m = re.match(r"^([A-Za-z_][\w.-]*):(?:\s+(.*))?$", stripped)
        if not m:
            i += 1
            continue
        key = m.group(1)
        value = (m.group(2) or "").strip()
        while stack and stack[-1][0] >= indent:
            stack.pop()
        stack.append((indent, key, 0))
        rows.append((list(stack), value, pending[:], 0))
        pending = []
        i += 1
    return rows


def helm_path(stack):
    """Render a value path, numbering list items (0-based, as in Helm --set).

    stack is a list of (indent, key, item_index) tuples; each "[*]" entry
    carries the 1-based index of its own list item.
    """
    parts = []
    for _indent, key, idx in stack:
        if key == "[*]":
            suffix = "[{}]".format(idx - 1)
            if parts:
                parts[-1] = parts[-1] + suffix
            else:
                parts.append(suffix)
        else:
            parts.append(key)
    return ".".join(parts)


def gen_helm_values(report):
    path = os.path.join(ROOT, "charts", "kubeadp", "values.yaml")
    rows = parse_values(path)

    groups = {}
    order = []
    for path_list, value, comment, idx in rows:
        if not path_list:
            continue
        top = path_list[0][1]
        if top not in groups:
            groups[top] = []
            order.append(top)
        groups[top].append((path_list, value, comment, idx))

    out = []
    out.append("# Helm values\n")
    out.append("Reference for all values of the `kubeadp` Helm chart, generated from `charts/kubeadp/values.yaml`.\n")

    for top in order:
        group = groups[top]
        out.append("## {}\n".format(top))
        first_comment = group[0][2]
        if first_comment:
            out.append(mdx_escape(" ".join(first_comment)))
            out.append("")
        out.append("| Value | Default | Description |")
        out.append("|---|---|---|")
        for path_list, value, comment, _idx in group:
            if len(path_list) == 1:
                continue  # the top-level key itself
            if not value and not comment:
                continue  # plain list/map container without its own note
            path_str = helm_path(path_list)
            desc = " ".join(comment) if comment else ""
            default = value
            if default == "":
                default = "—"
            else:
                default = "`{}`".format(default)
            out.append("| `{}` | {} | {} |".format(path_str, table_text(default), table_text(mdx_escape(desc)) or "—"))
    return "\n".join(out) + "\n"


# ---------------------------------------------------------------------------
# REST API
# ---------------------------------------------------------------------------

def parse_authz(path):
    with open(path) as fh:
        text = fh.read()
    rules = []
    for m in re.finditer(
        r"\{Method:\s*http\.Method(\w+),\s*Pattern:\s*\"([^\"]*)\",\s*Resource:\s*\"([^\"]*)\",\s*Verb:\s*\"([^\"]*)\"(?:,\s*Subresource:\s*\"([^\"]*)\")?\}",
        text,
    ):
        method, pattern, resource, verb, sub = m.groups()
        rules.append(
            {
                "method": method,
                "pattern": pattern,
                "resource": resource,
                "verb": verb,
                "subresource": sub or "",
            }
        )
    return rules


METHOD_ORDER = {"Get": 0, "Post": 1, "Put": 2, "Patch": 3, "Delete": 4}


def gen_rest_api(report):
    path = os.path.join(ROOT, "internal", "server", "authz.go")
    rules = parse_authz(path)
    if not rules:
        raise RuntimeError("no AuthzRule entries parsed from {}".format(path))

    groups = {}
    order = []
    for r in rules:
        if r["resource"] not in groups:
            groups[r["resource"]] = []
            order.append(r["resource"])
        groups[r["resource"]].append(r)

    out = []
    out.append("# REST API\n")
    out.append("Reference for every route of the kubeadp server REST API, generated from the route authorization table in `internal/server/authz.go`. Every route requires the listed permission on `kubeadp.io` resources (checked with a SubjectAccessReview; the server acts as the caller).\n")

    for res in order:
        out.append("## {}\n".format(res))
        rows = sorted(groups[res], key=lambda r: (METHOD_ORDER.get(r["method"], 9), r["pattern"]))
        out.append("| Method | Path | Permission |")
        out.append("|---|---|---|")
        for r in rows:
            if r["subresource"]:
                perm = "`{}` on `{}` (subresource `{}`)".format(r["verb"], r["resource"], r["subresource"])
            else:
                perm = "`{}` on `{}`".format(r["verb"], r["resource"])
            out.append("| {} | `{}` | {} |".format(r["method"].upper(), r["pattern"], perm))

    out.append("## Notes\n")
    out.append("- `/api/v1/info` and `/api/v1/features` require authentication but no RBAC permission.")
    out.append("- The A2A mesh routes `POST /api/v1/a2a/v1/{directory,messages,audit,read}` are called with the Agent's projected service account token and are authorized by the `A2APolicy` mesh rules, not by the table.")
    return "\n".join(out) + "\n"


# ---------------------------------------------------------------------------
# Command line reference (parsed from the clap definitions)
# ---------------------------------------------------------------------------

CLIPARSE_FILES = [
    "src/kubeadp-agent/src/cli/kubeadp_cli.rs",
    "src/kubeadp-agent/src/core/args.rs",
    "src/kubeadp-agent/src/cli/cluster.rs",
]

VALUE_ENUMS = {
    "OutputFormat": ["table", "wide", "json", "yaml", "name"],
    "HindsightFlag": ["on", "off"],
    "CompactFlag": ["on", "off"],
}


def rust_item_defs(path):
    """Yield (name, kind, doc, body_lines) for every pub struct/enum in path."""
    with open(path) as fh:
        lines = fh.readlines()
    i = 0
    n = len(lines)
    while i < n:
        line = lines[i]
        m = re.match(r"^pub (struct|enum) (\w+)", line)
        if not m:
            i += 1
            continue
        kind = m.group(1)
        name = m.group(2)
        # collect contiguous doc comments directly above
        j = i - 1
        doc = []
        while j >= 0 and lines[j].strip().startswith("///"):
            doc.append(lines[j].strip()[3:].lstrip())
            j -= 1
        doc.reverse()
        # find the body opening brace: it must be on the declaration line or
        # within the attribute lines directly after it
        k = i
        body_start = None
        while k < n and k - i <= 8:
            s = lines[k].strip()
            if "{" in s:
                body_start = k
                break
            if s and not s.startswith("#") and not s.startswith("///"):
                break  # e.g. "pub struct Foo(pub i32);" has no body here
            k += 1
        if body_start is None:
            i += 1
            continue
        depth = 0
        k = body_start
        while k < n:
            depth += lines[k].count("{") - lines[k].count("}")
            k += 1
            if depth == 0:
                break
        body = lines[body_start + 1 : k - 1]
        yield name, kind, doc, body
        i = k


def extract_attrs(text):
    """Parse `#[arg(...)]` / `#[command(...)]` attributes from text."""
    attrs = {}
    for m in re.finditer(r"#\[(\w+)(\((?:[^()]*|\([^()]*\))*\))?\]", text):
        key = m.group(1)
        args = m.group(2) or ""
        kv = {}
        # split on top-level commas
        parts = []
        depth = 0
        cur = ""
        for ch in args.strip("()"):
            if ch == "(":
                depth += 1
            elif ch == ")":
                depth -= 1
            if ch == "," and depth == 0:
                parts.append(cur)
                cur = ""
            else:
                cur += ch
        if cur.strip():
            parts.append(cur)
        for part in parts:
            part = part.strip()
            if not part:
                continue
            if "=" in part:
                kk, vv = part.split("=", 1)
                kv[kk.strip()] = vv.strip().strip('"').strip("'")
            else:
                kv[part] = True
        base = key
        c = 2
        while base in attrs:
            base = "{}{}".format(key, c)
            c += 1
        attrs[base] = kv
    return attrs


def parse_fields(body):
    """Parse the body lines of a struct/enum into an ordered list of fields."""
    fields = []
    i = 0
    n = len(body)
    pending_doc = []
    pending_attrs = {}
    while i < n:
        raw = body[i].strip()
        if raw.startswith("///"):
            pending_doc.append(raw[3:].lstrip())
            i += 1
            continue
        if raw.startswith("#["):
            attr_text = raw
            depth = attr_text.count("[") - attr_text.count("]")
            j = i
            while depth > 0 and j + 1 < n:
                j += 1
                attr_text += " " + body[j].strip()
                depth += body[j].count("[") - body[j].count("]")
            pending_attrs.update(extract_attrs(attr_text))
            i += j - i + 1
            continue
        if not raw:
            pending_doc = []
            pending_attrs = {}
            i += 1
            continue
        if re.match(r"^[A-Z]\w*,?$", raw):
            fields.append({"doc": pending_doc, "attrs": pending_attrs, "name": raw.rstrip(","), "type": None, "kind": "unit"})
            pending_doc, pending_attrs = [], {}
            i += 1
            continue
        tm = re.match(r"^([A-Z]\w*)\s*\(\s*([^)]*)\s*\),?$", raw)
        if tm:
            fields.append({"doc": pending_doc, "attrs": pending_attrs, "name": tm.group(1), "type": tm.group(2), "kind": "tuple"})
            pending_doc, pending_attrs = [], {}
            i += 1
            continue
        sm = re.match(r"^([A-Z]\w*)\s*\{([^}]*)\}\s*,?\s*$", raw)
        if sm:
            # single-line braced variant: Name { a: T, b: T },
            sub = []
            inner = sm.group(2).strip()
            if inner:
                for chunk in inner.split(","):
                    chunk = chunk.strip()
                    if re.match(r"^[a-z]\w*:\s*[^,]+", chunk):
                        fm = re.match(r"^([a-z]\w*):\s*([^,]+?)\s*$", chunk)
                        if fm:
                            sub.append({"doc": [], "attrs": {}, "name": fm.group(1), "type": fm.group(2), "kind": "field"})
            fields.append({"doc": pending_doc, "attrs": pending_attrs, "name": sm.group(1), "type": None, "kind": "braced", "sub": sub})
            pending_doc, pending_attrs = [], {}
            i += 1
            continue
        if re.match(r"^[A-Z]\w*\s*\{$", raw):
            # braced variant: collect until matching close
            sub = []
            depth = 1
            i += 1
            while i < n and depth > 0:
                s = body[i]
                opens, closes = s.count("{"), s.count("}")
                if depth + opens - closes <= 0:
                    depth = 0
                    break
                depth += opens - closes
                sub.append(s.strip())
                i += 1
            fields.append({"doc": pending_doc, "attrs": pending_attrs, "name": raw.rstrip(" {").strip(), "type": None, "kind": "braced", "sub": parse_fields(sub)})
            pending_doc, pending_attrs = [], {}
            i += 1
            continue
        field_line = re.sub(r"^pub\s+", "", raw)
        if re.match(r"^[a-z]\w*:\s*\S+", field_line):
            mm = re.match(r"^([a-z]\w*):\s*([^,]+?)\s*,?\s*$", field_line)
            if mm:
                fields.append({"doc": pending_doc, "attrs": pending_attrs, "name": mm.group(1), "type": mm.group(2), "kind": "field"})
                pending_doc, pending_attrs = [], {}
                i += 1
                continue
        # skip anything else
        pending_doc, pending_attrs = [], {}
        i += 1
    return fields


def unwrap_type(t):
    """Reduce a Rust type to the definition name it refers to."""
    t = (t or "").strip()
    if t.startswith("Box<") and t.endswith(">"):
        t = t[4:-1].strip()
    return t.split("<")[0].strip()


def inner_generic(ftype):
    """Inner type of an Option<T>/Vec<T> style field, else the type itself."""
    t = (ftype or "").strip()
    if "<" in t and t.endswith(">"):
        t = t.split("<", 1)[1].rsplit(">", 1)[0].strip()
    return t


def parse_attrs(f):
    """Flatten the field's arg/command attributes into one dict."""
    attrs = {}
    for key, kv in f.get("attrs", {}).items():
        if key.startswith("arg") or key.startswith("command") or key.startswith("value"):
            attrs.update(kv)
    return attrs


def collect_cli_defs():
    """name -> (kind, doc, fields)"""
    defs = {}
    for path in CLIPARSE_FILES:
        full = os.path.join(ROOT, path)
        for name, kind, doc, body in rust_item_defs(full):
            defs[name] = (kind, doc, parse_fields(body))
    return defs


def flag_spec(f):
    """Render one CLI option from a parsed field. Returns dict or None."""
    a = parse_attrs(f)
    if a.get("skip") is True or a.get("skip") == "true":
        return None
    name = f["name"]
    ftype = (f["type"] or "").strip()
    inner_type = inner_generic(ftype)
    long_ = a.get("long")
    short = a.get("short")
    if long_ in (True, "true"):
        long_ = name.replace("_", "-")
    if short in (True, "true"):
        # clap derives the short flag from the first letter of the long name
        short = (long_ or name.replace("_", "-")).lower()[:1]
    display_name = a.get("value_name") or (long_ or name).upper()
    if display_name.startswith("<") and display_name.endswith(">"):
        # value_name already carries the angle brackets (e.g. "<on|off>")
        display_name = display_name[1:-1]
    if not long_ and not short:
        return {
            "name": "<{}>".format(display_name.replace("_", "-")),
            "default": "",
            "desc": " ".join(f.get("doc", [])),
        }
    is_flag = ftype == "bool" or a.get("action") == "ArgAction::SetTrue"
    if long_:
        label = "--{}".format(long_)
        if short:
            label = "-{}, ".format(short) + label
        if not is_flag:
            label += " <{}>".format(display_name.replace("_", "-"))
    else:
        label = "-{}".format(short)
    default = ""
    if "default_value" in a:
        default = a["default_value"]
    elif "default_value_t" in a:
        dv = a["default_value_t"]
        default = re.sub(r"^\w+::", "", dv)
    possible = ""
    if "value_parser" in a:
        vm = re.search(r"PossibleValuesParser::new\(\[([^\]]*)\]\)", a["value_parser"])
        if vm:
            possible = ", ".join(v.strip().strip('"') for v in vm.group(1).split(","))
    elif inner_type in VALUE_ENUMS:
        # clap derives the possible values from a ValueEnum type
        possible = ", ".join(VALUE_ENUMS[inner_type])
    notes = []
    if "required_unless_present" in a:
        notes.append("required unless `--{}` is set".format(a["required_unless_present"].replace("_", "-")))
    elif a.get("required") in (True, "true") and ftype.startswith("Option"):
        notes.append("required")
    if "conflicts_with" in a:
        notes.append("cannot be combined with `--{}`".format(a["conflicts_with"].replace("_", "-")))
    if possible:
        notes.append("one of: {}".format(possible))
    desc = " ".join(f.get("doc", []))
    if notes:
        desc = (desc + " " if desc else "") + " ".join(notes)
    return {"name": label, "default": default, "desc": desc}


def collect_specs(fields, defs, seen):
    """Flatten a list of parsed fields into CLI option specs."""
    specs = []
    for f in fields:
        a = parse_attrs(f)
        if a.get("skip") is True or a.get("skip") == "true":
            continue
        if a.get("flatten"):
            tname = unwrap_type(f.get("type"))
            if tname in defs and tname not in seen:
                specs.extend(collect_specs(defs[tname][2], defs, seen | {tname}))
            continue
        if a.get("subcommand"):
            continue
        spec = flag_spec(f)
        if spec:
            specs.append(spec)
    return specs


def render_args_table(specs):
    if not specs:
        return ""
    lines = ["| Option | Default | Description |", "|---|---|---|"]
    for s in specs:
        lines.append("| `{}` | {} | {} |".format(
            table_text(s["name"]),
            table_text("`{}`".format(s["default"].strip("`"))) if s["default"] else "—",
            table_text(mdx_escape(s["desc"])) or "—",
        ))
    return "\n".join(lines)


def nested_subcommand_fields(fields):
    """Find subcommand enum fields among a list of fields (incl. flattened)."""
    subs = []
    for f in fields:
        a = parse_attrs(f)
        if a.get("subcommand"):
            subs.append(unwrap_type(f.get("type")))
    return subs


def to_kebab(name):
    """Clap derive renames variant names to kebab-case."""
    s = re.sub(r"(?<=[a-z0-9])(?=[A-Z])", "-", name)
    s = re.sub(r"(?<=[A-Z])(?=[A-Z][a-z])", "-", s)
    return s.lower()


def render_command_tree(top_fields, defs, out, prefix, depth):
    for f in top_fields:
        word = to_kebab(f["name"])
        cmd = prefix + [word]
        out.append("#" * (depth + 2) + " {}\n".format(" ".join(cmd)))
        if f.get("doc"):
            out.append(mdx_escape(" ".join(f["doc"])))
            out.append("")
        if f["kind"] == "braced" and f["sub"]:
            specs = collect_specs(f["sub"], defs, set())
            table = render_args_table(specs)
            if table:
                out.append(table)
                out.append("")
        elif f["kind"] == "tuple" and f.get("type"):
            tname = f["type"].split("<")[0].strip()
            if tname in defs:
                table = render_args_table(collect_specs(defs[tname][2], defs, {tname}))
                if table:
                    out.append(table)
                    out.append("")
        for tname in nested_subcommand_fields(f["sub"] if f["kind"] == "braced" else []):
            if tname in defs:
                render_command_tree(defs[tname][2], defs, out, cmd, depth + 1)


def gen_cli(report):
    defs = collect_cli_defs()
    out = []
    out.append("# Command line\n")
    out.append("Reference for the `kubeadp-cli` commands, generated from the command definitions in `src/kubeadp-agent`. The CLI is bundled with the Agent image and also available standalone.\n")
    out.append("```\nkubeadp-cli [GLOBAL OPTIONS] <command> [OPTIONS] <arguments>\n```")
    out.append("")

    root = defs.get("KubeadpCli")
    if not root:
        raise RuntimeError("KubeadpCli definition not found")
    out.append("## Global options\n")
    out.append("Available on every command.\n")
    root_fields = [f for f in root[2] if not parse_attrs(f).get("subcommand")]
    table = render_args_table(collect_specs(root_fields, defs, set()))
    if table:
        out.append(table)
        out.append("")

    top = defs.get("TopCommand")
    if not top:
        raise RuntimeError("TopCommand definition not found")
    out.append("## Commands\n")
    body = []
    render_command_tree(top[2], defs, body, [], 0)
    out.append("\n".join(body))
    return "\n".join(out) + "\n"


# ---------------------------------------------------------------------------
# Redirects from the old documentation layout
# ---------------------------------------------------------------------------

REDIRECTS = [
    ("getting-started", "quick-start"),
    ("setting-up-agent", "operator-guide/agents"),
    ("architecture", "concepts/architecture"),
    ("security", "concepts/security-model"),
        ("features", "overview"),
    ("cli", "user-guide/command-line"),
    ("features/index", "overview"),
    ("features/agent-configuration", "operator-guide/agents"),
    ("features/agent-roles", "operator-guide/agents"),
    ("features/agent-templates", "operator-guide/templates-and-defaults"),
    ("features/compaction", "operator-guide/compaction"),
    ("features/concurrency-quota", "operator-guide/capacity-and-quota"),
    ("features/context-system", "user-guide/contexts-and-instructions"),
    ("features/cronjob", "user-guide/cron-jobs"),
    ("features/engine-setup", "operator-guide/engines-and-models"),
    ("features/enterprise", "operator-guide/plan"),
    ("features/git-auto-sync", "user-guide/contexts-and-instructions"),
    ("features/job-actions", "user-guide/job-actions"),
    ("features/job-cleanup", "operator-guide/storage-and-cleanup"),
    ("features/job-session", "user-guide/follow-a-job"),
    ("features/job-stop", "user-guide/job-actions"),
    ("features/job-timeout", "user-guide/jobs"),
    ("features/live-agents", "operator-guide/agents"),
    ("features/logs", "user-guide/follow-a-job"),
    ("features/multi-ai", "operator-guide/engines-and-models"),
    ("features/observability", "operator-guide/monitoring"),
    ("features/persistence", "operator-guide/storage-and-cleanup"),
    ("features/plugins", "recipes/plugins"),
    ("features/pod-configuration", "operator-guide/sandbox-and-pod-security"),
    ("features/projects", "operator-guide/projects-and-teams"),
    ("features/session-terminal", "user-guide/sessions"),
    ("features/share-link", "user-guide/share-links"),
    ("features/skills", "user-guide/skills-mcp-credentials"),
    ("features/task-tracker", "operator-guide/monitoring"),
    ("features/teams", "operator-guide/projects-and-teams"),
    ("operations/releasing", "releases/releasing"),
    ("operations/state-truth", "concepts/job-lifecycle"),
    ("operations/troubleshooting", "operator-guide/troubleshooting"),
    ("operations/upgrading", "operator-guide/upgrade"),
    ("operations/upgrading-2026.12.1", "operator-guide/upgrade-2026.12.1"),
    ("operations/upgrading-2026.12.2", "operator-guide/upgrade-2026.12.2"),
    ("use-cases/index", "overview"),
    ("use-cases/agent-plugins", "recipes/plugins"),
    ("use-cases/agent-share-link", "user-guide/share-links"),
    ("use-cases/docker-in-docker", "recipes/docker-in-docker"),
    ("use-cases/vscode-in-browser", "recipes/editor-in-browser"),
]


def gen_redirects():
    base_url = "/kubeadp"
    entries = []
    for old, new in REDIRECTS:
        target = base_url + "/docs/" + new
        path = os.path.join(STATIC, "docs", old, "index.html")
        html = (
            "<!doctype html>\n"
            '<html lang="en">\n'
            "  <head>\n"
            '    <meta charset="utf-8" />\n'
            '    <meta http-equiv="refresh" content="0; url={}" />\n'
            "    <title>Moved</title>\n"
            "  </head>\n"
            "  <body>\n"
            '    <p>This page has moved to <a href="{}">{}</a>.</p>\n'
            "  </body>\n"
            "</html>\n"
        ).format(target, target, target)
        entries.append((path, html))
    return entries


# ---------------------------------------------------------------------------
# main
# ---------------------------------------------------------------------------

def generate_all():
    """Return ({absolute_path: content}, report_lines)."""
    report = []
    files = {}
    for kind in sorted(KIND_FILES):
        page = gen_crd_page(kind, report)
        files[os.path.join(DOCS_REF, "resources", KIND_PAGE[kind] + ".md")] = page
    files[os.path.join(DOCS_REF, "helm-values.md")] = gen_helm_values(report)
    files[os.path.join(DOCS_REF, "rest-api.md")] = gen_rest_api(report)
    files[os.path.join(DOCS_REF, "command-line.md")] = gen_cli(report)
    for path, html in gen_redirects():
        files[path] = html
    return files, report


def main():
    check = "--check" in sys.argv
    files, report = generate_all()

    problems = 0
    for path, content in sorted(files.items()):
        if check:
            if os.path.exists(path):
                with open(path) as fh:
                    existing = fh.read()
                if existing != content:
                    print("DIFFERS: {}".format(rel(path)))
                    problems += 1
            else:
                print("MISSING: {}".format(rel(path)))
                problems += 1
        else:
            os.makedirs(os.path.dirname(path), exist_ok=True)
            with open(path, "w") as fh:
                fh.write(content)
            print("wrote {}".format(rel(path)))

    for line in report:
        print("REPORT: {}".format(line))

    if check and problems:
        print("\n{} generated file(s) out of date; run: python3 hack/gen-docs.py".format(problems))
        return 1
    if check:
        print("generated docs are up to date")
    return 0


if __name__ == "__main__":
    sys.exit(main())
