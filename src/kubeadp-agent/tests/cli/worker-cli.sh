#!/usr/bin/env bash
# Lightweight curl + jq helper for the kubeadp-agent black-box test suite.
# Talks directly to the worker daemon HTTP API (/api/v1/...) with the operator
# bearer token (AGENT_RUN_TOKEN / KUBEADP_TOKEN) so the suite keeps verifying
# the worker API after kubeadp-cli became server-only.
set -uo pipefail

REMOTE="${AGENT_RUN_REMOTE:-}"
TOKEN="${AGENT_RUN_TOKEN:-${KUBEADP_TOKEN:-}}"
JSON_MODE=0
YES_MODE=0

# Parse leading global flags.
ARGS=()
while [ $# -gt 0 ]; do
  case "$1" in
    --remote) REMOTE="$2"; shift 2 ;;
    --remote=*) REMOTE="${1#--remote=}"; shift ;;
    --json) JSON_MODE=1; shift ;;
    --yes|-y) YES_MODE=1; shift ;;
    --version|-V) echo "worker-cli (test helper)"; exit 0 ;;
    --help|-h|help)
      echo "usage: worker-cli.sh --remote <URL> [--json] <verb> [args...]"
      exit 0
      ;;
    *) ARGS+=("$1"); shift ;;
  esac
done

[ ${#ARGS[@]} -gt 0 ] || { echo "missing verb" >&2; exit 2; }
VERB="${ARGS[0]}"
REST=("${ARGS[@]:1}")

# Also pick up --json if passed after the verb.
FILTERED=()
for a in "${REST[@]}"; do
  case "$a" in
    --json) JSON_MODE=1 ;;
    --yes|-y) YES_MODE=1 ;;
    *) FILTERED+=("$a") ;;
  esac
done
REST=("${FILTERED[@]}")

[ -n "$REMOTE" ] || { echo "worker-cli: --remote <URL> is required" >&2; exit 2; }
BASE="${REMOTE%/}/api/v1"

urlencode() {
  jq -rn --arg v "$1" '$v|@uri'
}

auth_header=()
if [ -n "$TOKEN" ]; then
  auth_header=(-H "Authorization: Bearer $TOKEN")
fi

# api_call METHOD PATH [JSON_BODY]
api_call() {
  local method="$1" path="$2" body="${3:-}"
  local tmp_body tmp_code code
  tmp_body=$(mktemp)
  if [ -n "$body" ]; then
    code=$(curl -sS -o "$tmp_body" -w '%{http_code}' -X "$method" \
      -H "Content-Type: application/json" "${auth_header[@]}" \
      --data-binary "$body" "${BASE}${path}") || {
      rm -f "$tmp_body"
      echo "worker-cli: request failed: ${method} ${BASE}${path}" >&2
      exit 1
    }
  else
    code=$(curl -sS -o "$tmp_body" -w '%{http_code}' -X "$method" \
      "${auth_header[@]}" "${BASE}${path}") || {
      rm -f "$tmp_body"
      echo "worker-cli: request failed: ${method} ${BASE}${path}" >&2
      exit 1
    }
  fi

  if [ "$code" -ge 400 ]; then
    if [ "${AGENT_RUN_DEBUG:-0}" = "1" ]; then
      echo "kubeadp-cli: HTTP $code ${method} ${BASE}${path}" >&2
    fi
    local msg
    msg=$(jq -r '.error.message // .message // .error // empty' "$tmp_body" 2>/dev/null || true)
    if [ -n "$msg" ]; then
      echo "$msg" >&2
    else
      cat "$tmp_body" >&2
    fi
    rm -f "$tmp_body"
    exit 1
  fi

  # Unwrap CommandOutput envelope when present.
  if jq -e 'has("exit_code") and (has("stdout") or has("data"))' "$tmp_body" >/dev/null 2>&1; then
    local ec
    ec=$(jq -r '.exit_code // 0' "$tmp_body")
    if [ "$JSON_MODE" = "1" ]; then
      if jq -e '.data != null' "$tmp_body" >/dev/null 2>&1; then
        jq '.data' "$tmp_body"
      else
        cat "$tmp_body"
      fi
    else
      jq -r '(.stdout // [])[]' "$tmp_body"
      jq -r '(.stderr // [])[]' "$tmp_body" >&2
    fi
    rm -f "$tmp_body"
    exit "$ec"
  fi

  cat "$tmp_body"
  rm -f "$tmp_body"
  exit 0
}

