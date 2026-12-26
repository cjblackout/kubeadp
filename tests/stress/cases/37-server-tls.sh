#!/usr/bin/env bash
# Area: Server TLS rendering and live verification (console, REST, CLI, agent,
# wrong-CA refusal, and certificate renewal without server pod restart).
#
# Coverage note:
#   - 24-helm-lifecycle.sh renders only preflight/pre-delete hooks.
#   - No existing stress case verifies server.tls.secretName rendering or live
#     HTTPS behavior across console, REST, kubeadp-cli, agent pods, wrong CA
#     rejection, and certificate renewal without restart.

# Helm template renders HTTPS server, HTTPS service port, HTTPS probes, TLS
# secret mount, and controller --server-ca-secret when server.tls.secretName is set.
# Red if any TLS template branch regresses to HTTP or drops the CA wiring.
case_tls_01_chart_renders_tls_wiring() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local chart_dir="${CHART_DIR:-${REPO_ROOT}/charts/kubeadp}"
  if [[ ! -d "$chart_dir" ]]; then
    CASE_FAIL_REASON="SKIPPED-BECAUSE(chart directory ${chart_dir} not found)"
    return 42
  fi
  if ! command -v helm >/dev/null 2>&1; then
    CASE_FAIL_REASON="SKIPPED-BECAUSE(helm not installed)"
    return 42
  fi
  local rendered
  rendered="$(helm template tls-check "$chart_dir" -n kubeadp-system \
    --set server.enabled=true \
    --set server.tls.secretName=kubeadp-server-tls \
    --set server.tls.caSecretName=kubeadp-server-ca \
    --show-only templates/server/deployment.yaml \
    --show-only templates/server/service.yaml \
    --show-only templates/controller/deployment.yaml)" || {
    fail_case "helm template renders TLS manifests" "failed" "helm template tls-check"
    return 1
  }
  assert_contains "$rendered" "name: https" "server deployment/service exposes https port" || return 1
  assert_contains "$rendered" "secretName: kubeadp-server-tls" "server deployment mounts TLS secret" || return 1
  assert_contains "$rendered" "--server-ca-secret=kubeadp-server-ca" "controller receives server CA secret flag" || return 1
}

# Console, REST API, kubeadp-cli, and kubeadp-agent all reach the TLS server
# when using the right CA, and a wrong CA is refused with a clear TLS error.
# Red if TLS is broken, KUBEADP_SERVER_CA_FILE is ignored, or bad CA is accepted.
case_tls_02_clients_reach_tls_and_wrong_ca_refused() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local STRESS_BASE_URL="$STRESS_BASE_URL" STRESS_SERVER_SVC="$STRESS_SERVER_SVC"
  local STRESS_SERVER_DEPLOY="$STRESS_SERVER_DEPLOY" STRESS_OPERATOR_NS="$STRESS_OPERATOR_NS"
  local -x CURL_CA_BUNDLE="${CURL_CA_BUNDLE:-}"
  local side_dir
  side_dir="$(mktemp -d)"
  cleanup_init
  trap cleanup_run RETURN
  cleanup_register "rm -rf '${side_dir}'"
  use_side_server "$side_dir" || return 1
  local ca_file="${side_dir}/ca.crt" tmp_dir="$side_dir" wrong_ca wrong_key

  # 1. Console root responds over HTTPS with valid CA.
  local console_code
  console_code="$(curl -sS --cacert "$ca_file" -o /dev/null -w '%{http_code}' "${STRESS_BASE_URL}/" 2>/dev/null || echo "000")"
  assert_eq "200" "$console_code" "console GET / succeeds over HTTPS with valid CA" || return 1

  # 2. REST API responds over HTTPS with valid CA.
  rest_call admin GET "/api/v1/info"
  assert_http_status "200" "REST GET /api/v1/info succeeds over HTTPS with valid CA" || return 1

  # 3. kubeadp-cli reaches server with KUBEADP_SERVER_CA_FILE set.
  local cli_bin="${KUBEADP_CLI_BIN:-kubeadp-cli}"
  if command -v "$cli_bin" >/dev/null 2>&1; then
    local cli_out
    cli_out="$(KUBEADP_SERVER="$STRESS_BASE_URL" KUBEADP_TOKEN="${ROLE_TOKENS[admin]}" \
      KUBEADP_SERVER_CA_FILE="$ca_file" "$cli_bin" get agents -n "$STRESS_NS" 2>&1)" || {
      fail_case "kubeadp-cli reaches HTTPS server with valid CA" "$cli_out" "cli get agents"
      return 1
    }
  fi

  # 4. A pod of an agent reaches it by its cluster address with the certificate.
  ensure_worker_agent "stress-worker" && wait_agent_ready "stress-worker" 180 || return 1
  # The address of the new Service reaches the node of the agent a little later.
  _tls_agent_reads_policy() {
    agent_answer="$(kctl -n "$STRESS_NS" exec deploy/stress-worker-server -c kubeadp-agent -- \
      sh -c 'f=$(mktemp); printf "%s\n" "$2" > "$f"; curl -sS -m 10 --cacert "$f" -o /dev/null -w "%{http_code}" -H "Authorization: Bearer $(cat /var/run/secrets/kubeadp/mesh/token)" "$1/api/v1/a2a/v1/policy" 2>&1; rm -f "$f"' \
      sh "$(server_url_in_cluster)" "$(cat "$ca_file")" 2>/dev/null || true)"
    [[ "$agent_answer" == "200" ]]
  }
  local agent_answer=""
  poll_until 60 2 "an agent reads its policy over HTTPS" _tls_agent_reads_policy || {
    fail_case "200" "$agent_answer" "an agent reads its policy over HTTPS"
    return 1
  }

  # 5. A wrong CA certificate must be refused with a clear TLS/certificate error.
  if ! command -v openssl >/dev/null 2>&1; then
    CASE_FAIL_REASON="SKIPPED-BECAUSE(openssl not installed to generate wrong CA)"
    return 42
  fi
  wrong_ca="${tmp_dir}/wrong-ca.crt"
  wrong_key="${tmp_dir}/wrong-ca.key"
  openssl req -x509 -newkey rsa:2048 -nodes -keyout "$wrong_key" -out "$wrong_ca" \
    -days 1 -subj "/CN=kubeadp-wrong-ca" >/dev/null 2>&1 || return 1

  local bad_err bad_rc=0
  bad_err="$(curl -sS --cacert "$wrong_ca" "${STRESS_BASE_URL}/api/v1/info" 2>&1)" || bad_rc=$?
  assert_ne "0" "$bad_rc" "wrong CA must be refused by curl" || return 1
  assert_contains "$(printf '%s' "$bad_err" | tr '[:upper:]' '[:lower:]')" "certificate" \
    "wrong CA error clearly mentions certificate verification" || return 1
}

