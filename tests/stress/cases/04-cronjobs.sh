#!/usr/bin/env bash
# Area D: CronJobs (manual trigger, suspend/resume, concurrencyPolicy, maxRetainedJobs, generated names/labels)

_cj_child_count() {
  kctl -n "$STRESS_NS" get jobs.kubeadp.io -l "kubeadp.io/cronjob=$1" --no-headers 2>/dev/null | wc -l
}

_cj_child_name() {
  kctl -n "$STRESS_NS" get jobs.kubeadp.io -l "kubeadp.io/cronjob=$1" \
    -o jsonpath='{.items[0].metadata.name}' 2>/dev/null
}

_cj_child_phase() {
  kctl -n "$STRESS_NS" get jobs.kubeadp.io "$1" -o jsonpath='{.status.phase}' 2>/dev/null
}

_cj_child_exists() {
  kctl -n "$STRESS_NS" get jobs.kubeadp.io "$1" >/dev/null 2>&1
}

_cj_trigger() {
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/cronjobs/$1/trigger" '{}'
}

_cj_apply() { # name concurrencyPolicy extra-spec
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: CronJob
metadata:
  name: $1
  namespace: ${STRESS_NS}
spec:
  schedule: "0 0 1 1 *"
  concurrencyPolicy: $2
  jobTemplate:
    spec:
      agentRef:
        name: stress-worker
      project: stress-worker
      model: mock/mock-model
      timeout: "20s"
      description: "SLOW $1"${3:-}
EOF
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
    local child
    child="$(_cj_child_name stress-cj-trigger)"
    assert_ne "" "$child" "cronjob child job created" || return 1
    assert_contains "$child" "stress-cj-trigger-" "the child carries the CronJob name" || return 1
    kctl -n "$STRESS_NS" get jobs.kubeadp.io "$child" -o jsonpath='{.metadata.labels.kubeadp\.io/cronjob}' | grep -q '^stress-cj-trigger$' \
      || { fail_case "child labelled with the cronjob" "label missing" "kubectl -n $STRESS_NS get jobs.kubeadp.io $child -o jsonpath='{.metadata.labels}'"; return 1; }
  fi
}

# A suspended CronJob creates no Job (trigger is refused), resume allows it again
case_cronjobs_02_suspend_resume() {
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/cronjobs/stress-cj-trigger/suspend" '{}'
  assert_http_in "200 204" "POST cronjob suspend" || return 1
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    local before after
    # The Job of the earlier trigger would block the trigger after the resume (Forbid).
    after="$(_cj_child_name stress-cj-trigger)"
    [[ -z "$after" ]] || wait_job_phase "$after" Completed 120 || return 1
    before="$(_cj_child_count stress-cj-trigger)"
    _cj_trigger stress-cj-trigger
    assert_http_status 409 "trigger while suspended is refused" || return 1
    assert_contains "$REST_BODY" "suspended" "the refusal names the suspended CronJob" || return 1
    sleep 5
    after="$(_cj_child_count stress-cj-trigger)"
    assert_eq "$before" "$after" "a suspended CronJob creates no Job" || return 1

    rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/cronjobs/stress-cj-trigger/resume" '{}'
    assert_http_in "200 204" "POST cronjob resume" || return 1
    _cj_trigger stress-cj-trigger
    assert_http_status 200 "trigger after resume" || return 1
    _child_grew() {
      (( $(_cj_child_count stress-cj-trigger) > before ))
    }
    poll_until 30 2 "a resumed CronJob creates a Job" _child_grew || return 1
  fi
}

# concurrencyPolicy Allow: a trigger while a Job runs still creates another Job
case_cronjobs_03_concurrency_allow() {
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s cronjobs.kubeadp.io stress-cj-conc-allow "$STRESS_NS"
  _cj_apply stress-cj-conc-allow Allow
  _cj_trigger stress-cj-conc-allow
  assert_http_status 200 "first trigger" || return 1
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local child
  child="$(_cj_child_name stress-cj-conc-allow)"
  assert_ne "" "$child" "first child created" || return 1
  wait_job_phase "$child" Running 90 || return 1
  _cj_trigger stress-cj-conc-allow
  assert_http_status 200 "trigger while a Job runs (Allow)" || return 1
  _two_children() {
    (( $(_cj_child_count stress-cj-conc-allow) == 2 ))
  }
  poll_until 30 2 "the second Job is created (Allow)" _two_children || {
    fail_case "2 children with Allow" "$(_cj_child_count stress-cj-conc-allow) children" \
      "kubectl -n $STRESS_NS get jobs.kubeadp.io -l kubeadp.io/cronjob=stress-cj-conc-allow"
    return 1
  }
}

