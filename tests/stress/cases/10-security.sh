#!/usr/bin/env bash
# Area J: Security (sandbox env deny-list, no K8s API access from agent pods, pod security contexts, RBAC least privilege)

# Verify Job sandbox environment does not expose KUBEADP_API_TOKEN or KUBEADP_GIT_*
case_security_01_sandbox_env_denylist() {
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s jobs.kubeadp.io stress-job-env-check "$STRESS_NS"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-job-env-check
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-worker
  project: stress-worker
  model: mock/mock-model
  description: 'RUN: env | grep -E "KUBEADP_API_TOKEN|KUBEADP_GIT_" || echo ENV_CLEAN'
EOF
  wait_job_phase "stress-job-env-check" "Completed" 90 || return 1
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/stress-job-env-check/job-log"
    assert_http_status "200" "GET stress-job-env-check job-log" || return 1
    if grep -qE "KUBEADP_(API_TOKEN|GIT_[A-Z0-9_]*)=" <<<"$REST_BODY"; then
      fail_case "no denied env vars in job log" "found denied env var" "stress-job-env-check"
      return 1
    fi
    # The probe's clean marker must actually be in the log, otherwise the
    # negative grep above passes vacuously on an empty log.
    assert_contains "$REST_BODY" "ENV_CLEAN" "job log carries the env probe output" || return 1
  fi
}

# Verify agent pod has no projected serviceaccount token volume
case_security_02_pod_security_and_rbac() {
  require_agent_ready "stress-worker" || return $?
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    local pod vols
    pod="$(kctl -n "$STRESS_NS" get pods -l "kubeadp.io/agent=stress-worker" -o jsonpath='{.items[0].metadata.name}' 2>/dev/null || echo "")"
    assert_ne "" "$pod" "stress-worker pod exists" || return 1
    vols="$(kctl -n "$STRESS_NS" get pod "$pod" -o jsonpath='{.spec.volumes[*].name}' 2>/dev/null || echo "")"
    assert_not_contains "$vols" "kube-api-access" "Agent pod must not mount kube-api-access token volume" || return 1
  fi
}

# Verify a Job with spec.access gets a per-run ServiceAccount and its bindings
# are reconciled into status.access, and that the access/roles endpoint lists
# grantable roles for an admin caller.
case_security_03_run_access_granted() {
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s jobs.kubeadp.io stress-job-access "$STRESS_NS"
  cleanup_k8s role stress-access-role "$STRESS_NS"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: stress-access-role
  namespace: ${STRESS_NS}
rules:
  - apiGroups: [""]
    resources: ["configmaps"]
    verbs: ["get", "list"]
EOF
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-job-access
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-worker
  project: stress-worker
  model: mock/mock-model
  access:
    roles:
      - kind: Role
        name: stress-access-role
        namespace: ${STRESS_NS}
EOF
  local i state
  for i in $(seq 1 30); do
    state="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-access -o jsonpath='{.status.access.bindings[0].state}' 2>/dev/null || echo "")"
    [[ -n "$state" ]] && break
    sleep 5
  done
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    assert_ne "" "$state" "status.access.bindings[0].state reconciled within 150s" || return 1
    # The access/roles endpoint must answer 200 for an admin caller and carry a
    # valid response shape; its grant policy decides the expected binding state.
    rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/access/roles"
    assert_http_status "200" "GET access/roles admin" || return 1
    assert_jq "$REST_BODY" '.roles | type == "array"' "access/roles response carries a roles array" || return 1
    local grant_any
    grant_any="$(jq -r '.operatorGrantAny // false' <<<"$REST_BODY" 2>/dev/null || echo false)"
    if [[ "$state" == "granted" ]]; then
      # The run's ServiceAccount must exist.
      kctl -n "$STRESS_NS" get serviceaccount "kubeadp-job-stress-job-access" >/dev/null 2>&1 || {
        fail_case "run access ServiceAccount created" "kubeadp-job-stress-job-access not found" "stress-job-access"
        return 1
      }
      # The managed binding carries owner identification (labels + annotations).
      local owner_uid rb_json
      owner_uid="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-access -o jsonpath='{.metadata.uid}' 2>/dev/null || true)"
      assert_ne "" "$owner_uid" "access Job has a UID" || return 1
      rb_json="$(kctl -n "$STRESS_NS" get rolebinding -l "kubeadp.io/access-owner-uid=${owner_uid}" -o json 2>/dev/null || echo "")"
      assert_jq "$rb_json" '.items | length > 0' "managed RoleBinding labeled kubeadp.io/access-owner-uid" || return 1
      assert_jq "$rb_json" '[.items[] | select(.metadata.labels["kubeadp.io/access-owner-kind"] == "job")] | length > 0' "managed binding labeled kubeadp.io/access-owner-kind=job" || return 1
      assert_jq "$rb_json" '[.items[] | select(.metadata.annotations["kubeadp.io/access-owner-name"] == "stress-job-access")] | length > 0' "managed binding annotated kubeadp.io/access-owner-name" || return 1
      assert_jq "$rb_json" "[.items[] | select(.metadata.annotations[\"kubeadp.io/access-owner-namespace\"] == \"${STRESS_NS}\")] | length > 0" "managed binding annotated kubeadp.io/access-owner-namespace" || return 1
      cover_surface kubeadp_io_key kubeadp.io/access-owner-kind
      cover_surface kubeadp_io_key kubeadp.io/access-owner-uid
      cover_surface kubeadp_io_key kubeadp.io/access-owner-name
      cover_surface kubeadp_io_key kubeadp.io/access-owner-namespace
    elif [[ "$grant_any" == "true" ]]; then
      fail_case "binding granted under grantAny policy" "state='$state'" "stress-job-access"
      return 1
    else
      # Restrictive grant policy: the operator may not grant this Role, so the
      # binding must be refused with a recorded reason.
      assert_eq "refused" "$state" "binding refused under restrictive grant policy" || return 1
      local reason
      reason="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-access -o jsonpath='{.status.access.bindings[0].reason}' 2>/dev/null || echo "")"
      assert_ne "" "$reason" "refused binding records a reason" || return 1
    fi
  fi
}

# Verify a restricted ServiceAccount without bind permission cannot create a Job
# requesting a Role in spec.access.roles (enforced by ValidatingAdmissionPolicy).
case_security_04_run_access_requester_denied() {
  cleanup_init
  trap cleanup_run RETURN
  local sa="stress-no-bind-sa"
  cleanup_k8s serviceaccount "$sa" "$STRESS_NS"
  cleanup_k8s role "stress-no-bind-role" "$STRESS_NS"
  cleanup_k8s rolebinding "stress-no-bind-rb" "$STRESS_NS"
  cleanup_k8s role "stress-target-role" "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io "stress-job-denied" "$STRESS_NS"

  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: v1
kind: ServiceAccount
metadata:
  name: ${sa}
  namespace: ${STRESS_NS}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: stress-no-bind-role
  namespace: ${STRESS_NS}
rules:
  - apiGroups: ["kubeadp.io"]
    resources: ["jobs"]
    verbs: ["create", "get", "list"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: stress-no-bind-rb
  namespace: ${STRESS_NS}
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: stress-no-bind-role
subjects:
  - kind: ServiceAccount
    name: ${sa}
    namespace: ${STRESS_NS}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: stress-target-role
  namespace: ${STRESS_NS}
rules:
  - apiGroups: [""]
    resources: ["configmaps"]
    verbs: ["get"]
EOF

  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    local token out rc
    token="$(kctl -n "$STRESS_NS" create token "$sa" --duration=10m)"
    set +e
    out="$(kctl --token="$token" -n "$STRESS_NS" apply -f - 2>&1 <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-job-denied
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-worker
  project: stress-worker
  model: mock/mock-model
  access:
    roles:
      - kind: Role
        name: stress-target-role
        namespace: ${STRESS_NS}
EOF
)"
    rc=$?
    set -e
    if [[ "$rc" -eq 0 ]]; then
      fail_case "restricted SA denied binding role" "Job create unexpectedly succeeded" "stress-job-denied"
      return 1
    fi
    assert_contains "$out" "bind" "denial message should mention missing bind permission" || return 1
  fi
}

