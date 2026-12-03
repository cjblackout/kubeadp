#!/usr/bin/env python3
"""Generate tests/system/matrix.yaml from the real product and gate on it.

Sources (all read-only, stdlib only):
  charts/kubeadp/crds/*.yaml              CRD kinds + top-level spec fields
  internal/server/authz.go                controller REST routes
  src/kubeadp-agent/docs/routes.json      worker REST routes
  src/kubeadp-agent/docs/cli-reference.md CLI commands
  ui/src/App.tsx                          dashboard pages

The emitted matrix has exactly one row per product surface. Phase 1 proves
journey J1 (a job that changes files) through the cases in
journeys/j1_job_files.py; every surface the J1 cases exercise carries those
case ids, everything else is deferred with the Vikunja id KA-106.

Usage:
  python3 tests/system/matrix_gen.py            # regenerate + check
  python3 tests/system/matrix_gen.py --check    # check only (no rewrite)
  python3 tests/system/matrix_gen.py --no-deferred   # release gate: no deferred rows
"""

from __future__ import annotations

import argparse
import os
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(os.path.dirname(HERE))
sys.path.insert(0, os.path.join(HERE, "runner"))
sys.path.insert(0, os.path.join(HERE, "mocks"))

import matrix_check as mc  # noqa: E402

MATRIX_PATH = os.path.join(HERE, "matrix.yaml")

# ---------------------------------------------------------------------------
# Surfaces proven by journey J1, keyed by (kind, surface) -> case ids.
# The J1 cases assert each of these against independent truth (CRD via
# kubectl, worker pod filesystem via exec, or the scripted scenario).
# ---------------------------------------------------------------------------

J1 = {
    # job creation + status (case J1-01)
    ("controller", "POST /api/v1/namespaces/{namespace}/jobs/"): ["J1-01"],
    ("controller", "GET /api/v1/namespaces/{namespace}/jobs/{name}"): ["J1-01"],
    ("worker", "GET /api/v1/jobs/{job_id}"): ["J1-01"],
    ("cli", "status"): ["J1-01"],
    ("crd", "Job.spec.agentRef"): ["J1-01"],
    ("crd", "Job.spec.description"): ["J1-01"],
    # result text + usage (J1-02)
    ("worker", "GET /api/v1/jobs/{job_id}/result"): ["J1-02"],
    ("cli", "result"): ["J1-02"],
    # log (J1-03)
    ("controller", "GET /api/v1/namespaces/{namespace}/jobs/{name}/job-log"): ["J1-03"],
    ("controller", "GET /api/v1/namespaces/{namespace}/jobs/{name}/logs"): ["J1-03"],
    ("worker", "GET /api/v1/jobs/{job_id}/log"): ["J1-03"],
    ("cli", "log"): ["J1-03"],
    ("cli", "tail"): ["J1-03"],
    # events (J1-04)
    ("controller", "GET /api/v1/namespaces/{namespace}/jobs/{name}/events"): ["J1-04"],
    ("worker", "GET /api/v1/jobs/{job_id}/events"): ["J1-04"],
    # files (J1-05)
    ("controller", "GET /api/v1/namespaces/{namespace}/jobs/{name}/files"): ["J1-05"],
    ("worker", "GET /api/v1/jobs/{job_id}/files"): ["J1-05"],
    ("cli", "files"): ["J1-05"],
    # cat (J1-06)
    ("controller", "GET /api/v1/namespaces/{namespace}/jobs/{name}/cat"): ["J1-06"],
    ("worker", "GET /api/v1/jobs/{job_id}/cat"): ["J1-06"],
    ("cli", "cat"): ["J1-06"],
    # diff + diff stat (J1-07, J1-08)
    ("controller", "GET /api/v1/namespaces/{namespace}/jobs/{name}/diff"): ["J1-07", "J1-08"],
    ("worker", "GET /api/v1/jobs/{job_id}/diff"): ["J1-07", "J1-08"],
    ("cli", "diff"): ["J1-07", "J1-08"],
    # export (J1-09)
    ("controller", "GET /api/v1/namespaces/{namespace}/jobs/{name}/export"): ["J1-09"],
    ("worker", "GET /api/v1/jobs/{job_id}/export"): ["J1-09"],
    ("cli", "export"): ["J1-09"],
    # commit (J1-10)
    ("controller", "POST /api/v1/namespaces/{namespace}/jobs/{name}/commit"): ["J1-10"],
    ("worker", "POST /api/v1/jobs/{job_id}/commit"): ["J1-10"],
    ("cli", "commit"): ["J1-10"],
    ("crd", "Job.spec.actionRequests"): ["J1-10"],
    # discard (J1-11)
    ("controller", "POST /api/v1/namespaces/{namespace}/jobs/{name}/discard"): ["J1-11"],
    ("worker", "POST /api/v1/jobs/{job_id}/discard"): ["J1-11"],
    ("cli", "discard"): ["J1-11"],
    # review (J1-12)
    ("controller", "POST /api/v1/namespaces/{namespace}/jobs/{name}/review"): ["J1-12"],
    ("worker", "POST /api/v1/jobs/{job_id}/review"): ["J1-12"],
    ("cli", "review"): ["J1-12"],
}

