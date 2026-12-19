#!/usr/bin/env bash
# Generated kubeadp-cli command matrix

# CLI kubeadp-cli get agents -n $STRESS_NS
case_cli_011_get_agents() {
  if [[ "$STRESS_DRY_RUN" == "1" ]] || ! command -v "${KUBEADP_CLI_BIN:-kubeadp-cli}" >/dev/null 2>&1; then return 0; fi
  "${KUBEADP_CLI_BIN:-kubeadp-cli}" get agents -n $STRESS_NS >/dev/null
}

# CLI kubeadp-cli get agents -n $STRESS_NS -o wide
case_cli_012_get_agents_wide() {
  if [[ "$STRESS_DRY_RUN" == "1" ]] || ! command -v "${KUBEADP_CLI_BIN:-kubeadp-cli}" >/dev/null 2>&1; then return 0; fi
  "${KUBEADP_CLI_BIN:-kubeadp-cli}" get agents -n $STRESS_NS -o wide >/dev/null
}

# CLI kubeadp-cli get agents -n $STRESS_NS -o json
case_cli_013_get_agents_json() {
  if [[ "$STRESS_DRY_RUN" == "1" ]] || ! command -v "${KUBEADP_CLI_BIN:-kubeadp-cli}" >/dev/null 2>&1; then return 0; fi
  "${KUBEADP_CLI_BIN:-kubeadp-cli}" get agents -n $STRESS_NS -o json >/dev/null
}

# CLI kubeadp-cli get jobs -n $STRESS_NS
case_cli_014_get_jobs() {
  if [[ "$STRESS_DRY_RUN" == "1" ]] || ! command -v "${KUBEADP_CLI_BIN:-kubeadp-cli}" >/dev/null 2>&1; then return 0; fi
  "${KUBEADP_CLI_BIN:-kubeadp-cli}" get jobs -n $STRESS_NS >/dev/null
}

# CLI kubeadp-cli get jobs -n $STRESS_NS -o wide
case_cli_015_get_jobs_wide() {
  if [[ "$STRESS_DRY_RUN" == "1" ]] || ! command -v "${KUBEADP_CLI_BIN:-kubeadp-cli}" >/dev/null 2>&1; then return 0; fi
  "${KUBEADP_CLI_BIN:-kubeadp-cli}" get jobs -n $STRESS_NS -o wide >/dev/null
}

# CLI kubeadp-cli get cronjobs -n $STRESS_NS
case_cli_016_get_cronjobs() {
  if [[ "$STRESS_DRY_RUN" == "1" ]] || ! command -v "${KUBEADP_CLI_BIN:-kubeadp-cli}" >/dev/null 2>&1; then return 0; fi
  "${KUBEADP_CLI_BIN:-kubeadp-cli}" get cronjobs -n $STRESS_NS >/dev/null
}

# CLI kubeadp-cli get teams -n $STRESS_NS
case_cli_017_get_teams() {
  if [[ "$STRESS_DRY_RUN" == "1" ]] || ! command -v "${KUBEADP_CLI_BIN:-kubeadp-cli}" >/dev/null 2>&1; then return 0; fi
  "${KUBEADP_CLI_BIN:-kubeadp-cli}" get teams -n $STRESS_NS >/dev/null
}

# CLI kubeadp-cli get sessions -n $STRESS_NS
case_cli_018_get_sessions() {
  if [[ "$STRESS_DRY_RUN" == "1" ]] || ! command -v "${KUBEADP_CLI_BIN:-kubeadp-cli}" >/dev/null 2>&1; then return 0; fi
  "${KUBEADP_CLI_BIN:-kubeadp-cli}" get sessions -n $STRESS_NS >/dev/null
}

# CLI kubeadp-cli get agenttemplates -n $STRESS_NS
case_cli_019_get_templates() {
  if [[ "$STRESS_DRY_RUN" == "1" ]] || ! command -v "${KUBEADP_CLI_BIN:-kubeadp-cli}" >/dev/null 2>&1; then return 0; fi
  "${KUBEADP_CLI_BIN:-kubeadp-cli}" get agenttemplates -n $STRESS_NS >/dev/null
}

# CLI kubeadp-cli get registries -n $STRESS_NS
case_cli_020_get_registries() {
  if [[ "$STRESS_DRY_RUN" == "1" ]] || ! command -v "${KUBEADP_CLI_BIN:-kubeadp-cli}" >/dev/null 2>&1; then return 0; fi
  "${KUBEADP_CLI_BIN:-kubeadp-cli}" get registries -n $STRESS_NS >/dev/null
}

# CLI kubeadp-cli get projects -n $STRESS_NS
case_cli_021_get_projects() {
  if [[ "$STRESS_DRY_RUN" == "1" ]] || ! command -v "${KUBEADP_CLI_BIN:-kubeadp-cli}" >/dev/null 2>&1; then return 0; fi
  "${KUBEADP_CLI_BIN:-kubeadp-cli}" get projects -n $STRESS_NS >/dev/null
}

# CLI kubeadp-cli version
case_cli_022_version() {
  if [[ "$STRESS_DRY_RUN" == "1" ]] || ! command -v "${KUBEADP_CLI_BIN:-kubeadp-cli}" >/dev/null 2>&1; then return 0; fi
  "${KUBEADP_CLI_BIN:-kubeadp-cli}" version >/dev/null
}

# CLI kubeadp-cli --help
case_cli_023_help() {
  if [[ "$STRESS_DRY_RUN" == "1" ]] || ! command -v "${KUBEADP_CLI_BIN:-kubeadp-cli}" >/dev/null 2>&1; then return 0; fi
  "${KUBEADP_CLI_BIN:-kubeadp-cli}" --help >/dev/null
}

