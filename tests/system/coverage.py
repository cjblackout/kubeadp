#!/usr/bin/env python3
"""Release gate for system-test surface coverage.

Compares the full surface universe (tests/coverage/surfaces.py, extracted
from the product sources) with the surfaces the system tests actually used
(record files written by tests/system/runner/run.py for every passing
case).  A surface is covered when a passing case used it and recorded that
use; the gate exits 1 while any surface is open.

Usage:
    python3 tests/system/coverage.py [--record PATH]... [--open]
                                    [--exceptions FILE] [--fake]

Only records of REAL runs count for the gate; --fake counts the fake-mode
records instead (shown on request, never a release result).  --record takes
a record file or a directory (every *.json inside is merged).  Without
--record the default report directory tests/system/reports is scanned.
Exceptions live in tests/system/coverage_exceptions.yaml (one entry with a
reason each); an entry for a surface the product no longer has is an error.
"""

from __future__ import annotations

import argparse
import json
import pathlib
import sys
from typing import Any

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parents[1] / "coverage"))

import surfaces  # noqa: E402

REPO_ROOT = surfaces.REPO_ROOT
DEFAULT_RECORDS = pathlib.Path(__file__).resolve().parent / "reports"
DEFAULT_EXCEPTIONS = pathlib.Path(__file__).resolve().parent / \
    "coverage_exceptions.yaml"

# universe key in surfaces.export_all() -> coverage kind reported
KINDS: list[tuple[str, str, str]] = [
    # (universe, kind, human label)
    ("rest_routes", "rest", "REST routes (operator)"),
    ("worker_routes", "worker", "daemon routes"),
    ("cli_commands", "cli", "kubeadp-cli commands"),
    ("crd_spec_fields", "crd_field", "CRD spec fields"),
    ("crd_defaults", "crd_default", "CRD defaults"),
    ("crd_rules", "crd_rule", "CRD validation rules"),
    ("conditions", "condition", "condition states"),
    ("metrics", "metric", "metrics"),
    ("events", "event", "event reasons"),
    ("kubeadp_io_keys", "kubeadp_io", "kubeadp.io keys"),
    ("helm_values_keys", "helm", "chart values"),
    ("dashboard_pages", "dashboard", "console pages"),
    ("a2a_policy_actions", "a2a", "A2A policy actions"),
    ("pairs", "pair", "dimension value pairs"),
    ("transitions", "transition", "state transitions"),
    ("transition_pairs", "transition_pair", "transition pairs"),
]


def universe() -> dict[str, list[str]]:
    """The full surface universe keyed by coverage kind."""
    data = surfaces.export_all()
    out: dict[str, list[str]] = {}
    for key, kind, _label in KINDS:
        if key == "dashboard_pages":
            pages = {r["route"] if isinstance(r, dict) else r
                     for r in data.get("dashboard_pages", [])}
            pages |= set(data.get("sidebar_entries", []))
            out[kind] = sorted(pages)
        elif key == "rest_routes":
            out[kind] = sorted("%s %s" % (r["method"], r["pattern"])
                               for r in data["rest_routes"])
        elif key == "worker_routes":
            out[kind] = sorted("%s %s" % (r["method"], r["path"])
                               for r in data["worker_routes"])
        elif key == "pairs":
            out[kind] = _model("dimensions").allowed_pairs()
        elif key == "transitions":
            out[kind] = _model("transitions").transitions()
        elif key == "transition_pairs":
            out[kind] = _model("transitions").transition_pairs()
        else:
            out[kind] = sorted(data[key])
    return out


_MODEL_CACHE: dict[str, Any] = {}


def _model(name: str):
    """One of the tests/system/model data modules."""
    if name not in _MODEL_CACHE:
        model_dir = pathlib.Path(__file__).resolve().parents[1] / "system" / "model"
        if str(model_dir) not in sys.path:
            sys.path.insert(0, str(model_dir))
        import importlib

        _MODEL_CACHE[name] = importlib.import_module(name)
    return _MODEL_CACHE[name]


