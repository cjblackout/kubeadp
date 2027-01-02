# Copyright Contributors to the kubeadp project
"""Values for the live field generator: the good and bad values of every CRD
spec field of the area's kinds, derived from the CRD schema.

This is the value half of the ``live`` generator (see ``live.py``).  For each
field it produces two distinct good values and a bad value (with the refusal a
strict validator gives for it), honouring the schema's type, enum, pattern,
minimum/maximum, required sub-fields and the simple cross-field CEL rules.

``self_check()`` runs :mod:`runner.crd_validate` over EVERY field of the area's
kinds and asserts that each good value is accepted and each bad value is
refused.  A field whose schema does not yield a rejectable bad value (the
free-form ``x-kubernetes-preserve-unknown-fields`` maps) is listed in
``EXCEPTIONS`` instead.

The module is import-safe: :mod:`contract.load()` imports it, so nothing here
runs at import time -- call :func:`values_for` / :func:`self_check` on demand.
"""
from __future__ import annotations

import copy
import re
import sys
from pathlib import Path

_REPO = Path(__file__).resolve().parents[4]
sys.path.insert(0, str(_REPO / "tests" / "coverage"))
sys.path.insert(0, str(_REPO / "tests" / "system" / "runner"))

import crd_validate as cv  # noqa: E402
import surfaces  # noqa: E402

# The kinds this generator owns.  AgentSession is cov-sessions'.
KINDS = ("Agent", "AgentTemplate", "KubeadpConfig", "Project", "Team",
         "Job", "CronJob", "A2APolicy")

# ---------------------------------------------------------------------------
# pattern class -> two good samples (and a value the pattern refuses)
# ---------------------------------------------------------------------------
_SAMPLES = {
    "quantity":       ("1", "2"),
    "duration":       ("1s", "2m"),
    "duration-empty": ("1s", "2m"),
    "url-or-path":    ("https://a", "/x"),
    "number-empty":   ("1", "2"),
    "dns":            ("one", "two"),
    "abs-path":       ("/a", "/b"),
    "http-url":       ("https://a", "https://b"),
    "ident":          ("one", "two"),
    "name":           ("one", "two"),
    "lower-name":     ("one", "two"),
    "lower-dash":     ("one", "two"),
    "no-ctrl":        ("one", "two"),
    "lower-dot":      ("one", "two"),
    "http-any":       ("https://a", "https://b"),
    "uuid":           ("11111111-2222-3333-4444-555555555555",
                       "99999999-8888-7777-6666-555544443333"),
}
_BAD = {
    "quantity":       "1GiBx",
    "duration":       "soon",
    "duration-empty": "soon",
    "url-or-path":    "nope",
    "number-empty":   "x",
    "dns":            "",
    "abs-path":       "rel",
    "http-url":       "ftp://x",
    "ident":          "1x",
    "name":           "-x",
    "lower-name":     "One",
    "lower-dash":     "One",
    "no-ctrl":        "a\x01b",
    "lower-dot":      "One",
    "http-any":       "ftp://x",
    "uuid":           "one",
}


def _classify(pat):
    if not pat:
        return None
    if "KMGTPE" in pat:
        return "quantity"
    if "ns|us" in pat:
        return "duration-empty" if pat.startswith("^(|") else "duration"
    if "https?://" in pat and ("ssh" in pat or "file://" in pat or pat.count("|") > 1):
        return "url-or-path"
    if "https?://" in pat and "[^/?#@]" in pat:
        return "http-url"
    if "https?://" in pat:
        return "http-any"
    if re.search(r"\|\[0-9\]", pat) and "https" not in pat:
        return "number-empty"
    if pat.startswith("^/"):
        return "abs-path"
    if "A-Za-z_" in pat and "*" in pat:
        return "ident"
    if "\\p{Cc}" in pat:
        return "no-ctrl"
    if re.match(r"^\^[a-zA-Z0-9]\[a-zA-Z0-9._-\]", pat):
        return "dns"
    if pat.startswith("^[a-z0-9]"):
        if "." in pat:
            return "lower-dot"
        if "_" in pat:
            return "lower-name"
        if "-" in pat:
            return "lower-dash"
        return "lower-name"
    if pat.startswith("^[a-zA-Z0-9]"):
        return "name"
    if re.search(r"\{8\}", pat) and re.search(r"\{12\}", pat):
        return "uuid"
    return None


