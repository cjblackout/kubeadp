#!/usr/bin/env bash
# Generated kubeoc CLI command matrix

# CLI kubeoc get agents -n $STRESS_NS
case_cli_011_get_agents() {
  if [[ "$STRESS_DRY_RUN" == "1" ]] || ! command -v "${KUBEOC_BIN:-kubeoc}" >/dev/null 2>&1; then return 0; fi
  "${KUBEOC_BIN:-kubeoc}" get agents -n $STRESS_NS >/dev/null
}

# CLI kubeoc get agents -n $STRESS_NS -o wide
case_cli_012_get_agents_wide() {
  if [[ "$STRESS_DRY_RUN" == "1" ]] || ! command -v "${KUBEOC_BIN:-kubeoc}" >/dev/null 2>&1; then return 0; fi
  "${KUBEOC_BIN:-kubeoc}" get agents -n $STRESS_NS -o wide >/dev/null
}

# CLI kubeoc get agents -n $STRESS_NS -o json
case_cli_013_get_agents_json() {
  if [[ "$STRESS_DRY_RUN" == "1" ]] || ! command -v "${KUBEOC_BIN:-kubeoc}" >/dev/null 2>&1; then return 0; fi
  "${KUBEOC_BIN:-kubeoc}" get agents -n $STRESS_NS -o json >/dev/null
}

# CLI kubeoc get jobs -n $STRESS_NS
case_cli_014_get_jobs() {
  if [[ "$STRESS_DRY_RUN" == "1" ]] || ! command -v "${KUBEOC_BIN:-kubeoc}" >/dev/null 2>&1; then return 0; fi
  "${KUBEOC_BIN:-kubeoc}" get jobs -n $STRESS_NS >/dev/null
}

# CLI kubeoc get jobs -n $STRESS_NS -o wide
case_cli_015_get_jobs_wide() {
  if [[ "$STRESS_DRY_RUN" == "1" ]] || ! command -v "${KUBEOC_BIN:-kubeoc}" >/dev/null 2>&1; then return 0; fi
  "${KUBEOC_BIN:-kubeoc}" get jobs -n $STRESS_NS -o wide >/dev/null
}

# CLI kubeoc get cronjobs -n $STRESS_NS
case_cli_016_get_cronjobs() {
  if [[ "$STRESS_DRY_RUN" == "1" ]] || ! command -v "${KUBEOC_BIN:-kubeoc}" >/dev/null 2>&1; then return 0; fi
  "${KUBEOC_BIN:-kubeoc}" get cronjobs -n $STRESS_NS >/dev/null
}

# CLI kubeoc get teams -n $STRESS_NS
case_cli_017_get_teams() {
  if [[ "$STRESS_DRY_RUN" == "1" ]] || ! command -v "${KUBEOC_BIN:-kubeoc}" >/dev/null 2>&1; then return 0; fi
  "${KUBEOC_BIN:-kubeoc}" get teams -n $STRESS_NS >/dev/null
}

# CLI kubeoc get sessions -n $STRESS_NS
case_cli_018_get_sessions() {
  if [[ "$STRESS_DRY_RUN" == "1" ]] || ! command -v "${KUBEOC_BIN:-kubeoc}" >/dev/null 2>&1; then return 0; fi
  "${KUBEOC_BIN:-kubeoc}" get sessions -n $STRESS_NS >/dev/null
}

# CLI kubeoc get agenttemplates -n $STRESS_NS
case_cli_019_get_templates() {
  if [[ "$STRESS_DRY_RUN" == "1" ]] || ! command -v "${KUBEOC_BIN:-kubeoc}" >/dev/null 2>&1; then return 0; fi
  "${KUBEOC_BIN:-kubeoc}" get agenttemplates -n $STRESS_NS >/dev/null
}

# CLI kubeoc get registries -n $STRESS_NS
case_cli_020_get_registries() {
  if [[ "$STRESS_DRY_RUN" == "1" ]] || ! command -v "${KUBEOC_BIN:-kubeoc}" >/dev/null 2>&1; then return 0; fi
  "${KUBEOC_BIN:-kubeoc}" get registries -n $STRESS_NS >/dev/null
}

# CLI kubeoc get projects -n $STRESS_NS
case_cli_021_get_projects() {
  if [[ "$STRESS_DRY_RUN" == "1" ]] || ! command -v "${KUBEOC_BIN:-kubeoc}" >/dev/null 2>&1; then return 0; fi
  "${KUBEOC_BIN:-kubeoc}" get projects -n $STRESS_NS >/dev/null
}

# CLI kubeoc version
case_cli_022_version() {
  if [[ "$STRESS_DRY_RUN" == "1" ]] || ! command -v "${KUBEOC_BIN:-kubeoc}" >/dev/null 2>&1; then return 0; fi
  "${KUBEOC_BIN:-kubeoc}" version >/dev/null
}

# CLI kubeoc --help
case_cli_023_help() {
  if [[ "$STRESS_DRY_RUN" == "1" ]] || ! command -v "${KUBEOC_BIN:-kubeoc}" >/dev/null 2>&1; then return 0; fi
  "${KUBEOC_BIN:-kubeoc}" --help >/dev/null
}

