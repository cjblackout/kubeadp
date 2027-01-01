#!/usr/bin/env python3
"""Verify that Go, Rust, and Rest areas partition git ls-files (excluding vendor/)."""
import subprocess
import sys

GO_PREFIXES = ("api/", "cmd/", "internal/", "hack/", "deploy/", "charts/")
GO_FILES = {"go.mod", "Makefile"}
RUST_PREFIXES = ("src/", "docker/")
REST_PREFIXES = ("ui/", "tests/", "e2e/", "website/", "docs/", "agents/", "ci/", ".github/")

def classify(path: str) -> str:
    if path.startswith("vendor/"):
        return "vendor"
    if path in GO_FILES or path.startswith(GO_PREFIXES):
        return "go"
    if path.startswith(RUST_PREFIXES):
        return "rust"
    if path.startswith(REST_PREFIXES) or "/" not in path:
        return "rest"
    return "unassigned"

def main() -> int:
    out = subprocess.check_output(["git", "ls-files"], text=True)
    files = [line for line in out.splitlines() if line]
    counts = {"vendor": 0, "go": 0, "rust": 0, "rest": 0, "unassigned": 0}
    overlaps = []
    unassigned = []
    for f in files:
        # Check exact membership rules independently to prove zero overlap
        hits = []
        if f.startswith("vendor/"):
            hits.append("vendor")
        if f in GO_FILES or f.startswith(GO_PREFIXES):
            hits.append("go")
        if f.startswith(RUST_PREFIXES):
            hits.append("rust")
        if f.startswith(REST_PREFIXES) or ("/" not in f and f not in GO_FILES):
            hits.append("rest")
        if len(hits) == 0:
            counts["unassigned"] += 1
            unassigned.append(f)
        elif len(hits) > 1:
            overlaps.append((f, hits))
        else:
            counts[hits[0]] += 1

    print(f"Total tracked files: {len(files)}")
    for k, v in counts.items():
        print(f"  {k}: {v}")
    if unassigned:
        print("UNASSIGNED:", file=sys.stderr)
        for f in unassigned:
            print(f"  {f}", file=sys.stderr)
    if overlaps:
        print("OVERLAPS:", file=sys.stderr)
        for f, hits in overlaps:
            print(f"  {f}: {hits}", file=sys.stderr)
    if unassigned or overlaps:
        return 1
    print("OK: every non-vendor tracked file belongs to exactly one area.")
    return 0

if __name__ == "__main__":
    raise SystemExit(main())
