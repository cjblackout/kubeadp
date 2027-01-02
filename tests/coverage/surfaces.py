#!/usr/bin/env python3
"""Single surface registry extracted directly from kubeadp product sources.

One module, one source of truth per surface kind, every list generated from
the product code. A source that yields nothing raises (a changed format must
fail loudly here, not silently drop a surface kind).

Surface kinds and their product sources:
  - rest_routes        internal/server/authz.go RouteAuthzTable
  - worker_routes      src/kubeadp-agent/docs/routes.json (+ probe/metrics routes)
  - cli_commands       src/kubeadp-agent/docs/cli-reference.md (kubeadp-cli)
  - crd_spec_fields    charts/kubeadp/crds/*.yaml spec schemas walked in
                       parallel with the api/v1alpha1 Go types; a field whose
                       Go type comes from a Kubernetes package is ONE surface
                       (the schema is copied verbatim); nodes the Go types do
                       not cover keep the YAML-only rules (a schema copied
                       from Kubernetes / an untyped map with
                       x-kubernetes-preserve-unknown-fields is ONE field)
  - crd_defaults       `default:` values in the same schemas
  - crd_rules          every spec validation rule (enum, pattern, minimum,
                       maximum, required field, CEL rule) as its own surface
  - conditions         condition kind + type + status + reason sites set by
                       the code (kind from the object the condition is set on)
  - metrics            prometheus metric names (controllers, server A2A,
                       daemon GET /metrics)
  - events             event reasons recorded by the controllers
  - kubeadp_io_keys    kubeadp.io/* annotations, labels and finalizers
  - helm_values_keys   charts/kubeadp/values.yaml (nested dotted keys)
  - dashboard_pages    ui/src/App.tsx routes (console pages)
  - sidebar_entries    ui/src/components/Layout.tsx NavLinks
  - a2a_policy_actions effect:action pairs from the A2APolicy CRD enums

Consumed by tests/stress/gen-cases.py (via --json) and
tests/system/coverage.py (via import).
"""

from __future__ import annotations

import functools
import json
import pathlib
import re
import sys
from typing import Any

import yaml

REPO_ROOT = pathlib.Path(__file__).resolve().parents[2]

HTTP_METHODS = {
    "MethodGet": "GET",
    "MethodPost": "POST",
    "MethodPut": "PUT",
    "MethodPatch": "PATCH",
    "MethodDelete": "DELETE",
}

ROUTE_RE = re.compile(
    r'\{\s*Method:\s*http\.(Method\w+),\s*Pattern:\s*"([^"]+)",\s*'
    r'Resource:\s*"([^"]+)",\s*Verb:\s*"([^"]+)"'
    r'(?:,\s*Subresource:\s*"([^"]+)")?\s*\}'
)

ROUTE_ROW_RE = re.compile(
    r'\{http\.(Method\w+),\s*"([^"]+)",\s*'
    r'(?:rbac\("([^"]*)",\s*"([^"]*)",\s*"([^"]*)"\)|right\{kind:\s*(\w+)\})'
)

UI_ROUTE_RE = re.compile(
    r'<Route\s+(?:index|path="([^"]+)")\s+element=\{<(\w+)'
)
SIDEBAR_NAV_RE = re.compile(
    r'<NavLink[^>]*\bto="([^"]+)"|^\s*to:\s*[\'"]([^\'"]+)[\'"]', re.M
)

METRIC_NAME_RE = re.compile(r'Name:\s*"(kubeadp_[a-z0-9_]+)"')
EVENT_RE = re.compile(
    r'(?:Eventf\([^;{]*?|\.Event\([^,]+,)\s*(?:corev1\.)?EventType(?:Normal|'
    r'Warning),\s*"([A-Za-z0-9._-]+)"(?!\s*\+)'
)
KUBEADP_IO_RE = re.compile(r'"(kubeadp\.io/[a-zA-Z0-9._-]+)"')
_CONST_LINE_RE = re.compile(
    r'^\s*(?:const\s+)?([A-Za-z_]\w*)(?:\s+[\w.*]+)?\s*=\s*"([A-Za-z0-9._-]+)"'
)


def _go_string_consts(text: str) -> dict[str, str]:
    """Extract string constants declared with Go's ``const`` keyword only.

    Ignoring bare variable/field assignments prevents local names like
    ``reason = "JobStalled"`` or ``cond.Reason = "ProviderQuotaOK"`` from
    polluting the global constant table.
    """
    out: dict[str, str] = {}
    # Single-line const declarations: const Name [Type] = "value"
    for m in re.finditer(
        r'^\s*const\s+([A-Za-z_]\w*)(?:\s+[\w.*]+)?\s*=\s*"([A-Za-z0-9._-]+)"',
        text, re.M
    ):
        out[m.group(1)] = m.group(2)
    # Grouped const ( ... ) blocks
    for m in re.finditer(r'^\s*const\s*\((.*?)\n\s*\)', text, re.M | re.S):
        for line in m.group(1).splitlines():
            line = line.split("//", 1)[0].strip()
            if not line:
                continue
            lm = _CONST_LINE_RE.match(line)
            if lm:
                out[lm.group(1)] = lm.group(2)
    return out


def _pair_var_assignments(
    fn_body: str, status_var: str, reason_var: str,
    consts: dict[str, str], helpers: dict[str, set[str]],
    var_values: dict[str, set[str]] | None = None,
) -> list[tuple[set[str], set[str]]]:
    """Pair assignments to (status_var, reason_var) per branch instead of
    taking the Cartesian product across the whole function.
    """
    assign_re = re.compile(
        r'(?<![\w.])(' + re.escape(status_var) + '|' + re.escape(reason_var)
        + r')\s*:?=\s*(?!=)([^\n]+)'
    )
    depth = 0
    top_s: set[str] = set()
    top_r: set[str] = set()
    branches: list[tuple[set[str], set[str], bool, bool]] = []
    cur_s: set[str] = set()
    cur_r: set[str] = set()
    saw_s = False
    saw_r = False
    in_branch = False
    branch_start_depth = 0
    for line in fn_body.splitlines():
        code = line.split("//", 1)[0]
        opens = code.count("{")
        closes = code.count("}")
        if not in_branch and depth == 1 and re.match(r'\s*(?:if\b|else\b|\}\s*else\b)', code):
            in_branch = True
            branch_start_depth = depth
            cur_s, cur_r, saw_s, saw_r = set(), set(), False, False
        elif in_branch and re.match(r'\s*\}\s*else\b', code) and depth == branch_start_depth + 1:
            if saw_s or saw_r:
                branches.append((cur_s, cur_r, saw_s, saw_r))
            cur_s, cur_r, saw_s, saw_r = set(), set(), False, False
        for m in assign_re.finditer(code):
            vals = _value_set(m.group(2), consts, helpers, var_values)
            target = m.group(1)
            if in_branch:
                if target == status_var:
                    saw_s = True
                    cur_s.update(vals)
                else:
                    saw_r = True
                    cur_r.update(vals)
            elif depth == 1:
                (top_s if target == status_var else top_r).update(vals)
        depth += opens - closes
        if in_branch and depth <= branch_start_depth:
            if saw_s or saw_r:
                branches.append((cur_s, cur_r, saw_s, saw_r))
            cur_s, cur_r, saw_s, saw_r = set(), set(), False, False
            in_branch = False
    if not branches:
        return [(top_s, top_r)] if (top_s and top_r) else []
    pairs: list[tuple[set[str], set[str]]] = []
    if top_s and top_r:
        pairs.append((top_s, top_r))
    for bs, br, bsaw, rsaw in branches:
        sv = bs if bsaw else top_s
        rv = br if rsaw else top_r
        if sv and rv:
            pairs.append((sv, rv))
    return pairs

