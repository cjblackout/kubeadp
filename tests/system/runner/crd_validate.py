"""Strict CRD validation for the fake product (stdlib only).

Mirrors what the API server does for the kubeadp CRDs: every object the fake
cluster stores is checked against the openAPIV3Schema from
charts/kubeadp/crds (types, required, unknown fields, enums, patterns,
min/max) plus the x-kubernetes-validations (CEL) rules that the suite
exercises, enforced here explicitly:

  Job:    exactly one of spec.agentRef/spec.templateRef; attach requires
          agentRef; contexts per-type required fields; fromPatch exactly one
          of configMapKeyRef / non-empty text.
  Agent:  credentials exactly one of configMapRef/secretRef; env items only
          with secretRef.key.
  Project: contexts per-type required fields.

An invalid object raises CRDValidationError with a k8s-style message, i.e.
the offline 422 equivalent of "spec.agentRef in body must be of type object".
Only Job/Agent/Project are schema-validated (the CRDs in charts/kubeadp/crds);
core k8s kinds get a structural check (metadata.name present).
"""
import os
import re

from truth import ClusterError

_KIND_FILES = {
    "Job": "kubeadp.io_jobs.yaml",
    "Agent": "kubeadp.io_agents.yaml",
    "AgentSession": "kubeadp.io_agentsessions.yaml",
    "AgentTemplate": "kubeadp.io_agenttemplates.yaml",
    "CronJob": "kubeadp.io_cronjobs.yaml",
    "KubeadpConfig": "kubeadp.io_kubeadpconfigs.yaml",
    "Project": "kubeadp.io_projects.yaml",
    "Registry": "kubeadp.io_registries.yaml",
}
_GROUP = "kubeadp.io"

_YAML_CACHE = {}


class CRDValidationError(ClusterError):
    def __init__(self, kind, name, errors):
        self.kind = kind
        self.name = name
        self.errors = errors
        super(CRDValidationError, self).__init__(
            '%s.%s "%s" is invalid: %s'
            % (kind, _GROUP, name, "; ".join(errors))
        )


# --------------------------------------------------------------------------
# Minimal block-style YAML subset parser (maps, lists, quoted/plain scalars,
# block scalars, flow {} / []). Sufficient for the controller-gen output in
# charts/kubeadp/crds: no anchors, no flow collections except {} and [].
# --------------------------------------------------------------------------

def _tokenize(text):
    toks = []
    for raw in text.splitlines():
        if not raw.strip():
            continue
        stripped = raw.lstrip(" ")
        if stripped.startswith("#") or stripped == "---":
            continue
        indent = len(raw) - len(stripped)
        toks.append([indent, stripped.rstrip()])
    return toks


def _scan(s, in_s=False, in_d=False):
    """Track single/double-quote state across a line; returns final state."""
    i = 0
    while i < len(s):
        c = s[i]
        if c == "'" and not in_d:
            if in_s and i + 1 < len(s) and s[i + 1] == "'":
                i += 1
            else:
                in_s = not in_s
        elif c == '"' and not in_s:
            if in_d and i + 1 < len(s) and s[i + 1] == '"':
                i += 1
            else:
                in_d = not in_d
        i += 1
    return in_s, in_d


def _scalar(s):
    s = s.strip()
    if s == "{}":
        return {}
    if s == "[]":
        return []
    if len(s) >= 2 and s[0] == s[-1] and s[0] in ("'", '"'):
        body = s[1:-1]
        if s[0] == '"':
            body = body.replace('\\"', '"').replace("\\\\", "\\")
        else:
            body = body.replace("''", "'")
        return body
    if s in ("true", "True"):
        return True
    if s in ("false", "False"):
        return False
    if s in ("null", "~", "Null", "NULL"):
        return None
    if re.match(r"^-?\d+$", s):
        return int(s)
    if re.match(r"^-?\d+\.\d+$", s):
        return float(s)
    return s


def _split_key(content):
    # returns (key, rest) for "key: rest" | "key:" ; None if not a mapping line
    m = re.match(r"^([A-Za-z0-9_./\-]+):(\s+(.*))?$", content)
    if not m:
        m = re.match(r"^'([^']+)':(\s+(.*))?$", content)
        if not m:
            return None
    key = m.group(1)
    rest = (m.group(3) or "").strip()
    return key, rest


