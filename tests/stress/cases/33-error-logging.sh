#!/usr/bin/env bash
# Area: error logging policy (R1-R9). Every controller failure line is one
# JSON object with the cause, the object it is about and the consequence, and
# the same reason shows on the object condition.

# _errlog_line prints the newest controller log line matching a message and
# object name; controller log lines are one JSON object each.
_errlog_line() { # msg objectName
  kctl -n "$STRESS_OPERATOR_NS" logs deploy/"$STRESS_CONTROLLER_DEPLOY" --since=8m 2>/dev/null \
    | jq -c --arg m "$1" --arg n "$2" 'select(.msg == $m and .objectName == $n)' 2>/dev/null \
    | tail -1
}

# An invalid cron schedule is refused with one error line (cause, object,
# gave-up, hint) and the same reason on the CronJob condition.
case_errorlogging_01_invalid_cron_schedule() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s cronjobs.kubeadp.io stress-log-cron "$STRESS_NS"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: CronJob
metadata:
  name: stress-log-cron
  namespace: ${STRESS_NS}
spec:
  schedule: "not-a-cron"
  jobTemplate:
    spec:
      agentRef:
        name: stress-worker
      project: stress-worker
      model: mock/mock-model
      description: "error logging: invalid schedule"
EOF
  _cron_condition() {
    kctl -n "$STRESS_NS" get cronjobs.kubeadp.io stress-log-cron -o jsonpath='{.status.conditions[?(@.reason=="InvalidSchedule")].status}' 2>/dev/null || true
  }
  poll_until 60 2 "the CronJob reports the InvalidSchedule condition" _cron_condition || return 1
  local line
  line="$(_errlog_line "parse the cron schedule" "stress-log-cron")"
  assert_contains "$line" '"level":"error"' "the schedule failure is one error line" || return 1
  assert_jq "$line" ".objectKind == \"CronJob\" and .namespace == \"${STRESS_NS}\" and .objectName == \"stress-log-cron\"" "the error line names the CronJob" || return 1
  assert_jq "$line" '.action == "gave-up" and (.hint | length > 0)' "the error line carries the consequence and the fix" || return 1
  assert_jq "$line" '.error | contains("not-a-cron")' "the error line carries the cause" || return 1
  local cond_msg
  cond_msg="$(kctl -n "$STRESS_NS" get cronjobs.kubeadp.io stress-log-cron -o jsonpath='{.status.conditions[?(@.reason=="InvalidSchedule")].message}' 2>/dev/null || true)"
  assert_contains "$cond_msg" "not-a-cron" "the condition carries the same cause as the log line" || return 1
}

# A worker that is down is reported as one warn line with cause, object,
# target and the retry consequence, and the Agent condition shows it too.
case_errorlogging_02_worker_down_logs_cause() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  cleanup_init
  trap cleanup_run RETURN
  require_agent_ready "stress-worker" || return 1
  local deploy
  deploy="$(kctl -n "$STRESS_NS" get deploy -l kubeadp.io/agent=stress-worker -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true)"
  assert_ne "" "$deploy" "the agent deployment exists" || return 1
  cleanup_register "kctl -n '${STRESS_NS}' scale deploy ${deploy} --replicas=1 >/dev/null 2>&1 || true"
  kctl -n "$STRESS_NS" scale deploy "$deploy" --replicas=0 >/dev/null

  _worker_unreachable() {
    kctl -n "$STRESS_NS" get agents.kubeadp.io stress-worker -o json 2>/dev/null \
      | jq -e '.status.conditions[]? | select(.type == "WorkerReachable") | select(.status == "False")' >/dev/null 2>&1
  }
  poll_until 180 3 "the Agent reports WorkerReachable False" _worker_unreachable || return 1

  local line
  line="$(_errlog_line "read the worker info" "stress-worker")"
  assert_contains "$line" '"level":"warn"' "the worker failure is one warn line" || return 1
  assert_jq "$line" ".objectKind == \"Agent\" and .objectName == \"stress-worker\" and .namespace == \"${STRESS_NS}\"" "the warn line names the Agent" || return 1
  assert_jq "$line" '.action == "retry" and .target != null and .targetStatus == 0' "the warn line carries the target and the retry consequence" || return 1
  assert_jq "$line" '.error | length > 0' "the warn line carries the cause" || return 1

  kctl -n "$STRESS_NS" scale deploy "$deploy" --replicas=1 >/dev/null
  wait_pod_ready "kubeadp.io/agent=stress-worker" 180 || return 1
  wait_agent_ready "stress-worker" 120 || return 1
}

