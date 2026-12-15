#!/usr/bin/env python3
"""Coverage inventory for kubeadp REST routes, CRDs, and UI routes.

Usage:
    python3 -I tests/coverage/inventory.py

Outputs a markdown report with tables and summary counts to stdout.
Always exits 0 (report-only tool).
"""

from __future__ import annotations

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


def read_text(path: pathlib.Path) -> str:
    try:
        return path.read_text(encoding="utf-8", errors="replace")
    except OSError:
        return ""


def collect_files(root: pathlib.Path, pattern: str) -> dict[str, str]:
    out: dict[str, str] = {}
    if not root.exists():
        return out
    for p in sorted(root.glob(pattern)):
        if p.is_file():
            out[str(p.relative_to(REPO_ROOT))] = read_text(p)
    return out


# ---------------------------------------------------------------------------
# (a) REST routes from internal/server/authz.go RouteAuthzTable
# ---------------------------------------------------------------------------

ROUTE_RE = re.compile(
    r'\{\s*Method:\s*http\.(Method\w+),\s*Pattern:\s*"([^"]+)",\s*'
    r'Resource:\s*"([^"]+)",\s*Verb:\s*"([^"]+)"'
    r'(?:,\s*Subresource:\s*"([^"]+)")?\s*\}'
)


def parse_authz_routes() -> list[dict[str, str]]:
    authz_path = REPO_ROOT / "internal" / "server" / "authz.go"
    text = read_text(authz_path)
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


def route_to_regex(pattern: str) -> re.Pattern[str]:
    clean = pattern.rstrip("/")
    parts = clean.split("/")
    regex_parts: list[str] = []
    for part in parts:
        if not part:
            continue
        if part.startswith("{") and part.endswith("}"):
            regex_parts.append(r"[^/\s\"'`?]+")
        else:
            regex_parts.append(re.escape(part))
    # Match either full /api/v1/... or the suffix after {namespace}/
    full = "/" + "/".join(regex_parts)
    # Require boundary after the last segment so /jobs doesn't match /jobs/foo/stop
    return re.compile(full + r"(?:/|\?|$|[\s\"'`)])")


def inventory_routes(
    stress_files: dict[str, str], journey_files: dict[str, str]
) -> tuple[list[dict[str, Any]], dict[str, int]]:
    routes = parse_authz_routes()
    rows: list[dict[str, Any]] = []
    covered_any = 0
    covered_non_gen = 0
    for r in routes:
        rx = route_to_regex(r["pattern"])
        s_hits = [
            pathlib.Path(k).name
            for k, v in stress_files.items()
            if rx.search(v)
        ]
        j_hits = [
            pathlib.Path(k).name
            for k, v in journey_files.items()
            if rx.search(v)
        ]
        non_gen_hits = [
            h for h in s_hits if not h.endswith("-generated.sh")
        ] + j_hits
        if s_hits or j_hits:
            covered_any += 1
        if non_gen_hits:
            covered_non_gen += 1
        rows.append(
            {
                **r,
                "stress": s_hits,
                "journeys": j_hits,
                "non_gen": bool(non_gen_hits),
            }
        )
    counts = {
        "total": len(routes),
        "covered_any": covered_any,
        "uncovered_any": len(routes) - covered_any,
        "covered_non_gen": covered_non_gen,
        "uncovered_non_gen": len(routes) - covered_non_gen,
    }
    return rows, counts


# ---------------------------------------------------------------------------
# (b) CRDs under charts/kubeadp/crds
# ---------------------------------------------------------------------------

NEG_HINT_RE = re.compile(
    r"(?:expect_fail|must_fail|should_fail|neg|invalid|reject|immutab|"
    r"422|400|denied|forbidden|crd_reject|apply_expect_fail|create_expect_fail)",
    re.IGNORECASE,
)


def walk_schema(
    node: Any,
    path: str,
    enums: list[tuple[str, list[Any]]],
    required: list[tuple[str, list[str]]],
    cel_rules: list[tuple[str, str, bool]],
) -> None:
    if not isinstance(node, dict):
        return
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
                is_immut = "oldSelf" in rule_str
                cel_rules.append((path, rule_str, is_immut))
    props = node.get("properties")
    if isinstance(props, dict):
        for k, v in props.items():
            # Skip status subtree for spec validation rules
            if path == "" and k == "status":
                continue
            child = f"{path}.{k}" if path else k
            walk_schema(v, child, enums, required, cel_rules)
    items = node.get("items")
    if isinstance(items, dict):
        walk_schema(items, f"{path}[]", enums, required, cel_rules)
    add_props = node.get("additionalProperties")
    if isinstance(add_props, dict):
        walk_schema(add_props, f"{path}.*", enums, required, cel_rules)