# concurrencyPolicy Forbid: a trigger while a Job runs is refused (409) and
# creates no Job; after the Job finishes the trigger works again.
case_cronjobs_04_concurrency_forbid() {
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s cronjobs.kubeadp.io stress-cj-conc-forbid "$STRESS_NS"
  _cj_apply stress-cj-conc-forbid Forbid
  _cj_trigger stress-cj-conc-forbid
  assert_http_status 200 "first trigger" || return 1
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local child
  child="$(_cj_child_name stress-cj-conc-forbid)"
  assert_ne "" "$child" "first child created" || return 1
  wait_job_phase "$child" Running 90 || return 1
  _cj_trigger stress-cj-conc-forbid
  assert_http_status 409 "trigger while a Job runs is refused (Forbid)" || return 1
  assert_contains "$REST_BODY" "Forbid" "the refusal names the concurrency policy" || return 1
  assert_eq "1" "$(_cj_child_count stress-cj-conc-forbid)" "no second Job is created (Forbid)" || return 1
  wait_job_phase "$child" Completed 60 || return 1
  _cj_trigger stress-cj-conc-forbid
  assert_http_status 200 "trigger after the Job finished" || return 1
  _two_children_now() {
    (( $(_cj_child_count stress-cj-conc-forbid) == 2 ))
  }
  poll_until 30 2 "the second Job is created after the first finished" _two_children_now || return 1
}

# concurrencyPolicy Replace: a trigger while a Job runs stops the active Job
# and creates a new one.
case_cronjobs_05_concurrency_replace() {
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s cronjobs.kubeadp.io stress-cj-conc-replace "$STRESS_NS"
  _cj_apply stress-cj-conc-replace Replace
  _cj_trigger stress-cj-conc-replace
  assert_http_status 200 "first trigger" || return 1
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local first
  first="$(_cj_child_name stress-cj-conc-replace)"
  assert_ne "" "$first" "first child created" || return 1
  wait_job_phase "$first" Running 90 || return 1
  _cj_trigger stress-cj-conc-replace
  assert_http_status 200 "trigger while a Job runs (Replace)" || return 1
  _replaced() {
    (( $(_cj_child_count stress-cj-conc-replace) == 2 )) \
      && [[ "$(_cj_child_phase "$first")" == "Completed" || "$(_cj_child_phase "$first")" == "Failed" ]]
  }
  poll_until 60 2 "the active Job is stopped and replaced" _replaced || {
    fail_case "Replace stops the active Job and creates a new one" \
      "count=$(_cj_child_count stress-cj-conc-replace) first=$(_cj_child_phase "$first")" \
      "kubectl -n $STRESS_NS get jobs.kubeadp.io -l kubeadp.io/cronjob=stress-cj-conc-replace"
    return 1
  }
}

# maxRetainedJobs blocks new Jobs once the retained count is reached
case_cronjobs_06_max_retained_jobs() {
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s cronjobs.kubeadp.io stress-cj-retained "$STRESS_NS"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: CronJob
metadata:
  name: stress-cj-retained
  namespace: ${STRESS_NS}
spec:
  schedule: "0 0 1 1 *"
  concurrencyPolicy: Allow
  maxRetainedJobs: 2
  jobTemplate:
    spec:
      agentRef:
        name: stress-worker
      project: stress-worker
      model: mock/mock-model
      description: "cron hello retained"
EOF
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local n
  for i in 1 2; do
    _cj_trigger stress-cj-retained
    assert_http_status 200 "trigger $i under the retained limit" || return 1
    n="$(_cj_child_name stress-cj-retained)"
    assert_ne "" "$n" "child $i created" || return 1
    wait_job_phase "$n" Completed 60 || return 1
  done
  _cj_trigger stress-cj-retained
  assert_http_status 409 "trigger at the retained limit is refused" || return 1
  assert_contains "$REST_BODY" "retained" "the refusal names the retained limit" || return 1
  assert_eq "2" "$(_cj_child_count stress-cj-retained)" "no third Job is created" || return 1
}

# The cron schedule must be a 5-field expression the parser accepts:
# descriptors (@daily) and out-of-range fields are refused with 400
case_cronjobs_03_schedule_validation() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local name="stress-cj-badschedule-$$" base="/api/v1/namespaces/${STRESS_NS}/cronjobs"
  cleanup_init
  trap cleanup_run RETURN
  cleanup_register "rest_call admin DELETE '${base}/${name}' >/dev/null 2>&1 || true"
  rest_call admin POST "$base" "{\"name\":\"${name}\",\"schedule\":\"@daily\"}"
  assert_http_status "400" "a @daily descriptor is refused" || return 1
  rest_call admin POST "$base" "{\"name\":\"${name}\",\"schedule\":\"61 * * * *\"}"
  assert_http_status "400" "an out-of-range minute is refused" || return 1
  rest_call admin POST "$base" "{\"name\":\"${name}\",\"schedule\":\"0 9 * *\"}"
  assert_http_status "400" "a 4-field schedule is refused" || return 1
}