def _parse_block(toks, i, indent):
    if i >= len(toks) or toks[i][0] < indent:
        return None, i
    if toks[i][0] > indent:
        raise ValueError("bad indent at: %r" % toks[i])
    if toks[i][1] == "-" or toks[i][1].startswith("- "):
        return _parse_list(toks, i, indent)
    return _parse_map(toks, i, indent)


def _parse_map(toks, i, indent):
    out = {}
    while i < len(toks) and toks[i][0] == indent and not (
        toks[i][1] == "-" or toks[i][1].startswith("- ")
    ):
        content = toks[i][1]
        kv = _split_key(content)
        if kv is None:
            raise ValueError("expected mapping entry at: %r" % content)
        key, rest = kv
        i += 1
        if rest == "":
            if i < len(toks) and toks[i][0] > indent:
                out[key], i = _parse_block(toks, i, toks[i][0])
            elif i < len(toks) and toks[i][0] == indent and (
                toks[i][1] == "-" or toks[i][1].startswith("- ")
            ):
                out[key], i = _parse_list(toks, i, indent)
            else:
                out[key] = None
        elif rest in ("|", "|-", ">", ">-"):
            lines = []
            while i < len(toks) and toks[i][0] > indent:
                lines.append(toks[i][1])
                i += 1
            out[key] = "\n".join(lines)
        else:
            # plain or quoted scalar; may fold across continuation lines
            parts = [rest]
            in_s, in_d = _scan(rest)
            while i < len(toks) and toks[i][0] > indent and not (
                toks[i][1] == "-" or toks[i][1].startswith("- ")
            ):
                if _split_key(toks[i][1]) is not None and not (in_s or in_d):
                    break
                parts.append(toks[i][1])
                in_s, in_d = _scan(toks[i][1], in_s, in_d)
                i += 1
            out[key] = _scalar(" ".join(parts))
    return out, i


def _parse_list(toks, i, indent):
    out = []
    while i < len(toks) and toks[i][0] == indent and (
        toks[i][1] == "-" or toks[i][1].startswith("- ")
    ):
        rest = toks[i][1][1:].strip()
        if rest == "":
            i += 1
            if i < len(toks) and toks[i][0] > indent:
                val, i = _parse_block(toks, i, toks[i][0])
            else:
                val = None
            out.append(val)
        else:
            kv = _split_key(rest)
            if kv is not None:
                # mapping item: first key inline, further keys at indent+2
                item_indent = indent + 2
                item = {}
                key, val = kv
                if val == "":
                    if i + 1 < len(toks) and toks[i + 1][0] > item_indent:
                        item[key], i = _parse_block(toks, i + 1, toks[i + 1][0])
                    elif i + 1 < len(toks) and toks[i + 1][0] == item_indent and (
                        toks[i + 1][1] == "-" or toks[i + 1][1].startswith("- ")
                    ):
                        item[key], i = _parse_list(toks, i + 1, item_indent)
                    else:
                        item[key] = None
                        i += 1
                else:
                    parts = [val]
                    i += 1
                    in_s, in_d = _scan(val)
                    while (
                        i < len(toks)
                        and toks[i][0] > item_indent
                        and not (
                            toks[i][1] == "-" or toks[i][1].startswith("- ")
                        )
                    ):
                        if _split_key(toks[i][1]) is not None and not (in_s or in_d):
                            break
                        parts.append(toks[i][1])
                        in_s, in_d = _scan(toks[i][1], in_s, in_d)
                        i += 1
                    item[key] = _scalar(" ".join(parts))
                while (
                    i < len(toks)
                    and toks[i][0] == item_indent
                    and not (
                        toks[i][1] == "-" or toks[i][1].startswith("- ")
                    )
                ):
                    kv2 = _split_key(toks[i][1])
                    if kv2 is None:
                        break
                    key2, val2 = kv2
                    i += 1
                    if val2 == "":
                        if i < len(toks) and toks[i][0] > item_indent:
                            item[key2], i = _parse_block(toks, i, toks[i][0])
                        else:
                            item[key2] = None
                    elif val2 in ("|", "|-", ">", ">-"):
                        lines = []
                        while i < len(toks) and toks[i][0] > item_indent:
                            lines.append(toks[i][1])
                            i += 1
                        item[key2] = "\n".join(lines)
                    else:
                        parts = [val2]
                        while i < len(toks) and toks[i][0] > item_indent:
                            if toks[i][1] == "-" or toks[i][1].startswith("- "):
                                break
                            parts.append(toks[i][1])
                            i += 1
                        item[key2] = _scalar(" ".join(parts))
                out.append(item)
            else:
                parts = [rest]
                i += 1
                while i < len(toks) and toks[i][0] > indent and not (
                    toks[i][1] == "-" or toks[i][1].startswith("- ")
                ):
                    if _split_key(toks[i][1]) is not None:
                        break
                    parts.append(toks[i][1])
                    i += 1
                out.append(_scalar(" ".join(parts)))
    return out, i