# Renewing the server TLS certificate in its Secret takes effect without
# restarting the kubeadp-server pod.
# Red if the server loads tls.crt/tls.key only at startup instead of reloading.
case_tls_03_renewed_cert_used_without_restart() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local STRESS_BASE_URL="$STRESS_BASE_URL" STRESS_SERVER_SVC="$STRESS_SERVER_SVC"
  local STRESS_SERVER_DEPLOY="$STRESS_SERVER_DEPLOY" STRESS_OPERATOR_NS="$STRESS_OPERATOR_NS"
  local -x CURL_CA_BUNDLE="${CURL_CA_BUNDLE:-}"
  local side_dir
  side_dir="$(mktemp -d)"
  cleanup_init
  trap cleanup_run RETURN
  cleanup_register "rm -rf '${side_dir}'"
  use_side_server "$side_dir" || return 1
  local serial_before uid_before
  # A tunnel of its own for every look: the way openssl ends a connection can
  # end the port-forward with it.
  _tls_served_serial() {
    local port pid
    port="$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1])')"
    kubectl -n "$STRESS_NS" port-forward "svc/${SIDE_SERVER}" "${port}:2746" >/dev/null 2>&1 &
    pid=$!
    sleep 2
    echo | timeout 10 openssl s_client -connect "127.0.0.1:${port}" -servername localhost 2>/dev/null |
      openssl x509 -noout -serial 2>/dev/null || true
    kill "$pid" 2>/dev/null || true
    wait "$pid" 2>/dev/null || true
  }
  uid_before="$(kctl -n "$STRESS_OPERATOR_NS" get pods -l "app=${SIDE_SERVER}" \
    -o jsonpath='{.items[0].metadata.uid}' 2>/dev/null || true)"
  serial_before="$(_tls_served_serial)"
  [[ -n "$serial_before" ]] || { fail_case "read current TLS cert serial" "(empty)" "openssl s_client to ${SIDE_SERVER}"; return 1; }

  side_issue_cert "$side_dir" || return 1

  _tls_serial_changed() {
    local now
    now="$(_tls_served_serial)"
    [[ -n "$now" && "$now" != "$serial_before" ]]
  }
  poll_until 240 3 "kubeadp-server serves renewed TLS certificate" _tls_serial_changed || return 1

  local uid_after
  uid_after="$(kctl -n "$STRESS_OPERATOR_NS" get pods -l "app=${SIDE_SERVER}" \
    -o jsonpath='{.items[0].metadata.uid}' 2>/dev/null || true)"
  assert_eq "$uid_before" "$uid_after" "kubeadp-server pod did not restart on certificate renewal" || return 1
}