# Controller source files whose conditions apply to another resource than the
# kind their name suggests.
_KIND_OVERRIDES = {
    "agent_conditions": "Agent",
    "agent_state": "Agent",
    "agent_hosts": "Agent",
    "job_state": "Job",
    "job_lifecycle": "Job",
    "job_sync": "Job",
    "job_scheduling": "Job",
    "worker_sync": "Agent",
    "team_status": "Team",
    "orchestrator_reconcile": "AgentSession",
    "agentsession_apply": "AgentSession",
    "share": "AgentSession",
    "config_resolver": "KubeadpConfig",
    "template_merge": "AgentTemplate",
    "template_rules": "AgentTemplate",
    "mount_visibility": "Agent",
    "stall_policy": "Job",
}


def read_text(path: pathlib.Path) -> str:
    try:
        return path.read_text(encoding="utf-8", errors="replace")
    except OSError:
        return ""


def _require(source: str, items: Any) -> Any:
    """A surface source that yields nothing is an error, not an empty list."""
    if not items:
        raise RuntimeError(
            "surface source %r yielded nothing; the product format changed "
            "and this extractor must be repaired" % source
        )
    return items


def _controller_files() -> list[pathlib.Path]:
    out = []
    for rel in ("internal/controller", "api/v1alpha1"):
        d = REPO_ROOT / rel
        if d.is_dir():
            out.extend(p for p in sorted(d.glob("*.go")) if not p.name.endswith("_test.go"))
    return out


def load_rest_routes() -> list[dict[str, str]]:
    """Return every route of the server: from the one route table in
    internal/server/routes.go, or, where that does not exist yet, from
    RouteAuthzTable in authz.go and the registrations in server.go."""
    table = REPO_ROOT / "internal" / "server" / "routes.go"
    if table.exists():
        rows = ROUTE_ROW_RE.findall(read_text(table))
        out = []
        for method, pattern, resource, verb, sub, kind in _require("internal/server/routes.go routes", rows):
            row = {"method": HTTP_METHODS.get(method, method), "pattern": pattern,
                   "resource": resource, "verb": verb, "subresource": sub}
            if resource:
                out.append(row)
            elif kind != "kSignedIn" and not pattern.endswith("/jobs"):  # /jobs/ is the same route
                out.append({**row, "pattern": pattern.rstrip("/"), "public": "true"})
        return _merge_public_routes(out)
    text = read_text(REPO_ROOT / "internal" / "server" / "authz.go")
    routes: list[dict[str, str]] = []
    for m in ROUTE_RE.finditer(text):
        method = HTTP_METHODS.get(m.group(1), m.group(1))
        routes.append(
            {
                "method": method,
                "pattern": m.group(2),
                "resource": m.group(3),
                "verb": m.group(4),
                "subresource": m.group(5) or "",
            }
        )
    routes = _require("internal/server/authz.go RouteAuthzTable", routes)
    return _merge_public_routes(routes)


def _merge_public_routes(routes: list[dict[str, str]]) -> list[dict[str, str]]:
    """Add the server routes that live outside the authed chain and are
    therefore absent from RouteAuthzTable: the unauthenticated probes, the
    token-authenticated share-link pages and the A2A mesh control plane the
    daemons authenticate themselves (internal/server/server.go)."""
    text = read_text(REPO_ROOT / "internal" / "server" / "server.go")
    lines = text.splitlines()
    extra: list[dict[str, str]] = []
    # chi prefixes stack: r.Route("<path>", ...) opens a block that ends when
    # the brace depth returns to the level at which it was opened.
    prefixes: list[tuple[str, int]] = []
    depth = 0
    reg_re = re.compile(r'\br\.(Get|Post|Put|Delete|Patch)\("(/[^"]*)"')
    route_re = re.compile(r'\br\.Route\("(/[^"]*)",\s*func\(')
    known = {(r["method"], r["pattern"]) for r in routes}
    for line in lines:
        for pfx, lvl in list(prefixes):
            if depth <= lvl:
                prefixes.remove((pfx, lvl))
        m = route_re.search(line)
        if m:
            prefixes.append((m.group(1), depth))
        else:
            m = reg_re.search(line)
            if m and prefixes and prefixes[-1][0] == "/s/{token}":
                path = prefixes[-1][0] + ("" if m.group(2) == "/" else m.group(2))
                meth = m.group(1).upper()
                if path and (meth, path) not in known:
                    extra.append({"method": meth, "pattern": path,
                                  "resource": "", "verb": "",
                                  "subresource": "", "public": "true"})
            elif m and not prefixes:
                # Top-level registration (probes, A2A mesh routes): keep only
                # paths the authz table does not already gate.
                path = m.group(2)
                meth = m.group(1).upper()
                if (meth, path) not in known:
                    extra.append({"method": meth, "pattern": path,
                                  "resource": "", "verb": "",
                                  "subresource": "", "public": "true"})
        depth += line.count("{") - line.count("}")
    # /metrics is registered with r.Handle (promhttp), not a chi method;
    # it is a real public endpoint the journeys read.
    if ("GET", "/metrics") not in known:
        extra.append({"method": "GET", "pattern": "/metrics",
                      "resource": "", "verb": "",
                      "subresource": "", "public": "true"})
    if extra:
        routes = routes + extra
    return routes


# ---------------------------------------------------------------------------
# CRDs
# ---------------------------------------------------------------------------
def _walk_schema(
    node: Any,
    path: str,
    enums: list[tuple[str, list[Any]]],
    required: list[tuple[str, list[str]]],
    cel_rules: list[tuple[str, str, bool, str]],
    durations: list[str] | None = None,
    duration_paths: list[dict[str, Any]] | None = None,
) -> None:
    if not isinstance(node, dict):
        return
    if durations is not None and path:
        desc = node.get("description")
        if isinstance(desc, str) and "duration" in desc.lower():
            leaf = path.rsplit(".", 1)[-1].rstrip("[]")
            if leaf and leaf not in durations:
                durations.append(leaf)
    if duration_paths is not None and path:
        desc = node.get("description")
        if isinstance(desc, str) and "duration" in desc.lower():
            duration_paths.append(
                {
                    "path": path,
                    "type": node.get("type", ""),
                    "format": node.get("format", ""),
                    "has_pattern": "pattern" in node,
                }
            )
    if "enum" in node and isinstance(node["enum"], list):
        if (path, node["enum"]) not in enums:
            enums.append((path, node["enum"]))
    # Combinator-wrapped subschemas (allOf/anyOf/oneOf) describe the same
    # node: recurse into the branches with the SAME path so enums and rules
    # under them are not lost (e.g. Agent spec.engine is allOf-wrapped).
    for comb in ("allOf", "anyOf", "oneOf"):
        branches = node.get(comb)
        if isinstance(branches, list):
            for branch in branches:
                if isinstance(branch, dict):
                    _walk_schema(
                        branch, path, enums, required, cel_rules,
                        durations, duration_paths,
                    )
    if "required" in node and isinstance(node["required"], list):
        if path.startswith("spec"):
            required.append((path, node["required"]))
    if "x-kubernetes-validations" in node and isinstance(
        node["x-kubernetes-validations"], list
    ):
        for rule_obj in node["x-kubernetes-validations"]:
            if isinstance(rule_obj, dict) and "rule" in rule_obj:
                rule_str = str(rule_obj["rule"])
                cel_rules.append(
                    (
                        path,
                        rule_str,
                        "oldSelf" in rule_str,
                        str(rule_obj.get("message", "")),
                    )
                )
    props = node.get("properties")
    if isinstance(props, dict):
        for k, v in props.items():
            if path == "" and k == "status":
                continue
            child = f"{path}.{k}" if path else k
            _walk_schema(v, child, enums, required, cel_rules, durations, duration_paths)
    items = node.get("items")
    if isinstance(items, dict):
        _walk_schema(items, f"{path}[]", enums, required, cel_rules, durations, duration_paths)
    add_props = node.get("additionalProperties")
    if isinstance(add_props, dict):
        _walk_schema(add_props, f"{path}.*", enums, required, cel_rules, durations, duration_paths)