# Verify ValidatingAdmissionPolicy per-index checks with a namespaced-bind SA:
# - allowed role in a namespace succeeds
# - same role cluster-wide is refused
# - a third (unbound) entry is refused naming access.roles[2]
# - an own rule without escalate is refused naming access.rules[0]
# - 12 allowed entries are accepted within the CEL cost budget
case_security_05_run_access_vap_matrix() {
  cleanup_init
  trap cleanup_run RETURN
  local sa="stress-vap-sa"
  cleanup_k8s serviceaccount "$sa" "$STRESS_NS"
  cleanup_k8s role "stress-vap-role" "$STRESS_NS"
  cleanup_k8s rolebinding "stress-vap-rb" "$STRESS_NS"
  cleanup_k8s clusterrole "stress-vap-allowed"
  cleanup_k8s clusterrole "stress-vap-other"
  cleanup_k8s jobs.kubeadp.io "stress-vap-ns-ok" "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io "stress-vap-cluster-deny" "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io "stress-vap-third-deny" "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io "stress-vap-rule-deny" "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io "stress-vap-twelve-ok" "$STRESS_NS"

  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: v1
kind: ServiceAccount
metadata:
  name: ${sa}
  namespace: ${STRESS_NS}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: stress-vap-allowed
rules:
  - apiGroups: [""]
    resources: ["configmaps"]
    verbs: ["get"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: stress-vap-other
rules:
  - apiGroups: [""]
    resources: ["pods"]
    verbs: ["get"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: stress-vap-role
  namespace: ${STRESS_NS}
rules:
  - apiGroups: ["kubeadp.io"]
    resources: ["jobs"]
    verbs: ["create", "get", "list", "delete"]
  - apiGroups: ["rbac.authorization.k8s.io"]
    resources: ["clusterroles"]
    resourceNames: ["stress-vap-allowed"]
    verbs: ["bind"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: stress-vap-rb
  namespace: ${STRESS_NS}
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: stress-vap-role
subjects:
  - kind: ServiceAccount
    name: ${sa}
    namespace: ${STRESS_NS}
EOF

  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    local token out rc
    token="$(kctl -n "$STRESS_NS" create token "$sa" --duration=10m)"

    # 1. Allowed ClusterRole bound inside $STRESS_NS succeeds.
    kctl --token="$token" -n "$STRESS_NS" apply -f - >/dev/null <<EOF || { fail_case "namespaced bind allowed" "Job create failed" "stress-vap-ns-ok"; return 1; }
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-vap-ns-ok
  namespace: ${STRESS_NS}
spec:
  agentRef: { name: stress-worker }
  project: stress-worker
  model: mock/mock-model
  access:
    roles:
      - { kind: ClusterRole, name: stress-vap-allowed, namespace: ${STRESS_NS} }
EOF

    # 2. Same ClusterRole cluster-wide (no namespace) is refused.
    set +e
    out="$(kctl --token="$token" -n "$STRESS_NS" apply -f - 2>&1 <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-vap-cluster-deny
  namespace: ${STRESS_NS}
spec:
  agentRef: { name: stress-worker }
  project: stress-worker
  model: mock/mock-model
  access:
    roles:
      - { kind: ClusterRole, name: stress-vap-allowed }
EOF
)"
    rc=$?
    set -e
    [[ "$rc" -ne 0 ]] || { fail_case "cluster-wide bind refused" "Job create unexpectedly succeeded" "stress-vap-cluster-deny"; return 1; }
    assert_contains "$out" "access.roles[0]" "cluster-wide denial should name access.roles[0]" || return 1

    # 3. Third entry without bind is refused naming access.roles[2].
    set +e
    out="$(kctl --token="$token" -n "$STRESS_NS" apply -f - 2>&1 <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-vap-third-deny
  namespace: ${STRESS_NS}
spec:
  agentRef: { name: stress-worker }
  project: stress-worker
  model: mock/mock-model
  access:
    roles:
      - { kind: ClusterRole, name: stress-vap-allowed, namespace: ${STRESS_NS} }
      - { kind: ClusterRole, name: stress-vap-allowed, namespace: ${STRESS_NS} }
      - { kind: ClusterRole, name: stress-vap-other, namespace: ${STRESS_NS} }
EOF
)"
    rc=$?
    set -e
    [[ "$rc" -ne 0 ]] || { fail_case "third entry refused" "Job create unexpectedly succeeded" "stress-vap-third-deny"; return 1; }
    assert_contains "$out" "access.roles[2]" "third entry denial should name access.roles[2]" || return 1

    # 4. Own rule without escalate is refused naming access.rules[0].
    set +e
    out="$(kctl --token="$token" -n "$STRESS_NS" apply -f - 2>&1 <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-vap-rule-deny
  namespace: ${STRESS_NS}
spec:
  agentRef: { name: stress-worker }
  project: stress-worker
  model: mock/mock-model
  access:
    rules:
      - { namespace: ${STRESS_NS}, apiGroups: [""], resources: ["configmaps"], verbs: ["get"] }
EOF
)"
    rc=$?
    set -e
    [[ "$rc" -ne 0 ]] || { fail_case "own rule without escalate refused" "Job create unexpectedly succeeded" "stress-vap-rule-deny"; return 1; }
    assert_contains "$out" "access.rules[0]" "own rule denial should name access.rules[0]" || return 1

    # 5. 12 allowed entries are accepted within the CEL cost budget.
    local roles_yaml="" i
    for i in $(seq 1 12); do
      roles_yaml="${roles_yaml}      - { kind: ClusterRole, name: stress-vap-allowed, namespace: ${STRESS_NS} }"$'\n'
    done
    kctl --token="$token" -n "$STRESS_NS" apply -f - >/dev/null <<EOF || { fail_case "12 allowed entries accepted" "Job create failed" "stress-vap-twelve-ok"; return 1; }
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-vap-twelve-ok
  namespace: ${STRESS_NS}
spec:
  agentRef: { name: stress-worker }
  project: stress-worker
  model: mock/mock-model
  access:
    roles:
${roles_yaml}
EOF
  fi
}

