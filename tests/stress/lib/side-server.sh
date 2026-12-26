#!/usr/bin/env bash
# A second kubeadp server in the namespace of the suite, with a certificate and
# an identity provider of its own. The cases that need HTTPS or a provider they
# may switch off use it instead of the server under test, which other people use.

SIDE_SERVER="stress-side-server"
SIDE_OIDC="stress-side-oidc"
SIDE_OIDC_CLIENT="kubeadp-stress"
SIDE_TLS_SECRET="stress-side-tls"

# side_issue_cert <dir>: a server certificate of the CA in <dir>.
side_issue_cert() {
  local dir="$1"
  cat > "${dir}/ext.cnf" <<EOF
subjectAltName=DNS:localhost,IP:127.0.0.1,DNS:${SIDE_SERVER}.${STRESS_NS}.svc,DNS:${SIDE_SERVER}.${STRESS_NS}.svc.cluster.local
EOF
  openssl req -new -newkey rsa:2048 -nodes -keyout "${dir}/tls.key" -subj "/CN=${SIDE_SERVER}" -out "${dir}/tls.csr" >/dev/null 2>&1 &&
    openssl x509 -req -in "${dir}/tls.csr" -CA "${dir}/ca.crt" -CAkey "${dir}/ca.key" -CAcreateserial \
      -out "${dir}/tls.crt" -days 2 -extfile "${dir}/ext.cnf" >/dev/null 2>&1 &&
    kctl -n "$STRESS_NS" create secret tls "$SIDE_TLS_SECRET" --cert="${dir}/tls.crt" --key="${dir}/tls.key" \
      --dry-run=client -o yaml | kctl -n "$STRESS_NS" apply -f - >/dev/null
}

_side_oidc_apply() {
  local dir="$1"
  openssl genrsa -traditional -out "${dir}/oidc.key" 2048 >/dev/null 2>&1 || return 1
  # The numbers of the key: version, n, e, d, ...
  openssl asn1parse -in "${dir}/oidc.key" | sed -n 's/.*INTEGER *://p' |
    jq -Rsc 'split("\n") | {n: .[1], e: .[2], d: .[3]}' > "${dir}/key.json" || return 1
  kctl -n "$STRESS_NS" create secret generic "$SIDE_OIDC" \
    --from-file=key.json="${dir}/key.json" --from-file=oidc.py="${SCRIPT_DIR}/mock-oidc/oidc.py" \
    --dry-run=client -o yaml | kctl -n "$STRESS_NS" apply -f - >/dev/null || return 1
  local image
  image="$(kctl -n "$STRESS_NS" get deploy mock-llm -o jsonpath='{.spec.template.spec.containers[0].image}')"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: v1
kind: Service
metadata: { name: ${SIDE_OIDC}, namespace: ${STRESS_NS} }
spec:
  selector: { app: ${SIDE_OIDC} }
  ports: [{ port: 8080, targetPort: 8080 }]
---
apiVersion: apps/v1
kind: Deployment
metadata: { name: ${SIDE_OIDC}, namespace: ${STRESS_NS} }
spec:
  replicas: 1
  selector: { matchLabels: { app: ${SIDE_OIDC} } }
  template:
    metadata: { labels: { app: ${SIDE_OIDC} } }
    spec:
      terminationGracePeriodSeconds: 0
      automountServiceAccountToken: false
      containers:
      - name: oidc
        image: ${image}
        command: ["python3", "/etc/oidc/oidc.py"]
        env:
        - { name: ISSUER, value: "http://${SIDE_OIDC}.${STRESS_NS}.svc.cluster.local:8080" }
        - { name: CLIENT_ID, value: "${SIDE_OIDC_CLIENT}" }
        ports: [{ containerPort: 8080 }]
        readinessProbe: { httpGet: { path: /.well-known/openid-configuration, port: 8080 }, periodSeconds: 2 }
        resources:
          requests: { cpu: 10m, memory: 32Mi }
          limits: { cpu: 200m, memory: 128Mi }
        volumeMounts: [{ name: files, mountPath: /etc/oidc }]
      volumes: [{ name: files, secret: { secretName: ${SIDE_OIDC} } }]
EOF
  wait_pod_ready "app=${SIDE_OIDC}" 120
}

