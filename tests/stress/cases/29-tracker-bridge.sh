#!/usr/bin/env bash
# End-to-end stress case for the task-tracker bridge using the operator image
# and an in-namespace fake Vikunja server (python:3.12-slim, same image as mock-llm).

case_tracker_01_bridge_roundtrip() {
  # Verify tracker-bridge signature check, author filter, idempotent assignment, comment actionRequest, and Completed write-back
  local ns="${STRESS_NS}"
  local sys_ns="${KUBEADP_SYSTEM_NS:-kubeadp-system}"
  local fake_name="fake-tracker"
  local bridge_name="tracker-bridge-stress"
  local client_pod="tracker-client-$$"
  local secret="stress-webhook-secret"
  local token="stress-bot-token"
  local job_name="tracker-stress-worker-42"

  local op_image
  op_image="$(kctl -n "$sys_ns" get deploy -l "app.kubernetes.io/component=controller" -o jsonpath='{.items[0].spec.template.spec.containers[0].image}' 2>/dev/null || true)"
  if [[ -z "$op_image" ]]; then
    fail_case "operator image from controller Deployment in ${sys_ns}" "empty" "case_tracker_01_bridge_roundtrip"
    return 1
  fi

  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s pod "$client_pod" "$ns"
  cleanup_k8s jobs.kubeadp.io "$job_name" "$ns"
  cleanup_k8s deployment "$bridge_name" "$ns"
  cleanup_k8s service "$bridge_name" "$ns"
  cleanup_k8s rolebinding "$bridge_name" "$ns"
  cleanup_k8s role "$bridge_name" "$ns"
  cleanup_k8s serviceaccount "$bridge_name" "$ns"
  cleanup_k8s configmap "${bridge_name}-config" "$ns"
  cleanup_k8s secret "${bridge_name}-secrets" "$ns"
  cleanup_k8s deployment "$fake_name" "$ns"
  cleanup_k8s service "$fake_name" "$ns"
  cleanup_k8s configmap "${fake_name}-script" "$ns"

  kctl -n "$ns" apply -f - >/dev/null <<EOF
apiVersion: v1
kind: ServiceAccount
metadata:
  name: ${bridge_name}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: ${bridge_name}
rules:
- apiGroups: ["kubeadp.io"]
  resources: ["jobs"]
  verbs: ["get", "list", "watch", "create", "update", "patch"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: ${bridge_name}
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: ${bridge_name}
subjects:
- kind: ServiceAccount
  name: ${bridge_name}
  namespace: ${ns}
---
apiVersion: v1
kind: Secret
metadata:
  name: ${bridge_name}-secrets
stringData:
  webhook-secret: "${secret}"
  bot-token: "${token}"
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: ${bridge_name}-config
data:
  config.yaml: |
    tracker:
      type: vikunja
      url: http://${fake_name}.${ns}.svc.cluster.local:8080
    allowedAuthors:
      - alice
    agents:
      - user: bot-worker
        namespace: ${ns}
        agent: stress-worker
        project: stress-worker
        model: mock/mock-model
        tokenFile: /etc/kubeadp-tracker/secrets/bot-token
    labels:
      inProgress: in-progress
      review: review
      failed: failed
    webhookSecretFile: /etc/kubeadp-tracker/secrets/webhook-secret
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: ${fake_name}-script
data:
  fake.py: |
    import json
    from http.server import BaseHTTPRequestHandler, HTTPServer

    COMMENTS = []
    LABELS = {"in-progress": 1, "review": 2, "failed": 3}
    TASK = {"id": 42, "title": "Stress task", "description": "<p>Run check</p>", "labels": []}

    class Handler(BaseHTTPRequestHandler):
        def _json(self, code, obj):
            body = json.dumps(obj).encode()
            self.send_response(code)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)
        def do_GET(self):
            if self.path == "/api/v1/tasks/42":
                return self._json(200, TASK)
            if self.path.startswith("/api/v1/labels"):
                return self._json(200, [{"id": v, "title": k} for k, v in LABELS.items()])
            if self.path == "/_state":
                return self._json(200, {"comments": COMMENTS, "labels": [l["title"] for l in TASK["labels"]]})
            self.send_response(404); self.end_headers()
        def do_PUT(self):
            length = int(self.headers.get("Content-Length", "0"))
            data = json.loads(self.rfile.read(length) or b"{}")
            if self.path == "/api/v1/tasks/42/comments":
                COMMENTS.append(data.get("comment", ""))
                return self._json(201, {"ok": True})
            if self.path == "/api/v1/tasks/42/labels":
                lid = data.get("label_id")
                for k, v in LABELS.items():
                    if v == lid and all(l["id"] != lid for l in TASK["labels"]):
                        TASK["labels"].append({"id": v, "title": k})
                return self._json(201, {"ok": True})
            self.send_response(404); self.end_headers()
        def do_DELETE(self):
            if self.path.startswith("/api/v1/tasks/42/labels/"):
                lid = int(self.path.rsplit("/", 1)[-1])
                TASK["labels"] = [l for l in TASK["labels"] if l["id"] != lid]
                return self._json(200, {"ok": True})
            self.send_response(404); self.end_headers()

    HTTPServer(("0.0.0.0", 8080), Handler).serve_forever()
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: ${fake_name}
  labels:
    app: ${fake_name}
spec:
  replicas: 1
  selector:
    matchLabels:
      app: ${fake_name}
  template:
    metadata:
      labels:
        app: ${fake_name}
    spec:
      containers:
      - name: fake
        image: python:3.12-slim
        command: ["python3", "/app/fake.py"]
        ports:
        - containerPort: 8080
        resources:
          requests:
            cpu: 25m
            memory: 32Mi
          limits:
            cpu: 100m
            memory: 128Mi
        readinessProbe:
          tcpSocket:
            port: 8080
          initialDelaySeconds: 2
          periodSeconds: 3
        volumeMounts:
        - name: script
          mountPath: /app
      volumes:
      - name: script
        configMap:
          name: ${fake_name}-script
---
apiVersion: v1
kind: Service
metadata:
  name: ${fake_name}
spec:
  ports:
  - port: 8080
    targetPort: 8080
  selector:
    app: ${fake_name}
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: ${bridge_name}
  labels:
    app: ${bridge_name}
spec:
  replicas: 1
  strategy:
    type: Recreate
  selector:
    matchLabels:
      app: ${bridge_name}
  template:
    metadata:
      labels:
        app: ${bridge_name}
    spec:
      serviceAccountName: ${bridge_name}
      securityContext:
        runAsNonRoot: true
        seccompProfile:
          type: RuntimeDefault
      containers:
      - name: tracker-bridge
        image: ${op_image}
        imagePullPolicy: IfNotPresent
        command: ["/kubeadp", "tracker-bridge"]
        args:
        - --config=/etc/kubeadp-tracker/config/config.yaml
        - --address=:8090
        - --http-timeout=10s
        - --health-probe-bind-address=:8081
        securityContext:
          allowPrivilegeEscalation: false
          readOnlyRootFilesystem: true
          capabilities:
            drop: ["ALL"]
        ports:
        - containerPort: 8090
          name: http
        - containerPort: 8081
          name: probe
        livenessProbe:
          httpGet:
            path: /healthz
            port: probe
          initialDelaySeconds: 2
          periodSeconds: 5
        readinessProbe:
          httpGet:
            path: /readyz
            port: probe
          initialDelaySeconds: 2
          periodSeconds: 3
        resources:
          requests:
            cpu: 50m
            memory: 64Mi
          limits:
            cpu: 200m
            memory: 128Mi
        volumeMounts:
        - name: config
          mountPath: /etc/kubeadp-tracker/config
          readOnly: true
        - name: secrets
          mountPath: /etc/kubeadp-tracker/secrets
          readOnly: true
      volumes:
      - name: config
        configMap:
          name: ${bridge_name}-config
      - name: secrets
        secret:
          secretName: ${bridge_name}-secrets
---
apiVersion: v1
kind: Service
metadata:
  name: ${bridge_name}
spec:
  ports:
  - port: 8090
    targetPort: http
    name: http
  selector:
    app: ${bridge_name}
EOF

  wait_pod_ready "app=${fake_name}" 90 || return 1
  wait_pod_ready "app=${bridge_name}" 90 || return 1

  local bridge_url="http://${bridge_name}.${ns}.svc.cluster.local:8090/webhook"

  # Run webhook checks from inside the cluster using python:3.12-slim.
  local output
  output="$(kctl -n "$ns" run "$client_pod" --rm -i --restart=Never --image=python:3.12-slim \
    --env="BRIDGE_URL=${bridge_url}" --env="SECRET=${secret}" --command -- python3 -c '
import hashlib, hmac, json, os, urllib.error, urllib.request
url = os.environ["BRIDGE_URL"]
secret = os.environ["SECRET"].encode()
def post(body, sig):
    data = json.dumps(body).encode()
    if sig is None:
        sig = hmac.new(secret, data, hashlib.sha256).hexdigest()
    req = urllib.request.Request(url, data=data, method="POST", headers={"X-Vikunja-Signature": sig})
    try:
        with urllib.request.urlopen(req, timeout=15) as r:
            return r.status
    except urllib.error.HTTPError as e:
        return e.code
assign_ok = {"event_name":"task.assignee.created","data":{"task":{"id":42},"doer":{"username":"alice"},"assignee":{"username":"bot-worker"}}}
assign_bad = {"event_name":"task.assignee.created","data":{"task":{"id":43},"doer":{"username":"mallory"},"assignee":{"username":"bot-worker"}}}
print("bad_sig=%d" % post(assign_ok, "deadbeef"))
print("unknown_author=%d" % post(assign_bad, None))
print("assign_1=%d" % post(assign_ok, None))
print("assign_2=%d" % post(assign_ok, None))
comment_ok = {"event_name":"task.comment.created","data":{"task":{"id":42},"doer":{"username":"alice"},"comment":{"id":501,"comment":"follow up"}}}
print("comment_1=%d" % post(comment_ok, None))
')"

  assert_contains "$output" "bad_sig=401" "bad signature must return 401" || return 1
  assert_contains "$output" "unknown_author=200" "unknown author returns 200 (ignored)" || return 1
  assert_contains "$output" "assign_1=200" "first assignment returns 200" || return 1
  assert_contains "$output" "assign_2=200" "duplicate assignment returns 200" || return 1
  assert_contains "$output" "comment_1=200" "comment webhook returns 200" || return 1

  local job_count
  job_count="$(kctl -n "$ns" get jobs.kubeadp.io -o json | jq '[.items[] | select(.metadata.annotations["kubeadp.io/tracker-task"] == "42")] | length')"
  assert_eq "1" "$job_count" "exactly one Job created for task 42" || return 1

  local bad_job_count
  bad_job_count="$(kctl -n "$ns" get jobs.kubeadp.io -o json | jq '[.items[] | select(.metadata.annotations["kubeadp.io/tracker-task"] == "43")] | length')"
  assert_eq "0" "$bad_job_count" "no Job created for unknown author" || return 1

  local tracker_url
  tracker_url="$(kctl -n "$ns" get jobs.kubeadp.io "$job_name" -o jsonpath='{.metadata.annotations.kubeadp\.io/tracker-url}')"
  assert_contains "$tracker_url" "/tasks/42" "tracker-url annotation set on created Job" || return 1

  local action_count
  action_count="$(kctl -n "$ns" get jobs.kubeadp.io "$job_name" -o json | jq '.spec.actionRequests | length')"
  assert_eq "1" "$action_count" "comment created exactly one actionRequest" || return 1

  # Transition Job to Completed and verify write-back comment + review label.
  kctl -n "$ns" patch jobs.kubeadp.io "$job_name" --subresource=status --type=merge \
    -p '{"status":{"phase":"Completed","worker":{"status":"done","result":"All checks passed"}}}' >/dev/null

  # Read inside the tracker pod: `kubectl run --rm` adds its own line to the output.
  _tracker_state() {
    kctl -n "$ns" exec "deploy/${fake_name}" -- python3 -c '
import urllib.request
print(urllib.request.urlopen("http://127.0.0.1:8080/_state", timeout=10).read().decode())'
  }
  _check_tracker_completed() {
    _tracker_state 2>/dev/null | jq -e '([.comments[] | select(contains("Completed"))] | length) == 1 and (.labels | index("review") != null)'
  }
  poll_until 60 3 "fake tracker received Completed comment and review label" _check_tracker_completed || {
    CASE_FAIL_REASON="${CASE_FAIL_REASON} | tracker state: $(_tracker_state 2>&1 | head -c 600)"
    return 1
  }
}
