#!/usr/bin/env bash
# Area R: Console Roles (rbac Role/ClusterRole managed from the dashboard:
# create/view/edit/delete, and make a role 'Available for Access' so the
# operator may grant it to runs).

# Whoever manages roles in the dashboard needs the rights of Kubernetes for it:
# the server acts as the caller. The accounts of the suite do not have them.
_roles_admin() {
  local name="kubeadp-stress-roles-admin"
  cleanup_k8s clusterrolebinding "$name"
  cleanup_k8s clusterrole "$name"
  cleanup_k8s serviceaccount stress-roles-admin "$STRESS_NS"
  kctl apply -f - >/dev/null <<EOF || return 1
apiVersion: v1
kind: ServiceAccount
metadata: { name: stress-roles-admin, namespace: ${STRESS_NS} }
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata: { name: ${name} }
rules:
- apiGroups: ["kubeadp.io"]
  resources: ["roles", "clusterroles", "roles/available", "clusterroles/available"]
  verbs: ["*"]
- apiGroups: ["rbac.authorization.k8s.io"]
  resources: ["roles", "clusterroles", "rolebindings", "clusterrolebindings"]
  verbs: ["*"]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata: { name: ${name} }
subjects:
- { kind: ServiceAccount, name: stress-roles-admin, namespace: ${STRESS_NS} }
roleRef: { apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: ${name} }
EOF
  ROLE_TOKENS[roles-admin]="$(kctl -n "$STRESS_NS" create token stress-roles-admin --duration=1h)" || return 1
}

# Verify the full Roles flow: create + edit + release a Role, a run gets the
# binding, switching the release off keeps a running run but refuses a new one,
# two roles of the same name in two namespaces stay independent, a caller
# without rights gets 403, and deleting the role removes its grant objects.
case_roles_01_release_and_revoke() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  cleanup_init
  trap cleanup_run RETURN
  _roles_admin || return 1
  local role="stress-roles-edit"
  # kctl refuses reads outside the namespace of the suite: use kubectl for ns2.
  local ns2="${STRESS_NS}-role2"
  local run1="stress-roles-run1"
  local run2="stress-roles-run2"
  local base="/api/v1/namespaces/${STRESS_NS}/roles/${role}"

  # Clean up leftovers from a previous run of this case, also on the second
  # namespace so none of it survives a crash.
  cleanup_k8s jobs.kubeadp.io "$run1" "$STRESS_NS"
  cleanup_k8s jobs.kubeadp.io "$run2" "$STRESS_NS"
  cleanup_k8s rolebinding "kubeadp-grant-bind-${role}" "$STRESS_NS"
  cleanup_k8s role "kubeadp-grant-${role}" "$STRESS_NS"
  cleanup_k8s role "$role" "$STRESS_NS"
  cleanup_k8s namespace "$ns2"
  kctl delete namespace "$ns2" --ignore-not-found >/dev/null 2>&1 || true
  kctl create namespace "$ns2" >/dev/null 2>&1 || true

  ensure_worker_agent "stress-worker" || return $?

  # Create the role only through the dashboard API (kubectl-create then POST of
  # the same name would be a 409 conflict).
  rest_call roles-admin POST "/api/v1/namespaces/${STRESS_NS}/roles" \
    "{\"name\":\"${role}\",\"rules\":[{\"apiGroups\":[\"\"],\"resources\":[\"configmaps\"],\"verbs\":[\"get\"]}]}"
  assert_http_status "201" "POST roles ${role}" || return 1

  # Release it: the grant Role + RoleBinding appear in the same namespace only.
  rest_call roles-admin POST "/api/v1/namespaces/${STRESS_NS}/roles/${role}/available" '{"available":true}'
  assert_http_status "200" "release ${role}" || return 1
  kctl -n "$STRESS_NS" get role "kubeadp-grant-${role}" >/dev/null 2>&1 || {
    fail_case "grant Role created" "kubeadp-grant-${role} missing" "$role"; return 1; }
  kctl -n "$STRESS_NS" get rolebinding "kubeadp-grant-bind-${role}" >/dev/null 2>&1 || {
    fail_case "grant RoleBinding created" "kubeadp-grant-bind-${role} missing" "$role"; return 1; }
  if kubectl -n "$ns2" get role "kubeadp-grant-${role}" >/dev/null 2>&1; then
    fail_case "release stays in its namespace" "grant leaked to ${ns2}" "$role"; return 1
  fi

  # A long-running mock job that names the role gets the binding. It must still
  # be running when the release is switched off.
  kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: ${run1}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-worker
  project: stress-worker
  model: mock/mock-model
  description: 'RUN: sleep 240'
  access:
    roles:
      - kind: Role
        name: ${role}
        namespace: ${STRESS_NS}
