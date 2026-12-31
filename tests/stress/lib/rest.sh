#!/usr/bin/env bash
# REST API client, role-based ServiceAccount tokens, and port-forward management.

STRESS_BASE_URL="${STRESS_SERVER_URL:-}"

# The address of the server as seen by a pod; STRESS_BASE_URL is a port-forward
# of this machine.
server_url_in_cluster() {
  printf '%s://%s.%s.svc:%s' "${STRESS_BASE_URL%%://*}" "$STRESS_SERVER_SVC" "$STRESS_OPERATOR_NS" "$STRESS_SERVER_PORT"
}
PF_PID=""
REST_STATUS=""
REST_BODY=""

declare -A ROLE_TOKENS=()

# A private certificate of the operator server is trusted by every curl call
# of the suite (system roots otherwise).
if [[ -n "${STRESS_SERVER_CA:-}" ]]; then
  export CURL_CA_BUNDLE="$STRESS_SERVER_CA"
fi

start_port_forward() {
  if [[ -n "$STRESS_BASE_URL" ]]; then
    log_info "Using STRESS_SERVER_URL=$STRESS_BASE_URL"
    return 0
  fi
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    STRESS_BASE_URL="http://127.0.0.1:2746"
    printf 'DRY-RUN port-forward svc/kubeadp-server 2746:2746\n' >> "$DRY_RUN_LOG"
    return 0
  fi
  local local_port="${STRESS_PF_PORT:-12746}"
  # A port-forward ends with every break of the connection to the cluster. It
  # starts again at once, so a break costs a poll one try and not the case.
  (
    trap 'kill "$!" 2>/dev/null; exit 0' TERM
    while true; do
      kubectl -n "${STRESS_OPERATOR_NS}" port-forward "svc/${STRESS_SERVER_SVC}" "${local_port}:${STRESS_SERVER_PORT}" &
      wait "$!"
      sleep 1
    done
  ) >"${TMPDIR:-/tmp}/kubeadp-stress-pf.log" 2>&1 &
  PF_PID=$!
  local scheme="${STRESS_SERVER_SCHEME:-http}"
  STRESS_BASE_URL="${scheme}://127.0.0.1:${local_port}"
  if ! poll_until 20 1 "kubeadp-server port-forward on :${local_port}" \
    curl -sf "${STRESS_BASE_URL}/healthz"; then
    log_err "Port-forward to ${STRESS_OPERATOR_NS}/svc/${STRESS_SERVER_SVC} failed"
    return 1
  fi
  log_info "Port-forward active at $STRESS_BASE_URL (PID $PF_PID)"
}

# Checked before every case: a port-forward that hangs is replaced.
ensure_port_forward() {
  [[ -n "$PF_PID" && "$STRESS_DRY_RUN" != "1" ]] || return 0
  curl -sf -m 10 -o /dev/null "${STRESS_BASE_URL}/healthz" && return 0
  log_info "Port-forward lost, starting it again"
  stop_port_forward
  STRESS_BASE_URL=""
  start_port_forward
}

stop_port_forward() {
  if [[ -n "$PF_PID" ]] && kill -0 "$PF_PID" 2>/dev/null; then
    kill "$PF_PID" 2>/dev/null || true
    wait "$PF_PID" 2>/dev/null || true
  fi
  PF_PID=""
}

