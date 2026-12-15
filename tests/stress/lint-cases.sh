#!/usr/bin/env bash
set -euo pipefail
# Lints all tests/stress/cases/*.sh for:
# - stable case_<area>_<nn>_<slug> id
# - one-line description comment above each case
# - no raw sleep (use wait_until / poll_until)
# - no raw token echo

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

python3 - "${SCRIPT_DIR}/cases" <<'PY'
import glob, os, re, sys

cases_dir = sys.argv[1]
errors = []
seen_ids = set()

for path in sorted(glob.glob(os.path.join(cases_dir, "*.sh"))):
    fname = os.path.basename(path)
    with open(path) as f:
        lines = f.readlines()
    for i, line in enumerate(lines):
        m = re.match(r'^(case_([a-z0-9]+)_[0-9]+_[a-z0-9_]+)\(\)\s*\{', line)
        if m:
            cid, area = m.group(1), m.group(2)
            if cid in seen_ids:
                errors.append(f"{fname}:{i+1}: duplicate case id {cid}")
            seen_ids.add(cid)
            if i == 0 or not lines[i-1].lstrip().startswith("#"):
                errors.append(f"{fname}:{i+1}: missing description comment above {cid}")
        if re.search(r'(^|\s)sleep\s+[0-9]+', line) and not line.lstrip().startswith("#"):
            errors.append(f"{fname}:{i+1}: raw sleep found (use wait_until / poll_until): {line.strip()}")
        if re.search(r'echo\s+.*ROLE_TOKENS', line) and not line.lstrip().startswith("#"):
            errors.append(f"{fname}:{i+1}: raw token echo found: {line.strip()}")

if errors:
    for e in errors:
        print(f"LINT ERROR: {e}", file=sys.stderr)
    sys.exit(1)
print(f"lint-cases: {len(seen_ids)} cases OK")
PY