def _bucket(kind_items: dict) -> dict[str, set[str]]:
    return {k: set(v) for k, v in (kind_items or {}).items()
            if isinstance(v, list)}


def load_records(paths: list[pathlib.Path], wanted_mode: str
                 ) -> tuple[dict[str, set[str]], dict[str, set[str]],
                            dict[str, set[str]],
                            dict[str, dict[str, int]], int, int]:
    """Merge record files into (covered, applied, used, usage) per kind.

    Only records whose mode equals wanted_mode are counted; legacy records
    without a mode are skipped with one summary warning.  A record file
    that cannot be read or parsed is an ERROR (exit 1), not a warning.

    `usage` counts, per kind and surface, the number of distinct record
    files in which the surface appears in any of the covered, applied or
    used buckets: how often the system cases actually touched it.  The
    open-surface listing (--open) sorts by this count, most used first.
    """
    covered: dict[str, set[str]] = {}
    applied: dict[str, set[str]] = {}
    used: dict[str, set[str]] = {}
    usage: dict[str, dict[str, int]] = {}
    files: list[pathlib.Path] = []
    for p in paths:
        if p.is_dir():
            files.extend(sorted(p.rglob("*.json")))
        else:
            files.append(p)
    counted = skipped_other = skipped_legacy = 0
    for f in files:
        try:
            data = json.loads(f.read_text(encoding="utf-8"))
        except (OSError, ValueError) as exc:
            raise SystemExit("cannot read record %s: %s" % (f, exc))
        if not isinstance(data, dict):
            raise SystemExit("record %s is not a JSON object" % f)
        if "results" in data:
            continue  # a run report (system-*.json), not a per-case record
        if "cases" in data:
            # Aggregate record of the pre-hardening format: no mode, no
            # applied/used split -- not usable for the gate.
            skipped_legacy += 1
            continue
        mode = data.get("mode")
        if not mode:
            skipped_legacy += 1
            continue
        if mode != wanted_mode:
            skipped_other += 1
            continue
        counted += 1
        for kind, items in _bucket(data.get("covered")).items():
            covered.setdefault(kind, set()).update(items)
        for kind, items in _bucket(data.get("applied")).items():
            applied.setdefault(kind, set()).update(items)
        for kind, items in _bucket(data.get("used")).items():
            used.setdefault(kind, set()).update(items)
        mentioned = {}
        for key in ("covered", "applied", "used"):
            for kind, items in _bucket(data.get(key)).items():
                mentioned.setdefault(kind, set()).update(items)
        for kind, items in mentioned.items():
            per = usage.setdefault(kind, {})
            for s in items:
                per[s] = per.get(s, 0) + 1
    if skipped_legacy:
        print("note: skipped %d record file(s) without a mode (written "
              "before the recording hardening)" % skipped_legacy,
              file=sys.stderr)
    if skipped_other:
        print("note: skipped %d record file(s) of other modes (counted "
              "mode: %s)" % (skipped_other, wanted_mode), file=sys.stderr)
    return covered, applied, used, usage, counted, 0


def load_exceptions(path: pathlib.Path) -> dict[str, dict[str, str]]:
    """Exceptions keyed kind -> surface -> reason.

    Whether an exception still names an existing product surface is checked
    in main() (an unknown surface there is an error, exit 1).
    """
    if not path.exists():
        return {}
    import yaml
    data = yaml.safe_load(path.read_text(encoding="utf-8")) or {}
    if not isinstance(data, dict):
        raise SystemExit("%s must be a mapping of kind -> surface -> reason"
                         % path)
    return data