def _collect_fields(
    node: Any,
    path: str,
    fields: list[str],
    defaults: list[tuple[str, Any]],
) -> None:
    """Full-depth spec field paths for the coverage universe.

    A node with x-kubernetes-preserve-unknown-fields (a schema copied from
    Kubernetes such as the pod spec, or an untyped map) counts as ONE field;
    its unknown innards are not enumerable surfaces. Dynamic map keys
    (additionalProperties) are likewise not enumerable: the map field itself
    is the surface.
    """
    if not isinstance(node, dict):
        return
    opaque = bool(node.get("x-kubernetes-preserve-unknown-fields"))
    is_map = "additionalProperties" in node and "properties" not in node
    if path and ".*" not in path and path not in fields:
        fields.append(path)
    if "default" in node and path and ".*" not in path:
        defaults.append((path, node["default"]))
    if opaque or is_map:
        return
    props = node.get("properties")
    if isinstance(props, dict):
        for k, v in props.items():
            _collect_fields(v, f"{path}.{k}" if path else k, fields, defaults)
    items = node.get("items")
    if isinstance(items, dict):
        _collect_fields(items, f"{path}[]", fields, defaults)


# ---------------------------------------------------------------------------
# Go API types (api/v1alpha1): collapse schemas copied from Kubernetes
# ---------------------------------------------------------------------------
_K8S_IMPORT_PREFIXES = ("k8s.io/", "sigs.k8s.io/")

_GO_TYPES: dict[str, Any] | None = None


def _go_imports(text: str) -> dict[str, str]:
    """alias -> import path of one Go file."""
    out: dict[str, str] = {}
    block = re.search(r"^import\s*\(", text, re.M)
    if block:
        seg = text[block.end():text.index(")", block.end())]
        for line in seg.splitlines():
            line = line.strip()
            if not line or line.startswith("//"):
                continue
            m = re.match(r'(?:(\w+)\s+)?"([^"]+)"', line)
            if m:
                alias = m.group(1) or m.group(2).rsplit("/", 1)[-1]
                out[alias] = m.group(2)
    else:
        for m in re.finditer(r'^import\s+(?:(\w+)\s+)?"([^"]+)"', text, re.M):
            alias = m.group(1) or m.group(2).rsplit("/", 1)[-1]
            out[alias] = m.group(2)
    return out


def _go_brace(text: str, open_at: int) -> str:
    depth = 0
    for i in range(open_at, len(text)):
        if text[i] == "{":
            depth += 1
        elif text[i] == "}":
            depth -= 1
            if depth == 0:
                return text[open_at + 1:i]
    return text[open_at + 1:]


def _go_struct_fields(body: str) -> dict[str, str]:
    """json tag name -> type expression for each tagged field of a struct."""
    out: dict[str, str] = {}
    for line in body.splitlines():
        line = line.strip()
        if not line or line.startswith("//"):
            continue
        m = re.match(r"(\w+)\s+([\w.\[\]*]+)\s+`(.*)`", line)
        if not m:
            continue
        jm = re.search(r'json:"([^"]*)"', m.group(3))
        if not jm:
            continue
        json_name = jm.group(1).split(",")[0]
        if json_name:
            out[json_name] = m.group(2)
    return out


def _go_api_types() -> dict[str, Any]:
    """Parse api/v1alpha1/*.go into {structs, aliases, imports}; cached.

    structs: name -> {json name: type expr}; aliases: name -> target expr
    (named basic types); imports: alias -> import path.
    """
    global _GO_TYPES
    if _GO_TYPES is not None:
        return _GO_TYPES
    structs: dict[str, dict[str, str]] = {}
    aliases: dict[str, str] = {}
    imports: dict[str, str] = {}
    api_dir = REPO_ROOT / "api" / "v1alpha1"
    for go_file in sorted(api_dir.glob("*.go")):
        if go_file.name.endswith("_test.go"):
            continue
        text = read_text(go_file)
        for alias, path in _go_imports(text).items():
            imports.setdefault(alias, path)
        for m in re.finditer(r"^type\s+(\w+)\s+struct\s*\{", text, re.M):
            structs[m.group(1)] = _go_struct_fields(_go_brace(text, m.end() - 1))
        for m in re.finditer(r"^type\s+(\w+)\s+=?\s*([A-Za-z][\w.]*)\s*$",
                             text, re.M):
            if m.group(1) not in structs:
                aliases[m.group(1)] = m.group(2)
    # Flatten inline-embedded local structs (their properties are part of
    # the parent's schema); a Kubernetes type embedded inline is remembered
    # under a reserved key: properties not in the struct itself belong to
    # it (controller-gen flattens the embedded schema into the parent).
    classify_go = {"structs": structs, "aliases": aliases, "imports": imports}
    effective: dict[str, dict[str, str]] = {}

    def expand(name: str, seen: frozenset[str]) -> dict[str, str]:
        if name in effective:
            return effective[name]
        if name in seen or name not in structs:
            return {}
        out: dict[str, str] = {}
        k8s_inline: list[str] = []
        for key, expr in structs[name].items():
            if key == "":  # inline embed
                cls, base = _classify_go_type(expr, classify_go)
                if cls == "struct":
                    out.update(expand(base, seen | {name}))
                elif cls == "k8s":
                    k8s_inline.append(expr)
                continue
            out[key] = expr
        if k8s_inline:
            out["\x00k8s"] = k8s_inline[0]
        effective[name] = out
        return out

    for name in structs:
        expand(name, frozenset())
    _GO_TYPES = {"structs": structs, "effective": effective,
                 "aliases": aliases, "imports": imports}
    return _GO_TYPES


def _go_field_expr(fields: dict[str, str], key: str) -> str | None:
    """Type expression of a struct field; an unknown key of a struct that
    embeds a Kubernetes type inline belongs to that embedded type."""
    if key in fields:
        return fields[key]
    return fields.get("\x00k8s")


def _classify_go_type(expr: str, go: dict[str, Any]) -> tuple[str, str]:
    """Classify a Go field type expression.

    Returns (class, base): 'k8s' (a type from a Kubernetes package: the
    field is ONE surface, its schema is copied), 'struct' (a local
    api/v1alpha1 struct: recurse, base is the struct name), 'basic'
    (scalar/unresolvable leaf), 'map' (dynamic map: one surface), or
    'list' (base is the still-unclassified element expression).
    """
    t = expr.strip()
    while t.startswith("*"):
        t = t[1:]
    if t.startswith("map["):
        return "map", t
    if t.startswith("[]"):
        return "list", t[2:]
    hops = 0
    while t in go["aliases"] and hops < 5:
        t = go["aliases"][t]
        while t.startswith("*"):
            t = t[1:]
        hops += 1
    if "." in t:
        path = go["imports"].get(t.rsplit(".", 1)[0])
        if path is not None and path.startswith(_K8S_IMPORT_PREFIXES):
            return "k8s", t
        return "basic", t
    if t in go["structs"]:
        return "struct", t
    return "basic", t


