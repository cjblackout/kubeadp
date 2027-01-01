#!/usr/bin/env python3
"""Single surface registry extracted directly from kubeadp product sources.

Consumed by tests/coverage/inventory.py (report & --gate) and available to
stress/system/UI tooling so all suites share one definition of:
  - REST routes (internal/server/routes.go single route table, RBAC rows)
  - CRDs & schema validation rules (charts/kubeadp/crds/*.yaml)
  - UI routes (ui/src/App.tsx) and sidebar entries (ui/src/components/Layout.tsx)
"""

from __future__ import annotations

import pathlib
import re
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
    r'\{\s*http\.(Method\w+),\s*"([^"]+)",\s*'
    r'(?:rbac\("([^"]+)",\s*"([^"]+)",\s*"([^"]*)"\)'
    r'|right\s*\{\s*kind:\s*\w+\s*\})'
)

UI_ROUTE_RE = re.compile(
    r'<Route\s+(?:index|path="([^"]+)")\s+element=\{<(\w+)'
)
SIDEBAR_NAV_RE = re.compile(
    r'<NavLink[^>]*\bto="([^"]+)"|^\s*to:\s*[\'"]([^\'"]+)[\'"]', re.M
)


def read_text(path: pathlib.Path) -> str:
    try:
        return path.read_text(encoding="utf-8", errors="replace")
    except OSError:
        return ""


def load_rest_routes() -> list[dict[str, str]]:
    """Return every RBAC row of the single route table in routes.go.

    The route table is the one source of truth for the REST surface; a row
    carrying an explicit RBAC permission (rbac(resource, verb, subresource))
    is exactly what the old RouteAuthzTable projected. Rows with a
    right{kind: ...} rule (public / signed-in / own-token) have no RBAC
    permission and are not part of the authorization surface.
    """
    text = read_text(REPO_ROOT / "internal" / "server" / "routes.go")
    start = text.find("var routes = []route{")
    block = text[start:] if start != -1 else ""
    routes: list[dict[str, str]] = []
    for m in ROUTE_RE.finditer(block):
        if m.group(3) is None:
            # A right{kind: ...} row: no RBAC permission to report.
            continue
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
    return routes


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
        enums.append((path, node["enum"]))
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


def load_crds() -> list[dict[str, Any]]:
    """Return every CRD and its spec validation rules from charts/kubeadp/crds."""
    crd_dir = REPO_ROOT / "charts" / "kubeadp" / "crds"
    out: list[dict[str, Any]] = []
    for crd_file in sorted(crd_dir.glob("*.yaml")):
        doc = yaml.safe_load(read_text(crd_file))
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
        out.append(
            {
                "kind": kind,
                "plural": plural,
                "file_stem": crd_file.stem,
                "spec_fields": spec_fields,
                "enums": enums,
                "durations": durations,
                "duration_paths": duration_paths,
                "required": required,
                "cel_rules": cel_rules,
                "immut_count": sum(1 for c in cel_rules if c[2]),
            }
        )
    return out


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
    return out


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
    return out


def load_worker_routes() -> list[dict[str, str]]:
    """Return every worker HTTP route from src/kubeadp-agent/docs/routes.json."""
    import json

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
    return out


def load_cli_commands() -> list[str]:
    """Return kubeadp binary subcommands from cmd/kubeadp/*.go."""
    cmds: set[str] = set()
    cmd_dir = REPO_ROOT / "cmd" / "kubeadp"
    if cmd_dir.exists():
        for p in sorted(cmd_dir.glob("*.go")):
            for m in re.finditer(r'Use:\s*"([a-z][a-z0-9-]*)', read_text(p)):
                if m.group(1) != "kubeadp":
                    cmds.add(m.group(1))
    return sorted(cmds)


def load_helm_values_keys() -> list[str]:
    """Return top-level keys from charts/kubeadp/values.yaml."""
    path = REPO_ROOT / "charts" / "kubeadp" / "values.yaml"
    if not path.exists():
        return []
    data = yaml.safe_load(read_text(path))
    return sorted(data.keys()) if isinstance(data, dict) else []


def load_condition_types() -> list[str]:
    """Return status condition types from internal/controller and api/v1alpha1."""
    conds: set[str] = set()
    ignore = {"Normal", "Warning", "Opaque", "ClusterIP", "Recreate", "RollingUpdate"}
    for src_dir in (REPO_ROOT / "internal" / "controller", REPO_ROOT / "api" / "v1alpha1"):
        for p in sorted(src_dir.glob("*.go")):
            if p.name.endswith("_test.go"):
                continue
            txt = read_text(p)
            for m in re.finditer(
                r'(?:Condition[A-Za-z0-9_]*\s*=\s*"([A-Z][A-Za-z0-9]+)"|Type:\s*"([A-Z][A-Za-z0-9]+)")',
                txt,
            ):
                c = m.group(1) or m.group(2)
                if c and c not in ignore:
                    conds.add(c)
    return sorted(conds)


def load_kubeadp_io_keys() -> list[str]:
    """Return kubeadp.io/* annotations, labels, and finalizers."""
    keys: set[str] = set()
    for rel in ("internal/controller", "api/v1alpha1"):
        d = REPO_ROOT / rel
        if not d.exists():
            continue
        for p in sorted(d.glob("*.go")):
            if p.name.endswith("_test.go"):
                continue
            for m in re.finditer(r'"(kubeadp\.io/[a-zA-Z0-9._-]+)"', read_text(p)):
                keys.add(m.group(1))
    return sorted(keys)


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
        return [f"{e}:{a}" for e in effects for a in actions]
    return []


def export_all() -> dict[str, Any]:
    """Return the full surface registry as a JSON-serializable dict."""
    return {
        "rest_routes": load_rest_routes(),
        "crds": [
            {
                "kind": c["kind"],
                "plural": c["plural"],
                "file_stem": c["file_stem"],
                "spec_fields": c["spec_fields"],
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
            for c in load_crds()
        ],
        "ui_routes": load_ui_routes(),
        "sidebar_entries": load_sidebar_entries(),
        "worker_routes": load_worker_routes(),
        "cli_commands": load_cli_commands(),
        "helm_values_keys": load_helm_values_keys(),
        "condition_types": load_condition_types(),
        "kubeadp_io_keys": load_kubeadp_io_keys(),
        "a2a_policy_actions": load_a2a_policy_actions(),
    }


if __name__ == "__main__":
    import json
    import sys

    if "--json" in sys.argv:
        print(json.dumps(export_all(), indent=2))
    else:
        data = export_all()
        print(
            f"surfaces: {len(data['rest_routes'])} REST routes, "
            f"{len(data['crds'])} CRDs, {len(data['ui_routes'])} UI routes, "
            f"{len(data['sidebar_entries'])} sidebar entries, "
            f"{len(data['worker_routes'])} worker routes, "
            f"{len(data['cli_commands'])} CLI commands, "
            f"{len(data['helm_values_keys'])} Helm keys, "
            f"{len(data['condition_types'])} conditions, "
            f"{len(data['kubeadp_io_keys'])} kubeadp.io keys, "
            f"{len(data['a2a_policy_actions'])} A2A policy pairs"
        )
