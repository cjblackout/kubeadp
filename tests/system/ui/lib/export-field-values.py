#!/usr/bin/env python3
"""Export all 10 console-form kinds, leaf paths, sections, branches and values to JSON.

Single source of truth:
- field paths and CEL rules come from tests/coverage/surfaces.py
- values come from tests/system/model/rows/live_values.py (no second table)
"""
from __future__ import annotations

import json
import re
import sys
from pathlib import Path

_REPO = Path(__file__).resolve().parents[4]
sys.path.insert(0, str(_REPO / "tests" / "coverage"))
sys.path.insert(0, str(_REPO / "tests" / "system" / "model" / "rows"))
sys.path.insert(0, str(_REPO / "tests" / "system" / "runner"))

import live_values as lv  # noqa: E402
import surfaces  # noqa: E402

OUT_PATH = _REPO / "tests" / "system" / "ui" / "manifests" / "form-fields.json"

ALL_KINDS = (
    "Team",
    "Role",
    "A2APolicy",
    "KubeadpConfig",
    "Project",
    "CronJob",
    "Job",
    "AgentSession",
    "Agent",
    "AgentTemplate",
)

# Route templates for each kind's create / edit / detail pages.
KIND_META = {
    "Team": {"create": "/teams/create", "edit": "/teams/{ns}/{name}/edit", "detail": "/teams/{ns}/{name}", "namespaced": True, "plural": "teams"},
    "Role": {"create": "/roles/create", "edit": "/roles/{ns}/{name}/edit", "detail": "/roles/{ns}/{name}", "namespaced": True, "plural": "roles"},
    "A2APolicy": {"create": "/messaging", "edit": "/messaging", "detail": "/messaging", "namespaced": True, "plural": "a2apolicies"},
    "KubeadpConfig": {"create": "/config#settings", "edit": "/config#settings", "detail": "/config#overview", "namespaced": False, "plural": "kubeadpconfigs"},
    "Project": {"create": "/projects/create", "edit": "/projects/{ns}/{name}/edit", "detail": "/projects/{ns}/{name}", "namespaced": True, "plural": "projects"},
    "CronJob": {"create": "/cronjobs/create", "edit": "/cronjobs/{ns}/{name}/edit", "detail": "/cronjobs/{ns}/{name}", "namespaced": True, "plural": "cronjobs"},
    "Job": {"create": "/jobs/create", "edit": None, "detail": "/jobs/{ns}/{name}", "namespaced": True, "plural": "jobs"},
    "AgentSession": {"create": "/sessions/create", "edit": "/sessions/{ns}/{name}/edit", "detail": "/sessions/{ns}/{name}", "namespaced": True, "plural": "agentsessions"},
    "Agent": {"create": "/agents/create", "edit": "/agents/{ns}/{name}/edit", "detail": "/agents/{ns}/{name}", "namespaced": True, "plural": "agents"},
    "AgentTemplate": {"create": "/templates/create", "edit": "/templates/{ns}/{name}/edit", "detail": "/templates/{ns}/{name}", "namespaced": True, "plural": "agenttemplates"},
}

# Exclusive (one-of) field groups detected from CEL XValidation rules.
_HAS_FIELD_RE = re.compile(r"\bhas\(self\.([a-zA-Z0-9_]+)\)")


def _leaf_paths(all_paths: list[str]) -> list[str]:
    """Keep only leaf paths (drop container paths that have child paths)."""
    sset = set(all_paths)
    leaves = []
    for p in sorted(sset):
        if p == "spec":
            continue
        is_parent = any(
            q != p and (q.startswith(p + ".") or q.startswith(p + "[]"))
            for q in sset
        )
        if not is_parent:
            leaves.append(p)
    return leaves


def _section_of(path: str) -> str:
    """Group a path into its form section by the top-level segment after spec."""
    body = path[5:] if path.startswith("spec.") else path
    head = body.split(".", 1)[0].split("[", 1)[0]
    return head or "general"


