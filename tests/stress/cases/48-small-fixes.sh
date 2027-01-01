#!/usr/bin/env bash
# Area: small defects found by hand in production, one case per defect.

_small_condition() {
  kctl -n "$STRESS_NS" get "$1" "$2" -o json 2>/dev/null \
    | jq -r --arg t "$3" '.status.conditions[]? | select(.type==$t) | "\(.status) \(.reason) \(.message)"'
}

_small_condition_has() { [[ "$(_small_condition "$1" "$2" "$3")" == *"$4"* ]]; }

# Global instructions whose key does not exist are reported as missing, with
# the ConfigMap and the key. Red if the condition says NotConfigured.
case_smallfix_01_missing_global_instructions_are_named() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local agent="stress-small-instr"
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s agents.kubeadp.io "$agent" "$STRESS_NS"
  cleanup_k8s configmaps stress-small-rules "$STRESS_NS"
  ensure_mock_llm || return 1
  kctl -n "$STRESS_NS" create configmap stress-small-rules --from-literal=other.md=x \
    --dry-run=client -o yaml | kctl -n "$STRESS_NS" apply -f - >/dev/null
  ensure_worker_agent "$agent" || return 1
  kctl -n "$STRESS_NS" patch agents.kubeadp.io "$agent" --type=merge \
    -p '{"spec":{"instructions":{"global":{"name":"stress-small-rules","key":"GLOBAL.md","optional":true}}}}' >/dev/null || return 1
  poll_until 300 5 "InstructionsLoaded names the missing key" \
    _small_condition_has agents.kubeadp.io "$agent" InstructionsLoaded GLOBAL.md || {
      fail_case "condition InstructionsLoaded" "$(_small_condition agents.kubeadp.io "$agent" InstructionsLoaded)" "ConfigMap and key are named"
      return 1
    }
  local cond
  cond="$(_small_condition agents.kubeadp.io "$agent" InstructionsLoaded)"
  assert_contains "$cond" "False Missing" "the condition says that the instructions are missing" || return 1
  assert_contains "$cond" "stress-small-rules" "the condition names the ConfigMap"
}

# An agent whose project repository names a secret that lacks the key says
# which secret and key. Red if the message of the failed container is empty.
case_smallfix_02_missing_repository_secret_is_named() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local agent="stress-small-secret"
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s agents.kubeadp.io "$agent" "$STRESS_NS"
  cleanup_k8s projects.kubeadp.io "$agent" "$STRESS_NS"
  cleanup_k8s secrets stress-small-git "$STRESS_NS"
  ensure_mock_llm || return 1
  ensure_team stress-agents
  kctl -n "$STRESS_NS" create secret generic stress-small-git --from-literal=username=x \
    --dry-run=client -o yaml | kctl -n "$STRESS_NS" apply -f - >/dev/null
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF || return 1
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata: { name: ${agent}, namespace: ${STRESS_NS} }
spec:
  repos:
  - name: main
    git:
      repository: https://git.invalid/none.git
      secretRef: { name: stress-small-git }
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata: { name: ${agent}, namespace: ${STRESS_NS} }
spec:
  projects: [{ name: ${agent} }]
  teamRef: { name: stress-agents }
  workspaceDir: /workspace
  engine: opencode
  config: $(mock_config)
EOF
  _small_names_secret() {
    kctl -n "$STRESS_NS" get agents.kubeadp.io "$agent" -o json | jq -r '.status.conditions[]?.message' | grep -q "stress-small-git"
  }
  poll_until 240 5 "a condition of the agent names the secret" _small_names_secret || {
    fail_case "conditions of the agent" "$(kctl -n "$STRESS_NS" get agents.kubeadp.io "$agent" -o json | jq -c '[.status.conditions[]?|{type,status,reason,message}]')" "the secret stress-small-git is named"
    return 1
  }
}

# The Ready condition of a job follows its end, and interrupting a finished job
# is refused. Red if Ready keeps the value of the start or the interrupt is
# answered with success.
case_smallfix_03_ready_and_interrupt_of_a_finished_job() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local job="stress-small-job"
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s jobs.kubeadp.io "$job" "$STRESS_NS"
  ensure_mock_llm || return 1
  ensure_worker_agent stress-worker || return 1
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF || return 1
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata: { name: ${job}, namespace: ${STRESS_NS} }
spec:
  agentRef: { name: stress-worker }
  project: stress-worker
  model: mock/mock-model
  description: "RUN: echo one > one.txt"
