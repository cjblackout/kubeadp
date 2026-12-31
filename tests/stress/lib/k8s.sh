#!/usr/bin/env bash
# Kubernetes wrapper with strict production safety guards, label discovery, lazy fixtures, and in-process polling.

DRY_RUN_LOG="${DRY_RUN_LOG:-${TMPDIR:-/tmp}/kubeadp-stress-dryrun.log}"
STRESS_OPERATOR_NS="${STRESS_OPERATOR_NS:-}"
STRESS_CONTROLLER_DEPLOY="${STRESS_CONTROLLER_DEPLOY:-}"
STRESS_SERVER_DEPLOY="${STRESS_SERVER_DEPLOY:-}"
STRESS_SERVER_SVC="${STRESS_SERVER_SVC:-}"
STRESS_SERVER_PORT="${STRESS_SERVER_PORT:-2746}"
STRESS_AGENT_IMAGE="${STRESS_AGENT_IMAGE:-}"
STRESS_FAILED_AGENTS_FILE="${STRESS_FAILED_AGENTS_FILE:-${TMPDIR:-/tmp}/kubeadp-stress-failed-agents-${STRESS_RUN_ID}}"
PEAK_PODS=0

discover_operator() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    STRESS_OPERATOR_NS="${STRESS_OPERATOR_NS:-kubeadp-system}"
    STRESS_CONTROLLER_DEPLOY="${STRESS_CONTROLLER_DEPLOY:-kubeadp-controller}"
    STRESS_SERVER_DEPLOY="${STRESS_SERVER_DEPLOY:-kubeadp-server}"
    STRESS_SERVER_SVC="${STRESS_SERVER_SVC:-kubeadp-server}"
    log_info "Discovered operator (dry-run): ns=$STRESS_OPERATOR_NS controller=$STRESS_CONTROLLER_DEPLOY server=$STRESS_SERVER_DEPLOY svc=$STRESS_SERVER_SVC:$STRESS_SERVER_PORT"
    return 0
  fi

  if [[ -z "$STRESS_OPERATOR_NS" || -z "$STRESS_CONTROLLER_DEPLOY" ]]; then
    local raw_json
    raw_json="$(kubectl get deploy -A -l 'app.kubernetes.io/name=kubeadp,app.kubernetes.io/component=controller' -o json 2>/dev/null || echo '{"items":[]}')"
    local picked
    picked="$(python3 - "$raw_json" <<'PY'
import json, sys
data = json.loads(sys.argv[1] or '{"items":[]}')
items = data.get("items", [])
if not items:
    sys.exit(0)
def score(it):
    ns = it["metadata"]["namespace"]
    ready = it.get("status", {}).get("readyReplicas") or 0
    ts = it["metadata"].get("creationTimestamp", "")
    return (1 if ready > 0 else 0, 1 if ns == "kubeadp-system" else 0, ts)
ranked = sorted(items, key=score, reverse=True)
best = ranked[0]
for rej in ranked[1:]:
    r_ns = rej["metadata"]["namespace"]
    r_name = rej["metadata"]["name"]
    r_ready = rej.get("status", {}).get("readyReplicas") or 0
    reason = "readyReplicas=0" if r_ready == 0 else ("not kubeadp-system" if r_ns != "kubeadp-system" else "older creationTimestamp")
    print(f"REJECTED {r_ns}/{r_name} ({reason})", file=sys.stderr)