# Conditional sub-fields of a context element, by its `type`.  The CRD requires
# `type` only; the CRD's CEL rules make the matching payload mandatory (and Git
# needs a mountPath).  Filling them keeps a context element valid when its type
# changes.
_CTX_SUB = {
    "Text":      {"text": "context body"},
    "ConfigMap": {"configMap": {"name": "cov-cm", "key": "k"}},
    "Git":       {"git": {"repository": "https://a/repo.git"}},
    "URL":       {"url": "https://a"},
    "Skill":     {"skill": {"repository": "https://a/repo.git"}},
    "Runtime":   {},
}
_CTX_BRANCH = {
    "text": "Text", "configMap": "ConfigMap", "git": "Git", "url": "URL",
    "skill": "Skill", "runtime": "Runtime",
}


def _parts(point):
    ps = point.split(".")
    return ps[1:] if ps and ps[0] == "spec" else ps


def _pick(node):
    if not isinstance(node, dict):
        return node
    for combo in ("anyOf", "allOf"):
        if node.get(combo):
            rep = dict(node[combo][0])
            for k in ("type", "pattern", "enum", "minimum", "maximum", "minLength",
                      "maxLength", "minItems", "maxItems", "required", "properties",
                      "items", "additionalProperties", "x-kubernetes-preserve-unknown-fields"):
                if k in node:
                    rep[k] = node[k]
            return rep
    return node


def _node_for(schema, point):
    node = schema
    for p in _parts(point):
        if not isinstance(node, dict):
            return None
        arr = p.endswith("[]")
        name = p[:-2] if arr else p
        node = node.get("properties", {}).get(name)
        if node is None:
            return None
        if arr:
            node = node.get("items") if isinstance(node.get("items"), dict) else None
    return node


def _is_context(node):
    node = _pick(node)
    if not isinstance(node, dict):
        return False
    props = node.get("properties", {})
    typ = props.get("type", {})
    return set(typ.get("enum", ())) >= {"Text", "ConfigMap", "Git"}


def _freeform(node):
    node = _pick(node)
    return isinstance(node, dict) and node.get("x-kubernetes-preserve-unknown-fields") is True


def _leaf(node):
    """Two distinct good values (and a rejectable bad one) for a leaf node."""
    node = _pick(node)
    if not isinstance(node, dict):
        return ("one", "two", "bad")
    if "enum" in node:
        e = node["enum"]
        return (e[0], e[1] if len(e) > 1 else e[0] + "x", "not-in-enum-xyz")
    t = node.get("type")
    cls = _classify(node.get("pattern"))
    if t in ("integer", "number"):
        mn = node.get("minimum")
        mx = node.get("maximum")
        lo = 1
        if mn is not None:
            lo = int(mn) + 1 if int(mn) > 0 else 0
        if mx is not None and lo + 1 >= int(mx):
            lo = int(mn) if mn is not None else 0
            if int(mx) - lo <= 1:
                lo = int(mx) - 1 if int(mx) > 0 else 0
        g1, g2 = lo, lo + 1
        if mx is not None and g2 > int(mx):
            g2 = int(mx)
            g1 = g2 - 1 if g2 - 1 >= (int(mn) if mn is not None else 0) else g2
        if mn is not None:
            bad = int(mn) - 1
        elif mx is not None:
            bad = int(mx) + 1
        else:
            bad = "not-a-number"
        return (g1, g2, bad)
    if t == "boolean":
        return (True, False, "yes")
    if cls and cls in _SAMPLES:
        s1, s2 = _SAMPLES[cls]
        mnl = node.get("minLength")
        if mnl and len(s1) < mnl:
            s1 = s1 + "x" * (mnl - len(s1))
        mxl = node.get("maxLength")
        if mxl and len(s2) > mxl:
            s2 = (s2[:mxl] or "x")
        return (s1, s2, _BAD[cls])
    if t == "string":
        mnl = node.get("minLength")
        s1 = "one" if not mnl or mnl <= 3 else "one" + "x" * (mnl - 3)
        s2 = "two" if not mnl or mnl <= 3 else "two" + "x" * (mnl - 3)
        if mnl:
            return (s1, s2, "")
        mxl = node.get("maxLength")
        if mxl:
            return (s1, s2, "x" * (mxl + 1))
        return (s1, s2, 123)
    return ("one", "two", "bad")