# An unreadable provider quota degrades instead of blocking: one warn line
# with cause, object, degraded consequence and the admin hint, the job still
# runs, and the agent status keeps the read error.
case_errorlogging_03_quota_unreachable_is_degraded() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s jobs.kubeadp.io stress-log-quota-job "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io stress-log-quota "$STRESS_NS"
  _q_standins || return 1
  cleanup_k8s configmap stress-quota-standins "$STRESS_NS"
  _q_standin_agent stress-log-quota Audit dead || return 1
  require_agent_ready "stress-log-quota" || return 1
  _q_job stress-log-quota-job stress-log-quota "say hello" "" sonnet
  wait_job_phase stress-log-quota-job Completed 240 || return 1

  local line
  line="$(_errlog_line "refresh the provider quota" "stress-log-quota")"
  assert_contains "$line" '"level":"warn"' "the quota read failure is one warn line" || return 1
  assert_jq "$line" ".objectKind == \"Agent\" and .objectName == \"stress-log-quota\" and .namespace == \"${STRESS_NS}\"" "the warn line names the Agent" || return 1
  assert_jq "$line" '.action == "degraded" and (.hint | length > 0)' "the warn line carries the degraded consequence and the hint" || return 1
  assert_jq "$line" '.error | length > 0' "the warn line carries the cause" || return 1
  local read_err
  read_err="$(kctl -n "$STRESS_NS" get agents.kubeadp.io stress-log-quota -o jsonpath='{.status.quota.lastReadError}' 2>/dev/null || true)"
  assert_ne "" "$read_err" "the agent status keeps the quota read error" || return 1
}

# _srvlog_line prints the newest server (REST API) log line matching a
# message; server log lines are one JSON object each.
_srvlog_line() { # msg
  kctl -n "$STRESS_OPERATOR_NS" logs deploy/"$STRESS_SERVER_DEPLOY" --since=8m 2>/dev/null \
    | jq -c --arg m "$1" 'select(.msg == $m)' 2>/dev/null \
    | tail -1
}

# A missing agent token Secret is one info line with the cause and the retry
# consequence, and the Secret is recreated by the next Agent reconcile.
case_errorlogging_04_secret_missing() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  cleanup_init
  trap cleanup_run RETURN
  require_agent_ready "stress-worker" || return 1
  cleanup_k8s jobs.kubeadp.io stress-log-secret-job "$STRESS_NS"
  _q_job stress-log-secret-job stress-worker "error logging: token secret missing"
  _secret_job_started() {
    kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-log-secret-job -o jsonpath='{.status.phase}' 2>/dev/null | grep -qE 'Running|Queued|Pending'
  }
  poll_until 120 2 "the job is running or queued" _secret_job_started || return 1

  # The controller recreates the owned Secret on the next Agent reconcile; the
  # job syncs that hit the gap write one info line each.
  kctl -n "$STRESS_NS" delete secret stress-worker-kubeadp --ignore-not-found >/dev/null

  local line=""
  _secret_failure_logged() {
    test -n "$(kctl -n "$STRESS_OPERATOR_NS" logs deploy/"$STRESS_CONTROLLER_DEPLOY" --since=8m 2>/dev/null | jq -c 'select(.msg == "read the worker token secret")' 2>/dev/null | tail -1)"
  }
  poll_until 90 3 "the token secret failure is logged" _secret_failure_logged || return 1
  line="$(kctl -n "$STRESS_OPERATOR_NS" logs deploy/"$STRESS_CONTROLLER_DEPLOY" --since=8m 2>/dev/null \
    | jq -c 'select(.msg == "read the worker token secret")' 2>/dev/null | tail -1)"
  assert_contains "$line" '"level":"info"' "the missing token secret is one info line" || return 1
  assert_jq "$line" ".objectKind == \"Job\" and .namespace == \"${STRESS_NS}\"" "the info line names the Job" || return 1
  assert_jq "$line" '.action == "retry"' "the info line carries the retry consequence" || return 1
  assert_jq "$line" '.error | contains("not found")' "the info line carries the cause" || return 1
  assert_jq "$line" '.secret != null and (.secret | contains("kubeadp"))' "the info line names the missing secret without leaking it" || return 1

  # The Agent reconciler recreates the Secret; the shared agent recovers.
  _secret_back() {
    kctl -n "$STRESS_NS" get secret stress-worker-kubeadp -o jsonpath='{.metadata.name}' 2>/dev/null | grep -q stress-worker-kubeadp
  }
  poll_until 120 3 "the agent token secret is recreated" _secret_back || return 1
  wait_agent_ready "stress-worker" 180 || return 1
}