EOF
  poll_until 60 2 "run1 binding granted" _check_role_binding_state "$run1" "granted" "" || {
    fail_case "run1 binding granted while released" "$(kctl -n "$STRESS_NS" get jobs.kubeadp.io ${run1} -o jsonpath='{.status.access}' 2>/dev/null)" "$role"; return 1; }

  # Switch the release off: the running run keeps the binding, a new run is
  # refused with the Roles-page text.
  rest_call roles-admin POST "/api/v1/namespaces/${STRESS_NS}/roles/${role}/available" '{"available":false}'
  assert_http_status "200" "un-release ${role}" || return 1
  # The controller remembers a yes for 30 s and looks at a running job every 30 s.
  poll_until 90 2 "running run keeps its binding" _check_role_binding_state "$run1" "granted" "Role is no longer available for access" || {
    fail_case "running run keeps its binding after un-release" "$(kctl -n "$STRESS_NS" get jobs.kubeadp.io ${run1} -o jsonpath='{.status.access}' 2>/dev/null)" "$role"; return 1; }

  # A right taken away from the running job is gone at once.
  kctl -n "$STRESS_NS" patch jobs.kubeadp.io "$run1" --type=merge -p '{"spec":{"access":null}}' >/dev/null || return 1
  _roles_run1_unbound() {
    [[ "$(kctl -n "$STRESS_NS" get rolebindings -o json | jq --arg r "$role" --arg sa "kubeadp-job-${run1}" \
      '[.items[] | select(.roleRef.name == $r and any(.subjects[]?; .name == $sa))] | length')" == "0" ]]
  }
  poll_until 60 2 "the running job loses the right that was taken away" _roles_run1_unbound || return 1
  assert_eq "Running" "$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$run1" -o jsonpath='{.status.phase}')" \
    "the job runs on without the right" || return 1

  # A new run must be refused. The controller caches an "allowed" answer for up
  # to 30s, so poll with a fresh job each try until the refusal is observed.
  local i1 state
  local ok=0
  for i1 in $(seq 1 12); do
    kctl -n "$STRESS_NS" delete jobs.kubeadp.io "$run2" --ignore-not-found >/dev/null 2>&1 || true
    kctl -n "$STRESS_NS" apply -f - >/dev/null <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: ${run2}
  namespace: ${STRESS_NS}
spec:
  agentRef:
    name: stress-worker
  project: stress-worker
  model: mock/mock-model
  description: 'RUN: echo nope'
  access:
    roles:
      - kind: Role
        name: ${role}
        namespace: ${STRESS_NS}