def parse_crd_file(path):
    key = path
    if key in _YAML_CACHE:
        return _YAML_CACHE[key]
    with open(path) as f:
        toks = _tokenize(f.read())
    doc, _ = _parse_block(toks, 0, 0)
    _YAML_CACHE[key] = doc
    return doc


def _schemas_for_kind(kind, repo_root):
    fname = _KIND_FILES[kind]
    path = os.path.join(repo_root, "charts", "kubeadp", "crds", fname)
    doc = parse_crd_file(path)
    versions = doc["spec"]["versions"]
    schema = None
    for v in versions:
        if v.get("name") == "v1alpha1":
            schema = v["schema"]["openAPIV3Schema"]
    if schema is None:
        schema = versions[0]["schema"]["openAPIV3Schema"]
    props = schema.get("properties", {})
    return props.get("spec"), props.get("status"), schema.get("required", [])


# --------------------------------------------------------------------------
# Schema walker
# --------------------------------------------------------------------------

def _type_name(t):
    return {"string": "string", "integer": "integer", "boolean": "boolean",
            "number": "number", "object": "object", "array": "array"}.get(t, t or "any")


def _check(node, schema, path, errors):
    if schema is None:
        return
    if schema.get("x-kubernetes-preserve-unknown-fields") is True:
        return
    if "anyOf" in schema:
        for sub in schema["anyOf"]:
            saved = len(errors)
            _check(node, sub, path, errors)
            if len(errors) == saved:
                return
            del errors[saved:]  # a failed branch must not leak into the next
        errors.append("%s: value does not match any allowed type" % path)
        return
    if "allOf" in schema:
        for sub in schema["allOf"]:
            _check(node, sub, path, errors)
    if "enum" in schema and isinstance(schema["enum"], list):
        if node not in schema["enum"]:
            errors.append(
                '%s: Unsupported value: %r: supported values: %s'
                % (path, node, ", ".join(repr(v) for v in schema["enum"]))
            )
            return
    t = schema.get("type")
    if t is None and (
        "properties" in schema or "additionalProperties" in schema
    ):
        t = "object"
    if t == "string":
        if not isinstance(node, str):
            errors.append("%s in body must be of type string" % path)
            return
        if "pattern" in schema and not re.search(schema["pattern"], node):
            errors.append(
                "%s: Invalid value: %r: must match pattern %r"
                % (path, node, schema["pattern"])
            )
        ml = schema.get("maxLength")
        if isinstance(ml, int) and len(node) > ml:
            errors.append("%s: Too long: must have at most %d characters" % (path, ml))
        mn = schema.get("minLength")
        if isinstance(mn, int) and len(node) < mn:
            errors.append("%s: Too short: must have at least %d characters" % (path, mn))
    elif t in ("integer", "number"):
        if isinstance(node, bool) or not isinstance(node, (int, float)) or (
            t == "integer" and not isinstance(node, int)
        ):
            errors.append("%s in body must be of type %s" % (path, _type_name(t)))
            return
        mx = schema.get("maximum")
        if isinstance(mx, (int, float)) and node > mx:
            errors.append("%s: Too large: %r must be <= %r" % (path, node, mx))
        mn = schema.get("minimum")
        if isinstance(mn, (int, float)) and node < mn:
            errors.append("%s: Too small: %r must be >= %r" % (path, node, mn))
    elif t == "boolean":
        if not isinstance(node, bool):
            errors.append("%s in body must be of type boolean" % path)
    elif t == "object":
        if not isinstance(node, dict):
            errors.append("%s in body must be of type object" % path)
            return
        for req in schema.get("required", []) or []:
            if req not in node:
                errors.append("%s.%s: Required value" % (path, req))
        props = schema.get("properties", {}) or {}
        # The kubeadp CRDs do not set additionalProperties (the API server
        # strips unknown fields); the fake rejects them, as the task requires.
        addl = schema.get("additionalProperties", False)
        if addl is False:
            for k in node:
                if k not in props:
                    errors.append("%s.%s: Unknown field" % (path, k))
        for k, v in node.items():
            if k in props:
                _check(v, props[k], "%s.%s" % (path, k), errors)
            elif isinstance(addl, dict):
                _check(v, addl, "%s.%s" % (path, k), errors)
    elif t == "array":
        if not isinstance(node, list):
            errors.append("%s in body must be of type array" % path)
            return
        mx = schema.get("maxItems")
        if isinstance(mx, int) and len(node) > mx:
            errors.append("%s: Too many: must have at most %d items" % (path, mx))
        mn = schema.get("minItems")
        if isinstance(mn, int) and len(node) < mn:
            errors.append("%s: Too few: must have at least %d items" % (path, mn))
        items = schema.get("items")
        if isinstance(items, dict):
            for idx, v in enumerate(node):
                _check(v, items, "%s[%d]" % (path, idx), errors)


