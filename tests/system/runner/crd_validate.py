"""Strict CRD validation for the fake product (stdlib only).

Mirrors what the API server does for the kubeadp CRDs: every object the fake
cluster stores is checked against the openAPIV3Schema from
charts/kubeadp/crds (types, required, unknown fields, enums, patterns,
min/max) plus the x-kubernetes-validations (CEL) rules that the suite
exercises, enforced here explicitly:

  Job:    spec.agentRef; attach requires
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
    "A2APolicy": "kubeadp.io_a2apolicies.yaml",
    "Team": "kubeadp.io_teams.yaml",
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


def _pattern_re(pattern):
    r"""Compile a schema pattern; translate the Go/ECMA unicode class \p{Cc}
    (control characters) that the Python re module lacks."""
    return re.compile(pattern.replace("\\p{Cc}", "\\x00-\\x1f\\x7f-\\x9f"))


def _check(node, schema, path, errors):
    if schema is None:
        return
    if schema.get("x-kubernetes-preserve-unknown-fields") is True:
        return
    if "anyOf" in schema:
        # A pattern at this level constrains every branch (the k8s quantity
        # schema constrains divisor-like fields this way).
        if isinstance(node, str) and "pattern" in schema \
                and not _pattern_re(schema["pattern"]).search(node):
            errors.append(
                "%s: Invalid value: %r: must match pattern %r"
                % (path, node, schema["pattern"])
            )
            return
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
        if "pattern" in schema and not _pattern_re(schema["pattern"]).search(node):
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
        props = schema.get("properties", {}) or {}
        for req in schema.get("required", []) or []:
            if req not in node:
                req_schema = props.get(req)
                if isinstance(req_schema, dict) and "default" in req_schema:
                    continue
                errors.append("%s.%s: Required value" % (path, req))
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
    if not has_agent:
        errors.append("spec: agentRef is required: a job runs on an Agent")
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


# --------------------------------------------------------------------------
# CEL mirrors: one predicate per x-kubernetes-validations message, evaluated
# on the value at the rule's schema path. Each mirror answers "does this
# value violate the rule" — the general condition, not a specific object —
# so any CR the API server would refuse is refused here with the SAME
# message. Immutable rules (oldSelf) compare against the stored object and
# are skipped on create.
# --------------------------------------------------------------------------

def _violates_selector(v, _ex):
    if not isinstance(v, dict):
        return True
    return not any(
        (isinstance(x, str) and x) or (isinstance(x, dict) and x)
        for x in v.values())


def _violates_either_ref(v, _ex):
    if not isinstance(v, dict):
        return True
    return "configMapRef" not in v and "secretRef" not in v


def _violates_only_one_ref(v, _ex):
    if not isinstance(v, dict):
        return False
    return "configMapRef" in v and "secretRef" in v


def _violates_keep_tokens(v, _ex):
    if not isinstance(v, dict):
        return False
    if "keepTokens" not in v or "thresholdTokens" not in v:
        return False
    return v["keepTokens"] >= v["thresholdTokens"]


def _violates_env_key(v, _ex):
    if not isinstance(v, dict):
        return False
    if "env" not in v:
        return False
    return not ((v.get("secretRef") or {}).get("key"))


def _violates_port_end(v, _ex):
    if not isinstance(v, dict):
        return False
    if "portStart" not in v or "portEnd" not in v:
        return False
    return v["portEnd"] < v["portStart"]


def _violates_port_count(v, _ex):
    if not isinstance(v, dict):
        return False
    if "portStart" not in v or "portEnd" not in v:
        return False
    return v["portEnd"] - v["portStart"] + 1 > 100


_QUANTITY_RE = re.compile(
    r"^[0-9]+(\.[0-9]+)?([nmu]|k|M|G|T|P|E|Ki|Mi|Gi|Ti|Pi|Ei|e[0-9]+)?$")


def _violates_quantity(v, _ex):
    if v in (None, ""):
        return False
    if not isinstance(v, str):
        return True
    return not _QUANTITY_RE.match(v)


def _violates_quota_pair(v, _ex):
    if not isinstance(v, dict):
        return False
    return ("maxJobStarts" in v) != ("windowSeconds" in v)


def _violates_quota_provider(v, _ex):
    if not isinstance(v, dict):
        return True
    if "maxJobStarts" in v or "windowSeconds" in v:
        return False
    return "provider" not in v


def _violates_proxy_value(v, _ex):
    if not isinstance(v, dict):
        return True
    return ("value" in v) == ("secretKeyRef" in v)


def _violates_grants_sandbox(v, _ex):
    if not isinstance(v, dict):
        return False
    if "grants" not in v:
        return False
    return v.get("sandbox") is not True


def _immutable_diff(_field):
    """The rule sits on the immutable field itself: `v` is its new value,
    `ex` the stored field value (resolved at the same path)."""
    def _fn(v, ex):
        if ex is None:
            return False
        return v != ex
    return _fn


def _immutable_presence(field):
    def _fn(v, ex):
        if ex is None:
            return False
        return (field in v) != (field in ex)
    return _fn


def _ctx_rule(field, ctx_type):
    def _fn(v, _ex):
        if not isinstance(v, dict):
            return False
        return v.get("type") == ctx_type and not v.get(field)
    return _fn


def _violates_skill_git(v, _ex):
    if not isinstance(v, dict):
        return False
    return not v.get("git")


def _violates_paths(v, _ex):
    if not isinstance(v, list):
        return False
    for p in v:
        if not isinstance(p, str) or not p.startswith("/") \
                or p in ("/", "/proc", "/dev") or ".." in p:
            return True
    return False


def _violates_job_required(field):
    def _fn(v, _ex):
        if not isinstance(v, dict):
            return True
        if field == "model":
            return not v.get("model")
        return field not in v
    return _fn


def _violates_from_patch(v, _ex):
    if not isinstance(v, dict):
        return False
    has_ref = "configMapKeyRef" in v
    has_text = isinstance(v.get("text"), str) and v.get("text") != ""
    return not ((has_ref and not has_text) or (not has_ref and has_text))


def _violates_otel_endpoint(v, _ex):
    if not isinstance(v, dict):
        return False
    if v.get("enabled") is not True:
        return False
    return not v.get("endpoint")


def _violates_header(v, _ex):
    if not isinstance(v, dict):
        return True
    if v.get("value"):
        return False
    return not ((v.get("valueFrom") or {}).get("secretKeyRef"))


def _violates_ext_secret(v, _ex):
    if not isinstance(v, dict):
        return True
    return not v.get("data") and not v.get("dataFrom")


_CEL_MIRRORS = {
    "an A2A principal selector must match on at least one field": _violates_selector,
    "either configMapRef or secretRef must be specified": _violates_either_ref,
    "only one of configMapRef or secretRef can be specified": _violates_only_one_ref,
    "keepTokens must be smaller than thresholdTokens": _violates_keep_tokens,
    "env can only be set when secretRef.key is specified": _violates_env_key,
    "portEnd must be >= portStart": _violates_port_end,
    "at most 100 preview ports": _violates_port_count,
    "size must be a valid resource quantity (e.g. '1Gi', '512Mi') when set": _violates_quantity,
    "spec.quota.maxJobStarts and spec.quota.windowSeconds must be set together": _violates_quota_pair,
    "spec.quota requires either the (maxJobStarts, windowSeconds) pair or a provider": _violates_quota_provider,
    "exactly one of value or secretKeyRef must be specified": _violates_proxy_value,
    "grants require sandbox=true": _violates_grants_sandbox,
    "agentRef is immutable": _immutable_diff("agentRef"),
    "project is immutable": _immutable_diff("project"),
    "text is required when type is Text": _ctx_rule("text", "Text"),
    "configMap is required when type is ConfigMap": _ctx_rule("configMap", "ConfigMap"),
    "git is required when type is Git": _ctx_rule("git", "Git"),
    "url is required when type is URL": _ctx_rule("url", "URL"),
    "skill is required when type is Skill": _ctx_rule("skill", "Skill"),
    "mountPath is required for Git context type": _ctx_rule("mountPath", "Git"),
    "git source is required": _violates_skill_git,
    "paths must be absolute and must not be /, /proc, /dev or contain ..": _violates_paths,
    "agentRef is required: a job runs on an Agent": _violates_job_required("agentRef"),
    "agentRef cannot be added or removed on an existing job": _immutable_presence("agentRef"),
    "project is required: a job runs in a Project": _violates_job_required("project"),
    "project cannot be added or removed on an existing job": _immutable_presence("project"),
    "model is required: a job names its model": _violates_job_required("model"),
    "exactly one of configMapKeyRef or non-empty text must be specified": _violates_from_patch,
    "endpoint is required when enabled is true": _violates_otel_endpoint,
    "either a non-empty value or valueFrom.secretKeyRef must be specified": _violates_header,
    "at least one of data or dataFrom is required": _violates_ext_secret,
}

_CEL_RULE_CACHE = {}


def _kind_cel_rules(kind, repo_root):
    """The kind's x-kubernetes-validations as (path, rule, immutable, message)."""
    if kind in _CEL_RULE_CACHE:
        return _CEL_RULE_CACHE[kind]
    out = []

    def _walk(node, path):
        if not isinstance(node, dict):
            return
        for i, v in enumerate(node.get("x-kubernetes-validations") or []):
            if isinstance(v, dict) and "rule" in v:
                out.append((path, str(v.get("rule", "")),
                            "oldSelf" in str(v.get("rule", "")),
                            str(v.get("message") or v["rule"])))
        for k, sub in (node.get("properties") or {}).items():
            _walk(sub, "%s.%s" % (path, k) if path else k)
        items = node.get("items")
        if isinstance(items, dict):
            _walk(items, "%s[]" % path)
        add_props = node.get("additionalProperties")
        if isinstance(add_props, dict):
            _walk(add_props, "%s.*" % path)

    schema, _status, _req = _schemas_for_kind(kind, repo_root)
    _walk(schema, "")
    _CEL_RULE_CACHE[kind] = out
    return out