def _walk_spec_fields(
    node: Any,
    path: str,
    struct_fields: dict[str, str] | None,
    go: dict[str, Any],
    fields: list[str],
    defaults: list[tuple[str, Any]],
) -> None:
    """Full-depth spec field paths walked in parallel with the Go types.

    A field whose Go type comes from a Kubernetes package is ONE surface
    (the schema is copied verbatim); its properties are not enumerable
    product surfaces. Nodes the Go types do not cover fall back to the
    YAML-only rules of _collect_fields. Dynamic map keys ('.*') are not
    enumerable; the map field itself is the surface.
    """
    if not isinstance(node, dict):
        return
    props = node.get("properties")
    if not isinstance(props, dict):
        return
    for key, child in props.items():
        if not isinstance(child, dict):
            continue
        child_path = f"{path}.{key}" if path else key
        if ".*" in child_path:
            continue
        if child_path not in fields:
            fields.append(child_path)
        if "default" in child:
            defaults.append((child_path, child["default"]))
        if child.get("x-kubernetes-preserve-unknown-fields") or (
                "additionalProperties" in child
                and "properties" not in child):
            continue
        expr = _go_field_expr(struct_fields or {}, key)
        if expr is None:
            _collect_fields(child, child_path, fields, defaults)
            continue
        cls, base = _classify_go_type(expr, go)
        if cls in ("k8s", "basic", "map"):
            continue
        if cls == "list":
            inner_cls, inner_base = _classify_go_type(base, go)
            items = child.get("items")
            items_path = f"{child_path}[]"
            if isinstance(items, dict):
                if items_path not in fields:
                    fields.append(items_path)
                if "default" in items:
                    defaults.append((items_path, items["default"]))
                if inner_cls == "struct":
                    _walk_spec_fields(items, items_path,
                                      go["effective"][inner_base], go,
                                      fields, defaults)
                elif inner_cls in ("k8s", "basic", "map"):
                    pass
                else:
                    _collect_fields(items, items_path, fields, defaults)
            continue
        _walk_spec_fields(child, child_path, go["effective"][base], go,
                          fields, defaults)


def _walk_rules(node: Any, path: str,
                rules: list[tuple[str, str, str, dict]]) -> None:
    """Validation rules of the spec subtree as (id, keyword, message, meta).

    Every enum / pattern / minimum / maximum / required-field / CEL rule
    is its own surface (a case must show the server refusing the value).
    Rules inside collapsed Kubernetes subtrees are included: the API
    server enforces those too. CEL ids carry the rule index (#cel0, ...).
    meta carries the value the case must violate: the enum values, the
    pattern regex, the numeric limit, the CEL expression (+ immutable).
    """
    if not isinstance(node, dict):
        return
    for kw in ("enum", "pattern", "minimum", "maximum",
               "exclusiveMinimum", "exclusiveMaximum"):
        if kw in node and path:
            key = {"exclusiveMinimum": "minimum",
                   "exclusiveMaximum": "maximum"}.get(kw, kw)
            meta: dict[str, Any] = {"keyword": kw}
            if key == "enum":
                meta["values"] = node[kw]
            elif key in ("minimum", "maximum"):
                meta["limit"] = node[kw]
            else:
                meta["pattern"] = node[kw]
            rules.append((f"{path}#{key}", key,
                          str(node.get("description") or ""), meta))
    for i, v in enumerate(node.get("x-kubernetes-validations") or []):
        if isinstance(v, dict) and "rule" in v:
            rules.append((f"{path}#cel{i}", "cel",
                          str(v.get("message") or v["rule"]),
                          {"rule": v["rule"],
                           "immutable": "oldSelf" in str(v.get("rule", ""))}))
    props = node.get("properties")
    if isinstance(props, dict):
        for f in node.get("required") or []:
            if isinstance(f, str) and f in props:
                child = f"{path}.{f}" if path else f
                rules.append((f"{child}#required", "required",
                              "field is required", {}))
        for k, v in props.items():
            _walk_rules(v, f"{path}.{k}" if path else k, rules)
    items = node.get("items")
    if isinstance(items, dict):
        _walk_rules(items, f"{path}[]", rules)
    add_props = node.get("additionalProperties")
    if isinstance(add_props, dict):
        _walk_rules(add_props, f"{path}.*", rules)


@functools.lru_cache(maxsize=1)
def load_crds() -> list[dict[str, Any]]:
    """Return every CRD and its spec validation rules from charts/kubeadp/crds.

    Read once per process; every caller gets the same list and must not change it.
    """
    crd_dir = REPO_ROOT / "charts" / "kubeadp" / "crds"
    out: list[dict[str, Any]] = []
    for crd_file in sorted(crd_dir.glob("*.yaml")):
        doc = yaml.load(read_text(crd_file), Loader=getattr(yaml, "CSafeLoader", yaml.SafeLoader))
        if not isinstance(doc, dict):
            continue
        spec = doc.get("spec", {})
        names = spec.get("names", {})
        kind = names.get("kind", crd_file.stem)
        plural = names.get("plural", "")
        versions = spec.get("versions", [])
        schema = (
            versions[0].get("schema", {}).get("openAPIV3Schema", {})
            if versions
            else {}
        )
        enums: list[tuple[str, list[Any]]] = []
        required: list[tuple[str, list[str]]] = []
        cel_rules: list[tuple[str, str, bool, str]] = []
        durations: list[str] = []
        duration_paths: list[dict[str, Any]] = []
        _walk_schema(schema, "", enums, required, cel_rules, durations, duration_paths)
        spec_props = (
            schema.get("properties", {}).get("spec", {}).get("properties", {})
        )
        spec_fields = list(spec_props.keys()) if isinstance(spec_props, dict) else []
        field_paths: list[str] = []
        defaults: list[tuple[str, Any]] = []
        go = _go_api_types()
        struct_fields = go["effective"].get(kind)
        if struct_fields is None:
            # No Go struct for this kind: YAML-only rules (as before).
            _collect_fields(schema, "", field_paths, defaults)
        else:
            _walk_spec_fields(schema, "", struct_fields, go,
                              field_paths, defaults)
        rules: list[tuple[str, str, str, dict]] = []
        _walk_rules(schema.get("properties", {}).get("spec", {}), "spec",
                    rules)
        out.append(
            {
                "kind": kind,
                "plural": plural,
                "file_stem": crd_file.stem,
                "spec_fields": spec_fields,
                "spec_field_paths": [p for p in field_paths if p.startswith("spec")],
                "defaults": [{"path": p, "value": v} for p, v in defaults
                             if p.startswith("spec")],
                "crd_rules": [
                    {"id": "%s.%s" % (kind, rid), "keyword": kw,
                     "message": msg, "meta": meta}
                    for rid, kw, msg, meta in rules
                ],
                "enums": enums,
                "durations": durations,
                "duration_paths": duration_paths,
                "required": required,
                "cel_rules": cel_rules,
                "immut_count": sum(1 for c in cel_rules if c[2]),
            }
        )
    return _require("charts/kubeadp/crds/*.yaml", out)


# ---------------------------------------------------------------------------
# CLI
# ---------------------------------------------------------------------------
def load_cli_commands() -> list[str]:
    """Return every kubeadp-cli command and subcommand from cli-reference.md.

    Format: sections '## `kubeadp-cli <group>`' hold bullet lists
    '- `<group> <sub> [flags]` — ...'; a 'Top-Level Commands' table lists the
    non-group commands. Group names themselves are not runnable commands.
    """
    text = read_text(REPO_ROOT / "src" / "kubeadp-agent" / "docs" / "cli-reference.md")
    cmds: list[str] = []
    groups: set[str] = set()
    section: str = ""
    for line in text.splitlines():
        m = re.match(r"^##\s+`kubeadp-cli\s+([a-z0-9-]+)`", line)
        if m:
            section = "group"
            groups.add(m.group(1))
            continue
        if re.match(r"^##\s+Top-Level Commands", line):
            section = "top"
            continue
        if section == "group":
            m = re.match(r"^-\s+`([a-z0-9-]+)\s+([a-z0-9-]+)[^`]*`", line)
            if m:
                cmd = f"{m.group(1)} {m.group(2)}"
                if cmd not in cmds:
                    cmds.append(cmd)
        elif section == "top":
            m = re.match(r"^\|\s*`([a-z0-9-]+)`", line)
            if m and m.group(1) not in groups and m.group(1) not in cmds:
                cmds.append(m.group(1))
    return _require("src/kubeadp-agent/docs/cli-reference.md", cmds)


