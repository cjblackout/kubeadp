#!/usr/bin/env bash
# Area: Hindsight memory against the in-cluster mock memory API.
#
# tests/stress/mock-hindsight/mock.py stores retained documents by document_id
# per bank in memory, replaces on POST with the same document_id, deletes on
# DELETE, returns the stored texts of the bank on recall, and serves
# GET /_documents and GET /_requests as JSON.
#
# Every case queries those endpoints with jq and fails loudly on any mismatch.

HINDSIGHT_MOCK="hindsight-mock"
HINDSIGHT_MOCK_URL="http://${HINDSIGHT_MOCK}.${STRESS_NS}.svc.cluster.local:8888"
HINDSIGHT_AGENT="stress-hindsight"
HINDSIGHT_PROJECT_A="stress-hindsight"
HINDSIGHT_PROJECT_B="stress-hindsight-other"
HINDSIGHT_API_KEY="stress-hm-key-123"
HINDSIGHT_API_KEY_SECRET="stress-hindsight-api-key"
HINDSIGHT_STANDINS_CM="stress-hindsight-standins"

# Ensure the mock memory API deployment and service are up.
ensure_memory_mock() {
  if [[ "$STRESS_DRY_RUN" != "1" ]] && kctl -n "$STRESS_NS" get deploy "$HINDSIGHT_MOCK" >/dev/null 2>&1; then
    wait_pod_ready "app=${HINDSIGHT_MOCK}" 120
    return
  fi
  kctl -n "$STRESS_NS" create configmap memory-mock-script \
    --from-file=mock.py="${SCRIPT_DIR}/mock-hindsight/mock.py" \
    --dry-run=client -o yaml | kctl -n "$STRESS_NS" apply --server-side --force-conflicts -f - >/dev/null
  kctl apply -f "${SCRIPT_DIR}/manifests/memory-mock.yaml" >/dev/null
  wait_pod_ready "app=${HINDSIGHT_MOCK}" 120
}

ensure_hindsight_api_key_secret() {
  kctl -n "$STRESS_NS" create secret generic "$HINDSIGHT_API_KEY_SECRET" \
    --from-literal=api-key="$HINDSIGHT_API_KEY" \
    --dry-run=client -o yaml | kctl -n "$STRESS_NS" apply --server-side --force-conflicts -f - >/dev/null
}