def _resolve_targets(node, path):
    """Concrete (path, value) instances of a schema path with x[] / x.* parts."""
    out = []

    def _walk(cur, parts, concrete):
        if not parts:
            out.append((concrete, cur))
            return
        seg, rest = parts[0], parts[1:]
        if seg.endswith("[]"):
            field = seg[:-2]
            if isinstance(cur, dict) and field in cur \
                    and isinstance(cur[field], list):
                for i, item in enumerate(cur[field]):
                    _walk(item, rest, "%s.%s[%d]" % (concrete, field, i)
                          if concrete else "%s[%d]" % (field, i))
        elif seg == "*":
            # The '*' arrives as its own part: cur is the map itself.
            if isinstance(cur, dict):
                for k, v in cur.items():
                    _walk(v, rest, "%s[%s]" % (concrete, k))
        elif seg.endswith(".*"):
            field = seg[:-2]
            if isinstance(cur, dict) and field in cur \
                    and isinstance(cur[field], dict):
                for k, v in cur[field].items():
                    _walk(v, rest, "%s.%s[%s]" % (concrete, field, k)
                          if concrete else "%s[%s]" % (field, k))
        elif isinstance(cur, dict) and seg in cur:
            _walk(cur[seg], rest,
                  "%s.%s" % (concrete, seg) if concrete else seg)

    _walk(node, [p for p in path.split(".") if p], "")
    return out


