#!/usr/bin/env bash
# Area K: Resilience (scale mock-llm to 0 and back, worker pod kill)

# Scale mock-llm to 0 and back to 1 and verify worker recovers
case_resilience_01_mock_llm_outage_recovery() {
  kctl -n "$STRESS_NS" scale deploy mock-llm --replicas=0 >/dev/null
  kctl -n "$STRESS_NS" scale deploy mock-llm --replicas=1 >/dev/null
  wait_pod_ready "app=mock-llm" 120 || return 1
  wait_agent_ready "stress-worker" 120 || return 1
}
