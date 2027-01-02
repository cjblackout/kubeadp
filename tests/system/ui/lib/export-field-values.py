#!/usr/bin/env python3
"""Export CRD field lists and live_values.py samples to JSON for Playwright form specs.

Single source of truth: reads field paths from tests/coverage/surfaces.py
and good/bad values from tests/system/model/rows/live_values.py (no second
table).
"""
from __future__ import annotations

import json
import sys
from pathlib import Path

_REPO = Path(__file__).resolve().parents[4]
sys.path.insert(0, str(_REPO / "tests" / "coverage"))
sys.path.insert(0, str(_REPO / "tests" / "system" / "model" / "rows"))
sys.path.insert(0, str(_REPO / "tests" / "system" / "runner"))

import live_values as lv  # noqa: E402
import surfaces  # noqa: E402

OUT_PATH = _REPO / "tests" / "system" / "ui" / "manifests" / "form-fields.json"


def build_export() -> dict:
    crds = {c["kind"]: c for c in surfaces.load_crds()}
    data: dict = {"kinds": {}}
    for kind in lv.KINDS:
        crd = crds.get(kind)
        if not crd:
            continue
        paths = sorted(crd.get("spec_field_paths") or [])
        fields: dict = {}
        for p in paths:
            try:
                vals = lv.values_for(kind, p)
                if isinstance(vals, dict):
                    fields[p] = {
                        "good": vals.get("good", []),
                        "bad": vals.get("bad"),
                        "refusal": vals.get("refusal"),
                    }
                elif isinstance(vals, (list, tuple)) and len(vals) == 4:
                    fields[p] = {
                        "good": [vals[0], vals[1]],
                        "bad": vals[2],
                        "refusal": vals[3],
                    }
                elif isinstance(vals, (list, tuple)):
                    fields[p] = {"good": list(vals), "bad": None, "refusal": None}
                else:
                    fields[p] = {"good": [], "bad": None, "refusal": None}
            except Exception as exc:
                fields[p] = {"good": [], "bad": None, "error": str(exc)}
        data["kinds"][kind] = {
            "plural": crd.get("plural", ""),
            "fieldCount": len(paths),
            "fields": fields,
        }
    return data


def main() -> int:
    data = build_export()
    OUT_PATH.parent.mkdir(parents=True, exist_ok=True)
    OUT_PATH.write_text(json.dumps(data, indent=2, sort_keys=True) + "\n")
    total = sum(k["fieldCount"] for k in data["kinds"].values())
    print(f"wrote {OUT_PATH}: {len(data['kinds'])} kinds, {total} fields")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