api_raw() {
  local path="$1"
  local tmp_body code
  tmp_body=$(mktemp)
  code=$(curl -sS -o "$tmp_body" -w '%{http_code}' "${auth_header[@]}" "${BASE}${path}") || {
    rm -f "$tmp_body"
    echo "worker-cli: request failed: GET ${BASE}${path}" >&2
    exit 1
  }
  if [ "$code" -ge 400 ]; then
    if [ "${AGENT_RUN_DEBUG:-0}" = "1" ]; then
      echo "kubeadp-cli: HTTP $code GET ${BASE}${path}" >&2
    fi
    cat "$tmp_body" >&2
    rm -f "$tmp_body"
    exit 1
  fi
  cat "$tmp_body"
  rm -f "$tmp_body"
  exit 0
}

resolve_prompt() {
  local p="$1"
  if [[ "$p" == @* ]]; then
    cat "${p#@}"
  else
    printf '%s' "$p"
  fi
}

case "$VERB" in
  start)
    PROJECT="${REST[0]:-}"
    PROMPT="$(resolve_prompt "${REST[1]:-}")"
    shift_idx=2
    BODY=$(jq -n --arg project "$PROJECT" --arg prompt "$PROMPT" '{project: $project, prompt: $prompt, sandbox: false}')
    while [ "$shift_idx" -lt "${#REST[@]}" ]; do
      flag="${REST[$shift_idx]}"
      case "$flag" in
        --sandbox) BODY=$(jq '.sandbox = true' <<<"$BODY"); shift_idx=$((shift_idx+1)) ;;
        --plan) BODY=$(jq '.plan = true' <<<"$BODY"); shift_idx=$((shift_idx+1)) ;;
        --ref) BODY=$(jq --arg v "${REST[$((shift_idx+1))]}" '.git_ref = $v' <<<"$BODY"); shift_idx=$((shift_idx+2)) ;;
        --model) BODY=$(jq --arg v "${REST[$((shift_idx+1))]}" '.model = $v' <<<"$BODY"); shift_idx=$((shift_idx+2)) ;;
        --effort) BODY=$(jq --arg v "${REST[$((shift_idx+1))]}" '.effort = $v' <<<"$BODY"); shift_idx=$((shift_idx+2)) ;;
        --engine) BODY=$(jq --arg v "${REST[$((shift_idx+1))]}" '.engine = $v' <<<"$BODY"); shift_idx=$((shift_idx+2)) ;;
        --proxy) BODY=$(jq --arg v "${REST[$((shift_idx+1))]}" '.proxy = $v' <<<"$BODY"); shift_idx=$((shift_idx+2)) ;;
        --add-dir) BODY=$(jq --arg v "${REST[$((shift_idx+1))]}" '.add_dirs = ((.add_dirs // []) + [$v])' <<<"$BODY"); shift_idx=$((shift_idx+2)) ;;
        --print-timeout) BODY=$(jq --arg v "${REST[$((shift_idx+1))]}" '.print_timeout = $v' <<<"$BODY"); shift_idx=$((shift_idx+2)) ;;
        --max-runtime) BODY=$(jq --arg v "${REST[$((shift_idx+1))]}" '.max_runtime = $v' <<<"$BODY"); shift_idx=$((shift_idx+2)) ;;
        --hindsight) BODY=$(jq --arg v "${REST[$((shift_idx+1))]}" '.hindsight = $v' <<<"$BODY"); shift_idx=$((shift_idx+2)) ;;
        --hindsight-query) BODY=$(jq --arg v "${REST[$((shift_idx+1))]}" '.hindsight_query = $v' <<<"$BODY"); shift_idx=$((shift_idx+2)) ;;
        --from-worktree) BODY=$(jq --arg v "${REST[$((shift_idx+1))]}" '.from_worktree = $v' <<<"$BODY"); shift_idx=$((shift_idx+2)) ;;
        --from-patch)
          PATCH_CONTENT=$(cat "${REST[$((shift_idx+1))]}")
          BODY=$(jq --arg v "$PATCH_CONTENT" '.from_patch_content = $v' <<<"$BODY")
          shift_idx=$((shift_idx+2))
          ;;
        *) shift_idx=$((shift_idx+1)) ;;
      esac
    done
    api_call POST "/jobs" "$BODY"
    ;;
  status)
    api_call GET "/jobs/$(urlencode "${REST[0]}")"
    ;;
  log)
    ID="$(urlencode "${REST[0]}")"
    api_raw "/jobs/${ID}/log"
    ;;
  tail)
    ID="$(urlencode "${REST[0]}")"
    api_raw "/jobs/${ID}/log"
    ;;
  watch)
    ID="$(urlencode "${REST[0]}")"
    TIMEOUT=""
    i=1
    while [ $i -lt "${#REST[@]}" ]; do
      case "${REST[$i]}" in
        --timeout) TIMEOUT="${REST[$((i+1))]}"; i=$((i+2)) ;;
        *) i=$((i+1)) ;;
      esac
    done
    if [ -n "$TIMEOUT" ]; then
      timeout "$TIMEOUT" curl -sS -N "${auth_header[@]}" "${BASE}/jobs/${ID}/events" || {
        rc=$?; [ "$rc" = "124" ] && exit 3; exit "$rc"
      }
    else
      curl -sS -N "${auth_header[@]}" "${BASE}/jobs/${ID}/events"
    fi
    exit 0
    ;;
  list)
    QS=""
    i=0
    while [ $i -lt "${#REST[@]}" ]; do
      case "${REST[$i]}" in
        --project) QS="${QS:+${QS}&}project=$(urlencode "${REST[$((i+1))]}")"; i=$((i+2)) ;;
        --status) QS="${QS:+${QS}&}status=$(urlencode "${REST[$((i+1))]}")"; i=$((i+2)) ;;
        --limit) QS="${QS:+${QS}&}limit=$(urlencode "${REST[$((i+1))]}")"; i=$((i+2)) ;;
        *) i=$((i+1)) ;;
      esac
    done
    api_call GET "/jobs${QS:+?${QS}}"
    ;;
  diff)
    ID="$(urlencode "${REST[0]}")"
    QS=""
    for a in "${REST[@]:1}"; do
      [ "$a" = "--stat" ] && QS="stat=true"
    done
    api_raw "/jobs/${ID}/diff${QS:+?${QS}}"
    ;;
  result)
    ID="$(urlencode "${REST[0]}")"
    api_call GET "/jobs/${ID}/result"
    ;;
  files)
    ID="$(urlencode "${REST[0]}")"
    QS=""
    i=1
    while [ $i -lt "${#REST[@]}" ]; do
      case "${REST[$i]}" in
        --depth) QS="${QS:+${QS}&}depth=$(urlencode "${REST[$((i+1))]}")"; i=$((i+2)) ;;
        *) QS="${QS:+${QS}&}path=$(urlencode "${REST[$i]}")"; i=$((i+1)) ;;
      esac
    done
    api_call GET "/jobs/${ID}/files${QS:+?${QS}}"
    ;;
  cat)
    ID="$(urlencode "${REST[0]}")"
    P="$(urlencode "${REST[1]}")"
    QS="path=${P}"
    i=2
    while [ $i -lt "${#REST[@]}" ]; do
      case "${REST[$i]}" in
        --lines) QS="${QS}&lines=$(urlencode "${REST[$((i+1))]}")"; i=$((i+2)) ;;
        --max-bytes) QS="${QS}&max_bytes=$(urlencode "${REST[$((i+1))]}")"; i=$((i+2)) ;;
        *) i=$((i+1)) ;;
      esac
    done
    api_raw "/jobs/${ID}/cat?${QS}"
    ;;
  export)
    ID="$(urlencode "${REST[0]}")"
    FMT="" OUT=""
    i=1
    while [ $i -lt "${#REST[@]}" ]; do
      case "${REST[$i]}" in
        --format) FMT="${REST[$((i+1))]}"; i=$((i+2)) ;;
        --out|-o) OUT="${REST[$((i+1))]}"; i=$((i+2)) ;;
        *) i=$((i+1)) ;;
      esac
    done
    QS="${FMT:+format=$(urlencode "$FMT")}"
    if [ -n "$OUT" ]; then
      curl -fsS "${auth_header[@]}" -o "$OUT" "${BASE}/jobs/${ID}/export${QS:+?${QS}}"
      exit $?
    fi
    api_raw "/jobs/${ID}/export${QS:+?${QS}}"
    ;;
  kill)
    api_call POST "/jobs/$(urlencode "${REST[0]}")/kill" '{}'
    ;;
  clean)
    ID="$(urlencode "${REST[0]}")"
    FORCE=false
    for a in "${REST[@]:1}"; do [ "$a" = "--force" ] && FORCE=true; done
    api_call DELETE "/jobs/${ID}/clean${FORCE:+?force=${FORCE}}"
    ;;
  commit)
    ID="$(urlencode "${REST[0]}")"
    BODY='{}'
    i=1
    while [ $i -lt "${#REST[@]}" ]; do
      case "${REST[$i]}" in
        -m|--message) BODY=$(jq --arg v "${REST[$((i+1))]}" '.message = $v' <<<"$BODY"); i=$((i+2)) ;;
        --all) BODY=$(jq '.all = true' <<<"$BODY"); i=$((i+1)) ;;
        *) BODY=$(jq --arg v "${REST[$i]}" '.paths = ((.paths // []) + [$v])' <<<"$BODY"); i=$((i+1)) ;;
      esac
    done
    api_call POST "/jobs/${ID}/commit" "$BODY"
    ;;
  discard)
    ID="$(urlencode "${REST[0]}")"
    PATHS=$(printf '%s\n' "${REST[@]:1}" | jq -R . | jq -s .)
    api_call POST "/jobs/${ID}/discard" "$(jq -n --argjson p "$PATHS" '{paths: $p}')"
    ;;
  retry)
    ID="${REST[0]}"
    BODY=$(jq -n --arg id "$ID" '{job_id: $id}')
    i=1
    while [ $i -lt "${#REST[@]}" ]; do
      case "${REST[$i]}" in
        --prompt)
          P="$(resolve_prompt "${REST[$((i+1))]}")"
          BODY=$(jq --arg v "$P" '.prompt = $v' <<<"$BODY"); i=$((i+2)) ;;
        --hindsight) BODY=$(jq --arg v "${REST[$((i+1))]}" '.hindsight = $v' <<<"$BODY"); i=$((i+2)) ;;
        --hindsight-query) BODY=$(jq --arg v "${REST[$((i+1))]}" '.hindsight_query = $v' <<<"$BODY"); i=$((i+2)) ;;
        *) i=$((i+1)) ;;
      esac
    done
    api_call POST "/jobs/$(urlencode "$ID")/retry" "$BODY"
    ;;
  review)
    ID="$(urlencode "${REST[0]}")"
    api_call POST "/jobs/${ID}/review" '{}'
    ;;
  wait)
    IDS=() ANY=false TIMEOUT=""
    i=0
    while [ $i -lt "${#REST[@]}" ]; do
      case "${REST[$i]}" in
        --any) ANY=true; i=$((i+1)) ;;
        --timeout) TIMEOUT="${REST[$((i+1))]}"; i=$((i+2)) ;;
        *) IDS+=("${REST[$i]}"); i=$((i+1)) ;;
      esac
    done
    IDS_JSON=$(printf '%s\n' "${IDS[@]}" | jq -R . | jq -s .)
    BODY=$(jq -n --argjson ids "$IDS_JSON" --argjson any "$ANY" '{job_ids: $ids, any: $any}')
    [ -n "$TIMEOUT" ] && BODY=$(jq --arg v "$TIMEOUT" '.timeout = $v' <<<"$BODY")
    api_call POST "/jobs/wait" "$BODY"
    ;;
  interrupt)
    api_call POST "/jobs/$(urlencode "${REST[0]}")/interrupt" '{}'
    ;;
  pause)
    ID="$(urlencode "${REST[0]}")"
    PAUSED=true
    i=1
    while [ $i -lt "${#REST[@]}" ]; do
      case "${REST[$i]}" in
        --paused) PAUSED="${REST[$((i+1))]}"; i=$((i+2)) ;;
        --paused=*) PAUSED="${REST[$i]#--paused=}"; i=$((i+1)) ;;
        *) i=$((i+1)) ;;
      esac
    done
    api_call POST "/jobs/${ID}/pause" "$(jq -n --argjson p "$PAUSED" '{paused: $p}')"
    ;;
  message)
    ID="$(urlencode "${REST[0]}")"
    TEXT="$(resolve_prompt "${REST[1]:-}")"
    api_call POST "/jobs/${ID}/message" "$(jq -n --arg t "$TEXT" '{text: $t}')"
    ;;
  fork)
    api_call POST "/jobs/$(urlencode "${REST[0]}")/fork" '{}'
    ;;
  compact)
    api_call POST "/jobs/$(urlencode "${REST[0]}")/compact" '{}'
    ;;
  revert)
    ID="$(urlencode "${REST[0]}")"
    MSG="${REST[1]:-}"
    api_call POST "/jobs/${ID}/revert" "$(jq -n --arg m "$MSG" '{message: $m}')"
    ;;
  todo)
    api_call GET "/jobs/$(urlencode "${REST[0]}")/todo"
    ;;
  info) api_call GET "/info" ;;
  models) api_call GET "/models" ;;
  projects) api_call GET "/projects" ;;
  quota) api_call GET "/quota" ;;
  gc)
    BODY='{}'
    i=0
    while [ $i -lt "${#REST[@]}" ]; do
      case "${REST[$i]}" in
        --dry-run) BODY=$(jq '.dry_run = true' <<<"$BODY"); i=$((i+1)) ;;
        --older-than) BODY=$(jq --arg v "${REST[$((i+1))]}" '.older_than = $v' <<<"$BODY"); i=$((i+2)) ;;
        --project) BODY=$(jq --arg v "${REST[$((i+1))]}" '.project = $v' <<<"$BODY"); i=$((i+2)) ;;
        *) i=$((i+1)) ;;
      esac
    done
    api_call POST "/gc" "$BODY"
    ;;
  repair)
    BODY='{}'
    for a in "${REST[@]}"; do
      if [ "$a" = "--all" ]; then BODY=$(jq '.all = true' <<<"$BODY"); else BODY=$(jq --arg v "$a" '.job_id = $v' <<<"$BODY"); fi
    done
    api_call POST "/jobs/repair" "$BODY"
    ;;
  init)
    api_call POST "/init" '{}'
    ;;
  auth)
    SUB="${REST[0]:-status}"
    case "$SUB" in
      status) api_call GET "/auth/status" ;;
      methods) api_call GET "/auth/methods" ;;
      cancel) api_call POST "/auth/cancel" '{}' ;;
      *) api_call POST "/auth" '{}' ;;
    esac
    ;;
  cancel)
    api_call POST "/auth/cancel" '{}'
    ;;
  remote-control)
    SUB="${REST[0]:-status}"
    case "$SUB" in
      status) api_call GET "/remote-control/status" ;;
      enable) api_call POST "/remote-control/enable" '{}' ;;
      disable) api_call POST "/remote-control/disable" '{}' ;;
      *) echo "unknown remote-control action: $SUB" >&2; exit 2 ;;
    esac
    ;;
  *)
    echo "worker-cli: unknown verb '$VERB'" >&2
    exit 2
    ;;
esac