def inventory_crds(
    stress_files: dict[str, str], journey_files: dict[str, str]
) -> tuple[list[dict[str, Any]], dict[str, int]]:
    crd_dir = REPO_ROOT / "charts" / "kubeadp" / "crds"
    all_tests = {**stress_files, **journey_files}
    rows: list[dict[str, Any]] = []
    totals = {
        "crds": 0,
        "enums": 0,
        "required_groups": 0,
        "cel_rules": 0,
        "immutable_rules": 0,
        "crds_with_valid": 0,
        "crds_with_invalid": 0,
    }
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
        walk_schema(schema, "", enums, required, cel_rules)
        immut_count = sum(1 for _, _, imm in cel_rules if imm)

        kind_rx = re.compile(
            rf"(?:kind:\s*{re.escape(kind)}\b|\b{re.escape(plural)}\b)"
        )
        valid_hits: list[str] = []
        invalid_hits: list[str] = []
        for fname, text in all_tests.items():
            if not kind_rx.search(text):
                continue
            short = pathlib.Path(fname).name
            valid_hits.append(short)
            # Check if file has negative validation tests near kind/plural
            for m in kind_rx.finditer(text):
                window = text[max(0, m.start() - 300) : m.end() + 400]
                if NEG_HINT_RE.search(window):
                    invalid_hits.append(short)
                    break

        totals["crds"] += 1
        totals["enums"] += len(enums)
        totals["required_groups"] += len(required)
        totals["cel_rules"] += len(cel_rules)
        totals["immutable_rules"] += immut_count
        if valid_hits:
            totals["crds_with_valid"] += 1
        if invalid_hits:
            totals["crds_with_invalid"] += 1

        rows.append(
            {
                "kind": kind,
                "plural": plural,
                "enums": enums,
                "required": required,
                "cel_rules": cel_rules,
                "immut_count": immut_count,
                "valid_hits": sorted(set(valid_hits)),
                "invalid_hits": sorted(set(invalid_hits)),
            }
        )
    return rows, totals


# ---------------------------------------------------------------------------
# (c) UI routes from ui/src/App.tsx and sidebar entries from Layout.tsx
# ---------------------------------------------------------------------------

UI_ROUTE_RE = re.compile(
    r'<Route\s+(?:index|path="([^"]+)")\s+element=\{<(\w+)'
)
SIDEBAR_NAV_RE = re.compile(r'<NavLink[^>]*\bto="([^"]+)"')


def ui_route_to_regex(route: str) -> re.Pattern[str]:
    if route == "/":
        return re.compile(r"""(?:goto\(|path\s*[:=]|['"`]/['"`])""")
    clean = route.lstrip("/")
    parts = clean.split("/")
    rx_parts: list[str] = []
    for p in parts:
        if p == "*":
            rx_parts.append(r"[^\s\"'`]+")
        elif p.startswith(":"):
            rx_parts.append(r"[^/\s\"'`]+")
        else:
            rx_parts.append(re.escape(p))
    return re.compile("/" + "/".join(rx_parts) + r"(?:['\"`/?\s)]|$)")


def inventory_ui(
    ui_sections: dict[str, str],
) -> tuple[list[dict[str, Any]], list[dict[str, Any]], dict[str, int]]:
    app_text = read_text(REPO_ROOT / "ui" / "src" / "App.tsx")
    layout_text = read_text(
        REPO_ROOT / "ui" / "src" / "components" / "Layout.tsx"
    )

    ui_routes: list[dict[str, Any]] = []
    for m in UI_ROUTE_RE.finditer(app_text):
        raw_path = m.group(1)
        component = m.group(2)
        if raw_path is None:
            route = "/"
        elif raw_path == "*":
            route = "/*"
        else:
            route = "/" + raw_path.lstrip("/")
        if route == "/*":
            # NotFoundPage: look for non-existent / 404 route tests
            hits = [
                pathlib.Path(k).name
                for k, v in ui_sections.items()
                if re.search(r"(?:not-found|404|does-not-exist|nonexistent)", v, re.I)
            ]
        else:
            rx = ui_route_to_regex(route)
            hits = [
                pathlib.Path(k).name
                for k, v in ui_sections.items()
                if rx.search(v)
            ]
        ui_routes.append({"route": route, "component": component, "hits": hits})

    sidebar_seen: set[str] = set()
    sidebar_entries: list[dict[str, Any]] = []
    for m in SIDEBAR_NAV_RE.finditer(layout_text):
        to = m.group(1)
        if to in sidebar_seen:
            continue
        sidebar_seen.add(to)
        rx = ui_route_to_regex(to)
        hits = [
            pathlib.Path(k).name
            for k, v in ui_sections.items()
            if rx.search(v)
        ]
        sidebar_entries.append({"to": to, "hits": hits})

    counts = {
        "routes_total": len(ui_routes),
        "routes_covered": sum(1 for r in ui_routes if r["hits"]),
        "routes_uncovered": sum(1 for r in ui_routes if not r["hits"]),
        "sidebar_total": len(sidebar_entries),
        "sidebar_covered": sum(1 for s in sidebar_entries if s["hits"]),
        "sidebar_uncovered": sum(1 for s in sidebar_entries if not s["hits"]),
    }
    return ui_routes, sidebar_entries, counts