def _exclusive_groups(crd: dict | None) -> list[list[str]]:
    """Compute mutually-exclusive (one-of) field groups from CEL rules."""
    if not crd:
        return []
    groups: list[list[str]] = []
    seen: set[tuple[str, ...]] = set()
    for r in crd.get("cel_rules") or []:
        if isinstance(r, dict):
            base = r.get("path") or "spec"
            rule = r.get("rule") or ""
            msg = (r.get("message") or "").lower()
        else:
            base, rule, _imm, msg_raw = r
            msg = (msg_raw or "").lower()
        fields = sorted(set(_HAS_FIELD_RE.findall(rule)))
        if len(fields) < 2:
            continue
        is_xor = (
            "at most one" in msg
            or "mutually exclusive" in msg
            or "cannot be set together" in msg
            or "only one of" in msg
            or "either " in msg
            or ("<=" in rule and "1" in rule)
            or ("==" in rule and "1" in rule)
        )
        if not is_xor:
            continue
        full = tuple(f"{base}.{f}" if base else f for f in fields)
        if full not in seen:
            seen.add(full)
            groups.append(list(full))
    return groups


def _branches_for_section(sec_paths: list[str], xor_groups: list[list[str]]) -> list[dict]:
    """Split a section's leaf paths into non-conflicting exclusive branches."""
    active = [g for g in xor_groups if sum(1 for f in g if any(p == f or p.startswith(f + ".") for p in sec_paths)) >= 2]
    if not active:
        return [{"name": "default", "paths": sec_paths, "excluded": []}]
    # Expand along the first active exclusive group in this section.
    grp = active[0]
    branches = []
    for chosen in grp:
        others = [x for x in grp if x != chosen]
        kept = [p for p in sec_paths if not any(p == o or p.startswith(o + ".") for o in others)]
        short = chosen.split(".")[-1]
        branches.append({"name": short, "paths": kept, "excluded": others})
    return branches


def _values_for_kind(kind: str, path: str) -> dict:
    if kind not in lv.KINDS:
        return {"good": [], "bad": None, "refusal": None}
    try:
        vals = lv.values_for(kind, path)
        if isinstance(vals, dict):
            return {"good": vals.get("good", []), "bad": vals.get("bad"), "refusal": vals.get("refusal")}
        if isinstance(vals, (list, tuple)) and len(vals) == 4:
            return {"good": [vals[0], vals[1]], "bad": vals[2], "refusal": vals[3]}
        if isinstance(vals, (list, tuple)):
            return {"good": list(vals), "bad": None, "refusal": None}
    except Exception as exc:
        return {"good": [], "bad": None, "refusal": None, "error": str(exc)}
    return {"good": [], "bad": None, "refusal": None}


def build_export() -> dict:
    crds = {c["kind"]: c for c in surfaces.load_crds()}
    data: dict = {"kinds": {}}
    for kind in ALL_KINDS:
        meta = dict(KIND_META[kind])
        if kind == "Role":
            leaves = ["rules[].apiGroups[]", "rules[].resources[]", "rules[].verbs[]"]
            xor_groups = []
            fields = {
                "rules[].apiGroups[]": {"good": ["kubeadp.io", ""], "bad": None, "refusal": None},
                "rules[].resources[]": {"good": ["pods", "jobs"], "bad": None, "refusal": None},
                "rules[].verbs[]": {"good": ["get", "watch"], "bad": None, "refusal": None},
            }
        else:
            crd = crds.get(kind)
            all_paths = sorted((crd or {}).get("spec_field_paths") or [])
            leaves = _leaf_paths(all_paths)
            xor_groups = _exclusive_groups(crd)
            fields = {p: _values_for_kind(kind, p) for p in leaves}

        sections: dict[str, list[str]] = {}
        for p in leaves:
            sections.setdefault(_section_of(p), []).append(p)
        sec_out = {}
        for sec, spaths in sorted(sections.items()):
            sec_out[sec] = {
                "paths": spaths,
                "branches": _branches_for_section(spaths, xor_groups),
            }

        data["kinds"][kind] = {
            **meta,
            "leafCount": len(leaves),
            "exclusiveGroups": xor_groups,
            "sections": sec_out,
            "fields": fields,
        }
    return data


def main() -> int:
    data = build_export()
    OUT_PATH.parent.mkdir(parents=True, exist_ok=True)
    OUT_PATH.write_text(json.dumps(data, indent=2, sort_keys=True) + "\n")
    total = sum(k["leafCount"] for k in data["kinds"].values())
    print(f"wrote {OUT_PATH}: {len(data['kinds'])} kinds, {total} leaf fields")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
