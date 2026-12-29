#!/usr/bin/env python3
"""Coverage inventory and surface gate for kubeadp REST routes, CRDs, and UI.

Usage:
    python3 -I tests/coverage/inventory.py          # markdown report (exit 0)
    python3 -I tests/coverage/inventory.py --gate   # fail (exit 1) on uncovered surfaces
"""

from __future__ import annotations

import argparse
import json
import pathlib
import re
import sys
from typing import Any

import yaml

# Support python3 -I (isolated mode does not add script dir to sys.path)
_THIS_DIR = str(pathlib.Path(__file__).resolve().parent)
if _THIS_DIR not in sys.path:
    sys.path.insert(0, _THIS_DIR)

from surfaces import (  # noqa: E402
    REPO_ROOT,
    load_a2a_policy_actions,
    load_cli_commands,
    load_condition_types,
    load_crds,
    load_helm_values_keys,
    load_kubeadp_io_keys,
    load_rest_routes,
    load_sidebar_entries,
    load_ui_routes,
    load_worker_routes,
    read_text,
)


def collect_files(root: pathlib.Path, pattern: str) -> dict[str, str]:
    out: dict[str, str] = {}
    if not root.exists():
        return out
    for p in sorted(root.glob(pattern)):
        if p.is_file():
            out[str(p.relative_to(REPO_ROOT))] = read_text(p)
    return out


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
    full = "/" + "/".join(regex_parts)
    return re.compile(full + r"(?:/|\?|$|[\s\"'`)])")


def inventory_routes(
    stress_files: dict[str, str], journey_files: dict[str, str]
) -> tuple[list[dict[str, Any]], dict[str, int]]:
    routes = load_rest_routes()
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


NEG_HINT_RE = re.compile(
    r"(?:expect_fail|must_fail|should_fail|neg|invalid|reject|immutab|"
    r"422|400|denied|forbidden|crd_reject|crd_expect_reject|apply_expect_fail|create_expect_fail)",
    re.IGNORECASE,
)


def inventory_crds(
    stress_files: dict[str, str], journey_files: dict[str, str]
) -> tuple[list[dict[str, Any]], dict[str, int]]:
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
    for crd in load_crds():
        kind = crd["kind"]
        plural = crd["plural"]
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
            for m in kind_rx.finditer(text):
                window = text[max(0, m.start() - 300) : m.end() + 400]
                if NEG_HINT_RE.search(window):
                    invalid_hits.append(short)
                    break

        totals["crds"] += 1
        totals["enums"] += len(crd["enums"])
        totals["required_groups"] += len(crd["required"])
        totals["cel_rules"] += len(crd["cel_rules"])
        totals["immutable_rules"] += crd["immut_count"]
        if valid_hits:
            totals["crds_with_valid"] += 1
        if invalid_hits:
            totals["crds_with_invalid"] += 1

        rows.append(
            {
                **crd,
                "valid_hits": sorted(set(valid_hits)),
                "invalid_hits": sorted(set(invalid_hits)),
            }
        )
    return rows, totals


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
    ui_routes: list[dict[str, Any]] = []
    for entry in load_ui_routes():
        route = entry["route"]
        if route == "/*":
            hits = [
                pathlib.Path(k).name
                for k, v in ui_sections.items()
                if re.search(
                    r"(?:not-found|404|does-not-exist|nonexistent)", v, re.I
                )
            ]
        else:
            rx = ui_route_to_regex(route)
            hits = [
                pathlib.Path(k).name
                for k, v in ui_sections.items()
                if rx.search(v)
            ]
        ui_routes.append({**entry, "hits": hits})

    sidebar_entries: list[dict[str, Any]] = []
    for to in load_sidebar_entries():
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


def fmt_list(items: list[str], limit: int = 4) -> str:
    if not items:
        return "—"
    if len(items) <= limit:
        return ", ".join(items)
    return ", ".join(items[:limit]) + f" (+{len(items) - limit})"


STRESS_CASE_RE = re.compile(r"^\s*(case_[a-zA-Z0-9_]+)\s*\(\)\s*\{", re.M)
STRESS_ID_VALID_RE = re.compile(r"^case_[a-z0-9_]+$")
UI_STEP_RE = re.compile(r"""h\.step\(\s*['"]([^'"]+)['"]""")
UI_ID_VALID_RE = re.compile(r"^ui_[a-z0-9_]+$")
JOURNEY_FILE_RE = re.compile(r"^j(\d+)_[a-z0-9_]+\.py$")