# ---------------------------------------------------------------------------
# Conditions, metrics, events, annotations/labels/finalizers
# ---------------------------------------------------------------------------
def _file_kind(path: pathlib.Path, text: str) -> str:
    stem = path.stem
    if stem in _KIND_OVERRIDES:
        return _KIND_OVERRIDES[stem]
    for known in ("agentsession", "agenttemplate", "a2apolicy", "cronjob",
                  "credential", "kubeadpconfig"):
        if known in stem:
            return {"agentsession": "AgentSession", "agenttemplate": "AgentTemplate",
                    "a2apolicy": "A2APolicy", "cronjob": "CronJob",
                    "credential": "RunCredential",
                    "kubeadpconfig": "KubeadpConfig"}[known]
    if stem.startswith("job"):
        return "Job"
    if stem.startswith("agent"):
        return "Agent"
    if stem.startswith("team"):
        return "Team"
    if stem.startswith("project"):
        return "Project"
    if stem.startswith("quota"):
        return "Quota"
    return ""


_META_STATUS_CONSTS = {
    "ConditionTrue": "True",
    "ConditionFalse": "False",
    "ConditionUnknown": "Unknown",
}


def _go_functions(text: str) -> list[tuple[str, str]]:
    """(function name, body) for each top-level func of a Go file."""
    lines = text.split("\n")
    starts = [i for i, ln in enumerate(lines) if ln.startswith("func ")]
    out = []
    for idx, i in enumerate(starts):
        end = starts[idx + 1] if idx + 1 < len(starts) else len(lines)
        body = "\n".join(lines[i:end])
        m = re.match(r"func (?:\([^)]*\)\s*)?(\w+)\(", body)
        if m:
            out.append((m.group(1), body))
    return out


def _split_plus(s: str) -> list[str]:
    """Split a Go expression on '+' outside string literals."""
    parts: list[str] = []
    cur: list[str] = []
    inq = False
    for c in s:
        if c == '"':
            inq = not inq
            cur.append(c)
        elif c == "+" and not inq:
            parts.append("".join(cur))
            cur = []
        else:
            cur.append(c)
    parts.append("".join(cur))
    return [p.strip() for p in parts]


def _value_set(rhs: str, consts: dict[str, str],
               helpers: dict[str, set[str]],
               var_values: dict[str, set[str]] | None = None) -> set[str]:
    """Values a Go expression on a condition field can take."""
    rhs = rhs.strip().rstrip(",")
    if "+" in rhs:
        parts = _split_plus(rhs)
        if len(parts) > 1:
            sets: list[set[str]] = []
            for part in parts:
                vs = _value_set(part, consts, helpers, var_values)
                if not vs:
                    return set()
                sets.append(vs)
            out = {""}
            for s in sets:
                out = {a + b for a in out for b in s}
            return out
    if rhs.startswith('"') and rhs.endswith('"') and len(rhs) >= 2:
        return {rhs[1:-1]}
    short = rhs.split(".")[-1].strip()
    if short in _META_STATUS_CONSTS:
        return {_META_STATUS_CONSTS[short]}
    if short in consts:
        return {consts[short]}
    m = re.match(r"(\w+)\(", rhs)
    if m and m.group(1) in helpers:
        return set(helpers[m.group(1)])
    if var_values and re.fullmatch(r"\w+", rhs) and rhs in var_values:
        return set(var_values[rhs])
    return set()


def _resolve_field(raw: str, var_values: dict[str, set[str]],
                   consts: dict[str, str],
                   helpers: dict[str, set[str]]) -> set[str]:
    """Values for a literal field: expression or an identifier bound above."""
    vals = _value_set(raw, consts, helpers, var_values)
    if vals:
        return vals
    ident = raw.strip().rstrip(",")
    if re.fullmatch(r"\w+", ident) and ident in var_values:
        return set(var_values[ident])
    return set()


def _condition_literals(text: str) -> list[tuple[int, str]]:
    """(offset, body) of every metav1.Condition{...} literal, brace-matched."""
    out = []
    for m in re.finditer(r"metav1\.Condition\{", text):
        depth = 1
        j = m.end()
        while j < len(text) and depth:
            c = text[j]
            if c == "{":
                depth += 1
            elif c == "}":
                depth -= 1
            j += 1
        out.append((m.start(), text[m.end():j - 1]))
    return out


def _literal_field(body: str, name: str) -> str:
    m = re.search(name + r"\s*([^\n,}]+)", body)
    return m.group(1).strip() if m else ""


def _call_args(text: str, open_pos: int) -> list[str]:
    """Top-level comma-split arguments of the call whose '(' is at open_pos."""
    depth = 0
    args: list[str] = []
    cur = open_pos + 1
    i = open_pos
    while i < len(text):
        c = text[i]
        if c in "{[(":
            depth += 1
        elif c in "}])":
            depth -= 1
            if depth == 0:
                args.append(text[cur:i])
                break
        elif c == "," and depth == 1:
            args.append(text[cur:i])
            cur = i + 1
        i += 1
    return [a.strip() for a in args]


def _func_params(fn_body: str) -> list[str]:
    """Parameter names of a Go function (first token of each parameter)."""
    head = fn_body[:fn_body.find("{")]
    if head.startswith("func ("):
        depth = 0
        i = 5
        while i < len(head):
            if head[i] == "(":
                depth += 1
            elif head[i] == ")":
                depth -= 1
                if depth == 0:
                    i += 1
                    break
            i += 1
        head = head[i:]
    start = head.find("(")
    end = head.rfind(")")
    inner = head[start + 1:end] if 0 <= start < end else ""
    names = []
    for part in inner.split(","):
        toks = part.strip().split()
        if toks:
            names.append(toks[0])
    return names


def _closures(fn_body: str) -> list[tuple[int, str, list[str]]]:
    """(offset, name, parameter names) of closures bound to variables."""
    out = []
    for m in re.finditer(r"(?<![\w.])(\w+)\s*:?=\s*func\s*\(", fn_body):
        depth = 0
        i = m.end() - 1
        start = i
        while i < len(fn_body):
            if fn_body[i] == "(":
                depth += 1
            elif fn_body[i] == ")":
                depth -= 1
                if depth == 0:
                    break
            i += 1
        inner = fn_body[start + 1:i]
        names = []
        for part in inner.split(","):
            toks = part.strip().split()
            if toks:
                names.append(toks[0])
        out.append((m.start(), m.group(1), names))
    return out