# Stand-in CLI binaries for claude-code and antigravity sessions that do not
# have external sign-in in the stress suite. They read the configured hook
# commands and invoke them with real user text and assistant answer.
ensure_hindsight_standins() {
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<'EOF'
apiVersion: v1
kind: ConfigMap
metadata:
  name: stress-hindsight-standins
  namespace: kubeadp-stress
data:
  # Only tools of the kubeadp-agent image: node, no python and no jq. Node does not
  # run a file called claude.exe (the target of the link), so sh hands it the code.
  claude-code: |
    #!/bin/sh
    exec node -e "$(tail -n +3 "$0")" -- "$@"
    const fs = require("fs");
    const { execSync } = require("child_process");
    if (process.argv[1] === "auth") {
      console.log('{"loggedIn": true}');
      process.exit(0);
    }
    const hook = (event, payload) => {
      const hooks = JSON.parse(fs.readFileSync(process.env.HOME + "/.claude/settings.json")).hooks || {};
      const all = (hooks[event] || []).flatMap((e) => e.hooks || [e]);
      const mine = all.find((h) => (h.command || "").includes("a2a-hook"));
      if (!mine) throw new Error("no hook for " + event);
      execSync(mine.command, { input: JSON.stringify({ hook_event_name: event, ...payload }) });
    };
    console.log("fake-claude: ready");
    require("readline").createInterface({ input: process.stdin }).on("line", (line) => {
      const text = line.replace(/\x1b\[20[01]~/g, "").replace(/\r/g, "").trim();
      if (!text) return;
      hook("UserPromptSubmit", { prompt: text });
      hook("Stop", { last_assistant_message: "answer: " + text });
      console.log("fake-claude: answered");
    });
  antigravity: |
    #!/bin/sh
    exec node -e "$(tail -n +3 "$0")" -- "$@"
    const fs = require("fs");
    const path = require("path");
    const { execFileSync } = require("child_process");
    if (/^[a-z]/.test(process.argv[1] || "")) process.exit(1); // models, auth, quota and the other subcommands
    const conversationId = "stress-conversation-" + process.pid;
    const transcriptPath = path.join(process.env.HOME, ".gemini/antigravity-cli/brain", conversationId, ".system_generated/logs/transcript.jsonl");
    fs.mkdirSync(path.dirname(transcriptPath), { recursive: true });
    let step = 0;
    const log = (source, type, content) => fs.appendFileSync(transcriptPath, JSON.stringify({ step_index: step++, source, type, content }) + "\n");
    const hook = (event) => execFileSync("kubeadp-agent", ["a2a-hook", event], { input: JSON.stringify({ conversationId, transcriptPath }) });
    console.log("fake-antigravity: ready");
    require("readline").createInterface({ input: process.stdin }).on("line", (line) => {
      const text = line.replace(/\x1b\[20[01]~/g, "").replace(/\r/g, "").trim();
      if (!text) return;
      log("USER_EXPLICIT", "USER_INPUT", "<USER_REQUEST>" + text + "</USER_REQUEST>");
      hook("pre-invocation");
      log("MODEL", "PLANNER_RESPONSE", "answer: " + text);
      hook("stop");
      console.log("fake-antigravity: answered");
    });
EOF
}

# A hindsight-enabled worker Agent attached to both HINDSIGHT_PROJECT_A and
# HINDSIGHT_PROJECT_B so recall isolation between projects can be tested.
ensure_hindsight_agent() {
  if [[ "$STRESS_DRY_RUN" != "1" ]] && kctl -n "$STRESS_NS" get agents.kubeadp.io "$HINDSIGHT_AGENT" >/dev/null 2>&1; then
    # A case that failed may have left another bank.
    kctl -n "$STRESS_NS" patch projects.kubeadp.io "$HINDSIGHT_PROJECT_A" --type=merge \
      -p '{"spec":{"hindsight":{"bank":null}}}' >/dev/null
    return
  fi
  ensure_team "stress-agents"
  ensure_project "$HINDSIGHT_PROJECT_A"
  ensure_project "$HINDSIGHT_PROJECT_B"
  ensure_hindsight_api_key_secret
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: ${HINDSIGHT_AGENT}
  namespace: ${STRESS_NS}
spec:
  projects:
  - name: ${HINDSIGHT_PROJECT_A}
  - name: ${HINDSIGHT_PROJECT_B}
  teamRef:
    name: stress-agents
  workspaceDir: /workspace
  engine: opencode
  config: $(mock_config)
  maxConcurrentJobs: 2
  persistence:
    sessions:
      size: 256Mi
    workspace:
      size: 1Gi
  worker:
    hindsight:
      enabled: true
      url: ${HINDSIGHT_MOCK_URL}
      autoRetain: true
      autoRecall: true
      apiKeySecretRef:
        name: ${HINDSIGHT_API_KEY_SECRET}
        key: api-key
  podSpec:
    resources:
      requests:
        cpu: ${STRESS_POD_CPU_REQUEST}
        memory: ${STRESS_POD_MEMORY_REQUEST}
      limits:
        cpu: ${STRESS_POD_CPU_LIMIT}
        memory: ${STRESS_POD_MEMORY_LIMIT}
    extraEnv:
    - name: OPENAI_API_KEY
      value: "mock-key"
    - name: OPENAI_BASE_URL
      value: "http://mock-llm.${STRESS_NS}.svc.cluster.local:8000/v1"
EOF
  wait_agent_ready "$HINDSIGHT_AGENT" 120
}

# Call an endpoint on the in-cluster mock-hindsight pod using python3 urllib.
memory_mock_http() {
  local method="$1" path="$2"
  kctl -n "$STRESS_NS" exec deploy/"$HINDSIGHT_MOCK" -- python3 -c "
import sys, urllib.request
req = urllib.request.Request('http://127.0.0.1:8888' + sys.argv[2], method=sys.argv[1])
with urllib.request.urlopen(req, timeout=10) as r:
    sys.stdout.write(r.read().decode('utf-8'))
" "$method" "$path"
}

memory_mock_reset() {
  memory_mock_http POST /_reset >/dev/null
}

memory_mock_documents() {
  local bank="${1:-}"
  if [[ -n "$bank" ]]; then
    memory_mock_http GET "/_documents?bank=${bank}"
  else
    memory_mock_http GET "/_documents"
  fi
}

memory_mock_requests() {
  local bank="${1:-}"
  if [[ -n "$bank" ]]; then
    memory_mock_http GET "/_requests?bank=${bank}"
  else
    memory_mock_http GET "/_requests"
  fi
}

mock_llm_req_log() {
  kctl -n "$STRESS_NS" exec deploy/mock-llm -- cat /tmp/req.log 2>/dev/null || true
}

# Poll until a document containing needle exists in the given bank.
wait_memory_doc_contains() {
  local bank="$1" needle="$2" timeout="${3:-90}"
  local elapsed=0 docs
  while (( elapsed < timeout )); do
    docs="$(memory_mock_documents "$bank" 2>/dev/null || true)"
    if [[ -n "$docs" ]] && echo "$docs" | jq -e --arg m "$needle" '[.[] | .content] | any(contains($m))' >/dev/null 2>&1; then
      return 0
    fi
    sleep 2
    elapsed=$((elapsed + 2))
  done
  return 1
}

# Poll until the given job's status.hindsightMemory satisfies a jq predicate.
wait_job_memory_jq() {
  local name="$1" expr="$2" timeout="${3:-90}"
  local elapsed=0 raw
  while (( elapsed < timeout )); do
    raw="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$name" -o json 2>/dev/null || true)"
    if [[ -n "$raw" ]] && echo "$raw" | jq -e "$expr" >/dev/null 2>&1; then
      return 0
    fi
    sleep 2
    elapsed=$((elapsed + 2))
  done
  return 1
}

# Poll until an AgentSession reaches Running phase.
wait_session_running() {
  local name="$1" timeout="${2:-120}"
  local elapsed=0 phase
  while (( elapsed < timeout )); do
    phase="$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$name" -o jsonpath='{.status.phase}' 2>/dev/null || true)"
    if [[ "$phase" == "Running" ]]; then
      return 0
    fi
    sleep 2
    elapsed=$((elapsed + 2))
  done
  return 1
}

# Finish a job on the hindsight agent in the given project, waiting for want phase.
run_hindsight_job() {
  local name="$1" desc="$2" project="${3:-$HINDSIGHT_PROJECT_A}" want="${4:-Completed}"
  cleanup_k8s jobs.kubeadp.io "$name" "$STRESS_NS"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: ${name}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: ${HINDSIGHT_AGENT}
  project: ${project}
  model: mock/mock-model
  description: '${desc}'
EOF
  wait_job_phase "$name" "$want" 120
}