setup_rest_auth() {
  local sa
  for sa in stress-none stress-viewer stress-web-user stress-admin; do
    kctl -n "$STRESS_NS" create serviceaccount "$sa" --dry-run=client -o yaml | kctl -n "$STRESS_NS" apply -f - >/dev/null
  done

  # Bind viewer Role (get/list only in kubeadp-stress)
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: stress-viewer-role
  namespace: ${STRESS_NS}
rules:
- apiGroups: ["kubeadp.io"]
  resources: ["*"]
  verbs: ["get", "list", "watch"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: stress-viewer-rb
  namespace: ${STRESS_NS}
subjects:
- kind: ServiceAccount
  name: stress-viewer
  namespace: ${STRESS_NS}
roleRef:
  kind: Role
  name: stress-viewer-role
  apiGroup: rbac.authorization.k8s.io
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: stress-web-user-role
  namespace: ${STRESS_NS}
rules:
- apiGroups: ["kubeadp.io"]
  resources: ["jobs", "cronjobs", "agents", "agenttemplates", "agentsessions", "projects"]
  verbs: ["get", "list", "watch", "create", "update", "patch", "delete"]
- apiGroups: ["kubeadp.io"]
  resources: ["jobs/stop", "jobs/logs", "jobs/retry", "jobs/kill", "jobs/interrupt", "jobs/pause", "jobs/resume", "jobs/message", "jobs/compact", "jobs/fork", "jobs/revert", "jobs/unrevert", "jobs/commit", "jobs/discard", "jobs/review", "jobs/clean", "cronjobs/trigger", "cronjobs/suspend", "cronjobs/resume", "agents/suspend", "agents/resume"]
  verbs: ["create", "update", "get"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: stress-web-user-rb
  namespace: ${STRESS_NS}
subjects:
- kind: ServiceAccount
  name: stress-web-user
  namespace: ${STRESS_NS}
roleRef:
  kind: Role
  name: stress-web-user-role
  apiGroup: rbac.authorization.k8s.io
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: stress-admin-role
  namespace: ${STRESS_NS}
rules:
- apiGroups: ["kubeadp.io"]
  resources: ["*", "*/*"]
  verbs: ["*"]
- apiGroups: [""]
  resources: ["configmaps"]
  verbs: ["get"]
- apiGroups: [""]
  resources: ["pods"]
  verbs: ["get", "list"]
- apiGroups: [""]
  resources: ["pods/log"]
  verbs: ["get"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: stress-admin-rb
  namespace: ${STRESS_NS}
subjects:
- kind: ServiceAccount
  name: stress-admin
  namespace: ${STRESS_NS}
roleRef:
  kind: Role
  name: stress-admin-role
  apiGroup: rbac.authorization.k8s.io
EOF

  # stress-admin is the fully-permitted matrix caller. Cluster-scoped list/get
  # routes (e.g. GET /api/v1/jobs, /api/v1/namespaces) evaluate a cluster-scoped
  # SAR, so the namespaced admin Role is not enough: bind a read-only cluster
  # role so an admin GET is never blocked by authorization.
  kctl apply -f - >/dev/null <<EOF
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: kubeadp-stress-admin-cluster
rules:
- apiGroups: ["kubeadp.io"]
  resources: ["*", "*/*"]
  verbs: ["get", "list", "watch"]
# The Roles pages read as the caller.
- apiGroups: ["rbac.authorization.k8s.io"]
  resources: ["roles", "clusterroles"]
  verbs: ["get", "list"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: kubeadp-stress-admin-cluster
subjects:
- kind: ServiceAccount
  name: stress-admin
  namespace: ${STRESS_NS}
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: kubeadp-stress-admin-cluster
EOF

  ROLE_TOKENS[none]=""
  ROLE_TOKENS[garbage]="invalid.garbage.token"
  ROLE_TOKENS[viewer]="$(kctl -n "$STRESS_NS" create token stress-viewer --duration=4h)"
  ROLE_TOKENS[web-user]="$(kctl -n "$STRESS_NS" create token stress-web-user --duration=4h)"
  ROLE_TOKENS[admin]="$(kctl -n "$STRESS_NS" create token stress-admin --duration=4h)"
  ROLE_TOKENS[no-perm]="$(kctl -n "$STRESS_NS" create token stress-none --duration=4h)"
}

# rest_call <role> <method> <path> [body] [extra_header...]
rest_call() {
  local role="$1" method="$2" path="$3" body="${4:-}"
  shift 3 || true
  [[ $# -gt 0 ]] && shift || true

  local token="${ROLE_TOKENS[$role]:-}"
  local url="${STRESS_BASE_URL}${path}"

  if [[ "$STRESS_DRY_RUN" == "1" ]]; then
    printf 'DRY-RUN curl -X %s %s (role=%s)\n' "$method" "$url" "$role" >> "$DRY_RUN_LOG"
    REST_STATUS="200"
    REST_BODY='{"ok":true}'
    return 0
  fi

  local tmp_body
  tmp_body="$(mktemp)"
  local curl_args=(-sS -o "$tmp_body" -w '%{http_code}' -X "$method" "$url" -H "Content-Type: application/json")
  if [[ -n "$token" ]]; then
    curl_args+=(-H "Authorization: Bearer ${token}")
  fi
  local h
  for h in "$@"; do
    curl_args+=(-H "$h")
  done
  if [[ -n "$body" ]]; then
    curl_args+=(-d "$body")
  fi

  REST_STATUS="$(curl "${curl_args[@]}" </dev/null || echo "000")"
  REST_BODY="$(cat "$tmp_body")"
  rm -f "$tmp_body"
}
