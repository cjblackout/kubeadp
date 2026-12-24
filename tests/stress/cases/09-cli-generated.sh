#!/usr/bin/env bash
# Generated kubeadp-cli command matrix
# Regenerate with: python3 tests/stress/gen-cases.py

_cli_bin_available() {
  command -v "${KUBEADP_CLI_BIN:-kubeadp-cli}" >/dev/null 2>&1
}

# CLI kubeadp-cli get agents -n $STRESS_NS
case_cli_011_get_agents() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _cli_bin_available || { fail_case "kubeadp-cli available" "not found (${KUBEADP_CLI_BIN:-kubeadp-cli})" "fetch_cli in run.sh"; return 1; }
  "${KUBEADP_CLI_BIN:-kubeadp-cli}" get agents -n $STRESS_NS >/dev/null || { fail_case "exit 0" "non-zero exit" "kubeadp-cli get agents -n $STRESS_NS"; return 1; }
}

# CLI kubeadp-cli get agents -n $STRESS_NS -o wide
case_cli_012_get_agents_wide() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _cli_bin_available || { fail_case "kubeadp-cli available" "not found (${KUBEADP_CLI_BIN:-kubeadp-cli})" "fetch_cli in run.sh"; return 1; }
  "${KUBEADP_CLI_BIN:-kubeadp-cli}" get agents -n $STRESS_NS -o wide >/dev/null || { fail_case "exit 0" "non-zero exit" "kubeadp-cli get agents -n $STRESS_NS -o wide"; return 1; }
}

# CLI kubeadp-cli get agents -n $STRESS_NS -o json
case_cli_013_get_agents_json() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _cli_bin_available || { fail_case "kubeadp-cli available" "not found (${KUBEADP_CLI_BIN:-kubeadp-cli})" "fetch_cli in run.sh"; return 1; }
  "${KUBEADP_CLI_BIN:-kubeadp-cli}" get agents -n $STRESS_NS -o json >/dev/null || { fail_case "exit 0" "non-zero exit" "kubeadp-cli get agents -n $STRESS_NS -o json"; return 1; }
}

# CLI kubeadp-cli get jobs -n $STRESS_NS
case_cli_014_get_jobs() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _cli_bin_available || { fail_case "kubeadp-cli available" "not found (${KUBEADP_CLI_BIN:-kubeadp-cli})" "fetch_cli in run.sh"; return 1; }
  "${KUBEADP_CLI_BIN:-kubeadp-cli}" get jobs -n $STRESS_NS >/dev/null || { fail_case "exit 0" "non-zero exit" "kubeadp-cli get jobs -n $STRESS_NS"; return 1; }
}

# CLI kubeadp-cli get jobs -n $STRESS_NS -o wide
case_cli_015_get_jobs_wide() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _cli_bin_available || { fail_case "kubeadp-cli available" "not found (${KUBEADP_CLI_BIN:-kubeadp-cli})" "fetch_cli in run.sh"; return 1; }
  "${KUBEADP_CLI_BIN:-kubeadp-cli}" get jobs -n $STRESS_NS -o wide >/dev/null || { fail_case "exit 0" "non-zero exit" "kubeadp-cli get jobs -n $STRESS_NS -o wide"; return 1; }
}

# CLI kubeadp-cli get cronjobs -n $STRESS_NS
case_cli_016_get_cronjobs() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _cli_bin_available || { fail_case "kubeadp-cli available" "not found (${KUBEADP_CLI_BIN:-kubeadp-cli})" "fetch_cli in run.sh"; return 1; }
  "${KUBEADP_CLI_BIN:-kubeadp-cli}" get cronjobs -n $STRESS_NS >/dev/null || { fail_case "exit 0" "non-zero exit" "kubeadp-cli get cronjobs -n $STRESS_NS"; return 1; }
}

# CLI kubeadp-cli get teams -n $STRESS_NS
case_cli_017_get_teams() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _cli_bin_available || { fail_case "kubeadp-cli available" "not found (${KUBEADP_CLI_BIN:-kubeadp-cli})" "fetch_cli in run.sh"; return 1; }
  "${KUBEADP_CLI_BIN:-kubeadp-cli}" get teams -n $STRESS_NS >/dev/null || { fail_case "exit 0" "non-zero exit" "kubeadp-cli get teams -n $STRESS_NS"; return 1; }
}

# CLI kubeadp-cli get sessions -n $STRESS_NS
case_cli_018_get_sessions() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _cli_bin_available || { fail_case "kubeadp-cli available" "not found (${KUBEADP_CLI_BIN:-kubeadp-cli})" "fetch_cli in run.sh"; return 1; }
  "${KUBEADP_CLI_BIN:-kubeadp-cli}" get sessions -n $STRESS_NS >/dev/null || { fail_case "exit 0" "non-zero exit" "kubeadp-cli get sessions -n $STRESS_NS"; return 1; }
}

# CLI kubeadp-cli get agenttemplates -n $STRESS_NS
case_cli_019_get_templates() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _cli_bin_available || { fail_case "kubeadp-cli available" "not found (${KUBEADP_CLI_BIN:-kubeadp-cli})" "fetch_cli in run.sh"; return 1; }
  "${KUBEADP_CLI_BIN:-kubeadp-cli}" get agenttemplates -n $STRESS_NS >/dev/null || { fail_case "exit 0" "non-zero exit" "kubeadp-cli get agenttemplates -n $STRESS_NS"; return 1; }
}

# CLI kubeadp-cli get registries -n $STRESS_NS
case_cli_020_get_registries() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _cli_bin_available || { fail_case "kubeadp-cli available" "not found (${KUBEADP_CLI_BIN:-kubeadp-cli})" "fetch_cli in run.sh"; return 1; }
  "${KUBEADP_CLI_BIN:-kubeadp-cli}" get registries -n $STRESS_NS >/dev/null || { fail_case "exit 0" "non-zero exit" "kubeadp-cli get registries -n $STRESS_NS"; return 1; }
}

# CLI kubeadp-cli get projects -n $STRESS_NS
case_cli_021_get_projects() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _cli_bin_available || { fail_case "kubeadp-cli available" "not found (${KUBEADP_CLI_BIN:-kubeadp-cli})" "fetch_cli in run.sh"; return 1; }
  "${KUBEADP_CLI_BIN:-kubeadp-cli}" get projects -n $STRESS_NS >/dev/null || { fail_case "exit 0" "non-zero exit" "kubeadp-cli get projects -n $STRESS_NS"; return 1; }
}

# CLI kubeadp-cli version
case_cli_022_version() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _cli_bin_available || { fail_case "kubeadp-cli available" "not found (${KUBEADP_CLI_BIN:-kubeadp-cli})" "fetch_cli in run.sh"; return 1; }
  "${KUBEADP_CLI_BIN:-kubeadp-cli}" version >/dev/null || { fail_case "exit 0" "non-zero exit" "kubeadp-cli version"; return 1; }
}

# CLI kubeadp-cli --help
case_cli_023_help() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  _cli_bin_available || { fail_case "kubeadp-cli available" "not found (${KUBEADP_CLI_BIN:-kubeadp-cli})" "fetch_cli in run.sh"; return 1; }
  "${KUBEADP_CLI_BIN:-kubeadp-cli}" --help >/dev/null || { fail_case "exit 0" "non-zero exit" "kubeadp-cli --help"; return 1; }
}

