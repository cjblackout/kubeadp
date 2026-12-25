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
  if [[ "$STRESS_BASE_URL" != https://* ]]; then
    CASE_FAIL_REASON="SKIPPED-BECAUSE(server under test is not serving HTTPS: ${STRESS_BASE_URL})"
    return 42
  fi
  local ca_file="${STRESS_SERVER_CA:-}"
  if [[ -z "$ca_file" || ! -f "$ca_file" ]]; then
    CASE_FAIL_REASON="SKIPPED-BECAUSE(STRESS_SERVER_CA file not set for HTTPS server)"
    return 42
  fi

  local tmp_dir wrong_ca wrong_key
  tmp_dir="$(mktemp -d)"
  cleanup_init
  trap cleanup_run RETURN
  cleanup_register "rm -rf '${tmp_dir}'"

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

  # 4. Agent pod reaches the HTTPS server using its mounted KUBEADP_SERVER_CA_FILE.
  ensure_mock_llm && ensure_worker_agent "stress-worker" || return $?
  local pod agent_code
  pod="$(kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=stress-worker" -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || true)"
  [[ -n "$pod" ]] || { fail_case "stress-worker pod found" "(empty)" "get pod"; return 1; }
  agent_code="$(kctl -n "$STRESS_NS" exec "$pod" -- sh -c \
    'test -n "${KUBEADP_SERVER_CA_FILE:-}" && test -n "${KUBEADP_A2A_OPERATOR_URL:-}" && curl -sS --cacert "$KUBEADP_SERVER_CA_FILE" -o /dev/null -w "%{http_code}" -H "Authorization: Bearer $(cat /var/run/secrets/kubeadp/mesh/token)" "${KUBEADP_A2A_OPERATOR_URL%/}/api/v1/a2a/v1/policy"' \
    2>/dev/null || echo "000")"
  if [[ "$agent_code" == "000" ]]; then
    fail_case "agent pod reaches HTTPS server with KUBEADP_SERVER_CA_FILE" "HTTP 000" "exec curl from stress-worker"
    return 1
  fi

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
  if [[ "$STRESS_BASE_URL" != https://* ]]; then
    CASE_FAIL_REASON="SKIPPED-BECAUSE(server under test is not serving HTTPS: ${STRESS_BASE_URL})"
    return 42
  fi
  local secret_name="${STRESS_TLS_SECRET:-}" secret_ns="${STRESS_TLS_SECRET_NS:-$STRESS_NS}"
  local ca_key="${STRESS_TLS_CA_KEY:-}" ca_cert="${STRESS_SERVER_CA:-}"
  if [[ -z "$secret_name" || -z "$ca_key" || -z "$ca_cert" ]]; then
    CASE_FAIL_REASON="SKIPPED-BECAUSE(STRESS_TLS_SECRET, STRESS_TLS_CA_KEY, STRESS_SERVER_CA required for live renewal)"
    return 42
  fi
  if [[ "$secret_ns" != "$STRESS_NS" ]]; then
    CASE_FAIL_REASON="SKIPPED-BECAUSE(STRESS_TLS_SECRET_NS must equal ${STRESS_NS} to respect kctl namespace guard)"
    return 42
  fi

  local hostport serial_before uid_before tmp_dir
  hostport="${STRESS_BASE_URL#https://}"
  hostport="${hostport%%/*}"
  uid_before="$(kctl -n "$STRESS_OPERATOR_NS" get pods -l 'app.kubernetes.io/name=kubeadp,app.kubernetes.io/component=server' \
    -o jsonpath='{.items[0].metadata.uid}' 2>/dev/null || true)"
  serial_before="$(echo | openssl s_client -connect "$hostport" -servername "${hostport%%:*}" 2>/dev/null | openssl x509 -noout -serial 2>/dev/null || true)"
  [[ -n "$serial_before" ]] || { fail_case "read current TLS cert serial" "(empty)" "openssl s_client ${hostport}"; return 1; }

  tmp_dir="$(mktemp -d)"
  cleanup_init
  trap cleanup_run RETURN
  cleanup_register "rm -rf '${tmp_dir}'"

  # Issue a new leaf cert signed by the same CA covering the server Service DNS and localhost.
  cat > "${tmp_dir}/ext.cnf" <<EOF
subjectAltName=DNS:localhost,IP:127.0.0.1,DNS:${STRESS_SERVER_SVC}.${STRESS_OPERATOR_NS}.svc,DNS:${STRESS_SERVER_SVC}.${STRESS_OPERATOR_NS}.svc.cluster.local
EOF
  openssl genrsa -out "${tmp_dir}/tls.key" 2048 >/dev/null 2>&1 || return 1
  openssl req -new -key "${tmp_dir}/tls.key" -subj "/CN=${STRESS_SERVER_SVC}.${STRESS_OPERATOR_NS}.svc" -out "${tmp_dir}/tls.csr" >/dev/null 2>&1 || return 1
  openssl x509 -req -in "${tmp_dir}/tls.csr" -CA "$ca_cert" -CAkey "$ca_key" -CAcreateserial \
    -out "${tmp_dir}/tls.crt" -days 7 -extfile "${tmp_dir}/ext.cnf" >/dev/null 2>&1 || return 1

  kctl -n "$secret_ns" create secret tls "$secret_name" \
    --cert="${tmp_dir}/tls.crt" --key="${tmp_dir}/tls.key" \
    --dry-run=client -o yaml | kctl -n "$secret_ns" apply -f - >/dev/null || return 1

  _tls_serial_changed() {
    local now
    now="$(echo | openssl s_client -connect "$hostport" -servername "${hostport%%:*}" 2>/dev/null | openssl x509 -noout -serial 2>/dev/null || true)"
    [[ -n "$now" && "$now" != "$serial_before" ]]
  }
  poll_until 120 3 "kubeadp-server serves renewed TLS certificate" _tls_serial_changed || return 1

  local uid_after
  uid_after="$(kctl -n "$STRESS_OPERATOR_NS" get pods -l 'app.kubernetes.io/name=kubeadp,app.kubernetes.io/component=server' \
    -o jsonpath='{.items[0].metadata.uid}' 2>/dev/null || true)"
  assert_eq "$uid_before" "$uid_after" "kubeadp-server pod did not restart on certificate renewal" || return 1
}