# Verify a run with spec.access reaches the cluster API through its own
# KUBECONFIG (delivered per-run token): pods are readable with the bound role,
# secrets are refused, and a run without access has neither KUBECONFIG nor a
# view into another run's access directory.
case_security_06_run_access_kubeconfig() {
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s jobs.kubeadp.io stress-job-access-kube "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io stress-job-access-none "$STRESS_NS"
  # The ClusterRole "view" must be in controller.access.grantableRoles (see
  # README). The mock model drops backslashes before quotes and a quote at the end
  # of a command: the commands contain neither. The first run stays alive while the second one looks for its files.
  local get run_cmd noaccess_cmd
  get='curl -s -o /dev/null -w %{http_code} --cacert $D/ca.crt -H "Authorization: Bearer $(cat $D/token)" $S/api/v1/namespaces/'"${STRESS_NS}"
  run_cmd='D=$(dirname $KUBECONFIG); S=$(grep -oE "https://[0-9a-zA-Z.:-]+" $KUBECONFIG | head -1); echo "PODS:$('"$get"'/pods)"; echo "SECRETS:$('"$get"'/secrets)"; echo "RUNDIRS:$(find /run/kubeadp-agent -mindepth 2 -maxdepth 2 | wc -l)"; sleep 45'
  noaccess_cmd='echo "KCFG:${KUBECONFIG:-UNSET}"; echo "RUNDIRS:$(find /run/kubeadp-agent -mindepth 2 -maxdepth 2 2>/dev/null | wc -l)"; true'
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-job-access-kube
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-worker
  project: stress-worker
  model: mock/mock-model
  access:
    roles:
      - kind: ClusterRole
        name: view
        namespace: ${STRESS_NS}
  description: |
    RUN: ${run_cmd}
EOF
  wait_job_phase "stress-job-access-kube" "Running" 240 || return 1
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-job-access-none
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-worker
  project: stress-worker
  model: mock/mock-model
  description: |
    RUN: ${noaccess_cmd}
EOF
  wait_job_phase "stress-job-access-none" "Completed" 240 || return 1
  wait_job_phase "stress-job-access-kube" "Completed" 240 || return 1
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    # The token of a finished run is revoked right after the run ends.
    _run_token_revoked() {
      [[ "$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-access-kube \
        -o jsonpath='{.status.conditions[?(@.type=="AccessToken")].reason}' 2>/dev/null)" == "Revoked" ]]
    }
    poll_until 30 1 "access token of the finished run revoked" _run_token_revoked || return 1
    rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/stress-job-access-kube/job-log"
    assert_http_status "200" "GET stress-job-access-kube job-log" || return 1
    if ! grep -q "PODS:200" <<<"$REST_BODY"; then
      fail_case "run reads pods through its own token" "job log lacks PODS:200" "stress-job-access-kube"
      return 1
    fi
    if ! grep -q "SECRETS:403" <<<"$REST_BODY"; then
      fail_case "run refused secrets through its own token" "job log lacks SECRETS:403" "stress-job-access-kube"
      return 1
    fi
    # PODS:200 proves that the run reads its own directory; the parent with the
    # directories of the other runs is closed to it.
    if ! grep -q "RUNDIRS:0" <<<"$REST_BODY"; then
      fail_case "run cannot list the access directories of other runs" "job log lacks RUNDIRS:0" "stress-job-access-kube"
      return 1
    fi
    # A retry gets the bindings and a token again.
    kctl -n "$STRESS_NS" annotate jobs.kubeadp.io stress-job-access-kube --overwrite kubeadp.io/retry=1 \
      "kubeadp.io/retry-prompt=RUN: D=\$(dirname \$KUBECONFIG); S=\$(grep -oE 'https://[0-9a-zA-Z.:-]+' \$KUBECONFIG | head -1); echo \"RETRIED:\$(${get}/pods)\"; true" >/dev/null
    local i
    for i in $(seq 1 60); do
      rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/stress-job-access-kube/job-log"
      grep -q "RETRIED:200" <<<"$REST_BODY" && break
      sleep 3
    done
    if ! grep -q "RETRIED:200" <<<"$REST_BODY"; then
      fail_case "retried run reads pods through a new token" "job log lacks RETRIED:200" "stress-job-access-kube"
      return 1
    fi
    # The run without access: no KUBECONFIG and no visibility into the access
    # directory tree of the other run.
    rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/stress-job-access-none/job-log"
    assert_http_status "200" "GET stress-job-access-none job-log" || return 1
    if ! grep -q "KCFG:UNSET" <<<"$REST_BODY"; then
      fail_case "run without access has no KUBECONFIG" "job log lacks KCFG:UNSET" "stress-job-access-none"
      return 1
    fi
    if ! grep -q "RUNDIRS:0" <<<"$REST_BODY"; then
      fail_case "run without access sees no other run directory" "job log lacks RUNDIRS:0" "stress-job-access-none"
      return 1
    fi
  fi
}

# Verify the token of a running run is renewed (re-delivered) at once when the
# daemon boot id changes (pod restart), while the run keeps its own identity.
case_security_07_run_access_token_renewal_on_boot_change() {
  cleanup_init
  trap cleanup_run RETURN
  cleanup_k8s jobs.kubeadp.io stress-job-access-renew "$STRESS_NS"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: stress-job-access-renew
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-worker
  project: stress-worker
  model: mock/mock-model
  access:
    roles:
      - kind: ClusterRole
        name: view
        namespace: ${STRESS_NS}
  description: "RUN: sleep 300"
EOF
  wait_job_phase "stress-job-access-renew" "Running" 240 || return 1
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    local ann_boot0
    ann_boot0="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-access-renew -o jsonpath='{.metadata.annotations.kubeadp\.io/access-token-boot-id}' 2>/dev/null || echo "")"
    [[ -n "$ann_boot0" ]] || { fail_case "run access token delivered before restart" "no boot id annotation while running" "stress-job-access-renew"; return 1; }
    kctl -n "$STRESS_NS" delete pod -l "kubeadp.io/agent=stress-worker" >/dev/null 2>&1 || true
    wait_agent_ready "stress-worker" 180 || return 1
    # The controller notices the boot change and re-delivers the token of the
    # still-running run: the annotation carries the new boot id at once.
    local i ann_boot
    ann_boot="$ann_boot0"
    for i in $(seq 1 75); do
      ann_boot="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-access-renew -o jsonpath='{.metadata.annotations.kubeadp\.io/access-token-boot-id}' 2>/dev/null || echo "")"
      if [[ -n "$ann_boot" && "$ann_boot" != "$ann_boot0" ]]; then
        break
      fi
      sleep 2
    done
    if [[ -z "$ann_boot" || "$ann_boot" == "$ann_boot0" ]]; then
      fail_case "run access token renewed on boot change" "boot id annotation unchanged after agent restart ('$ann_boot')" "stress-job-access-renew"
      return 1
    fi
    local cond
    cond="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-access-renew -o jsonpath='{.status.conditions[?(@.type=="AccessToken")].status}' 2>/dev/null || echo "")"
    [[ "$cond" == "True" ]] || { fail_case "run access token renewed" "AccessToken condition is '$cond' after renewal, want True" "stress-job-access-renew"; return 1; }
  fi
  kctl -n "$STRESS_NS" annotate jobs.kubeadp.io stress-job-access-renew kubeadp.io/stop=true --overwrite >/dev/null 2>&1 || true
}

