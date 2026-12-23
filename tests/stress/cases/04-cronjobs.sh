#!/usr/bin/env bash
# Area D: CronJobs (manual trigger, suspend/resume, concurrencyPolicy, maxRetainedJobs, generated names/labels)

_check_cronjob_child() {
  kctl -n "$STRESS_NS" get jobs.kubeadp.io -l 'kubeadp.io/cronjob=stress-cj-trigger' \
    -o jsonpath='{.items[0].metadata.name}' 2>/dev/null | grep -q '^stress-cj-trigger-'
}

# Manual trigger of CronJob creates a Job with expected name prefix and label
case_cronjobs_01_manual_trigger() {
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: CronJob
metadata:
  name: stress-cj-trigger
  namespace: ${STRESS_NS}
spec:
  schedule: "0 0 1 1 *"
  concurrencyPolicy: Forbid
  maxRetainedJobs: 3
  jobTemplate:
    spec:
      agentRef:
        name: stress-worker
      project: stress-worker
      model: mock/mock-model
      description: "cron hello"
EOF
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/cronjobs/stress-cj-trigger/trigger" '{}'
  assert_http_in "200 201 202" "POST cronjob trigger" || return 1
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    poll_until 30 2 "cronjob child job created" _check_cronjob_child || return 1
  fi
}

# Suspend and resume CronJob via REST
case_cronjobs_02_suspend_resume() {
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/cronjobs/stress-cj-trigger/suspend" '{}'
  assert_http_in "200 204" "POST cronjob suspend" || return 1
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/cronjobs/stress-cj-trigger/resume" '{}'
  assert_http_in "200 204" "POST cronjob resume" || return 1
}
