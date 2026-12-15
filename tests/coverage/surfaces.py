#!/usr/bin/env python3
"""Single surface registry extracted directly from kubeadp product sources.

Consumed by tests/coverage/inventory.py (report & --gate) and available to
stress/system/UI tooling so all suites share one definition of:
  - REST routes (internal/server/authz.go RouteAuthzTable)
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
    r'\{\s*Method:\s*http\.(Method\w+),\s*Pattern:\s*"([^"]+)",\s*'
    r'Resource:\s*"([^"]+)",\s*Verb:\s*"([^"]+)"'
    r'(?:,\s*Subresource:\s*"([^"]+)")?\s*\}'
)

UI_ROUTE_RE = re.compile(
    r'<Route\s+(?:index|path="([^"]+)")\s+element=\{<(\w+)'
)
SIDEBAR_NAV_RE = re.compile(r'<NavLink[^>]*\bto="([^"]+)"')


def read_text(path: pathlib.Path) -> str:
    try:
        return path.read_text(encoding="utf-8", errors="replace")
    except OSError:
        return ""


def load_rest_routes() -> list[dict[str, str]]:
    """Return every route entry from internal/server/authz.go RouteAuthzTable."""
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
    return routes


def _walk_schema(
    node: Any,
    path: str,
    enums: list[tuple[str, list[Any]]],
    required: list[tuple[str, list[str]]],
    cel_rules: list[tuple[str, str, bool]],
    durations: list[str] | None = None,
) -> None:
    if not isinstance(node, dict):
        return
    if durations is not None and path:
        desc = node.get("description")
        if isinstance(desc, str) and "duration" in desc.lower():
            leaf = path.rsplit(".", 1)[-1].rstrip("[]")
            if leaf and leaf not in durations:
                durations.append(leaf)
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
                cel_rules.append((path, rule_str, "oldSelf" in rule_str))
    props = node.get("properties")
    if isinstance(props, dict):
        for k, v in props.items():
            if path == "" and k == "status":
                continue
            child = f"{path}.{k}" if path else k
            _walk_schema(v, child, enums, required, cel_rules, durations)
    items = node.get("items")
    if isinstance(items, dict):
        _walk_schema(items, f"{path}[]", enums, required, cel_rules, durations)
    add_props = node.get("additionalProperties")
    if isinstance(add_props, dict):
        _walk_schema(add_props, f"{path}.*", enums, required, cel_rules, durations)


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
        cel_rules: list[tuple[str, str, bool]] = []
        durations: list[str] = []
        _walk_schema(schema, "", enums, required, cel_rules, durations)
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
                "required": required,
                "cel_rules": cel_rules,
                "immut_count": sum(1 for _, _, imm in cel_rules if imm),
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
        to = m.group(1)
        if to not in seen:
            seen.add(to)
            out.append(to)
    return out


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
            }
            for c in load_crds()
        ],
        "ui_routes": load_ui_routes(),
        "sidebar_entries": load_sidebar_entries(),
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
            f"{len(data['sidebar_entries'])} sidebar entries"
        )