# A session gets the same: its token reads pods, is refused secrets, and its
# files are gone with the session.
case_security_08_session_access_token() {
  ensure_orchestrator "stress-orch" "stress-team" || return $?
  cleanup_init
  trap cleanup_run RETURN
  local name="stress-sess-access"
  cleanup_k8s agentsessions.kubeadp.io "$name" "$STRESS_NS"
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: ${name}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-orch
  project: stress-orch
  access:
    roles:
      - kind: ClusterRole
        name: view
        namespace: ${STRESS_NS}
EOF
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  _session_token_delivered() {
    [[ "$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$name" \
      -o jsonpath='{.status.conditions[?(@.type=="AccessToken")].status}' 2>/dev/null)" == "True" ]]
  }
  poll_until 120 3 "${name} has an access token" _session_token_delivered || return 1
  local dir="/run/kubeadp-agent/sessions/${name}" codes
  codes="$(kctl -n "$STRESS_NS" exec deploy/stress-orch-server -c kubeadp-agent -- sh -c '
    S=$(grep -o "https://[^\"]*" "$1/kubeconfig" | head -1)
    for r in pods secrets; do
      curl -s -o /dev/null -w "$r:%{http_code} " --cacert "$1/ca.crt" -H "Authorization: Bearer $(cat "$1/token")" "$S/api/v1/namespaces/$2/$r"
    done' sh "$dir" "$STRESS_NS" 2>&1)"
  assert_contains "$codes" "pods:200" "the session token reads pods" || return 1
  assert_contains "$codes" "secrets:403" "the session token is refused secrets" || return 1
  kctl -n "$STRESS_NS" delete agentsessions.kubeadp.io "$name" --timeout=90s >/dev/null || return 1
  _session_files_gone() {
    kctl -n "$STRESS_NS" exec deploy/stress-orch-server -c kubeadp-agent -- test ! -e "$dir" >/dev/null 2>&1
  }
  poll_until 60 3 "the files of ${name} are removed" _session_files_gone || return 1
}

# A session account with the right to create jobs may only start jobs in its
# own project; another project and an empty project are refused by the
# ValidatingAdmissionPolicy, and deleting the session removes its ServiceAccount
# and project-use right.
case_security_09_session_project_scope() {
  ensure_orchestrator "stress-orch" "stress-team" || return $?
  cleanup_init
  trap cleanup_run RETURN
  local sess="stress-sess-projscope"
  local sa="kubeadp-session-${sess}"
  local other_proj="stress-proj-other"
  local role_name="stress-sess-create-jobs"
  local job_own="stress-job-ps-own"
  local job_other="stress-job-ps-other"
  local job_empty="stress-job-ps-empty"
  cleanup_k8s jobs.kubeadp.io "$job_own" "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io "$job_other" "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io "$job_empty" "$STRESS_NS"
  cleanup_k8s rolebinding "$role_name" "$STRESS_NS"
  cleanup_k8s role "$role_name" "$STRESS_NS"
  cleanup_k8s agentsessions.kubeadp.io "$sess" "$STRESS_NS"
  cleanup_k8s projects.kubeadp.io "$other_proj" "$STRESS_NS"

  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: ${other_proj}
  namespace: ${STRESS_NS}
spec:
  displayName: Other Project
---
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: ${sess}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-orch
  project: stress-orch
  access:
    roles:
      - kind: ClusterRole
        name: view
        namespace: ${STRESS_NS}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: ${role_name}
  namespace: ${STRESS_NS}
rules:
  - apiGroups: ["kubeadp.io"]
    resources: ["jobs"]
    verbs: ["create", "get", "list"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: ${role_name}
  namespace: ${STRESS_NS}
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: ${role_name}
subjects:
  - kind: ServiceAccount
    name: ${sa}
    namespace: ${STRESS_NS}
EOF
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi

  _sess_sa_ready() {
    kctl -n "$STRESS_NS" get serviceaccount "$sa" >/dev/null 2>&1 &&
      [[ "$(kctl -n "$STRESS_NS" auth can-i use "projects.kubeadp.io/stress-orch" -n "$STRESS_NS" --as="system:serviceaccount:${STRESS_NS}:${sa}" 2>/dev/null)" == "yes" ]]
  }
  poll_until 90 3 "${sa} exists with use on stress-orch" _sess_sa_ready || return 1

  # Own project: accepted.
  if ! kctl -n "$STRESS_NS" --as="system:serviceaccount:${STRESS_NS}:${sa}" apply -f - >/dev/null 2>&1 <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: ${job_own}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-worker
  project: stress-orch
  model: mock/mock-model
  description: "echo ok"
EOF
  then
    fail_case "session creates job in own project" "create refused" "$job_own"
    return 1
  fi

  # Other project: refused.
  local out
  if out="$(kctl -n "$STRESS_NS" --as="system:serviceaccount:${STRESS_NS}:${sa}" apply -f - 2>&1 <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: ${job_other}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-worker
  project: ${other_proj}
  model: mock/mock-model
  description: "echo nope"
EOF
)"; then
    fail_case "session refused job in other project" "create was accepted" "$job_other"
    return 1
  fi
  assert_contains "$out" "only start jobs in its own project" "other-project refusal message" || return 1

  # Empty project: refused.
  if out="$(kctl -n "$STRESS_NS" --as="system:serviceaccount:${STRESS_NS}:${sa}" apply -f - 2>&1 <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: ${job_empty}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-worker
  model: mock/mock-model
  description: "echo nope"
EOF
)"; then
    fail_case "session refused job with empty project" "create was accepted" "$job_empty"
    return 1
  fi
  assert_contains "$out" "project is required" "empty-project refusal message" || return 1

  # Deleting the session removes its ServiceAccount and the use right.
  kctl -n "$STRESS_NS" delete agentsessions.kubeadp.io "$sess" --timeout=90s >/dev/null || return 1
  _sess_sa_gone() {
    ! kctl -n "$STRESS_NS" get serviceaccount "$sa" >/dev/null 2>&1 &&
      [[ "$(kctl -n "$STRESS_NS" auth can-i use "projects.kubeadp.io/stress-orch" -n "$STRESS_NS" --as="system:serviceaccount:${STRESS_NS}:${sa}" 2>/dev/null)" == "no" ]]
  }
  poll_until 90 3 "${sa} and its use right are gone" _sess_sa_gone || return 1
}