print(f"{best['metadata']['namespace']} {best['metadata']['name']}")
PY
)"
    if [[ -n "$picked" ]]; then
      STRESS_OPERATOR_NS="${STRESS_OPERATOR_NS:-${picked%% *}}"
      STRESS_CONTROLLER_DEPLOY="${STRESS_CONTROLLER_DEPLOY:-${picked#* }}"
    fi
  fi

  if [[ -z "$STRESS_SERVER_DEPLOY" ]]; then
    STRESS_SERVER_DEPLOY="$(kubectl get deploy -n "${STRESS_OPERATOR_NS:-kubeadp-system}" \
      -l 'app.kubernetes.io/name=kubeadp,app.kubernetes.io/component=server' \
      -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true)"
  fi

  if [[ -z "$STRESS_SERVER_SVC" ]]; then
    STRESS_SERVER_SVC="$(kubectl get svc -n "${STRESS_OPERATOR_NS:-kubeadp-system}" \
      -l 'app.kubernetes.io/name=kubeadp,app.kubernetes.io/component=server' \
      -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true)"
  fi

  STRESS_OPERATOR_NS="${STRESS_OPERATOR_NS:-kubeadp-system}"
  STRESS_CONTROLLER_DEPLOY="${STRESS_CONTROLLER_DEPLOY:-kubeadp-controller}"
  STRESS_SERVER_DEPLOY="${STRESS_SERVER_DEPLOY:-kubeadp-server}"
  STRESS_SERVER_SVC="${STRESS_SERVER_SVC:-kubeadp-server}"

  log_info "Discovered operator: ns=$STRESS_OPERATOR_NS controller=$STRESS_CONTROLLER_DEPLOY server=$STRESS_SERVER_DEPLOY svc=$STRESS_SERVER_SVC:$STRESS_SERVER_PORT"
}