EOF
    # Wait for the controller to run and _check_role_binding_state up to 5s.
    state=""
    for _ in $(seq 1 5); do
      state="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io ${run2} -o jsonpath='{.status.access.bindings[0].state}' 2>/dev/null || echo "")"
      [[ "$state" == "refused" ]] && break
      sleep 1
    done
    if [[ "$state" == "refused" ]]; then
      ok=1; break
    fi
    sleep 3
  done
  if [[ "$ok" != "1" ]]; then
    fail_case "new run refused after un-release" "state=$state over ~60s" "$role"; return 1
  fi
  local reason
  reason="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io ${run2} -o jsonpath='{.status.access.bindings[0].reason}' 2>/dev/null || echo "")"
  assert_contains "$reason" "Roles page" "refused run names the Roles page" || return 1

  # Two same-named roles in two namespaces do not influence each other: release
  # the ${ns2} role and confirm its grant lands only there.
  rest_call roles-admin POST "/api/v1/namespaces/${ns2}/roles" \
    "{\"name\":\"${role}\",\"rules\":[{\"apiGroups\":[\"\"],\"resources\":[\"secrets\"],\"verbs\":[\"get\"]}]}"
  assert_http_status "201" "POST roles ${role} in ${ns2}" || return 1
  rest_call roles-admin POST "/api/v1/namespaces/${ns2}/roles/${role}/available" '{"available":true}'
  assert_http_status "200" "release ${role} in ${ns2}" || return 1
  kubectl -n "$ns2" get role "kubeadp-grant-${role}" >/dev/null 2>&1 || {
    fail_case "grant Role created in ${ns2}" "kubeadp-grant-${role} missing" "$role"; return 1; }

  # Edit the rules through the API and delete the role; the grant objects are
  # gone afterwards.
  local rv
  rest_call roles-admin GET "/api/v1/namespaces/${STRESS_NS}/roles/${role}"
  assert_http_status "200" "GET role ${role}" || return 1
  rv="$(jq -r .resourceVersion <<<"$REST_BODY")"
  rest_call roles-admin PUT "/api/v1/namespaces/${STRESS_NS}/roles/${role}" \
    "{\"name\":\"${role}\",\"rules\":[{\"apiGroups\":[\"\"],\"resources\":[\"configmaps\",\"secrets\"],\"verbs\":[\"get\"]}],\"resourceVersion\":\"${rv}\"}"
  assert_http_status "200" "edit rules of ${role}" || return 1

  rest_call roles-admin DELETE "/api/v1/namespaces/${STRESS_NS}/roles/${role}"
  assert_http_in "204 200" "delete role ${role}" || return 1
  if kctl -n "$STRESS_NS" get role "kubeadp-grant-${role}" >/dev/null 2>&1; then
    fail_case "deleting the role removes its grant Role" "kubeadp-grant-${role} still present" "$role"; return 1
  fi
  if kctl -n "$STRESS_NS" get rolebinding "kubeadp-grant-bind-${role}" >/dev/null 2>&1; then
    fail_case "deleting the role removes its grant RoleBinding" "kubeadp-grant-bind-${role} still present" "$role"; return 1
  fi

  # A caller without the roles rights gets a 403, not a list of everything.
  rest_call no-perm GET "/api/v1/clusterroles"
  assert_http_in "403 401" "no-rights caller refused on roles" || return 1
}