def _context_element(ctype):
    e = {"type": ctype}
    for k, v in _CTX_SUB.get(ctype, {}).items():
        e.setdefault(k, copy.deepcopy(v))
    e.setdefault("mountPath", "/ctx-a")
    return e


def _is_credentials(node):
    node = _pick(node)
    if not isinstance(node, dict):
        return False
    props = node.get("properties", {})
    return {"env", "secretRef"} <= set(props)


def _credentials_element():
    # secretRef is required and `env` may only be set when secretRef.key is.
    return {"name": "cov-cred", "secretRef": {"name": "cov-sec", "key": "k"}}


def _value_for(node):
    """(good1, good2, bad) for a node that may be scalar, array or object."""
    node = _pick(node)
    if not isinstance(node, dict):
        return ("one", "two", "bad")
    if node.get("type") == "array":
        items = node.get("items", {})
        g1 = _fill(items)
        g2 = _second_value(g1, items)
        if _is_context(items):
            g2 = _context_element(_pick(items)["properties"]["type"]["enum"][1])
        return ([g1], [g2], [_bad_element(items)])
    if node.get("type") == "object" or "properties" in node or _is_context(node) \
            or _is_credentials(node) or _freeform(node):
        g1 = _fill_object(node)
        g2 = _second_value(g1, node)
        return (g1, g2, _bad_value(node))
    return _leaf(node)


def _fill_object(node, depth=0):
    node = _pick(node)
    if not isinstance(node, dict):
        return {}
    if _freeform(node):
        return {"k1": "v1"}
    if _is_context(node):
        return _context_element(_pick(node)["properties"]["type"]["enum"][0])
    if _is_credentials(node):
        return _credentials_element()
    props = node.get("properties", {})
    ap = node.get("additionalProperties")
    if not props and ap is not None and ap is not False:
        # a map (string->value): one entry so "non-empty" selectors hold
        val = _fill(ap, depth + 1) if isinstance(ap, dict) else "v1"
        return {"k1": val}
    out = {}
    for k in node.get("required", []):
        if k in props:
            out[k] = _fill(props[k], depth + 1)
    if not out:
        for k in props:
            out[k] = _fill(props[k], depth + 1)
            break
    return out


def _fill(node, depth=0):
    node = _pick(node)
    if not isinstance(node, dict):
        return "one"
    t = node.get("type")
    if t == "array":
        items = node.get("items", {})
        out = [_fill(items, depth + 1)]
        if node.get("minItems", 0) > 1:
            while len(out) < int(node["minItems"]):
                out.append(copy.deepcopy(out[0]))
        return out
    if t == "object" or "properties" in node or _is_context(node):
        return _fill_object(node, depth)
    if t == "boolean":
        return True
    if t in ("integer", "number"):
        return _leaf(node)[0]
    return _leaf(node)[0]


def _second_value(v, node, depth=0):
    node = _pick(node)
    if isinstance(v, list):
        items = node.get("items", {}) if isinstance(node, dict) else {}
        if v:
            out = [_second_value(v[0], items, depth + 1)]
            out += [copy.deepcopy(x) for x in v[1:]]
            return out
        return v
    if isinstance(v, dict):
        props = node.get("properties", {}) if isinstance(node, dict) else {}
        for k in v:
            nv = _second_value(v[k], props.get(k, {}), depth + 1)
            if nv != v[k]:
                out = copy.deepcopy(v)
                out[k] = nv
                return out
        return v
    g1, g2, _b = _leaf(node)
    return g2 if g2 != v else g1