# A caller without the permission is refused with one info line that names the
# user, the resource and the verb (4xx is the caller's problem, not an error).
case_errorlogging_05_permission_missing() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  cleanup_init
  trap cleanup_run RETURN
  local status
  status="$(rest_call no-perm GET "/api/v1/namespaces/${STRESS_NS}/jobs" 2>/dev/null || true)"
  assert_eq "403" "$status" "a caller without permission is refused" || return 1

  local line
  line="$(_srvlog_line "refuse the request: the caller is not allowed")"
  assert_ne "" "$line" "the permission refusal is logged" || return 1
  assert_contains "$line" '"level":"info"' "the refusal is one info line" || return 1
  assert_jq "$line" '.action == "ignored" and .status == 403' "the refusal line carries the status and the ignored consequence" || return 1
  assert_jq "$line" '.verb == "get" and (.objectName | contains("jobs"))' "the refusal line names the verb and the resource" || return 1
  assert_jq "$line" '.user != null and .user | length > 0' "the refusal line names the user" || return 1
  assert_jq "$line" '.route != null and (.route | contains("{namespace}"))' "the refusal line carries the route pattern, not the raw path" || return 1
}

# A provider quota that rejects the key degrades: one warn line with the
# provider's refusal as the cause, the job still runs.
case_errorlogging_06_wrong_provider_key_is_degraded() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s jobs.kubeadp.io stress-log-key-job "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io stress-log-key "$STRESS_NS"
  # The program names the refused key instead of the usage windows.
  _q_standins || return 1
  cleanup_k8s configmap stress-quota-standins "$STRESS_NS"
  _q_standin_agent stress-log-key Audit refused || return 1
  require_agent_ready "stress-log-key" || return 1
  _q_job stress-log-key-job stress-log-key "error logging: wrong provider key" "" sonnet
  wait_job_phase stress-log-key-job Completed 240 || return 1

  local line
  line="$(_errlog_line "refresh the provider quota" "stress-log-key")"
  assert_contains "$line" '"level":"warn"' "the key refusal is one warn line" || return 1
  assert_jq "$line" '.action == "degraded"' "the warn line carries the degraded consequence" || return 1
  assert_jq "$line" '.error | length > 0' "the warn line carries the provider's refusal as the cause" || return 1
  assert_jq "$line" '.error | contains("sk-") | not' "the warn line leaks no key material" || return 1
  assert_jq "$line" '.hint | length > 0' "the warn line carries the admin hint" || return 1
}

