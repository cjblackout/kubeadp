#!/usr/bin/env bash
# Area K: Resilience (scale mock-llm to 0 and back, worker pod kill)

# Scale mock-llm to 0 and back to 1 and verify worker recovers
case_resilience_01_mock_llm_outage_recovery() {
  cleanup_init
  trap cleanup_run RETURN
  cleanup_register "kctl -n '${STRESS_NS}' scale deploy mock-llm --replicas=1 >/dev/null 2>&1 || true"
  kctl -n "$STRESS_NS" scale deploy mock-llm --replicas=0 >/dev/null
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    kctl -n "$STRESS_NS" wait --for=delete pod -l app=mock-llm --timeout=60s >/dev/null 2>&1 || true
  fi
  kctl -n "$STRESS_NS" scale deploy mock-llm --replicas=1 >/dev/null
  wait_pod_ready "app=mock-llm" 120 || return 1
  wait_agent_ready "stress-worker" 120 || return 1
}