CAPABILITY = {
    ("controller", "POST /api/v1/namespaces/{namespace}/jobs/"): "job.create",
    ("controller", "GET /api/v1/namespaces/{namespace}/jobs/{name}"): "job.status",
    ("worker", "GET /api/v1/jobs/{job_id}"): "job.status",
    ("cli", "status"): "job.status",
    ("crd", "Job.spec.agentRef"): "job.status",
    ("crd", "Job.spec.description"): "job.status",
    ("worker", "GET /api/v1/jobs/{job_id}/result"): "job.result",
    ("cli", "result"): "job.result",
    ("controller", "GET /api/v1/namespaces/{namespace}/jobs/{name}/job-log"): "job.log",
    ("controller", "GET /api/v1/namespaces/{namespace}/jobs/{name}/logs"): "job.log",
    ("worker", "GET /api/v1/jobs/{job_id}/log"): "job.log",
    ("cli", "log"): "job.log",
    ("cli", "tail"): "job.log",
    ("controller", "GET /api/v1/namespaces/{namespace}/jobs/{name}/events"): "job.events",
    ("worker", "GET /api/v1/jobs/{job_id}/events"): "job.events",
    ("controller", "GET /api/v1/namespaces/{namespace}/jobs/{name}/files"): "job.files",
    ("worker", "GET /api/v1/jobs/{job_id}/files"): "job.files",
    ("cli", "files"): "job.files",
    ("controller", "GET /api/v1/namespaces/{namespace}/jobs/{name}/cat"): "job.cat",
    ("worker", "GET /api/v1/jobs/{job_id}/cat"): "job.cat",
    ("cli", "cat"): "job.cat",
    ("controller", "GET /api/v1/namespaces/{namespace}/jobs/{name}/diff"): "job.diff",
    ("worker", "GET /api/v1/jobs/{job_id}/diff"): "job.diff",
    ("cli", "diff"): "job.diff",
    ("controller", "GET /api/v1/namespaces/{namespace}/jobs/{name}/export"): "job.export",
    ("worker", "GET /api/v1/jobs/{job_id}/export"): "job.export",
    ("cli", "export"): "job.export",
    ("controller", "POST /api/v1/namespaces/{namespace}/jobs/{name}/commit"): "job.commit",
    ("worker", "POST /api/v1/jobs/{job_id}/commit"): "job.commit",
    ("cli", "commit"): "job.commit",
    ("crd", "Job.spec.actionRequests"): "job.actions",
    ("controller", "POST /api/v1/namespaces/{namespace}/jobs/{name}/discard"): "job.discard",
    ("worker", "POST /api/v1/jobs/{job_id}/discard"): "job.discard",
    ("cli", "discard"): "job.discard",
    ("controller", "POST /api/v1/namespaces/{namespace}/jobs/{name}/review"): "job.review",
    ("worker", "POST /api/v1/jobs/{job_id}/review"): "job.review",
    ("cli", "review"): "job.review",
}

DEFER_NOTE = "KA-106 phase 2 (journeys J2-J11 / dashboard suite)"
J1_NOTE = {
    "job.status": "status vs Job CRD + worker status; conversation id vs mock invocation log",
    "job.create": "creation via POST; the job reaches the proven status",
    "job.result": "response text and usage vs the scripted scenario",
    "job.log": "log contains the engine-native result line",
    "job.events": "SSE carries one event per written file + Result",
    "job.files": "listing vs pod filesystem truth (kubectl exec ls)",
    "job.cat": "content vs scripted file + pod exec cat",
    "job.diff": "diff text and stat vs scripted file contents",
    "job.export": "tar.gz entries and bytes vs scripted files",
    "job.commit": "commit recorded in CRD status.worker.commit + actions[]",
    "job.actions": "actionRequests appended; status.actions[] recorded",
    "job.discard": "discarded file gone, kept file remains (pod fs truth)",
    "job.review": "review recorded in status.actions[] without error",
}


