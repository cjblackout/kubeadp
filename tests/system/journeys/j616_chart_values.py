# Copyright Contributors to the kubeadp project
"""J616 - every chart value, as data plus one loop.

The data is model/rows/platform.py (CHART_VALUES, one row per leaf of
charts/kubeadp/values.yaml; AFFECTS, the companion objects each value may
change; INSTALL_LEG, the values whose effect needs a running release;
INVALID_VALUES, one row per typed/enum leaf). This journey walks it, every
point in its own ctx.part so that one failure hides no other:

  J616-01  the render half - the row's second value changes the documented
           target object and nothing else - and, on a real cluster, the
           dry-run half - the full render with the value set applies against
           the cluster's schemas. A point is proven when both halves hold.
  J616-02  the invalid values - one row per typed/enum leaf, set to a value
           of the wrong type or outside the enum; helm or the API server
           must refuse it with a message that names the value. A value
           neither refuses is a finding, not a failure to hide.

On the stub (the broken product) neither half can be proven, so the cases
fail - the self-proof. The install half (the effect of a value in a running
release) is walked by the install scenarios off INSTALL_LEG.
"""
from __future__ import annotations

import importlib.util
import sys
from concurrent.futures import ThreadPoolExecutor, as_completed
from pathlib import Path

from framework import CaseSpec

_MODEL = Path(__file__).resolve().parents[1] / "model" / "rows"
# contract.load() already executed this rows file as "model_rows_platform"
# (a second execution would re-register its scenarios and fail), so reuse it.
plat = sys.modules.get("model_rows_platform")
if plat is None:
    _spec = importlib.util.spec_from_file_location(
        "model_rows_platform", str(_MODEL / "platform.py"))
    plat = importlib.util.module_from_spec(_spec)  # type: ignore[arg-type]
    sys.modules["model_rows_platform"] = plat
    sys.path.insert(0, str(_MODEL))
    _spec.loader.exec_module(plat)

_POOL = 20


def _stub_guard(ctx):
    if ctx.env.mode == "stub":
        ctx.fail("J616 mode", "static chart checks cannot be proven against the stub")


def _rows():
    return [r for r in plat.CHART_VALUES if r[2][0] != "none"]


def _check_row(value, second, check, base, real, ns):
    """(render ok, render detail, dry-run ok, dry-run detail) for one row."""
    ok, detail = plat._row_effect(value, second, check, base)
    if not real:
        return (ok, detail, True, "")
    dry_ok, dry_detail = plat.row_dry_run(value, second, ns)
    return (ok, detail, dry_ok, dry_detail)


def _make_render():
    def _run(ctx, engine):
        _stub_guard(ctx)
        ns = ctx.env.namespace
        real = ctx.env.mode == "real"
        base = plat._render(plat.CHART, {})
        rows = _rows()
        results = {}
        with ThreadPoolExecutor(max_workers=_POOL) as ex:
            futs = {ex.submit(_check_row, value, second, check, base, real, ns): value
                    for value, second, check, _i, _n in rows}
            for fut in as_completed(futs):
                value = futs[fut]
                try:
                    results[value] = fut.result()
                except Exception as exc:  # noqa: BLE001
                    results[value] = (False, "crash: %s: %s" % (type(exc).__name__, exc), False, "")
        ok_count = dry_count = 0
        for value, second, check, _i, note in rows:
            with ctx.part(value):
                ok, detail, dry_ok, dry_detail = results[value]
                ctx.assert_true("J616 %s: the documented effect is in the render" % value,
                                ok, detail)
                if real:
                    ctx.assert_true("J616 %s: the render with the value set applies" % value,
                                    dry_ok, dry_detail)
                    if ok and dry_ok:
                        ctx.prove("helm", value, ok, True, label=note)
                        ok_count += 1
                        dry_count += 1
                elif ok:
                    ok_count += 1
        tail = (" and applies on the cluster for %d" % dry_count) if real else ""
        ctx.summary = ("J616-01: %d/%d chart values render their documented effect and "
                       "change nothing else%s" % (ok_count, len(rows), tail))
    return _run


def _make_invalid():
    def _run(ctx, engine):
        _stub_guard(ctx)
        ns = ctx.env.namespace
        real = ctx.env.mode == "real"
        rows = plat.INVALID_VALUES
        results = {}
        with ThreadPoolExecutor(max_workers=_POOL) as ex:
            futs = {ex.submit(plat.invalid_check, value, invalid, ns, real): value
                    for value, invalid, _kind in rows}
            for fut in as_completed(futs):
                value = futs[fut]
                try:
                    results[value] = fut.result()
                except Exception as exc:  # noqa: BLE001
                    results[value] = (None, False, "crash: %s: %s" % (type(exc).__name__, exc))
        refused = 0
        findings = []
        needs_real = []
        for value, invalid, kind in rows:
            with ctx.part(value):
                refused_by, names, detail = results[value]
                if not real:
                    # offline: only the helm half is decidable; the API-server
                    # half needs a real cluster, so it is noted, not failed
                    if refused_by == "helm":
                        ctx.assert_true("J616 %s: the helm refusal names the value" % value,
                                        names, detail)
                        if names:
                            refused += 1
                    else:
                        needs_real.append(value)
                    continue
                if refused_by is None:
                    findings.append("%s (%s): refused by neither helm nor the API server"
                                    % (value, kind))
                    ctx.fail("J616 %s: the invalid value is refused nowhere" % value, detail)
                    continue
                ctx.assert_true("J616 %s: the refusal names the value" % value,
                                names, detail)
                if names:
                    refused += 1
        if not real:
            ctx.summary = ("J616-02 (offline): %d/%d refused by helm naming the value; "
                           "%d need the API-server half on a real cluster"
                           % (refused, len(rows), len(needs_real)))
        elif findings:
            ctx.summary = ("J616-02: %d/%d invalid values refused naming the value; "
                           "FINDINGS: %s" % (refused, len(rows), "; ".join(findings)[:400]))
        else:
            ctx.summary = ("J616-02: %d/%d invalid values (enum/bool/int) are refused "
                           "by helm or the API server, each naming the value"
                           % (refused, len(rows)))
    return _run


def _cases():
    return [
        CaseSpec(
            case_id="J616-01",
            title="every chart value renders its effect and nothing else (%d)" % len(_rows()),
            journey="J616",
            description=("Every leaf of charts/kubeadp/values.yaml: the second value "
                         "changes the documented target object and no other object "
                         "(AFFECTS lists each value's companions), and the full render "
                         "with the value set applies against the cluster's schemas."),
            run=_make_render(),
            engines=("opencode",)),
        CaseSpec(
            case_id="J616-02",
            title="every typed/enum chart value is refused when wrong (%d)" % len(plat.INVALID_VALUES),
            journey="J616",
            description=("One row per leaf with a type or an enum: set to a value of "
                         "the wrong type or outside the enum, it is refused by helm or "
                         "the API server with a message that names the value."),
            run=_make_invalid(),
            engines=("opencode",)),
    ]


CASES = _cases()