def _anchor_and_sub(parts):
    if not any(p.endswith("[]") for p in parts):
        return None, None
    anchor, sub, seen = [], [], False
    for p in parts:
        if not seen:
            if p.endswith("[]"):
                anchor.append(p[:-2])
                seen = True
            else:
                anchor.append(p)
        else:
            sub.append(p)
    return anchor, sub


def _list_node(schema, anchor):
    node = schema
    for name in anchor:
        node = node.get("properties", {}).get(name)
        if not isinstance(node, dict):
            return {}
    return node


def _set_subpath(elem, elem_schema, sub, leafvalue):
    node = elem
    for i, p in enumerate(sub):
        arr = p.endswith("[]")
        name = p[:-2] if arr else p
        last = i == len(sub) - 1
        if last:
            # an element point (`x[]`) replaces the whole list with one entry
            node[name] = [leafvalue] if arr else leafvalue
        elif arr:
            if not isinstance(node.get(name), list):
                node[name] = [{}]
            node = node[name][0]
        else:
            if not isinstance(node.get(name), dict):
                node[name] = {}
            node = node[name]


def _ctx_branch(sub):
    if not sub:
        return None
    first = sub[0]
    return first[:-2] if first.endswith("[]") else first


def _ctx_type_for(elem_schema, sub):
    if not _is_context(elem_schema) or not sub:
        return None
    return _CTX_BRANCH.get(_ctx_branch(sub))


def _anchor_leaf_values(schema, anchor, sub, items):
    """good1/good2/bad placed inside a single element of the anchor list."""
    if not sub:
        e1 = _fill(items)
        e2 = _second_value(e1, items)
        if _is_context(items) and isinstance(e1, dict):
            e2 = _context_element(_pick(items)["properties"]["type"]["enum"][1])
        g1, g2 = [e1], [e2]
        bad = _bad_element(items)
        return g1, g2, [bad], None
    # an element-leaf / nested element point
    ctype = _ctx_type_for(items, sub)
    e1 = _context_element(ctype) if ctype else _fill(items)
    # credentials: `env` may only be set when secretRef.key is present
    if _is_credentials(items) and sub and _ctx_branch(sub) == "env":
        e1.setdefault("secretRef", {"name": "cov-sec", "key": "k"})
    # navigate to the leaf node
    leaf = items
    for p in sub:
        leaf = _pick(leaf)
        if not isinstance(leaf, dict):
            break
        arr = p.endswith("[]")
        name = p[:-2] if arr else p
        if arr:
            leaf = leaf.get("properties", {}).get(name, {}).get("items", {})
        else:
            leaf = leaf.get("properties", {}).get(name, {})
    g1l, g2l, badl = _value_for(leaf) if leaf else ("one", "two", "bad")
    s1 = copy.deepcopy(e1)
    _set_subpath(s1, items, sub, copy.deepcopy(g1l))
    s2 = copy.deepcopy(e1)
    _set_subpath(s2, items, sub, copy.deepcopy(g2l))
    sb = copy.deepcopy(e1)
    _set_subpath(sb, items, sub, copy.deepcopy(badl))
    return [s1], [s2], [sb], "free-form" if badl is None else None


def _bad_element(items):
    items = _pick(items)
    if not isinstance(items, dict):
        return "bad"
    t = items.get("type")
    if t == "object" or "properties" in items:
        req = items.get("required", [])
        if req:
            return {}
        return 123
    if t == "array":
        return []
    if t == "boolean":
        return "yes"
    if "enum" in items:
        return "not-in-enum-xyz"
    cls = _classify(items.get("pattern"))
    if cls and cls in _BAD:
        return _BAD[cls]
    if t == "string":
        return 123
    if t in ("integer", "number"):
        return "not-a-number"
    return "bad"