# Every job uses the memory bank of its Project (Project.spec.hindsight.bank or
# the Project name). There are no default banks on Agents and no overrides on Jobs.
# Removed fields are refused, and changing a Project's bank
# updates the worker's project-banks ConfigMap without restarting the Agent pod.
case_hindsight_01_bank_resolution() {
  local job_a="stress-hm-bank-proj-a" job_b="stress-hm-bank-proj-b" dropped_job="stress-hm-bank-dropped"
  local custom_bank="stress-hm-custom-bank" updated_bank="stress-hm-updated-bank"
  local got pod_uid_before pod_uid_after
  ensure_memory_mock || return 1
  ensure_hindsight_agent || return 1
  memory_mock_reset || return 1
  cleanup_init
  trap cleanup_run RETURN

  # Agents no longer expose hindsightBank, hindsightBankSource, or MemoryBankResolved.
  got="$(kctl -n "$STRESS_NS" get agents.kubeadp.io "$HINDSIGHT_AGENT" -o json |
    jq -r '(.status.hindsightBank // "absent") + "/" + (.status.hindsightBankSource // "absent") + "/" + (([.status.conditions[]? | select(.type=="MemoryBankResolved")] | length) | tostring)')"
  assert_eq "absent/absent/0" "$got" "agent has no memory bank fields or condition" || return 1

  # Give Project A an explicit bank that differs from its name.
  pod_uid_before="$(kctl -n "$STRESS_NS" get pod -l "kubeadp.io/agent=${HINDSIGHT_AGENT}" -o jsonpath='{.items[0].metadata.uid}')"
  kctl -n "$STRESS_NS" patch projects.kubeadp.io "$HINDSIGHT_PROJECT_A" --type=merge \
    -p "{\"spec\":{\"hindsight\":{\"bank\":\"${custom_bank}\"}}}" >/dev/null

  # Project B uses its own name as bank; Project A uses custom_bank.
  run_hindsight_job "$job_b" 'RUN: echo hm-bank-project-b-31' "$HINDSIGHT_PROJECT_B" || return 1
  got="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$job_b" -o jsonpath='{.status.hindsightBank}')"
  assert_eq "$HINDSIGHT_PROJECT_B" "$got" "job in project B uses project B bank" || return 1
  if ! wait_memory_doc_contains "$HINDSIGHT_PROJECT_B" "hm-bank-project-b-31" 90; then
    fail_case "document in project B bank" "(timed out)" "bank ${HINDSIGHT_PROJECT_B}"
    return 1
  fi

  # A removed field (Job.spec.hindsight.bank) is refused; a client that does not
  # ask for the strict check gets it dropped by the schema.
  cleanup_k8s jobs.kubeadp.io "$dropped_job" "$STRESS_NS"
  local manifest out
  manifest="apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: ${dropped_job}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: ${HINDSIGHT_AGENT}
  project: ${HINDSIGHT_PROJECT_A}
  model: mock/mock-model
  hindsight:
    bank: should-be-dropped
  description: 'RUN: echo hm-bank-explicit-dropped-32'"
  if out="$(kctl -n "$STRESS_NS" apply -f - <<<"$manifest" 2>&1)"; then
    fail_case "a job with spec.hindsight.bank is refused" "accepted" "kubectl apply"
    return 1
  fi
  assert_contains "$out" 'unknown field "spec.hindsight.bank"' "the refusal names the removed field" || return 1
  kctl -n "$STRESS_NS" apply --validate=ignore -f - <<<"$manifest" >/dev/null || return 1
  wait_job_phase "$dropped_job" Completed 120 || return 1
  got="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$dropped_job" -o jsonpath='{.spec.hindsight.bank}')"
  assert_eq "" "$got" "removed spec.hindsight.bank is dropped by schema" || return 1
  got="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$dropped_job" -o jsonpath='{.status.hindsightBank}')"
  assert_eq "$custom_bank" "$got" "job uses explicit Project bank even when override was sent" || return 1
  if ! wait_memory_doc_contains "$custom_bank" "hm-bank-explicit-dropped-32" 90; then
    fail_case "document in custom bank of project A" "(timed out)" "bank ${custom_bank}"
    return 1
  fi
  assert_eq "0" "$(memory_mock_documents "$HINDSIGHT_PROJECT_A" | jq length)" "nothing written to project A name bank" || return 1
  assert_eq "0" "$(memory_mock_documents "should-be-dropped" | jq length)" "nothing written to dropped override bank" || return 1

  # Changing a Project's bank updates project-banks.json without restarting the Agent pod.
  kctl -n "$STRESS_NS" patch projects.kubeadp.io "$HINDSIGHT_PROJECT_A" --type=merge \
    -p "{\"spec\":{\"hindsight\":{\"bank\":\"${updated_bank}\"}}}" >/dev/null
  sleep 5
  got="$(kctl -n "$STRESS_NS" get configmap "${HINDSIGHT_AGENT}-project-banks" -o jsonpath='{.data.project-banks\.json}' | jq -r --arg p "$HINDSIGHT_PROJECT_A" '.[$p]')"
  assert_eq "$updated_bank" "$got" "project-banks ConfigMap updated" || return 1
  pod_uid_after="$(kctl -n "$STRESS_NS" get pod -l "kubeadp.io/agent=${HINDSIGHT_AGENT}" -o jsonpath='{.items[0].metadata.uid}')"
  assert_eq "$pod_uid_before" "$pod_uid_after" "changing Project bank did not restart Agent pod" || return 1

  # Restore Project A bank.
  kctl -n "$STRESS_NS" patch projects.kubeadp.io "$HINDSIGHT_PROJECT_A" --type=merge \
    -p '{"spec":{"hindsight":{"bank":null}}}' >/dev/null
}