def lint_case_ids(
    stress_files: dict[str, str],
    journey_files: dict[str, str],
    ui_sections: dict[str, str],
) -> tuple[list[str], dict[str, int]]:
    """Validate case-ID naming and uniqueness across all three suites."""
    errors: list[str] = []

    stress_seen: dict[str, str] = {}
    for fname, text in stress_files.items():
        short = pathlib.Path(fname).name
        for m in STRESS_CASE_RE.finditer(text):
            cid = m.group(1)
            if not STRESS_ID_VALID_RE.match(cid):
                errors.append(f"MALFORMED STRESS CASE ID in {short}: {cid}")
            if cid in stress_seen:
                errors.append(
                    f"DUPLICATE STRESS CASE ID: {cid} ({stress_seen[cid]} and {short})"
                )
            stress_seen[cid] = short

    ui_seen: dict[str, str] = {}
    for fname, text in ui_sections.items():
        short = pathlib.Path(fname).name
        for m in UI_STEP_RE.finditer(text):
            cid = m.group(1)
            if not UI_ID_VALID_RE.match(cid):
                errors.append(f"MALFORMED UI STEP ID in {short}: {cid}")
            if cid in ui_seen:
                errors.append(
                    f"DUPLICATE UI STEP ID: {cid} ({ui_seen[cid]} and {short})"
                )
            ui_seen[cid] = short

    journey_nums: dict[str, str] = {}
    for fname in journey_files:
        short = pathlib.Path(fname).name
        m = JOURNEY_FILE_RE.match(short)
        if not m:
            errors.append(f"MALFORMED JOURNEY FILENAME: {short}")
            continue
        num = m.group(1)
        if num in journey_nums:
            errors.append(
                f"DUPLICATE JOURNEY NUMBER j{num}: {journey_nums[num]} and {short}"
            )
        journey_nums[num] = short

    counts = {
        "stress_cases": len(stress_seen),
        "ui_steps": len(ui_seen),
        "journeys": len(journey_nums),
    }
    return errors, counts


SURFACE_MAP_PATH = pathlib.Path(__file__).resolve().parent / "surface-map.yaml"


def load_surface_map() -> dict[str, dict[str, Any]]:
    if not SURFACE_MAP_PATH.exists():
        return {}
    data = yaml.safe_load(read_text(SURFACE_MAP_PATH))
    return data if isinstance(data, dict) else {}


def validate_surface_map(
    smap: dict[str, dict[str, Any]],
    known_case_ids: set[str],
) -> tuple[list[str], dict[str, dict[str, int]]]:
    """Validate surface-map.yaml completeness and case-ID existence (no grep theatre)."""
    expected_by_kind: dict[str, list[str]] = {
        "worker_routes": [f"{r['method']} {r['path']}" for r in load_worker_routes()],
        "cli_commands": load_cli_commands(),
        "helm_values_keys": load_helm_values_keys(),
        "condition_types": load_condition_types(),
        "kubeadp_io_keys": load_kubeadp_io_keys(),
        "a2a_policy_actions": load_a2a_policy_actions(),
    }
    failures: list[str] = []
    stats: dict[str, dict[str, int]] = {}
    for kind, items in expected_by_kind.items():
        kmap = smap.get(kind) or {}
        for item in sorted(set(kmap) - set(items)):
            failures.append(f"STALE ENTRY in surface-map.yaml ({kind}): {item}")
        exercised = 0
        not_ex = 0
        unmapped = 0
        for item in items:
            entry = kmap.get(item)
            if not isinstance(entry, dict):
                unmapped += 1
                failures.append(f"UNMAPPED SURFACE ({kind}): {item}")
                continue
            cases = entry.get("cases") or []
            reason = entry.get("not_exercisable")
            if cases:
                exercised += 1
                for cid in cases:
                    if cid not in known_case_ids:
                        failures.append(
                            f"UNKNOWN CASE ID in surface-map.yaml ({kind} -> {item}): {cid}"
                        )
            elif reason:
                not_ex += 1
            else:
                unmapped += 1
                failures.append(
                    f"EMPTY MAPPING in surface-map.yaml ({kind}): {item}"
                )
        stats[kind] = {
            "total": len(items),
            "exercised": exercised,
            "not_exercisable": not_ex,
            "unmapped": unmapped,
        }
    return failures, stats