def _bad_value(node):
    node = _pick(node)
    if not isinstance(node, dict):
        return "bad"
    if _freeform(node):
        return None  # no rejectable bad value offline
    t = node.get("type")
    if t == "array":
        mx = node.get("maxItems")
        mn = node.get("minItems")
        if mn:
            return []
        if mx is not None:
            it = _leaf(node.get("items", {}))[0]
            return [copy.deepcopy(it)] * (int(mx) + 1)
        return "not-a-list"
    if t == "object" or "properties" in node:
        if node.get("required"):
            return {}
        return 123
    if t == "boolean":
        return "yes"
    if t in ("integer", "number"):
        mn = node.get("minimum")
        mx = node.get("maximum")
        if mn is not None:
            return int(mn) - 1
        if mx is not None:
            return int(mx) + 1
        return "not-a-number"
    if "enum" in node:
        return "not-in-enum-xyz"
    cls = _classify(node.get("pattern"))
    if cls and cls in _BAD:
        return _BAD[cls]
    if t == "string":
        mnl = node.get("minLength")
        if mnl:
            return ""
        mxl = node.get("maxLength")
        if mxl:
            return "x" * (mxl + 1)
        return 123
    return "bad"


# The Job CEL rules require agentRef, project and model.  project is a plain
# string on a Job (the project name); agentRef/model are as named.  The same
# trio is required inside a CronJob's jobTemplate.spec.
_JOB_DEFAULTS = {"agentRef": {"name": "cov-agent"},
                 "project": "cov-project", "model": "mock-model-a"}


def _apply_job_defaults(kind, cr):
    spec = cr.get("spec")
    if not isinstance(spec, dict):
        return
    if kind == "Job":
        for k, v in _JOB_DEFAULTS.items():
            spec.setdefault(k, copy.deepcopy(v))
    if kind == "CronJob":
        jt = spec.get("jobTemplate")
        if isinstance(jt, dict) and isinstance(jt.get("spec"), dict):
            for k, v in _JOB_DEFAULTS.items():
                jt["spec"].setdefault(k, copy.deepcopy(v))


def _complete_spec(spec, spec_schema):
    """Complete the simple cross-field CEL requirements so a single-field
    write stays valid: the quota pair, the otel endpoint, an externalSecret's
    data/dataFrom, a skill's git source, and sandbox when grants are set (only
    on the kinds whose spec actually carries a sandbox field)."""
    q = spec.get("quota")
    if isinstance(q, dict) and ("maxJobStarts" in q) != ("windowSeconds" in q):
        if "maxJobStarts" in q:
            q.setdefault("windowSeconds", 3600)
        else:
            q.setdefault("maxJobStarts", 5)
    obs = spec.get("observability")
    if isinstance(obs, dict):
        otel = obs.get("openTelemetry")
        if isinstance(otel, dict) and otel.get("enabled") and not otel.get("endpoint"):
            otel["endpoint"] = "https://otel.local:4318"
    es = spec.get("externalSecrets")
    if isinstance(es, list):
        for e in es:
            if isinstance(e, dict) and "data" not in e and "dataFrom" not in e:
                e["data"] = [{"key": "k", "property": "p", "secretKey": "sk"}]
    sk = spec.get("skills")
    if isinstance(sk, list):
        for e in sk:
            if isinstance(e, dict) and "git" not in e:
                e["git"] = {"repository": "https://a/repo.git"}
    g = spec.get("grants")
    if isinstance(g, dict) and g and "sandbox" in spec_schema.get("properties", {}):
        spec.setdefault("sandbox", True)
    for holder in ("orchestrator", "sessions"):
        h = spec.get(holder)
        if isinstance(h, dict):
            pv = h.get("preview")
            if isinstance(pv, dict) and "portStart" in pv and "portEnd" in pv:
                if pv["portEnd"] < pv["portStart"]:
                    pv["portEnd"] = pv["portStart"]
    acc = spec.get("access")
    if isinstance(acc, dict) and isinstance(acc.get("roles"), list):
        for r in acc["roles"]:
            if isinstance(r, dict) and r.get("kind") == "Role" and not r.get("namespace"):
                r["namespace"] = "default"


