#!/usr/bin/env python3
"""Release gate for system-test surface coverage.

One universe, one place: every point the product has, read from the code
(tests/coverage/surfaces.py), from the console source (ui/src), from the
command line source (src/kubeadp-agent) and from model/scenario_lines.py --
routes, daemon routes, commands, spec fields, defaults, rules, conditions,
events, metrics, kubeadp.io keys, chart values, console pages, A2A policy
actions, pairs of settings, transitions and pairs of transitions, and their
combinations (route x role, daemon route x refusal, field set in the
console, field changed on a live object, control x device, page x device x
theme, page x role, command x refusal, command line options, triples of
core settings, scenarios of use).

A point counts only when a case that PASSES on a real cluster proves it
with ctx.prove or ctx.observe; the record files written by
tests/system/runner/run.py for every passing case are the evidence.  The
gate exits 1 while any point is open.

Each open point has a state:
  proven            a passing real run proved it (never open, shown in --by-case)
  not passed        a case proves it, but the latest run of it did not pass
  applied           a run carried the value and the product stored it, but
                    no passing run has shown its effect yet (the case must
                    read the settings back, ctx.prove_run)
  no case           no present case proves it; one has to be written

Usage:
    python3 tests/system/coverage.py [--record PATH]... [--open]
                                     [--exceptions FILE] [--fake]
                                     [--area LABEL] [--by-case]

Only records of REAL runs count for the gate; --fake counts the fake-mode
records instead (shown on request, never a release result).  --record takes
a record file or a directory (every *.json inside is merged).  Without
--record the default report directory tests/system/reports is scanned.
Exceptions live in tests/system/coverage_exceptions.yaml (one entry with a
reason each); an entry for a surface the product no longer has is an error.
A point that cannot exist is taken out of the universe by a rule with its
reason in this file, never by an exception entry (see
_immutable_fields()).
"""

from __future__ import annotations

import argparse
import json
import pathlib
import re
import sys
from itertools import combinations, product
from typing import Any

sys.path.insert(0, str(pathlib.Path(__file__).resolve().parents[1] / "coverage"))

import surfaces  # noqa: E402

REPO_ROOT = surfaces.REPO_ROOT
DEFAULT_RECORDS = pathlib.Path(__file__).resolve().parent / "reports"
DEFAULT_EXCEPTIONS = pathlib.Path(__file__).resolve().parent / \
    "coverage_exceptions.yaml"

ROLES = ("nobody", "viewer", "operator", "admin")
DEVICES = ("desktop", "phone")
# The core settings (and their triples) live in model/dimensions.py: the
# universe here and the recorder both build on the same tuple.
CONTROL = re.compile(
    r"<(button|input|textarea|select|[A-Z]\w*(?:Button|Select|Checkbox|Switch|Tabs?|Input|Dialog|Menu)|Select|Checkbox)\b")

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
    # Combinations: the same subject with the role, the device, the theme
    # or the refusal a user meets it under.
    ("rest_role", "rest_role", "REST route x role"),
    ("worker_refusal", "worker_refusal", "daemon route x refusal"),
    ("console_field", "console_field", "field set in the console"),
    ("live_field", "live_field", "field changed on a live object"),
    ("control", "control", "control of the console x device"),
    ("page_theme", "page_theme", "page x device x theme"),
    ("page_role", "page_role", "page x role"),
    ("cli_refusal", "cli_refusal", "command x refusal"),
    ("cli_option", "cli_option", "option of the command line"),
    ("triple", "triple", "triples of core settings"),
    ("scenario", "scenario", "scenarios of use"),
]

REFUSAL_FLAVORS = ("no right", "no such object", "no server")
DAEMON_FLAVORS = ("no token", "the token of a run")


def controls() -> list[str]:
    """Every control in the source of the console, by file and position."""
    out = []
    for f in sorted((REPO_ROOT / "ui/src").rglob("*.tsx")):
        rel = f.relative_to(REPO_ROOT / "ui/src").as_posix()
        if "__tests__" in rel or "mocks" in rel or ".test." in rel:
            continue
        seen: dict[str, int] = {}
        for m in CONTROL.finditer(f.read_text(encoding="utf-8")):
            seen[m[1]] = seen.get(m[1], 0) + 1
            out.append("%s %s#%d" % (rel, m[1], seen[m[1]]))
    return out


def cli_flags() -> list[str]:
    """Every long option of the command line, from its clap definitions."""
    out = set()
    for f in (REPO_ROOT / "src/kubeadp-agent/src").rglob("*cli*.rs"):
        for m in re.finditer(
                r'long\s*=\s*"([a-z0-9-]+)"|#\[arg\([^)]*\blong\b(?!\s*=)[^)]*\)\]\s*(?:pub )?(\w+):',
                f.read_text(encoding="utf-8")):
            out.add("--" + (m[1] or m[2].replace("_", "-")))
    return sorted(out)