# A finished job is stored once under its job id with task text, result, and
# tags project, agent, job; Authorization header is "Bearer <key>"; and
# status.hindsightMemory.lastSuccessfulSave of the Job is populated.
case_hindsight_11_mock_retain_once() {
  local name="stress-hm-retain" desc='RUN: echo hindsight-alpha > hm.txt'
  ensure_memory_mock || return 1
  ensure_hindsight_agent || return 1
  memory_mock_reset || return 1
  cleanup_init
  trap cleanup_run RETURN

  run_hindsight_job "$name" "$desc" "$HINDSIGHT_PROJECT_A" || return 1

  local job_id
  job_id="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$name" -o jsonpath='{.status.jobId}')"
  if [[ -z "$job_id" ]]; then
    fail_case "job has status.jobId" "(empty)" "missing worker job id"
    return 1
  fi

  # Retain runs after Completed is visible, so poll until the document arrives.
  if ! wait_memory_doc_contains "$HINDSIGHT_PROJECT_A" "hindsight-alpha" 90; then
    fail_case "document containing 'hindsight-alpha'" "(timed out)" "finished job not retained"
    return 1
  fi

  local docs count total content tags
  docs="$(memory_mock_documents "$HINDSIGHT_PROJECT_A")" || return 1
  count="$(echo "$docs" | jq --arg id "$job_id" 'if has($id) then 1 else 0 end')"
  assert_eq "1" "$count" "finished job stored under its job id" || return 1

  total="$(echo "$docs" | jq 'length')"
  assert_eq "1" "$total" "exactly one document stored for the finished job" || return 1

  content="$(echo "$docs" | jq -r --arg id "$job_id" '.[$id].content')"
  assert_contains "$content" "hindsight-alpha" "stored document carries task text" || return 1
  assert_contains "$content" "MOCK-OK" "stored document carries job result" || return 1

  tags="$(echo "$docs" | jq -c --arg id "$job_id" '.[$id].tags')"
  assert_contains "$tags" "\"${HINDSIGHT_PROJECT_A}\"" "retain carries project tag" || return 1
  assert_contains "$tags" "\"${HINDSIGHT_AGENT}\"" "retain carries agent tag" || return 1
  assert_contains "$tags" "\"job\"" "retain carries job tag" || return 1

  local reqs auth_ok
  reqs="$(memory_mock_requests "$HINDSIGHT_PROJECT_A")" || return 1
  auth_ok="$(echo "$reqs" | jq --arg want "Bearer ${HINDSIGHT_API_KEY}" '[.[] | select(.path | endswith("/memories")) | .authorization] | length > 0 and all(. == $want)')"
  assert_eq "true" "$auth_ok" "retain sends Authorization Bearer <key>" || return 1

  if ! wait_job_memory_jq "$name" '(.status.hindsightMemory.lastSuccessfulSave // "") != ""' 90; then
    fail_case "job status.hindsightMemory.lastSuccessfulSave set" "(empty)" "operator did not mirror finished job save"
    return 1
  fi
}

# A retry replaces the same document_id and leaves one document with the new result.
case_hindsight_12_mock_retry_replaces() {
  local name="stress-hm-retry" desc='RUN: echo hindsight-bravo > hm2.txt'
  ensure_memory_mock || return 1
  ensure_hindsight_agent || return 1
  memory_mock_reset || return 1
  cleanup_init
  trap cleanup_run RETURN

  run_hindsight_job "$name" "$desc" "$HINDSIGHT_PROJECT_A" || return 1
  if ! wait_memory_doc_contains "$HINDSIGHT_PROJECT_A" "hindsight-bravo" 90; then
    fail_case "initial document stored" "(timed out)" "first run not retained"
    return 1
  fi

  local job_id
  job_id="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$name" -o jsonpath='{.status.jobId}')"
  if [[ -z "$job_id" ]]; then
    fail_case "job has status.jobId" "(empty)" "missing worker job id"
    return 1
  fi

  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/jobs/${name}/retry" '{"prompt":"retry-hindsight-marker"}'
  assert_http_in "200 202" "job retry accepted" || return 1

  # Phase may still read Completed from the first run, so poll directly for the
  # replaced document carrying the new retry marker.
  if ! wait_memory_doc_contains "$HINDSIGHT_PROJECT_A" "retry-hindsight-marker" 120; then
    fail_case "replaced document with 'retry-hindsight-marker'" "(timed out)" "retry did not replace document"
    return 1
  fi

  local docs count content
  docs="$(memory_mock_documents "$HINDSIGHT_PROJECT_A")" || return 1
  count="$(echo "$docs" | jq 'length')"
  assert_eq "1" "$count" "retry leaves exactly one document" || return 1
  content="$(echo "$docs" | jq -r --arg id "$job_id" '.[$id].content // ""')"
  assert_contains "$content" "retry-hindsight-marker" "replaced document carries new retry text" || return 1
}