def covered_of(kind: str, wanted: str,
               covered: set[str]) -> bool:
    """A CRD field or chart value is covered when an ancestor path was
    recorded (the parent carries the children); others exact."""
    if kind in ("crd_field", "helm"):
        if wanted in covered:
            return True
        prefix = wanted + "."
        return any(c.startswith(prefix) for c in covered)
    return wanted in covered


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--record", action="append", default=[],
                    help="record file or directory (repeatable; default: "
                         "%s)" % DEFAULT_RECORDS)
    ap.add_argument("--open", action="store_true",
                    help="list the open surfaces")
    ap.add_argument("--exceptions", default=str(DEFAULT_EXCEPTIONS),
                    help="exception file (kind -> surface -> reason)")
    ap.add_argument("--fake", action="store_true",
                    help="count fake-mode records instead of real ones "
                         "(diagnosis only; the release gate counts real runs)")
    args = ap.parse_args()

    wanted_mode = "fake" if args.fake else "real"
    paths = [pathlib.Path(p) for p in args.record] or [DEFAULT_RECORDS]
    for p in paths:
        if not p.exists():
            raise SystemExit("record path %s does not exist" % p)
    uni = universe()
    covered, applied, used, usage, counted, _skipped = load_records(
        paths, wanted_mode)
    exceptions = load_exceptions(pathlib.Path(args.exceptions))

    rows = []
    total_open = 0
    unknown_exc: list[str] = []
    for _key, kind, label in KINDS:
        surfaces_u = uni.get(kind, [])
        have = covered.get(kind, set())
        exc = {s: r for s, r in (exceptions.get(kind) or {}).items()
               if isinstance(r, str)}
        unknown = [s for s in exc if s not in surfaces_u]
        if unknown:
            unknown_exc.extend("%s: %s" % (kind, s) for s in unknown)
        # Open surfaces, most used first: a surface exercised by many
        # record files is the cheapest to close, so it tops the --open
        # list; ties keep alphabetical order.
        open_list = sorted(
            (s for s in surfaces_u
             if not covered_of(kind, s, have) and s not in exc),
            key=lambda s: (-usage.get(kind, {}).get(s, 0), s))
        exc_used = sum(1 for s in surfaces_u if s in exc
                       and not covered_of(kind, s, have))
        n = len(surfaces_u)
        c = sum(1 for s in surfaces_u if covered_of(kind, s, have))
        a = sum(1 for s in surfaces_u if covered_of(kind, s, applied.get(kind, set())))
        u = sum(1 for s in surfaces_u if covered_of(kind, s, used.get(kind, set())))
        rows.append((label, n, c, a, u, exc_used, len(open_list), open_list))
        total_open += len(open_list)

    if unknown_exc:
        raise SystemExit(
            "exceptions for surfaces the product no longer has:\n  "
            + "\n  ".join(sorted(unknown_exc)))

    print("counted mode: %s (%d record file(s))" % (wanted_mode, counted))
    print("%-26s %7s %8s %8s %6s %9s %6s %7s"
          % ("kind", "total", "covered", "applied", "used", "excepted",
             "open", "percent"))
    gt = gc = ga = gu = ge = 0
    for label, n, c, a, u, e, o, _open_list in rows:
        gt += n
        gc += c
        ga += a
        gu += u
        ge += e
        pct = ("%.1f%%" % (100.0 * c / (n - e))) if n > e else "-"
        print("%-26s %7d %8d %8d %6d %9d %6d %7s"
              % (label, n, c, a, u, e, o, pct))
    pct = ("%.1f%%" % (100.0 * gc / (gt - ge))) if gt > ge else "-"
    print("%-26s %7d %8d %8d %6d %9d %6d %7s"
          % ("TOTAL", gt, gc, ga, gu, ge, total_open, pct))

    if args.open:
        for label, _n, _c, _a, _u, _e, _o, open_list in rows:
            for s in open_list:
                print("OPEN %-26s %s" % (label, s))

    if total_open:
        print("\nFAIL: %d surface(s) not covered by passing system cases"
              % total_open)
        return 1
    print("\nOK: every product surface is covered by a passing system case")
    return 0


if __name__ == "__main__":
    sys.exit(main())
