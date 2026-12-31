#!/usr/bin/env bash
# Operator stability over the whole run (runs last)

# The controller and the server must not have ended by themselves since the run started
case_operator_stability_01_no_restarts() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  local component ended
  for component in controller server; do
    ended="$(kubectl -n "$STRESS_OPERATOR_NS" get pods -l "app.kubernetes.io/name=kubeadp,app.kubernetes.io/component=${component}" -o json |
      jq --argjson start "$STRESS_START_EPOCH" '[.items[].status.containerStatuses[]?.lastState.terminated.finishedAt // empty | select(fromdateiso8601 >= $start)] | length')" || return 1
    assert_eq "0" "$ended" "Restarts of the ${component} during the run" || return 1
  done
}