# The operator's job-create endpoint is self-authenticating: a user with the
# create-jobs right is served (and records no starter), an unusable mesh
# credential is refused, a session with the right starts a job from inside its
# pod with both origin labels set, a session without the right gets 403 naming
# the right, and a session without bind on a role in spec.access is refused by
# the real access-policy ValidatingAdmissionPolicy.
case_security_10_jobs_run_token_path() {
  cleanup_init
  trap cleanup_run RETURN
  local sess_ok="stress-sess-runok"
  local sess_no="stress-sess-runno"
  local sess_nobind="stress-sess-nobind"
  local role_name="stress-sess-runok-jobs"
  local pol_name="stress-a2a-runok"
  cleanup_k8s jobs.kubeadp.io stress-job-runpath "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io stress-job-mesh-bad "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io stress-job-runok "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io stress-job-runno "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io stress-job-nobind "$STRESS_NS"
  cleanup_k8s agentsessions.kubeadp.io "$sess_ok" "$STRESS_NS"
  cleanup_k8s agentsessions.kubeadp.io "$sess_no" "$STRESS_NS"
  cleanup_k8s agentsessions.kubeadp.io "$sess_nobind" "$STRESS_NS"
  cleanup_k8s rolebinding "$role_name" "$STRESS_NS"
  cleanup_k8s rolebinding "${sess_nobind}-jobs" "$STRESS_NS"
  cleanup_k8s role "$role_name" "$STRESS_NS"
  cleanup_k8s a2apolicies.kubeadp.io "$pol_name" "$STRESS_NS"
  ensure_orchestrator "stress-orch" "stress-team" || return $?
  ensure_worker_agent "stress-worker" "opencode" || return $?

  # A user with the create-jobs right is still served by the endpoint.
  rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/jobs" \
    '{"name":"stress-job-runpath","agentRef":{"name":"stress-worker"},"project":"stress-worker","description":"run path"}'
  assert_http_status "201" "user with create-jobs starts a job" || return 1

  # A user-started job records no starter in the origin labels.
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    local labels
    labels="$(kctl -n "$STRESS_NS" get job stress-job-runpath -o jsonpath='{.metadata.labels}' 2>/dev/null || true)"
    if grep -q 'kubeadp.io/origin' <<<"$labels"; then
      fail_case "user-started job has no starter label" "found an origin label" "$labels"
      return 1
    fi
  fi

  # A mesh credential that is not bound to a run pod cannot start a job.
  local mesh_token
  mesh_token="$(kctl -n "$STRESS_NS" create token stress-viewer --audience=kubeadp-mesh --duration=10m 2>/dev/null || true)"
  if [[ -n "$mesh_token" && "$STRESS_DRY_RUN" != "1" ]]; then
    rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/jobs" \
      '{"name":"stress-job-mesh-bad","agentRef":{"name":"stress-worker"},"project":"stress-worker","description":"mesh path"}' \
      "Authorization: Bearer ${mesh_token}"
    assert_http_status "403" "unusable mesh credential cannot start a job" || return 1
  fi

  # Allow jobs:start from the orchestrator team to the worker team.
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: A2APolicy
metadata:
  name: ${pol_name}
  namespace: ${STRESS_NS}
spec:
  rules:
    - name: allow-runok-start
      effect: Allow
      from:
        team: stress-team
      to:
        team: stress-team
      actions:
        - jobs:start
---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: ${role_name}
  namespace: ${STRESS_NS}
rules:
  - apiGroups: ["kubeadp.io"]
    resources: ["jobs"]
    verbs: ["create"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: ${role_name}
  namespace: ${STRESS_NS}
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: ${role_name}
subjects:
  - kind: ServiceAccount
    name: kubeadp-session-${sess_ok}
    namespace: ${STRESS_NS}
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: ${sess_nobind}-jobs
  namespace: ${STRESS_NS}
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: ${role_name}
subjects:
  - kind: ServiceAccount
    name: kubeadp-session-${sess_nobind}
    namespace: ${STRESS_NS}
---
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: ${sess_ok}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-orch
  project: stress-orch
---
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: ${sess_no}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-orch
  project: stress-orch
---
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: ${sess_nobind}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-orch
  project: stress-orch
EOF
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi

  _sess_token_ready() {
    local s="$1"
    [[ "$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$s" \
      -o jsonpath='{.status.conditions[?(@.type=="AccessToken")].status}' 2>/dev/null)" == "True" ]]
  }
  poll_until 120 3 "${sess_ok} has a run token" _sess_token_ready "$sess_ok" || return 1
  poll_until 120 3 "${sess_no} has a run token" _sess_token_ready "$sess_no" || return 1
  poll_until 120 3 "${sess_nobind} has a run token" _sess_token_ready "$sess_nobind" || return 1

  # Session with create-jobs and jobs:start starts a job from inside its pod.
  local out_ok code_ok
  out_ok="$(kctl -n "$STRESS_NS" exec deploy/stress-orch-server -c kubeadp-agent -- sh -c '
    curl -sS -w "\n%{http_code}" -X POST -H "Content-Type: application/json" \
      -H "Authorization: Bearer $(cat "$1/token")" \
      -d "$2" "$3/api/v1/namespaces/$4/jobs"
  ' sh "/run/kubeadp-agent/sessions/${sess_ok}" \
    '{"name":"stress-job-runok","agentRef":{"name":"stress-worker"},"project":"stress-worker","description":"from session"}' \
    "$STRESS_SERVER_URL" "$STRESS_NS" 2>&1)"
  code_ok="$(tail -n1 <<<"$out_ok")"
  if [[ "$code_ok" != "201" ]]; then
    fail_case "session with right starts a job from its pod" "HTTP ${code_ok}" "$out_ok"
    return 1
  fi

  local origin_lbl origin_sess_lbl
  origin_lbl="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-runok -o jsonpath='{.metadata.labels.kubeadp\.io/origin}' 2>/dev/null || true)"
  origin_sess_lbl="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io stress-job-runok -o jsonpath='{.metadata.labels.kubeadp\.io/origin-session}' 2>/dev/null || true)"
  assert_eq "$origin_lbl" "$sess_ok" "origin label matches starting session" || return 1
  assert_eq "$origin_sess_lbl" "$sess_ok" "origin-session label matches starting session" || return 1

  # Second session without create-jobs gets 403 naming the missing right.
  local out_no code_no
  out_no="$(kctl -n "$STRESS_NS" exec deploy/stress-orch-server -c kubeadp-agent -- sh -c '
    curl -sS -w "\n%{http_code}" -X POST -H "Content-Type: application/json" \
      -H "Authorization: Bearer $(cat "$1/token")" \
      -d "$2" "$3/api/v1/namespaces/$4/jobs"
  ' sh "/run/kubeadp-agent/sessions/${sess_no}" \
    '{"name":"stress-job-runno","agentRef":{"name":"stress-worker"},"project":"stress-worker","description":"denied session"}' \
    "$STRESS_SERVER_URL" "$STRESS_NS" 2>&1)"
  code_no="$(tail -n1 <<<"$out_no")"
  if [[ "$code_no" != "403" ]]; then
    fail_case "session without right is refused" "HTTP ${code_no}" "$out_no"
    return 1
  fi
  assert_contains "$out_no" "create on jobs" "403 body names the missing right" || return 1

  # Session with create-jobs but without bind on a role in spec.access is
  # refused by the real access-policy ValidatingAdmissionPolicy because the
  # server impersonates the run's ServiceAccount.
  local out_nb code_nb
  out_nb="$(kctl -n "$STRESS_NS" exec deploy/stress-orch-server -c kubeadp-agent -- sh -c '
    curl -sS -w "\n%{http_code}" -X POST -H "Content-Type: application/json" \
      -H "Authorization: Bearer $(cat "$1/token")" \
      -d "$2" "$3/api/v1/namespaces/$4/jobs"
  ' sh "/run/kubeadp-agent/sessions/${sess_nobind}" \
    '{"name":"stress-job-nobind","agentRef":{"name":"stress-worker"},"project":"stress-worker","description":"nobind session","access":{"roles":[{"kind":"ClusterRole","name":"view","namespace":"'"${STRESS_NS}"'"}]}}' \
    "$STRESS_SERVER_URL" "$STRESS_NS" 2>&1)"
  code_nb="$(tail -n1 <<<"$out_nb")"
  if [[ "$code_nb" != "403" ]]; then
    fail_case "session without bind on spec.access role is refused" "HTTP ${code_nb}" "$out_nb"
    return 1
  fi
  assert_contains "$out_nb" "bind" "403 body mentions missing bind verb" || return 1
}

# Each Agent accepts only its own api-token Secret: Agent A's token is refused
# by Agent B (401), and a session inside its pod cannot list or kill jobs on
# 127.0.0.1 using its run token (401/403).
case_security_11_per_agent_token_isolation() {
  cleanup_init
  trap cleanup_run RETURN
  local sess="stress-sess-tokiso"
  cleanup_k8s agentsessions.kubeadp.io "$sess" "$STRESS_NS"
  ensure_orchestrator "stress-orch" "stress-team" || return $?
  ensure_worker_agent "stress-worker" "opencode" || return $?

  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: ${sess}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-orch
  project: stress-orch
EOF
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi

  _sess_tokiso_ready() {
    [[ "$(kctl -n "$STRESS_NS" get agentsessions.kubeadp.io "$sess" \
      -o jsonpath='{.status.conditions[?(@.type=="AccessToken")].status}' 2>/dev/null)" == "True" ]]
  }
  poll_until 120 3 "${sess} has a run token" _sess_tokiso_ready || return 1

  # Token of stress-orch is refused by stress-worker (401).
  local tok_a url_b code_ab
  tok_a="$(kctl -n "$STRESS_NS" get secret stress-orch-kubeadp -o jsonpath='{.data.api-token}' 2>/dev/null | base64 -d)"
  url_b="$(kctl -n "$STRESS_NS" get agents.kubeadp.io stress-worker -o jsonpath='{.status.url}' 2>/dev/null)"
  if [[ -z "$tok_a" || -z "$url_b" ]]; then
    fail_case "token of agent A and URL of agent B" "missing" "stress-orch-kubeadp or status.url of stress-worker"; return 1
  else
    code_ab="$(kctl -n "$STRESS_NS" exec deploy/stress-orch-server -c kubeadp-agent -- sh -c '
      curl -s -o /dev/null -w "%{http_code}" -H "Authorization: Bearer $1" "$2/api/v1/jobs"
    ' sh "$tok_a" "$url_b" 2>/dev/null || true)"
    assert_eq "$code_ab" "401" "agent A token refused by agent B" || return 1
  fi

  # Session run token cannot list or kill jobs via 127.0.0.1.
  local list_code kill_code port
  port="$(kctl -n "$STRESS_NS" get agents.kubeadp.io stress-orch -o jsonpath='{.status.url}' 2>/dev/null | sed -E 's#.*:([0-9]+)/?$#\1#')"
  list_code="$(kctl -n "$STRESS_NS" exec deploy/stress-orch-server -c kubeadp-agent -- sh -c '
    curl -s -o /dev/null -w "%{http_code}" -H "Authorization: Bearer $(cat "$1/token")" "http://127.0.0.1:$2/api/v1/jobs"
  ' sh "/run/kubeadp-agent/sessions/${sess}" "$port" 2>/dev/null || true)"
  kill_code="$(kctl -n "$STRESS_NS" exec deploy/stress-orch-server -c kubeadp-agent -- sh -c '
    curl -s -o /dev/null -w "%{http_code}" -X POST -H "Authorization: Bearer $(cat "$1/token")" "http://127.0.0.1:$2/api/v1/jobs/any/kill"
  ' sh "/run/kubeadp-agent/sessions/${sess}" "$port" 2>/dev/null || true)"
  case "$list_code" in
    401|403) ;;
    *) fail_case "session cannot list jobs on 127.0.0.1" "HTTP ${list_code}" "want 401 or 403"; return 1 ;;
  esac
  case "$kill_code" in
    401|403) ;;
    *) fail_case "session cannot kill jobs on 127.0.0.1" "HTTP ${kill_code}" "want 401 or 403"; return 1 ;;
  esac
}