def load_condition_types() -> list[dict[str, str]]:
    """Every condition kind/type/status/reason site the code can set.

    Condition sites are metav1.Condition literals across
    internal/controller and api/v1alpha1.  A site is read together with
    its enclosing function: constants and helper functions are resolved
    through the api constant tables, values held in variables (including
    assignments in branches and struct fields such as admission.reason)
    through the assignments in scope, and later cond.Status/cond.Reason
    mutations are paired with the literal.  The kind comes from the
    object the condition is set on (&x.Status...: the Go type of x from
    the function's parameters and assignments), falling back to the
    source file (job_* -> Job, agent_* -> Agent, ...).
    """
    consts: dict[str, str] = {}
    files = _controller_files()
    texts: dict[pathlib.Path, str] = {}
    for p in files:
        texts[p] = read_text(p)
        consts.update(_go_string_consts(texts[p]))
    go = _go_api_types()
    structs = go["structs"]
    # Owner map: nested (status) struct -> root resource kind, built by
    # BFS from the root structs (those with a <Kind>Spec); conditions set
    # on a nested status section belong to the owning resource.
    owners: dict[str, str] = {}
    roots = [n for n in structs if f"{n}Spec" in structs]
    for root in roots:
        owners[root] = root
    queue = list(roots)
    while queue:
        cur = queue.pop(0)
        for _json, expr in structs[cur].items():
            t = expr.strip().lstrip("*")
            if t.startswith("[]"):
                t = t[2:].lstrip("*")
            if t.startswith("map["):
                continue
            base = t.rsplit(".", 1)[-1]
            if base in structs and base not in owners:
                owners[base] = owners[cur]
                queue.append(base)
    def kind_of_struct(name: str | None) -> str | None:
        """api/v1alpha1 struct name -> resource kind (Agent, Job, ...)."""
        if not name:
            return None
        if name in owners:
            return owners[name]
        base = re.sub(r"(Spec|Status)$", "", name)
        if base == name:
            return None
        return owners.get(base)

    # Constructors: struct name -> resource kinds of its typed parameters
    # (runCredsRun(job *kubeadpv1alpha1.Job) carries Job conditions through
    # a `conditions` struct field).
    constructors: dict[str, set[str]] = {}
    for p in files:
        for m in re.finditer(
                r"^func\s+(\w+)\s*\(([^)]*)\)\s+(\w+)\s*\{", texts[p], re.M):
            kinds = {kind_of_struct(k) for k in
                     re.findall(r"kubeadpv1alpha1\.(\w+)", m.group(2))}
            kinds.discard(None)
            if kinds:
                constructors.setdefault(m.group(3), set()).update(kinds)

    def var_kinds(fn_body: str) -> dict[str, str]:
        """Variable name -> resource kind for params and assignments."""
        out: dict[str, str] = {}
        for m in re.finditer(
                r"\b(?:var\s+)?(\w+)\s+\*?kubeadpv1alpha1\.(\w+)\s*[,){]",
                fn_body):
            k = kind_of_struct(m.group(2))
            if k and m.group(1) not in out:
                out[m.group(1)] = k
        for m in re.finditer(
                r"\b(\w+)\s*:?=\s*&?kubeadpv1alpha1\.(\w+)\{", fn_body):
            k = kind_of_struct(m.group(2))
            if k and m.group(1) not in out:
                out[m.group(1)] = k
        return out
    helpers: dict[str, set[str]] = {}
    for p in files:
        for name, body in _go_functions(texts[p]):
            vals: set[str] = set()
            for m in re.finditer(r"\breturn\s+([^\n]+)", body):
                vals |= _value_set(m.group(1), consts, {})
            if vals:
                helpers.setdefault(name, set()).update(vals)
    # Struct fields named `reason` set through composite literals
    # (for example admission.reason) resolve repo-wide.
    reason_fields: set[str] = set()
    for p in files:
        for m in re.finditer(r"\breason:\s*([^\n,}]+)", texts[p]):
            reason_fields |= _value_set(m.group(1), consts, helpers)
    ignore_vals = {"True", "False", "Unknown", "Normal", "Warning"}
    skipped = 0

    out: list[dict[str, str]] = []
    seen: set[tuple[str, str, str, str]] = set()
    # Condition sites driven by function parameters (helper functions such
    # as setCondition(obj, condType, status, reason)) are resolved through
    # the call sites of their helper after the first pass.
    deferred: list[dict[str, Any]] = []
    skipped: list[str] = []

    def emit(kind: str, ctype: str, status_vals: set[str],
             reason_vals: set[str]) -> None:
        for status in sorted(status_vals):
            for reason in sorted(reason_vals):
                key = (kind, ctype, status, reason)
                if key in seen:
                    continue
                seen.add(key)
                surface = ("%s:%s=%s/%s" % (kind, ctype, status, reason)
                           if kind else "%s=%s/%s" % (ctype, status, reason))
                out.append({"kind": kind, "type": ctype, "status": status,
                            "reason": reason, "surface": surface})

    for p in files:
        if p.parent.name != "controller":
            continue
        text = texts[p]
        kind = _file_kind(p, text)
        for fname, fn_body in _go_functions(text):
            # One pass per function: condition sites plus the mutations of
            # their variable, so a literal and its later cond.Status /
            # cond.Reason assignments are read together.
            sites = list(_condition_literals(fn_body))
            if not sites:
                continue
            params = _func_params(fn_body)
            closures = _closures(fn_body)
            vkinds = var_kinds(fn_body)
            var_values: dict[str, set[str]] = {}
            for m in re.finditer(r'(?<![\w.])(\w+)\s*:?=\s*(?!=)([^\n]+)',
                                 fn_body):
                var_values.setdefault(m.group(1), set()).update(
                    _value_set(m.group(2), consts, helpers))
            # for _, v := range []string{...} binds v to the elements.
            for m in re.finditer(
                    r"for\s+_\s*,\s*(\w+)\s*:?=\s*range\s*\[\][\w.]*\{([^}]*)\}",
                    fn_body):
                vals: set[str] = set()
                for el in m.group(2).split(","):
                    vals |= _value_set(el.strip(), consts, helpers)
                if vals:
                    var_values.setdefault(m.group(1), set()).update(vals)
            mut_events: dict[str, list[tuple[int, str, str]]] = {}
            for m in re.finditer(r'\b(\w+)\.(Status|Reason)\s*=\s*([^\n]+)',
                                 fn_body):
                mut_events.setdefault(m.group(1), []).append(
                    (m.start(), m.group(2), m.group(3)))
            site_offsets = [off for off, _body in sites]
            for idx, (off, body) in enumerate(sites):
                bound = site_offsets[idx + 1] if idx + 1 < len(sites) \
                    else len(fn_body)
                tm = re.search(r'Type:\s*"?([A-Za-z][A-Za-z0-9_.]*)"?', body)
                if not tm:
                    skipped.append("%s %s: no Type in %r"
                                   % (p.name, fname, body[:70]))
                    continue
                type_raw = tm.group(1)
                status_raw = _literal_field(body, r"Status:")
                reason_raw = _literal_field(body, r"Reason:")
                pre = fn_body[max(0, off - 60):off].rstrip()
                var = None
                pm = re.search(r"(\w+)\s*:?=\s*\Z", pre)
                if pm:
                    var = pm.group(1)
                # The condition lives on the object whose .Status the call
                # touches; the Go type of that object names the resource
                # kind (falls back to conditions-carrying struct fields
                # resolved through constructors, to the single typed param,
                # and finally to the source file).
                pre_wide = fn_body[max(0, off - 200):off]
                objs = re.findall(r"&(\w+)\.Status", pre_wide)
                site_kinds: list[str] = []
                if objs and objs[-1] in vkinds:
                    site_kinds = [vkinds[objs[-1]]]
                if not site_kinds:
                    cm = re.search(r"(?:&)?(\w+)\.conditions\b", pre_wide)
                    if cm:
                        recv = re.match(r"func\s*\((\w+)\s+\*?(\w+)\)",
                                        fn_body)
                        if recv and recv.group(1) == cm.group(1):
                            site_kinds = sorted(
                                constructors.get(recv.group(2), ()))
                if not site_kinds and len(set(vkinds.values())) == 1:
                    site_kinds = [next(iter(set(vkinds.values())))]
                if not site_kinds and var:
                    # The literal is assigned to a condition variable and set
                    # later: the object appears at the usage site.
                    um = re.search(
                        r"&(\w+)\.Status[^()]*?\b%s\b" % re.escape(var),
                        fn_body[off:bound])
                    if um and um.group(1) in vkinds:
                        site_kinds = [vkinds[um.group(1)]]
                # A site inside a closure resolves through the closure's
                # parameters and its call sites in the same file.
                scope_params = params
                closure = None
                for coff, cname, cparams in closures:
                    if coff < off:
                        closure = (cname, cparams)
                if closure and any(
                        r in closure[1]
                        for r in (type_raw, status_raw, reason_raw)):
                    scope_params = closure[1]
                base_status = (_resolve_field(status_raw, var_values, consts,
                                              helpers) if status_raw
                               else set())
                base_reason = (_resolve_field(reason_raw, var_values, consts,
                                              helpers) if reason_raw
                               else set())
                if reason_raw and re.fullmatch(r"\w+\.reason", reason_raw):
                    base_reason |= reason_fields
                if type_raw in scope_params or status_raw in scope_params \
                        or reason_raw in scope_params:
                    ctype_vals = (_resolve_field(type_raw, var_values, consts,
                                                 helpers)
                                  if type_raw not in scope_params else set())
                    deferred.append({
                        "kind": site_kinds[0] if site_kinds else kind,
                        "func": closure[0] if closure else fname,
                        "local": bool(closure),
                        "file": p.name,
                        "type": next(iter(ctype_vals)) if len(ctype_vals) == 1
                        else "",
                        "status": base_status, "reason": base_reason,
                        "type_param": type_raw if type_raw in scope_params
                        else None,
                        "status_param": status_raw
                        if status_raw in scope_params else None,
                        "reason_param": reason_raw
                        if reason_raw in scope_params else None,
                        "params": scope_params,
                    })
                    continue
                ctype_vals = _resolve_field(type_raw, var_values, consts,
                                            helpers)
                if not site_kinds:
                    site_kinds = [kind]
                if site_kinds == [""]:
                    # No kind resolvable (for example a polymorphic wrapper
                    # whose object type is only known at its call sites):
                    # report it; the kind-specific surfaces come from the
                    # call sites.
                    skipped.append("%s %s: no condition kind (Type=%r)"
                                   % (p.name, fname, type_raw))
                    continue
                if not ctype_vals and re.fullmatch(
                        r"[A-Za-z][A-Za-z0-9_.]*", type_raw):
                    # A type constant whose name is its value (for example
                    # AccessGranted = "AccessGranted").
                    ctype_vals = {type_raw.split(".")[-1]}
                # Several type constants can reach this site (a variable
                # assigned in different branches); each is reachable, so
                # every one of them is a condition state. Emitting them all
                # also keeps the result independent of the hash seed.
                ct_list = sorted(ctype_vals)
                # Later cond.Status / cond.Reason mutations pair up when
                # adjacent (an if/else or switch arm sets both); unpaired
                # events join the literal values of the other field.
                combos: list[tuple[set[str], set[str]]] = []
                if var:
                    events = [e for e in mut_events.get(var, ())
                              if off < e[0] < bound]
                    i = 0
                    while i < len(events):
                        pos, fld, raw = events[i]
                        nxt = events[i + 1] if i + 1 < len(events) else None
                        if (fld == "Status" and nxt and nxt[1] == "Reason"
                                and fn_body.count("\n", pos, nxt[0]) <= 3):
                            combos.append((
                                _resolve_field(raw, var_values, consts,
                                               helpers),
                                _resolve_field(nxt[2], var_values, consts,
                                               helpers)))
                            i += 2
                            continue
                        if fld == "Status":
                            combos.append((_resolve_field(raw, var_values,
                                                          consts, helpers),
                                           set()))
                        else:
                            combos.append((set(),
                                           _resolve_field(raw, var_values,
                                                          consts, helpers)))
                        i += 1
                if not combos:
                    if (status_raw and reason_raw
                            and re.fullmatch(r"\w+", status_raw)
                            and re.fullmatch(r"\w+", reason_raw)
                            and status_raw not in _META_STATUS_CONSTS
                            and status_raw not in consts
                            and reason_raw not in consts):
                        paired = _pair_var_assignments(
                            fn_body, status_raw, reason_raw, consts, helpers, var_values)
                        combos = paired if paired else [(base_status, base_reason)]
                    else:
                        combos = [(base_status, base_reason)]
                resolved = False
                for s_vals, r_vals in combos:
                    s_vals = (s_vals or base_status) & {"True", "False",
                                                        "Unknown"}
                    r_vals = {r for r in (r_vals or base_reason)
                              if r and r not in ignore_vals}
                    if not ct_list or not s_vals or not r_vals:
                        continue
                    for sk in site_kinds:
                        for ct in ct_list:
                            emit(sk, ct, s_vals, r_vals)
                    resolved = True
                if not resolved:
                    skipped.append("%s %s: unresolved Type=%r Status=%r "
                                   "Reason=%r" % (p.name, fname, type_raw,
                                                  status_raw, reason_raw))

    # Param-driven sites: resolve each through the call sites of its
    # helper function.
    for d in deferred:
        ti = d["params"].index(d["type_param"]) \
            if d["type_param"] else None
        si = d["params"].index(d["status_param"]) \
            if d["status_param"] else None
        ri = d["params"].index(d["reason_param"]) \
            if d["reason_param"] else None
        found = False
        if d["local"]:
            scan_files = [p for p in files if p.name == d["file"]]
        else:
            scan_files = files
        for p in scan_files:
            for m in re.finditer(r"\b(?:\w+\.)?%s\(" % d["func"], texts[p]):
                line_start = texts[p].rfind("\n", 0, m.start()) + 1
                if texts[p][line_start:].startswith("func "):
                    continue
                args = _call_args(texts[p], m.end() - 1)
                tv = _value_set(args[ti], consts, helpers) \
                    if ti is not None and ti < len(args) else set()
                sv = _value_set(args[si], consts, helpers) \
                    if si is not None and si < len(args) else set()
                rv = _value_set(args[ri], consts, helpers) \
                    if ri is not None and ri < len(args) else set()
                # A type argument may resolve to several constants; every
                # one of them is reachable, so emit each (sorted, so the
                # result does not depend on the hash seed).
                ct_list = [d["type"]] if d["type"] else sorted(tv)
                s_vals = (sv or d["status"]) & {"True", "False", "Unknown"}
                r_vals = {r for r in (rv or d["reason"])
                          if r and r not in ignore_vals}
                if not ct_list or not s_vals or not r_vals or not d["kind"]:
                    continue
                for ct in ct_list:
                    emit(d["kind"], ct, s_vals, r_vals)
                found = True
        if not found:
            skipped.append("deferred %s (file %s): no resolvable call site"
                           % (d["func"], d["file"]))
    # recoverReconcile wraps every reconciler: the condition is set on the
    # object under reconciliation, named by the call sites' kind argument.
    for p in files:
        for m in re.finditer(r"recoverReconcile\(\s*ctx,\s*\"(\w+)\"",
                             texts[p]):
            emit(m.group(1), "ReconcileError", {"True"}, {"ReconcilePanic"})
    if skipped:
        print("condition sites skipped (unresolved): %d" % len(skipped),
              file=sys.stderr)
        for line in skipped:
            print("  " + line, file=sys.stderr)
    return _require("condition sites in internal/controller", out)