def verify_report(report_dir: pathlib.Path, smap: dict[str, dict[str, Any]]) -> list[str]:
    """Verify runtime surfaces-covered.json from a real stress run against surface-map.yaml."""
    cov_file = report_dir / "surfaces-covered.json"
    if not cov_file.exists():
        return [f"MISSING RUNTIME EVIDENCE: {cov_file}"]
    covered = json.loads(read_text(cov_file))
    kind_alias = {
        "worker_routes": "worker_route",
        "cli_commands": "cli_command",
        "helm_values_keys": "helm_value",
        "condition_types": "condition_type",
        "kubeadp_io_keys": "kubeadp_io_key",
        "a2a_policy_actions": "a2a_policy_action",
    }
    failures: list[str] = []
    for map_kind, log_kind in kind_alias.items():
        kmap = smap.get(map_kind) or {}
        seen = covered.get(log_kind) or {}
        for sid, entry in kmap.items():
            if not isinstance(entry, dict) or not entry.get("cases"):
                continue
            if sid not in seen or not seen[sid]:
                failures.append(
                    f"NOT MARKED IN RUNTIME REPORT ({map_kind}): {sid} (expected by {entry['cases']})"
                )
    return failures


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="kubeadp coverage inventory")
    parser.add_argument(
        "--gate",
        action="store_true",
        help="Offline gate: verify surface-map.yaml completeness, case-ID existence, REST/CRD/UI coverage, and case-ID lint",
    )
    parser.add_argument(
        "--lint",
        action="store_true",
        help="Exit non-zero if any case/step/journey ID is malformed or duplicated",
    )
    parser.add_argument(
        "--verify-report",
        metavar="DIR",
        help="Verify surfaces-covered.json in DIR from a real stress run against surface-map.yaml",
    )
    args = parser.parse_args(argv)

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
    smap = load_surface_map()

    if args.verify_report:
        v_errors = verify_report(pathlib.Path(args.verify_report), smap)
        if v_errors:
            for e in v_errors:
                print(e, file=sys.stderr)
            return 1
        print(f"runtime surface report OK: {args.verify_report}")
        return 0

    if args.lint:
        id_errors, id_counts = lint_case_ids(
            stress_files, journey_files, ui_sections
        )
        if id_errors:
            for e in id_errors:
                print(e, file=sys.stderr)
            return 1
        print(
            f"case-id lint OK: {id_counts['stress_cases']} stress cases, "
            f"{id_counts['ui_steps']} UI steps, {id_counts['journeys']} journeys"
        )
        return 0

    if args.gate:
        failures: list[str] = []
        id_errors, id_counts = lint_case_ids(
            stress_files, journey_files, ui_sections
        )
        failures.extend(id_errors)
        known_ids: set[str] = set()
        for text in stress_files.values():
            known_ids.update(STRESS_CASE_RE.findall(text))
        for text in ui_sections.values():
            known_ids.update(UI_STEP_RE.findall(text))
        map_errors, map_stats = validate_surface_map(smap, known_ids)
        failures.extend(map_errors)
        for r in route_rows:
            if not r["stress"] and not r["journeys"]:
                failures.append(f"UNCOVERED REST ROUTE: {r['method']} {r['pattern']}")
        for c in crd_rows:
            if not c["valid_hits"]:
                failures.append(f"UNCOVERED CRD (valid): {c['kind']}")
            if not c["invalid_hits"]:
                failures.append(f"UNCOVERED CRD (invalid): {c['kind']}")
        for u in ui_routes:
            if not u["hits"]:
                failures.append(f"UNCOVERED UI ROUTE: {u['route']} ({u['component']})")
        for s in sidebar_entries:
            if not s["hits"]:
                failures.append(f"UNCOVERED SIDEBAR ENTRY: {s['to']}")
        if failures:
            for f in failures:
                print(f, file=sys.stderr)
            return 1
        summary_parts = [
            f"{route_counts['total']} REST routes",
            f"{crd_counts['crds']} CRDs (valid+invalid)",
            f"{ui_counts['routes_total']} UI routes",
            f"{ui_counts['sidebar_total']} sidebar entries",
        ]
        for k, st in map_stats.items():
            summary_parts.append(
                f"{k}={st['exercised']}/{st['total']} (not_ex={st['not_exercisable']})"
            )
        print("coverage gate OK: " + ", ".join(summary_parts))
        return 0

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