def _apply_pairs(kind, cr):
    spec = cr.get("spec")
    if not isinstance(spec, dict):
        return
    top_schema = _spec_schema(kind)
    _complete_spec(spec, top_schema)
    jt = spec.get("jobTemplate")
    if isinstance(jt, dict) and isinstance(jt.get("spec"), dict):
        jt_schema = (top_schema.get("properties", {}).get("jobTemplate", {})
                    .get("properties", {}).get("spec", {}))
        _complete_spec(jt["spec"], jt_schema)


def _golden(kind, schema):
    spec = {}
    for k in schema.get("required", []):
        if k in schema.get("properties", {}):
            spec[k] = _fill(schema["properties"][k])
    cr = {"apiVersion": "kubeadp.io/v1alpha1", "kind": kind,
          "metadata": {"name": "cluster" if kind == "KubeadpConfig" else "cov-x"},
          "spec": spec}
    _apply_job_defaults(kind, cr)
    if kind == "CronJob" and isinstance(cr["spec"].get("schedule"), str):
        cr["spec"]["schedule"] = "*/5 * * * *"  # a valid cron (the fill default is not)
    return cr


def _place(cr, parts, anchor, sub, value):
    if not parts:
        cr["spec"] = value
        return
    if anchor is None:
        node = cr["spec"]
        for i, p in enumerate(parts):
            name = p[:-2] if p.endswith("[]") else p
            last = i == len(parts) - 1
            if last:
                node[name] = value
            else:
                if not isinstance(node.get(name), (dict, list)):
                    node[name] = {}
                node = node[name]
        return
    # anchor list: replace it with `value` (a list)
    node = cr["spec"]
    for name in anchor[:-1]:
        if not isinstance(node.get(name), dict):
            node[name] = {}
        node = node[name]
    node[anchor[-1]] = value


def _repair(value, schema, depth=0):
    if depth > 30:
        return value
    schema = _pick(schema)
    if not isinstance(schema, dict) or _freeform(schema):
        return value
    t = schema.get("type")
    if t == "object" or (isinstance(value, dict) and "properties" in schema):
        if not isinstance(value, dict):
            return value
        props = schema.get("properties", {})
        for k in schema.get("required", []):
            if k not in value and k in props:
                value[k] = _fill(props[k], depth + 1)
        if _is_context(schema) and isinstance(value.get("type"), str) and value["type"] in _CTX_SUB:
            for k, v in _CTX_SUB[value["type"]].items():
                value.setdefault(k, copy.deepcopy(v))
            value.setdefault("mountPath", "/ctx-a")
        for k in list(value):
            if k in props:
                _repair(value[k], props[k], depth + 1)
        return value
    if t == "array" and isinstance(value, list):
        items = schema.get("items", {})
        for v in value:
            _repair(v, items, depth + 1)
        return value
    return value


_CACHE = {}
_QTY_CACHE = {}


def _spec_schema(kind):
    if kind not in _CACHE:
        schema, _st, _tr = cv._schemas_for_kind(kind, _REPO)
        _CACHE[kind] = schema
    return _CACHE[kind]


def _points(kind):
    for d in surfaces.load_crds():
        if d["kind"] == kind:
            return list(d["spec_field_paths"])
    return []


def _quantity_paths(kind):
    """spec paths whose CEL rule demands a k8s resource quantity (a plain
    string field the schema does not constrain by pattern)."""
    if kind not in _QTY_CACHE:
        out = set()
        for path, _rule, _imm, message in cv._kind_cel_rules(kind, _REPO):
            if "resource quantity" in message:
                out.add("spec." + path if not path.startswith("spec.") else path)
        _QTY_CACHE[kind] = out
    return _QTY_CACHE[kind]


_PATH_CACHE = {}