# ClusterRole lifecycle plus the guarantee that rules the editor cannot show
# (nonResourceURLs) survive a save, and that system ClusterRoles are read-only.
case_roles_02_clusterrole_and_preservation() {
  if [[ "$STRESS_DRY_RUN" == "1" ]]; then return 0; fi
  cleanup_init
  trap cleanup_run RETURN
  _roles_admin || return 1

  local cr="stress-roles-cluster"
  local grant_cr="kubeadp-grant-${cr}"
  local grant_crbind="kubeadp-grant-bind-${cr}"
  cleanup_k8s clusterrolebinding "$grant_crbind"
  cleanup_k8s clusterrole "$grant_cr"
  cleanup_k8s clusterrole "$cr"

  # Create the ClusterRole only through the dashboard API.
  rest_call roles-admin POST "/api/v1/clusterroles" \
    "{\"name\":\"${cr}\",\"rules\":[{\"apiGroups\":[\"apps\"],\"resources\":[\"deployments\"],\"verbs\":[\"get\",\"list\"]}]}"
  assert_http_status "201" "POST clusterroles ${cr}" || return 1

  # It is listed and can be read back.
  rest_call roles-admin GET "/api/v1/clusterroles"
  assert_http_status "200" "GET clusterroles" || return 1
  jq -e ".items[] | select(.name == \"${cr}\")" <<<"$REST_BODY" >/dev/null || {
    fail_case "clusterrole listed" "kubeadp ClusterRole ${cr} missing from list" "REST"; return 1; }

  rest_call roles-admin GET "/api/v1/clusterroles/${cr}"
  assert_http_status "200" "GET clusterrole ${cr}" || return 1

  # Edit the rules and add a nonResourceURLs rule: it must survive the round
  # trip (the console re-sends rules it cannot display).
  local rv edit
  rv="$(jq -r .resourceVersion <<<"$REST_BODY")"
  edit="{\"name\":\"${cr}\",\"resourceVersion\":\"${rv}\",\"rules\":[{\"apiGroups\":[\"apps\"],\"resources\":[\"deployments\"],\"verbs\":[\"get\",\"list\"]},{\"nonResourceURLs\":[\"/healthz\"],\"verbs\":[\"get\"]}]}"
  rest_call roles-admin PUT "/api/v1/clusterroles/${cr}" "$edit"
  assert_http_status "200" "edit rules of ${cr}" || return 1
  rest_call roles-admin GET "/api/v1/clusterroles/${cr}"
  jq -e ".rules[] | select(.nonResourceURLs == [\"/healthz\"])" <<<"$REST_BODY" >/dev/null || {
    fail_case "nonResourceURLs preserved" "the nonResourceURLs rule was lost on edit" "REST"; return 1; }

  # Release it for Access: the grant ClusterRole and ClusterRoleBinding appear.
  rest_call roles-admin POST "/api/v1/clusterroles/${cr}/available" '{"available":true}'
  assert_http_status "200" "release ${cr}" || return 1
  kctl get clusterrole "$grant_cr" >/dev/null 2>&1 || {
    fail_case "grant ClusterRole created" "kubeadp-grant-${cr} missing" "$cr"; return 1; }
  kctl get clusterrolebinding "$grant_crbind" >/dev/null 2>&1 || {
    fail_case "grant ClusterRoleBinding created" "kubeadp-grant-bind-${cr} missing" "$cr"; return 1; }

  # Deleting the ClusterRole removes it and its grant objects.
  rest_call roles-admin DELETE "/api/v1/clusterroles/${cr}"
  assert_http_in "204 200" "delete clusterrole ${cr}" || return 1
  if kctl get clusterrole "$grant_cr" >/dev/null 2>&1; then
    fail_case "deleting removes the grant ClusterRole" "kubeadp-grant-${cr} still present" "$cr"; return 1
  fi
  if kctl get clusterrolebinding "$grant_crbind" >/dev/null 2>&1; then
    fail_case "deleting removes the grant ClusterRoleBinding" "kubeadp-grant-bind-${cr} still present" "$cr"; return 1
  fi

  # System ClusterRoles are read-only: updating one is refused.
  rest_call roles-admin GET "/api/v1/clusterroles"
  local system_cr sys_rv sys_rules sys_body
  system_cr="$(jq -r '.items[] | select(.system == true and (.name | startswith("system:"))) | .name' <<<"$REST_BODY" | head -1)"
  if [[ -n "$system_cr" ]]; then
    rest_call roles-admin GET "/api/v1/clusterroles/${system_cr}"
    assert_http_status "200" "GET system clusterrole ${system_cr}" || return 1
    sys_rv="$(jq -r .resourceVersion <<<"$REST_BODY")"
    sys_rules="$(jq -c '.rules' <<<"$REST_BODY")"
    sys_body="{\"name\":\"${system_cr}\",\"resourceVersion\":\"${sys_rv}\",\"rules\":${sys_rules}}"
    rest_call roles-admin PUT "/api/v1/clusterroles/${system_cr}" "$sys_body"
    assert_http_status "403" "update system clusterrole refused" || return 1
  fi

  return 0
}

# _check_role_binding_state <job> <want_state> [want_reason_substring]
# Poll predicate: the job's first access binding matches the wanted state and,
# when given, contains the wanted reason substring.
_check_role_binding_state() {
  local job="$1" want="$2" want_reason="$3"
  local state reason json
  json="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$job" -o jsonpath='{.status.access.bindings[0]}' 2>/dev/null || echo "")"
  [[ -n "$json" ]] || return 1
  state="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$job" -o jsonpath='{.status.access.bindings[0].state}' 2>/dev/null || echo "")"
  [[ "$state" == "$want" ]] || return 1
  if [[ -n "$want_reason" ]]; then
    reason="$(kctl -n "$STRESS_NS" get jobs.kubeadp.io "$job" -o jsonpath='{.status.access.bindings[0].reason}' 2>/dev/null || echo "")"
    [[ "$reason" == *"$want_reason"* ]] || return 1
  fi
  return 0
}