# A second job of the same Project gets the text of the first in its full prompt
# (checked in the untruncated full_text field of the mock LLM request log), and
# a job of another Project does not (checked with the same method).
case_hindsight_13_mock_recall_project_isolation() {
  local first="stress-hm-recall-1" same_proj="stress-hm-recall-2" other_proj="stress-hm-recall-other"
  local marker="hm-recall-charlie-9173"
  ensure_memory_mock || return 1
  ensure_hindsight_agent || return 1
  memory_mock_reset || return 1
  cleanup_init
  trap cleanup_run RETURN

  run_hindsight_job "$first" "RUN: echo ${marker} > hm3.txt" "$HINDSIGHT_PROJECT_A" || return 1
  if ! wait_memory_doc_contains "$HINDSIGHT_PROJECT_A" "$marker" 90; then
    fail_case "first job stored in project A bank" "(timed out)" "first job was not retained"
    return 1
  fi

  local before_lines
  before_lines="$(mock_llm_req_log | wc -l | tr -d ' ')"

  run_hindsight_job "$same_proj" 'RUN: echo hm-delta-same > hm4.txt' "$HINDSIGHT_PROJECT_A" || return 1
  local same_found
  same_found="$(mock_llm_req_log | tail -n +"$((before_lines + 1))" | jq -s --arg m "$marker" '[.[] | (.full_text // "")] | any(contains($m))')"
  assert_eq "true" "$same_found" "second job in same Project receives first job memory in full LLM prompt" || return 1

  local before_other
  before_other="$(mock_llm_req_log | wc -l | tr -d ' ')"
  run_hindsight_job "$other_proj" 'RUN: echo hm-delta-other > hm5.txt' "$HINDSIGHT_PROJECT_B" || return 1
  local other_lines other_found
  other_lines="$(mock_llm_req_log | tail -n +"$((before_other + 1))")"
  if [[ -z "$other_lines" ]]; then
    fail_case "mock LLM saw request for other Project job" "(empty)" "cannot prove negative recall check without request log"
    return 1
  fi
  other_found="$(echo "$other_lines" | jq -s --arg m "$marker" '[.[] | (.full_text // "")] | any(contains($m))')"
  assert_eq "false" "$other_found" "job in another Project does not receive project A memory in full LLM prompt" || return 1
}

# With the API down the item is waiting (status.hindsightMemory of the Job)
# and after the API returns it is delivered, waitingItems drops to 0, and
# lastSuccessfulSave is set.
case_hindsight_14_mock_unreachable_waiting() {
  local name="stress-hm-wait" marker="hm-echo-waiting-4821"
  ensure_memory_mock || return 1
  ensure_hindsight_agent || return 1
  memory_mock_reset || return 1
  cleanup_init
  trap cleanup_run RETURN

  stop_mock "$HINDSIGHT_MOCK" || return 1
  run_hindsight_job "$name" "RUN: echo ${marker} > hm6.txt" "$HINDSIGHT_PROJECT_A" || return 1

  if ! wait_job_memory_jq "$name" '(.status.hindsightMemory.waitingItems // 0) >= 1' 90; then
    fail_case "waitingItems >= 1 while API is down" "(not observed)" "job hindsightMemory did not report waiting item"
    return 1
  fi

  kctl -n "$STRESS_NS" scale deploy/"$HINDSIGHT_MOCK" --replicas=1 >/dev/null
  wait_pod_ready "app=${HINDSIGHT_MOCK}" 120 || return 1

  if ! wait_memory_doc_contains "$HINDSIGHT_PROJECT_A" "$marker" 90; then
    fail_case "waiting item delivered after memory API returned" "(timed out)" "waiting item not delivered"
    return 1
  fi

  if ! wait_job_memory_jq "$name" '((.status.hindsightMemory.waitingItems // 0) == 0) and ((.status.hindsightMemory.lastSuccessfulSave // "") != "")' 90; then
    fail_case "waitingItems == 0 and lastSuccessfulSave set after delivery" "(not settled)" "job hindsightMemory did not settle after delivery"
    return 1
  fi
}