EOF
  wait_job_phase "$job" Completed 240 || return 1
  assert_contains "$(_small_condition jobs.kubeadp.io "$job" Ready)" "True Completed" "Ready says that the job completed" || return 1
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/jobs/${job}/interrupt" '{}'
  assert_eq "$REST_STATUS" "409" "the interrupt of a finished job is refused"
}

# A share request with an unknown field is refused and the field is named.
case_smallfix_04_share_refuses_unknown_fields() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/agentsessions/none/share" '{"enabled":true,"expiry":"tomorrow"}'
  assert_eq "$REST_STATUS" "400" "an unknown field is refused" || return 1
  assert_contains "$REST_BODY" "expiry" "the answer names the field"
}

# The containers of an agent carry the pull policy of the chart.
case_smallfix_05_pull_policy_of_the_chart_reaches_the_agent() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local want got
  ensure_mock_llm || return 1
  ensure_worker_agent stress-worker || return 1
  want="$(kctl -n "$STRESS_OPERATOR_NS" get deploy -l app.kubernetes.io/component=controller -o json \
    | jq -r '.items[0].spec.template.spec.containers[0].args[]? | select(startswith("--default-agent-image-pull-policy=")) | split("=")[1]')"
  assert_ne "$want" "" "the controller knows the pull policy of the chart" || return 1
  got="$(kctl -n "$STRESS_NS" get deploy stress-worker-server -o json \
    | jq -r '[.spec.template.spec | (.containers + .initContainers)[] | select(.image|test("kubeadp-agent")) | .imagePullPolicy] | unique | join(",")')"
  assert_eq "$got" "$want" "every agent container has the pull policy of the chart"
}

# A retry works also when the conversation worked last in a folder that is gone.
case_smallfix_06_retry_after_the_folder_of_the_conversation_is_gone() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local job="stress-small-gone"
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s jobs.kubeadp.io "$job" "$STRESS_NS"
  ensure_mock_llm || return 1
  ensure_worker_agent stress-worker || return 1
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF || return 1
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata: { name: ${job}, namespace: ${STRESS_NS} }
spec:
  agentRef: { name: stress-worker }
  project: stress-worker
  model: mock/mock-model
  description: "RUN: echo one > one.txt"
EOF
  wait_job_phase "$job" Completed 240 || return 1
  # What a conversation leaves that worked in the private /tmp of its run: the
  # stored folder of its session no longer exists.
  # The image has no database tool: the file is changed here and put back.
  local id tmp db f
  id="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$job" -o jsonpath='{.status.jobId}')"
  tmp="$(mktemp -d)"
  _small_pod() { kctl -n "$STRESS_NS" exec -i deploy/stress-worker-server -c kubeadp-agent -- "$@"; }
  db="$(_small_pod find "/data/sessions/job-data/${id}" -name opencode.db | head -1)"
  assert_ne "$db" "" "the conversation of the job has its database" || return 1
  for f in "" -wal; do _small_pod sh -c "cat '$db$f' 2>/dev/null || true" > "$tmp/o.db$f"; done
  [[ -s "$tmp/o.db-wal" ]] || rm -f "$tmp/o.db-wal"
  python3 - "$tmp/o.db" <<'PY' || return 1
import sqlite3, sys
c = sqlite3.connect(sys.argv[1])
tables = [t for (t,) in c.execute("select name from sqlite_master where name in ('session', 'session_v2')")]
assert sum(c.execute("update %s set directory = '/tmp/gone-clone'" % t).rowcount for t in tables) > 0, tables
c.commit()
c.execute("pragma journal_mode = delete")
PY
  _small_pod sh -c "rm -f '$db-wal' '$db-shm'; cat > '$db'" < "$tmp/o.db" || return 1
  rm -rf "$tmp"
  kctl -n "$STRESS_NS" annotate jobs.kubeadp.io "$job" kubeadp.io/retry=r1 "kubeadp.io/retry-prompt=RUN: echo two > second.txt" >/dev/null || return 1
  _small_retried() {
    [[ "$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$job" -o jsonpath='{.status.attempt}{.status.worker.attempt}' 2>/dev/null)" == *2* ]] \
      || kctl -n "$STRESS_NS" get jobs.kubeadp.io "$job" -o json | jq -e '[.status.actions[]?|select(.type=="retry")]|length>0' >/dev/null
  }
  poll_until 120 3 "the retry has started" _small_retried || return 1
  wait_job_phase "$job" Completed 240 || return 1
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/${job}/cat?path=second.txt"
  assert_contains "$REST_BODY" "two" "the retry wrote its file"
}
