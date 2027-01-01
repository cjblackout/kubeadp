#!/usr/bin/env python3
"""Compare the public surface of the tree with the saved state in consolidation/baseline.

    python3 consolidation/check.py          report what is missing (exit 1) or new
    python3 consolidation/check.py --save   write the saved state (orchestrator only)
"""
import json
import pathlib
import shutil
import subprocess
import sys

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parent
BASE = HERE / "baseline"
AREAS = {"go": "extract_contracts.py", "rust": "extract.py", "rest": "extract.py"}
# Where something is defined may change, what exists may not.
SKIP_KEYS = {"file", "files", "line", "lines", "path_in_repo", "source", "source_file", "location", "component", "used_by", "callers", "handler"}
SKIP_FILES = {"crds_diff.txt"}


def leaves(value, prefix=""):
    if isinstance(value, dict):
        for key, child in value.items():
            if key not in SKIP_KEYS:
                yield from leaves(child, f"{prefix}/{key}")
    elif isinstance(value, list):
        for child in value:
            if isinstance(child, (dict, list)):
                yield f"{prefix}[]{json.dumps(strip(child), sort_keys=True)}"
            else:
                yield f"{prefix}[]{child}"
    else:
        yield f"{prefix}={value}"


def strip(value):
    if isinstance(value, dict):
        return {k: strip(v) for k, v in value.items() if k not in SKIP_KEYS}
    if isinstance(value, list):
        return [strip(v) for v in value]
    return value


def items(path):
    text = path.read_text()
    return set(leaves(json.loads(text))) if path.suffix == ".json" else set(text.splitlines())


def main():
    save = "--save" in sys.argv
    missing = 0
    for area, script in AREAS.items():
        out = HERE / area / "contracts"
        subprocess.run([sys.executable, str(out / script)], cwd=ROOT, check=True, stdout=subprocess.DEVNULL)
        for new in sorted(p for p in out.iterdir() if p.suffix in (".json", ".txt") and p.name not in SKIP_FILES):
            old = BASE / area / new.name
            if save:
                old.parent.mkdir(parents=True, exist_ok=True)
                shutil.copy(new, old)
                continue
            before, after = items(old), items(new)
            for line in sorted(before - after):
                print(f"MISSING {area}/{new.name}: {line[:300]}")
                missing += 1
            if after - before:
                print(f"new {area}/{new.name}: {len(after - before)}")
    print("saved" if save else f"{missing} missing")
    return 1 if missing else 0


if __name__ == "__main__":
    sys.exit(main())