def build_rows(repo: str) -> list:
    rows = []

    for method, pattern in mc.controller_routes(repo):
        key = (method, pattern)
        surface = "%s %s" % (method, pattern)
        cases = J1.get(("controller", surface))
        if cases:
            cap = CAPABILITY[("controller", surface)]
            rows.append({"kind": "controller", "surface": surface, "capability": cap,
                         "cases": list(cases), "note": J1_NOTE[cap]})
        else:
            rows.append({"kind": "controller", "surface": surface,
                         "capability": "unproven.%s" % pattern.strip("/").split("/")[-1],
                         "status": "deferred", "note": DEFER_NOTE})

    for method, path in mc.worker_routes(repo):
        surface = "%s %s" % (method, path)
        cases = J1.get(("worker", surface))
        if cases:
            cap = CAPABILITY[("worker", surface)]
            rows.append({"kind": "worker", "surface": surface, "capability": cap,
                         "cases": list(cases), "note": J1_NOTE[cap]})
        else:
            rows.append({"kind": "worker", "surface": surface,
                         "capability": "unproven.%s" % path.strip("/").split("/")[-1],
                         "status": "deferred", "note": DEFER_NOTE})

    for kind, fields in mc.crd_spec_fields(repo).items():
        for field in fields:
            surface = "%s.spec.%s" % (kind, field)
            cases = J1.get(("crd", surface))
            if cases:
                cap = CAPABILITY[("crd", surface)]
                rows.append({"kind": "crd", "surface": surface, "capability": cap,
                             "cases": list(cases), "note": J1_NOTE[cap]})
            else:
                rows.append({"kind": "crd", "surface": surface,
                             "capability": "unproven.%s" % field,
                             "status": "deferred", "note": DEFER_NOTE})

    for cmd in mc.cli_commands(repo):
        cases = J1.get(("cli", cmd))
        if cases:
            cap = CAPABILITY[("cli", cmd)]
            rows.append({"kind": "cli", "surface": cmd, "capability": cap,
                         "cases": list(cases), "note": J1_NOTE[cap]})
        else:
            rows.append({"kind": "cli", "surface": cmd,
                         "capability": "unproven.%s" % cmd,
                         "status": "deferred", "note": DEFER_NOTE})

    for page in mc.dashboard_pages(repo):
        rows.append({"kind": "dashboard", "surface": page,
                     "capability": "unproven.dashboard.%s" % page.strip("/").split("/")[-1],
                     "status": "deferred",
                     "note": "KA-106 phase 2 (Playwright dashboard suite runs in-cluster)"})

    return rows


def main(argv=None) -> int:
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--check", action="store_true", help="check the existing matrix, do not rewrite")
    ap.add_argument("--no-deferred", action="store_true", help="release gate: treat deferred rows as holes")
    args = ap.parse_args(argv)

    if not args.check:
        rows = build_rows(ROOT)
        doc = {
            "meta": {
                "version": "1",
                "generated_by": "tests/system/matrix_gen.py",
                "sources": "charts/kubeadp/crds/*.yaml, internal/server/authz.go, "
                           "src/kubeadp-agent/docs/routes.json, "
                           "src/kubeadp-agent/docs/cli-reference.md, ui/src/App.tsx",
                "phase1_journey": "J1 (journeys/j1_job_files.py); all other rows deferred to KA-106 phase 2",
                "mock_fidelity": "unverified (no recorded real-engine samples exist under "
                                 "mocks/samples/ and real engines were not run); mock wire "
                                 "formats are derived from src/kubeadp-agent/src/engine "
                                 "consumption code, which may drift from the real binaries",
            },
            "rows": rows,
        }
        with open(MATRIX_PATH, "w") as f:
            f.write(mc.dump_matrix(doc))
        print("wrote %s (%d rows)" % (MATRIX_PATH, len(rows)))

    # Re-parse from disk: the gate must validate the file, not the memory copy.
    # Case ids are discovered from the journey modules when they exist.
    case_ids = set()
    journeys = os.path.join(HERE, "journeys")
    if os.path.isdir(journeys):
        import importlib.util

        for fn in sorted(os.listdir(journeys)):
            if fn.endswith(".py") and not fn.startswith("_") and not fn.startswith("test"):
                spec = importlib.util.spec_from_file_location("gen_journey_" + fn[:-3],
                                                              os.path.join(journeys, fn))
                mod = importlib.util.module_from_spec(spec)
                spec.loader.exec_module(mod)
                for c in getattr(mod, "CASES", []):
                    case_ids.add(c.case_id)

    if args.no_deferred:
        with open(MATRIX_PATH) as f:
            doc = mc.parse_matrix(f.read())
        for row in doc.get("rows", []):
            if row.get("status") in ("deferred", "unsupported"):
                print("HOLE: %s %s is %s" % (row.get("kind"), row.get("surface"), row["status"]))
        deferred = [r for r in doc.get("rows", []) if r.get("status") in ("deferred", "unsupported")]
        if deferred:
            print("no-deferred gate: %d deferred/unsupported rows -> FAIL" % len(deferred))
            return 1

    holes = mc.check(MATRIX_PATH, ROOT, case_ids)
    if holes:
        for h in holes:
            print("HOLE: " + h)
        print("matrix check: %d holes -> FAIL" % len(holes))
        return 1
    print("matrix check: no holes (%d surfaces)" % sum(1 for _ in open(MATRIX_PATH)))
    return 0


if __name__ == "__main__":
    sys.exit(main())