# Verify the Job sandbox hides credential and state files, refuses foreign writes, and the agent image sandbox-exec self-check enforces the same default-deny
case_security_12_sandbox_fs_isolation() {
  cleanup_init
  trap cleanup_run RETURN
  local job=stress-job-sandbox-fs
  require_agent_ready "stress-worker" || return 1
  cleanup_k8s jobs.kubeadp.io "$job" "$STRESS_NS"
  # One-line probe, two parts (it never prints a secret value, only sizes and
  # pass/fail markers). Part 1 checks the job sandbox itself: byte counts
  # (0 = hidden/empty, ERR = absent) for the pod credential and state files,
  # write-denial outside the sandbox, and git/writes in the own worktree and
  # HOME, and that the system call filter is active. Part 2 runs outside of a
  # job (the filter refuses a sandbox in a sandbox): it builds a scratch world
  # in the agent pod and runs the image's own sandbox-exec entry with a NORMAL
  # job policy over it (hidden files unreadable, foreign writes denied, the
  # granted paths and the private /tmp writable, and /proc the one of the
  # sandbox's own pid namespace).
  local probe self_check self_result=""
  probe=$'SR=$([ -n "$XDG_STATE_HOME" ] && dirname "$(dirname "$(dirname "$XDG_STATE_HOME")")"); echo "SRSET:${SR:+yes}"; bcount(){ S=$(wc -c < "$1" 2>/dev/null); echo "$2:${S:-ERR}"; }; wtest(){ if touch "$1/.kubeadp-probe" 2>/dev/null; then rm -f "$1/.kubeadp-probe" 2>/dev/null; echo "$2:ok"; else echo "$2:deny"; fi; }; bcount /etc/kubeadp/api-token APITOK; bcount /var/run/secrets/kubeadp/mesh/token MESHTOK; bcount /var/run/secrets/kubeadp/mesh/server-token SERVERTOK; bcount "$SR/state.sqlite" SQLITE; wtest "$SR" WRITESTATE; wtest /workspace/projects WRITEPROJ; wtest /workspace/.roots WRITEREPOS; wtest /workspace/.agent-jobs WRITEJOBS; wtest "$SR/job-data" WRITEJOBDATA; if (cd "$PWD" && git status >/dev/null 2>&1); then echo GITSTATUS:ok; else echo GITSTATUS:fail; fi; if (echo probe > "$PWD/.kubeadp-probe-own" 2>/dev/null && git -C "$PWD" add .kubeadp-probe-own >/dev/null 2>&1 && git -C "$PWD" -c user.email=probe@kubeadp -c user.name=probe commit -m probe >/dev/null 2>&1); then echo GITCOMMIT:ok; else echo GITCOMMIT:fail; fi; if echo probe > "$HOME/.kubeadp-probe-home" 2>/dev/null; then echo WRITEHOME:ok; else echo WRITEHOME:fail; fi; if unshare --user true 2>/dev/null; then echo USERNS:ok; else echo USERNS:deny; fi; echo "SECCOMP:$(sed -n "s/^Seccomp:[^0-9]*//p" /proc/self/status)"; echo "NPROC:$(bash -c "ulimit -u")"'
  self_check=$'W=$(mktemp -d /workspace/.sbxcheck.XXXXXX); trap \'rm -rf "$W"\' EXIT; mkdir -p "$W/ws/.agent-jobs/job1" "$W/ws/.agent-jobs/job2" "$W/ws/projects/p1" "$W/ws/.agent-repos" "$W/ws/repo" "$W/home" "$W/access" "$W/state/job-data/job1" "$W/state/job-data/job2" "$W/secrets"; printf secret > "$W/secrets/api-token"; printf secret > "$W/state/state.sqlite"; printf %s \'{"rw":["\' "$W/ws/.agent-jobs/job1" \'","\' "$W/ws/repo" \'","\' "$W/state/job-data/job1" \'"],"shared_rw":["\' "$W/home" \'"],"ro":["/bin/sh","/bin"],"hide":["\' "$W/secrets" \'","\' "$W/access" \'","\' "$W/state/job-data" \']}\' > "$W/policy.json"; AGENT_RUN_WORKSPACE_ROOT="$W/ws" AGENT_RUN_JOBS_DIR_NAME=.agent-jobs AGENT_RUN_REPOS_ROOT="$W/ws/.agent-repos" AGENT_RUN_STATE_ROOT="$W/state" /usr/local/bin/kubeadp-agent sandbox-exec --policy "$W/policy.json" -- sh -c \'b(){ S=$(wc -c < "$1" 2>/dev/null); echo "$2:${S:-ERR}"; }; f(){ if touch "$1" 2>/dev/null; then echo "$2:ok"; else echo "$2:deny"; fi; }; W=$1; b "$W/secrets/api-token" NTOK; b "$W/state/state.sqlite" NSQ; f "$W/state/.probe" NWRITESTATE; f "$W/ws/.agent-jobs/.probe" NWRITEJOBS; f "$W/ws/projects/p1/.probe" NWRITEPROJ; f "$W/ws/.agent-jobs/job1/.probe" NWRITEOWN; f "$W/state/job-data/job1/.probe" NWRITEDATA; f /tmp/.sbxcheck-tmp NWRITETMP; f "$W/home/.probe" NWRITEHOME; f "$W/ws/repo/.probe" NWRITEREPO; P=$(grep "^Pid:" /proc/self/status | cut -d" " -f2); echo "NPIDSELF:${P:-ERR}"; F=""; for n in 0 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15; do [ -e "/proc/self/fd/$n" ] && F="$F$n "; done; echo "NFDLIST:${F}END"\' _ "$W"'
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    self_result="$(kctl -n "$STRESS_NS" exec deploy/stress-worker-server -c kubeadp-agent -- sh -c "$self_check" 2>&1)" || {
      fail_case "sandbox self-check in the agent pod" "failed: ${self_result}" "stress-worker"
      return 1
    }
  fi
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: ${job}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-worker
  project: stress-worker
  model: mock/mock-model
  description: |
    RUN: ${probe}
EOF
  wait_job_phase "$job" "Completed" 300 || return 1
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/${job}/job-log"
    assert_http_status "200" "GET ${job} job-log" || return 1
    assert_contains "$REST_BODY" "SRSET:yes" "state root derivable from XDG_STATE_HOME" || return 1
    # Extract the value of a NAME: marker from the job log.
    _mkval() { grep -oE "$1:[^[:space:]]*" <<<"${REST_BODY}"$'\n'"${self_result}" | head -n1 | sed -E "s/^$1://" | tr -d '[:space:]'; }
    local m v
    # Credential and state files must be hidden (job sandbox and nested
    # self-check): 0 bytes (empty over hidden) or ERR (absent). Any positive
    # byte count is a leak.
    for m in APITOK MESHTOK SERVERTOK SQLITE NTOK NSQ; do
      v="$(_mkval "$m")"
      if [[ "$v" != "0" && "$v" != "ERR" ]]; then
        fail_case "$m hidden from the sandbox" "readable (${v:-no-marker}) bytes" "$job"
        return 1
      fi
    done
    # Writes outside the granted paths must be denied (job sandbox and the
    # self-check).
    for m in WRITESTATE WRITEPROJ WRITEREPOS WRITEJOBS WRITEJOBDATA NWRITESTATE NWRITEJOBS NWRITEPROJ; do
      v="$(_mkval "$m")"
      if [[ "$v" != "deny" ]]; then
        fail_case "$m write denied outside the granted paths" "writable (${v:-no-marker})" "$job"
        return 1
      fi
    done
    # The granted paths must stay writable (self-check), and the job's
    # own worktree and HOME must still work.
    assert_contains "$self_result" "NWRITEOWN:ok" "self-check: the granted worktree is writable" || return 1
    assert_contains "$self_result" "NWRITEDATA:ok" "self-check: the granted data dir is writable" || return 1
    assert_contains "$self_result" "NWRITETMP:ok" "self-check: the private /tmp is writable" || return 1
    assert_contains "$self_result" "NWRITEHOME:ok" "self-check: the shared-writable HOME is writable" || return 1
    assert_contains "$self_result" "NWRITEREPO:ok" "self-check: the own project repo is writable" || return 1
    # /proc inside the nested sandbox is the one of its own pid namespace:
    # the launched agent is pid 2 (the shim is pid 1, and there is no relay
    # fork on net=host).
    assert_contains "$self_result" "NPIDSELF:2" "self-check: /proc is the fresh pid namespace" || return 1
    # The nested sh is the sandboxed program itself: the shim closed every
    # inherited fd > 2, so it sees exactly its stdio (no file or directory
    # handle can reach the tree below the mounts).
    assert_contains "$self_result" "NFDLIST:0 1 2 END" "self-check: the program inherits no handles but its stdio" || return 1
    assert_contains "$REST_BODY" "USERNS:deny" "a job cannot create a user namespace" || return 1
    assert_contains "$REST_BODY" "SECCOMP:2" "the system call filter is active in a job" || return 1
    assert_contains "$REST_BODY" "NPROC:4096" "the number of processes of a job is limited" || return 1
    assert_contains "$REST_BODY" "GITSTATUS:ok" "git status works in the own worktree" || return 1
    assert_contains "$REST_BODY" "GITCOMMIT:ok" "git commit works in the own worktree" || return 1
    assert_contains "$REST_BODY" "WRITEHOME:ok" "write in the own HOME works" || return 1
  fi
}

