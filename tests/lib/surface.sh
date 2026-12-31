#!/usr/bin/env bash
# Structured runtime surface coverage evidence for kubeadp stress tests.
# Helpers call cover_surface <kind> <id> AFTER executing and asserting a real
# product interaction. Evidence is appended to STRESS_SURFACE_LOG (safe across
# subshells) and exported to <report_dir>/surfaces-covered.json by run.sh.

STRESS_SURFACE_LOG="${STRESS_SURFACE_LOG:-}"

surfaces_init() {
  if [[ -z "${STRESS_SURFACE_LOG:-}" ]]; then
    STRESS_SURFACE_LOG="$(mktemp "${TMPDIR:-/tmp}/kubeadp-surfaces.XXXXXX")"
    export STRESS_SURFACE_LOG
  fi
}

# cover_surface <kind> <id>
# Example: cover_surface worker_route "GET /api/v1/info"
cover_surface() {
  local kind="$1" id="$2"
  local cid="${CURRENT_CASE_ID:-${FUNCNAME[2]:-unknown}}"
  [[ -n "${STRESS_SURFACE_LOG:-}" ]] || return 0
  printf '%s\t%s\t%s\n' "$kind" "$id" "$cid" >> "$STRESS_SURFACE_LOG"
}

# assert_condition_live <resource> <name> <ns> <type> <want_status> [want_reason_regex]
# Queries a live k8s object, asserts status.conditions[type==<type>] matches
# want_status (and optional reason regex), and records condition_type evidence.
assert_condition_live() {
  local resource="$1" name="$2" ns="$3" ctype="$4" want_status="$5" want_reason="${6:-}"
  local ns_args=()
  [[ -n "$ns" ]] && ns_args=(-n "$ns")
  local got_status got_reason
  got_status="$(kctl "${ns_args[@]}" get "$resource" "$name" \
    -o "jsonpath={.status.conditions[?(@.type==\"${ctype}\")].status}" 2>/dev/null || true)"
  got_reason="$(kctl "${ns_args[@]}" get "$resource" "$name" \
    -o "jsonpath={.status.conditions[?(@.type==\"${ctype}\")].reason}" 2>/dev/null || true)"
  if [[ "$got_status" != "$want_status" ]]; then
    fail_case "${resource}/${name} condition ${ctype}=${want_status}" "status='${got_status}' reason='${got_reason}'" "assert_condition_live"
    return 1
  fi
  if [[ -n "$want_reason" && ! "$got_reason" =~ $want_reason ]]; then
    fail_case "${resource}/${name} condition ${ctype} reason=~${want_reason}" "reason='${got_reason}'" "assert_condition_live"
    return 1
  fi
  cover_surface condition_type "$ctype"
  return 0
}

# surfaces_export_json <report_dir>
surfaces_export_json() {
  local dir="$1"
  [[ -n "${STRESS_SURFACE_LOG:-}" && -f "$STRESS_SURFACE_LOG" ]] || return 0
  mkdir -p "$dir"
  python3 -B -I - "$STRESS_SURFACE_LOG" "${dir}/surfaces-covered.json" <<'PY'
import json, sys
from collections import defaultdict

log_path, out_path = sys.argv[1], sys.argv[2]
by_kind = defaultdict(lambda: defaultdict(set))
with open(log_path, encoding="utf-8") as f:
    for line in f:
        parts = line.rstrip("\n").split("\t")
        if len(parts) == 3:
            kind, sid, cid = parts
            by_kind[kind][sid].add(cid)

out = {
    kind: {sid: sorted(cids) for sid, cids in sorted(items.items())}
    for kind, items in sorted(by_kind.items())
}
with open(out_path, "w", encoding="utf-8") as f:
    json.dump(out, f, indent=2)
    f.write("\n")
PY
}