def _scenario_ids() -> list[str]:
    """Every scenario of use, from model/scenario_lines.py (one universe, one place)."""
    model_dir = pathlib.Path(__file__).resolve().parents[1] / "system" / "model"
    if str(model_dir) not in sys.path:
        sys.path.insert(0, str(model_dir))
    import scenario_lines

    return scenario_lines.scenarios()


def triples() -> list[str]:
    """All allowed triples of core settings, in the fixed order of CORE."""
    import dimensions as d

    dims = {x["name"]: ["%s=%s" % (x["name"], v["value"]) for v in x["values"]]
            for x in d.DIMENSIONS}
    bad = [frozenset(p) for p in d.forbidden_pairs()]
    return [" + ".join(c) for names in combinations(d.CORE, 3)
            for c in product(*[dims[n] for n in names])
            if not any(b <= set(c) for b in bad)]


def _immutable_fields(data: dict) -> set[str]:
    """The fields the API server refuses to change, from the CRD rules.

    Generator rule (not an exception): for a field the CRD marks immutable
    (a CEL rule comparing self with oldSelf), changing it is impossible, so
    the point is the refusal -- a case proves it by attempting the change
    and expecting the refusal.  Such a field appears in the
    'field changed on a live object' universe as '<field>: refusal'.
    """
    out: set[str] = set()
    for crd in data.get("crds", []):
        for r in crd.get("cel_rules", []):
            if not r.get("immutable"):
                continue
            path = r.get("path") or ""
            if path.startswith("spec."):
                out.add("%s.%s" % (crd["kind"], path))
                continue
            # A rule on the whole spec guards the fields it compares.
            s = set(re.findall(r"\bself\.(\w+)\b", r.get("rule", "")))
            o = set(re.findall(r"\boldSelf\.(\w+)\b", r.get("rule", "")))
            for f in s & o:
                out.add("%s.spec.%s" % (crd["kind"], f))
    return out


def universe() -> dict[str, list[str]]:
    """The full point universe keyed by coverage kind. One universe, one place."""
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
        elif key == "rest_role":
            out[kind] = sorted("%s as %s" % x
                               for x in product(out["rest"], ROLES))
        elif key == "worker_refusal":
            out[kind] = sorted("%s with %s" % x
                               for x in product(out["worker"], DAEMON_FLAVORS))
        elif key == "console_field":
            out[kind] = list(out["crd_field"])
        elif key == "live_field":
            immut = _immutable_fields(data)
            out[kind] = sorted(
                "%s: refusal" % f if f in immut else f
                for f in out["crd_field"])
        elif key == "control":
            out[kind] = sorted("%s on %s" % x
                               for x in product(controls(), DEVICES))
        elif key == "page_theme":
            out[kind] = sorted(
                "%s on %s, %s" % x
                for x in product(out["dashboard"], DEVICES, ("light", "dark")))
        elif key == "page_role":
            out[kind] = sorted("%s as %s" % x
                               for x in product(out["dashboard"], ROLES))
        elif key == "cli_refusal":
            out[kind] = sorted("%s: %s" % x
                               for x in product(out["cli"], REFUSAL_FLAVORS))
        elif key == "cli_option":
            out[kind] = cli_flags()
        elif key == "triple":
            out[kind] = sorted(triples())
        elif key == "scenario":
            out[kind] = _scenario_ids()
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


def load_reports(paths: list[pathlib.Path]) -> tuple[dict, dict]:
    """Per-case evidence from the run reports (system-*.json).

    Returns (passed, failed):
      passed: (case name, engine) -> {kind: set(surfaces)} for results that
              passed -- what a passing run proved, for --by-case.
      failed: kind -> surface -> set((case name, engine)) for results that
              failed or errored with that surface in their record -- a
              present case that has not (yet) passed, for the state.
    """
    passed: dict[tuple, dict] = {}
    failed: dict[str, dict] = {}
    files = []
    for p in paths:
        if p.is_dir():
            files.extend(sorted(p.rglob("system-*.json")))
        else:
            files.append(p)
    for f in files:
        try:
            data = json.loads(f.read_text(encoding="utf-8"))
        except (OSError, ValueError) as exc:
            raise SystemExit("cannot read report %s: %s" % (f, exc))
        if not isinstance(data, dict) or "results" not in data:
            continue
        for r in data.get("results", []):
            case = (r.get("case", ""), r.get("engine", ""))
            surf = r.get("surfaces") or {}
            cov = _bucket(surf.get("covered"))
            if r.get("status") == "pass":
                merged = passed.setdefault(case, {})
                for kind, items in cov.items():
                    merged.setdefault(kind, set()).update(items)
            elif r.get("status") in ("fail", "error"):
                for kind, items in cov.items():
                    per = failed.setdefault(kind, {})
                    for s in items:
                        per.setdefault(s, set()).add(case)
    return passed, failed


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