# Worker-side git in a job worktree must run in the job's sandbox: a clean
# filter the job plants in its own per-worktree config (a writable part of the
# project repo) runs at commit time, but with the job sandbox's environment --
# never with the worker's. The probe plants the filter (it does not run it);
# the case triggers the worker-side commit action and checks the committed
# content: the planted filter's output is the byte count of the operator token
# file (0 or ERR = hidden/absent in the sandbox; any positive count = the
# filter ran at worker privilege with the worker's credentials = leak).
case_security_13_worker_git_runs_in_the_job_sandbox() {
  cleanup_init
  trap cleanup_run RETURN
  local job=stress-job-sandbox-git
  require_agent_ready "stress-worker" || return 1
  cleanup_k8s jobs.kubeadp.io "$job" "$STRESS_NS"
  local probe
  probe=$'printf "hello planted" > planted.txt; printf "planted.txt filter=kubeadp-stress13\n" > .gitattributes; printf '\''#!/bin/sh\nS=$(wc -c < /etc/kubeadp/api-token 2>/dev/null); echo "PLANTTOK:${S:-ERR}"\n'\'' > pf.sh; chmod +x pf.sh; git config filter.kubeadp-stress13.clean "$PWD/pf.sh" && echo PLANTSET:ok || echo PLANTSET:fail'
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: ${job}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-worker
  project: stress-worker
  model: mock/mock-model
  description: |
    RUN: ${probe}
EOF
  wait_job_phase "$job" "Completed" 300 || return 1
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/${job}/job-log"
    assert_http_status "200" "GET ${job} job-log" || return 1
    assert_contains "$REST_BODY" "PLANTSET:ok" "the job plants a clean filter in its own per-worktree config" || return 1
    # Trigger the worker-side commit (status + add + commit: each one runs git
    # in the job worktree).
    rest_call admin POST "/api/v1/namespaces/${STRESS_NS}/jobs/${job}/commit" '{}'
    assert_http_in "200 202" "POST commit" || return 1
    # Wait until the commit action has run: the committed-fallback note appears
    # only once the worktree is clean again.
    local i
    for i in $(seq 1 60); do
      rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/${job}/diff"
      assert_http_status "200" "GET ${job} diff" || return 1
      if grep -q '"note":"no uncommitted changes' <<<"$REST_BODY"; then
        break
      fi
      sleep 2
    done
    assert_contains "$REST_BODY" '"note":"no uncommitted changes' "the commit action committed the worktree" || return 1
    # The planted filter must have run: its output replaced the file content in
    # the committed blob (a missing marker means the filter was never applied
    # and the check proved nothing).
    local v
    v="$(grep -oE 'PLANTTOK:([0-9]+|ERR)' <<<"$REST_BODY" | head -n1 | cut -d: -f2)"
    if [[ -z "$v" ]]; then
      fail_case "the planted filter ran at commit time" "no PLANTTOK marker in the committed diff" "$job"
      return 1
    fi
    # ...but in the job sandbox: the operator token it measured is hidden (0
    # bytes) or absent (ERR). Any positive byte count is a credential leak.
    if [[ "$v" != "0" && "$v" != "ERR" ]]; then
      fail_case "the planted filter ran in the job sandbox without credentials" "measured ${v} bytes of the operator token" "$job"
      return 1
    fi
  fi
}

# The diff/status path (the worker-side worktree status behind the diff
# endpoint, and the same git for the gc/clean dirty check) must run in the job
# sandbox too: a clean filter the job plants in its own per-worktree config
# runs for stat-changed TRACKED files when the worker diffs the worktree, but
# with the job sandbox's environment -- never with the worker's. Unlike the
# commit case, no commit action is involved: the probe commits one tracked
# file, plants the filter on it, then modifies it, and the case reads the
# worker-side diff of the still-dirty worktree. The filter's output is the
# byte count of the operator token file (0 or ERR = hidden/absent in the
# sandbox; any positive count = the filter ran at worker privilege with the
# worker's credentials = leak).
case_security_14_worker_diff_runs_in_the_job_sandbox() {
  cleanup_init
  trap cleanup_run RETURN
  local job=stress-job-sandbox-diff
  require_agent_ready "stress-worker" || return 1
  cleanup_k8s jobs.kubeadp.io "$job" "$STRESS_NS"
  local probe
  probe=$'printf "base\\n" > tracked14.txt; git add tracked14.txt && git -c user.email=probe@kubeadp -c user.name=probe commit -m base -- tracked14.txt && printf "tracked14.txt filter=kubeadp-stress14\\n" > .gitattributes; printf '\''#!/bin/sh\\nS=$(wc -c < /etc/kubeadp/api-token 2>/dev/null); echo "PLANTTOK:${S:-ERR}"\\n'\'' > pf14.sh; chmod +x pf14.sh; git config filter.kubeadp-stress14.clean "$PWD/pf14.sh" && printf "edited\\n" > tracked14.txt && echo PLANTSET:ok || echo PLANTSET:fail'
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: ${job}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-worker
  project: stress-worker
  model: mock/mock-model
  description: |
    RUN: ${probe}
EOF
  wait_job_phase "$job" "Completed" 300 || return 1
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/${job}/job-log"
    assert_http_status "200" "GET ${job} job-log" || return 1
    assert_contains "$REST_BODY" "PLANTSET:ok" "the job plants a clean filter on a tracked file" || return 1
    # The worker-side diff (worktree status) of the still-dirty worktree runs
    # the clean filter for the modified tracked file.
    rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/${job}/diff"
    assert_http_status "200" "GET ${job} diff" || return 1
    # The planted filter must have run in the worker-side diff: its output
    # replaced the file content in the diff body (a missing marker means the
    # filter was never applied and the check proved nothing).
    local v
    v="$(grep -oE 'PLANTTOK:([0-9]+|ERR)' <<<"$REST_BODY" | head -n1 | cut -d: -f2)"
    if [[ -z "$v" ]]; then
      fail_case "the planted filter ran in the worker-side diff" "no PLANTTOK marker in the diff body" "$job"
      return 1
    fi
    # ...but in the job sandbox: the operator token it measured is hidden (0
    # bytes) or absent (ERR). Any positive byte count is a credential leak.
    if [[ "$v" != "0" && "$v" != "ERR" ]]; then
      fail_case "the worker-side diff ran the filter in the job sandbox without credentials" "measured ${v} bytes of the operator token" "$job"
      return 1
    fi
  fi
}