def _access_roles_errors(access, path, errors):
    """Mirror charts/kubeadp/templates/rbac/access-policy-vap.yaml: entries
    with kind Role must specify a non-empty namespace."""
    if not isinstance(access, dict):
        return
    roles = access.get("roles")
    if not isinstance(roles, list):
        return
    for r in roles:
        if isinstance(r, dict) and r.get("kind") == "Role" and not r.get("namespace"):
            errors.append(
                "%s.roles: access.roles entries with kind Role must specify a namespace"
                % path
            )
            return


def _cel_mirror_errors(kind, spec, existing, repo_root, errors):
    for path, _rule, immutable, message in _kind_cel_rules(kind, repo_root):
        if immutable and path == "" and message.endswith("is immutable"):
            # A root-level immutability rule names its field in the message
            # ("agentRef is immutable"): compare that field of the stored
            # spec against the new one (the fake fills spec defaults on
            # store, so whole-spec comparison would false-positive).
            field = message.split()[0]
            old_spec = (existing or {}).get("spec") or {}
            if existing is not None and isinstance(spec, dict) \
                    and spec.get(field) != old_spec.get(field):
                errors.append("%s: %s" % (path, message))
            continue
        fn = _CEL_MIRRORS.get(message)
        if fn is None:
            continue
        new_targets = _resolve_targets(spec or {}, path)
        old = None
        if existing is not None:
            olds = _resolve_targets(existing.get("spec") or {}, path)
            old = olds[0][1] if olds else None
        for cpath, val in new_targets:
            if immutable and existing is None:
                continue
            if fn(val, old):
                label = cpath if cpath else "spec"
                errors.append("%s: %s" % (label, message))