kctl() {
  local args=("$@")
  local verb="" target_ns="" is_write=0 i=0

  while (( i < ${#args[@]} )); do
    local a="${args[$i]}"
    case "$a" in
      apply|create|delete|patch|replace|annotate|label|scale|rollout|exec|cp)
        [[ -z "$verb" ]] && verb="$a"
        is_write=1
        ;;
      get|describe|logs|wait|port-forward|version|api-resources|auth)
        [[ -z "$verb" ]] && verb="$a"
        ;;
      job|jobs|cronjob|cronjobs|job/*|jobs/*|cronjob/*|cronjobs/*)
        # Without its group the name means the batch resource of Kubernetes.
        if [[ "$verb" =~ ^(get|describe|delete|patch|annotate|label|wait)$ ]]; then
          fail_case "a resource with its group (${a%%/*}.kubeadp.io)" "$a" "kctl $verb $a"
          return 1
        fi
        ;;
      -n|--namespace)
        i=$(( i + 1 ))
        target_ns="${args[$i]:-}"
        ;;
      --namespace=*)
        target_ns="${a#--namespace=}"
        ;;
      -A|--all-namespaces)
        target_ns="__ALL__"
        ;;
    esac
    i=$(( i + 1 ))
  done

  if (( is_write == 1 )); then
    local joined="${args[*]}"
    if [[ "$joined" == *"namespace $STRESS_NS"* || "$joined" == *"ns $STRESS_NS"* ]]; then
      :
    elif [[ "$joined" == *"$STRESS_CLUSTER_ROLE"* ]]; then
      :
    elif [[ "$target_ns" == "$STRESS_NS" ]]; then
      :
    elif [[ -z "$target_ns" && "$verb" == "apply" ]]; then
      :
    else
      log_err "SAFETY GUARD: refused kubectl write outside namespace '$STRESS_NS': kubectl $joined"
      return 1
    fi
  else
    if [[ -n "$target_ns" && "$target_ns" != "$STRESS_NS" && "$target_ns" != "${STRESS_OPERATOR_NS:-kubeadp-system}" ]]; then
      log_err "SAFETY GUARD: refused kubectl read in namespace '$target_ns': kubectl ${args[*]}"
      return 1
    fi
  fi

  if [[ " ${args[*]} " == *" - "* || " ${args[*]} " == *" -f -"* ]]; then
    if [[ "$verb" == "apply" && -n "$STRESS_AGENT_IMAGE" ]]; then
      python3 -c 'import sys
ai = sys.argv[1]
inject_kinds = ("Agent", "AgentTemplate")
lines = sys.stdin.read().splitlines(False)
out = []
i = 0
n = len(lines)
while i < n:
    line = lines[i]
    if line.strip().startswith("kind:"):
        kind = line.split(":", 1)[1].strip()
        i += 1
        body = []
        while i < n and not lines[i].strip() == "---":
            body.append(lines[i])
            i += 1
        out.append(line)
        if kind in inject_kinds and ai:
            spec_idx = None
            for j, bl in enumerate(body):
                if bl == "spec:" or bl.startswith("spec: "):
                    spec_idx = j
                    break
            if spec_idx is not None:
                for j, bl in enumerate(body):
                    out.append(bl)
                    if j == spec_idx:
                        out.append("  kubeadpImage: " + ai)
            else:
                out.extend(body)
        else:
            out.extend(body)
        if i < n and lines[i].strip() == "---":
            out.append(lines[i])
            i += 1
        continue
    out.append(line)
    i += 1
sys.stdout.write("\n".join(out) + ("\n" if out else ""))' "$STRESS_AGENT_IMAGE" | kubectl "${args[@]}"
    else
      kubectl "${args[@]}"
    fi
  else
    kubectl "${args[@]}" </dev/null
  fi
}

# poll_until <timeout_s> <interval_s> <description> <cmd...>
# Evaluates <cmd...> directly in the current shell (no bash -c) and logs progress every 10s.
poll_until() {
  local timeout_s="$1" interval_s="$2" desc="$3"
  shift 3
  local start now elapsed last_log=0
  start="$(date +%s)"
  while true; do
    if "$@" >/dev/null 2>&1; then
      return 0
    fi
    now="$(date +%s)"
    elapsed=$(( now - start ))
    if (( elapsed >= timeout_s )); then
      local ev=""
      if [[ "$STRESS_DRY_RUN" != "1" ]]; then
        ev="$(kubectl -n "$STRESS_NS" get events --sort-by='.lastTimestamp' 2>/dev/null | tail -n 5 | tr '\n' ';' || true)"
      fi
      if [[ "$ev" == *"exceeded quota"* ]]; then
        CASE_FAIL_REASON="Timed out after ${timeout_s}s waiting for: ${desc} (cause: exceeded quota) | events: ${ev}"
      elif [[ "$ev" == *"Terminating"* ]]; then
        CASE_FAIL_REASON="Timed out after ${timeout_s}s waiting for: ${desc} (cause: namespace Terminating) | events: ${ev}"
      else
        CASE_FAIL_REASON="Timed out after ${timeout_s}s waiting for: ${desc}${ev:+ | events: $ev}"
      fi
      return 1
    fi
    if (( elapsed - last_log >= 10 )); then
      log_info "Waiting (${elapsed}s/${timeout_s}s): ${desc}"
      last_log=$elapsed
    fi
    sleep "$interval_s"
  done
}

track_peak_pods() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  local cnt
  cnt="$(kubectl -n "$STRESS_NS" get pods --no-headers 2>/dev/null | wc -l | xargs)"
  if (( ${cnt:-0} > PEAK_PODS )); then
    PEAK_PODS="$cnt"
  fi
}

_check_pod_ready() {
  local selector="$1"
  local status
  status="$(kctl -n "$STRESS_NS" get pods -l "$selector" -o jsonpath='{.items[0].status.conditions[?(@.type=="Ready")].status}' 2>/dev/null || true)"
  [[ "$status" == "True" ]]
}

_check_job_phase() {
  local job_name="$1" want_phase="$2"
  local phase
  phase="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$job_name" -o jsonpath='{.status.phase}' 2>/dev/null || true)"
  [[ "$phase" == "$want_phase" ]]
}

_check_agent_ready() {
  local agent_name="$1"
  local status
  status="$(kctl -n "$STRESS_NS" get agents.kubeadp.io "$agent_name" -o jsonpath='{.status.ready}' 2>/dev/null || true)"
  [[ "$status" == "true" ]]
}

# Takes a mock server down and returns when nothing answers any more. The case
# brings it back; so does its cleanup.
stop_mock() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  cleanup_register "kctl -n '${STRESS_NS}' scale deploy '$1' --replicas=1 >/dev/null 2>&1 || true"
  kctl -n "$STRESS_NS" scale deploy "$1" --replicas=0 >/dev/null || return 1
  kctl -n "$STRESS_NS" wait --for=delete pod -l "app=$1" --timeout=60s >/dev/null
}

wait_pod_ready() {
  local selector="$1" timeout_s="${2:-120}"
  poll_until "$timeout_s" 2 "pod $selector ready" _check_pod_ready "$selector" || return 1
  track_peak_pods
}

wait_job_phase() {
  local job_name="$1" want_phase="$2" timeout_s="${3:-120}"
  poll_until "$timeout_s" 2 "job $job_name phase=$want_phase" _check_job_phase "$job_name" "$want_phase"
}

wait_agent_ready() {
  local agent_name="$1" timeout_s="${2:-120}"
  poll_until "$timeout_s" 2 "agent $agent_name ready" _check_agent_ready "$agent_name" || return 1
  track_peak_pods
}

ensure_mock_llm() {
  if [[ "$STRESS_DRY_RUN" != "1" ]] && kctl -n "$STRESS_NS" get deploy mock-llm >/dev/null 2>&1; then
    return 0
  fi
  local try ok=0
  for try in 1 2 3 4 5; do
    if kctl -n "$STRESS_NS" create configmap mock-llm-script \
        --from-file=mock.py="${SCRIPT_DIR}/mock-llm/mock.py" \
        --dry-run=client -o yaml | kctl -n "$STRESS_NS" apply --server-side --force-conflicts -f - >/dev/null \
      && kctl apply -f "${SCRIPT_DIR}/manifests/01-mock-llm.yaml" >/dev/null; then
      ok=1; break
    fi
    log_info "mock LLM apply failed (attempt $try), retrying"
    sleep 5
  done
  if [[ "$ok" != "1" ]]; then
    CASE_FAIL_REASON="mock LLM could not be applied after 5 attempts"
    log_err "$CASE_FAIL_REASON"
    return 1
  fi
  wait_pod_ready "app=mock-llm" 120
}

# mock_config emits the OpenCode config that points a mock-backed Agent at the
# in-cluster mock LLM service. Emitted as a single-line JSON object so it is
# valid YAML under spec.config. `model: mock` alone is not a resolvable model;
# the provider and the fully-qualified "mock/mock-model" id must be configured.
mock_config() {
  printf '{"provider":{"mock":{"npm":"@ai-sdk/openai-compatible","name":"mock","options":{"baseURL":"http://mock-llm.%s.svc.cluster.local:8000/v1","apiKey":"mock-key"},"models":{"mock-model":{"name":"mock-model"}}}},"model":"mock/mock-model","small_model":"mock/mock-model"}' "$STRESS_NS"
}

ensure_team() {
  local name="${1:-stress-agents}"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Team
metadata:
  name: ${name}
  namespace: ${STRESS_NS}
spec: {}
EOF
}

ensure_project() {
  local name="${1:-stress-worker}"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: ${name}
  namespace: ${STRESS_NS}
spec:
  displayName: ${name}
EOF
}

ensure_worker_agent() {
  local name="${1:-stress-worker}" engine="${2:-opencode}" workspace_dir="${3:-/workspace}" team="${4:-stress-agents}"
  if [[ "$STRESS_DRY_RUN" != "1" ]] && kctl -n "$STRESS_NS" get agents.kubeadp.io "$name" >/dev/null 2>&1; then
    return 0
  fi
  local img_yaml=""
  [[ -n "$STRESS_AGENT_IMAGE" ]] && img_yaml="${img_yaml}
  kubeadpImage: ${STRESS_AGENT_IMAGE}"
  ensure_team "$team"
  ensure_project "$name"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: ${name}
  namespace: ${STRESS_NS}
spec:
  projects:
  - name: ${name}
  teamRef:
    name: ${team}
  workspaceDir: ${workspace_dir}
  engine: ${engine}${img_yaml}
  config: $(mock_config)
  maxConcurrentJobs: 2
  persistence:
    sessions:
      size: 256Mi
    workspace:
      size: 1Gi
  podSpec:${STRESS_RUNTIME_CLASS:+
    runtimeClassName: ${STRESS_RUNTIME_CLASS}}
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
  if [[ -f "$STRESS_FAILED_AGENTS_FILE" ]] && grep -qxF "$name" "$STRESS_FAILED_AGENTS_FILE" 2>/dev/null; then
    CASE_FAIL_REASON="SKIPPED-BECAUSE(${name})"
    return 42
  fi
  wait_agent_ready "$name" 300 || {
    echo "$name" >> "$STRESS_FAILED_AGENTS_FILE"
    return 1
  }
}

ensure_orchestrator() {
  local name="${1:-stress-orch}" peer_group="${2:-stress-team}"
  if [[ "$STRESS_DRY_RUN" != "1" ]] && kctl -n "$STRESS_NS" get agents.kubeadp.io "$name" >/dev/null 2>&1; then
    return 0
  fi
  local img_yaml=""
  [[ -n "$STRESS_AGENT_IMAGE" ]] && img_yaml="${img_yaml}
  kubeadpImage: ${STRESS_AGENT_IMAGE}"
  ensure_team "$peer_group"
  ensure_project "$name"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: ${name}
  namespace: ${STRESS_NS}
spec:
  projects:
  - name: ${name}
  hosts: [sessions]
  workspaceDir: /workspace${img_yaml}
  config: $(mock_config)
  persistence:
    sessions:
      size: 256Mi
    workspace:
      size: 1Gi
  teamRef:
    name: ${peer_group}
  podSpec:${STRESS_RUNTIME_CLASS:+
    runtimeClassName: ${STRESS_RUNTIME_CLASS}}
    resources:
      requests:
        cpu: ${STRESS_POD_CPU_REQUEST}
        memory: ${STRESS_POD_MEMORY_REQUEST}
      limits:
        cpu: ${STRESS_POD_CPU_LIMIT}
        memory: ${STRESS_POD_MEMORY_LIMIT}
EOF
  if [[ -f "$STRESS_FAILED_AGENTS_FILE" ]] && grep -qxF "$name" "$STRESS_FAILED_AGENTS_FILE" 2>/dev/null; then
    CASE_FAIL_REASON="SKIPPED-BECAUSE(${name})"
    return 42
  fi
  wait_agent_ready "$name" 300 || {
    echo "$name" >> "$STRESS_FAILED_AGENTS_FILE"
    return 1
  }
}

require_agent_ready() {
  local name="${1:-stress-worker}"
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  if [[ -f "$STRESS_FAILED_AGENTS_FILE" ]] && grep -qxF "$name" "$STRESS_FAILED_AGENTS_FILE" 2>/dev/null; then
    CASE_FAIL_REASON="SKIPPED-BECAUSE(${name})"
    return 42
  fi
  wait_agent_ready "$name" 300 || {
    echo "$name" >> "$STRESS_FAILED_AGENTS_FILE"
    return 1
  }
  return 0
}

# Deletes the agents earlier cases left, except the two shared ones and those
# named here: every agent holds two volumes, and a test cluster has few.
drop_other_agents() {
  [[ "$STRESS_DRY_RUN" == "1" ]] && return 0
  local name keep=" stress-worker stress-orch $* " gone=()
  while read -r name; do
    [[ -z "$name" || "$keep" == *" ${name} "* ]] || gone+=("$name")
  done < <(kctl -n "$STRESS_NS" get agents.kubeadp.io -o jsonpath='{range .items[*]}{.metadata.name}{"\n"}{end}' 2>/dev/null)
  [[ ${#gone[@]} -eq 0 ]] && return 0
  log_info "Removing agents of earlier cases: ${gone[*]}"
  kctl -n "$STRESS_NS" delete agents.kubeadp.io "${gone[@]}" --ignore-not-found --timeout=90s >/dev/null 2>&1 || true
  : > "$STRESS_FAILED_AGENTS_FILE"
}

# The port the agent API of this pod listens on.
pod_port() {
  kctl -n "$STRESS_NS" get pod "$1" -o jsonpath='{.spec.containers[?(@.name=="kubeadp-agent")].readinessProbe.httpGet.port}'
}