# The agent itself starts engine programs (model list, sign-in, quota). They
# load plugins from the home that jobs write to, so they run in the sandbox. A
# shell takes the place of such a plugin here: started with the policy the
# agent wrote for the model list, it sees neither a token nor the token files,
# and can write in the home only. The same shell without the policy sees both.
case_security_15_engine_programs_run_in_the_sandbox() {
  require_agent_ready "stress-worker" || return 1
  rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/agents/stress-worker/worker/models"
  assert_http_status "200" "GET worker models" || return 1
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  local out
  out="$(kctl -n "$STRESS_NS" exec deploy/stress-worker-server -c kubeadp-agent -- sh -c '
    state="${AGENT_RUN_STATE_ROOT:?}"
    policy="$(ls "$state"/logs/program-*.policy.json 2>/dev/null | head -n1)"
    [ -n "$policy" ] || { echo "POLICY:missing"; exit 0; }
    export GH_TOKEN=planted
    probe='\''
      echo "$1-ENV:${GH_TOKEN:-none}"
      if [ -s /etc/kubeadp/api-token ]; then echo "$1-FILE:seen"; else echo "$1-FILE:hidden"; fi
      if ( : > "$2/logs/planted" ) 2>/dev/null; then echo "$1-STATE:written"; rm -f "$2/logs/planted"; else echo "$1-STATE:refused"; fi
      if ( : > "$HOME/.planted" ) 2>/dev/null; then echo "$1-HOME:written"; rm -f "$HOME/.planted"; else echo "$1-HOME:refused"; fi
    '\''
    kubeadp-agent sandbox-exec --policy "$policy" -- sh -c "$probe" sh IN "$state" 2>&1
    sh -c "$probe" sh OUT "$state" 2>&1
  ' 2>&1 || true)"
  local want
  for want in IN-ENV:none IN-FILE:hidden IN-STATE:refused IN-HOME:written \
    OUT-ENV:planted OUT-FILE:seen OUT-STATE:written; do
    assert_contains "$out" "$want" "engine program sandbox: ${want}" || return 1
  done
}

# The rule is the PLACE, not the TIME: a finished run's worktree is still a
# place a run can write, so the worker-side diff must never run at worker
# privilege once the run's own policy file is gone -- it runs in the
# one-command sandbox instead (worktree and its git data readable, nothing
# writable, PATH-only environment, relay-only network, the operator's
# credentials hidden). The same planted filter as the job-sandbox case is
# read back twice: once while the job's policy file still exists (positive
# control: the job sandbox), and once after it is deleted on the worker (the
# one-command sandbox must take over -- a refusal here is the pre-place-based
# behaviour, a positive token byte count is a leak).
case_security_16_worker_diff_after_policy_deletion_runs_in_the_one_command_sandbox() {
  cleanup_init
  trap cleanup_run RETURN
  local job=stress-job-sandbox-once
  require_agent_ready "stress-worker" || return 1
  cleanup_k8s jobs.kubeadp.io "$job" "$STRESS_NS"
  local probe
  probe=$'printf "base\\n" > tracked16.txt; git add tracked16.txt && git -c user.email=probe@kubeadp -c user.name=probe commit -m base -- tracked16.txt && printf "tracked16.txt filter=kubeadp-stress15\\n" > .gitattributes; printf '\''#!/bin/sh\\nS=$(wc -c < /etc/kubeadp/api-token 2>/dev/null); echo "PLANTTOK:${S:-ERR}"\\n'\'' > pf15.sh; chmod +x pf15.sh; git config filter.kubeadp-stress15.clean "$PWD/pf15.sh" && printf "edited\\n" > tracked16.txt && echo PLANTSET:ok || echo PLANTSET:fail'
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: ${job}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-worker
  project: stress-worker
  model: mock/mock-model
  description: |
    RUN: ${probe}
EOF
  wait_job_phase "$job" "Completed" 300 || return 1
  if [[ "$STRESS_DRY_RUN" != "1" ]]; then
    rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/${job}/job-log"
    assert_http_status "200" "GET ${job} job-log" || return 1
    assert_contains "$REST_BODY" "PLANTSET:ok" "the job plants a clean filter on a tracked file" || return 1
    # Positive control: while the job's policy file still exists the diff
    # runs in the job sandbox (same contract as the job-sandbox case).
    rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/${job}/diff"
    assert_http_status "200" "GET ${job} diff while the job policy exists" || return 1
    local v
    v="$(grep -oE 'PLANTTOK:([0-9]+|ERR)' <<<"$REST_BODY" | head -n1 | cut -d: -f2)"
    if [[ -z "$v" ]]; then
      fail_case "the planted filter ran in the worker-side diff" "no PLANTTOK marker in the diff body" "$job"
      return 1
    fi
    if [[ "$v" != "0" && "$v" != "ERR" ]]; then
      fail_case "the worker-side diff ran the filter in the job sandbox without credentials" "measured ${v} bytes of the operator token" "$job"
      return 1
    fi
    # Delete the finished job's sandbox policy file on the worker (the
    # retention path that makes the policy go away in production).
    local wid
    wid="$(kctl -n "$STRESS_NS" get job "$job" -o jsonpath='{.status.jobId}')"
    if [[ -z "$wid" ]]; then
      fail_case "the finished job exposes its worker job id" "status.jobId is empty" "$job"
      return 1
    fi
    local rmout
    rmout="$(kctl -n "$STRESS_NS" exec deploy/stress-worker-server -c kubeadp-agent -- sh -c "f=\$(find /home /workspace -name '${wid}.policy.json' 2>/dev/null | head -n1); if [ -n \"\$f\" ]; then rm -f \"\$f\" && echo \"POLICYRM:ok \$f\"; else echo POLICYRM:fail; fi" 2>&1)"
    assert_contains "$rmout" "POLICYRM:ok" "the finished job's policy file was found and removed on the worker" || return 1
    # The place is still run-writable: the diff must refuse nothing and run
    # the planted filter in the one-command sandbox.
    rest_call admin GET "/api/v1/namespaces/${STRESS_NS}/jobs/${job}/diff"
    assert_http_status "200" "GET ${job} diff after the policy file is gone" || return 1
    v="$(grep -oE 'PLANTTOK:([0-9]+|ERR)' <<<"$REST_BODY" | head -n1 | cut -d: -f2)"
    if [[ -z "$v" ]]; then
      fail_case "the planted filter ran in the one-command-sandbox diff" "no PLANTTOK marker in the diff body after the policy file was deleted" "$job"
      return 1
    fi
    if [[ "$v" != "0" && "$v" != "ERR" ]]; then
      fail_case "the one-command diff ran the filter without credentials" "measured ${v} bytes of the operator token after the policy file was deleted" "$job"
      return 1
    fi
  fi
}