# The API server's RFC 1123/1035 name and label checks, which the
# openAPIV3Schema does not carry: metadata.name is a lower-case RFC 1123
# subdomain (<=253); label keys are qualified names and values are RFC 1123
# (<=63). A name a case writes (or the product derives for an access grant's
# RoleBinding) that breaks these is refused the way the server refuses it.
_RFC1123_SUBDOMAIN = re.compile(r"^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$")
_RFC1123_LABEL = re.compile(r"^[a-z0-9]([-a-z0-9]*[a-z0-9])?$")
# A label VALUE (unlike names and keys) may carry upper case, '_' and '.'; it
# must be at most 63 characters and, if non-empty, begin and end with an
# alphanumeric character.
_LABEL_VALUE = re.compile(r"^(([A-Za-z0-9][-A-Za-z0-9_.]*)?[A-Za-z0-9])?$")


def _rfc_errors(cr, errors):
    meta = cr.get("metadata")
    if not isinstance(meta, dict):
        return
    name = meta.get("name")
    if isinstance(name, str) and (
            len(name) > 253 or not _RFC1123_SUBDOMAIN.match(name)):
        errors.append(
            'metadata.name: Invalid value: "%s": a lowercase RFC 1123 subdomain '
            "must consist of lower case alphanumeric characters, '-' or '.', and "
            "must start and end with an alphanumeric character" % name)
    labels = meta.get("labels")
    if isinstance(labels, dict):
        for key, value in labels.items():
            if not isinstance(key, str) or len(key) > 63:
                errors.append('metadata.labels: invalid key "%s"' % key)
                continue
            bad_key = False
            if "/" in key:
                prefix, _, labelname = key.partition("/")
                if (not _RFC1123_SUBDOMAIN.match(prefix)
                        or not _RFC1123_LABEL.match(labelname)):
                    bad_key = True
            elif not _RFC1123_LABEL.match(key):
                bad_key = True
            if bad_key:
                errors.append('metadata.labels: invalid key "%s"' % key)
            if (not isinstance(value, str) or len(value) > 63
                    or (value and not _LABEL_VALUE.match(value))):
                errors.append(
                    'metadata.labels["%s"]: Invalid value: "%s": a valid label '
                    "value may consist of upper and lower case alphanumeric "
                    "characters, '-', '_' or '.', and must begin and end with "
                    "an alphanumeric character (length limited to 63)" % (key, value))


def validate_cr(cr, repo_root, existing=None):
    """Validate a full CR dict; raises CRDValidationError on any violation.

    `existing` is the stored object of the same kind/name (optional): the
    immutable-field CEL rules (oldSelf) compare against it, mirroring the
    API server's update-time evaluation. Without it, immutable rules are
    treated as create-time rules and pass.
    """
    if not isinstance(cr, dict):
        raise CRDValidationError("Object", "?", ["body must be a mapping"])
    kind = cr.get("kind")
    name = (cr.get("metadata") or {}).get("name", "?")
    if kind not in _KIND_FILES:
        meta = cr.get("metadata")
        if not isinstance(meta, dict) or not isinstance(meta.get("name"), str) \
                or not meta.get("name"):
            raise CRDValidationError(str(kind), "?", ["metadata.name: Required value"])
        rfc = []
        _rfc_errors(cr, rfc)
        if rfc:
            raise CRDValidationError(str(kind), name, rfc)
        return
    spec_schema, status_schema, top_required = _schemas_for_kind(kind, repo_root)
    errors = []
    for req in top_required:
        if req not in cr:
            errors.append("%s: Required value" % req)
    if kind == "KubeadpConfig" and name != "cluster":
        errors.append("metadata.name: KubeadpConfig must be named 'cluster'")
    spec = cr.get("spec")
    if isinstance(spec, dict):
        _check(spec, spec_schema, "spec", errors)
        if kind in _EXTRA:
            _EXTRA[kind](spec, errors)
        if kind in ("Job", "AgentSession"):
            _access_roles_errors(spec.get("access"), "spec.access", errors)
        elif kind == "CronJob":
            jt = spec.get("jobTemplate")
            if isinstance(jt, dict) and isinstance(jt.get("spec"), dict):
                _access_roles_errors(
                    jt["spec"].get("access"),
                    "spec.jobTemplate.spec.access", errors)
        _cel_mirror_errors(kind, spec, existing, repo_root, errors)
    elif "spec" in cr and spec_schema is not None:
        errors.append("spec in body must be of type object")
    status = cr.get("status")
    if isinstance(status, dict) and status_schema is not None:
        _check(status, status_schema, "status", errors)
    _rfc_errors(cr, errors)
    if errors:
        raise CRDValidationError(kind, name, errors)