# Regression for the response-writer capabilities: a live job log streams
# through the middleware chain and a terminal still upgrades to a WebSocket.
case_errorlogging_07_live_log_and_terminal() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  cleanup_init
  trap cleanup_run RETURN
  require_agent_ready "stress-worker" || return 1
  cleanup_k8s jobs.kubeadp.io stress-log-live-job "$STRESS_NS"
  _q_job stress-log-live-job stress-worker "error logging: live log stream"
  _live_job_running() {
    kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-log-live-job -o jsonpath='{.status.phase}' 2>/dev/null | grep -q Running
  }
  poll_until 120 2 "the job runs" _live_job_running || return 1

  # The job log is a streaming endpoint: it answers 200 with log bytes while
  # the job runs (the middleware must preserve http.Flusher).
  local body code
  body="$(mktemp)"; cleanup_register "rm -f ${body}"
  code="$(curl -sS -m 8 -o "$body" -w '%{http_code}' \
    -H "Authorization: Bearer ${ROLE_TOKENS[admin]:-}" \
    "${STRESS_BASE_URL}/api/v1/namespaces/${STRESS_NS}/jobs/stress-log-live-job/logs" 2>/dev/null || true)"
  assert_eq "200" "$code" "the live job log answers 200" || return 1
  assert_ne "" "$(cat "$body" 2>/dev/null | tr -d '[:space:]')" "the live job log streams bytes" || return 1

  # The agent terminal is a WebSocket: the handshake must upgrade (101), so
  # the middleware must preserve http.Hijacker.
  local term_code
  term_code="$(curl -s -m 8 -o /dev/null -w '%{http_code}' \
    -H "Authorization: Bearer ${ROLE_TOKENS[admin]:-}" \
    -H 'Connection: Upgrade' -H 'Upgrade: websocket' \
    -H 'Sec-WebSocket-Version: 13' -H 'Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==' \
    "${STRESS_BASE_URL}/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/terminal" 2>/dev/null || true)"
  assert_eq "101" "$term_code" "the agent terminal upgrades to a websocket" || return 1

  wait_job_phase stress-log-live-job Completed 240 || return 1
}

# A failing call through the operator server forwards X-Request-Id to the agent,
# echoes it in the response header, and writes the same requestId in both the
# server log line and the agent daemon log line.
case_errorlogging_08_request_id_propagates_to_agent() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  cleanup_init
  trap cleanup_run RETURN
  require_agent_ready "stress-worker" || return 1

  local rid="stress-req-$(date +%s)"
  local hdrs code got_rid
  hdrs="$(mktemp)"; cleanup_register "rm -f ${hdrs}"
  code="$(curl -sS -m 15 -D "$hdrs" -o /dev/null -w '%{http_code}' \
    -H "Authorization: Bearer ${ROLE_TOKENS[admin]:-}" \
    -H "X-Request-Id: ${rid}" \
    "${STRESS_BASE_URL}/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/jobs/no-such-job-reqid" 2>/dev/null || true)"
  assert_ne "200" "$code" "the unknown worker job call fails" || return 1
  got_rid="$(awk 'tolower($1)=="x-request-id:"{gsub(/\r/,"",$2); print $2}' "$hdrs" | tail -1)"
  assert_eq "$rid" "$got_rid" "the response echoes the X-Request-Id header" || return 1

  local srv_line=""
  _srv_has_rid() {
    srv_line="$(kctl -n "$STRESS_OPERATOR_NS" logs deploy/"$STRESS_SERVER_DEPLOY" --since=5m 2>/dev/null \
      | jq -c --arg r "$rid" 'select(.requestId == $r)' 2>/dev/null | tail -1)"
    [[ -n "$srv_line" ]]
  }
  poll_until 30 2 "the server log carries requestId ${rid}" _srv_has_rid || return 1

  local agent_pod agent_line=""
  agent_pod="$(kctl -n "$STRESS_NS" get pods -l kubeadp.io/agent=stress-worker -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true)"
  assert_ne "" "$agent_pod" "the stress-worker pod exists" || return 1
  _agent_has_rid() {
    agent_line="$(kctl -n "$STRESS_NS" logs "$agent_pod" --since=5m 2>/dev/null \
      | jq -c --arg r "$rid" 'select(.requestId == $r)' 2>/dev/null | tail -1)"
    [[ -n "$agent_line" ]]
  }
  poll_until 30 2 "the agent log carries requestId ${rid}" _agent_has_rid || return 1
  assert_jq "$srv_line" ".requestId == \"${rid}\"" "the server line records the shared requestId" || return 1
  assert_jq "$agent_line" ".requestId == \"${rid}\"" "the agent line records the shared requestId" || return 1
}