def load_metrics() -> list[str]:
    """Prometheus metric names registered by the controllers, the server
    (controller + A2A registries) and the daemon (GET /metrics)."""
    names: set[str] = set()
    go_dirs = ("internal/controller", "internal/a2a", "internal/server",
               "cmd")
    for d in go_dirs:
        base = REPO_ROOT / d
        if not base.is_dir():
            continue
        for p in sorted(base.rglob("*.go")):
            if p.name.endswith("_test.go"):
                continue
            for m in METRIC_NAME_RE.finditer(read_text(p)):
                names.add(m.group(1))
    rust_dir = REPO_ROOT / "src" / "kubeadp-agent" / "src"
    for p in sorted(rust_dir.rglob("*.rs")):
        for m in re.finditer(r"#\s*TYPE\s+([a-zA-Z_][a-zA-Z0-9_]*)",
                             read_text(p)):
            names.add(m.group(1))
    return _require("prometheus metric names (Go + daemon Rust)",
                    sorted(names))


def load_events() -> list[str]:
    """Event reasons the controllers record (Recorder.Eventf / .Event)."""
    reasons: set[str] = set()
    d = REPO_ROOT / "internal" / "controller"
    for p in sorted(d.glob("*.go")):
        if p.name.endswith("_test.go"):
            continue
        for m in EVENT_RE.finditer(read_text(p)):
            reasons.add(m.group(1))
    return _require("event reasons in internal/controller", sorted(reasons))


def load_kubeadp_io_keys() -> list[str]:
    """Return kubeadp.io/* annotations, labels, and finalizers."""
    keys: set[str] = set()
    for p in _controller_files():
        for m in KUBEADP_IO_RE.finditer(read_text(p)):
            keys.add(m.group(1))
    return _require("kubeadp.io keys in controller/api sources", sorted(keys))