def _state_token(kind: str, surface: str, failed: dict,
                 applied: dict) -> str:
    cases = sorted("%s/%s" % c for c in failed.get(kind, {}).get(surface, ()))
    if cases:
        return "not passed: %s" % ", ".join(cases)
    if covered_of(kind, surface, applied.get(kind, set())):
        # Stored by an accepted object, no passing run has shown the effect.
        return "applied"
    return "no case"


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--record", action="append", default=[],
                    help="record file or directory (repeatable; default: "
                         "%s)" % DEFAULT_RECORDS)
    ap.add_argument("--open", action="store_true",
                    help="list the open points with their state")
    ap.add_argument("--exceptions", default=str(DEFAULT_EXCEPTIONS),
                    help="exception file (kind -> surface -> reason)")
    ap.add_argument("--fake", action="store_true",
                    help="count fake-mode records instead of real ones "
                         "(diagnosis only; the release gate counts real runs)")
    ap.add_argument("--area",
                    help="show only the kinds whose label contains this "
                         "text (e.g. 'console' or 'pair')")
    ap.add_argument("--by-case", action="store_true",
                    help="for every case, the points it proves or attempts")
    args = ap.parse_args()

    wanted_mode = "fake" if args.fake else "real"
    paths = [pathlib.Path(p) for p in args.record] or [DEFAULT_RECORDS]
    for p in paths:
        if not p.exists():
            raise SystemExit("record path %s does not exist" % p)
    uni = universe()
    covered, applied, used, usage, counted, _skipped = load_records(
        paths, wanted_mode)
    passed, failed = load_reports(paths)
    exceptions = load_exceptions(pathlib.Path(args.exceptions))

    rows = []
    total_open = 0
    unknown_exc: list[str] = []
    for _key, kind, label in KINDS:
        surfaces_u = uni.get(kind, [])
        if args.area and args.area.lower() not in label.lower():
            continue
        have = covered.get(kind, set())
        exc = {s: r for s, r in (exceptions.get(kind) or {}).items()
               if isinstance(r, str)}
        unknown = [s for s in exc if s not in surfaces_u]
        if unknown:
            unknown_exc.extend("%s: %s" % (kind, s) for s in unknown)
        # Open points, most used first: a point exercised by many record
        # files is the cheapest to close, so it tops the --open list; ties
        # keep alphabetical order.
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
        # States of the open points: not passed = a present case proves it
        # and has not passed yet; applied = the product stored the value but
        # no passing run has shown its effect yet; no case = nothing present
        # proves it.
        not_passed = applied_open = no_case = 0
        for s in open_list:
            if failed.get(kind, {}).get(s):
                not_passed += 1
            elif covered_of(kind, s, applied.get(kind, set())):
                applied_open += 1
            else:
                no_case += 1
        rows.append((kind, label, n, c, a, u, exc_used, len(open_list),
                     open_list, not_passed, applied_open, no_case))
        total_open += len(open_list)

    if unknown_exc:
        raise SystemExit(
            "exceptions for surfaces the product no longer has:\n  "
            + "\n  ".join(sorted(unknown_exc)))

    print("counted mode: %s (%d record file(s))" % (wanted_mode, counted))
    print("%-26s %7s %8s %8s %6s %9s %6s %9s %7s %8s %7s"
          % ("kind", "total", "covered", "applied", "used", "excepted",
             "open", "not-pass", "appl-open", "no-case", "percent"))
    gt = gc = ga = gu = ge = go = gn = gao = gw = 0
    for _kind, label, n, c, a, u, e, o, _open_list, np2, ao2, nc2 in rows:
        gt += n
        gc += c
        ga += a
        gu += u
        ge += e
        go += o
        gn += np2
        gao += ao2
        gw += nc2
        pct = ("%.1f%%" % (100.0 * c / (n - e))) if n > e else "-"
        print("%-26s %7d %8d %8d %6d %9d %6d %9d %7d %8d %7s"
              % (label, n, c, a, u, e, o, np2, ao2, nc2, pct))
    pct = ("%.1f%%" % (100.0 * gc / (gt - ge))) if gt > ge else "-"
    print("%-26s %7d %8d %8d %6d %9d %6d %9d %7d %8d %7s"
          % ("TOTAL", gt, gc, ga, gu, ge, go, gn, gao, gw, pct))

    if args.open:
        for kind, _label, _n, _c, _a, _u, _e, _o, open_list, _np, _ao, _nc in rows:
            for s in open_list:
                print("OPEN %-26s %s [%s]"
                      % (_label, s, _state_token(kind, s, failed, applied)))

    if args.by_case:
        for (case, engine), per in sorted(passed.items()):
            names = []
            for kind in sorted(per):
                names.extend(sorted(per[kind]))
            print("CASE %s %s: %d point(s)" % (case, engine, len(names)))
            for kind in sorted(per):
                for s in sorted(per[kind]):
                    print("  %s: %s" % (kind, s))
        for kind, per in sorted(failed.items()):
            for s, cases in sorted(per.items()):
                for case, engine in sorted(cases):
                    print("ATTEMPT %s %s: %s: %s (not passed)"
                          % (case, engine, kind, s))

    if total_open:
        print("\nFAIL: %d point(s) not covered by passing system cases"
              % total_open)
        return 1
    print("\nOK: every product point is covered by a passing system case")
    return 0


if __name__ == "__main__":
    sys.exit(main())