# ---------------------------------------------------------------------------
# Main report
# ---------------------------------------------------------------------------


def fmt_list(items: list[str], limit: int = 4) -> str:
    if not items:
        return "—"
    if len(items) <= limit:
        return ", ".join(items)
    return ", ".join(items[:limit]) + f" (+{len(items) - limit})"


def main() -> int:
    stress_files = collect_files(REPO_ROOT / "tests" / "stress" / "cases", "*.sh")
    journey_files = collect_files(
        REPO_ROOT / "tests" / "system" / "journeys", "*.py"
    )
    ui_sections = collect_files(
        REPO_ROOT / "tests" / "ui" / "src" / "sections", "*.js"
    )

    route_rows, route_counts = inventory_routes(stress_files, journey_files)
    crd_rows, crd_counts = inventory_crds(stress_files, journey_files)
    ui_routes, sidebar_entries, ui_counts = inventory_ui(ui_sections)

    print("# kubeadp Coverage Inventory\n")

    print("## Summary Counts\n")
    print(
        f"- **REST routes**: {route_counts['total']} total | "
        f"{route_counts['covered_any']} covered (any) | "
        f"{route_counts['uncovered_any']} uncovered (any) | "
        f"{route_counts['covered_non_gen']} covered (non-generated/journey) | "
        f"{route_counts['uncovered_non_gen']} uncovered (non-generated/journey)"
    )
    print(
        f"- **CRDs**: {crd_counts['crds']} total | "
        f"{crd_counts['crds_with_valid']} with valid cases | "
        f"{crd_counts['crds_with_invalid']} with invalid cases | "
        f"rules: {crd_counts['enums']} enum, {crd_counts['required_groups']} required-groups, "
        f"{crd_counts['cel_rules']} CEL ({crd_counts['immutable_rules']} immutable)"
    )
    print(
        f"- **UI routes**: {ui_counts['routes_total']} total | "
        f"{ui_counts['routes_covered']} covered | "
        f"{ui_counts['routes_uncovered']} uncovered"
    )
    print(
        f"- **UI sidebar**: {ui_counts['sidebar_total']} total | "
        f"{ui_counts['sidebar_covered']} covered | "
        f"{ui_counts['sidebar_uncovered']} uncovered\n"
    )

    print("## (a) REST Routes (`internal/server/authz.go`)\n")
    print("| Method | Pattern | RBAC | Stress Cases | Journeys |")
    print("|--------|---------|------|--------------|----------|")
    for r in route_rows:
        rbac = f"{r['resource']}"
        if r["subresource"]:
            rbac += f"/{r['subresource']}"
        rbac += f":{r['verb']}"
        print(
            f"| `{r['method']}` | `{r['pattern']}` | `{rbac}` | "
            f"{fmt_list(r['stress'])} | {fmt_list(r['journeys'])} |"
        )

    print("\n## (b) CRDs (`charts/kubeadp/crds/*.yaml`)\n")
    print(
        "| Kind | Enums | Required Groups | CEL (Immut) | Valid Cases | Invalid Cases |"
    )
    print(
        "|------|-------|-----------------|-------------|-------------|---------------|"
    )
    for c in crd_rows:
        print(
            f"| `{c['kind']}` | {len(c['enums'])} | {len(c['required'])} | "
            f"{len(c['cel_rules'])} ({c['immut_count']}) | "
            f"{fmt_list(c['valid_hits'])} | {fmt_list(c['invalid_hits'])} |"
        )

    print("\n## (c) UI Routes (`ui/src/App.tsx`)\n")
    print("| Route | Component | UI Sections |")
    print("|-------|-----------|-------------|")
    for u in ui_routes:
        print(f"| `{u['route']}` | `{u['component']}` | {fmt_list(u['hits'])} |")

    print("\n### Sidebar Entries (`ui/src/components/Layout.tsx`)\n")
    print("| Path | UI Sections |")
    print("|------|-------------|")
    for s in sidebar_entries:
        print(f"| `{s['to']}` | {fmt_list(s['hits'])} |")

    return 0


if __name__ == "__main__":
    sys.exit(main())