# ---------------------------------------------------------------------------
# UI, Helm, A2A
# ---------------------------------------------------------------------------
def load_ui_routes() -> list[dict[str, str]]:
    """Return every Route declared in ui/src/App.tsx."""
    app_text = read_text(REPO_ROOT / "ui" / "src" / "App.tsx")
    out: list[dict[str, str]] = []
    for m in UI_ROUTE_RE.finditer(app_text):
        raw_path = m.group(1)
        component = m.group(2)
        if raw_path is None:
            route = "/"
        elif raw_path == "*":
            route = "/*"
        else:
            route = "/" + raw_path.lstrip("/")
        out.append({"route": route, "raw_path": raw_path or "", "component": component})
    return _require("ui/src/App.tsx <Route> elements", out)


def load_sidebar_entries() -> list[str]:
    """Return deduplicated NavLink paths from ui/src/components/Layout.tsx."""
    layout_text = read_text(
        REPO_ROOT / "ui" / "src" / "components" / "Layout.tsx"
    )
    seen: set[str] = set()
    out: list[str] = []
    for m in SIDEBAR_NAV_RE.finditer(layout_text):
        to = m.group(1) or m.group(2)
        if to not in seen:
            seen.add(to)
            out.append(to)
    return _require("ui/src/components/Layout.tsx NavLinks", out)


def load_worker_routes() -> list[dict[str, str]]:
    """Return every worker HTTP route from src/kubeadp-agent/docs/routes.json."""
    path = REPO_ROOT / "src" / "kubeadp-agent" / "docs" / "routes.json"
    if not path.exists():
        return []
    data = json.loads(read_text(path))
    raw = data.get("routes", data) if isinstance(data, dict) else data
    # Probe and metrics routes sit outside the /api/v1 table.
    out: list[dict[str, str]] = [
        {"method": "GET", "path": p} for p in ("/healthz", "/readyz", "/metrics")
    ]
    for r in raw:
        if isinstance(r, dict) and "path" in r:
            out.append(
                {
                    "method": str(r.get("method", "GET")).upper(),
                    "path": str(r["path"]),
                }
            )
    return _require("src/kubeadp-agent/docs/routes.json", out)


def load_helm_values_keys() -> list[str]:
    """Return every (nested, dotted) key from charts/kubeadp/values.yaml."""
    path = REPO_ROOT / "charts" / "kubeadp" / "values.yaml"
    if not path.exists():
        return []
    data = yaml.safe_load(read_text(path))
    keys: list[str] = []

    def walk(node: Any, prefix: str) -> None:
        if not isinstance(node, dict):
            return
        for k, v in node.items():
            dotted = f"{prefix}.{k}" if prefix else k
            keys.append(dotted)
            walk(v, dotted)

    walk(data if isinstance(data, dict) else {}, "")
    return _require("charts/kubeadp/values.yaml keys", sorted(set(keys)))


def load_a2a_policy_actions() -> list[str]:
    """Return effect:action combinations from A2APolicy CRD."""
    for crd in load_crds():
        if crd["kind"] != "A2APolicy":
            continue
        effects: list[str] = []
        actions: list[str] = []
        for path, vals in crd["enums"]:
            if path.endswith(".effect"):
                effects = [str(v) for v in vals]
            elif path.endswith(".actions[]"):
                actions = [str(v) for v in vals]
        return _require("A2APolicy effect/action enums",
                        [f"{e}:{a}" for e in effects for a in actions])
    raise RuntimeError("A2APolicy CRD not found in charts/kubeadp/crds")


# ---------------------------------------------------------------------------
# Export
# ---------------------------------------------------------------------------
def crd_spec_field_ids(crds: list[dict[str, Any]] | None = None) -> list[str]:
    """Kind-qualified spec field ids: '<Kind>.spec.<dotted.path>'."""
    ids: list[str] = []
    for crd in crds if crds is not None else load_crds():
        for p in crd["spec_field_paths"]:
            ids.append("%s.%s" % (crd["kind"], p))
    return ids


def crd_default_ids(crds: list[dict[str, Any]] | None = None) -> list[str]:
    ids: list[str] = []
    for crd in crds if crds is not None else load_crds():
        for d in crd["defaults"]:
            ids.append("%s.%s" % (crd["kind"], d["path"]))
    return ids


def crd_rule_ids(crds: list[dict[str, Any]] | None = None) -> list[str]:
    ids: list[str] = []
    for crd in crds if crds is not None else load_crds():
        for r in crd["crd_rules"]:
            ids.append(r["id"])
    return ids


def condition_surfaces(conds: list[dict[str, str]] | None = None) -> list[str]:
    conds = conds if conds is not None else load_condition_types()
    return sorted({c["surface"] for c in conds})


def dashboard_pages() -> list[str]:
    routes = load_ui_routes()
    return _require("ui/src/App.tsx pages", sorted({r["route"] for r in routes}))


def export_all() -> dict[str, Any]:
    """Return the full surface registry as a JSON-serializable dict."""
    crds = load_crds()
    conds = load_condition_types()
    return {
        "rest_routes": load_rest_routes(),
        "crds": [
            {
                "kind": c["kind"],
                "plural": c["plural"],
                "file_stem": c["file_stem"],
                "spec_fields": c["spec_fields"],
                "spec_field_paths": c["spec_field_paths"],
                "defaults": c["defaults"],
                "enum_values": [vals for _, vals in c["enums"]],
                "duration_fields": c["durations"],
                "enum_count": len(c["enums"]),
                "required_group_count": len(c["required"]),
                "cel_rule_count": len(c["cel_rules"]),
                "immutable_count": c["immut_count"],
                "enum_fields": [
                    {"path": p, "values": [str(v) for v in vals]}
                    for p, vals in c["enums"]
                ],
                "duration_field_paths": c["duration_paths"],
                "cel_rules": [
                    {
                        "path": p,
                        "rule": r,
                        "message": msg,
                        "immutable": imm,
                    }
                    for p, r, imm, msg in c["cel_rules"]
                ],
                "required_groups": [
                    {"path": p, "fields": list(fields)} for p, fields in c["required"]
                ],
            }
            for c in crds
        ],
        "ui_routes": load_ui_routes(),
        "sidebar_entries": load_sidebar_entries(),
        "worker_routes": load_worker_routes(),
        "cli_commands": load_cli_commands(),
        "helm_values_keys": load_helm_values_keys(),
        "condition_types": conds,
        "kubeadp_io_keys": load_kubeadp_io_keys(),
        "a2a_policy_actions": load_a2a_policy_actions(),
        # Flat, coverage-ready universes (ids match what the runner records).
        "crd_spec_fields": crd_spec_field_ids(crds),
        "crd_defaults": crd_default_ids(crds),
        "crd_rules": crd_rule_ids(crds),
        "conditions": condition_surfaces(conds),
        "metrics": load_metrics(),
        "events": load_events(),
        "dashboard_pages": dashboard_pages(),
    }


if __name__ == "__main__":
    import sys

    if "--json" in sys.argv:
        print(json.dumps(export_all(), indent=2))
    else:
        data = export_all()
        print(
            f"surfaces: {len(data['rest_routes'])} REST routes, "
            f"{len(data['worker_routes'])} worker routes, "
            f"{len(data['cli_commands'])} CLI commands, "
            f"{len(data['crd_spec_fields'])} CRD spec fields, "
            f"{len(data['crd_defaults'])} CRD defaults, "
            f"{len(data['crd_rules'])} CRD rules, "
            f"{len(data['conditions'])} condition states, "
            f"{len(data['metrics'])} metrics, "
            f"{len(data['events'])} event reasons, "
            f"{len(data['kubeadp_io_keys'])} kubeadp.io keys, "
            f"{len(data['helm_values_keys'])} Helm keys, "
            f"{len(data['dashboard_pages'])} console pages, "
            f"{len(data['a2a_policy_actions'])} A2A policy pairs"
        )