# use_side_server <dir>: starts the server and points the variables of the suite
# to it. The caller declares them local with their own values, so that they come
# back when it returns, and runs cleanup_run:
#   local STRESS_BASE_URL="$STRESS_BASE_URL" STRESS_SERVER_SVC="$STRESS_SERVER_SVC"
#   local STRESS_SERVER_DEPLOY="$STRESS_SERVER_DEPLOY" STRESS_OPERATOR_NS="$STRESS_OPERATOR_NS"
#   local -x CURL_CA_BUNDLE="${CURL_CA_BUNDLE:-}"
# <dir> then holds ca.crt and ca.key.
use_side_server() {
  local dir="$1" port deploy role
  ensure_mock_llm || return 1
  port="$(python3 -c 'import socket; s=socket.socket(); s.bind(("127.0.0.1",0)); print(s.getsockname()[1])')"
  deploy="$(kctl -n "$STRESS_OPERATOR_NS" get deploy "$STRESS_SERVER_DEPLOY" -o json)" || return 1
  role="$(jq -r .spec.template.spec.serviceAccountName <<<"$deploy")"

  cleanup_k8s deployment "$SIDE_SERVER" "$STRESS_NS"
  cleanup_k8s service "$SIDE_SERVER" "$STRESS_NS"
  cleanup_k8s deployment "$SIDE_OIDC" "$STRESS_NS"
  cleanup_k8s service "$SIDE_OIDC" "$STRESS_NS"
  cleanup_k8s secret "$SIDE_OIDC" "$STRESS_NS"
  cleanup_k8s secret "$SIDE_TLS_SECRET" "$STRESS_NS"
  cleanup_k8s rolebinding "$SIDE_OIDC" "$STRESS_NS"
  cleanup_register "kubectl delete clusterrolebinding kubeadp-stress-side-server --ignore-not-found >/dev/null 2>&1 || true"

  openssl req -x509 -newkey rsa:2048 -nodes -keyout "${dir}/ca.key" -out "${dir}/ca.crt" -days 2 \
    -subj "/CN=kubeadp-stress" >/dev/null 2>&1 || return 1
  side_issue_cert "$dir" || return 1
  _side_oidc_apply "$dir" || return 1

  # The deployed server with the rights of its account; only the login, the
  # certificate and the place differ.
  kctl apply -f - >/dev/null <<EOF || return 1
apiVersion: v1
kind: ServiceAccount
metadata: { name: ${SIDE_SERVER}, namespace: ${STRESS_NS} }
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata: { name: kubeadp-stress-side-server }
subjects: [{ kind: ServiceAccount, name: ${SIDE_SERVER}, namespace: ${STRESS_NS} }]
roleRef: { apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: ${role} }
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata: { name: ${SIDE_OIDC}, namespace: ${STRESS_NS} }
subjects: [{ apiGroup: rbac.authorization.k8s.io, kind: Group, name: "oidc:stress-admins" }]
roleRef: { apiGroup: rbac.authorization.k8s.io, kind: Role, name: stress-admin-role }
---
apiVersion: v1
kind: Service
metadata: { name: ${SIDE_SERVER}, namespace: ${STRESS_NS} }
spec:
  selector: { app: ${SIDE_SERVER} }
  ports: [{ port: 2746, targetPort: 2746 }]
EOF
  jq --arg name "$SIDE_SERVER" --arg ns "$STRESS_NS" --arg tls "$SIDE_TLS_SECRET" \
    --arg issuer "http://${SIDE_OIDC}.${STRESS_NS}.svc.cluster.local:8080" \
    --arg client "$SIDE_OIDC_CLIENT" --arg url "https://127.0.0.1:${port}" \
    --arg cookie "$(openssl rand -hex 32)" '
    ({app: $name, "app.kubernetes.io/name": "kubeadp", "app.kubernetes.io/component": "server"}) as $labels |
    {apiVersion, kind, metadata: {name: $name, namespace: $ns},
     spec: {replicas: 1, selector: {matchLabels: {app: $name}},
       template: {metadata: {labels: $labels}, spec: (.spec.template.spec
         | .serviceAccountName = $name | del(.serviceAccount, .affinity, .topologySpreadConstraints)
         | .volumes = [{name: "tls", secret: {secretName: $tls}}]
         | .containers = [.containers[0]
           | .args = ([.args[] | select(test("^--(oidc|tls)-") | not)]
               + ["--tls-cert=/etc/kubeadp-tls/tls.crt", "--tls-key=/etc/kubeadp-tls/tls.key",
                  "--oidc-issuer=" + $issuer, "--oidc-client-id=" + $client,
                  "--oidc-redirect-url=" + $url + "/auth/callback"])
           | .env = ([.env[]? | select(.name | startswith("KUBEADP_OIDC_") | not)]
               + [{name: "KUBEADP_OIDC_COOKIE_SECRET", value: $cookie}])
           | .volumeMounts = [{name: "tls", mountPath: "/etc/kubeadp-tls", readOnly: true}]
           | .livenessProbe.httpGet.scheme = "HTTPS" | .readinessProbe.httpGet.scheme = "HTTPS"])}}}' \
    <<<"$deploy" | kctl -n "$STRESS_NS" apply -f - >/dev/null || return 1
  wait_pod_ready "app=${SIDE_SERVER}" 180 || return 1

  kubectl -n "$STRESS_NS" port-forward "svc/${SIDE_SERVER}" "${port}:2746" >/dev/null 2>&1 &
  cleanup_register "kill $! 2>/dev/null || true"
  STRESS_BASE_URL="https://127.0.0.1:${port}"
  STRESS_SERVER_DEPLOY="$SIDE_SERVER"
  STRESS_SERVER_SVC="$SIDE_SERVER"
  STRESS_OPERATOR_NS="$STRESS_NS"
  CURL_CA_BUNDLE="${dir}/ca.crt"
  poll_until 30 1 "the side server answers over HTTPS" curl -sf -o /dev/null "${STRESS_BASE_URL}/healthz"
}

# side_id_token: an ID token of the provider for a user of the group stress-admins.
side_id_token() {
  local pod
  pod="$(kctl -n "$STRESS_NS" get pods -l "app=${SIDE_OIDC}" -o jsonpath='{.items[0].metadata.name}')"
  kctl -n "$STRESS_NS" exec "$pod" -- python3 -c '
import json, urllib.request
r = urllib.request.urlopen("http://127.0.0.1:8080/token", data=b"grant_type=password&username=stress-user")
print(json.load(r)["id_token"])'
}