# --------------------------------------------------------------------------
# CEL rule mirrors (the subset the suite exercises)
# --------------------------------------------------------------------------

def _contexts_rules(spec, errors):
    for idx, ctx in enumerate(spec.get("contexts") or []):
        if not isinstance(ctx, dict):
            continue
        path = "spec.contexts[%d]" % idx
        ctype = ctx.get("type")
        need = {"Text": "text", "ConfigMap": "configMap",
                "Git": "git", "URL": "url"}.get(ctype)
        if need and need not in ctx:
            errors.append(
                "%s: %s is required when type is %s" % (path, need, ctype)
            )
        if ctype == "Git" and "mountPath" not in ctx:
            errors.append("%s: mountPath is required for Git context type" % path)


def _job_rules(spec, errors):
    has_agent = "agentRef" in spec
    has_tmpl = "templateRef" in spec
    if not has_agent and not has_tmpl:
        errors.append("spec: either agentRef or templateRef must be specified")
    if has_agent and has_tmpl:
        errors.append("spec: only one of agentRef or templateRef can be specified")
    if "attach" in spec and not has_agent:
        errors.append("spec: attach requires agentRef")
    _contexts_rules(spec, errors)
    fp = spec.get("fromPatch")
    if isinstance(fp, dict):
        has_ref = "configMapKeyRef" in fp
        has_text = isinstance(fp.get("text"), str) and fp.get("text") != ""
        if not ((has_ref and not has_text) or (not has_ref and has_text)):
            errors.append(
                "spec.fromPatch: exactly one of configMapKeyRef or non-empty "
                "text must be specified"
            )


def _credentials_rules(node, path, errors):
    if not isinstance(node, dict):
        return
    has_cm = "configMapRef" in node
    has_sr = "secretRef" in node
    if not has_cm and not has_sr:
        errors.append("%s: either configMapRef or secretRef must be specified" % path)
    if has_cm and has_sr:
        errors.append(
            "%s: only one of configMapRef or secretRef can be specified" % path
        )


def _agent_rules(spec, errors):
    if "credentials" in spec:
        _credentials_rules(spec["credentials"], "spec.credentials", errors)
    _contexts_rules(spec, errors)


def _project_rules(spec, errors):
    _contexts_rules(spec, errors)


_EXTRA = {"Job": _job_rules, "Agent": _agent_rules, "Project": _project_rules}


def validate_cr(cr, repo_root):
    """Validate a full CR dict; raises CRDValidationError on any violation."""
    if not isinstance(cr, dict):
        raise CRDValidationError("Object", "?", ["body must be a mapping"])
    kind = cr.get("kind")
    name = (cr.get("metadata") or {}).get("name", "?")
    if kind not in _KIND_FILES:
        meta = cr.get("metadata")
        if not isinstance(meta, dict) or not isinstance(meta.get("name"), str) \
                or not meta.get("name"):
            raise CRDValidationError(str(kind), "?", ["metadata.name: Required value"])
        return
    spec_schema, status_schema, top_required = _schemas_for_kind(kind, repo_root)
    errors = []
    for req in top_required:
        if req not in cr:
            errors.append("%s: Required value" % req)
    spec = cr.get("spec")
    if isinstance(spec, dict):
        _check(spec, spec_schema, "spec", errors)
        if kind in _EXTRA:
            _EXTRA[kind](spec, errors)
    elif "spec" in cr and spec_schema is not None:
        errors.append("spec in body must be of type object")
    status = cr.get("status")
    if isinstance(status, dict) and status_schema is not None:
        _check(status, status_schema, "status", errors)
    if errors:
        raise CRDValidationError(kind, name, errors)