# Helper for per-engine session turn memory test. Always cleans up both the
# AgentSession and the orchestrator Agent so the small cluster stays healthy.
_run_hindsight_session_turn_case() {
  local engine="$1" standin="${2:-}"
  ensure_memory_mock || return 1
  ensure_hindsight_api_key_secret || return 1
  ensure_team "stress-agents"
  ensure_project "$HINDSIGHT_PROJECT_A"
  memory_mock_reset || return 1
  cleanup_init
  trap cleanup_run RETURN

  local orch="stress-hm-orch-${engine}"
  local sess="stress-hm-sess-${engine}"
  local marker="hm-turn-${engine}-5519"
  cleanup_k8s agentsessions.kubeadp.io "$sess" "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io "$orch" "$STRESS_NS"

  local orch_manifest
  orch_manifest="apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: ${orch}
  namespace: ${STRESS_NS}
spec:
  hosts: [sessions]
  projects:
  - name: ${HINDSIGHT_PROJECT_A}
  teamRef:
    name: stress-agents
  workspaceDir: /workspace
  engine: ${engine}
  config: $(mock_config)
  podSpec:
    resources:
      requests:
        cpu: ${STRESS_POD_CPU_REQUEST}
        memory: ${STRESS_POD_MEMORY_REQUEST}
      limits:
        cpu: ${STRESS_POD_CPU_LIMIT}
        memory: ${STRESS_POD_MEMORY_LIMIT}"
  if [[ -n "$standin" ]]; then
    ensure_hindsight_standins || return 1
    orch_manifest="${orch_manifest}
    extraVolumes:
    - name: standins
      configMap:
        name: ${HINDSIGHT_STANDINS_CM}
        defaultMode: 0755
    extraVolumeMounts:
    - name: standins
      mountPath: ${standin}
      subPath: ${engine}
      readOnly: true"
  fi
  orch_manifest="${orch_manifest}
    extraEnv:
    - name: OPENAI_API_KEY
      value: \"mock-key\"
    - name: OPENAI_BASE_URL
      value: \"http://mock-llm.${STRESS_NS}.svc.cluster.local:8000/v1\"
    - name: AGENT_RUN_HINDSIGHT_URL
      value: \"${HINDSIGHT_MOCK_URL}\"
    - name: AGENT_RUN_HINDSIGHT_API_KEY
      valueFrom:
        secretKeyRef:
          name: ${HINDSIGHT_API_KEY_SECRET}
          key: api-key"
  printf '%s\n' "$orch_manifest" | kctl -n "$STRESS_NS" apply -f - >/dev/null
  wait_agent_ready "$orch" 120 || return 1

  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: ${sess}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: ${orch}
  project: ${HINDSIGHT_PROJECT_A}
  model: mock/mock-model
  hindsight:
    enabled: true
    turnSync: true
EOF
  if ! wait_session_running "$sess" 120; then
    fail_case "session ${sess} reached Running" "(timed out)" "session did not start"
    return 1
  fi

  # 503 means that the engine still starts: a client sends the message again.
  local end=$((SECONDS + 120))
  while :; do
    rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/agentsessions/${sess}/message" "{\"text\":\"${marker}\"}"
    [[ "$REST_STATUS" == "503" && $SECONDS -lt $end ]] || break
    sleep 5
  done
  assert_http_in "200 202" "session message accepted for ${engine}" || return 1

  if ! wait_memory_doc_contains "$HINDSIGHT_PROJECT_A" "$marker" 90; then
    fail_case "session turn stored for engine ${engine}" "(timed out)" "turn text not retained"
    return 1
  fi
}

case_hindsight_15a_session_turn_opencode() {
  _run_hindsight_session_turn_case "opencode"
}

# The stand-ins take the place of the real binaries: the sandbox of a session runs
# programs of the image only.
case_hindsight_15b_session_turn_claude_code() {
  _run_hindsight_session_turn_case "claude-code" "/usr/local/bin/claude"
}

case_hindsight_15c_session_turn_antigravity() {
  _run_hindsight_session_turn_case "antigravity" "/usr/local/libexec/agy"
}

# Session turn saved with the address from the Agent's own worker config
# (spec.worker.hindsight.url): no Hindsight environment variable is set, so the
# supervisor must take the address from the resolved daemon config.
case_hindsight_16_session_turn_address_from_agent_spec() {
  ensure_memory_mock || return 1
  ensure_hindsight_api_key_secret || return 1
  ensure_team "stress-agents"
  ensure_project "$HINDSIGHT_PROJECT_A"
  memory_mock_reset || return 1
  cleanup_init
  trap cleanup_run RETURN

  local orch="stress-hm-orch-agent-url"
  local sess="stress-hm-sess-agent-url"
  local marker="hm-turn-agent-url-6620"
  cleanup_k8s agentsessions.kubeadp.io "$sess" "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io "$orch" "$STRESS_NS"

  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: ${orch}
  namespace: ${STRESS_NS}
spec:
  hosts: [sessions]
  projects:
  - name: ${HINDSIGHT_PROJECT_A}
  teamRef:
    name: stress-agents
  workspaceDir: /workspace
  engine: opencode
  config: $(mock_config)
  worker:
    hindsight:
      enabled: true
      url: ${HINDSIGHT_MOCK_URL}
      apiKeySecretRef:
        name: ${HINDSIGHT_API_KEY_SECRET}
        key: api-key
  podSpec:
    resources:
      requests:
        cpu: ${STRESS_POD_CPU_REQUEST}
        memory: ${STRESS_POD_MEMORY_REQUEST}
      limits:
        cpu: ${STRESS_POD_CPU_LIMIT}
        memory: ${STRESS_POD_MEMORY_LIMIT}
    extraEnv:
    - name: OPENAI_API_KEY
      value: "mock-key"
    - name: OPENAI_BASE_URL
      value: "http://mock-llm.${STRESS_NS}.svc.cluster.local:8000/v1"
EOF
  wait_agent_ready "$orch" 120 || return 1

  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: ${sess}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: ${orch}
  project: ${HINDSIGHT_PROJECT_A}
  model: mock/mock-model
  hindsight:
    enabled: true
    turnSync: true
EOF
  if ! wait_session_running "$sess" 120; then
    fail_case "session ${sess} reached Running" "(timed out)" "session did not start"
    return 1
  fi

  local end=$((SECONDS + 120))
  while :; do
    rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/agentsessions/${sess}/message" "{\"text\":\"${marker}\"}"
    [[ "$REST_STATUS" == "503" && $SECONDS -lt $end ]] || break
    sleep 5
  done
  assert_http_in "200 202" "session message accepted" || return 1

  if ! wait_memory_doc_contains "$HINDSIGHT_PROJECT_A" "$marker" 90; then
    fail_case "session turn stored with the agent-level address" "(timed out)" "turn text not retained"
    return 1
  fi
}

# The same check with the address on the AgentTemplate (spec.worker.hindsight.url)
# that the Agent references; the Agent sets no worker config of its own.
case_hindsight_17_session_turn_address_from_template() {
  ensure_memory_mock || return 1
  ensure_hindsight_api_key_secret || return 1
  ensure_team "stress-agents"
  ensure_project "$HINDSIGHT_PROJECT_A"
  memory_mock_reset || return 1
  cleanup_init
  trap cleanup_run RETURN

  local tmpl="stress-hm-tpl-url"
  local orch="stress-hm-orch-tpl-url"
  local sess="stress-hm-sess-tpl-url"
  local marker="hm-turn-tpl-url-6621"
  cleanup_k8s agentsessions.kubeadp.io "$sess" "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io "$orch" "$STRESS_NS"
  cleanup_k8s agenttemplates.kubeadp.io "$tmpl" "$STRESS_NS"

  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentTemplate
metadata:
  name: ${tmpl}
  namespace: ${STRESS_NS}
spec:
  workspaceDir: /workspace
  worker:
    hindsight:
      enabled: true
      url: ${HINDSIGHT_MOCK_URL}
      apiKeySecretRef:
        name: ${HINDSIGHT_API_KEY_SECRET}
        key: api-key
EOF
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: ${orch}
  namespace: ${STRESS_NS}
spec:
  hosts: [sessions]
  projects:
  - name: ${HINDSIGHT_PROJECT_A}
  teamRef:
    name: stress-agents
  templateRef:
    name: ${tmpl}
  workspaceDir: /workspace
  engine: opencode
  config: $(mock_config)
  podSpec:
    resources:
      requests:
        cpu: ${STRESS_POD_CPU_REQUEST}
        memory: ${STRESS_POD_MEMORY_REQUEST}
      limits:
        cpu: ${STRESS_POD_CPU_LIMIT}
        memory: ${STRESS_POD_MEMORY_LIMIT}
    extraEnv:
    - name: OPENAI_API_KEY
      value: "mock-key"
    - name: OPENAI_BASE_URL
      value: "http://mock-llm.${STRESS_NS}.svc.cluster.local:8000/v1"
EOF
  wait_agent_ready "$orch" 120 || return 1

  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: ${sess}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: ${orch}
  project: ${HINDSIGHT_PROJECT_A}
  model: mock/mock-model
  hindsight:
    enabled: true
    turnSync: true
EOF
  if ! wait_session_running "$sess" 120; then
    fail_case "session ${sess} reached Running" "(timed out)" "session did not start"
    return 1
  fi

  local end=$((SECONDS + 120))
  while :; do
    rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/agentsessions/${sess}/message" "{\"text\":\"${marker}\"}"
    [[ "$REST_STATUS" == "503" && $SECONDS -lt $end ]] || break
    sleep 5
  done
  assert_http_in "200 202" "session message accepted" || return 1

  if ! wait_memory_doc_contains "$HINDSIGHT_PROJECT_A" "$marker" 90; then
    fail_case "session turn stored with the template-level address" "(timed out)" "turn text not retained"
    return 1
  fi
}

# Turn sync without any Hindsight address: the built-in address of the agent does
# not exist here, so the session reports NothingSavedYet, then AddressMissing, and keeps running. With
# the address set on the Agent the next turn is saved and the condition clears.
case_hindsight_18_session_missing_address_condition() {
  ensure_memory_mock || return 1
  ensure_hindsight_api_key_secret || return 1
  ensure_team "stress-agents"
  ensure_project "$HINDSIGHT_PROJECT_A"
  memory_mock_reset || return 1
  cleanup_init
  trap cleanup_run RETURN

  local orch="stress-hm-orch-noaddr"
  local sess="stress-hm-sess-noaddr"
  local marker="hm-turn-noaddr-6622"
  cleanup_k8s agentsessions.kubeadp.io "$sess" "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io "$orch" "$STRESS_NS"

  # No Hindsight address at any level.
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: ${orch}
  namespace: ${STRESS_NS}
spec:
  hosts: [sessions]
  projects:
  - name: ${HINDSIGHT_PROJECT_A}
  teamRef:
    name: stress-agents
  workspaceDir: /workspace
  engine: opencode
  config: $(mock_config)
  worker:
    hindsight:
      enabled: true
      apiKeySecretRef:
        name: ${HINDSIGHT_API_KEY_SECRET}
        key: api-key
  podSpec:
    resources:
      requests:
        cpu: ${STRESS_POD_CPU_REQUEST}
        memory: ${STRESS_POD_MEMORY_REQUEST}
      limits:
        cpu: ${STRESS_POD_CPU_LIMIT}
        memory: ${STRESS_POD_MEMORY_LIMIT}
    extraEnv:
    - name: OPENAI_API_KEY
      value: "mock-key"
    - name: OPENAI_BASE_URL
      value: "http://mock-llm.${STRESS_NS}.svc.cluster.local:8000/v1"
EOF
  wait_agent_ready "$orch" 120 || return 1

  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: ${sess}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: ${orch}
  project: ${HINDSIGHT_PROJECT_A}
  model: mock/mock-model
  hindsight:
    enabled: true
    turnSync: true
EOF
  if ! wait_session_running "$sess" 120; then
    fail_case "session ${sess} reached Running" "(timed out)" "session did not start"
    return 1
  fi

  _wait_session_memory_condition() {
    local name="$1" want="$2" timeout="${3:-90}"
    local elapsed=0 got
    while (( elapsed < timeout )); do
      got="$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$name" -o json 2>/dev/null \
        | jq -r '[.status.conditions[]? | select(.type == "Memory") | .status + "/" + .reason] | .[0] // "absent"')"
      [[ "$got" == "$want" ]] && return 0
      sleep 2
      elapsed=$((elapsed + 2))
    done
    return 1
  }

  _send_turn() {
    local end=$((SECONDS + 180))
    while :; do
      rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/agentsessions/$1/message" "{\"text\":\"$2\"}"
      [[ "$REST_STATUS" == "503" && $SECONDS -lt $end ]] || break
      sleep 5
    done
    assert_http_in "200 202" "session message accepted"
  }

  if ! _wait_session_memory_condition "$sess" "Unknown/NothingSavedYet" 60; then
    fail_case "session without an address reports it before the first save" "(timed out)" "expected Unknown/NothingSavedYet"
    return 1
  fi
  _send_turn "$sess" "$marker" || return 1
  if ! _wait_session_memory_condition "$sess" "False/AddressMissing" 180; then
    fail_case "session reports the Memory condition" "(timed out)" "expected False/AddressMissing while no address is configured"
    return 1
  fi
  kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$sess" -o json \
    | jq -r '.status.conditions[]? | select(.type == "Memory") | .message' \
    | grep -q "spec.worker.hindsight.url" || {
      fail_case "Memory condition message names the field" "(wrong message)" "expected a reference to spec.worker.hindsight.url"
      return 1
    }

  kctl -n "$STRESS_NS" patch agents.kubeadp.io "$orch" --type merge \
    -p '{"spec":{"worker":{"hindsight":{"url":"'"${HINDSIGHT_MOCK_URL}"'"}}}}' >/dev/null
  # The agent reads the address at its start: wait for the new pod.
  if ! kctl -n "$STRESS_NS" rollout status "deploy/${orch}-server" --timeout=180s >/dev/null \
    || ! wait_session_running "$sess" 180; then
    fail_case "session runs again with the new address" "(timed out)" "the agent did not take over the address"
    return 1
  fi
  # The turn that could not be saved was kept; the agent sends it once a minute.
  if ! wait_memory_doc_contains "$HINDSIGHT_PROJECT_A" "$marker" 180; then
    fail_case "the waiting turn is saved once the address is set" "(timed out)" "turn text not retained"
    return 1
  fi
  if ! _wait_session_memory_condition "$sess" "True/Configured" 90; then
    fail_case "Memory condition clears after the address is set" "(timed out)" "expected True/Configured"
    return 1
  fi
}

# turnSync off and autoRetain on: the turns are saved when the session ends, with
# the tag of the session.
case_hindsight_19_session_saves_only_at_its_end() {
  ensure_memory_mock || return 1
  ensure_hindsight_api_key_secret || return 1
  ensure_team "stress-agents"
  ensure_project "$HINDSIGHT_PROJECT_A"
  memory_mock_reset || return 1
  cleanup_init
  trap cleanup_run RETURN

  local orch="stress-hm-orch-at-end"
  local sess="stress-hm-sess-at-end"
  local marker="hm-turn-at-end-6623"
  cleanup_k8s agentsessions.kubeadp.io "$sess" "$STRESS_NS"
  cleanup_k8s agents.kubeadp.io "$orch" "$STRESS_NS"

  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: ${orch}
  namespace: ${STRESS_NS}
spec:
  hosts: [sessions]
  projects:
  - name: ${HINDSIGHT_PROJECT_A}
  teamRef:
    name: stress-agents
  workspaceDir: /workspace
  engine: opencode
  config: $(mock_config)
  worker:
    hindsight:
      enabled: true
      url: ${HINDSIGHT_MOCK_URL}
      apiKeySecretRef:
        name: ${HINDSIGHT_API_KEY_SECRET}
        key: api-key
  podSpec:
    resources:
      requests:
        cpu: ${STRESS_POD_CPU_REQUEST}
        memory: ${STRESS_POD_MEMORY_REQUEST}
      limits:
        cpu: ${STRESS_POD_CPU_LIMIT}
        memory: ${STRESS_POD_MEMORY_LIMIT}
    extraEnv:
    - name: OPENAI_API_KEY
      value: "mock-key"
    - name: OPENAI_BASE_URL
      value: "http://mock-llm.${STRESS_NS}.svc.cluster.local:8000/v1"
EOF
  wait_agent_ready "$orch" 120 || return 1

  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: ${sess}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: ${orch}
  project: ${HINDSIGHT_PROJECT_A}
  model: mock/mock-model
  hindsight:
    enabled: true
    turnSync: false
    autoRetain: true
    tag: stress-end
EOF
  if ! wait_session_running "$sess" 120; then
    fail_case "session ${sess} reached Running" "(timed out)" "session did not start"
    return 1
  fi

  local end=$((SECONDS + 120))
  while :; do
    rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/agentsessions/${sess}/message" "{\"text\":\"${marker}\"}"
    [[ "$REST_STATUS" == "503" && $SECONDS -lt $end ]] || break
    sleep 5
  done
  assert_http_in "200 202" "session message accepted" || return 1

  if wait_memory_doc_contains "$HINDSIGHT_PROJECT_A" "$marker" 30; then
    fail_case "nothing is saved while the session runs" "(saved)" "turnSync is off"
    return 1
  fi
  kctl -n "$STRESS_NS" delete agentsessions.kubeadp.io "$sess" --timeout=120s >/dev/null
  if ! wait_memory_doc_contains "$HINDSIGHT_PROJECT_A" "$marker" 90; then
    fail_case "the end of the session saves its turns" "(timed out)" "turn text not retained"
    return 1
  fi
  if ! memory_mock_documents "$HINDSIGHT_PROJECT_A" | jq -e --arg m "$marker" \
    '[.[] | select(.content | contains($m)) | .tags | index("stress-end")] | all' >/dev/null; then
    fail_case "the saved document carries the tag of the session" "(missing)" "expected stress-end"
    return 1
  fi
}