def _path_paths(kind):
    """spec list paths whose CEL rule demands absolute paths (the schema does
    not constrain the items by pattern)."""
    if kind not in _PATH_CACHE:
        out = set()
        for path, _rule, _imm, message in cv._kind_cel_rules(kind, _REPO):
            if "must be absolute" in message:
                out.add("spec." + path if not path.startswith("spec.") else path)
        _PATH_CACHE[kind] = out
    return _PATH_CACHE[kind]


def values_for(kind, point):
    """(good1, good2, bad, exception-or-None) for a spec field point."""
    schema = _spec_schema(kind)
    parts = _parts(point)
    node = _node_for(schema, point) if parts else schema
    if node is None:
        return (None, None, None, "no schema node")
    if not parts:
        # the point is `spec` itself: the value is the whole spec object
        g1 = _fill_object(schema)
        g2 = _second_value(g1, schema)
        return (g1, g2, _bad_value(schema), None)
    anchor, sub = _anchor_and_sub(parts)
    if anchor is None:
        # a plain field path (the field itself may be a list or an object)
        if point in _quantity_paths(kind):
            return (_SAMPLES["quantity"][0], _SAMPLES["quantity"][1],
                    _BAD["quantity"], None)
        if point in _path_paths(kind):
            return (["/a"], ["/b"], ["rel"], None)
        # a `model` is a free string in the schema but must name a real (mock)
        # model for the value to be usable on a cluster.
        if parts and parts[-1] == "model" and isinstance(node, dict) \
                and node.get("type") == "string" and "enum" not in node \
                and not node.get("pattern"):
            return ("mock-model-a", "mock-model-b", 123, None)
        g1, g2, bad = _value_for(node)
        return (g1, g2, bad, "free-form" if _freeform(node) else None)
    # a point under a list
    if "spec." + ".".join(anchor) in _path_paths(kind):
        return (["/a"], ["/b"], ["rel"], None)
    lnode = _list_node(schema, anchor)
    items = lnode.get("items", {}) if isinstance(lnode, dict) else {}
    g1, g2, bad, exc = _anchor_leaf_values(schema, anchor, sub, items)
    return (g1, g2, bad, exc)


def self_check():
    report = {}
    for kind in KINDS:
        schema = _spec_schema(kind)
        base = _golden(kind, schema)
        ok, fails, exc = 0, [], 0
        for point in _points(kind):
            g1, g2, bad, exc_reason = values_for(kind, point)
            if exc_reason:
                exc += 1
                continue
            # good values accepted (with repair of required siblings)
            good_ok = True
            for v in (g1, g2):
                cr = copy.deepcopy(base)
                parts = _parts(point)
                anchor, sub = _anchor_and_sub(parts)
                _place(cr, parts, anchor, sub, copy.deepcopy(v))
                _apply_job_defaults(kind, cr)
                _repair(cr["spec"], schema)
                _apply_pairs(kind, cr)
                try:
                    cv.validate_cr(cr, _REPO)
                except cv.CRDValidationError as e:
                    good_ok = False
                    fails.append((point, "good rejected", str(e)))
                    break
            if not good_ok:
                continue
            # bad value refused (no repair)
            cr = copy.deepcopy(base)
            parts = _parts(point)
            anchor, sub = _anchor_and_sub(parts)
            _place(cr, parts, anchor, sub, copy.deepcopy(bad))
            try:
                cv.validate_cr(cr, _REPO)
                fails.append((point, "bad accepted", repr(bad)))
                continue
            except cv.CRDValidationError:
                pass
            ok += 1
        report[kind] = {"total": len(_points(kind)), "ok": ok,
                        "exceptions": exc, "fails": fails}
    return report


def exceptions():
    """The fields whose schema does not yield an offline-rejectable bad value
    (the free-form ``x-kubernetes-preserve-unknown-fields`` maps: the validator
    accepts anything there).  point -> reason."""
    out = {}
    for kind in KINDS:
        for point in _points(kind):
            _g1, _g2, _bad, reason = values_for(kind, point)
            if reason:
                out["%s.%s" % (kind, point)] = reason
    return out
